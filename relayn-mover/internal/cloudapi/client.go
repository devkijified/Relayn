// Package cloudapi is the app's client for the Relayn Mover cloud
// coordination server. Every call is account-scoped: the account ID
// travels in the X-Account-Id header and the server only ever looks
// inside that account's space.
package cloudapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"relayn-mover/internal/model"
)

// Client talks to one cloud server for one account.
type Client struct {
	Base      string
	Account   string
	HTTP      *http.Client // general API calls
	ChunkHTTP *http.Client // chunk up/download, longer timeout
}

// New builds a client. Timeouts come from config, never hardcoded.
func New(base, account string, requestTimeoutSec, chunkTimeoutSec int) *Client {
	if requestTimeoutSec <= 0 {
		requestTimeoutSec = 60
	}
	if chunkTimeoutSec <= 0 {
		chunkTimeoutSec = 120
	}
	return &Client{
		Base: base, Account: account,
		HTTP:      &http.Client{Timeout: time.Duration(requestTimeoutSec) * time.Second},
		ChunkHTTP: &http.Client{Timeout: time.Duration(chunkTimeoutSec) * time.Second},
	}
}

func (c *Client) do(method, path string, body io.Reader, ctype string) ([]byte, int, error) {
	return c.doWith(c.HTTP, method, path, body, ctype)
}

func (c *Client) doWith(hc *http.Client, method, path string, body io.Reader, ctype string) ([]byte, int, error) {
	req, err := http.NewRequest(method, c.Base+path, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Account-Id", c.Account)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return b, resp.StatusCode, err
}

func (c *Client) doJSON(method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	b, code, err := c.do(method, path, body, "application/json")
	if err != nil {
		return code, err
	}
	if code >= 300 {
		return code, fmt.Errorf("cloud %s %s: %d %s", method, path, code, string(b))
	}
	if out != nil && len(b) > 0 {
		return code, json.Unmarshal(b, out)
	}
	return code, nil
}

// RegisterMachine posts presence.
func (c *Client) RegisterMachine(m model.Machine) error {
	_, err := c.doJSON("POST", "/api/machines", m, nil)
	return err
}

// Machines lists presence records for the account.
func (c *Client) Machines() ([]model.Machine, error) {
	var out []model.Machine
	_, err := c.doJSON("GET", "/api/machines", nil, &out)
	return out, err
}

// Announce creates the move on the cloud and returns its meta.
func (c *Client) Announce(manifest model.Manifest, moverName string) (model.MoveMeta, error) {
	in := map[string]any{"moverName": moverName, "manifest": manifest}
	var out model.MoveMeta
	_, err := c.doJSON("POST", "/api/moves", in, &out)
	return out, err
}

// ListMoves returns the account's moves (the Admin inbox source).
func (c *Client) ListMoves() ([]model.MoveMeta, error) {
	var out []model.MoveMeta
	_, err := c.doJSON("GET", "/api/moves", nil, &out)
	return out, err
}

// Manifest fetches one move's manifest. 404 when the move is not in
// this account's space (isolation).
func (c *Client) Manifest(moveID string) (model.Manifest, int, error) {
	var out model.Manifest
	code, err := c.doJSON("GET", "/api/moves/"+moveID+"/manifest", nil, &out)
	return out, code, err
}

// PresentChunks lists chunk indexes the cloud already holds.
func (c *Client) PresentChunks(moveID string) ([]int, error) {
	var out struct {
		Present []int `json:"present"`
	}
	_, err := c.doJSON("GET", "/api/moves/"+moveID+"/chunks", nil, &out)
	if out.Present == nil {
		out.Present = []int{}
	}
	return out.Present, err
}

// PutChunk uploads one sealed chunk.
func (c *Client) PutChunk(moveID string, idx int, sealed []byte) error {
	_, code, err := c.doWith(c.ChunkHTTP, "PUT", fmt.Sprintf("/api/moves/%s/chunks/%d", moveID, idx),
		bytes.NewReader(sealed), "application/octet-stream")
	if err != nil {
		return err
	}
	if code >= 300 {
		return fmt.Errorf("cloud chunk PUT: %d", code)
	}
	return nil
}

// GetChunk downloads one sealed chunk.
func (c *Client) GetChunk(moveID string, idx int) ([]byte, error) {
	b, code, err := c.doWith(c.ChunkHTTP, "GET", fmt.Sprintf("/api/moves/%s/chunks/%d", moveID, idx), nil, "")
	if err != nil {
		return nil, err
	}
	if code >= 300 {
		return nil, fmt.Errorf("cloud chunk GET: %d", code)
	}
	return b, nil
}

// SetStatus updates a move's status.
func (c *Client) SetStatus(moveID, status string) error {
	_, err := c.doJSON("POST", "/api/moves/"+moveID+"/status", map[string]string{"status": status}, nil)
	return err
}

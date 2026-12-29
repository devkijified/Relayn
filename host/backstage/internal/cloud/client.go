package cloud

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"relayn-backstage/internal/identity"
)

type Command struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	Payload   map[string]any `json:"payload"`
	Signature string         `json:"signature"`
}

type Client struct {
	id     identity.Machine
	http   *http.Client
	base   string
}

func New(id identity.Machine) *Client {
	return &Client{
		id:   id,
		http: &http.Client{Timeout: 30 * time.Second},
		base: strings.TrimRight(id.ServerURL, "/"),
	}
}

func (c *Client) do(method, path string, body any) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Account-Id", c.id.AccountID)
	req.Header.Set("X-Machine-Id", c.id.MachineID)
	req.Header.Set("X-Machine-Secret", c.id.Secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if res.StatusCode >= 300 {
		return raw, res.StatusCode, fmt.Errorf("%s %s: HTTP %d %s", method, path, res.StatusCode, bytes.TrimSpace(raw))
	}
	return raw, res.StatusCode, nil
}

func (c *Client) Heartbeat(hostname, runMode string) error {
	_, _, err := c.do("POST", "/api/backstage/heartbeat", map[string]any{
		"hostname": hostname,
		"runMode":  runMode,
	})
	return err
}

func (c *Client) Poll() ([]Command, error) {
	raw, _, err := c.do("GET", "/api/backstage/commands", nil)
	if err != nil {
		return nil, err
	}
	var cmds []Command
	if err := json.Unmarshal(raw, &cmds); err != nil {
		return nil, err
	}
	return cmds, nil
}

func (c *Client) PostResult(id string, result any) error {
	_, _, err := c.do("POST", "/api/backstage/commands/"+id+"/result", map[string]any{
		"result": result,
	})
	return err
}

func (c *Client) PostFrame(frame map[string]any) error {
	_, _, err := c.do("POST", "/api/backstage/frame", frame)
	return err
}

func (c *Client) PostSignal(kind string, payload any) error {
	_, _, err := c.do("POST", "/api/backstage/signal", map[string]any{
		"kind":    kind,
		"payload": payload,
	})
	return err
}

func (c *Client) TakeSignals() ([]map[string]any, error) {
	raw, _, err := c.do("GET", "/api/backstage/signal", nil)
	if err != nil {
		return nil, err
	}
	var body struct {
		Signals []map[string]any `json:"signals"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	return body.Signals, nil
}

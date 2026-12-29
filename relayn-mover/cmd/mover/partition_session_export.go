package main

// THE PARTITION: EXT session-export (Conflict D).
//
// Built to docs/specs/partition-session-export.md. The Viewer / Partition
// stage pulls one EXT sealed share (the existing QR / share envelope v:2),
// unwraps it with the share key the envelope carries, and writes the cookie
// jar into the machine's Partition sandbox profile only. Four hard fences,
// all enforced here and pinned by partition_session_export_test.go:
//
//   1. The sealed envelope stays v:2 byte-compatible. parsePartitionExport
//      Envelope mirrors extension/background.js parseSharePayload exactly
//      (v === 2, https-or-localhost server, 32 hex id, 32-byte base64 key).
//   2. Consent + single-use child-share. The pull is one GET of the
//      anonymous single-use share (server deletes it on first read), so a
//      reused share answers not-found and an expired share answers expired.
//      The write happens only on the operator's explicit action: confirmed
//      must be true, or the request is refused before any pull or write.
//   3. No DPAPI unwrap anywhere. The share key rides inside the envelope and
//      the unwrap is plain AES-256-GCM. No Registry, no CryptUnprotectData.
//   4. No silent browser-profile write. The one write is the staged export
//      file under the Partition sandbox, reached through this operator
//      -confirmed handler, or through the session auto delivery path in
//      partition_session_auto.go, which is gated by the machine's arm
//      state on the server (the admin's standing, revocable consent for
//      that machine) and shares the delivery core below.
//
// BASE: build stamp 202610281515, commit 3c07a5a.

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	// 32 lowercase hex: the EXT 128-bit single-use pickup ticket.
	partitionShareIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	// The EXT's own server rule: https anywhere, http only for localhost.
	partitionShareHTTPSRe = regexp.MustCompile(`^https://[^/\s]+$`)
	partitionShareLocalRe = regexp.MustCompile(`^http://(localhost|127\.0\.0\.1)(:\d+)?$`)
)

// partitionExportEnvelope is the EXT sealed envelope v:2, byte for byte the
// shape extension/background.js emits: { v, server, id, key }.
type partitionExportEnvelope struct {
	V      int    `json:"v"`
	Server string `json:"server"`
	ID     string `json:"id"`
	Key    string `json:"key"`
}

// parsePartitionExportEnvelope validates the envelope the exact way the EXT
// does, so a Partition export accepts precisely the bytes an EXT child share
// produces and nothing else. The returned values are the cleaned server, the
// lowercased id and the base64 key.
func parsePartitionExportEnvelope(env partitionExportEnvelope) (server, id, keyB64 string, err error) {
	if env.V != 2 {
		return "", "", "", fmt.Errorf("envelope is not a v:2 share")
	}
	server = strings.TrimRight(strings.TrimSpace(env.Server), "/")
	if !partitionShareHTTPSRe.MatchString(server) && !partitionShareLocalRe.MatchString(server) {
		return "", "", "", fmt.Errorf("envelope server address is invalid")
	}
	id = strings.ToLower(strings.TrimSpace(env.ID))
	if !partitionShareIDRe.MatchString(id) {
		return "", "", "", fmt.Errorf("envelope share id is malformed")
	}
	raw, derr := base64.StdEncoding.DecodeString(env.Key)
	if derr != nil || len(raw) != 32 {
		return "", "", "", fmt.Errorf("envelope share key is malformed")
	}
	return server, id, env.Key, nil
}

// partitionShareBlob and partitionSharePickup mirror the share server's
// GET /api/share/:id body (share-store.ts / share-routes.ts).
type partitionShareBlob struct {
	IV   string `json:"iv"`
	Data string `json:"data"`
}

type partitionSharePickup struct {
	ID          string             `json:"id"`
	Blob        partitionShareBlob `json:"blob"`
	CookieCount int                `json:"cookieCount"`
	SiteCount   int                `json:"siteCount"`
}

// partitionUnsealShare opens the AES-256-GCM sealed blob with the envelope
// key. Plain WebCrypto-compatible AES-GCM: the 12-byte IV is the nonce and
// the tag is appended to the ciphertext, exactly as background.js encrypts.
// No DPAPI, no Registry.
func partitionUnsealShare(blob partitionShareBlob, keyB64 string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(keyB64)
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("share key is malformed")
	}
	iv, err := base64.StdEncoding.DecodeString(blob.IV)
	if err != nil || len(iv) != 12 {
		return nil, fmt.Errorf("share iv is malformed")
	}
	ct, err := base64.StdEncoding.DecodeString(blob.Data)
	if err != nil || len(ct) == 0 {
		return nil, fmt.Errorf("share data is malformed")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, iv, ct, nil)
	if err != nil {
		return nil, fmt.Errorf("could not open the sealed share")
	}
	return plain, nil
}

// partitionExportStaged is the staged handoff file written into the sandbox
// profile. It is the only on-disk product of an export: an operator-visible
// artifact inside relayn-partition/<machine>/profile, never a live browser
// cookie store (see the SPEC-SILENT note in the drop verdict).
type partitionExportStaged struct {
	V           int             `json:"v"`
	RequestID   string          `json:"requestId"`
	MachineID   string          `json:"machineId"`
	AccountID   string          `json:"accountId"`
	ImportedAt  string          `json:"importedAt"`
	CookieCount int             `json:"cookieCount"`
	SiteCount   int             `json:"siteCount"`
	Cookies     json.RawMessage `json:"cookies"`
	Origins     []string        `json:"origins,omitempty"`
}

func (a *app) partitionExportStagedPath(machineID string) string {
	return filepath.Join(a.partitionSandboxRoot(machineID), "profile", "relayn-session-export.json")
}

// apiPartitionSessionExport delivers one EXT sealed share into the machine's
// Partition sandbox profile. POST body:
//
//	{ machineId, accountId, requestId, confirmed,
//	  envelope: { v:2, server, id, key }, origins? }
//
// Refusals, each by name: operator confirmation missing (409), account
// mismatch (403), bad envelope (400), share already used or not found
// (404), share expired (410), share server unreachable (502), unseal
// failed (502). The share is pulled exactly once and never retried.
func (a *app) apiPartitionSessionExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string                  `json:"machineId"`
		AccountID string                  `json:"accountId"`
		RequestID string                  `json:"requestId"`
		Confirmed bool                    `json:"confirmed"`
		Envelope  partitionExportEnvelope `json:"envelope"`
		Origins   []string                `json:"origins"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}

	// Consent gate: the write into the sandbox profile happens only on the
	// operator's explicit action inside the Partition. No confirm, no pull,
	// no write. This is the single entry point; there is no auto-inject.
	if !in.Confirmed {
		writeJSON(w, 409, map[string]string{"error": "operator confirmation required before a session is delivered into the Partition"})
		return
	}

	// Account gate: the sealed share is delivered only into the operator's
	// own Partition account context. A share named for another account is
	// refused before the network is touched.
	if in.AccountID == "" || in.AccountID != a.cfg.Account.ID {
		writeJSON(w, 403, map[string]string{"error": "account mismatch: this sealed session does not belong to the Partition operator's account"})
		return
	}

	res, status, errText := a.partitionDeliverSession(
		in.MachineID, in.AccountID, in.RequestID, in.Envelope, in.Origins)
	if errText != "" {
		writeJSON(w, status, map[string]string{"error": errText})
		return
	}

	writeJSON(w, 200, map[string]any{
		"ok":          true,
		"requestId":   in.RequestID,
		"machineId":   in.MachineID,
		"cookieCount": res.CookieCount,
		"siteCount":   res.SiteCount,
		"stagedPath":  res.StagedPath,
		"origins":     in.Origins,
	})
}

// partitionDeliveryResult is what one delivered session produced:
// the counts and where the staged file landed in the sandbox.
type partitionDeliveryResult struct {
	CookieCount int
	SiteCount   int
	StagedPath  string
}

// partitionDeliverSession is the delivery core the manual handler
// above and the session auto delivery path (partition_session_auto.go)
// share: pull the sealed share exactly once, unseal it with the
// envelope key, and write the cookie jar into the machine's
// Partition sandbox profile. It carries NO consent gate of its own:
// each caller supplies its own. The manual handler requires the
// operator's confirmed:true; the auto path requires the machine's
// arm state, read fresh from the cloud at delivery time. Returns
// the result, an HTTP style status, and an error string (empty on
// success), with the same wordings the manual handler has always
// answered.
func (a *app) partitionDeliverSession(machineID, accountID, requestID string, env partitionExportEnvelope, origins []string) (partitionDeliveryResult, int, string) {
	server, id, keyB64, err := parsePartitionExportEnvelope(env)
	if err != nil {
		return partitionDeliveryResult{}, 400, err.Error()
	}

	// Single-use child-share: pull the sealed share exactly once. The share
	// server deletes an anonymous share on first read, so a reused ticket
	// answers 404 here and an expired one answers 410. We never retry.
	pickURL := server + "/api/share/" + id
	req, err := http.NewRequest("GET", pickURL, nil)
	if err != nil {
		return partitionDeliveryResult{}, 400, "could not form the share request"
	}
	timeout := time.Duration(a.cfg.App.RequestTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return partitionDeliveryResult{}, 502, "share server unreachable: " + err.Error()
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		// fall through
	case 404:
		return partitionDeliveryResult{}, 404, "this sealed session was not found: it may already have been delivered once"
	case 410:
		return partitionDeliveryResult{}, 410, "this sealed session has expired: share the device again"
	default:
		return partitionDeliveryResult{}, 502, fmt.Sprintf("share server answered %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 48<<20))
	if err != nil {
		return partitionDeliveryResult{}, 502, "could not read the sealed session"
	}
	var pick partitionSharePickup
	if json.Unmarshal(raw, &pick) != nil {
		return partitionDeliveryResult{}, 502, "the sealed session was malformed"
	}

	plain, err := partitionUnsealShare(pick.Blob, keyB64)
	if err != nil {
		return partitionDeliveryResult{}, 502, err.Error()
	}

	cookies, cookieCount, err := partitionExtractCookies(plain)
	if err != nil {
		return partitionDeliveryResult{}, 502, err.Error()
	}
	siteCount := pick.SiteCount

	staged := partitionExportStaged{
		V:           2,
		RequestID:   requestID,
		MachineID:   machineID,
		AccountID:   accountID,
		ImportedAt:  time.Now().UTC().Format(time.RFC3339),
		CookieCount: cookieCount,
		SiteCount:   siteCount,
		Cookies:     cookies,
		Origins:     origins,
	}
	outPath := a.partitionExportStagedPath(machineID)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return partitionDeliveryResult{}, 500, "could not prepare the sandbox profile"
	}
	buf, err := json.MarshalIndent(staged, "", "  ")
	if err != nil {
		return partitionDeliveryResult{}, 500, "could not encode the staged session"
	}
	if err := os.WriteFile(outPath, buf, 0o600); err != nil {
		return partitionDeliveryResult{}, 500, "could not write the staged session"
	}
	return partitionDeliveryResult{
		CookieCount: cookieCount,
		SiteCount:   siteCount,
		StagedPath:  outPath,
	}, 200, ""
}

// partitionExtractCookies pulls the cookie array out of a decrypted share.
// The EXT writes two shapes: a bare cookie array (the old v:2 payload) or an
// object { v, cookies, ... } (v:3). Both are accepted, matching background
// .js decryptShare. The cookies are returned verbatim for staging.
func partitionExtractCookies(plain []byte) (json.RawMessage, int, error) {
	trimmed := strings.TrimSpace(string(plain))
	if strings.HasPrefix(trimmed, "[") {
		var arr []json.RawMessage
		if json.Unmarshal(plain, &arr) != nil {
			return nil, 0, fmt.Errorf("the sealed session held no readable cookies")
		}
		return json.RawMessage(plain), len(arr), nil
	}
	var obj struct {
		Cookies []json.RawMessage `json:"cookies"`
	}
	if json.Unmarshal(plain, &obj) != nil {
		return nil, 0, fmt.Errorf("the sealed session held no readable cookies")
	}
	out, err := json.Marshal(obj.Cookies)
	if err != nil {
		return nil, 0, fmt.Errorf("the sealed session held no readable cookies")
	}
	return json.RawMessage(out), len(obj.Cookies), nil
}

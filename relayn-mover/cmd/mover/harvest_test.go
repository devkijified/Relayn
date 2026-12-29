//go:build !windows

package main

// The Host browser harvest: the v10 round trip on synthetic
// material, the hand-rolled SQLite read of a synthetic Cookies
// store (including the app-bound v20 count), the sealed
// envelope opening under the SAME parser contract the
// extension importer uses, the arm gate (unarmed: nothing
// runs), and the hand-back file's deletion after posting.

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"relayn-mover/internal/config"
)

// ---- a minimal SQLite writer, enough for one master page and
// one table leaf page ----

func putVarint(dst []byte, v int64) []byte {
	if v == 0 {
		return append(dst, 0)
	}
	var tmp [8]byte
	n := 0
	for v > 0 {
		tmp[n] = byte(v & 0x7f)
		v >>= 7
		n++
	}
	for i := n - 1; i >= 0; i-- {
		b := tmp[i]
		if i != 0 {
			b |= 0x80
		}
		dst = append(dst, b)
	}
	return dst
}

func recordBytes(vals []any) []byte {
	var types []int64
	var body []byte
	for _, v := range vals {
		switch x := v.(type) {
		case nil:
			types = append(types, 0)
		case int64:
			if x == 0 {
				types = append(types, 8)
			} else if x == 1 {
				types = append(types, 9)
			} else {
				types = append(types, 6)
				var b [8]byte
				binary.BigEndian.PutUint64(b[:], uint64(x))
				body = append(body, b[:]...)
			}
		case string:
			types = append(types, int64(13+2*len(x)))
			body = append(body, x...)
		case []byte:
			types = append(types, int64(12+2*len(x)))
			body = append(body, x...)
		}
	}
	var hdr []byte
	for _, t := range types {
		hdr = putVarint(hdr, t)
	}
	hdrLen := int64(len(hdr) + 1)
	if hdrLen > 127 {
		panic("test record header too long")
	}
	out := []byte{byte(hdrLen)}
	out = append(out, hdr...)
	out = append(out, body...)
	return out
}

func leafPage(pageSize, headerSkip int, rows [][]byte) []byte {
	page := make([]byte, pageSize)
	contentStart := pageSize
	ptrs := make([]int, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		contentStart -= len(rows[i])
		copy(page[contentStart:], rows[i])
		ptrs[i] = contentStart
	}
	base := headerSkip
	page[base] = 0x0D
	binary.BigEndian.PutUint16(page[base+3:base+5], uint16(len(rows)))
	binary.BigEndian.PutUint16(page[base+5:base+7], uint16(contentStart))
	for i, p := range ptrs {
		binary.BigEndian.PutUint16(page[base+8+2*i:base+10+2*i], uint16(p))
	}
	return page
}

func leafCell(rowid int64, vals []any) []byte {
	payload := recordBytes(vals)
	out := putVarint(nil, int64(len(payload)))
	out = putVarint(out, rowid)
	out = append(out, payload...)
	return out
}

// buildCookiesDB writes a two-page database: page 1 carries
// sqlite_master naming the cookies table at root page 2.
func buildCookiesDB(t *testing.T, rows [][]any) []byte {
	t.Helper()
	const pageSize = 512
	sql := "CREATE TABLE cookies (host_key TEXT, name TEXT, value TEXT, encrypted_value BLOB, path TEXT, expires_utc INTEGER, is_secure INTEGER, is_httponly INTEGER, samesite INTEGER)"
	master := leafCell(1, []any{"table", "cookies", "cookies", int64(2), sql})
	page1 := leafPage(pageSize, 100, [][]byte{master})
	copy(page1[0:], "SQLite format 3\x00")
	binary.BigEndian.PutUint16(page1[16:18], uint16(pageSize))
	page1[18] = 1
	page1[19] = 1
	binary.BigEndian.PutUint32(page1[28:32], 2)
	var cells [][]byte
	for i, row := range rows {
		cells = append(cells, leafCell(int64(i+1), row))
	}
	page2 := leafPage(pageSize, 0, cells)
	return append(page1, page2...)
}

// ---- the harvest end to end, in session ----

func TestHarvestReadsSyntheticChrome(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	oldUnprotect := dpapiUnprotect
	dpapiUnprotect = func(blob []byte) ([]byte, error) { return append([]byte{}, blob...), nil }
	defer func() { dpapiUnprotect = oldUnprotect }()

	profileDir := t.TempDir()
	userData := filepath.Join(profileDir, "AppData", "Local", "Google", "Chrome", "User Data")
	defNet := filepath.Join(userData, "Default", "Network")
	if err := os.MkdirAll(defNet, 0o755); err != nil {
		t.Fatal(err)
	}
	encA, err := encryptV10Cookie(key, "secret-a")
	if err != nil {
		t.Fatal(err)
	}
	v20 := append([]byte("v20"), bytes.Repeat([]byte{0x07}, 40)...)
	expires := (int64(1_700_000_000) + 11644473600) * 1_000_000
	db := buildCookiesDB(t, [][]any{
		{".example.com", "sess", "", encA, "/", expires, int64(1), int64(1), int64(1)},
		{"plain.test", "p", "plain-value", []byte{}, "/", int64(0), int64(0), int64(0), int64(-1)},
		{".bound.test", "b", "", v20, "/", int64(0), int64(0), int64(0), int64(0)},
	})
	if err := os.WriteFile(filepath.Join(defNet, "Cookies"), db, 0o644); err != nil {
		t.Fatal(err)
	}
	localState, _ := json.Marshal(map[string]any{
		"os_crypt": map[string]any{
			"encrypted_key": base64.StdEncoding.EncodeToString(append([]byte("DPAPI"), key...)),
		},
	})
	if err := os.WriteFile(filepath.Join(userData, "Local State"), localState, 0o644); err != nil {
		t.Fatal(err)
	}

	var upBody []byte
	shareSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"0123456789abcdef"}`)
	}))
	defer shareSrv.Close()

	hb := harvestInSession(harvestJob{Server: shareSrv.URL, ProfileDir: profileDir})
	if hb.Error != "" {
		t.Fatalf("harvest error: %s", hb.Error)
	}
	if hb.Cookies != 2 || hb.AppBound != 1 || hb.Unreadable != 1 {
		t.Fatalf("counts = cookies %d appBound %d unreadable %d, want 2/1/1", hb.Cookies, hb.AppBound, hb.Unreadable)
	}
	if len(hb.Profiles) != 1 || hb.Profiles[0].Profile != "Default" {
		t.Fatalf("profiles = %+v", hb.Profiles)
	}
	wantHist := "appData/Local/Google/Chrome/User Data/Default/History"
	found := false
	for _, f := range hb.Files {
		if f == wantHist {
			found = true
		}
	}
	if !found {
		t.Fatalf("history pack path %q not named in %v", wantHist, hb.Files)
	}

	// The envelope must open under the importer's contract:
	// {v:2, server, id, key} with the share blob it names.
	env := hb.Envelope
	if env["v"] != 2 || env["id"] != "0123456789abcdef" || env["server"] != shareSrv.URL {
		t.Fatalf("envelope shape = %+v", env)
	}
	rawKey, err := base64.StdEncoding.DecodeString(env["key"].(string))
	if err != nil || len(rawKey) != 32 {
		t.Fatalf("envelope key does not decode to 32 bytes: %v", err)
	}
	var up struct {
		Blob struct {
			IV   string `json:"iv"`
			Data string `json:"data"`
		} `json:"blob"`
	}
	if err := json.Unmarshal(upBody, &up); err != nil {
		t.Fatal(err)
	}
	nonce, _ := base64.StdEncoding.DecodeString(up.Blob.IV)
	ct, _ := base64.StdEncoding.DecodeString(up.Blob.Data)
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("the envelope does not open under its own key: %v", err)
	}
	var payload struct {
		V       int `json:"v"`
		Cookies []struct {
			Name           string `json:"name"`
			Value          string `json:"value"`
			Domain         string `json:"domain"`
			ExpirationDate int64  `json:"expirationDate"`
			SameSite       string `json:"sameSite"`
		} `json:"cookies"`
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.V != 3 || len(payload.Cookies) != 2 {
		t.Fatalf("payload = %+v", payload)
	}
	if payload.Cookies[0].Name != "sess" || payload.Cookies[0].Value != "secret-a" ||
		payload.Cookies[0].Domain != ".example.com" || payload.Cookies[0].ExpirationDate != 1_700_000_000 ||
		payload.Cookies[0].SameSite != "lax" {
		t.Fatalf("first cookie = %+v", payload.Cookies[0])
	}
	if payload.Cookies[1].Value != "plain-value" {
		t.Fatalf("second cookie = %+v", payload.Cookies[1])
	}
}

// ---- the engine: arm gate and hand-back life ----

type harvestCloud struct {
	mu        sync.Mutex
	armBody   string
	envelopes [][]byte
	results   [][]byte
}

func (c *harvestCloud) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/session-arm"):
			_, _ = io.WriteString(w, c.armBody)
		case strings.HasSuffix(r.URL.Path, "/session-envelope"):
			c.mu.Lock()
			c.envelopes = append(c.envelopes, body)
			c.mu.Unlock()
			_, _ = io.WriteString(w, `{"staged":true}`)
		case strings.Contains(r.URL.Path, "/result"):
			c.mu.Lock()
			c.results = append(c.results, body)
			c.mu.Unlock()
			_, _ = io.WriteString(w, `{}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
}

func signedBrowserCommand(t *testing.T, secret string) hlCommand {
	t.Helper()
	cmd := hlCommand{ID: "cmd-harvest-1", Type: "browser-session",
		Payload: json.RawMessage(`{"requestId":"req-1"}`)}
	sig, err := signCommand(secret, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Signature = sig
	return cmd
}

func TestHarvestArmGateRefusesUnarmed(t *testing.T) {
	cloud := &harvestCloud{armBody: `{"armed":false,"hostHarvest":false}`}
	srv := cloud.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.client.machineID = "m-harvest"
	r.client.secret = "s-harvest"
	ran := false
	r.spawnHarvest = func(jobPath string) error { ran = true; return nil }
	obj, err := signedBrowserCommand(t, "s-harvest").payloadObj()
	if err != nil {
		t.Fatal(err)
	}
	r.execBrowserSession(signedBrowserCommand(t, "s-harvest"), obj)
	if ran {
		t.Fatal("the worker ran for an unarmed machine; the gate must refuse before anything runs")
	}
	if len(cloud.results) != 1 || !strings.Contains(string(cloud.results[0]), "not armed") {
		t.Fatalf("results = %v, want the plain arm refusal", cloud.results)
	}
}

func TestHarvestEngineStagesAndDeletesHandback(t *testing.T) {
	cloud := &harvestCloud{armBody: `{"armed":true,"hostHarvest":true}`}
	srv := cloud.server(t)
	defer srv.Close()
	cfg := config.Defaults()
	cfg.Account.ID = "acct-harvest"
	cfg.App.DataDir = t.TempDir()
	cfg.Server.URL = srv.URL
	profileDir := t.TempDir()
	cfg.Headless.Profiles = []string{profileDir}
	cfg.View.SimulateUser = filepath.Base(profileDir)
	r := newHLRunner(newApp(cfg))
	r.client.machineID = "m-harvest"
	r.client.secret = "s-harvest"
	r.spawnHarvest = func(jobPath string) error {
		raw, err := os.ReadFile(jobPath)
		if err != nil {
			return err
		}
		var job harvestJob
		if err := json.Unmarshal(raw, &job); err != nil {
			return err
		}
		hb := harvestHandback{
			Envelope: map[string]any{"v": 2, "server": srv.URL, "id": "0123456789abcdef", "key": "AAAA"},
			Cookies:  3, Unreadable: 1, AppBound: 1,
			Profiles: []harvestProfileReport{{Profile: "Default", Cookies: 3, Unreadable: 1, AppBound: 1}},
			Files:    []string{"appData/Local/Google/Chrome/User Data/Default/History"},
		}
		out, _ := json.Marshal(hb)
		return os.WriteFile(job.HandbackPath, out, 0o600)
	}
	cmd := signedBrowserCommand(t, "s-harvest")
	obj, err := cmd.payloadObj()
	if err != nil {
		t.Fatal(err)
	}
	r.execBrowserSession(cmd, obj)
	handback := filepath.Join(r.stateDir(), "harvest-out.json")
	if _, err := os.Stat(handback); !os.IsNotExist(err) {
		t.Fatal("the hand-back file survived the posting; it holds a live share key and must be deleted")
	}
	if len(cloud.envelopes) != 1 || !strings.Contains(string(cloud.envelopes[0]), `"requestId":"req-1"`) {
		t.Fatalf("staged envelopes = %v", cloud.envelopes)
	}
	if len(cloud.results) != 1 || !strings.Contains(string(cloud.results[0]), `"cookies":3`) {
		t.Fatalf("results = %v, want the harvest counts posted", cloud.results)
	}
}

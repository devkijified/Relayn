//go:build !windows

package main

// Guard + behaviour tests for THE PARTITION EXT session-export.
// BASE: build stamp 202610281515, commit 3c07a5a.
//
// Every fence in docs/specs/partition-session-export.md is pinned here:
//   - sealed envelope stays v:2 byte-compatible
//   - consent (confirmed) and single-use child-share refusals
//   - wrong-account refusal
//   - expired-share and reused-share refusals
//   - no DPAPI unwrap anywhere in the export path
//   - no auto-inject / silent browser-profile write (source + behaviour)
//   - child EXT exports, admin EXT imports (build-rule pin)

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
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

// makeTestShare seals a cookie payload the same way background.js does
// (AES-256-GCM, 12-byte IV, key exported as raw base64) and returns the
// blob + keyB64 + a pickup id. The share server below serves it once.
func makeTestShare(t *testing.T, payload any) (blob partitionShareBlob, keyB64, id string, plain []byte) {
	t.Helper()
	plain, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		t.Fatal(err)
	}
	iv := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	ct := gcm.Seal(nil, iv, plain, nil)
	blob = partitionShareBlob{
		IV:   base64.StdEncoding.EncodeToString(iv),
		Data: base64.StdEncoding.EncodeToString(ct),
	}
	keyB64 = base64.StdEncoding.EncodeToString(key)
	idBytes := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, idBytes); err != nil {
		t.Fatal(err)
	}
	id = ""
	for _, b := range idBytes {
		id += "0123456789abcdef"[b>>4 : (b>>4)+1]
		id += "0123456789abcdef"[b&0x0f : (b&0x0f)+1]
	}
	return blob, keyB64, id, plain
}

// startShareServer is a tiny stand-in for GET /api/share/:id. Anonymous
// shares are single-use: the first successful read deletes them. Setting
// expired=true answers 410 without ever returning a body.
func startShareServer(t *testing.T, id string, blob partitionShareBlob, expired bool) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	alive := true
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "/api/share/" + id
		if r.URL.Path != want {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if expired {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(410)
			_, _ = io.WriteString(w, `{"error":"SHARE_EXPIRED"}`)
			return
		}
		if !alive {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"SHARE_NOT_FOUND"}`)
			return
		}
		alive = false
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "blob": blob, "cookieCount": 1, "siteCount": 1,
			"createdAt": "2026-10-28T00:00:00Z", "expiresAt": "2026-10-28T00:10:00Z",
		})
	}))
}

func newExportApp(t *testing.T, accountID string) *app {
	t.Helper()
	cfg := config.Defaults()
	cfg.Account.ID = accountID
	cfg.App.DataDir = t.TempDir()
	cfg.App.RequestTimeoutSec = 5
	a := newApp(cfg)
	// partitionSandboxRoot is CWD-relative (same as document-open / recipe).
	// Clean any sandbox this test may create under ./relayn-partition.
	t.Cleanup(func() {
		_ = os.RemoveAll("relayn-partition")
	})
	return a
}

func postExport(a *app, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/api/partition/session-export", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	a.apiPartitionSessionExport(rr, req)
	return rr
}

func TestPartitionExportEnvelopeV2ByteCompatible(t *testing.T) {
	// Happy parse: the exact shape background.js emits.
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	keyB64 := base64.StdEncoding.EncodeToString(key)
	env := partitionExportEnvelope{
		V: 2, Server: "https://relayn-server.onrender.com",
		ID: "0123456789abcdef0123456789abcdef", Key: keyB64,
	}
	server, id, outKey, err := parsePartitionExportEnvelope(env)
	if err != nil {
		t.Fatalf("valid v:2 envelope refused: %v", err)
	}
	if server != "https://relayn-server.onrender.com" || id != env.ID || outKey != keyB64 {
		t.Fatalf("parse returned server=%q id=%q key=%q", server, id, outKey)
	}

	// Localhost http is allowed (the EXT's own rule for testing).
	env.Server = "http://127.0.0.1:4000"
	if _, _, _, err := parsePartitionExportEnvelope(env); err != nil {
		t.Fatalf("localhost http refused: %v", err)
	}

	// Refusals that must stay named.
	cases := []struct {
		name string
		mut  func(*partitionExportEnvelope)
		want string
	}{
		{"v1", func(e *partitionExportEnvelope) { e.V = 1 }, "not a v:2"},
		{"v3", func(e *partitionExportEnvelope) { e.V = 3 }, "not a v:2"},
		{"bad server", func(e *partitionExportEnvelope) { e.Server = "ftp://x" }, "server address"},
		{"http non-local", func(e *partitionExportEnvelope) { e.Server = "http://evil.example" }, "server address"},
		{"short id", func(e *partitionExportEnvelope) { e.ID = "abc" }, "share id"},
		{"bad key", func(e *partitionExportEnvelope) { e.Key = "not-base64!!" }, "share key"},
		{"short key", func(e *partitionExportEnvelope) {
			e.Key = base64.StdEncoding.EncodeToString([]byte("tooshort"))
		}, "share key"},
	}
	for _, c := range cases {
		e := env
		e.V, e.Server, e.ID, e.Key = 2, "https://relayn-server.onrender.com", "0123456789abcdef0123456789abcdef", keyB64
		c.mut(&e)
		_, _, _, err := parsePartitionExportEnvelope(e)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v, want contain %q", c.name, err, c.want)
		}
	}
}

func TestPartitionExportRefusesWithoutOperatorConfirm(t *testing.T) {
	a := newExportApp(t, "acct-export-1")
	rr := postExport(a, map[string]any{
		"machineId": "m-consent-only",
		"accountId": "acct-export-1",
		"requestId": "req-1",
		"confirmed": false,
		"envelope": map[string]any{
			"v": 2, "server": "https://example.com",
			"id":  "0123456789abcdef0123456789abcdef",
			"key": base64.StdEncoding.EncodeToString(make([]byte, 32)),
		},
	})
	if rr.Code != 409 {
		t.Fatalf("code=%d body=%s, want 409 consent refusal", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "operator confirmation required") {
		t.Fatalf("body missing consent refusal: %s", rr.Body.String())
	}
	// No sandbox file may have been written.
	if _, err := os.Stat(a.partitionExportStagedPath("m-consent-only")); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed export must not write a staged file: %v", err)
	}
}

func TestPartitionExportRefusesWrongAccount(t *testing.T) {
	a := newExportApp(t, "acct-export-1")
	rr := postExport(a, map[string]any{
		"machineId": "owner-pc-173",
		"accountId": "someone-else-account",
		"requestId": "req-2",
		"confirmed": true,
		"envelope": map[string]any{
			"v": 2, "server": "https://example.com",
			"id":  "0123456789abcdef0123456789abcdef",
			"key": base64.StdEncoding.EncodeToString(make([]byte, 32)),
		},
	})
	if rr.Code != 403 {
		t.Fatalf("code=%d body=%s, want 403 account mismatch", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "account mismatch") {
		t.Fatalf("body missing account refusal: %s", rr.Body.String())
	}
}

func TestPartitionExportRefusesExpiredShare(t *testing.T) {
	blob, keyB64, id, _ := makeTestShare(t, []map[string]any{{"name": "sid", "value": "x", "domain": ".ex"}})
	srv := startShareServer(t, id, blob, true)
	defer srv.Close()

	a := newExportApp(t, "acct-export-1")
	rr := postExport(a, map[string]any{
		"machineId": "owner-pc-173",
		"accountId": "acct-export-1",
		"requestId": "req-exp",
		"confirmed": true,
		"envelope": map[string]any{
			"v": 2, "server": srv.URL, "id": id, "key": keyB64,
		},
	})
	if rr.Code != 410 {
		t.Fatalf("code=%d body=%s, want 410 expired", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "expired") {
		t.Fatalf("body missing expired refusal: %s", rr.Body.String())
	}
}

func TestPartitionExportRefusesReusedShare(t *testing.T) {
	cookies := []map[string]any{{"name": "sid", "value": "abc", "domain": ".ex.com", "path": "/"}}
	blob, keyB64, id, _ := makeTestShare(t, cookies)
	srv := startShareServer(t, id, blob, false)
	defer srv.Close()

	a := newExportApp(t, "acct-export-1")
	body := map[string]any{
		"machineId": "owner-pc-173",
		"accountId": "acct-export-1",
		"requestId": "req-reuse",
		"confirmed": true,
		"envelope": map[string]any{
			"v": 2, "server": srv.URL, "id": id, "key": keyB64,
		},
	}
	first := postExport(a, body)
	if first.Code != 200 {
		t.Fatalf("first pull code=%d body=%s, want 200", first.Code, first.Body.String())
	}
	// Second pull of the same single-use ticket must be refused.
	second := postExport(a, body)
	if second.Code != 404 {
		t.Fatalf("reuse code=%d body=%s, want 404", second.Code, second.Body.String())
	}
	if !strings.Contains(second.Body.String(), "already have been delivered") &&
		!strings.Contains(second.Body.String(), "not found") {
		t.Fatalf("reuse body missing not-found refusal: %s", second.Body.String())
	}
}

func TestPartitionExportHappyPathStagesCookies(t *testing.T) {
	cookies := []map[string]any{
		{"name": "sid", "value": "secret-value", "domain": ".example.com", "path": "/", "secure": true, "httpOnly": true},
		{"name": "pref", "value": "1", "domain": "www.example.com", "path": "/"},
	}
	blob, keyB64, id, _ := makeTestShare(t, map[string]any{
		"v": 3, "cookies": cookies, "localStorage": map[string]any{}, "history": []any{}, "indexedDB": map[string]any{},
	})
	srv := startShareServer(t, id, blob, false)
	defer srv.Close()

	a := newExportApp(t, "acct-export-1")
	rr := postExport(a, map[string]any{
		"machineId": "owner-pc-173",
		"accountId": "acct-export-1",
		"requestId": "req-happy",
		"confirmed": true,
		"envelope": map[string]any{
			"v": 2, "server": srv.URL, "id": id, "key": keyB64,
		},
		"origins": []string{"https://example.com"},
	})
	if rr.Code != 200 {
		t.Fatalf("code=%d body=%s, want 200", rr.Code, rr.Body.String())
	}
	var out map[string]any
	if json.Unmarshal(rr.Body.Bytes(), &out) != nil {
		t.Fatalf("bad json: %s", rr.Body.String())
	}
	if out["ok"] != true {
		t.Fatalf("ok != true: %v", out)
	}
	if int(out["cookieCount"].(float64)) != 2 {
		t.Fatalf("cookieCount=%v, want 2", out["cookieCount"])
	}
	stagedPath, _ := out["stagedPath"].(string)
	if stagedPath == "" {
		t.Fatal("stagedPath empty")
	}
	// The staged file lives under the Partition sandbox profile.
	wantRoot := a.partitionSandboxRoot("owner-pc-173")
	if !strings.HasPrefix(stagedPath, wantRoot+string(os.PathSeparator)) && stagedPath != filepath.Join(wantRoot, "profile", "relayn-session-export.json") {
		// Accept either separator form.
		if !strings.Contains(filepath.ToSlash(stagedPath), filepath.ToSlash(wantRoot)+"/profile/") {
			t.Fatalf("stagedPath %q is not under sandbox %q", stagedPath, wantRoot)
		}
	}
	raw, err := os.ReadFile(stagedPath)
	if err != nil {
		t.Fatal(err)
	}
	var staged partitionExportStaged
	if json.Unmarshal(raw, &staged) != nil {
		t.Fatalf("staged file not JSON: %s", raw)
	}
	if staged.V != 2 || staged.RequestID != "req-happy" || staged.AccountID != "acct-export-1" {
		t.Fatalf("staged header = %+v", staged)
	}
	if staged.CookieCount != 2 {
		t.Fatalf("staged CookieCount=%d", staged.CookieCount)
	}
	var got []map[string]any
	if json.Unmarshal(staged.Cookies, &got) != nil || len(got) != 2 {
		t.Fatalf("staged cookies = %s", staged.Cookies)
	}
	if got[0]["value"] != "secret-value" {
		t.Fatalf("cookie value lost in staging: %v", got[0])
	}
	if len(staged.Origins) != 1 || staged.Origins[0] != "https://example.com" {
		t.Fatalf("origins = %v", staged.Origins)
	}
}

func TestPartitionExportBareCookieArrayV2Payload(t *testing.T) {
	// The EXT decryptShare accepts a bare cookie array as the old v:2
	// ciphertext payload. The Partition path must too.
	cookies := []map[string]any{{"name": "a", "value": "1", "domain": ".x"}}
	blob, keyB64, id, _ := makeTestShare(t, cookies)
	srv := startShareServer(t, id, blob, false)
	defer srv.Close()
	a := newExportApp(t, "acct-export-1")
	rr := postExport(a, map[string]any{
		"machineId": "m1", "accountId": "acct-export-1", "requestId": "r",
		"confirmed": true,
		"envelope":  map[string]any{"v": 2, "server": srv.URL, "id": id, "key": keyB64},
	})
	if rr.Code != 200 {
		t.Fatalf("code=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestPartitionExportNoDPAPIAndNoAutoInject(t *testing.T) {
	src := readSource(t, "partition_session_export.go")
	// Fence comments may name the banned roads. Strip // comments so the
	// pin only fails on a real call site or identifier.
	var code strings.Builder
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "//") {
			continue
		}
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		code.WriteString(line)
		code.WriteByte('\n')
	}
	body := code.String()
	for _, forbidden := range []string{
		"CryptUnprotectData", "DPAPI", "dpapi",
		"CryptProtectData", "CredRead", "CredWrite",
		"chrome.cookies.set", "autoInject", "auto-inject",
		"injectCookies", "writeBrowserProfile",
	} {
		if strings.Contains(body, forbidden) {
			t.Errorf("partition_session_export.go must not contain %q outside comments", forbidden)
		}
	}
	// The only write into a profile is the staged JSON under the sandbox.
	if !strings.Contains(src, "relayn-session-export.json") {
		t.Error("lost the staged-profile filename")
	}
	if !strings.Contains(src, "operator confirmation required") {
		t.Error("lost the consent refusal string")
	}
	// No chrome.runtime / background listener that would fire an export
	// without the operator POST. The handler is only the HTTP API.
	if strings.Contains(src, "onMessage") || strings.Contains(src, "AddListener") {
		t.Error("export path must not register a silent listener")
	}
}

func TestPartitionExportChildExportsAdminImports(t *testing.T) {
	// Build rules live in server/services/server/src/ext-console.ts and
	// ext-defaults.ts: child = share-only (features.share on, scan+inbox
	// off); admin = scan + inbox on. The sealed envelope is produced by
	// shareDevice (Device A / child) and consumed by consumeShare /
	// importAccountShare (Device B / admin). Partition import is the
	// Viewer-side pull of that same child-share envelope. Pin the rule
	// in the docs and the EXT console so a later edit cannot flip who
	// exports and who imports without breaking this test.
	extConsole := readSourceFlexible(t,
		filepath.Join("..", "..", "..", "server", "services", "server", "src", "ext-console.ts"),
		filepath.Join("..", "..", "..", "..", "server", "services", "server", "src", "ext-console.ts"),
		// Live-tree layout: the server source lives in the relayn-git clone.
		filepath.Join("..", "..", "..", "relayn-git", "services", "server", "src", "ext-console.ts"),
	)
	if !strings.Contains(extConsole, "the child is share-only") &&
		!strings.Contains(extConsole, "CHILD is share-only") {
		t.Fatal("ext-console.ts lost the child=share-only build rule")
	}
	if !strings.Contains(extConsole, "admin") || !strings.Contains(strings.ToLower(extConsole), "inbox") {
		t.Fatal("ext-console.ts lost the admin=inbox build rule")
	}
	bg := readSourceFlexible(t,
		filepath.Join("..", "..", "..", "extension", "background.js"),
		filepath.Join("..", "..", "..", "..", "extension", "background.js"),
		// Live-tree layout: the extension source lives in ~/workspace/relayn.
		filepath.Join("..", "..", "..", "relayn", "background.js"),
	)
	if !strings.Contains(bg, "v: 2") && !strings.Contains(bg, `"v": 2`) && !strings.Contains(bg, "v:2") {
		// background.js emits { v: 2, ... } via object literal.
		if !strings.Contains(bg, "v: 2,") {
			t.Fatal("extension/background.js lost the v:2 envelope emission")
		}
	}
	if !strings.Contains(bg, "obj.v !== 2") {
		t.Fatal("extension/background.js lost the v:2 parse gate")
	}
	// Partition import is the Viewer handler, not an EXT background change.
	// Spec listed "Implementing background.js handlers" as out of SPEC; the
	// GO restated that the sealed envelope stays v:2 and that delivery is
	// the operator's explicit Partition action. Pin that the Viewer owns
	// the import and that background.js gained no partition-session-export
	// handler.
	if strings.Contains(bg, "partition-session-export") {
		t.Fatal("background.js must not gain a partition-session-export handler; import is Viewer-side")
	}
	src := readSource(t, "partition_session_export.go")
	if !strings.Contains(src, "apiPartitionSessionExport") {
		t.Fatal("Viewer lost apiPartitionSessionExport")
	}
}

func TestPartitionExportMainWiresSessionExport(t *testing.T) {
	src := readSource(t, "main.go")
	if !strings.Contains(src, `"/api/partition/session-export"`) {
		t.Fatal("main.go missing HandleFunc /api/partition/session-export")
	}
	if !strings.Contains(src, "apiPartitionSessionExport") {
		t.Fatal("main.go missing apiPartitionSessionExport wiring")
	}
}

func TestPartitionExportUnsealRoundTrip(t *testing.T) {
	payload := map[string]any{"v": 3, "cookies": []map[string]any{{"name": "n", "value": "v"}}}
	blob, keyB64, _, plain := makeTestShare(t, payload)
	got, err := partitionUnsealShare(blob, keyB64)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(plain) {
		t.Fatalf("round-trip mismatch: %s vs %s", got, plain)
	}
	// Wrong key must fail closed.
	badKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if _, err := partitionUnsealShare(blob, badKey); err == nil {
		t.Fatal("wrong key opened the share")
	}
}

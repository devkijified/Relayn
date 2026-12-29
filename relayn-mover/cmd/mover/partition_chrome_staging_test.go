//go:build !windows

package main

// Guard + behaviour tests for THE PARTITION Chrome-staging slice.
// BASE: build stamp 202610281609, commit d86e185.
//
// Named fences from from-claude-chrome-staging-go:
//   - staging only stages the Partition profile (never a live browser profile)
//   - single-use enforcement (consume deletes; second staged read is 404)
//   - delete-after-success
//   - leave-and-name-reason on failure
// Plus: paste/confirm UI wires the EXISTING session-export endpoint; no
// second share-pull endpoint; EXT action is importPartitionSession (not
// the forbidden partition-session-export string); Limits stay cookie-jar
// only.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPartitionChromeStagingOnlySandboxProfile(t *testing.T) {
	a := newExportApp(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	machine := "host-173"
	profile := a.partitionChromeProfileDir(machine)
	if !a.partitionChromeProfileIsSandbox(machine, profile) {
		t.Fatalf("profile %q must sit inside the Partition sandbox", profile)
	}
	// A live browser profile path must be refused by the sandbox fence.
	live := filepath.Join("C:\\Users", "Owner", "AppData", "Local", "Google", "Chrome", "User Data")
	if a.partitionChromeProfileIsSandbox(machine, live) {
		t.Fatalf("live browser profile %q must NOT count as a Partition sandbox path", live)
	}
	// Source pin: launch builds --user-data-dir from partitionChromeProfileDir only.
	src := readSource(t, "partition_chrome_staging.go")
	if !strings.Contains(src, `"--user-data-dir=" + absProfile`) {
		t.Fatal("launch must pass --user-data-dir from the Partition profile only")
	}
	if !strings.Contains(src, "refused: Chrome profile path escaped the Partition sandbox") {
		t.Fatal("launch must refuse a profile path that escapes the sandbox")
	}
	// Never name a live AppData Chrome profile as a launch target.
	for _, forbidden := range []string{
		`AppData\\Local\\Google\\Chrome\\User Data`,
		`AppData/Local/Google/Chrome/User Data`,
		"CryptUnprotectData",
	} {
		if strings.Contains(src, forbidden) {
			t.Errorf("chrome-staging must not reference %q", forbidden)
		}
	}
	for i, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "//") {
			continue
		}
		if strings.Contains(line, "DPAPI") || strings.Contains(line, "CryptUnprotectData") {
			t.Errorf("partition_chrome_staging.go:%d must not call DPAPI / CryptUnprotectData: %s", i+1, trim)
		}
	}

}

func TestPartitionChromeSessionConsumeDeleteAfterSuccess(t *testing.T) {
	a := newExportApp(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	machine := "host-173"
	path := a.partitionExportStagedPath(machine)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"v":2,"requestId":"r1","machineId":"host-173","accountId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","cookieCount":1,"cookies":[{"name":"n","value":"v","domain":".example.com","path":"/"}]}`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"machineId": machine, "ok": true})
	req := httptest.NewRequest("POST", "/api/partition/session-consume", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	a.apiPartitionSessionConsume(rr, req)
	if rr.Code != 200 {
		t.Fatalf("consume success status = %d body %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if out["deleted"] != true {
		t.Fatalf("consume success must report deleted=true, got %v", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("delivered session file must be deleted after success; stat err=%v", err)
	}
}

func TestPartitionChromeSessionConsumeLeaveAndNameReasonOnFailure(t *testing.T) {
	a := newExportApp(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	machine := "host-173"
	path := a.partitionExportStagedPath(machine)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"v":2,"cookies":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reason := "no cookies could be written: sid: refused"
	raw, _ := json.Marshal(map[string]any{"machineId": machine, "ok": false, "reason": reason})
	req := httptest.NewRequest("POST", "/api/partition/session-consume", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	a.apiPartitionSessionConsume(rr, req)
	if rr.Code != 200 {
		t.Fatalf("consume failure status = %d body %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if out["deleted"] != false {
		t.Fatalf("consume failure must leave the file (deleted=false), got %v", out)
	}
	if out["reason"] != reason {
		t.Fatalf("consume failure must echo the named reason, got %v", out["reason"])
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("delivered session file must remain after failure: %v", err)
	}
	reasonPath := path + ".last-failure.txt"
	got, err := os.ReadFile(reasonPath)
	if err != nil {
		t.Fatalf("failure reason file missing: %v", err)
	}
	if !strings.Contains(string(got), reason) {
		t.Fatalf("failure reason file %q does not name %q", got, reason)
	}
}

func TestPartitionChromeSessionStagedSingleUseViaConsume(t *testing.T) {
	// Single-use of the local delivered file: after a successful consume the
	// next staged GET is 404. (The child-share single-use at pull remains
	// owned by session-export; this pins the local-file half.)
	a := newExportApp(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	machine := "host-173"
	path := a.partitionExportStagedPath(machine)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"v":2,"requestId":"r1","machineId":"host-173","accountId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","cookieCount":1,"cookies":[{"name":"n","value":"v"}]}`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	req1 := httptest.NewRequest("GET", "/api/partition/session-staged?machineId="+machine, nil)
	rr1 := httptest.NewRecorder()
	a.apiPartitionSessionStaged(rr1, req1)
	if rr1.Code != 200 {
		t.Fatalf("staged GET before consume = %d %s", rr1.Code, rr1.Body.String())
	}
	raw, _ := json.Marshal(map[string]any{"machineId": machine, "ok": true})
	reqC := httptest.NewRequest("POST", "/api/partition/session-consume", strings.NewReader(string(raw)))
	reqC.Header.Set("Content-Type", "application/json")
	rrC := httptest.NewRecorder()
	a.apiPartitionSessionConsume(rrC, reqC)
	if rrC.Code != 200 {
		t.Fatalf("consume = %d %s", rrC.Code, rrC.Body.String())
	}
	req2 := httptest.NewRequest("GET", "/api/partition/session-staged?machineId="+machine, nil)
	rr2 := httptest.NewRecorder()
	a.apiPartitionSessionStaged(rr2, req2)
	if rr2.Code != 404 {
		t.Fatalf("staged GET after consume must be 404, got %d %s", rr2.Code, rr2.Body.String())
	}
}

func TestPartitionChromeStagingUsesExistingSessionExport(t *testing.T) {
	// Paste/confirm must go through the EXISTING session-export endpoint.
	// No second share-pull endpoint may appear.
	ui := readSource(t, "ui.go")
	if !strings.Contains(ui, "/api/partition/session-export") {
		t.Fatal("ui.go paste/confirm must call /api/partition/session-export")
	}
	if !strings.Contains(ui, "partitionConfirmSessionDelivery") {
		t.Fatal("ui.go lost partitionConfirmSessionDelivery")
	}
	if !strings.Contains(ui, "partitionLaunchChrome") {
		t.Fatal("ui.go lost partitionLaunchChrome")
	}
	src := readSource(t, "partition_chrome_staging.go")
	for _, bad := range []string{
		"/api/share/",
		"partitionUnsealShare",
		"parsePartitionExportEnvelope",
	} {
		if strings.Contains(src, bad) {
			t.Errorf("chrome-staging must not re-implement share pull (%q); use session-export", bad)
		}
	}
	main := readSource(t, "main.go")
	for _, want := range []string{
		`"/api/partition/chrome/launch"`,
		`"/api/partition/chrome/import-ui"`,
		`"/api/partition/session-staged"`,
		`"/api/partition/session-consume"`,
		`"/api/partition/session-export"`,
	} {
		if !strings.Contains(main, want) {
			t.Errorf("main.go missing HandleFunc %s", want)
		}
	}
}

func TestPartitionChromeStagingEXTImportAction(t *testing.T) {
	bg := readSourceFlexible(t,
		filepath.Join("..", "..", "..", "extension", "background.js"),
		filepath.Join("..", "..", "..", "..", "extension", "background.js"),
		// Workspace-tree layout: the EXT source of truth is the repo asset.
		filepath.Join("..", "..", "..", "relayn-git", "services", "server", "assets", "ext", "background.js"),
	)
	if !strings.Contains(bg, "importPartitionSession") {
		t.Fatal("extension/background.js must gain importPartitionSession for Chrome-staging")
	}
	if strings.Contains(bg, "partition-session-export") {
		t.Fatal("background.js must not contain partition-session-export (Viewer owns that path; action name is importPartitionSession)")
	}
	if !strings.Contains(bg, "session-consume") || !strings.Contains(bg, "session-staged") {
		t.Fatal("importPartitionSession must call session-staged and session-consume")
	}
	if !strings.Contains(bg, "Cookie jar only") && !strings.Contains(bg, "cookie jar only") {
		t.Fatal("EXT import must keep the cookie-jar-only Limits honest in its status text")
	}
	cj := readSourceFlexible(t,
		filepath.Join("..", "..", "..", "extension", "content.js"),
		filepath.Join("..", "..", "..", "..", "extension", "content.js"),
		// Workspace-tree layout: the EXT source of truth is the repo asset.
		filepath.Join("..", "..", "..", "relayn-git", "services", "server", "assets", "ext", "content.js"),
	)
	if !strings.Contains(cj, "importPartitionSession") {
		t.Fatal("content.js must wire the import-ui Confirm button to importPartitionSession")
	}
}

func TestPartitionChromeImportUIServesConfirm(t *testing.T) {
	a := newExportApp(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	machine := "host-173"
	req := httptest.NewRequest("GET", "/api/partition/chrome/import-ui?machineId="+machine, nil)
	rr := httptest.NewRecorder()
	a.apiPartitionChromeImportUI(rr, req)
	if rr.Code != 200 {
		t.Fatalf("import-ui status = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "ptImportConfirm") {
		t.Fatal("import-ui must expose #ptImportConfirm")
	}
	if !strings.Contains(body, "Cookie jar only") && !strings.Contains(body, "cookie jar only") {
		// page may say "localStorage and IndexedDB are not restored"
		if !strings.Contains(body, "localStorage") {
			t.Fatal("import-ui must keep Limits honest")
		}
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	if rr.Code != http.StatusOK {
		t.Fatal("unreachable")
	}
}

func TestPartitionChromeLaunchRefusesWithoutChrome(t *testing.T) {
	// When no Chrome binary is on PATH / known locations, launch must
	// refuse by name (409) rather than inventing a silent path.
	a := newExportApp(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	// Force an empty PATH-ish environment by relying on partitionChromeExe
	// finding nothing in this Linux sandbox unless chrome is installed.
	if partitionChromeExe() != "" {
		t.Skip("Chrome is installed in this environment; refusal path not exercised")
	}
	raw, _ := json.Marshal(map[string]any{"machineId": "host-173"})
	req := httptest.NewRequest("POST", "/api/partition/chrome/launch", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	a.apiPartitionChromeLaunch(rr, req)
	if rr.Code != 409 {
		t.Fatalf("launch without Chrome must be 409, got %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Chrome was not found") {
		t.Fatalf("refusal must name Chrome-not-found, got %s", rr.Body.String())
	}
	// Profile dir may have been prepared; it must still be under the sandbox.
	profile := a.partitionChromeProfileDir("host-173")
	if !a.partitionChromeProfileIsSandbox("host-173", profile) {
		t.Fatal("even a refused launch must only touch the sandbox profile path")
	}
}

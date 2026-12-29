package main

// The anchor's proofs at the seams: the download verification
// (stamp equality, foreign-account refusal, role refusal), the
// one-shot updater's swap and rollback discipline driven
// through a fake platform driver, and the command executors
// against a fake cloud (gate refusals, staging, the updater
// handoff, sibling placement).

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"relayn-mover/internal/config"
)

// fakeBuildBytes builds a stand-in role binary: padding, one
// embedded stamp string, and the account overlay the real
// machinery appends.
func fakeBuildBytes(t *testing.T, stamp, account, role string) []byte {
	t.Helper()
	cfg := config.Defaults()
	cfg.Account.ID = account
	cfg.Role = role
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	base := []byte("FAKE-BINARY-PADDING " + stamp + " MORE-PADDING")
	return config.AppendOverlay(base, raw)
}

func anchorTestCfg(t *testing.T, srvURL string) config.Config {
	cfg := config.Defaults()
	cfg.Account.ID = "acct-anchor-test"
	cfg.Role = "host"
	cfg.App.DataDir = t.TempDir()
	cfg.Server.URL = srvURL
	return cfg
}

func TestVerifyFetchedBuild(t *testing.T) {
	cfg := config.Defaults()
	cfg.Account.ID = "acct-anchor-test"
	good := fakeBuildBytes(t, "202601020000", "acct-anchor-test", "host")

	stamp, err := verifyFetchedBuild(good, int64(len(good)), "202601020000", "host", cfg)
	if err != nil || stamp != "202601020000" {
		t.Fatalf("good build: stamp %q err %v", stamp, err)
	}
	// No commanded stamp: the build's own stamp is the record.
	if stamp, err := verifyFetchedBuild(good, 0, "", "host", cfg); err != nil || stamp != "202601020000" {
		t.Fatalf("uncommanded stamp: stamp %q err %v", stamp, err)
	}
	// Size lie.
	if _, err := verifyFetchedBuild(good, int64(len(good))+5, "202601020000", "host", cfg); err == nil ||
		!strings.Contains(err.Error(), "declared") {
		t.Fatalf("size mismatch: err %v", err)
	}
	// Wrong stamp, refused by name.
	if _, err := verifyFetchedBuild(good, 0, "202601030000", "host", cfg); err == nil ||
		!strings.Contains(err.Error(), "not the commanded stamp 202601030000") {
		t.Fatalf("stamp mismatch: err %v", err)
	}
	// Foreign account, refused by name.
	foreign := fakeBuildBytes(t, "202601020000", "acct-someone-else", "host")
	if _, err := verifyFetchedBuild(foreign, 0, "202601020000", "host", cfg); err == nil ||
		!strings.Contains(err.Error(), "foreign") ||
		!strings.Contains(err.Error(), "acct-someone-else") {
		t.Fatalf("foreign account: err %v", err)
	}
	// Wrong role, refused by name.
	viewer := fakeBuildBytes(t, "202601020000", "acct-anchor-test", "viewer")
	if _, err := verifyFetchedBuild(viewer, 0, "202601020000", "host", cfg); err == nil ||
		!strings.Contains(err.Error(), "not the host build") {
		t.Fatalf("role mismatch: err %v", err)
	}
	// No stamp at all.
	raw, _ := json.Marshal(cfg)
	unstamped := config.AppendOverlay([]byte("no stamp bytes here"), raw)
	if _, err := verifyFetchedBuild(unstamped, 0, "", "host", cfg); err == nil ||
		!strings.Contains(err.Error(), "no build stamp") {
		t.Fatalf("unstamped: err %v", err)
	}
	// No overlay.
	if _, err := verifyFetchedBuild([]byte("pad 202601020000 pad"), 0, "202601020000", "host", cfg); err == nil ||
		!strings.Contains(err.Error(), "no account overlay") {
		t.Fatalf("no overlay: err %v", err)
	}
}

// ---------- the updater at its platform seam ----------

type fakeAnchorSys struct {
	mu        sync.Mutex
	stopped   bool // WaitStopped answer
	running   bool
	startErr  error
	proof     bool // whether Start arranges the alive marker
	handoff   *anchorHandoff
	stopCalls int
}

func (f *fakeAnchorSys) WaitStopped(h *anchorHandoff, timeout time.Duration) bool {
	return f.stopped
}

func (f *fakeAnchorSys) Start(h *anchorHandoff) error {
	f.mu.Lock()
	f.handoff = h
	f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.mu.Lock()
	f.running = true
	f.mu.Unlock()
	if f.proof {
		go func() {
			time.Sleep(150 * time.Millisecond)
			raw, _ := json.Marshal(anchorAlive{
				Stamp: h.ToStamp, MachineID: "m-test",
				At: time.Now().UTC().Format(time.RFC3339),
			})
			_ = os.WriteFile(h.alivePath(), raw, 0o644)
		}()
	}
	return nil
}

func (f *fakeAnchorSys) Stop(h *anchorHandoff) error {
	f.mu.Lock()
	f.stopCalls++
	f.running = false
	f.mu.Unlock()
	return nil
}

func (f *fakeAnchorSys) Running(h *anchorHandoff) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

func anchorHandoffFixture(t *testing.T, sys anchorSys) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	anchorDir := filepath.Join(dir, "anchor")
	if err := os.MkdirAll(anchorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "guard.exe")
	oldBytes := []byte("OLD-GUARD 202601010000 BYTES")
	if err := os.WriteFile(target, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(anchorDir, "stage-host-202601020000.exe")
	newBytes := fakeBuildBytes(t, "202601020000", "acct-anchor-test", "host")
	if err := os.WriteFile(staged, newBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	h := anchorHandoff{
		Action: "update", Role: "host",
		TargetPath: target, StagedPath: staged, PrevPath: target + ".prev",
		FromStamp: "202601010000", ToStamp: "202601020000",
		DataDir: dir, AnchorDir: anchorDir, Mode: "process",
		ServiceName: "RelaynMover", PID: 4242, ProofWaitSec: 3,
	}
	raw, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	hpath := filepath.Join(anchorDir, "handoff.json")
	if err := os.WriteFile(hpath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	oldSysFor := anchorSysFor
	anchorSysFor = func(*anchorHandoff) anchorSys { return sys }
	t.Cleanup(func() { anchorSysFor = oldSysFor })
	return hpath, target, anchorDir
}

func TestAnchorUpdaterHappySwap(t *testing.T) {
	sys := &fakeAnchorSys{stopped: true, proof: true}
	hpath, target, anchorDir := anchorHandoffFixture(t, sys)
	if code := runAnchorUpdater(hpath); code != 0 {
		t.Fatalf("updater exit %d, want 0", code)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "202601020000") {
		t.Fatalf("target does not carry the new build: %q", got[:24])
	}
	if _, err := os.Stat(target + ".prev"); !os.IsNotExist(err) {
		t.Fatalf(".prev should be cleaned after a proven update, stat err %v", err)
	}
	if _, err := os.Stat(hpath); !os.IsNotExist(err) {
		t.Fatalf("handoff should be removed after a proven update")
	}
	st, ok := loadAnchorState(anchorDir)
	if !ok || st.Outcome != "updated" || st.ToStamp != "202601020000" {
		t.Fatalf("state = %+v ok=%v, want outcome updated to the new stamp", st, ok)
	}
}

func TestAnchorUpdaterRollsBackWithoutProof(t *testing.T) {
	sys := &fakeAnchorSys{stopped: true, proof: false}
	hpath, target, anchorDir := anchorHandoffFixture(t, sys)
	if code := runAnchorUpdater(hpath); code != 1 {
		t.Fatalf("updater exit %d, want 1 (rolled back)", code)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "OLD-GUARD 202601010000 BYTES" {
		t.Fatalf("target should hold the previous build again, got %q", got)
	}
	if _, err := os.Stat(target + ".failed"); err != nil {
		t.Fatalf("the failed build should be kept aside: %v", err)
	}
	st, ok := loadAnchorState(anchorDir)
	if !ok || st.Outcome != "rolled back" {
		t.Fatalf("state = %+v ok=%v, want outcome rolled back", st, ok)
	}
	if !sys.Running(&anchorHandoff{}) {
		t.Fatalf("the previous guard should be running again after rollback")
	}
}

func TestAnchorUpdaterRollsBackOnStartFailure(t *testing.T) {
	sys := &fakeAnchorSys{stopped: true, startErr: fmt.Errorf("the service binary is missing")}
	hpath, target, anchorDir := anchorHandoffFixture(t, sys)
	if code := runAnchorUpdater(hpath); code != 1 {
		t.Fatalf("updater exit %d, want 1", code)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "OLD-GUARD 202601010000 BYTES" {
		t.Fatalf("target should hold the previous build again, got %q", got)
	}
	st, ok := loadAnchorState(anchorDir)
	if !ok || st.Outcome != "rolled back" || !strings.Contains(st.Detail, "could not be started") {
		t.Fatalf("state = %+v ok=%v, want a rolled-back state naming the start failure", st, ok)
	}
}

func TestAnchorUpdaterAbortsWhenGuardStaysUp(t *testing.T) {
	sys := &fakeAnchorSys{stopped: false}
	hpath, target, anchorDir := anchorHandoffFixture(t, sys)
	if code := runAnchorUpdater(hpath); code != 1 {
		t.Fatalf("updater exit %d, want 1", code)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "OLD-GUARD 202601010000 BYTES" {
		t.Fatalf("an aborted update must not touch the target, got %q", got)
	}
	st, ok := loadAnchorState(anchorDir)
	if !ok || st.Outcome != "failed" || !strings.Contains(st.Detail, "did not stop") {
		t.Fatalf("state = %+v ok=%v, want the abort recorded", st, ok)
	}
}

// ---------- the executors against a fake cloud ----------

type fakeAnchorCloud struct {
	mu      sync.Mutex
	bodies  map[string][]byte
	builds  map[string][]byte // role -> bytes served at /api/headless/build
	refuse  map[string]int    // role -> status override
}

func (f *fakeAnchorCloud) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		if f.bodies == nil {
			f.bodies = map[string][]byte{}
		}
		f.bodies[r.URL.Path] = body
		f.mu.Unlock()
		if r.Method == "GET" && r.URL.Path == "/api/headless/build" {
			role := r.URL.Query().Get("role")
			if code, bad := f.refuse[role]; bad {
				w.WriteHeader(code)
				_, _ = io.WriteString(w, `{"error":"license revoked"}`)
				return
			}
			data := f.builds[role]
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Build-Stamp", config.ExtractBuildStamp(data))
			w.Header().Set("X-Build-Size", fmt.Sprint(len(data)))
			_, _ = w.Write(data)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
}

func (f *fakeAnchorCloud) result(t *testing.T, cmdID string) map[string]any {
	t.Helper()
	raw := f.bodies["/api/headless/commands/"+cmdID+"/result"]
	if len(raw) == 0 {
		t.Fatalf("no result posted for %s (paths: %v)", cmdID, f.bodies)
	}
	var wrapped struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		t.Fatalf("result body %s: %v", raw, err)
	}
	return wrapped.Result
}

func anchorRunner(t *testing.T, cfg config.Config) *hlRunner {
	t.Helper()
	r := newHLRunner(newApp(cfg))
	r.client.setCreds("m-anchor", "secret-anchor")
	return r
}

func signedAnchorCmd(t *testing.T, id, typ, payload string) hlCommand {
	t.Helper()
	cmd := hlCommand{ID: id, Type: typ, Payload: json.RawMessage(payload)}
	sig, err := signCommand("secret-anchor", cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Signature = sig
	return cmd
}

func TestExecAnchorUpdateStagesAndHandsOff(t *testing.T) {
	const stamp = "202601020000"
	fc := &fakeAnchorCloud{builds: map[string][]byte{
		"host": fakeBuildBytes(t, stamp, "acct-anchor-test", "host"),
	}}
	srv := fc.server(t)
	defer srv.Close()
	cfg := anchorTestCfg(t, srv.URL)
	r := anchorRunner(t, cfg)

	var spawnedHandoff string
	oldSpawn := spawnAnchorUpdater
	spawnAnchorUpdater = func(exe, handoffPath string) error {
		spawnedHandoff = handoffPath
		return nil
	}
	defer func() { spawnAnchorUpdater = oldSpawn }()
	stopped := make(chan struct{})
	r.stopFn = func() { close(stopped) }

	cmd := signedAnchorCmd(t, "cmd-upd", "anchor-update", `{"stamp":"`+stamp+`"}`)
	r.execute(cmd)

	res := fc.result(t, "cmd-upd")
	if res["status"] != "updating" || res["toStamp"] != stamp {
		t.Fatalf("result = %v, want status updating to %s", res, stamp)
	}
	if spawnedHandoff == "" {
		t.Fatalf("the updater was never spawned")
	}
	raw, err := os.ReadFile(spawnedHandoff)
	if err != nil {
		t.Fatal(err)
	}
	var h anchorHandoff
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	if h.ToStamp != stamp || h.Action != "update" || h.Role != "host" {
		t.Fatalf("handoff = %+v", h)
	}
	staged, err := os.ReadFile(h.StagedPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(staged) != string(fc.builds["host"]) {
		t.Fatalf("staged bytes differ from the served build")
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatalf("the engine never asked its loop to stop")
	}
	st, ok := loadAnchorState(r.anchorDir())
	if !ok || st.Outcome != "updating" {
		t.Fatalf("state = %+v ok=%v, want updating", st, ok)
	}
}

func TestExecAnchorUpdateRefusals(t *testing.T) {
	const stamp = "202601020000"
	fc := &fakeAnchorCloud{builds: map[string][]byte{
		"host": fakeBuildBytes(t, stamp, "acct-anchor-test", "host"),
	}}
	srv := fc.server(t)
	defer srv.Close()

	// Unsigned: refused, nothing staged.
	cfg := anchorTestCfg(t, srv.URL)
	r := anchorRunner(t, cfg)
	r.execute(hlCommand{ID: "cmd-unsigned", Type: "anchor-update",
		Payload: json.RawMessage(`{"stamp":"` + stamp + `"}`)})
	res := fc.result(t, "cmd-unsigned")
	if res["status"] != "refused" {
		t.Fatalf("unsigned result = %v, want refused", res)
	}

	// Disabled in config: the one plain refusal.
	cfg2 := anchorTestCfg(t, srv.URL)
	cfg2.Anchor.Enabled = false
	r2 := anchorRunner(t, cfg2)
	cmd := signedAnchorCmd(t, "cmd-off", "anchor-update", `{"stamp":"`+stamp+`"}`)
	r2.execute(cmd)
	res = fc.result(t, "cmd-off")
	if !strings.Contains(fmt.Sprint(res["error"]), "anchor is turned off") {
		t.Fatalf("disabled result = %v, want the anchor-disabled refusal", res)
	}

	// Wrong role build: the anchor lives on the Host.
	cfg3 := anchorTestCfg(t, srv.URL)
	cfg3.Role = "mover"
	r3 := anchorRunner(t, cfg3)
	cmd = signedAnchorCmd(t, "cmd-role", "anchor-update", `{"stamp":"`+stamp+`"}`)
	r3.execute(cmd)
	res = fc.result(t, "cmd-role")
	if res["status"] != "refused" || !strings.Contains(fmt.Sprint(res["error"]), "Host build") {
		t.Fatalf("wrong-role result = %v, want the Host-only refusal", res)
	}

	// Stamp mismatch on the download: refused by name.
	fc.builds["host"] = fakeBuildBytes(t, "202601050000", "acct-anchor-test", "host")
	cfg4 := anchorTestCfg(t, srv.URL)
	r4 := anchorRunner(t, cfg4)
	cmd = signedAnchorCmd(t, "cmd-mismatch", "anchor-update", `{"stamp":"`+stamp+`"}`)
	r4.execute(cmd)
	res = fc.result(t, "cmd-mismatch")
	if res["status"] != "refused" || !strings.Contains(fmt.Sprint(res["error"]), "not the commanded stamp") {
		t.Fatalf("mismatch result = %v, want the stamp refusal", res)
	}

	// Server refuses the download (license): a named failure.
	fc.refuse = map[string]int{"host": 403}
	cfg5 := anchorTestCfg(t, srv.URL)
	r5 := anchorRunner(t, cfg5)
	cmd = signedAnchorCmd(t, "cmd-403", "anchor-update", `{"stamp":"`+stamp+`"}`)
	r5.execute(cmd)
	res = fc.result(t, "cmd-403")
	if res["status"] != "failed" || !strings.Contains(fmt.Sprint(res["error"]), "could not be downloaded") {
		t.Fatalf("download-refused result = %v, want the named failure", res)
	}
}

func TestExecAnchorUpdateAlreadyCurrent(t *testing.T) {
	old := buildStamp
	buildStamp = "202601020000"
	defer func() { buildStamp = old }()
	fc := &fakeAnchorCloud{builds: map[string][]byte{}}
	srv := fc.server(t)
	defer srv.Close()
	cfg := anchorTestCfg(t, srv.URL)
	r := anchorRunner(t, cfg)
	cmd := signedAnchorCmd(t, "cmd-same", "anchor-update", `{"stamp":"202601020000"}`)
	r.execute(cmd)
	res := fc.result(t, "cmd-same")
	if res["status"] != "done" {
		t.Fatalf("same-stamp result = %v, want done (already current)", res)
	}
}

func TestExecAnchorDeliverPlacesSibling(t *testing.T) {
	const stamp = "202601020000"
	viewer := fakeBuildBytes(t, stamp, "acct-anchor-test", "viewer")
	fc := &fakeAnchorCloud{builds: map[string][]byte{"viewer": viewer}}
	srv := fc.server(t)
	defer srv.Close()
	cfg := anchorTestCfg(t, srv.URL)
	r := anchorRunner(t, cfg)
	cmd := signedAnchorCmd(t, "cmd-del", "anchor-deliver", `{"role":"viewer","stamp":"`+stamp+`"}`)
	r.execute(cmd)
	res := fc.result(t, "cmd-del")
	if res["status"] != "done" || res["role"] != "viewer" {
		t.Fatalf("deliver result = %v, want done for viewer", res)
	}
	placed, err := os.ReadFile(filepath.Join(r.suiteDir(), "viewer.exe"))
	if err != nil {
		t.Fatalf("suite placement missing: %v", err)
	}
	if string(placed) != string(viewer) {
		t.Fatalf("placed bytes differ from the served build")
	}
	st, ok := loadAnchorState(r.anchorDir())
	if !ok || st.Outcome != "delivered" || st.Role != "viewer" {
		t.Fatalf("state = %+v ok=%v, want a delivered viewer deed", st, ok)
	}
	logRaw, err := os.ReadFile(filepath.Join(r.anchorDir(), "anchor.log"))
	if err != nil || !strings.Contains(string(logRaw), "delivered") {
		t.Fatalf("anchor log should record the deed: %v %q", err, logRaw)
	}
}

func TestExecAnchorDeliverRefusesForeignBuild(t *testing.T) {
	const stamp = "202601020000"
	fc := &fakeAnchorCloud{builds: map[string][]byte{
		"viewer": fakeBuildBytes(t, stamp, "acct-someone-else", "viewer"),
	}}
	srv := fc.server(t)
	defer srv.Close()
	cfg := anchorTestCfg(t, srv.URL)
	r := anchorRunner(t, cfg)
	cmd := signedAnchorCmd(t, "cmd-foreign", "anchor-deliver", `{"role":"viewer","stamp":"`+stamp+`"}`)
	r.execute(cmd)
	res := fc.result(t, "cmd-foreign")
	if res["status"] != "refused" || !strings.Contains(fmt.Sprint(res["error"]), "foreign") {
		t.Fatalf("foreign deliver result = %v, want the foreign refusal", res)
	}
	if _, err := os.Stat(filepath.Join(r.suiteDir(), "viewer.exe")); !os.IsNotExist(err) {
		t.Fatalf("a foreign build must never be placed")
	}
}

func TestAnchorStateRidesEnrollAndHeartbeat(t *testing.T) {
	fc := &fakeAnchorCloud{builds: map[string][]byte{}}
	srv := fc.server(t)
	defer srv.Close()
	cfg := anchorTestCfg(t, srv.URL)
	// A deed recorded before this process started (a previous
	// instance's update): the runner loads it and reports it.
	writeAnchorStateFile(filepath.Join(cfg.App.DataDir, "anchor"), anchorState{
		Action: "update", Role: "host", FromStamp: "202601010000",
		ToStamp: "202601020000", Outcome: "updated",
		Detail: "The Host updated itself.", At: "2026-01-02T00:00:00Z",
	})
	r := anchorRunner(t, cfg)
	if snap := r.anchorSnapshot(); snap == nil || snap.Outcome != "updated" {
		t.Fatalf("snapshot = %+v, want the loaded deed", snap)
	}
	if !r.anchorCapable() {
		t.Fatalf("a host with the anchor enabled must report the capability")
	}
	if r.capabilities()["anchor"] != true {
		t.Fatalf("capabilities = %v, want anchor true", r.capabilities())
	}
}

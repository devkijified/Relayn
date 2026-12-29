package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"relayn-mover/internal/config"
)

// The signature contract, pinned: canonical JSON of {id, type,
// payload} with keys sorted at every level and no whitespace,
// HMAC-SHA256 keyed by the raw machineSecret string, lowercase
// hex. The golden string below is the exact byte sequence the
// server signs; the Python twin in tests/e2e.py produces the same
// bytes from json.dumps(sort_keys=True, separators=(",", ":")).
func TestCanonicalCommandJSON(t *testing.T) {
	cmd := hlCommand{
		ID:   "cmd-1",
		Type: "start",
		Payload: json.RawMessage(
			`{"moveName":"Test é","paths":["files/Music/a b.mp3","setup/git/.gitconfig"],"n":42}`),
	}
	payload, err := cmd.payloadObj()
	if err != nil {
		t.Fatal(err)
	}
	canon, err := canonicalJSON(map[string]any{"id": cmd.ID, "type": cmd.Type, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"cmd-1","payload":{"moveName":"Test é","n":42,"paths":["files/Music/a b.mp3","setup/git/.gitconfig"]},"type":"start"}`
	if string(canon) != want {
		t.Fatalf("canonical JSON:\n got %s\nwant %s", canon, want)
	}
}

func TestCanonicalEscaping(t *testing.T) {
	cmd := hlCommand{
		ID:      "c",
		Type:    "browse",
		Payload: json.RawMessage(`{"prefix":"a\"b\\c\nd\u0001e"}`),
	}
	payload, err := cmd.payloadObj()
	if err != nil {
		t.Fatal(err)
	}
	canon, err := canonicalJSON(map[string]any{"id": cmd.ID, "type": cmd.Type, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"c","payload":{"prefix":"a\"b\\c\nd\u0001e"},"type":"browse"}`
	if string(canon) != want {
		t.Fatalf("escaping:\n got %s\nwant %s", canon, want)
	}
}

func TestSignAndVerifyCommand(t *testing.T) {
	secret := "test-secret-0123456789abcdef"
	cmd := hlCommand{
		ID:      "cmd-9",
		Type:    "start",
		Payload: json.RawMessage(`{"moveName":"M","paths":["files/Documents/doc.txt"]}`),
	}
	sig, err := signCommand(secret, cmd)
	if err != nil {
		t.Fatal(err)
	}
	// Independent computation over the pinned canonical bytes.
	canon := `{"id":"cmd-9","payload":{"moveName":"M","paths":["files/Documents/doc.txt"]},"type":"start"}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canon))
	if sig != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("signature %s does not match independent HMAC over the golden canonical form", sig)
	}
	cmd.Signature = sig
	if !verifyCommandSignature(secret, cmd) {
		t.Fatal("a correctly signed command did not verify")
	}
	upper := cmd
	upper.Signature = strings.ToUpper(sig)
	if !verifyCommandSignature(secret, upper) {
		t.Fatal("an uppercase hex signature should verify")
	}
	tampered := cmd
	tampered.Payload = json.RawMessage(`{"moveName":"M","paths":["files/Documents/other.txt"]}`)
	if verifyCommandSignature(secret, tampered) {
		t.Fatal("a tampered payload verified")
	}
	if verifyCommandSignature("wrong-secret", cmd) {
		t.Fatal("a signature under another secret verified")
	}
	unsigned := cmd
	unsigned.Signature = ""
	if verifyCommandSignature(secret, unsigned) {
		t.Fatal("an unsigned command verified")
	}
}

// fakeHLCloud is a recording cloud double for the runner tests:
// it captures request bodies per path and answers enroll with a
// fresh secret. Safe for concurrent use: command handlers post
// their results from their own goroutines now.
type fakeHLCloud struct {
	mu       sync.Mutex
	bodies   map[string][]byte
	commands string // served once as the GET /api/headless/commands body
	served   bool
}

func (f *fakeHLCloud) body(path string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.bodies[path])
}

func (f *fakeHLCloud) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		if f.bodies == nil {
			f.bodies = map[string][]byte{}
		}
		f.bodies[r.URL.Path] = body
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/enroll") {
			_, _ = io.WriteString(w, `{"machineId":"m-test","machineSecret":"s-test"}`)
			return
		}
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/commands") {
			f.mu.Lock()
			serve := f.commands != "" && !f.served
			if serve {
				f.served = true
			}
			f.mu.Unlock()
			if serve {
				_, _ = io.WriteString(w, f.commands)
				return
			}
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
}

func testHLRunner(t *testing.T, cloudURL string) *hlRunner {
	t.Helper()
	cfg := config.Defaults()
	cfg.Account.ID = "acct-hl-test"
	cfg.App.DataDir = t.TempDir()
	cfg.Server.URL = cloudURL
	return newHLRunner(newApp(cfg))
}

// The run mode rides the enroll body: it is how the machine
// record learns whether this guard is the planted service or
// a temporary foreground copy, and the viewers' "Temporary
// mode" explainer hangs off it.
func TestEnrollCarriesRunMode(t *testing.T) {
	fc := &fakeHLCloud{}
	srv := fc.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.enroll()
	body := string(fc.bodies["/api/headless/enroll"])
	if !strings.Contains(body, `"runMode":"foreground"`) {
		t.Fatalf("enroll body %s does not carry the foreground run mode", body)
	}
	if r.client.secret != "s-test" {
		t.Fatalf("enroll did not adopt the returned secret, got %q", r.client.secret)
	}
}

// A panicking command handler becomes that command's named
// error result, and execute returns normally: the loop, and so
// the guard, survives any single command. The panic is forced
// honestly, by executing a desk-frame against a runner whose
// desk manager was never built (a nil dereference inside the
// handler, the same species as a crash in the platform
// backends).
func TestExecutePanicBecomesNamedResult(t *testing.T) {
	fc := &fakeHLCloud{}
	srv := fc.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.client.machineID = "m-test"
	r.client.secret = "s-test"
	r.desk = nil
	r.execute(hlCommand{ID: "cmd-panic", Type: "desk-frame", Payload: json.RawMessage(`{}`)})
	body := string(fc.bodies["/api/headless/commands/cmd-panic/result"])
	if !strings.Contains(body, "the desk-frame command failed on this machine") {
		t.Fatalf("panic result = %s, want the named desk-frame failure", body)
	}
}

// blockingDeskBackend is a desk backend whose Capture never
// returns until released: the wedged platform call, on purpose.
type blockingDeskBackend struct{ release chan struct{} }

func (b *blockingDeskBackend) Create(name string, size deskSize) error { return nil }
func (b *blockingDeskBackend) Destroy() error                          { return nil }
func (b *blockingDeskBackend) Capture(quality int) (deskFrame, error) {
	<-b.release
	return deskFrame{}, fmt.Errorf("capture released by the test")
}
func (b *blockingDeskBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	return deskWindowInfo{}, nil
}
func (b *blockingDeskBackend) Input(ev deskInputEvent) error   { return nil }
func (b *blockingDeskBackend) Windows() []deskWindowInfo       { return nil }
func (b *blockingDeskBackend) CloseApps() error                { return nil }

// A wedged command handler must not starve the heartbeat: the
// loop that once ran everything inline would have sat inside
// this Capture forever, heartbeating nothing, and the machine
// would have fallen offline while its process lived (the
// owner's 2026-10-27 live failure shape). Commands now execute
// off the loop lane, so pollCommands returns at once, the
// heartbeat still posts, and when the wedge clears the command
// completes with its named result.
func TestWedgedCommandDoesNotStarveHeartbeat(t *testing.T) {
	fc := &fakeHLCloud{commands: `[{"id":"cmd-block","type":"desk-frame","payload":{}}]`}
	srv := fc.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.client.machineID = "m-test"
	r.client.secret = "s-test"
	be := &blockingDeskBackend{release: make(chan struct{})}
	r.desk = &deskManager{
		cfg: config.Defaults().Desk, state: "live", backend: be,
		info: deskSessionInfo{SessionID: "desk-block", State: "live"},
	}

	done := make(chan struct{})
	go func() { r.pollCommands(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("pollCommands blocked behind the wedged desk-frame handler")
	}

	r.heartbeat()
	if !strings.Contains(fc.body("/api/headless/heartbeat"), `"runMode":"foreground"`) {
		t.Fatalf("heartbeat did not post while a command was wedged: %q", fc.body("/api/headless/heartbeat"))
	}

	close(be.release)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(fc.body("/api/headless/commands/cmd-block/result"), "capture background desktop") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("wedged command never posted its result after release: %q",
		fc.body("/api/headless/commands/cmd-block/result"))
}

// The unknown-machine detection keys on the servers' ACTUAL
// answer shapes, not a bare status: both servers answer a
// forgotten machine with 401 {"error":"machine auth failed"}
// (TS needMachine, Go cloud hlAuth), the operator enqueue
// path's 404 {"error":"machine not enrolled"} is recognised
// too, and a 401 carrying any other body (a missing account
// header, a missing machine header) must NOT trigger a
// re-enroll: re-enrolling cannot fix those.
func TestUnknownMachineDetection(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"ts shape", 401, `{"error":"machine auth failed"}`, true},
		{"go cloud shape", 401, `{"error":"machine auth failed"}`, true},
		{"operator not-enrolled shape", 404, `{"error":"machine not enrolled"}`, true},
		{"account header 401 is not this", 401, `{"error":"valid X-Account-Id header required"}`, false},
		{"machine headers 401 is not this", 401, `{"error":"X-Machine-Id and X-Machine-Secret required"}`, false},
		{"command not found 404 is not this", 404, `{"error":"command not found"}`, false},
		{"license refusal is not this", 403, `{"error":"LICENSE_REVOKED"}`, false},
		{"server error is not this", 500, `{"error":"boom"}`, false},
	}
	for _, tc := range cases {
		err := &hlHTTPError{Status: tc.status, Body: tc.body, msg: "x"}
		if got := isUnknownMachine(err); got != tc.want {
			t.Fatalf("%s: isUnknownMachine(%d %s) = %v, want %v", tc.name, tc.status, tc.body, got, tc.want)
		}
	}
	if isUnknownMachine(fmt.Errorf("dial tcp: connection refused")) {
		t.Fatal("a transport error must never read as unknown-machine")
	}
	if isUnknownMachine(nil) {
		t.Fatal("nil must never read as unknown-machine")
	}
}

// The command poll parser accepts BOTH response shapes: the
// documented bare array (the Go cloud, and the TS server after
// the 2026-10-27 contract fix) and the envelope the TS server
// wrongly shipped, whose decode failure killed every command
// against production while the machine looked alive. A future
// drift on either side must never kill polling again.
func TestParseCommandPollShapes(t *testing.T) {
	bare := `[{"id":"cmd-1","type":"scan","payload":{}}]`
	env := `{"commands":[{"id":"cmd-1","type":"scan","payload":{}}]}`
	for name, raw := range map[string]string{"bare": bare, "envelope": env} {
		cmds, err := parseCommandPoll([]byte(raw))
		if err != nil || len(cmds) != 1 || cmds[0].ID != "cmd-1" || cmds[0].Type != "scan" {
			t.Fatalf("%s shape: cmds=%+v err=%v", name, cmds, err)
		}
	}
	for name, raw := range map[string]string{"empty": ``, "array": `[]`, "envelope": `{"commands":[]}`} {
		cmds, err := parseCommandPoll([]byte(raw))
		if err != nil || len(cmds) != 0 {
			t.Fatalf("%s empty shape: cmds=%+v err=%v", name, cmds, err)
		}
	}
	if _, err := parseCommandPoll([]byte(`{"nope":1}`)); err == nil {
		t.Fatal("a garbage poll body must error, not silently read as no commands")
	}
}

// The poll itself, end to end against the envelope shape: the
// command is executed and its result posted, where the old
// bare-array-only decode dropped the response on the floor.
func TestPollAcceptsEnvelopeShape(t *testing.T) {
	fc := &fakeHLCloud{commands: `{"commands":[{"id":"cmd-env","type":"desk-frame","payload":{}}]}`}
	srv := fc.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.client.machineID = "m-test"
	r.client.secret = "s-test"
	r.pollCommands()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(fc.body("/api/headless/commands/cmd-env/result"), "no live background desktop session on this machine") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("envelope-polled command never posted its result: %q",
		fc.body("/api/headless/commands/cmd-env/result"))
}

// forgetfulCloud is the redeploy double: it can forget the
// machine mid-run (the in-memory registry wipe), after which
// every machine call answers the real unknown-machine shape
// until a fresh enroll lands.
type forgetfulCloud struct {
	mu        sync.Mutex
	enrolled  bool
	forgotten bool
	enrolls   int
	bodies    map[string][]byte
	posts     map[string]int
}

func (f *forgetfulCloud) postCount(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.posts[path]
}

func (f *forgetfulCloud) forget() {
	f.mu.Lock()
	f.forgotten = true
	f.mu.Unlock()
}

func (f *forgetfulCloud) enrollCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enrolls
}

func (f *forgetfulCloud) body(path string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.bodies[path])
}

func (f *forgetfulCloud) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		if f.bodies == nil {
			f.bodies = map[string][]byte{}
			f.posts = map[string]int{}
		}
		f.bodies[r.URL.Path] = body
		f.posts[r.URL.Path]++
		if strings.HasSuffix(r.URL.Path, "/enroll") {
			f.enrolled = true
			f.forgotten = false
			f.enrolls++
			secret := fmt.Sprintf("s-%d", f.enrolls)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"machineId":"m-test","machineSecret":"`+secret+`"}`)
			return
		}
		forgotten := f.forgotten || !f.enrolled
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if forgotten {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":"machine auth failed"}`)
			return
		}
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/commands") {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The orphaning fix, end to end at the runner level: the
// server forgets the machine mid-run (a redeploy), the next
// heartbeat meets the unknown-machine answer, and the runner
// re-enrolls ITSELF (same machine id, rotated secret) and
// resumes heartbeating, with no process restart and no human.
// The same run pins the session evidence on both enroll and
// heartbeat: an away (disconnected) user is reported as
// signed in, marked away, with the diagnostic counts.
func TestReenrollAfterServerForgets(t *testing.T) {
	fc := &forgetfulCloud{}
	srv := fc.server(t)
	defer srv.Close()
	cfg := config.Defaults()
	cfg.Account.ID = "acct-hl-test"
	cfg.App.DataDir = t.TempDir()
	cfg.Server.URL = srv.URL
	cfg.View.SimulateSessions = []config.SimSession{
		{User: "", Console: true, Active: true},
		{User: "Administrator", Active: false}, // disconnected: away
	}
	r := newHLRunner(newApp(cfg))
	r.client.machineID = "m-test"
	if err := r.enroll(); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	enrollBody := fc.body("/api/headless/enroll")
	for _, want := range []string{
		`"interactiveUser":"Administrator"`, `"interactiveAway":true`,
		`"users":1`, `"disconnected":1`, `"picked":2`, `"away":true`,
	} {
		if !strings.Contains(enrollBody, want) {
			t.Fatalf("enroll body %s missing %s", enrollBody, want)
		}
	}

	fc.forget()
	r.heartbeat() // meets the unknown-machine answer, kicks recovery
	waitFor(t, "the runner to re-enroll itself", func() bool { return fc.enrollCount() == 2 })
	if r.client.secretValue() != "s-2" {
		t.Fatalf("secret after recovery = %q, want the rotated s-2", r.client.secretValue())
	}
	r.heartbeat() // lands again under the fresh credentials
	hb := fc.body("/api/headless/heartbeat")
	for _, want := range []string{
		`"interactiveUser":"Administrator"`, `"interactiveAway":true`, `"users":1`,
	} {
		if !strings.Contains(hb, want) {
			t.Fatalf("heartbeat body %s missing %s", hb, want)
		}
	}
}

// Poll health: a failing poll sets the flag with the short
// operator reason, and the next heartbeat carries it, so the
// machine record stops dressing a deaf guard as peacefully
// idle. A successful poll clears it again.
func TestPollHealthTracksOutcome(t *testing.T) {
	fc := &forgetfulCloud{}
	srv := fc.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.client.machineID = "m-test"
	if err := r.enroll(); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	r.pollCommands() // healthy: the double serves []
	if ok, reason, _ := r.pollHealth(); !ok || reason != "" {
		t.Fatalf("poll health after a good poll = %v %q, want ok with no reason", ok, reason)
	}
	fc.forget()
	r.pollCommands() // the unknown-machine answer: a failed poll
	ok, reason, at := r.pollHealth()
	if ok || reason != "the server does not know this machine" || at.IsZero() {
		t.Fatalf("poll health after the wipe = %v %q at %v, want the named failure", ok, reason, at)
	}
	// The heartbeat after the failure carries the health, and
	// recovery (kicked by the failed poll) re-enrolls meanwhile.
	waitFor(t, "recovery re-enroll", func() bool { return fc.enrollCount() == 2 })
	r.heartbeat()
	if hb := fc.body("/api/headless/heartbeat"); !strings.Contains(hb, `"poll":{"at":"`) ||
		!strings.Contains(hb, `"error":"the server does not know this machine","ok":false`) {
		t.Fatalf("heartbeat does not carry the poll failure: %s", hb)
	}
	r.pollCommands() // healthy again under the fresh credentials
	if ok, reason, _ := r.pollHealth(); !ok || reason != "" {
		t.Fatalf("poll health after recovery = %v %q, want ok cleared", ok, reason)
	}
}

// A result post can be the only traffic after a wipe (a job
// finishing under a dead registry): it kicks the same recovery
// and the result is re-posted once the fresh credentials land,
// instead of being lost with the forgotten registry.
func TestPostResultReenrollAndRepost(t *testing.T) {
	fc := &forgetfulCloud{}
	srv := fc.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.client.machineID = "m-test"
	// Never enrolled with this double: the first post meets the
	// unknown-machine answer.
	r.postResult("cmd-lost", map[string]any{"status": "sent"})
	waitFor(t, "re-enroll after the rejected result post", func() bool { return fc.enrollCount() == 1 })
	// The double records even the rejected post's body, so the
	// proof of the re-post is the SECOND post to the same path.
	waitFor(t, "the result to be re-posted after recovery", func() bool {
		return fc.postCount("/api/headless/commands/cmd-lost/result") >= 2 &&
			strings.Contains(fc.body("/api/headless/commands/cmd-lost/result"), `"status":"sent"`)
	})
}

// The host diagnostics ride every heartbeat: the absolute
// host log path (Fault 4: the witness an operator can always
// find, anchored beside the exe) and the service DACL's
// derived state with its reason (Fault 3: a plant whose pin
// did not land is a fact on the machine's record, never only
// a line in a log nobody could find). A wire that silently
// dropped these fields would resurrect both faults' silence,
// so the carriage itself is pinned here.
func TestHeartbeatCarriesHostDiagnostics(t *testing.T) {
	fc := &fakeHLCloud{}
	srv := fc.server(t)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.client.machineID = "m-test"
	r.client.secret = "s-test"
	setServiceDACLStatus("default", "the plant's pin did not land (test)")
	defer setServiceDACLStatus("unknown", "not checked in this run")
	r.heartbeat()
	body := fc.body("/api/headless/heartbeat")
	if body == "" {
		t.Fatal("no heartbeat was posted")
	}
	wantLog := `"hostLogPath":"` + r.a.cfg.App.DataDir + string(os.PathSeparator) + `host.log"`
	for _, want := range []string{
		wantLog,
		`"serviceDacl":"default"`,
		`"serviceDaclDetail":"the plant's pin did not land (test)"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("heartbeat body %s missing %s", body, want)
		}
	}
}

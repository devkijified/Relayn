//go:build !windows

package main

// These tests drive the desk manager through the synthetic
// backend (backdesk_fake.go, also !windows): on Windows the
// manager would open a REAL private desktop, which is the
// production behaviour, not a test fixture. The protocol,
// lifecycle and fencing they pin are platform-neutral code.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"relayn-mover/internal/config"
)

// testDeskConfig is a Desk config with test-friendly values: no
// capture floor (every frame is a fresh capture), no scaling, a
// shell program in the launch list, idle TTL off unless a test
// turns it on.
func testDeskConfig() config.Desk {
	return config.Desk{
		Enabled: true, DesktopName: "RelaynDesk",
		Width: 640, Height: 400, JPEGQuality: 80,
		MaxDimension: 0, FrameFloorMs: 0, IdleTTLSec: 0,
		Launch: []string{"FakeShell"},
	}
}

func openTestManager(t *testing.T, cfg config.Desk) *deskManager {
	t.Helper()
	m := newDeskManager(cfg)
	info, windows, err := m.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if info.State != "live" || info.SessionID == "" {
		t.Fatalf("open info = %+v", info)
	}
	if len(windows) != len(cfg.Launch) {
		t.Fatalf("windows after open = %d, want %d (%v)", len(windows), len(cfg.Launch), windows)
	}
	return m
}

// The synthetic scene moves on every capture: two frames of the
// same session are never the same bytes, and the sequence and
// frames-served counters advance.
func TestDeskFramesChangeAndCount(t *testing.T) {
	m := openTestManager(t, testDeskConfig())
	defer m.end("admin")

	f1, err := m.frame()
	if err != nil {
		t.Fatalf("frame 1: %v", err)
	}
	f2, err := m.frame()
	if err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	d1, d2 := f1["data"].(string), f2["data"].(string)
	if d1 == "" || d1 == d2 {
		t.Fatalf("frames did not change across a scene change")
	}
	raw, err := base64.StdEncoding.DecodeString(d1)
	if err != nil || len(raw) < 2 || raw[0] != 0xFF || raw[1] != 0xD8 {
		t.Fatalf("frame payload is not a JPEG (err=%v)", err)
	}
	if f1["seq"].(uint64) >= f2["seq"].(uint64) {
		t.Fatalf("sequence did not advance: %v then %v", f1["seq"], f2["seq"])
	}
	if f2["framesServed"].(int) != 2 {
		t.Fatalf("framesServed = %v, want 2", f2["framesServed"])
	}
	if f1["width"].(int) != 640 || f1["height"].(int) != 400 {
		t.Fatalf("frame size = %vx%v, want 640x400", f1["width"], f1["height"])
	}
}

// Frame scaling honours MaxDimension on the longest edge.
func TestDeskFrameScaling(t *testing.T) {
	cfg := testDeskConfig()
	cfg.MaxDimension = 320
	m := openTestManager(t, cfg)
	defer m.end("admin")
	f, err := m.frame()
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	if f["width"].(int) != 320 || f["height"].(int) != 200 {
		t.Fatalf("scaled frame = %vx%v, want 320x200", f["width"], f["height"])
	}
}

// Empty Launch (config + open payload) still furnishes the desk
// with explorer.exe — the platform default shell named by the
// config.Desk.Launch comment. Without this, Open arrives as a
// blank private room and the admin must click Start desktop.
func TestDeskOpenEmptyLaunchDefaultsToExplorer(t *testing.T) {
	cfg := testDeskConfig()
	cfg.Launch = nil
	m := newDeskManager(cfg)
	info, windows, err := m.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer m.end("admin")
	if info.State != "live" {
		t.Fatalf("open info = %+v", info)
	}
	if len(windows) != 1 {
		t.Fatalf("windows after empty Launch open = %d, want 1 explorer.exe (%v)", len(windows), windows)
	}
	if windows[0].Program != "explorer.exe" || windows[0].Title != "explorer.exe" {
		t.Fatalf("default shell window = %+v, want program/title explorer.exe", windows[0])
	}
}

// Input events reach the backend strictly in order; text typed
// after a click lands in the clicked window, Backspace trims it.
func TestDeskInputOrderAndText(t *testing.T) {
	cfg := testDeskConfig()
	cfg.Launch = []string{"FakeTerm"}
	m := openTestManager(t, cfg)
	defer m.end("admin")

	// The launched window sits at (60,50) sized 380x260: click
	// inside it, then type.
	events := []deskInputEvent{
		{Kind: "move", X: 100, Y: 100},
		{Kind: "down", X: 100, Y: 100, Button: "left"},
		{Kind: "up", X: 100, Y: 100, Button: "left"},
		{Kind: "text", Text: "abc"},
		{Kind: "keydown", Key: "Backspace"},
	}
	applied, windows, err := m.input(events)
	if err != nil {
		t.Fatalf("input: %v", err)
	}
	if applied != len(events) {
		t.Fatalf("applied = %d, want %d", applied, len(events))
	}
	if len(windows) != 1 || windows[0].Text != "ab" {
		t.Fatalf("window text = %+v, want the clicked window holding \"ab\"", windows)
	}
	be, ok := m.backend.(*fakeDeskBackend)
	if !ok {
		t.Fatalf("backend is %T, want the synthetic backend", m.backend)
	}
	got := be.recordedInputs()
	if len(got) != len(events) {
		t.Fatalf("backend recorded %d events, want %d", len(got), len(events))
	}
	for i, want := range events {
		if got[i].Kind != want.Kind || got[i].X != want.X || got[i].Text != want.Text {
			t.Fatalf("event %d = %+v, want %+v (order must be exact)", i, got[i], want)
		}
	}
}

// The lifecycle state machine: one session at a time, ending is
// final, and nothing works after the end.
// A desktop whose FIRST capture fails must not open: the admin
// gets the specific reason in the open result instead of a live
// session whose frames never come, and the manager falls back
// to closed, ready to be opened again.
func TestDeskOpenFirstCaptureFailure(t *testing.T) {
	cfg := testDeskConfig()
	cfg.SimulateCaptureFailure = true
	m := newDeskManager(cfg)
	_, _, err := m.open(deskSize{}, nil)
	if err == nil || !strings.Contains(err.Error(), "first capture failed") {
		t.Fatalf("open error = %v, want a named first-capture failure", err)
	}
	if m.Live() {
		t.Fatal("manager must not be live after a failed open")
	}
	if _, err := m.frame(); err == nil {
		t.Fatal("frame after a failed open must fail")
	}
	// Still the same named failure on a retry, never "already
	// live": the failed open left no half-open session behind.
	if _, _, err := m.open(deskSize{}, nil); err == nil ||
		!strings.Contains(err.Error(), "first capture failed") {
		t.Fatalf("retry error = %v, want the first-capture failure again", err)
	}
}

func TestDeskLifecycle(t *testing.T) {
	m := newDeskManager(testDeskConfig())
	if _, err := m.frame(); err == nil {
		t.Fatal("frame before open must fail")
	}
	info1, _, err := m.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Reattach: a second open while live returns the same session
	// instead of "already live" (owner trial on 1110).
	info2, _, err := m.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("reattach open: %v", err)
	}
	if info2.SessionID != info1.SessionID || info2.State != "live" {
		t.Fatalf("reattach info = %+v, want same live session as %+v", info2, info1)
	}
	win, _, err := m.launch("FakePaint", nil)
	if err != nil || win.Program != "FakePaint" {
		t.Fatalf("launch = %+v, %v", win, err)
	}
	done, ok := m.end("admin")
	if !ok || done.State != "ended" || done.EndedBy != "admin" {
		t.Fatalf("end = %+v, ok=%v", done, ok)
	}
	if _, ok := m.end("admin"); ok {
		t.Fatal("a second end must report no live session")
	}
	if _, err := m.frame(); err == nil {
		t.Fatal("frame after end must fail")
	}
	if _, _, err := m.launch("FakePaint", nil); err == nil {
		t.Fatal("launch after end must fail")
	}
}

// The idle TTL ends a silent session on its own and the record
// says "idle", reported exactly once.
func TestDeskIdleTTL(t *testing.T) {
	cfg := testDeskConfig()
	cfg.IdleTTLSec = 30
	m := newDeskManager(cfg)
	if _, _, err := m.open(deskSize{}, nil); err != nil {
		t.Fatalf("open: %v", err)
	}
	t0 := time.Now()
	if m.tickIdle(t0.Add(10 * time.Second)) {
		t.Fatal("session ended before the TTL")
	}
	if !m.tickIdle(t0.Add(31 * time.Second)) {
		t.Fatal("session did not end at the TTL")
	}
	rep := m.takeEndedReport()
	if rep == nil || rep.EndedBy != "idle" || rep.State != "ended" {
		t.Fatalf("ended report = %+v", rep)
	}
	if m.takeEndedReport() != nil {
		t.Fatal("the idle end must be reported exactly once")
	}
}

// resultSink is the httptest cloud for runner-level desk tests:
// it records every command result the engine posts.
type resultSink struct {
	mu      sync.Mutex
	results map[string]map[string]any
}

func (s *resultSink) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/headless/commands/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 5 || parts[4] != "result" {
			w.WriteHeader(404)
			return
		}
		var body struct {
			Result map[string]any `json:"result"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		s.results[parts[3]] = body.Result
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":"true"}`))
	})
	return mux
}

func (s *resultSink) get(id string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.results[id]
}

// The desk-end fence, at the runner level: an unsigned or badly
// signed desk-end is refused and the session stays live; a
// correctly signed one ends it, and the record says the admin
// ended it. Nothing else the machine can receive ends a session.
func TestDeskEndSignatureFence(t *testing.T) {
	sink := &resultSink{results: map[string]map[string]any{}}
	srv := httptest.NewServer(sink.handler())
	defer srv.Close()

	cfg := config.Defaults()
	cfg.Server.URL = srv.URL
	cfg.Account.ID = "desk-test-account"
	cfg.Desk = testDeskConfig()
	a := newApp(cfg)
	r := newHLRunner(a)
	secret := "desk-test-secret-0123456789"
	r.client.machineID = "machine-desk-test"
	r.client.secret = secret

	r.execute(hlCommand{ID: "c-open", Type: "desk-open", Payload: json.RawMessage(`{}`)})
	openRes := sink.get("c-open")
	if openRes == nil || openRes["state"] != "live" {
		t.Fatalf("desk-open result = %v", openRes)
	}
	if !r.desk.Live() {
		t.Fatal("session not live after desk-open")
	}

	// Forged: no signature at all.
	r.execute(hlCommand{ID: "c-end-forged", Type: "desk-end", Payload: json.RawMessage(`{}`)})
	res := sink.get("c-end-forged")
	if res == nil || res["status"] != "refused" {
		t.Fatalf("unsigned desk-end result = %v, want refused", res)
	}
	if !r.desk.Live() {
		t.Fatal("an unsigned desk-end ended the session")
	}

	// Forged: a signature under the wrong secret.
	forged := hlCommand{ID: "c-end-wrong", Type: "desk-end", Payload: json.RawMessage(`{}`)}
	sig, err := signCommand("some-other-secret", forged)
	if err != nil {
		t.Fatal(err)
	}
	forged.Signature = sig
	r.execute(forged)
	res = sink.get("c-end-wrong")
	if res == nil || res["status"] != "refused" {
		t.Fatalf("wrongly signed desk-end result = %v, want refused", res)
	}
	if !r.desk.Live() {
		t.Fatal("a wrongly signed desk-end ended the session")
	}

	// A frame still flows after the refused ends.
	r.execute(hlCommand{ID: "c-frame", Type: "desk-frame", Payload: json.RawMessage(`{}`)})
	frameRes := sink.get("c-frame")
	if frameRes == nil || frameRes["data"] == nil {
		t.Fatalf("desk-frame after refused ends = %v", frameRes)
	}

	// The genuine article: signed with the machine secret.
	genuine := hlCommand{ID: "c-end", Type: "desk-end", Payload: json.RawMessage(`{}`)}
	sig, err = signCommand(secret, genuine)
	if err != nil {
		t.Fatal(err)
	}
	genuine.Signature = sig
	r.execute(genuine)
	res = sink.get("c-end")
	if res == nil || res["state"] != "ended" || res["endedBy"] != "admin" {
		t.Fatalf("signed desk-end result = %v, want ended by admin", res)
	}
	if r.desk.Live() {
		t.Fatal("session still live after a signed desk-end")
	}
	// And a frame after the end is an honest error, never a ghost.
	r.execute(hlCommand{ID: "c-frame2", Type: "desk-frame", Payload: json.RawMessage(`{}`)})
	if res := sink.get("c-frame2"); res == nil || res["error"] == nil {
		t.Fatalf("desk-frame after end = %v, want an error", res)
	}
}

// errWedgeReleased is the failure a released wedge fails
// with; its text is the test's own and appears nowhere in the
// product copy.
var errWedgeReleased = fmt.Errorf("the wedged create was released into failure (test)")

// wedgeBackend is a deskBackend whose Create blocks until the
// test releases it: the shape a wedged desktop takes (a backend
// call that never comes back).
type wedgeBackend struct {
	release chan struct{}
	err     error
}

func (b *wedgeBackend) Create(name string, size deskSize) error {
	<-b.release
	return b.err
}
func (b *wedgeBackend) Destroy() error { return nil }
func (b *wedgeBackend) Capture(quality int) (deskFrame, error) {
	return deskFrame{}, errWedgeReleased
}
func (b *wedgeBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	return deskWindowInfo{}, errWedgeReleased
}
func (b *wedgeBackend) Input(ev deskInputEvent) error { return errWedgeReleased }
func (b *wedgeBackend) Windows() []deskWindowInfo     { return []deskWindowInfo{} }
func (b *wedgeBackend) CloseApps() error              { return errWedgeReleased }

// The 2026-10-27 wedge law, at the manager level: while a desk
// open is stuck inside its backend, the lanes the guard lives
// on must keep answering. The heartbeat builds its snapshot
// from snapshot(); the SCM stop is observed by the loop lane
// that also calls tickIdle; if either could block behind the
// open, the service freezes alive exactly as the owner's did.
// Once the stuck open is released (here, into a failure), the
// open answers BY NAME, the manager is closed again, and the
// runner's next desk command works: the guard lived through it.
func TestDeskOpenWedgedBackendDoesNotBlockControlLanes(t *testing.T) {
	cfg := testDeskConfig()
	wb := &wedgeBackend{release: make(chan struct{})}
	m := newDeskManager(cfg)
	m.backendFactory = func(config.Desk) deskBackend { return wb }

	openDone := make(chan error, 1)
	go func() {
		_, _, err := m.open(deskSize{}, nil)
		openDone <- err
	}()
	// Wait until the open has actually reserved the opening
	// state, or a "second open" lane below could win the race
	// and become the opener itself.
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		s := m.state
		m.mu.Unlock()
		if s == "opening" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the wedged open never reached the opening state")
		}
		time.Sleep(time.Millisecond)
	}

	// The control lanes, while the open is wedged: every one
	// must answer promptly.
	lane := func(name string, fn func()) {
		done := make(chan struct{})
		go func() { fn(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s blocked behind a wedged desk open", name)
		}
	}
	lane("snapshot (the heartbeat's input)", func() {
		if snap := m.snapshot(); snap != nil {
			t.Errorf("snapshot during opening = %v, want nil (no live session yet)", snap)
		}
	})
	lane("Live", func() {
		if m.Live() {
			t.Error("Live during opening = true, want false")
		}
	})
	lane("tickIdle", func() { m.tickIdle(time.Now()) })
	lane("a second open answers instead of queueing", func() {
		if _, _, err := m.open(deskSize{}, nil); err == nil ||
			!strings.Contains(err.Error(), "already opening") {
			t.Errorf("second open during opening = %v, want the already-opening refusal by name", err)
		}
	})

	// Release the wedge into failure: the first open answers
	// with the backend's reason, and the manager is closed.
	wb.err = errWedgeReleased
	close(wb.release)
	select {
	case err := <-openDone:
		if err == nil || !strings.Contains(err.Error(), "create background desktop") {
			t.Fatalf("wedged open's result = %v, want the create failure by name", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the released open never answered")
	}

	// The runner lives: a fresh open through the normal fake
	// factory works after all of it.
	m.backendFactory = newDeskBackend
	info, _, err := m.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("open after the wedged one: %v", err)
	}
	if info.State != "live" {
		t.Fatalf("open after the wedged one = %+v, want live", info)
	}
	if snap := m.snapshot(); snap == nil {
		t.Fatal("snapshot after recovery = nil, want the live session")
	}
	m.end("test")
}

// The child-death seam at the manager level: a backend whose
// child died during Create (the service backend shapes that
// failure as "the background desktop process died (exit code
// N)") hands the open a named child-death result, the manager
// returns to closed, and the guard can serve the next command.
// A delivered desk-open with NO result is the failure this
// suite exists to abolish.
func TestDeskOpenChildDeathIsNamedAndManagerSurvives(t *testing.T) {
	cfg := testDeskConfig()
	dead := fmt.Errorf("create background desktop: the background desktop process died (exit code 3)")
	m := newDeskManager(cfg)
	m.backendFactory = func(config.Desk) deskBackend {
		return &wedgeBackend{release: closedChan(), err: fmt.Errorf("the background desktop process died (exit code 3)")}
	}
	_, _, err := m.open(deskSize{}, nil)
	if err == nil || err.Error() != dead.Error() {
		t.Fatalf("open over a dead child = %v, want %v", err, dead)
	}
	m.backendFactory = newDeskBackend
	if _, _, err := m.open(deskSize{}, nil); err != nil {
		t.Fatalf("the manager did not survive a child death: %v", err)
	}
	m.end("test")
}

func closedChan() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// The station decision, executed: only the desk host child
// (born on the service's own station) must take up the
// interactive station before creating its desktop, and only
// when it is not already there. The foreground backend and a
// child already on WinSta0 never move. This predicate is the
// seam the Windows Create consults (pinned by the source
// guards in desk_guard_test.go); the move itself is Win32 and
// first-exercised on a real machine.
func TestDeskStationMoveNeeded(t *testing.T) {
	cases := []struct {
		serviceChild bool
		station      string
		want         bool
	}{
		{true, "Service-0x0-3e7$", true},   // the desk host child as the SCM's spawn leaves it
		{true, "WinSta0", false},           // already interactive: nothing to do
		{false, "Service-0x0-3e7$", false}, // foreground never moves, whatever it reads
		{false, "WinSta0", false},
	}
	for _, c := range cases {
		if got := deskStationMoveNeeded(c.serviceChild, c.station); got != c.want {
			t.Errorf("deskStationMoveNeeded(%v, %q) = %v, want %v",
				c.serviceChild, c.station, got, c.want)
		}
	}
}

// switchDeniedBackend reproduces, at the manager seam, the
// EXACT failure the owner's machine answered on 2026-10-27:
// the desktop was created, then the first capture died inside
// the host on SwitchDesktop with access denied (the child had
// created RelaynDesk on the service's own window station,
// where the switch does not exist). Its Capture returns that
// error verbatim, the way the host's 'E' reply carried it.
type switchDeniedBackend struct{}

func (switchDeniedBackend) Create(name string, size deskSize) error { return nil }
func (switchDeniedBackend) Destroy() error                          { return nil }
func (switchDeniedBackend) Capture(quality int) (deskFrame, error) {
	return deskFrame{}, fmt.Errorf("SwitchDesktop: Access is denied.")
}
func (switchDeniedBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	return deskWindowInfo{Program: program, Title: program}, nil
}
func (switchDeniedBackend) Input(ev deskInputEvent) error { return nil }
func (switchDeniedBackend) Windows() []deskWindowInfo     { return []deskWindowInfo{} }
func (switchDeniedBackend) CloseApps() error              { return nil }

// The live desk-open failure, reproduced byte for byte at the
// seam CI can execute: an open whose first capture dies on the
// denied switch is refused with the full named reason, and the
// manager falls back to closed (in production the refusal is
// also what kept the guard's heartbeats alive throughout: the
// command answered, by name, instead of wedging).
func TestDeskOpenFirstCaptureSwitchDeniedReproduction(t *testing.T) {
	m := newDeskManager(testDeskConfig())
	m.backendFactory = func(config.Desk) deskBackend { return switchDeniedBackend{} }
	_, _, err := m.open(deskSize{}, nil)
	want := "the background desktop could not start on this machine: " +
		"first capture failed: SwitchDesktop: Access is denied."
	if err == nil || err.Error() != want {
		t.Fatalf("open over a switch-denied capture = %v, want exactly %q", err, want)
	}
	if m.Live() {
		t.Fatal("manager must not be live after the reproduced first-capture failure")
	}
}

// bitbltInvalidHandleBackend reproduces, at the manager seam,
// the desk failure the owner's machine answered on the second
// first day (2026-10-27, stamp 202610272257): the station fix
// held, the desktop was created and the worker attached, and
// the FIRST capture died at the blit with the handle
// complaint: the chain had taken its source device context
// from a null window handle, the form that returns the
// station's INPUT desktop surface, while the thread sat
// attached to the private desktop, so the blit was handed a
// context minted for a different desktop than the one being
// read. Its Capture returns that error verbatim, the way the
// host's 'E' reply carried it.
type bitbltInvalidHandleBackend struct{}

func (bitbltInvalidHandleBackend) Create(name string, size deskSize) error { return nil }
func (bitbltInvalidHandleBackend) Destroy() error                          { return nil }
func (bitbltInvalidHandleBackend) Capture(quality int) (deskFrame, error) {
	return deskFrame{}, fmt.Errorf("BitBlt: The handle is invalid.")
}
func (bitbltInvalidHandleBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	return deskWindowInfo{Program: program, Title: program}, nil
}
func (bitbltInvalidHandleBackend) Input(ev deskInputEvent) error { return nil }
func (bitbltInvalidHandleBackend) Windows() []deskWindowInfo     { return []deskWindowInfo{} }
func (bitbltInvalidHandleBackend) CloseApps() error              { return nil }

// The second live desk-open failure, reproduced byte for
// byte at the seam CI can execute: an open whose first
// capture dies at the blit on the invalid handle is refused
// with the full named reason the owner's Viewer showed, and
// the manager falls back to closed.
func TestDeskOpenFirstCaptureInvalidHandleReproduction(t *testing.T) {
	m := newDeskManager(testDeskConfig())
	m.backendFactory = func(config.Desk) deskBackend { return bitbltInvalidHandleBackend{} }
	_, _, err := m.open(deskSize{}, nil)
	want := "the background desktop could not start on this machine: " +
		"first capture failed: BitBlt: The handle is invalid."
	if err == nil || err.Error() != want {
		t.Fatalf("open over an invalid-handle capture = %v, want exactly %q", err, want)
	}
	if m.Live() {
		t.Fatal("manager must not be live after the reproduced invalid-handle failure")
	}
}

// The never-returns form of the wedge law: the backend's
// Create does not merely dawdle, it NEVER answers (the shape
// of a desk host that never connects and a backend with no
// bound of its own). The manager cannot make such an open
// answer: the bound on the real path lives in the backend
// (awaitDeskHostConnect plus the per-exchange deadline,
// pinned by the source guards). What the manager MUST
// guarantee, and what this test executes, is that the lanes
// the guard process lives on (the heartbeat's snapshot, the
// idle tick, refusal of a second open) keep answering for as
// long as the open is stuck: the machine stays honestly
// online and controllable while its desktop is wedged, which
// is the exact property the owner's service lost on
// 2026-10-27.
func TestDeskOpenNeverReturningBackendLeavesControlLanesAlone(t *testing.T) {
	cfg := testDeskConfig()
	release := make(chan struct{})
	wb := &wedgeBackend{release: release}
	m := newDeskManager(cfg)
	m.backendFactory = func(config.Desk) deskBackend { return wb }

	openDone := make(chan error, 1)
	go func() {
		_, _, err := m.open(deskSize{}, nil)
		openDone <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		s := m.state
		m.mu.Unlock()
		if s == "opening" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stuck open never reached the opening state")
		}
		time.Sleep(time.Millisecond)
	}

	lane := func(name string, fn func()) {
		done := make(chan struct{})
		go func() { fn(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s blocked behind a never-returning desk open", name)
		}
	}
	// Five heartbeat ticks' worth of lanes, all prompt, while
	// the open produces no result at all.
	for i := 0; i < 5; i++ {
		lane("snapshot (the heartbeat's input)", func() {
			if snap := m.snapshot(); snap != nil {
				t.Errorf("snapshot during a stuck opening = %v, want nil", snap)
			}
		})
		lane("Live", func() {
			if m.Live() {
				t.Error("Live during a stuck opening = true, want false")
			}
		})
		lane("tickIdle", func() { m.tickIdle(time.Now()) })
		lane("a second open answers instead of queueing", func() {
			if _, _, err := m.open(deskSize{}, nil); err == nil ||
				!strings.Contains(err.Error(), "already opening") {
				t.Errorf("second open during a stuck opening = %v, want the already-opening refusal by name", err)
			}
		})
	}
	select {
	case err := <-openDone:
		t.Fatalf("the never-returning open answered on its own: %v", err)
	default:
	}

	// Cleanup: release the wedge into failure so no goroutine
	// outlives the test, and the open lands as the named
	// create failure.
	wb.err = errWedgeReleased
	close(release)
	select {
	case err := <-openDone:
		if err == nil || !strings.Contains(err.Error(), "create background desktop") {
			t.Fatalf("released open's result = %v, want the create failure by name", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the cleanup release never landed")
	}
}

// Reattach when a Background session is already live: Viewer Open
// after closing the tool window without desk-end must not error
// "already live". Pins the owner failure on stamp 1110.
func TestDeskOpenReattachWhenLive(t *testing.T) {
	m := openTestManager(t, testDeskConfig())
	defer m.end("admin")
	first := m.snapshot()
	if first == nil || first.State != "live" {
		t.Fatalf("snapshot after open = %+v", first)
	}
	info, windows, err := m.open(deskSize{W: 800, H: 600}, []string{"ignored-on-reattach"})
	if err != nil {
		t.Fatalf("reattach: %v", err)
	}
	if info.SessionID != first.SessionID {
		t.Fatalf("session id changed on reattach: %q -> %q", first.SessionID, info.SessionID)
	}
	if info.State != "live" {
		t.Fatalf("state = %q, want live", info.State)
	}
	if windows == nil {
		t.Fatal("reattach must return the live window list (may be empty slice)")
	}
	// Size on reattach is the live session's size, not the new request.
	if info.Width != first.Width || info.Height != first.Height {
		t.Fatalf("reattach resized the live desk to %dx%d (live was %dx%d)", info.Width, info.Height, first.Width, first.Height)
	}
}

// TestDeskOpenAdoptsExistingShellAndTidies is the named guard for the
// adopt-and-tidy fix: Open ADOPTS a shell already present on the private
// desk (the furnished default does not fire, no second explorer is
// added), and the furnished default DOES fire when the desk is empty.
// The reattach path is exercised separately by TestDeskOpenReattachWhenLive
// and must stay byte-for-byte as it is.
func TestDeskOpenAdoptsExistingShellAndTidies(t *testing.T) {
	// Empty desk: furnished default still fires (regression of
	// TestDeskOpenEmptyLaunchDefaultsToExplorer's contract).
	cfg := testDeskConfig()
	cfg.Launch = nil
	m := newDeskManager(cfg)
	info, windows, err := m.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("empty-desk open: %v", err)
	}
	if info.State != "live" {
		t.Fatalf("empty-desk open info = %+v", info)
	}
	if len(windows) != 1 || windows[0].Program != "explorer.exe" {
		t.Fatalf("empty desk must furnish explorer.exe once, got %v", windows)
	}
	_, _ = m.end("admin")

	// Seeded desk: Create places one explorer.exe already, then Open with
	// empty Launch must adopt it and add none.
	cfg2 := testDeskConfig()
	cfg2.Launch = nil
	m2 := newDeskManager(cfg2)
	m2.backendFactory = func(c config.Desk) deskBackend {
		return &fakeDeskBackend{cfg: c, seedExplorer: 1}
	}
	info2, windows2, err := m2.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("seeded-desk open: %v", err)
	}
	defer m2.end("admin")
	if info2.State != "live" {
		t.Fatalf("seeded-desk open info = %+v", info2)
	}
	if len(windows2) != 1 {
		t.Fatalf("adopt must leave the one seeded explorer, got %d windows: %v", len(windows2), windows2)
	}
	if windows2[0].Program != "explorer.exe" {
		t.Fatalf("adopted window = %+v, want explorer.exe", windows2[0])
	}

	// Operator-named Launch still runs even when a shell is already up:
	// the adopt gate only skips the furnished default.
	cfg3 := testDeskConfig()
	cfg3.Launch = []string{"FakeTerm"}
	m3 := newDeskManager(cfg3)
	m3.backendFactory = func(c config.Desk) deskBackend {
		return &fakeDeskBackend{cfg: c, seedExplorer: 1}
	}
	info3, windows3, err := m3.open(deskSize{}, nil)
	if err != nil {
		t.Fatalf("named-launch open: %v", err)
	}
	defer m3.end("admin")
	if info3.State != "live" {
		t.Fatalf("named-launch open info = %+v", info3)
	}
	foundFake, foundExplorer := false, false
	for _, w := range windows3 {
		if w.Program == "FakeTerm" {
			foundFake = true
		}
		if w.Program == "explorer.exe" {
			foundExplorer = true
		}
	}
	if !foundFake || !foundExplorer {
		t.Fatalf("named Launch must still run on a seeded desk (FakeTerm=%v explorer=%v windows=%v)", foundFake, foundExplorer, windows3)
	}
	if len(windows3) != 2 {
		t.Fatalf("seeded + named Launch want 2 windows, got %d: %v", len(windows3), windows3)
	}
}

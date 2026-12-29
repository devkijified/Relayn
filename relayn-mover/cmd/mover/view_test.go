//go:build !windows

package main

// View Screen unit tests, run against the synthetic backend
// (view_fake.go): lifecycle, the honest no-one-signed-in error,
// the frame floor, the idle TTL, the session-gone end, desk and
// view coexisting independently, the scene being visibly a
// DIFFERENT scene from the private desktop's, and the v1
// product rule pinned at the protocol level: a "view-input"
// command is not refused politely, it does not exist, so the
// engine answers it exactly like any other unknown type.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relayn-mover/internal/config"
)

func testViewManager(user string, sessionFrames int) *viewManager {
	cfg := config.View{
		Enabled: true, Width: 1280, Height: 720, JPEGQuality: 80,
		MaxDimension: 1600, FrameFloorMs: 1, IdleTTLSec: 900,
		SimulateUser: user, SimulateSessionFrames: sessionFrames,
	}
	full := config.Defaults()
	full.View = cfg
	return newViewManager(cfg, func() (string, bool) { return interactiveUser(full) })
}

func TestViewLifecycle(t *testing.T) {
	vm := testViewManager("Adaeze", 0)
	info, err := vm.open()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if info.State != "live" || !strings.HasPrefix(info.SessionID, "view-") || info.User != "Adaeze" {
		t.Fatalf("open info = %+v", info)
	}
	if _, err := vm.open(); err == nil {
		t.Fatal("a second open while live must fail")
	}
	fr, err := vm.frame()
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	if fr["live"] != true || fr["user"] != "Adaeze" || fr["framesServed"] != 1 ||
		fr["width"] != 1280 || fr["height"] != 720 {
		t.Fatalf("frame result = %+v", fr)
	}
	data1, _ := fr["data"].(string)
	raw, err := base64.StdEncoding.DecodeString(data1)
	if err != nil || len(raw) < 1000 {
		t.Fatalf("frame data is not a real JPEG payload: %v (%d bytes)", err, len(raw))
	}
	time.Sleep(3 * time.Millisecond) // past the 1ms floor: a fresh capture
	fr2, err := vm.frame()
	if err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	if fr2["data"] == data1 {
		t.Fatal("two captures of the live screen must differ (the scene moves)")
	}
	done, ok := vm.end("admin")
	if !ok || done.State != "ended" || done.EndedBy != "admin" || done.FramesServed != 2 {
		t.Fatalf("end = %+v, %v", done, ok)
	}
	if vm.Live() || vm.snapshot() != nil {
		t.Fatal("the view must be closed after end")
	}
	if rep := vm.takeEndedReport(); rep != nil {
		t.Fatal("an admin end is reported by its command result, not by heartbeat")
	}
	if _, ok := vm.end("admin"); ok {
		t.Fatal("ending a closed view must report not-ok")
	}
}

func TestViewOpenNobodySignedIn(t *testing.T) {
	vm := testViewManager("", 0)
	_, err := vm.open()
	if err == nil || err.Error() != "no one is signed in on that machine" {
		t.Fatalf("open with nobody signed in = %v, want the honest error", err)
	}
	if vm.Live() {
		t.Fatal("no view may be live when nobody is signed in")
	}
}

// The simulated session list drives the same selection rule
// the Windows backend runs over the real session list: an
// RDP-only machine (console seat empty, one active RDP user)
// reports that user and opens on them, where console-only
// discovery reported nobody at all (the live find of
// 2026-10-27). Console still wins when both shapes are
// present. A disconnected RDP user is picked as an AWAY
// session (the second widening, same evening): view-open
// attempts the session instead of claiming nobody is signed
// in; on the synthetic backend the attempt succeeds, on
// Windows it may fail honestly by name at capture.
func testViewManagerSessions(sessions []config.SimSession) *viewManager {
	cfg := config.View{
		Enabled: true, Width: 1280, Height: 720, JPEGQuality: 80,
		MaxDimension: 1600, FrameFloorMs: 1, IdleTTLSec: 900,
		SimulateSessions: sessions,
	}
	full := config.Defaults()
	full.View = cfg
	return newViewManager(cfg, func() (string, bool) { return interactiveUser(full) })
}

func TestViewSimulatedSessionShapes(t *testing.T) {
	// RDP only: the owner's server shape.
	vm := testViewManagerSessions([]config.SimSession{
		{User: "", Console: true, Active: true},
		{User: "Administrator", Active: true},
	})
	info, err := vm.open()
	if err != nil {
		t.Fatalf("open on an rdp-only machine: %v", err)
	}
	if info.User != "Administrator" {
		t.Fatalf("viewing %q, want the rdp user Administrator", info.User)
	}
	if _, ok := vm.end("admin"); !ok {
		t.Fatal("end of the rdp view must report a live session")
	}

	// Both: the console user is the one watched.
	vm = testViewManagerSessions([]config.SimSession{
		{User: "RemoteUser", Active: true},
		{User: "ConsoleUser", Console: true, Active: true},
	})
	info, err = vm.open()
	if err != nil {
		t.Fatalf("open with console and rdp users: %v", err)
	}
	if info.User != "ConsoleUser" {
		t.Fatalf("viewing %q, want the console user", info.User)
	}
	vm.end("admin")

	// Away only: a disconnected RDP user is still signed in.
	// The view opens on the away session (an attempt, which
	// the synthetic backend serves) instead of the honest
	// nobody error, which is reserved for a machine with no
	// user on any session.
	vm = testViewManagerSessions([]config.SimSession{
		{User: "", Console: true, Active: true},
		{User: "Administrator", Active: false},
	})
	info, err = vm.open()
	if err != nil {
		t.Fatalf("open with only a disconnected (away) user: %v", err)
	}
	if info.User != "Administrator" {
		t.Fatalf("viewing %q, want the away user Administrator", info.User)
	}
	vm.end("admin")

	// A user in the Connected state (1) is live for viewing:
	// connected to the session even when it is not the
	// foreground one.
	vm = testViewManagerSessions([]config.SimSession{
		{User: "", Console: true, Active: true},
		{User: "Administrator", State: 1},
	})
	info, err = vm.open()
	if err != nil {
		t.Fatalf("open with a connected-state user: %v", err)
	}
	if info.User != "Administrator" {
		t.Fatalf("viewing %q, want the connected user Administrator", info.User)
	}
	vm.end("admin")
}

func TestViewFrameFloorServesCache(t *testing.T) {
	vm := testViewManager("Adaeze", 0)
	vm.cfg.FrameFloorMs = 60000
	if _, err := vm.open(); err != nil {
		t.Fatalf("open: %v", err)
	}
	a, err := vm.frame()
	if err != nil {
		t.Fatalf("frame: %v", err)
	}
	b, err := vm.frame()
	if err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	if a["data"] != b["data"] || b["framesServed"] != 1 {
		t.Fatal("inside the frame floor the cached frame must be re-served, not recaptured")
	}
	vm.end("admin")
}

func TestViewIdleTTLEndsAndReports(t *testing.T) {
	vm := testViewManager("Adaeze", 0)
	vm.cfg.IdleTTLSec = 5
	if _, err := vm.open(); err != nil {
		t.Fatalf("open: %v", err)
	}
	vm.mu.Lock()
	vm.lastActivity = time.Now().Add(-time.Hour)
	vm.mu.Unlock()
	if !vm.tickIdle(time.Now()) {
		t.Fatal("tickIdle must end a view silent past its TTL")
	}
	rep := vm.takeEndedReport()
	if rep == nil || rep.EndedBy != "idle" || rep.State != "ended" {
		t.Fatalf("ended report = %+v, want an idle end", rep)
	}
	if vm.takeEndedReport() != nil {
		t.Fatal("the ended report is delivered exactly once")
	}
}

func TestViewSessionGoneEndsAndReports(t *testing.T) {
	vm := testViewManager("Adaeze", 2)
	if _, err := vm.open(); err != nil {
		t.Fatalf("open: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := vm.frame(); err != nil {
			t.Fatalf("frame %d: %v", i+1, err)
		}
		time.Sleep(3 * time.Millisecond)
	}
	// The simulated person signed out after 2 frames: the next
	// capture learns the session is gone and the view ends.
	if _, err := vm.frame(); err == nil || !strings.Contains(err.Error(), "has ended") {
		t.Fatalf("frame after logoff = %v, want the session-ended error", err)
	}
	if vm.Live() {
		t.Fatal("the view must close when the signed-in session goes")
	}
	rep := vm.takeEndedReport()
	if rep == nil || rep.EndedBy != "session-gone" || rep.FramesServed != 2 {
		t.Fatalf("ended report = %+v, want session-gone after 2 frames", rep)
	}
}

func TestViewAndDeskCoexist(t *testing.T) {
	cfg := config.Defaults()
	cfg.View.SimulateUser = "Adaeze"
	cfg.View.FrameFloorMs = 1
	vm := newViewManager(cfg.View, func() (string, bool) { return interactiveUser(cfg) })
	dm := newDeskManager(cfg.Desk)
	if _, err := vm.open(); err != nil {
		t.Fatalf("view open: %v", err)
	}
	if _, _, err := dm.open(deskSize{W: 640, H: 400}, nil); err != nil {
		t.Fatalf("desk open beside a live view: %v", err)
	}
	if _, err := vm.frame(); err != nil {
		t.Fatalf("view frame beside a live desk: %v", err)
	}
	if _, err := dm.frame(); err != nil {
		t.Fatalf("desk frame beside a live view: %v", err)
	}
	if _, ok := vm.end("admin"); !ok {
		t.Fatal("view end failed")
	}
	if !dm.Live() {
		t.Fatal("ending the view must not touch the desk session")
	}
	if _, err := dm.frame(); err != nil {
		t.Fatalf("desk frame after the view ended: %v", err)
	}
	if _, ok := dm.end("admin"); !ok {
		t.Fatal("desk end failed")
	}
}

func pixelAt(t *testing.T, jpegB64 string, x, y int) (uint32, uint32, uint32) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(jpegB64)
	if err != nil {
		t.Fatalf("decode frame data: %v", err)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode frame image: %v", err)
	}
	r, g, b, _ := img.At(x, y).RGBA()
	return r >> 8, g >> 8, b >> 8
}

func TestViewSceneIsNotTheDeskScene(t *testing.T) {
	// The two doors must never be confusable: the view scene is
	// deep teal (green over red at the corner), the private
	// desktop's wallpaper is burgundy (red far over green).
	vm := testViewManager("Adaeze", 0)
	if _, err := vm.open(); err != nil {
		t.Fatalf("view open: %v", err)
	}
	vfr, err := vm.frame()
	if err != nil {
		t.Fatalf("view frame: %v", err)
	}
	vm.end("admin")
	vr, vg, _ := pixelAt(t, vfr["data"].(string), 5, 5)
	if vg <= vr {
		t.Fatalf("view scene corner = (%d,%d), want teal (green over red)", vr, vg)
	}
	dm := newDeskManager(config.Defaults().Desk)
	if _, _, err := dm.open(deskSize{W: 1280, H: 800}, nil); err != nil {
		t.Fatalf("desk open: %v", err)
	}
	dfr, err := dm.frame()
	if err != nil {
		t.Fatalf("desk frame: %v", err)
	}
	dm.end("admin")
	dr, dg, _ := pixelAt(t, dfr["data"].(string), 5, 5)
	if dr < dg+50 {
		t.Fatalf("desk scene corner = (%d,%d), want burgundy (red well over green)", dr, dg)
	}
}

// TestViewInputCommandDoesNotExist pins the v1 product rule at
// the protocol level: the engine has no view-input command, so
// one is answered exactly like any other unknown type, and no
// view state changes.
func TestViewInputCommandDoesNotExist(t *testing.T) {
	var resultBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, "/result") {
			resultBody = body
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	cfg := config.Defaults()
	cfg.Account.ID = "acct-view-test"
	cfg.App.DataDir = t.TempDir()
	cfg.Server.URL = srv.URL
	cfg.View.SimulateUser = "Adaeze"
	a := newApp(cfg)
	r := newHLRunner(a)
	r.client.machineID = "view-test-1"
	r.execute(hlCommand{ID: "cmd-noinput", Type: "view-input", Payload: json.RawMessage(`{"events":[{"kind":"move","x":1,"y":2}]}`)})
	if !strings.Contains(string(resultBody), "unknown command type: view-input") {
		t.Fatalf("view-input result = %s, want the unknown-type answer", resultBody)
	}
	if r.view.Live() {
		t.Fatal("a view-input command must not create or touch any view state")
	}
}

func TestViewCapableFlag(t *testing.T) {
	cfg := config.Defaults()
	cfg.View.Enabled = true
	if !viewCapable(cfg) {
		t.Fatal("view must be capable with the flag on (the fake platform always can)")
	}
	cfg.View.Enabled = false
	if viewCapable(cfg) {
		t.Fatal("view must be incapable with the flag off")
	}
}

// The helper-reply contract, executed at the seam the Windows
// backend reads through (interpretViewHelperReply, pinned into
// view_windows.go by the source guards). The 2026-10-27 live
// failure is the regression case: the helper answered 'E' WITH
// its reason in the payload, and the service, switching only
// on 'F' and 'X', reported "unexpected helper reply 'E'" and
// threw the reason away. Every helper answer is a protocol
// case now: a frame, the session-gone end, or the failure
// under its own name, and the bare-'E' shape (a helper that
// named no reason) still yields a named error, never the old
// "unexpected" line and never an empty one.
func TestViewHelperReplyInterpretation(t *testing.T) {
	// 'F': the payload is the frame, untouched.
	jpeg, err := interpretViewHelperReply('F', []byte{0xFF, 0xD8, 0x01})
	if err != nil || len(jpeg) != 3 || jpeg[2] != 0x01 {
		t.Fatalf("'F' reply = %v, %v, want the payload as the frame", jpeg, err)
	}

	// 'X': session gone, carrying the helper's words, and
	// still recognisable as errViewSessionGone by errors.Is
	// (the manager ends the view on exactly that test).
	_, err = interpretViewHelperReply('X', []byte("the signed-in session ended"))
	if !errors.Is(err, errViewSessionGone) ||
		!strings.Contains(err.Error(), "the signed-in session ended") {
		t.Fatalf("'X' reply = %v, want errViewSessionGone with its reason", err)
	}

	// 'E' WITH a reason (what the helper has always sent):
	// the error IS the reason, verbatim, and is never the
	// old "unexpected helper reply" swallow.
	_, err = interpretViewHelperReply('E', []byte("BitBlt: Access is denied."))
	if err == nil || err.Error() != "BitBlt: Access is denied." {
		t.Fatalf("'E' reply = %v, want the helper's reason verbatim", err)
	}
	if strings.Contains(err.Error(), "unexpected helper reply") {
		t.Fatalf("'E' reply regressed to the swallow: %v", err)
	}

	// 'E' BARE (no payload: the old wire shape as the first
	// service build effectively saw it): a named failure,
	// not a protocol surprise, not an empty error.
	_, err = interpretViewHelperReply('E', nil)
	if err == nil || err.Error() == "" ||
		err.Error() != "the view helper reported a capture failure without a reason" {
		t.Fatalf("bare 'E' reply = %v, want the named reasonless-failure error", err)
	}

	// A status outside the protocol is the only thing that
	// may be called unexpected.
	_, err = interpretViewHelperReply('Z', []byte("anything"))
	if err == nil || !strings.Contains(err.Error(), "unexpected helper reply") {
		t.Fatalf("'Z' reply = %v, want the unexpected-reply error", err)
	}
}

// bitbltDeniedViewBackend reproduces, at the manager seam,
// the view failure the owner's machine answered on
// 2026-10-27 (stamp 202610272257): the session opened and
// went live, the helper attached to the input desktop, and
// EVERY frame's blit was refused on rights grounds (the
// chain's layered-window flag widening the read past the
// desktop's own surface; the fix is in gdicapture_windows.go
// and deskhelper.go). Its Capture returns the helper's 'E'
// payload read the way the service reads it, so the error
// that reaches the manager is byte-identical to production's.
type bitbltDeniedViewBackend struct{}

func (bitbltDeniedViewBackend) Start(user string) error { return nil }
func (bitbltDeniedViewBackend) User() string            { return "Administrator" }
func (bitbltDeniedViewBackend) Capture(int) (viewFrame, error) {
	_, err := interpretViewHelperReply('E', []byte("BitBlt: Access is denied."))
	return viewFrame{}, err
}
func (bitbltDeniedViewBackend) Stop() error { return nil }

// The live view failure, reproduced byte for byte: a frame
// request against the denied blit surfaces exactly
// "capture screen: BitBlt: Access is denied.", the session
// STAYS live (a capture failure is not the session going:
// only the session-gone answer ends a view), and the served
// count stays at zero, the live record's exact shape.
func TestViewFrameBitBltDeniedReproduction(t *testing.T) {
	vm := testViewManager("Administrator", 0)
	if _, err := vm.open(); err != nil {
		t.Fatalf("open: %v", err)
	}
	vm.backend = bitbltDeniedViewBackend{}
	_, err := vm.frame()
	want := "capture screen: BitBlt: Access is denied."
	if err == nil || err.Error() != want {
		t.Fatalf("frame over a denied blit = %v, want exactly %q", err, want)
	}
	if !vm.Live() {
		t.Fatal("a capture failure must not end the view: only the session going does")
	}
	if vm.info.FramesServed != 0 {
		t.Fatalf("frames served = %d, want 0 (the live record's exact shape)", vm.info.FramesServed)
	}
}

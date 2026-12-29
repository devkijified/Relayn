package main

// The desk host protocol (deskhelper.go) driven end to end
// over an in-memory pipe: a stub backend behind
// runDeskHostSession, the real deskHostClient in front of it.
// This is the pairing the Windows service runs (service
// backend to disposable desk host process), with only the
// transport and the backend stubbed: the framing, the strict
// request/reply alternation, input ordering, error carriage,
// the open gate and the quit semantics are the production
// code's.

import (
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// stubDeskBackend is a deskBackend with a script: captures
// that change per call and can be made to fail, a window per
// launch, a verbatim record of every input event, and flags
// for closes and destruction.
type stubDeskBackend struct {
	mu         sync.Mutex
	created    bool
	destroyed  bool
	frames     int
	frameErr   error
	windows    []deskWindowInfo
	inputs     []deskInputEvent
	appsClosed bool
}

func (s *stubDeskBackend) Create(name string, size deskSize) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.created {
		return fmt.Errorf("desktop already created")
	}
	s.created = true
	return nil
}

func (s *stubDeskBackend) Destroy() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.destroyed = true
	s.created = false
	return nil
}

func (s *stubDeskBackend) Capture(quality int) (deskFrame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.created {
		return deskFrame{}, fmt.Errorf("no desktop")
	}
	if s.frameErr != nil {
		return deskFrame{}, s.frameErr
	}
	s.frames++
	// Already-JPEG-shaped bytes (SOI + a counter + EOI): the
	// protocol carries bytes, it does not inspect them.
	return deskFrame{
		Seq:  uint64(s.frames),
		JPEG: []byte{0xFF, 0xD8, byte(s.frames), 0xFF, 0xD9},
	}, nil
}

func (s *stubDeskBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.created {
		return deskWindowInfo{}, fmt.Errorf("no desktop")
	}
	win := deskWindowInfo{
		ID: fmt.Sprintf("win-%d", len(s.windows)+1), Program: program, Title: program,
		X: 10, Y: 20, W: 300, H: 200, Focused: true,
	}
	s.windows = append(s.windows, win)
	return win, nil
}

func (s *stubDeskBackend) Input(ev deskInputEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.created {
		return fmt.Errorf("no desktop")
	}
	s.inputs = append(s.inputs, ev)
	return nil
}

func (s *stubDeskBackend) Windows() []deskWindowInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]deskWindowInfo{}, s.windows...)
}

func (s *stubDeskBackend) CloseApps() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appsClosed = true
	s.windows = nil
	return nil
}

func (s *stubDeskBackend) recordedInputs() []deskInputEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]deskInputEvent{}, s.inputs...)
}

func (s *stubDeskBackend) setFrameErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frameErr = err
}

func (s *stubDeskBackend) state() (created, destroyed, appsClosed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.created, s.destroyed, s.appsClosed
}

// startStubHost runs the production host session loop against
// the stub on one end of an in-memory pipe and hands back the
// real client for the other end, plus a channel that closes
// when the session loop returns.
func startStubHost(t *testing.T, backend *stubDeskBackend) (*deskHostClient, chan struct{}) {
	t.Helper()
	server, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		// The session ending closes the host's pipe end,
		// exactly as the host process exiting closes its
		// handle: the service side then reads a broken pipe,
		// not silence.
		defer server.Close()
		runDeskHostSession(server, func() deskBackend { return backend })
	}()
	t.Cleanup(func() { _ = clientConn.Close() })
	return newDeskHostClient(clientConn), done
}

func waitSessionEnd(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("host session did not end")
	}
}

// The whole session over the wire: open creates, frames flow
// with advancing sequence, a launch lands in the window list
// with every field intact, input reaches the backend verbatim
// and strictly in order, close apps lands, and destroy ends
// the host having destroyed its desktop.
func TestDeskHostProtocolRoundTrip(t *testing.T) {
	backend := &stubDeskBackend{}
	client, done := startStubHost(t, backend)

	if err := client.Open("RelaynDesk", deskSize{W: 640, H: 400}); err != nil {
		t.Fatalf("open: %v", err)
	}
	created, _, _ := backend.state()
	if !created {
		t.Fatal("the open request never created the backend's desktop")
	}

	f1, seq1, err := client.Frame(80)
	if err != nil {
		t.Fatalf("frame 1: %v", err)
	}
	f2, seq2, err := client.Frame(80)
	if err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	if seq1 != 1 || seq2 != 2 {
		t.Fatalf("seq = %d then %d, want 1 then 2", seq1, seq2)
	}
	if len(f1) < 2 || f1[0] != 0xFF || f1[1] != 0xD8 {
		t.Fatalf("frame payload mangled in transit: %v", f1)
	}
	if string(f1) == string(f2) {
		t.Fatal("frames did not change across captures")
	}

	win, err := client.Launch("Notes", nil)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if win.Program != "Notes" || win.Title != "Notes" || win.W != 300 || win.H != 200 {
		t.Fatalf("launched window = %+v", win)
	}
	windows, err := client.Windows()
	if err != nil {
		t.Fatalf("windows: %v", err)
	}
	if len(windows) != 1 || windows[0] != win {
		t.Fatalf("windows = %+v, want the launched %+v", windows, win)
	}

	events := []deskInputEvent{
		{Kind: "move", X: 5, Y: 6},
		{Kind: "down", X: 5, Y: 6, Button: "left"},
		{Kind: "text", Text: "hello"},
		{Kind: "keydown", Key: "Enter"},
	}
	for i, ev := range events {
		if err := client.Input(ev); err != nil {
			t.Fatalf("input %d: %v", i, err)
		}
	}
	got := backend.recordedInputs()
	if len(got) != len(events) {
		t.Fatalf("backend recorded %d events, want %d", len(got), len(events))
	}
	for i, want := range events {
		if got[i] != want {
			t.Fatalf("event %d = %+v, want %+v (order must be exact)", i, got[i], want)
		}
	}

	if err := client.CloseApps(); err != nil {
		t.Fatalf("close apps: %v", err)
	}
	if _, _, appsClosed := backend.state(); !appsClosed {
		t.Fatal("the close request never reached the backend")
	}

	if err := client.Destroy(); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	waitSessionEnd(t, done)
	if _, destroyed, _ := backend.state(); !destroyed {
		t.Fatal("the host ended its session without destroying the desktop")
	}
}

// Requests before the open are application answers, not
// channel failures: the host says the desktop is not open and
// stays in step, and the open that follows works. (The
// original sin this guards: one failure silently ending all
// communication with the desktop.)
func TestDeskHostVerbsBeforeOpen(t *testing.T) {
	backend := &stubDeskBackend{}
	client, done := startStubHost(t, backend)

	if _, _, err := client.Frame(80); err == nil ||
		!strings.Contains(err.Error(), "not open") {
		t.Fatalf("frame before open = %v, want the not-open answer by name", err)
	}
	if err := client.Input(deskInputEvent{Kind: "move", X: 1, Y: 1}); err == nil ||
		!strings.Contains(err.Error(), "not open") {
		t.Fatalf("input before open = %v, want the not-open answer by name", err)
	}
	if err := client.Open("RelaynDesk", deskSize{W: 640, H: 400}); err != nil {
		t.Fatalf("open after refused verbs: %v (the channel must stay in step)", err)
	}
	if _, seq, err := client.Frame(80); err != nil || seq != 1 {
		t.Fatalf("frame after open = seq %d, err %v", seq, err)
	}

	client.Quit()
	waitSessionEnd(t, done)
	if _, destroyed, _ := backend.state(); !destroyed {
		t.Fatal("the host exited on quit without destroying the desktop")
	}
}

// An application error from the backend travels back by name
// and does NOT desynchronise the channel: the next request is
// served normally.
func TestDeskHostErrorReplyKeepsChannel(t *testing.T) {
	backend := &stubDeskBackend{}
	client, done := startStubHost(t, backend)

	if err := client.Open("RelaynDesk", deskSize{W: 640, H: 400}); err != nil {
		t.Fatalf("open: %v", err)
	}
	backend.setFrameErr(fmt.Errorf("BitBlt: Access is denied"))
	if _, _, err := client.Frame(80); err == nil ||
		!strings.Contains(err.Error(), "BitBlt: Access is denied") {
		t.Fatalf("frame error = %v, want the backend's reason by name", err)
	}
	backend.setFrameErr(nil)
	if _, seq, err := client.Frame(80); err != nil || seq != 1 {
		t.Fatalf("frame after an error reply = seq %d, err %v; the channel must stay in step", seq, err)
	}

	client.Quit()
	waitSessionEnd(t, done)
}

// A byte that is not a request ends the session, and the
// service end of a dead pipe gets a latched transport error
// rather than a stranger's silence: later calls fail fast with
// the same failure instead of hanging or misreading.
func TestDeskHostUnknownVerbAndLatch(t *testing.T) {
	backend := &stubDeskBackend{}
	server, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		runDeskHostSession(server, func() deskBackend { return backend })
	}()
	client := newDeskHostClient(clientConn)

	// Speak out of protocol, behind the client's back: the
	// session must end rather than guess.
	if _, err := clientConn.Write([]byte{'Z'}); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitSessionEnd(t, done)

	// The pipe to a dead host: the first call fails on the
	// transport, and the latch makes the second fail with the
	// same latched error instead of writing into the void.
	_, _, err1 := client.Frame(80)
	if err1 == nil {
		t.Fatal("a frame request to a dead host must fail")
	}
	_, _, err2 := client.Frame(80)
	if err2 == nil || err2.Error() != err1.Error() {
		t.Fatalf("latched error = %v, want the same failure as the first call (%v)", err2, err1)
	}
	_ = clientConn.Close()
}

// The isolation seam: the child DIES mid-open (its pipe end
// vanishes while the open request is in flight). With a death
// watch installed, the open result is the death BY NAME, the
// exact answer the service must be able to post for a
// desk-open whose host never spoke. Without the watch, the
// same break is an unnamed transport failure, which is what
// the watch exists to prevent.
func TestDeskHostChildDeathMidOpen(t *testing.T) {
	startDyingHost := func(t *testing.T) *deskHostClient {
		t.Helper()
		server, clientConn := net.Pipe()
		go func() {
			// Read the open request (verb + length + body),
			// then die: close without answering.
			buf := make([]byte, 256)
			_, _ = server.Read(buf)
			_ = server.Close()
		}()
		t.Cleanup(func() { _ = clientConn.Close() })
		return newDeskHostClient(clientConn)
	}

	client := startDyingHost(t)
	client.SetDeathWatch(func() (bool, string) { return true, "exit code 3" })
	err := client.Open("RelaynDesk", deskSize{W: 640, H: 400})
	if err == nil || !strings.Contains(err.Error(), "the background desktop process died (exit code 3)") {
		t.Fatalf("open over a dead child = %v, want the death named", err)
	}

	client2 := startDyingHost(t)
	err2 := client2.Open("RelaynDesk", deskSize{W: 640, H: 400})
	if err2 == nil || strings.Contains(err2.Error(), "died") {
		t.Fatalf("open over a dead child without a watch = %v, want an unnamed transport failure", err2)
	}
}

// The wedge law, at the client level: Quit and Close must
// complete even while an exchange is wedged in a read that
// will never answer, because teardown's whole design is that
// closing the pipe is what unblocks the wedge. The 2026-10-27
// service froze because teardown waited on the exchange
// mutex behind exactly such a read.
func TestDeskHostTeardownNeverWaitsOnWedgedExchange(t *testing.T) {
	server, clientConn := net.Pipe()
	defer server.Close()
	client := newDeskHostClient(clientConn)

	// An exchange whose reply never arrives (the server end
	// reads the request and then says nothing, forever).
	exchangeDone := make(chan error, 1)
	go func() {
		_, _, err := client.Frame(80)
		exchangeDone <- err
	}()
	buf := make([]byte, 2)
	if _, err := io.ReadFull(server, buf); err != nil {
		t.Fatalf("read wedged request: %v", err)
	}

	teardownDone := make(chan struct{})
	go func() {
		// Quit itself is fire-and-forget: on an unbuffered
		// transport its write may pend, and teardown must not
		// wait for it; the close is the guarantee.
		go client.Quit()
		_ = client.Close()
		close(teardownDone)
	}()
	select {
	case <-teardownDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Quit/Close waited on a wedged exchange: teardown is deadlocked by design again")
	}
	// The pipe close unblocks the wedged exchange with an
	// error rather than a hang.
	select {
	case err := <-exchangeDone:
		if err == nil {
			t.Fatal("the wedged exchange must end in an error once the pipe closes")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closing the pipe did not unblock the wedged exchange")
	}
	_ = clientConn.Close()
}

// The never-connects bound, executed: awaitDeskHostConnect
// is the wait the Windows service backend puts around
// ConnectNamedPipe (backdesk_service_windows.go), so a desk
// host child that never arrives (it failed to start, or died
// before reaching the pipe) fails the open BY NAME within
// the bound instead of wedging the service on the OS wait.
// The 2026-10-27 desk-open froze behind the unbounded form
// of this wait.
func TestDeskHostConnectBound(t *testing.T) {
	// A child that never connects: named failure, in bound.
	never := make(chan error)
	start := time.Now()
	err := awaitDeskHostConnect(never, 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not connect in time") {
		t.Fatalf("never-connect wait = %v, want the named connect failure", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("never-connect wait took %v, want it within its bound", elapsed)
	}
	// A connect failure passes through untouched.
	sentinel := fmt.Errorf("ConnectNamedPipe: boom (test)")
	failed := make(chan error, 1)
	failed <- sentinel
	if err := awaitDeskHostConnect(failed, time.Second); err != sentinel {
		t.Fatalf("connect failure = %v, want the original %v", err, sentinel)
	}
	// A clean connect answers nil at once.
	clean := make(chan error, 1)
	clean <- nil
	if err := awaitDeskHostConnect(clean, time.Second); err != nil {
		t.Fatalf("clean connect = %v, want nil", err)
	}
}

// The child-death seam MID-SESSION: the open succeeded and
// the session is live; the host then dies while a frame
// request is in flight. With the death watch installed (the
// service backend always installs it), the frame result is
// the death BY NAME, and the latched failure is what every
// later call on the session answers: a dead desktop is never
// reported as a slow one, and no call waits on it.
func TestDeskHostChildDeathMidSession(t *testing.T) {
	server, clientConn := net.Pipe()
	go func() {
		// Serve the open: verb, body, answer K.
		verb := make([]byte, 1)
		if _, err := io.ReadFull(server, verb); err != nil {
			return
		}
		if _, err := readDeskBody(server); err != nil {
			return
		}
		if writeDeskReply(server, deskRepOK, nil) != nil {
			return
		}
		// Read the frame request (verb + quality byte), then
		// die: close without answering.
		if _, err := io.ReadFull(server, make([]byte, 2)); err != nil {
			return
		}
		_ = server.Close()
	}()
	t.Cleanup(func() { _ = clientConn.Close() })
	client := newDeskHostClient(clientConn)
	client.SetDeathWatch(func() (bool, string) { return true, "exit code 3" })
	if err := client.Open("RelaynDesk", deskSize{W: 640, H: 400}); err != nil {
		t.Fatalf("open before the death: %v", err)
	}
	_, _, err := client.Frame(80)
	if err == nil || !strings.Contains(err.Error(), "the background desktop process died (exit code 3)") {
		t.Fatalf("frame over a mid-session death = %v, want the death named", err)
	}
	_, _, err2 := client.Frame(80)
	if err2 == nil || err2.Error() != err.Error() {
		t.Fatalf("latched mid-session death = %v, want the same failure as the first call (%v)", err2, err)
	}
}

// The capture blit's operation is a plain copy of the
// desktop's own surface, decided once in deskhelper.go for
// both doors. The layered-window flag must never ride along:
// it is the argument the owner's Remote Desktop session
// refused on rights grounds on every view frame of
// 2026-10-27. (The Windows chain's use of this decision is
// pinned in desk_guard_test.go.)
func TestScreenCaptureRopIsAPlainCopy(t *testing.T) {
	if screenCaptureRopCopy != 0x00CC0020 {
		t.Fatalf("screenCaptureRopCopy = %#x, want SRCCOPY (0x00CC0020)", screenCaptureRopCopy)
	}
	if screenCaptureRop() != screenCaptureRopCopy {
		t.Fatalf("screenCaptureRop() = %#x, want the plain copy %#x",
			screenCaptureRop(), screenCaptureRopCopy)
	}
	if screenCaptureRop()&screenCaptureRopLayered != 0 {
		t.Fatal("the capture blit carries the layered-window flag again: " +
			"that reach is what the RDP surface refused with access denied")
	}
}

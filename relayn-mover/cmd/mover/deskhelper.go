package main

// The desk host protocol: how the headless service talks to
// the disposable child process that owns the private desktop.
//
// Why a child owns the desktop at all: the desk-open of
// 2026-10-27 wedged the owner's real service forever. The
// process never died; it stopped heartbeating, stopped
// answering commands, and refused the SCM's stop (error
// 1053), because the old arrangement ran the desktop in the
// service's own process and coupled every lane together: the
// session manager held its lock across the whole open, the
// helper channel's teardown waited on a mutex a wedged
// exchange was still holding, and the heartbeat needed the
// manager lock to build its snapshot. One stuck call in the
// desktop path therefore froze the guard's heartbeat AND its
// control handler while the process lived. The isolation law
// this file now encodes:
//
//   - NO desktop work happens in the service process. The
//     service creates a named pipe, spawns this same exe as
//     the "deskhost" subcommand, and speaks this protocol.
//     Creating the desktop, GDI capture, input injection,
//     program launches: all of it executes in the child,
//     where a crash or a wedge costs a child, never the guard.
//   - Every wait is bounded, and a child that never speaks is
//     killed and named: the client latches a child-death error
//     (fed by the service's process watcher) and the open
//     answers with it, instead of a viewer waiting forever.
//   - Teardown never waits on the exchange mutex: closing the
//     pipe is what unblocks a wedged exchange, so closing is
//     always the first move and takes no locks at all.
//
// The protocol is deliberately tiny, one request and one reply
// at a time, so ordering (input above all) is the order the
// bytes arrive:
//
//   - 'O' + uint32 length + JSON deskOpenRequest: create the
//     desktop. Answer 'K' (empty) or 'E' + reason.
//   - 'F' + one quality byte: capture one frame. Answer 'F' +
//     uint32 length + JPEG bytes, or 'E' + length + reason.
//   - 'I' + uint32 length + one deskInputEvent as JSON: apply
//     the event. Answer 'K', or 'E' + length + reason.
//   - 'W': list the desktop's windows. Answer 'W' + length +
//     a JSON array of deskWindowInfo, or 'E' + length + reason.
//   - 'L' + uint32 length + JSON deskLaunchRequest: launch a
//     program. Answer 'L' + length + the launched window as
//     JSON deskWindowInfo, or 'E' + length + reason.
//   - 'C': ask every window on the desktop to close. Answer
//     'K', or 'E' + length + reason.
//   - 'D': destroy the desktop. Answer 'K', then the host
//     exits: one host process serves exactly one session.
//   - 'Q': exit without an answer (the pipe breaking, which
//     is how the service ends a host it is tearing down, also
//     ends the host, and the host destroys its desktop on the
//     way out).
//
// Replies all share one frame: a status byte, a uint32
// little-endian length, then the payload. An 'E' reply is an
// application answer, not a channel failure: the stream stays
// in step after one and the next request proceeds normally.
// Only a broken pipe desynchronises the channel, and the
// client treats that as fatal for the session (see below).
//
// This file is platform-neutral: the host loop and the client
// are exercised end to end in CI over an in-memory pipe
// against the synthetic backend (deskhelper_test.go). The
// Windows child lives in deskhost_windows.go; the service-side
// backend that spawns and supervises it lives in
// backdesk_service_windows.go.

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
)

// deskPipeMaxPayload bounds one protocol payload, the same
// generosity the view helper allows a frame (64 MB).
const deskPipeMaxPayload = 64 << 20

// Request verbs.
const (
	deskReqOpen    = 'O'
	deskReqFrame   = 'F'
	deskReqInput   = 'I'
	deskReqWindows = 'W'
	deskReqLaunch  = 'L'
	deskReqClose   = 'C'
	deskReqDestroy = 'D'
	deskReqQuit    = 'Q'
)

// Reply statuses.
const (
	deskRepFrame   = 'F'
	deskRepOK      = 'K'
	deskRepWindows = 'W'
	deskRepLaunch  = 'L'
	deskRepError   = 'E'
)

// The raster operation both screen captures (the background
// desktop's and the view helper's) hand to the blit in the
// shared Windows capture chain: a plain copy of the captured
// desktop's own surface, nothing wider. The layered-window
// flag (the CAPTUREBLT bit) is deliberately absent and must
// stay absent. It asks the blit to widen its read to the
// composited overlay above the surface, and on the owner's
// Remote Desktop session that reach is exactly what the
// platform refused, on rights grounds, on every frame of
// 2026-10-27, while the private desktop's blit, without the
// flag, drew no rights refusal. A plain copy still reads the
// finished screen: composition has already folded the
// layered windows into the surface being copied. The choice
// lives here, in code CI executes, so it can never drift per
// call site again.
const (
	screenCaptureRopCopy    = 0x00CC0020 // SRCCOPY
	screenCaptureRopLayered = 0x40000000 // CAPTUREBLT: never used, see above
)

// screenCaptureRop is the one blit operation the screen
// captures may use.
func screenCaptureRop() uint32 { return screenCaptureRopCopy }

// deskOpenRequest is the 'O' body: make the desktop.
type deskOpenRequest struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// deskLaunchRequest is the 'L' body: start one program on
// the desktop.
type deskLaunchRequest struct {
	Program string   `json:"program"`
	Args    []string `json:"args,omitempty"`
}

// writeDeskReply writes one framed reply: status byte, uint32
// length, payload, as a single buffer so a reply can never
// interleave with anything else on the pipe.
func writeDeskReply(w io.Writer, status byte, payload []byte) error {
	frame := make([]byte, 5+len(payload))
	frame[0] = status
	binary.LittleEndian.PutUint32(frame[1:], uint32(len(payload)))
	copy(frame[5:], payload)
	_, err := w.Write(frame)
	return err
}

// readDeskReply reads one framed reply.
func readDeskReply(r io.Reader) (byte, []byte, error) {
	head := make([]byte, 5)
	if _, err := io.ReadFull(r, head); err != nil {
		return 0, nil, err
	}
	n := binary.LittleEndian.Uint32(head[1:])
	if n > deskPipeMaxPayload {
		return 0, nil, fmt.Errorf("desk host reply too large: %d bytes", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return head[0], payload, nil
}

// readDeskBody reads the uint32-length-prefixed body of an
// 'O', 'I' or 'L' request.
func readDeskBody(r io.Reader) ([]byte, error) {
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(r, lenBuf); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(lenBuf)
	if n > deskPipeMaxPayload {
		return nil, fmt.Errorf("desk host request too large: %d bytes", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// runDeskHostSession is the desk host process's whole life:
// serve requests off conn against a desktop backend created
// by the 'O' request, until the service says 'D' or 'Q', the
// pipe breaks, or a byte arrives that is not a request (a
// protocol violation ends the session rather than guessing).
// Whatever happens, a created desktop is destroyed on the way
// out: the host is disposable, its desktop must not outlive
// it. Requests before 'O' (other than 'Q') are application
// errors and the channel stays in step after each.
func runDeskHostSession(conn io.ReadWriter, newBackend func() deskBackend) {
	var be deskBackend
	defer func() {
		if be != nil {
			_ = be.Destroy()
		}
	}()
	for {
		verb := make([]byte, 1)
		if _, err := io.ReadFull(conn, verb); err != nil {
			// The service went away: the session is over.
			return
		}
		switch verb[0] {
		case deskReqQuit:
			return
		case deskReqDestroy:
			// Answer first, then end: the deferred destroy
			// runs as the loop returns.
			_ = writeDeskReply(conn, deskRepOK, nil)
			return
		case deskReqOpen:
			body, err := readDeskBody(conn)
			if err != nil {
				return
			}
			var req deskOpenRequest
			if err := json.Unmarshal(body, &req); err != nil {
				if writeDeskReply(conn, deskRepError,
					[]byte(fmt.Sprintf("desk open request unreadable: %v", err))) != nil {
					return
				}
				continue
			}
			if be != nil {
				if writeDeskReply(conn, deskRepError,
					[]byte("the background desktop is already open")) != nil {
					return
				}
				continue
			}
			nb := newBackend()
			if err := nb.Create(req.Name, deskSize{W: req.Width, H: req.Height}); err != nil {
				if writeDeskReply(conn, deskRepError, []byte(err.Error())) != nil {
					return
				}
				continue
			}
			be = nb
			if writeDeskReply(conn, deskRepOK, nil) != nil {
				return
			}
		case deskReqFrame:
			qb := make([]byte, 1)
			if _, err := io.ReadFull(conn, qb); err != nil {
				return
			}
			if be == nil {
				if writeDeskReply(conn, deskRepError,
					[]byte("the background desktop is not open on this machine")) != nil {
					return
				}
				continue
			}
			fr, err := be.Capture(int(qb[0]))
			if err != nil {
				if writeDeskReply(conn, deskRepError, []byte(err.Error())) != nil {
					return
				}
				continue
			}
			if writeDeskReply(conn, deskRepFrame, fr.JPEG) != nil {
				return
			}
		case deskReqInput:
			body, err := readDeskBody(conn)
			if err != nil {
				return
			}
			if be == nil {
				if writeDeskReply(conn, deskRepError,
					[]byte("the background desktop is not open on this machine")) != nil {
					return
				}
				continue
			}
			var ev deskInputEvent
			if err := json.Unmarshal(body, &ev); err != nil {
				if writeDeskReply(conn, deskRepError,
					[]byte(fmt.Sprintf("desk input event unreadable: %v", err))) != nil {
					return
				}
				continue
			}
			if err := be.Input(ev); err != nil {
				if writeDeskReply(conn, deskRepError, []byte(err.Error())) != nil {
					return
				}
				continue
			}
			if writeDeskReply(conn, deskRepOK, nil) != nil {
				return
			}
		case deskReqWindows:
			if be == nil {
				if writeDeskReply(conn, deskRepError,
					[]byte("the background desktop is not open on this machine")) != nil {
					return
				}
				continue
			}
			blob, err := json.Marshal(be.Windows())
			if err != nil {
				if writeDeskReply(conn, deskRepError, []byte(err.Error())) != nil {
					return
				}
				continue
			}
			if writeDeskReply(conn, deskRepWindows, blob) != nil {
				return
			}
		case deskReqLaunch:
			body, err := readDeskBody(conn)
			if err != nil {
				return
			}
			if be == nil {
				if writeDeskReply(conn, deskRepError,
					[]byte("the background desktop is not open on this machine")) != nil {
					return
				}
				continue
			}
			var req deskLaunchRequest
			if err := json.Unmarshal(body, &req); err != nil {
				if writeDeskReply(conn, deskRepError,
					[]byte(fmt.Sprintf("desk launch request unreadable: %v", err))) != nil {
					return
				}
				continue
			}
			win, err := be.Launch(req.Program, req.Args)
			if err != nil {
				if writeDeskReply(conn, deskRepError, []byte(err.Error())) != nil {
					return
				}
				continue
			}
			blob, err := json.Marshal(win)
			if err != nil {
				if writeDeskReply(conn, deskRepError, []byte(err.Error())) != nil {
					return
				}
				continue
			}
			if writeDeskReply(conn, deskRepLaunch, blob) != nil {
				return
			}
		case deskReqClose:
			if be == nil {
				if writeDeskReply(conn, deskRepError,
					[]byte("the background desktop is not open on this machine")) != nil {
					return
				}
				continue
			}
			if err := be.CloseApps(); err != nil {
				if writeDeskReply(conn, deskRepError, []byte(err.Error())) != nil {
					return
				}
				continue
			}
			if writeDeskReply(conn, deskRepOK, nil) != nil {
				return
			}
		default:
			// Not a request this protocol knows: end the
			// session rather than drift out of step.
			return
		}
	}
}

// awaitDeskHostConnect waits for the desk host child's pipe
// connection to resolve: the connect itself runs on a
// goroutine at the call site (ConnectNamedPipe blocks until
// the child arrives), and this wait is what bounds it. A
// child that never connects (it failed to start, or died
// before reaching the pipe) fails the open BY NAME within the
// bound instead of wedging the caller on an unbounded OS
// wait: the 2026-10-27 desk-open froze the whole service
// behind exactly such a wait. The helper is platform-neutral
// so the bound itself is executed in CI; the Windows backend
// supplies the channel.
func awaitDeskHostConnect(connected <-chan error, bound time.Duration) error {
	select {
	case err := <-connected:
		return err
	case <-time.After(bound):
		return fmt.Errorf("the background desktop host did not connect in time")
	}
}

// deskHostClient is the service side of the protocol: one
// request in flight at a time over the pipe to the desk host.
//
// Failure rules:
//   - An 'E' reply is an application answer and the channel
//     stays in step.
//   - A transport failure (the pipe broke, a reply would not
//     frame) desynchronises request and reply beyond
//     recovery, so the client latches it: every later call
//     returns the latched error immediately instead of reading
//     a stranger's reply. The backend can latch the same way
//     when a call overruns its time bound (poison).
//   - A child that DIES underneath the channel is named, not
//     mistaken for a slow one: the backend's process watcher
//     feeds the death in through SetDeathWatch, and the
//     watcher also poisons and closes, so an exchange blocked
//     in a read wakes to this error instead of to silence.
//   - Quit and Close take NO locks and never wait: closing
//     the connection is the one move that unblocks every
//     wedged exchange, so nothing may stand in front of it.
//     (The 2026-10-27 wedge: teardown's Quit waited on the
//     exchange mutex behind an abandoned exchange still
//     blocked in its pipe read, and the teardown, the open
//     that owned it, the session lock and finally the
//     heartbeat all froze behind it.)
type deskHostClient struct {
	conn io.ReadWriteCloser

	// mu serialises whole request/reply exchanges, so at most
	// one request is ever in flight. failMu guards failErr on
	// its own: latching a failure (poison, below) must never
	// have to wait behind a wedged exchange holding mu, or the
	// latch itself would hang with the call it is rescuing.
	mu      sync.Mutex
	failMu  sync.Mutex
	seq     uint64
	failErr error

	deathMu sync.Mutex
	deathFn func() (dead bool, detail string)
}

func newDeskHostClient(conn io.ReadWriteCloser) *deskHostClient {
	return &deskHostClient{conn: conn}
}

func (c *deskHostClient) latched() error {
	c.failMu.Lock()
	defer c.failMu.Unlock()
	return c.failErr
}

func (c *deskHostClient) latch(err error) {
	c.failMu.Lock()
	defer c.failMu.Unlock()
	if c.failErr == nil {
		c.failErr = err
	}
}

// poison latches a channel failure from outside (a call that
// overran its time bound: its reply, if it ever arrives, now
// belongs to no request anyone is waiting for).
func (c *deskHostClient) poison(err error) { c.latch(err) }

// SetDeathWatch installs the child-death witness: a function
// the client consults whenever the transport fails, which
// answers whether the child process is gone and with what
// epitaph (its exit code, on Windows). A dead child's failure
// is reported BY NAME, so an operator can tell a dead desktop
// from a slow one.
func (c *deskHostClient) SetDeathWatch(fn func() (bool, string)) {
	c.deathMu.Lock()
	defer c.deathMu.Unlock()
	c.deathFn = fn
}

// deathError returns the named child-death error when the
// death watch says the child is gone, else nil.
func (c *deskHostClient) deathError() error {
	c.deathMu.Lock()
	fn := c.deathFn
	c.deathMu.Unlock()
	if fn == nil {
		return nil
	}
	dead, detail := fn()
	if !dead {
		return nil
	}
	if detail != "" {
		return fmt.Errorf("the background desktop process died (%s)", detail)
	}
	return fmt.Errorf("the background desktop process died")
}

// roundTrip sends one request frame and reads its reply. The
// request is verb byte plus an already-shaped body (the frame
// request's quality byte, the other requests' length-prefixed
// JSON), written as one buffer so request bytes cannot
// interleave either.
func (c *deskHostClient) roundTrip(verb byte, body []byte) (byte, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.latched(); err != nil {
		return 0, nil, err
	}
	frame := make([]byte, 1+len(body))
	frame[0] = verb
	copy(frame[1:], body)
	if _, err := c.conn.Write(frame); err != nil {
		return 0, nil, c.transportError("write to the background desktop host", err)
	}
	status, payload, err := readDeskReply(c.conn)
	if err != nil {
		return 0, nil, c.transportError("read from the background desktop host", err)
	}
	if status == deskRepError {
		return 0, nil, fmt.Errorf("%s", payload)
	}
	return status, payload, nil
}

// transportError shapes a channel failure: the child-death
// error when the child is gone, else the wrapped transport
// error; either way the failure latches, because the stream
// can no longer be trusted to be in step.
func (c *deskHostClient) transportError(what string, err error) error {
	if derr := c.deathError(); derr != nil {
		c.latch(derr)
		return derr
	}
	werr := fmt.Errorf("%s: %w", what, err)
	c.latch(werr)
	return werr
}

// bodyOf shapes a length-prefixed JSON request body.
func bodyOf(v any) ([]byte, error) {
	blob, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	body := make([]byte, 4+len(blob))
	binary.LittleEndian.PutUint32(body, uint32(len(blob)))
	copy(body[4:], blob)
	return body, nil
}

// Open asks the host to create the desktop. It is the first
// request of every session; its answer, success or named
// failure, is what the desk-open command reports.
func (c *deskHostClient) Open(name string, size deskSize) error {
	body, err := bodyOf(deskOpenRequest{Name: name, Width: size.W, Height: size.H})
	if err != nil {
		return err
	}
	status, _, err := c.roundTrip(deskReqOpen, body)
	if err != nil {
		return err
	}
	if status != deskRepOK {
		return fmt.Errorf("unexpected desk host reply %q to an open request", status)
	}
	return nil
}

// Frame asks the host for one captured frame. The sequence
// advances only on success, matching the backend contract the
// desk manager has always had (first frame of a session is 1).
func (c *deskHostClient) Frame(quality int) ([]byte, uint64, error) {
	if quality < 1 || quality > 100 {
		quality = 80
	}
	status, payload, err := c.roundTrip(deskReqFrame, []byte{byte(quality)})
	if err != nil {
		return nil, 0, err
	}
	if status != deskRepFrame {
		return nil, 0, fmt.Errorf("unexpected desk host reply %q to a frame request", status)
	}
	c.mu.Lock()
	c.seq++
	seq := c.seq
	c.mu.Unlock()
	return payload, seq, nil
}

// Input sends one event to be applied on the desktop, in call
// order (calls are serialised by the client mutex and the
// protocol's strict request/reply alternation).
func (c *deskHostClient) Input(ev deskInputEvent) error {
	body, err := bodyOf(ev)
	if err != nil {
		return err
	}
	status, _, err := c.roundTrip(deskReqInput, body)
	if err != nil {
		return err
	}
	if status != deskRepOK {
		return fmt.Errorf("unexpected desk host reply %q to an input request", status)
	}
	return nil
}

// Windows lists the desktop's windows as the host's backend
// reports them.
func (c *deskHostClient) Windows() ([]deskWindowInfo, error) {
	status, payload, err := c.roundTrip(deskReqWindows, nil)
	if err != nil {
		return nil, err
	}
	if status != deskRepWindows {
		return nil, fmt.Errorf("unexpected desk host reply %q to a windows request", status)
	}
	windows := []deskWindowInfo{}
	if err := json.Unmarshal(payload, &windows); err != nil {
		return nil, fmt.Errorf("desk host window list unreadable: %w", err)
	}
	return windows, nil
}

// Launch starts one program on the desktop and reports its
// window.
func (c *deskHostClient) Launch(program string, args []string) (deskWindowInfo, error) {
	body, err := bodyOf(deskLaunchRequest{Program: program, Args: args})
	if err != nil {
		return deskWindowInfo{}, err
	}
	status, payload, err := c.roundTrip(deskReqLaunch, body)
	if err != nil {
		return deskWindowInfo{}, err
	}
	if status != deskRepLaunch {
		return deskWindowInfo{}, fmt.Errorf("unexpected desk host reply %q to a launch request", status)
	}
	var win deskWindowInfo
	if err := json.Unmarshal(payload, &win); err != nil {
		return deskWindowInfo{}, fmt.Errorf("desk host launch reply unreadable: %w", err)
	}
	return win, nil
}

// CloseApps asks the host to close the desktop's windows
// gracefully.
func (c *deskHostClient) CloseApps() error {
	status, _, err := c.roundTrip(deskReqClose, nil)
	if err != nil {
		return err
	}
	if status != deskRepOK {
		return fmt.Errorf("unexpected desk host reply %q to a close request", status)
	}
	return nil
}

// Destroy asks the host to destroy the desktop; the host
// answers and then exits, so a session's host serves exactly
// one desktop. Best effort by design: teardown follows with
// the pipe close and a bounded process wait regardless of
// what this returns.
func (c *deskHostClient) Destroy() error {
	status, _, err := c.roundTrip(deskReqDestroy, nil)
	if err != nil {
		return err
	}
	if status != deskRepOK {
		return fmt.Errorf("unexpected desk host reply %q to a destroy request", status)
	}
	return nil
}

// Quit tells the host to exit, best effort, WITHOUT taking
// the exchange mutex or waiting for anything: it is called
// while the session is being torn down anyway, and a wedged
// exchange must never be able to stand in front of it (see
// the type comment). The pipe close that follows in teardown
// ends a host that never heard it.
func (c *deskHostClient) Quit() {
	_, _ = c.conn.Write([]byte{deskReqQuit})
}

// Close closes the pipe, taking no locks: it is the move that
// unblocks every exchange wedged in a read or a write, so
// teardown performs it FIRST, before any bounded wait on the
// child. A host still attached to the pipe exits when it next
// tries to read.
func (c *deskHostClient) Close() error {
	return c.conn.Close()
}

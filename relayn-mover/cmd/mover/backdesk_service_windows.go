//go:build windows

package main

// The SERVICE background desktop backend (Windows): the path
// the headless service (session 0, LocalSystem) always takes,
// chosen by newDeskBackend whenever the process's run mode is
// "service" (see backdesk_windows.go for the foreground path
// and the gate between them).
//
// This backend does NO desktop work itself. It creates a
// named pipe, births the desk host (this same exe, subcommand
// "deskhost", deskhost_windows.go) into the signed-in user's
// session via the view route's token launch
// (CreateProcessAsUser, the PERMANENT Backstage birth of
// 2026-10-28: a session-0 birth can never capture its private
// desktop, while a child born into the interactive session
// can), and speaks the protocol in deskhelper.go to it. The
// child creates the private desktop and does everything on
// it: capture, input, launches, window lists. The arrangement is
// the direct answer to the desk-open that wedged the owner's
// service on 2026-10-27 (alive but frozen: no heartbeats, no
// command answers, SCM stop refused with error 1053): in the
// old shape the desktop lived in the service's own process
// and one stuck call could freeze every lane the guard has.
// Here a stuck or crashing desktop costs a child process. The
// service supervises it:
//
//   - every exchange is bounded (deskOpTimeout, via call);
//   - a watcher waits on the child's handle: an unexpected
//     exit poisons the channel with the death's name and
//     closes the pipe, so an exchange blocked in a read wakes
//     to "the background desktop process died (exit code N)"
//     instead of to silence;
//   - teardown takes no locks and closes the pipe FIRST,
//     because closing it is what unblocks any wedged exchange;
//     only then does it wait, boundedly, on the child.
//
// The service thread itself never creates, attaches to, or
// switches to a desktop in this path. Source guards pin the
// absences (desk_guard_test.go).
//
// UNPROVEN until it runs on a real Windows machine: every part
// of this file, like the rest of the Windows desk machinery.
// CI exercises the protocol, lifecycle and auth against the
// synthetic backend and the host protocol against the real
// in-process backend behind a pipe; the Win32 supervision
// path is compile-checked only.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"relayn-mover/internal/config"
)

// pipeConn adapts the service end of the host pipe to the
// io.ReadWriteCloser the shared client speaks (pipeReader and
// writeFull live in view_windows.go).
type pipeConn struct{ h syscall.Handle }

func (c pipeConn) Read(p []byte) (int, error) { return pipeReader{c.h}.Read(p) }

func (c pipeConn) Write(p []byte) (int, error) {
	if err := writeFull(c.h, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c pipeConn) Close() error {
	if c.h != 0 {
		procDeskCloseHandle.Call(uintptr(c.h))
	}
	return nil
}

var _ io.ReadWriteCloser = pipeConn{}

var procDeskGetExitCode = kernel32Desk.NewProc("GetExitCodeProcess")

const waitObject0 = 0x00000000
const waitInfinite = 0xFFFFFFFF

// serviceDeskBackend is the deskBackend for the service path:
// a pipe, a supervised child process, and nothing else.
type serviceDeskBackend struct {
	cfg config.Desk

	size   deskSize
	client *deskHostClient
	proc   processInfo
	pipe   syscall.Handle

	// destroying marks a teardown the backend started itself,
	// so the exit watcher can tell a death it must report from
	// an ending it must stay quiet about.
	destroying atomic.Int32
}

func newServiceDeskBackend(cfg config.Desk) *serviceDeskBackend {
	return &serviceDeskBackend{cfg: cfg}
}

// call runs one host exchange with the bound and the named
// failure the desktop operations have always had: a wedged
// host must surface as an error, never as a viewer waiting
// forever. On a timeout the exchange's reply can no longer be
// trusted to belong to any request, so the channel is latched
// shut (see deskHostClient.poison) and the rest of the
// session fails by that name instead of drifting. The
// abandoned exchange goroutine stays behind the client's
// mutex until the pipe closes at teardown, which is safe
// precisely because teardown never waits on that mutex.
func (b *serviceDeskBackend) call(fn func() (any, error)) (any, error) {
	if b.client == nil {
		return nil, fmt.Errorf("background desktop host is not running")
	}
	done := make(chan deskOpResult, 1)
	go func() {
		v, err := fn()
		done <- deskOpResult{v: v, err: err}
	}()
	select {
	case res := <-done:
		return res.v, res.err
	case <-time.After(deskOpTimeout):
		b.client.poison(fmt.Errorf(
			"the background desktop host stopped answering on this machine (no result within %s)", deskOpTimeout))
		return nil, fmt.Errorf("the background desktop did not answer on this machine (no result within %s)", deskOpTimeout)
	}
}

// childExitCode reads the child's exit code when it has
// exited, for the death watch and the watcher's report.
func (b *serviceDeskBackend) childExit() (uint32, bool) {
	if b.proc.hProcess == 0 {
		return 0, false
	}
	r, _, _ := procViewWaitSingle.Call(b.proc.hProcess, 0)
	if r != waitObject0 {
		return 0, false
	}
	var code uint32
	if rr, _, _ := procDeskGetExitCode.Call(b.proc.hProcess, uintptr(unsafe.Pointer(&code))); rr == 0 {
		return 0, true // exited, code unreadable
	}
	return code, true
}

// watchChild is the supervision goroutine: it waits for the
// child to exit and, when the exit was not the backend's own
// teardown, names the death into the channel and closes the
// pipe so any exchange blocked in a read wakes to the name.
func (b *serviceDeskBackend) watchChild() {
	procViewWaitSingle.Call(b.proc.hProcess, waitInfinite)
	if b.destroying.Load() == 1 {
		return
	}
	code, exited := b.childExit()
	detail := "exit code unknown"
	if exited {
		detail = fmt.Sprintf("exit code %d", code)
	}
	if b.client != nil {
		b.client.poison(fmt.Errorf("the background desktop process died (%s)", detail))
		_ = b.client.Close()
	}
}

func (b *serviceDeskBackend) Create(name string, size deskSize) error {
	if b.client != nil {
		return fmt.Errorf("background desktop already created")
	}
	b.size = size
	fail := func(err error) error {
		b.Destroy()
		return err
	}

	// PERMANENT birth (2026-10-28): the desk host is born into
	// the interactive session, exactly like the view helper,
	// because a session-0 child's private desktop has no
	// capturable surface (the session-0 BitBlt stages were
	// falsified on the owner's machine: seed-alone build
	// 202610280350, brief-claim build 202610280418). Fail
	// closed when nobody is signed in: there is no session-0
	// fallback birth.
	sessionID, _, present, err := interactiveSessionUser()
	if err != nil {
		return fail(fmt.Errorf("desk create stage birth: interactive session lookup failed: %v. Next: ensure the Host can enumerate WTS sessions", err))
	}
	if !present {
		return fail(fmt.Errorf("desk create stage birth: no one is signed in on that machine. Next: sign in interactively (console or RDP), then open background desktop"))
	}

	// Pipe ACL: SYSTEM + Everyone GA. Repair C (Update 03)
	// tightened this to SYSTEM-only when the child was born
	// as SYSTEM from the service; the permanent birth runs
	// the child as the session user (like the view helper,
	// which always kept WD for the same reason), so the
	// session user must be able to connect. The random pipe
	// name remains the real secret.
	sddl, err := syscall.UTF16PtrFromString("D:(A;;GA;;;SY)(A;;GA;;;WD)")
	if err != nil {
		return fail(err)
	}
	var sd uintptr
	r, _, callErr := procViewConvertSDDL.Call(uintptr(unsafe.Pointer(sddl)),
		1, uintptr(unsafe.Pointer(&sd)), 0)
	if r == 0 {
		return fail(fmt.Errorf("desk create stage birth: ConvertStringSecurityDescriptor: %v", callErr))
	}
	defer procViewLocalFree.Call(sd)

	var nameBytes [8]byte
	if _, err := rand.Read(nameBytes[:]); err != nil {
		return fail(err)
	}
	pipeName := `\\.\pipe\RelaynDesk-` + hex.EncodeToString(nameBytes[:])
	sa := securityAttributes{Length: uint32(unsafe.Sizeof(securityAttributes{})), SecurityDescriptor: sd}
	pipePtr, err := syscall.UTF16PtrFromString(pipeName)
	if err != nil {
		return fail(err)
	}
	ph, _, callErr := procViewCreateNamedPipe.Call(
		uintptr(unsafe.Pointer(pipePtr)), pipeAccessDuplex, pipeWaitByte,
		1, 64*1024, 1<<20, 0, uintptr(unsafe.Pointer(&sa)))
	if ph == uintptr(syscall.InvalidHandle) {
		return fail(fmt.Errorf("desk create stage birth: CreateNamedPipe: %v", callErr))
	}
	b.pipe = syscall.Handle(ph)
	b.client = newDeskHostClient(pipeConn{b.pipe})
	b.client.SetDeathWatch(func() (bool, string) {
		code, exited := b.childExit()
		if !exited {
			return false, ""
		}
		return true, fmt.Sprintf("exit code %d", code)
	})

	// Birth the desk host into the interactive session: the
	// session user's token, this same exe, born onto
	// WinSta0\Default of that session like the view helper.
	// Creating the private desktop is still the child's first
	// job, done in the child, where a failure there is the
	// child's and not the service's. There is deliberately
	// no session-0 fallback: that birth is falsified for
	// capture, so a failed birth fails the open by name.
	var token syscall.Handle
	r, _, callErr = procViewQueryUserToken.Call(uintptr(sessionID),
		uintptr(unsafe.Pointer(&token)))
	if r == 0 {
		return fail(fmt.Errorf("desk create stage birth: WTSQueryUserToken: %v. Next: Host must run as LocalSystem (or have SeTcbPrivilege) to duplicate the interactive user's token", callErr))
	}
	defer procDeskCloseHandle.Call(uintptr(token))

	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	cmdline, err := syscall.UTF16PtrFromString(strings.Join([]string{
		quoteArg(exe), "deskhost", quoteArg(pipeName),
	}, " "))
	if err != nil {
		return fail(err)
	}
	desktop, err := syscall.UTF16PtrFromString(`WinSta0\Default`)
	if err != nil {
		return fail(err)
	}
	si := startupInfoW{desktop: desktop}
	si.cb = uint32(unsafe.Sizeof(si))
	var pi processInfo
	r, _, callErr = procViewCreateProcessAsUser.Call(uintptr(token),
		0, uintptr(unsafe.Pointer(cmdline)),
		0, 0, 0, createNoWindowV, 0, 0,
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		return fail(fmt.Errorf("desk create stage birth: CreateProcessAsUser(deskhost): %v. Next: fix interactive-session birth (token/desktop); do not fall back to session-0 CreateProcess", callErr))
	}
	b.proc = pi
	go b.watchChild()

	// ConnectNamedPipe blocks until the child connects; run
	// it on a goroutine and let awaitDeskHostConnect bound
	// the wait, so a child that failed to start can never
	// wedge the engine (the bound and its named failure live
	// in deskhelper.go, where CI executes them).
	connected := make(chan error, 1)
	go func() {
		r, _, callErr := procViewConnectNamedPipe.Call(uintptr(b.pipe), 0)
		if r == 0 {
			// ERROR_PIPE_CONNECTED (535): the child connected
			// before this call ran, which is also success.
			if errno, ok := callErr.(syscall.Errno); !ok || errno != 535 {
				connected <- fmt.Errorf("ConnectNamedPipe: %v", callErr)
				return
			}
		}
		connected <- nil
	}()
	if err := awaitDeskHostConnect(connected, 15*time.Second); err != nil {
		return fail(fmt.Errorf("desk create stage birth: %v. Next: deskhost child in the interactive session did not connect; check host.log / child exit", err))
	}

	// The open itself, bounded like every exchange: a child
	// that connected but never answers the open is killed by
	// the teardown this failure runs, and the desk-open
	// command reports the timeout by name.
	if _, err := b.call(func() (any, error) {
		return nil, b.client.Open(name, size)
	}); err != nil {
		return fail(err)
	}
	return nil
}

// teardown ends the session: mark the ending ours, close the
// pipe FIRST (it is what unblocks any wedged exchange, and
// closing takes no locks), then wait boundedly for the child
// to die and terminate it if it will not. No step here waits
// on the client mutex, on the child answering, or on anything
// else unbounded: the 2026-10-27 wedge froze exactly there.
func (b *serviceDeskBackend) teardown() {
	b.destroying.Store(1)
	if b.client != nil {
		_ = b.client.Close() // closes the pipe handle
		b.client = nil
		b.pipe = 0
	} else if b.pipe != 0 {
		procDeskCloseHandle.Call(uintptr(b.pipe))
		b.pipe = 0
	}
	if b.proc.hProcess != 0 {
		r, _, _ := procViewWaitSingle.Call(b.proc.hProcess, 2000)
		if r == waitTimeoutV {
			procViewTerminateProc.Call(b.proc.hProcess, 0)
			procViewWaitSingle.Call(b.proc.hProcess, 2000)
		}
		procDeskCloseHandle.Call(b.proc.hProcess)
		if b.proc.hThread != 0 {
			procDeskCloseHandle.Call(b.proc.hThread)
		}
		b.proc = processInfo{}
	}
}

func (b *serviceDeskBackend) Destroy() error {
	// The graceful word first, briefly: the host destroys
	// the desktop and exits. It runs in a goroutine with a
	// short bound because the exchange it rides can itself be
	// the wedged thing being torn down; teardown proceeds
	// either way.
	if b.client != nil && b.destroying.Load() == 0 {
		done := make(chan struct{})
		go func() {
			_ = b.client.Destroy()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	b.teardown()
	return nil
}

func (b *serviceDeskBackend) Capture(quality int) (deskFrame, error) {
	v, err := b.call(func() (any, error) {
		jpeg, seq, err := b.client.Frame(quality)
		if err != nil {
			return nil, err
		}
		return [2]any{jpeg, seq}, nil
	})
	if err != nil {
		return deskFrame{}, err
	}
	parts := v.([2]any)
	jpeg, seq := parts[0].([]byte), parts[1].(uint64)
	windows := b.Windows()
	return deskFrame{
		Seq: seq, W: b.size.W, H: b.size.H,
		JPEG: jpeg, Windows: windows,
	}, nil
}

func (b *serviceDeskBackend) Windows() []deskWindowInfo {
	v, err := b.call(func() (any, error) {
		return b.client.Windows()
	})
	if err != nil {
		return []deskWindowInfo{}
	}
	return v.([]deskWindowInfo)
}

func (b *serviceDeskBackend) Input(ev deskInputEvent) error {
	_, err := b.call(func() (any, error) {
		return nil, b.client.Input(ev)
	})
	return err
}

func (b *serviceDeskBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	v, err := b.call(func() (any, error) {
		return b.client.Launch(program, args)
	})
	if err != nil {
		return deskWindowInfo{}, err
	}
	return v.(deskWindowInfo), nil
}

func (b *serviceDeskBackend) CloseApps() error {
	_, err := b.call(func() (any, error) {
		return nil, b.client.CloseApps()
	})
	if err != nil {
		return err
	}
	// A beat for graceful closes to land before Destroy.
	time.Sleep(300 * time.Millisecond)
	return nil
}

//go:build windows

package main

// The view helper: the per-session half of the View Screen mode
// (see view_windows.go for the service half and the reasons).
// The service launches this same exe with the internal
// subcommand
//
//	RelaynHost.exe viewhelper \\.\pipe\RelaynView-<random>
//
// into the machine's interactive session (the console session,
// or an active RDP session: the selection rule in sessions.go),
// as that session's user, on WinSta0\Default. The helper
// attaches to the interactive desktop, connects back over the
// pipe, and then does exactly three things, forever, until told
// to stop:
//
//   - on 'F' + quality byte: if its session is no longer the
//     machine's selected interactive session, answer 'X'
//     (session gone) and exit; otherwise capture the screen
//     and answer 'F' + uint32 length + JPEG bytes. A capture
//     failure (for example the secure desktop owning the
//     screen) answers 'E' + length + reason and the helper
//     keeps running; the service surfaces that reason by name
//     (interpretViewHelperReply in view.go).
//   - on 'Q': exit.
//   - on the pipe breaking (the service stopped): exit.
//
// Capture attaches, per frame, to the session's CURRENT input
// desktop (OpenInputDesktop + SetThreadDesktop), never to a
// desktop pinned by name at launch: the screen the person is
// looking at is whatever desktop owns input NOW (Default
// normally; the Winlogon desktop at a secure prompt), and a
// helper bound to the launch-time "Default" reads a surface
// that is not the live screen, or is refused by it (the live
// find of 2026-10-27: the first frame on a real RDP session
// failed inside the helper while it sat attached to the name
// it was born with). The capture itself runs the one shared
// chain (gdicapture_windows.go): the device context comes
// from the attached desktop's own window and the blit is a
// plain copy into a compatible bitmap, DIB bits out.
//
// It has no window, no UI, no other commands and no way to be
// reached except over that pipe, whose name the service made
// random for this session alone. The protocol deliberately has
// no input verb: view-only is a product rule (view.go).
//
// Capture limits are the desk's limits: GDI BitBlt, so surfaces
// rendered purely on the GPU or as overlays can read back blank.

import (
	"encoding/binary"
	"fmt"
	"io"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32Helper   = syscall.NewLazyDLL("user32.dll")
	kernel32Helper = syscall.NewLazyDLL("kernel32.dll")

	procHelperOpenWindowStation = user32Helper.NewProc("OpenWindowStationW")
	procHelperSetProcessWinSta  = user32Helper.NewProc("SetProcessWindowStation")
	procHelperOpenDesktop       = user32Helper.NewProc("OpenDesktopW")
	procHelperOpenInputDesktop  = user32Helper.NewProc("OpenInputDesktop")
	procHelperSetThreadDesktop  = user32Helper.NewProc("SetThreadDesktop")
	procHelperGetSystemMetrics  = user32Helper.NewProc("GetSystemMetrics")
	procHelperCreateFile        = kernel32Helper.NewProc("CreateFileW")
	procHelperGetCurrentPID     = kernel32Helper.NewProc("GetCurrentProcessId")
	procHelperDebugString       = kernel32Helper.NewProc("OutputDebugStringW")
)

const (
	winstaAllAccess = 0x0000037F
)

// The helper thread's desktop handles (the helper serves on
// one locked OS thread, runViewHelper, so these need no
// synchronisation):
//
//   - helperHomeDesktop: the desktop the helper attached to
//     at startup (the session's Default desktop). It is where
//     the thread returns between captures: a capture attaches
//     to the input desktop and then comes back here, because
//     the input desktop handle is closed after each frame.
//   - helperInputDesktop: the input desktop handle opened by
//     the capture in flight, zero between captures. One
//     exception, by design: when a detach could not move the
//     thread back home, the handle stays open and stays the
//     thread's desktop until the next attach verifiably
//     moves the thread and closes it (see
//     helperDetachInputDesktop). The handle is never closed
//     out from under the thread.
var (
	helperHomeDesktop  uintptr
	helperInputDesktop uintptr
	// Per-frame attach evidence for mid-frame instrumentation
	// (OutputDebugString + refusal enrichment).
	helperLastAttachName   string
	helperLastAttachHandle uintptr
)

func helperDebug(format string, args ...any) {
	msg, err := syscall.UTF16PtrFromString("relayn viewhelper: " + fmt.Sprintf(format, args...))
	if err != nil {
		return
	}
	procHelperDebugString.Call(uintptr(unsafe.Pointer(msg)))
}

// runViewHelper is the "viewhelper" subcommand's body. It
// returns the process exit code.
func runViewHelper(args []string) int {
	runtime.LockOSThread()
	if len(args) < 1 {
		helperDebug("no pipe name given")
		return 2
	}
	pipeName := args[0]

	// Attach to the interactive window station and desktop.
	// CreateProcessAsUser already named WinSta0\Default in the
	// startup info; making it explicit keeps the capture
	// working even if a future launch path forgets to.
	if name, err := syscall.UTF16PtrFromString("WinSta0"); err == nil {
		if h, _, callErr := procHelperOpenWindowStation.Call(
			uintptr(unsafe.Pointer(name)), 0, winstaAllAccess); h != 0 {
			procHelperSetProcessWinSta.Call(h)
		} else {
			helperDebug("OpenWindowStation: %v", callErr)
		}
	}
	if name, err := syscall.UTF16PtrFromString("Default"); err == nil {
		if h, _, callErr := procHelperOpenDesktop.Call(
			uintptr(unsafe.Pointer(name)), 0, 0, desktopAllAccess); h != 0 {
			if r, _, callErr := procHelperSetThreadDesktop.Call(h); r == 0 {
				helperDebug("SetThreadDesktop: %v", callErr)
			} else {
				// The thread's home between captures: each
				// frame attaches to the input desktop and
				// returns here (helperCapture).
				helperHomeDesktop = h
			}
		} else {
			helperDebug("OpenDesktop: %v", callErr)
		}
	}

	// Serving without a home desktop is forbidden. The
	// detach contract (helperDetachInputDesktop) is built
	// on a verified return home; with no home held, every
	// frame's detach would have nowhere verified to go,
	// and the one thing this helper must never do is close
	// a desktop handle out from under its own thread (the
	// cross-frame poison, trap six). Fail closed instead:
	// a helper that could not establish its home does not
	// serve. (External review of the round-3 pack,
	// 2026-10-28: the hole was real on this startup path.)
	if helperHomeDesktop == 0 {
		helperDebug("no home desktop could be established: refusing to serve")
		return 3
	}

	// My own session id: the session this helper was planted
	// in. The view ends when it stops being the machine's
	// selected interactive session (sessions.go).
	pid, _, _ := procHelperGetCurrentPID.Call()
	var mySession uint32
	if r, _, callErr := procViewProcToSession.Call(pid,
		uintptr(unsafe.Pointer(&mySession))); r == 0 {
		helperDebug("ProcessIdToSessionId: %v", callErr)
		return 3
	}

	// Connect to the service's pipe (retry briefly: the service
	// creates the pipe before launching us, but scheduling is
	// not a contract).
	pipePtr, err := syscall.UTF16PtrFromString(pipeName)
	if err != nil {
		return 2
	}
	var pipe syscall.Handle
	for i := 0; i < 100; i++ {
		h, _, _ := procHelperCreateFile.Call(
			uintptr(unsafe.Pointer(pipePtr)), genericReadWrite, 0, 0,
			openExisting, 0, 0)
		if h != uintptr(syscall.InvalidHandle) {
			pipe = syscall.Handle(h)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pipe == 0 {
		helperDebug("could not connect to the service pipe")
		return 3
	}
	defer procDeskCloseHandle.Call(uintptr(pipe))

	reader := pipeReader{pipe}
	for {
		one := make([]byte, 1)
		if _, err := io.ReadFull(reader, one); err != nil {
			// The service went away: the view is over.
			return 0
		}
		switch one[0] {
		case 'Q':
			return 0
		case 'F':
			qb := make([]byte, 1)
			if _, err := io.ReadFull(reader, qb); err != nil {
				return 0
			}
			quality := int(qb[0])
			if !interactiveSessionAlive(mySession) {
				writeHelperReply(pipe, 'X', []byte("the signed-in session ended"))
				return 0
			}
			jpegBytes, err := helperCapture(quality)
			if err != nil {
				writeHelperReply(pipe, 'E', []byte(err.Error()))
				continue
			}
			// Keep the channel lean the same way the service
			// does for desk frames: cap the longest edge.
			if scaled, _, _, serr := scaleFrameJPEG(jpegBytes, 1600, quality); serr == nil {
				jpegBytes = scaled
			}
			if err := writeHelperReply(pipe, 'F', jpegBytes); err != nil {
				return 0
			}
		default:
			helperDebug("unknown request byte %q", one[0])
			return 4
		}
	}
}

func writeHelperReply(pipe syscall.Handle, status byte, payload []byte) error {
	head := make([]byte, 5)
	head[0] = status
	binary.LittleEndian.PutUint32(head[1:], uint32(len(payload)))
	if err := writeFull(pipe, head); err != nil {
		return err
	}
	return writeFull(pipe, payload)
}

// helperAttachInputDesktop puts the helper thread on the
// session's CURRENT input desktop, the only surface a screen
// capture may honestly read (see the file header): the desktop
// that owns input is the one being displayed, Default normally,
// the Winlogon desktop while a secure prompt owns the screen
// (in which case this open is refused by the platform and the
// refusal is the named answer the admin gets). The handle is
// kept in helperInputDesktop for helperDetachInputDesktop.
func helperAttachInputDesktop() error {
	h, _, callErr := procHelperOpenInputDesktop.Call(0, 0, desktopAllAccess)
	if h == 0 {
		return fmt.Errorf("OpenInputDesktop: %s", formatWin32Err(callErr))
	}
	if r, _, callErr := procHelperSetThreadDesktop.Call(h); r == 0 {
		procDeskCloseDesktop.Call(h)
		return fmt.Errorf("SetThreadDesktop (input desktop): %s", formatWin32Err(callErr))
	}
	// A previous frame's detach could not move the thread
	// home and deliberately left that frame's input handle
	// open (helperDetachInputDesktop): the thread has
	// verifiably moved now, so the old handle can finally
	// close. Without this, a thread that failed one detach
	// would carry a stale open handle, and the temptation
	// to close it early is exactly the poison it avoids.
	if helperInputDesktop != 0 && helperInputDesktop != h {
		procDeskCloseDesktop.Call(helperInputDesktop)
	}
	helperInputDesktop = h
	name := "unreadable"
	if n, ok := captureDesktopName(h); ok {
		name = n
	}
	helperLastAttachName = name
	helperLastAttachHandle = h
	helperDebug("frame attach name=%q handle=0x%X", name, h)
	return nil
}

// helperDetachInputDesktop returns the helper thread to its
// home desktop and closes the input desktop handle opened by
// helperAttachInputDesktop. It runs after every capture,
// success or failure: the next frame opens the input desktop
// afresh, because which desktop owns input can change between
// frames (a secure prompt appearing and clearing is exactly
// that change).
//
// The return home is VERIFIED, and that is load-bearing. The
// first version discarded the switch's result and closed the
// input handle unconditionally: on any frame where the
// switch back had in fact failed, the thread stayed attached
// to the very desktop whose handle was then closed, and
// every later frame began from a thread whose desktop
// association pointed at a closed handle, a cross-frame
// poison no fresh capture chain can outrun. A failed return
// is now named to the caller and the handle is left open
// (helperAttachInputDesktop closes it once the thread has
// verifiably moved), so a detach can fail one frame loudly
// instead of failing every later frame quietly.
func helperDetachInputDesktop() error {
	if helperInputDesktop == 0 {
		return nil
	}
	if helperHomeDesktop == 0 {
		// No verified home exists to return to (the startup
		// hard-fail in runViewHelper makes this unreachable
		// in practice; the guard stands so the close below
		// can never be reached without a verified return).
		// The input handle is left open rather than closed
		// under the thread: closing it here would recreate
		// the poison this function exists to prevent.
		return fmt.Errorf("no home desktop: the input desktop is left open rather than closed under the thread")
	}
	if r, _, callErr := procHelperSetThreadDesktop.Call(helperHomeDesktop); r == 0 {
		return fmt.Errorf("SetThreadDesktop (return to home desktop): %v", callErr)
	}
	procDeskCloseDesktop.Call(helperInputDesktop)
	helperInputDesktop = 0
	return nil
}

// helperCapture grabs the interactive screen once. It first
// attaches to the session's input desktop (above), then runs
// the one shared capture chain (gdicapture_windows.go) that
// the background desktop also uses: the device context comes
// from the attached desktop's own window, and the blit is a
// plain copy (screenCaptureRop in deskhelper.go). This chain
// used to be a private copy here whose blit also carried the
// layered-window flag: on the owner's Remote Desktop session
// that widened read was refused on rights grounds on every
// frame (2026-10-27, "BitBlt: Access is denied."), and the
// flag is gone from the chain for good.
func helperCapture(quality int) ([]byte, error) {
	wall0 := time.Now()
	if err := helperAttachInputDesktop(); err != nil {
		return nil, err
	}
	w, _, _ := procHelperGetSystemMetrics.Call(0) // SM_CXSCREEN
	h, _, _ := procHelperGetSystemMetrics.Call(1) // SM_CYSCREEN
	var frame []byte
	var err error
	if w == 0 || h == 0 {
		err = fmt.Errorf("the screen reports no size")
	} else {
		frame, err = captureDesktopJPEG(int(w), int(h), quality)
	}
	inst := lastCaptureInstrument
	blitMs := inst.BlitNs / int64(time.Millisecond)
	helperDebug("frame capture attach name=%q handle=0x%X wall=%s blit=%dms tag=%s errno=%d (%s)",
		helperLastAttachName, helperLastAttachHandle, time.Since(wall0), blitMs, inst.Tag, inst.Errno, win32ErrnoName(inst.Errno))
	if err != nil {
		// Product-surface wording change: helper refusals now
		// carry attach name/handle, blit timing, mid-frame tag,
		// and the symbolic errno. Flagged in
		// out/03-midframe-against-round4.md.
		err = fmt.Errorf("%v [attach %q handle=0x%X blit=%dms %s errno=%d %s]",
			err, helperLastAttachName, helperLastAttachHandle, blitMs, inst.Tag, inst.Errno, win32ErrnoName(inst.Errno))
	}
	// The detach is part of this frame's answer, not a
	// deferred shrug: a detach that could not return the
	// thread home is named even when the capture itself
	// succeeded, because the thread's desktop state is the
	// next frame's starting condition (see
	// helperDetachInputDesktop). A captured frame is worth
	// less than a helper whose state can still be trusted.
	if derr := helperDetachInputDesktop(); derr != nil {
		if err != nil {
			return nil, fmt.Errorf("%v; and the return from the input desktop failed too: %v", err, derr)
		}
		return nil, derr
	}
	return frame, err
}

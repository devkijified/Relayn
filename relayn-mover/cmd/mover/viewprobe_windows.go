//go:build windows

package main

// The viewprobe twin: a service-born child launched through
// the EXACT view-helper birth route (launchViewRouteChild in
// view_birth_windows.go), which then runs the standalone
// probe's stage list inside the interactive session and
// returns the log over the pipe as an 'L' reply.
//
// Subcommand:
//
//	RelaynHost.exe viewprobe \\.\pipe\RelaynViewProbe-<hex> [paint]
//
// The service process never touches GDI or desktops; this
// child does all of that. The log is the measurement that
// convicts or clears the birth hypothesis (ask 1).

import (
	"bytes"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var procViewprobeGetDesktopWindow = user32Desk.NewProc("GetDesktopWindow")

func twinErrnoName(e uintptr) string {
	switch e {
	case 0:
		return "ERROR_SUCCESS"
	case 5:
		return "ERROR_ACCESS_DENIED"
	case 6:
		return "ERROR_INVALID_HANDLE"
	case 8:
		return "ERROR_NOT_ENOUGH_MEMORY"
	case 87:
		return "ERROR_INVALID_PARAMETER"
	}
	return "UNKNOWN_ERRNO"
}

func probeLine(buf *bytes.Buffer, format string, args ...any) {
	line := time.Now().Format("15:04:05.000") + " " + fmt.Sprintf(format, args...)
	buf.WriteString(line)
	buf.WriteString("\r\n")
	helperDebug("viewprobe: " + line)
}

// runViewProbe is the "viewprobe" subcommand body. Returns the
// process exit code. Args: [pipeName] optional "paint".
func runViewProbe(args []string) int {
	runtime.LockOSThread()
	if len(args) < 1 {
		helperDebug("viewprobe: no pipe name given")
		return 2
	}
	pipeName := args[0]
	doPaint := false
	for _, a := range args[1:] {
		if a == "paint" {
			doPaint = true
		}
	}

	var buf bytes.Buffer
	probeLine(&buf, "=== RelaynHost viewprobe birth=service-via-CreateProcessAsUser paint=%v ===", doPaint)

	// Same station/desktop attach shape as the view helper's
	// home: WinSta0 then Default, fail-closed if no home.
	if name, err := syscall.UTF16PtrFromString("WinSta0"); err == nil {
		if h, _, callErr := procHelperOpenWindowStation.Call(
			uintptr(unsafe.Pointer(name)), 0, winstaAllAccess); h != 0 {
			procHelperSetProcessWinSta.Call(h)
			probeLine(&buf, "OpenWindowStation(WinSta0): ok handle=0x%X", h)
		} else {
			probeLine(&buf, "OpenWindowStation(WinSta0): FAIL %v", callErr)
		}
	}
	if name, err := syscall.UTF16PtrFromString("Default"); err == nil {
		if h, _, callErr := procHelperOpenDesktop.Call(
			uintptr(unsafe.Pointer(name)), 0, 0, desktopAllAccess); h != 0 {
			if r, _, callErr := procHelperSetThreadDesktop.Call(h); r == 0 {
				probeLine(&buf, "SetThreadDesktop(Default): FAIL %v", callErr)
				procDeskCloseDesktop.Call(h)
			} else {
				helperHomeDesktop = h
				probeLine(&buf, "SetThreadDesktop(Default): ok handle=0x%X", h)
			}
		} else {
			probeLine(&buf, "OpenDesktop(Default): FAIL %v", callErr)
		}
	}
	if helperHomeDesktop == 0 {
		probeLine(&buf, "no home desktop could be established: refusing to probe")
		_ = viewprobeConnectAndSend(pipeName, buf.Bytes())
		return 3
	}

	logViewProbeContext(&buf)

	if doPaint {
		if err := viewprobePaintSeed(&buf); err != nil {
			probeLine(&buf, "paint seed: FAIL %v", err)
		}
	}

	viewprobeCaptureAttempt(&buf, "A (GetDesktopWindow + GetDC(hwnd))", true)
	viewprobeCaptureAttempt(&buf, "B (GetDC(0))", false)

	probeLine(&buf, "=== viewprobe done ===")
	if err := viewprobeConnectAndSend(pipeName, buf.Bytes()); err != nil {
		helperDebug("viewprobe: could not return log: %v", err)
		return 3
	}
	return 0
}

func viewprobeConnectAndSend(pipeName string, payload []byte) error {
	pipePtr, err := syscall.UTF16PtrFromString(pipeName)
	if err != nil {
		return err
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
		return fmt.Errorf("could not connect to the service pipe")
	}
	defer procDeskCloseHandle.Call(uintptr(pipe))
	return writeHelperReply(pipe, 'L', payload)
}

func logViewProbeContext(buf *bytes.Buffer) {
	probeLine(buf, "--- context (service-born twin) ---")
	pid, _, _ := procHelperGetCurrentPID.Call()
	var sid uint32
	if r, _, callErr := procViewProcToSession.Call(pid, uintptr(unsafe.Pointer(&sid))); r == 0 {
		probeLine(buf, "session id: FAIL %v", callErr)
	} else {
		probeLine(buf, "session id: %d", sid)
	}
	// Station + thread desktop + input desktop (reuse product naming).
	probeLine(buf, "ground tag now: %s", captureGroundTag())
	w, _, _ := procHelperGetSystemMetrics.Call(0)
	h, _, _ := procHelperGetSystemMetrics.Call(1)
	probeLine(buf, "screen metrics: %dx%d", w, h)
	probeLine(buf, "birth: CreateProcessAsUser from session-0 service; CREATE_NO_WINDOW; lpEnvironment NULL; lpDesktop WinSta0\\Default")
}

// viewprobePaintSeed creates a visible window on Default and
// force-paints it. This is the twin's optional paint chair on
// the interactive Default desktop (distinct from the private-
// desktop paint gate, which remains unspoken).
func viewprobePaintSeed(buf *bytes.Buffer) error {
	probeLine(buf, "--- paint seed on Default ---")
	// Minimal: FillRect on a memory DC is not enough; we need a
	// real top-level window. Use a message-only-free visible
	// window via CreateWindowExW on the current desktop.
	user32 := syscall.NewLazyDLL("user32.dll")
	gdi32 := syscall.NewLazyDLL("gdi32.dll")
	procCreateWindowEx := user32.NewProc("CreateWindowExW")
	procShowWindow := user32.NewProc("ShowWindow")
	procUpdateWindow := user32.NewProc("UpdateWindow")
	procDestroyWindow := user32.NewProc("DestroyWindow")
	procGetDC := user32.NewProc("GetDC")
	procReleaseDC := user32.NewProc("ReleaseDC")
	procFillRect := user32.NewProc("FillRect")
	procCreateSolidBrush := gdi32.NewProc("CreateSolidBrush")
	procDeleteObject := gdi32.NewProc("DeleteObject")

	className, _ := syscall.UTF16PtrFromString("STATIC")
	title, _ := syscall.UTF16PtrFromString("RelaynViewProbePaint")
	const (
		wsVisible = 0x10000000
		wsPopup   = 0x80000000
		swShow    = 5
		colorRed  = 0x000000FF // BGR red
	)
	hwnd, _, callErr := procCreateWindowEx.Call(
		0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)),
		wsPopup|wsVisible, 40, 40, 240, 180, 0, 0, 0, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowEx: %v", callErr)
	}
	defer procDestroyWindow.Call(hwnd)
	procShowWindow.Call(hwnd, swShow)
	procUpdateWindow.Call(hwnd)
	hdc, _, _ := procGetDC.Call(hwnd)
	if hdc != 0 {
		brush, _, _ := procCreateSolidBrush.Call(colorRed)
		if brush != 0 {
			var rc struct{ left, top, right, bottom int32 }
			rc.right, rc.bottom = 240, 180
			procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brush)
			procDeleteObject.Call(brush)
		}
		procReleaseDC.Call(hwnd, hdc)
	}
	probeLine(buf, "paint seed: window 0x%X shown and filled", hwnd)
	return nil
}

// viewprobeCaptureAttempt mirrors the standalone probe's one
// attempt: every stage PASS/FAIL with errno, stop at first
// refusal. viaDesktopWindow selects recipe A vs B.
func viewprobeCaptureAttempt(buf *bytes.Buffer, label string, viaDesktopWindow bool) {
	probeLine(buf, "attempt %s", label)
	w, _, _ := procHelperGetSystemMetrics.Call(0)
	h, _, _ := procHelperGetSystemMetrics.Call(1)
	if w == 0 || h == 0 {
		probeLine(buf, "  [metrics] FAIL zero screen size")
		return
	}
	var srcDC uintptr
	if viaDesktopWindow {
		hwnd, _, callErr := procViewprobeGetDesktopWindow.Call()
		if hwnd == 0 {
			probeLine(buf, "  [GetDesktopWindow] FAIL %v", callErr)
			return
		}
		probeLine(buf, "  [GetDesktopWindow] PASS hwnd=0x%X", hwnd)
		dc, _, callErr := procDeskGetDC.Call(hwnd)
		if dc == 0 {
			probeLine(buf, "  [GetDC(hwnd)] FAIL %v", callErr)
			return
		}
		srcDC = dc
		probeLine(buf, "  [GetDC(hwnd)] PASS")
		defer procDeskReleaseDC.Call(hwnd, srcDC)
	} else {
		dc, _, callErr := procDeskGetDC.Call(0)
		if dc == 0 {
			probeLine(buf, "  [GetDC(0)] FAIL %v", callErr)
			return
		}
		srcDC = dc
		probeLine(buf, "  [GetDC(0)] PASS")
		defer procDeskReleaseDC.Call(0, srcDC)
	}
	memDC, _, callErr := procDeskCreateCompatDC.Call(srcDC)
	if memDC == 0 {
		probeLine(buf, "  [CreateCompatibleDC] FAIL %v", callErr)
		return
	}
	probeLine(buf, "  [CreateCompatibleDC] PASS")
	defer procDeskDeleteDC.Call(memDC)
	bmp, _, callErr := procDeskCreateCompatBmp.Call(srcDC, w, h)
	if bmp == 0 {
		probeLine(buf, "  [CreateCompatibleBitmap] FAIL %v", callErr)
		return
	}
	probeLine(buf, "  [CreateCompatibleBitmap] PASS")
	defer procDeskDeleteObject.Call(bmp)
	old, _, _ := procDeskSelectObject.Call(memDC, bmp)
	if old == 0 || old == ^uintptr(0) {
		probeLine(buf, "  [SelectObject] FAIL")
		return
	}
	probeLine(buf, "  [SelectObject] PASS")
	defer procDeskSelectObject.Call(memDC, old)
	r, _, callErr := procDeskBitBlt.Call(memDC, 0, 0, w, h, srcDC, 0, 0, uintptr(screenCaptureRop()))
	if r == 0 {
		errno := uintptr(0)
		if e, ok := callErr.(syscall.Errno); ok {
			errno = uintptr(e)
		}
		probeLine(buf, "  [BitBlt] FAIL errno=%d %s (%v)", errno, twinErrnoName(errno), callErr)
		return
	}
	probeLine(buf, "  [BitBlt] PASS")
	procDeskSelectObject.Call(memDC, old)
	bmi := bitmapInfoHeader{
		biSize: 40, biWidth: int32(w), biHeight: -int32(h),
		biPlanes: 1, biBitCount: 32,
	}
	pixels := make([]byte, int(w)*int(h)*4)
	r, _, callErr = procDeskGetDIBits.Call(memDC, bmp, 0, h,
		uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&bmi)), 0)
	if r == 0 {
		errno := uintptr(0)
		if e, ok := callErr.(syscall.Errno); ok {
			errno = uintptr(e)
		}
		probeLine(buf, "  [GetDIBits] FAIL lines=0 errno=%d %s (%v)", errno, twinErrnoName(errno), callErr)
		return
	}
	probeLine(buf, "  [GetDIBits] PASS lines=%d", r)
	probeLine(buf, "  FULL CAPTURE OK %dx%d", w, h)
}

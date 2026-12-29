//go:build windows

package main

// The FOREGROUND background desktop backend (Windows): the
// path taken when the headless loop runs in a person's own
// interactive session (the self-plant fallback), never when it
// runs as the session-0 service. newDeskBackend below is the
// gate: run mode "service" gets the helper-based backend in
// backdesk_service_windows.go, everything else gets this one.
//
// In this foreground context the process shares the signed-in
// user's window station (WinSta0). Create makes a desktop
// there with CreateDesktop. That desktop is not the interactive
// desktop: nothing on it renders on the user's screen and no
// taskbar lists its windows. All work on it happens from one
// dedicated OS thread (desktop affinity is per-thread): the
// thread attaches to the desktop (SetThreadDesktop) at Create.
// Capture reads the attached desktop directly and never needs
// it to be the input desktop; only INPUT makes it the
// station's input desktop (SwitchDesktop), because SendInput
// routes to the input desktop and to nothing else. A process
// running interactively may do that; a session-0 service may
// NOT run this code in its own process at all, which is
// exactly why the service never does: on the owner's real RDP
// the original in-service capture died with "Access is
// denied" (2026-10-27), and the helper-based backend exists
// because of it. The switch here is station-local to the
// foreground process's own station: it changes nothing in any
// OTHER session, whose station and input desktop are
// different objects entirely.
//
// One station rule governs BOTH paths and bit the service
// path a second time (first capture, 2026-10-27, after the
// wedge fix): SwitchDesktop exists only on the interactive
// window station. The desk host child is born on the
// SERVICE's non-interactive station (spawned with no desktop
// named, so it inherits the SCM's), where a desktop can be
// created and attached to but never switched to: access
// denied, at the first capture's attach, after Create had
// already succeeded. So the child (marked serviceChild by the
// deskhost factory, and only the child) first takes up its
// session's interactive station, session 0's WinSta0, which
// session-0 isolation keeps invisible to every console and
// RDP user, and creates the desktop there; see
// enterInteractiveWindowStation and deskStationMoveNeeded
// (backdesk.go). And Capture no longer calls SwitchDesktop at
// all (see Capture), so the first-capture path can never die
// on that call again whatever station the desktop lives on.
//
// PERMANENT desk path (08/09, CODE-PROVEN in tree 2026-10-28):
// Capture and Create warm-up use EnumDesktopWindows +
// PrintWindow(PW_RENDERFULLCONTENT) composite
// (deskcapture_windows.go): NOT captureDesktopJPEG /
// GetDC(0)+BitBlt. Session-0 BitBlt stages were FALSIFIED on
// the machine (seed-alone 202610280350; brief claim+restore
// 202610280418). Create success path does NOT SwitchDesktop /
// leave-as-input. Capture never SwitchDesktop. Service births
// deskhost via CreateProcessAsUser into the interactive
// session (backdesk_service_windows.go). Input prefers
// PostMessage to windows on RelaynDesk (no SendInput /
// SwitchDesktop required). Owner-machine PROVEN only after
// stamp + Open background desktop streams.
//
// UNPROVEN until it runs on a real Windows machine: every part of
// this file. CI exercises the protocol, lifecycle and auth against
// the synthetic backend; the Win32 path is compile-checked
// (build + vet for GOOS=windows) but has never executed here.

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"relayn-mover/internal/config"
)

// platformDeskCapable: Windows can always host the private
// desktop (the service context can create one in session 0; an
// interactive run creates it on the caller's own station, equally
// invisible to other sessions).
func platformDeskCapable() bool { return true }

// newDeskBackend is the gate between the two real backends, and
// run mode is the whole of the law: a process the SCM launched
// (headlessRunMode "service", set in serviceMain before the
// loop starts) gets the helper-based backend, which keeps every
// desktop call inside the disposable desk host child; any
// other run (the foreground fallback) gets the attached-thread
// backend in this file, in-process. The child's own first act
// on the service path is to take up the interactive window
// station (see Create), because the switch input needs is
// lawful only there. A test pins both halves of this
// arrangement (desk_guard_test.go).
func newDeskBackend(cfg config.Desk) deskBackend {
	if headlessRunMode == "service" {
		return newServiceDeskBackend(cfg)
	}
	return &windowsDeskBackend{}
}

var (
	user32Desk   = syscall.NewLazyDLL("user32.dll")
	gdi32Desk    = syscall.NewLazyDLL("gdi32.dll")
	kernel32Desk = syscall.NewLazyDLL("kernel32.dll")

	procDeskCreateDesktopW         = user32Desk.NewProc("CreateDesktopW")
	procDeskOpenDesktopW           = user32Desk.NewProc("OpenDesktopW")
	procDeskCloseDesktop           = user32Desk.NewProc("CloseDesktop")
	procDeskSetThreadDesktop       = user32Desk.NewProc("SetThreadDesktop")
	procDeskSwitchDesktop          = user32Desk.NewProc("SwitchDesktop")
	procDeskOpenWindowStation      = user32Desk.NewProc("OpenWindowStationW")
	procDeskSetProcessWinSta       = user32Desk.NewProc("SetProcessWindowStation")
	procDeskGetProcessWinSta       = user32Desk.NewProc("GetProcessWindowStation")
	procDeskGetUserObjectInfo      = user32Desk.NewProc("GetUserObjectInformationW")
	procDeskEnumDesktopWins        = user32Desk.NewProc("EnumDesktopWindows")
	procDeskGetWindowTextW         = user32Desk.NewProc("GetWindowTextW")
	procDeskGetClassNameW          = user32Desk.NewProc("GetClassNameW")
	procDeskIsWindowVisible        = user32Desk.NewProc("IsWindowVisible")
	procDeskGetWindowRect          = user32Desk.NewProc("GetWindowRect")
	procDeskGetWindowThreadId      = user32Desk.NewProc("GetWindowThreadProcessId")
	procDeskGetForegroundWin       = user32Desk.NewProc("GetForegroundWindow")
	procDeskPostMessageW           = user32Desk.NewProc("PostMessageW")
	procDeskSendInput              = user32Desk.NewProc("SendInput")
	procDeskScreenToClient         = user32Desk.NewProc("ScreenToClient")
	procDeskChildWindowFromPointEx = user32Desk.NewProc("ChildWindowFromPointEx")
	procDeskGetDC                  = user32Desk.NewProc("GetDC")
	procDeskReleaseDC              = user32Desk.NewProc("ReleaseDC")
	procDeskCreateProcessW         = kernel32Desk.NewProc("CreateProcessW")
	procDeskCloseHandle            = kernel32Desk.NewProc("CloseHandle")

	procDeskCreateCompatDC   = gdi32Desk.NewProc("CreateCompatibleDC")
	procDeskCreateCompatBmp  = gdi32Desk.NewProc("CreateCompatibleBitmap")
	procDeskCreateDIBSection = gdi32Desk.NewProc("CreateDIBSection")
	procDeskSelectObject     = gdi32Desk.NewProc("SelectObject")
	procDeskBitBlt           = gdi32Desk.NewProc("BitBlt")
	procDeskGetDIBits        = gdi32Desk.NewProc("GetDIBits")
	procDeskGdiFlush         = gdi32Desk.NewProc("GdiFlush")
	procDeskDeleteDC         = gdi32Desk.NewProc("DeleteDC")
	procDeskDeleteObject     = gdi32Desk.NewProc("DeleteObject")
	procDeskCreateSolidBrush = gdi32Desk.NewProc("CreateSolidBrush")

	// Seed-window surface realization (Create-time INFERENCE repair).
	procDeskRegisterClassExW = user32Desk.NewProc("RegisterClassExW")
	procDeskCreateWindowExW  = user32Desk.NewProc("CreateWindowExW")
	procDeskShowWindow       = user32Desk.NewProc("ShowWindow")
	procDeskUpdateWindow     = user32Desk.NewProc("UpdateWindow")
	procDeskDestroyWindow    = user32Desk.NewProc("DestroyWindow")
	procDeskDefWindowProcW   = user32Desk.NewProc("DefWindowProcW")
	procDeskGetClientRect    = user32Desk.NewProc("GetClientRect")
	procDeskFillRect         = user32Desk.NewProc("FillRect")
	procDeskInvalidateRect   = user32Desk.NewProc("InvalidateRect")
	procDeskGetModuleHandleW = kernel32Desk.NewProc("GetModuleHandleW")
)

const (
	desktopAllAccess = 0x01FF // READOBJECTS|CREATEWINDOW|...|SWITCHDESKTOP
	uoiName          = 2
	wmClose          = 0x0010
	wmPaint          = 0x000F
	wmMouseMove      = 0x0200
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonDblClk  = 0x0206
	wmRButtonDown    = 0x0204
	wmRButtonUp      = 0x0205
	wmMButtonDown    = 0x0207
	wmMButtonUp      = 0x0208
	wmMouseWheel     = 0x020A
	wmKeyDown        = 0x0100
	wmKeyUp          = 0x0101
	wmChar           = 0x0102
	mkLButton        = 0x0001
	mkRButton        = 0x0002
	mkMButton        = 0x0010

	// Seed window styles and size for Create-time surface
	// realization (INFERENCE until machine verdict).
	deskSeedSWShow             = 5 // SW_SHOW
	deskSeedSWHide             = 0 // SW_HIDE
	deskSeedWSPopup            = 0x80000000
	deskSeedWSVis              = 0x10000000
	deskSeedWSBorder           = 0x00800000
	deskSeedColorWin           = 5    // COLOR_WINDOW
	deskSeedClassAlreadyExists = 1410 // ERROR_CLASS_ALREADY_EXISTS
	deskSeedW                  = 64
	deskSeedH                  = 64
	deskSeedWarmQuality        = 80

	// The INPUT types and MOUSEEVENTF/KEYEVENTF flags live in
	// deskhelper_windows.go beside the record builders, which
	// the helper surface and this backend now share.
)

// startupInfoW mirrors STARTUPINFOW (104 bytes on amd64).
type startupInfoW struct {
	cb           uint32
	_            uint32
	reserved     *uint16
	desktop      *uint16
	title        *uint16
	x, y         uint32
	xSize, ySize uint32
	xCount, yCnt uint32
	fillAttr     uint32
	flags        uint32
	showWindow   uint16
	cbReserved2  uint16
	_            uint32
	lpReserved2  *byte
	hStdInput    uintptr
	hStdOutput   uintptr
	hStdError    uintptr
}

// processInfo mirrors PROCESS_INFORMATION.
type processInfo struct {
	hProcess    uintptr
	hThread     uintptr
	dwProcessId uint32
	dwThreadId  uint32
}

// Compile-time layout pins: if a future edit drifts either
// struct from the documented Win32 layout (STARTUPINFOW is
// 104 bytes on amd64, PROCESS_INFORMATION 24), one of these
// array bounds goes negative and the Windows build stops
// instead of handing CreateProcess a corrupt startup record.
// The readable assertions live in win32_layout_windows_test.go.
var (
	_ [int(unsafe.Sizeof(startupInfoW{})) - 104]byte
	_ [104 - int(unsafe.Sizeof(startupInfoW{}))]byte
	_ [int(unsafe.Sizeof(processInfo{})) - 24]byte
	_ [24 - int(unsafe.Sizeof(processInfo{}))]byte
)

// bitmapInfoHeader mirrors BITMAPINFOHEADER (40 bytes).
type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type winRect struct {
	left, top, right, bottom int32
}

// deskWndClassEx matches WNDCLASSEXW on 64-bit Windows.
type deskWndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

// deskOp is one unit of work for the desktop thread.
type deskOp struct {
	fn   func(b *windowsDeskBackend) (any, error)
	done chan deskOpResult
}

type deskOpResult struct {
	v   any
	err error
}

// windowsDeskBackend serialises every desktop operation onto one
// locked OS thread: desktop handles and attachment are thread
// state, so no operation may wander.
type windowsDeskBackend struct {
	jobs    chan deskOp
	started bool

	// serviceChild marks the backend that runs inside the
	// disposable desk host child on the service path (set only
	// by the factory in deskhost_windows.go). A service child
	// is born on the service's non-interactive window station,
	// where SwitchDesktop is refused by platform rule, so its
	// Create first takes up the session's interactive station
	// (see deskStationMoveNeeded). The foreground backend (this
	// process, a person's session) leaves it false and never
	// moves: it is already on the interactive station.
	serviceChild bool

	// Everything below is owned by the worker thread alone.
	hdesk    uintptr
	deskPath string // "<station>\<desktop>" for CreateProcess
	size     deskSize
	seq      uint64
	procs    map[uint32]string // pid -> program (launched by us)

	// seedHwnd is the Create-time surface-realization window
	// (INFERENCE until paint-gate / machine verdict). Kept
	// alive for the desktop's life; destroyed in Destroy while
	// still attached to RelaynDesk, before leave-Default.
	seedHwnd uintptr

	// inputCapture is the HWND that received mouse-down; moves
	// and up reuse it so drags stay on one window (explorer
	// icon drag / window move). Cleared on up / dblclick end.
	inputCapture uintptr
}

func (b *windowsDeskBackend) startWorker() {
	if b.started {
		return
	}
	b.started = true
	b.jobs = make(chan deskOp, 4)
	go func() {
		runtime.LockOSThread()
		for op := range b.jobs {
			v, err := op.fn(b)
			op.done <- deskOpResult{v: v, err: err}
		}
	}()
}

// deskOpTimeout bounds every desktop operation. The worker
// thread runs the real window-station calls; if one wedges (a
// station call that never returns), the caller must hear a named
// failure, not wait forever: an unbounded wait here is what left
// the Viewer sitting on "Waiting for the machine to answer..."
// with no error anywhere (live find, 2026-10-27).
const deskOpTimeout = 30 * time.Second

func (b *windowsDeskBackend) do(fn func(b *windowsDeskBackend) (any, error)) (any, error) {
	if !b.started {
		return nil, fmt.Errorf("background desktop worker not started")
	}
	done := make(chan deskOpResult, 1)
	// Secondary repair B (Update 03): the send onto jobs was
	// unbounded. If the worker wedges inside a Win32 call, up
	// to four timed-out callers fill the buffer and the next
	// do blocks forever on send. Bound the send the same way
	// the receive is bounded.
	select {
	case b.jobs <- deskOp{fn: fn, done: done}:
	case <-time.After(deskOpTimeout):
		// Product-surface wording change: new named refusal when
		// the worker will not accept a job. Flagged in
		// out/04-secondary-desk-defects.md.
		return nil, fmt.Errorf("the background desktop worker did not accept this job within %s (the worker is wedged or its queue is full)", deskOpTimeout)
	}
	select {
	case res := <-done:
		return res.v, res.err
	case <-time.After(deskOpTimeout):
		return nil, fmt.Errorf("the background desktop did not answer on this machine (no result within %s)", deskOpTimeout)
	}
}

// stationName reads the current window station's name.
func stationName() (string, error) {
	h, _, callErr := procDeskGetProcessWinSta.Call()
	if h == 0 {
		return "", fmt.Errorf("GetProcessWindowStation: %v", callErr)
	}
	buf := make([]uint16, 128)
	var needed uint32
	r, _, callErr := procDeskGetUserObjectInfo.Call(h, uoiName,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return "", fmt.Errorf("GetUserObjectInformation: %v", callErr)
	}
	return syscall.UTF16ToString(buf), nil
}

// enterInteractiveWindowStation moves this process onto its
// session's interactive window station (WinSta0), so the
// desktops it creates live where SwitchDesktop is lawful (see
// the file header for the denial that taught this). Only the
// desk host child ever calls it: the child is disposable and
// exists for the desktop alone, so moving its process station
// is safe, and session 0's WinSta0 is invisible to every user
// (session-0 isolation). The station handle is deliberately
// left open for the child's life: the child exits with the
// session, and the assignment is what matters, not the handle.
// A failure is named for what it is, so an open that cannot
// proceed reports this, not a misleading capture error later.
func enterInteractiveWindowStation() error {
	name, err := syscall.UTF16PtrFromString("WinSta0")
	if err != nil {
		return err
	}
	h, _, callErr := procDeskOpenWindowStation.Call(
		uintptr(unsafe.Pointer(name)), 0, winstaAllAccess)
	if h == 0 {
		return fmt.Errorf("the background desktop host could not open the interactive window station: %v", callErr)
	}
	if r, _, callErr := procDeskSetProcessWinSta.Call(h); r == 0 {
		return fmt.Errorf("the background desktop host could not take up the interactive window station: %v", callErr)
	}
	return nil
}

// deskSeedWndProcCallback keeps the seed WndProc reachable so
// the GC cannot collect the syscall callback while the window
// lives. Package-level on purpose: NewCallback must outlive the
// HWND that uses it.
var deskSeedWndProcCallback = syscall.NewCallback(deskSeedWndProc)

// deskSeedWndProc paints the seed client red on WM_PAINT so
// UpdateWindow has real work; everything else goes to
// DefWindowProcW. INFERENCE surface helper only.
func deskSeedWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	if msg == wmPaint {
		var rc winRect
		procDeskGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		hdc, _, _ := procDeskGetDC.Call(hwnd)
		if hdc != 0 {
			// COLORREF RGB(255,0,0) = 0x000000FF: non-black so a
			// later pixel check could see the seed.
			brush, _, _ := procDeskCreateSolidBrush.Call(0x000000FF)
			if brush != 0 {
				procDeskFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brush)
				procDeskDeleteObject.Call(brush)
			}
			procDeskReleaseDC.Call(hwnd, hdc)
		}
		return 0
	}
	r, _, _ := procDeskDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

// leavePrivateDesktopOntoDefault moves the worker off RelaynDesk
// onto Default so CloseDesktop on the private handle is lawful
// (see Destroy / Update 03 repair A).
func leavePrivateDesktopOntoDefault() (uintptr, error) {
	name, err := syscall.UTF16PtrFromString("Default")
	if err != nil {
		return 0, err
	}
	hDef, _, callErr := procDeskOpenDesktopW.Call(
		uintptr(unsafe.Pointer(name)), 0, 0, desktopAllAccess)
	if hDef == 0 {
		return 0, fmt.Errorf("OpenDesktop(Default) before CloseDesktop: %v", callErr)
	}
	if r, _, callErr := procDeskSetThreadDesktop.Call(hDef); r == 0 {
		procDeskCloseDesktop.Call(hDef)
		return 0, fmt.Errorf("SetThreadDesktop(Default) before CloseDesktop: %v", callErr)
	}
	return hDef, nil
}

// abortCreateDesktop tears down a half-built Create: destroy any
// seed, leave onto Default, CloseDesktop the private handle.
// Fail-closed helper; the caller returns the original failure.
func (b *windowsDeskBackend) abortCreateDesktop() {
	if b.seedHwnd != 0 {
		procDeskDestroyWindow.Call(b.seedHwnd)
		b.seedHwnd = 0
	}
	if b.hdesk == 0 {
		return
	}
	h := b.hdesk
	b.hdesk = 0
	if _, err := leavePrivateDesktopOntoDefault(); err != nil {
		// Still attempt the close; platform may refuse while
		// attached, but we already failed Create.
		procDeskCloseDesktop.Call(h)
		return
	}
	procDeskCloseDesktop.Call(h)
}

// realizeDesktopSurface: PERMANENT Create path (CODE-PROVEN
// in tree): paint RelaynDeskSeed, then warm-up via
// captureDeskPrintWindowJPEG (PrintWindow composite). Does
// NOT OpenInputDesktop / SwitchDesktop / leave-as-input:
// those session-0 BitBlt probes were FALSIFIED
// (202610280350, 202610280418). Capture never SwitchDesktop.
// Failures are stage-named (`desk create stage …`).
func (b *windowsDeskBackend) realizeDesktopSurface() error {
	className, err := syscall.UTF16PtrFromString("RelaynDeskSeed")
	if err != nil {
		return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: %v. Next: fix the seed class name encoding and retry Create", err)
	}
	hInst, _, callErr := procDeskGetModuleHandleW.Call(0)
	if hInst == 0 {
		return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: GetModuleHandleW: %s. Next: Host process module handle is required to register the seed window class", formatWin32Err(callErr))
	}
	wc := deskWndClassEx{
		Size:       uint32(unsafe.Sizeof(deskWndClassEx{})),
		WndProc:    deskSeedWndProcCallback,
		Instance:   hInst,
		Background: deskSeedColorWin + 1,
		ClassName:  className,
	}
	atom, _, callErr := procDeskRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		if errno, ok := callErr.(syscall.Errno); !ok || errno != deskSeedClassAlreadyExists {
			return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: RegisterClassExW: %s. Next: seed window class registration failed on RelaynDesk", formatWin32Err(callErr))
		}
	}
	title, _ := syscall.UTF16PtrFromString("")
	hwnd, _, callErr := procDeskCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(deskSeedWSPopup|deskSeedWSVis|deskSeedWSBorder),
		0, 0,
		uintptr(deskSeedW), uintptr(deskSeedH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: CreateWindowExW: %s. Next: CreateWindow on RelaynDesk failed; desktop may still be unrealized", formatWin32Err(callErr))
	}
	b.seedHwnd = hwnd
	procDeskShowWindow.Call(hwnd, deskSeedSWShow)
	procDeskInvalidateRect.Call(hwnd, 0, 1)
	if r, _, callErr := procDeskUpdateWindow.Call(hwnd); r == 0 {
		return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: UpdateWindow: %s. Next: seed paint/update refused on RelaynDesk", formatWin32Err(callErr))
	}
	hdc, _, callErr := procDeskGetDC.Call(hwnd)
	if hdc == 0 {
		return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: GetDC(seed): %s. Next: seed window DC unavailable after Show/Update", formatWin32Err(callErr))
	}
	var rc winRect
	procDeskGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	brush, _, callErr := procDeskCreateSolidBrush.Call(0x000000FF)
	if brush == 0 {
		procDeskReleaseDC.Call(hwnd, hdc)
		return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: CreateSolidBrush: %s. Next: GDI brush for seed FillRect failed", formatWin32Err(callErr))
	}
	fr, _, callErr := procDeskFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brush)
	procDeskDeleteObject.Call(brush)
	procDeskReleaseDC.Call(hwnd, hdc)
	if fr == 0 {
		return fmt.Errorf("desk create stage seed: the background desktop could not realize its surface: FillRect: %s. Next: seed client paint failed; surface still cold", formatWin32Err(callErr))
	}

	// PERMANENT warm-up: PrintWindow composite into the DIB
	// canvas while the thread is SetThreadDesktop'd on
	// RelaynDesk. No SwitchDesktop. No captureDesktopJPEG /
	// GetDC(0) BitBlt. The warm-up also asserts the composite
	// carries pixels: a frame that comes back entirely black
	// proves nothing, so it fails Create (trap seventeen).
	w, h := b.size.W, b.size.H
	if w < 1 {
		w = deskSeedW
	}
	if h < 1 {
		h = deskSeedH
	}
	_, nonBlack, err := captureDeskPrintWindowJPEG(b.hdesk, w, h, deskSeedWarmQuality)
	if err != nil {
		return fmt.Errorf("desk create stage warm-up: the background desktop PrintWindow warm-up failed: %v. Next: fix PrintWindow composite on RelaynDesk (seed HWND must print); do not fall back to session-0 screen BitBlt", err)
	}
	if nonBlack == 0 {
		return fmt.Errorf("desk create stage warm-up: the background desktop PrintWindow warm-up produced no pixels: every window reported a successful print, yet the composite came back entirely black, so the warm-up proves nothing. Next: fix the PrintWindow composite on RelaynDesk (seed HWND must print into the DIB canvas); do not fall back to session-0 screen BitBlt")
	}
	// Hide the Create-time seed so live frames do not composite a
	// leftover 64×64 square over the furnished desk. HWND stays until
	// Destroy; IsWindowVisible skips it after SW_HIDE.
	if b.seedHwnd != 0 {
		procDeskShowWindow.Call(b.seedHwnd, deskSeedSWHide)
	}
	return nil
}

func (b *windowsDeskBackend) Create(name string, size deskSize) error {
	b.startWorker()
	_, err := b.do(func(b *windowsDeskBackend) (any, error) {
		// The station move comes first, before the desktop
		// exists: a service child born on the service's own
		// station must create RelaynDesk on the interactive
		// station or nothing on it can ever be switched to
		// (see the file header). The station is re-read after
		// the move so deskPath names where the desktop
		// actually landed.
		station, err := stationName()
		if err != nil {
			return nil, err
		}
		if deskStationMoveNeeded(b.serviceChild, station) {
			if err := enterInteractiveWindowStation(); err != nil {
				return nil, err
			}
			station, err = stationName()
			if err != nil {
				return nil, err
			}
			if station != "WinSta0" {
				return nil, fmt.Errorf(
					"the background desktop host took up window station %q, not the interactive station", station)
			}
		}
		h, _, callErr := procDeskCreateDesktopW.Call(
			uintptr(unsafe.Pointer(utf16(name))), 0, 0, 0, desktopAllAccess, 0)
		if h == 0 {
			return nil, fmt.Errorf("CreateDesktop %s: %v", name, callErr)
		}
		if r, _, callErr := procDeskSetThreadDesktop.Call(h); r == 0 {
			procDeskCloseDesktop.Call(h)
			return nil, fmt.Errorf("SetThreadDesktop: %v", callErr)
		}
		b.hdesk = h
		b.deskPath = station + "\\" + name
		b.size = size
		b.procs = map[uint32]string{}
		// PERMANENT: seed + PrintWindow warm-up (see
		// realizeDesktopSurface). No SwitchDesktop /
		// leave-as-input. Fail closed on warm-up failure.
		if err := b.realizeDesktopSurface(); err != nil {
			b.abortCreateDesktop()
			return nil, err
		}
		return nil, nil
	})
	return err
}

func (b *windowsDeskBackend) Destroy() error {
	if !b.started {
		return nil
	}
	_, err := b.do(func(b *windowsDeskBackend) (any, error) {
		// Secondary repair A (Update 03): do not CloseDesktop
		// while this worker thread is still attached to the
		// private desktop. MSDN refuses that close; the old
		// code discarded the failure and could leak the
		// desktop until process exit. Leave onto Default
		// first, then CloseDesktop with the result checked.
		if b.hdesk == 0 {
			return nil, nil
		}
		// Destroy the Create-time seed while still attached to
		// RelaynDesk, before leaving onto Default.
		if b.seedHwnd != 0 {
			procDeskDestroyWindow.Call(b.seedHwnd)
			b.seedHwnd = 0
		}
		hDef, err := leavePrivateDesktopOntoDefault()
		if err != nil {
			return nil, fmt.Errorf("Destroy: %v", err)
		}
		_ = hDef
		// hDef remains the thread's desktop for the child's
		// remaining life (teardown exits soon). Closing it
		// here would recreate the under-thread close.
		h := b.hdesk
		b.hdesk = 0
		if r, _, callErr := procDeskCloseDesktop.Call(h); r == 0 {
			return nil, fmt.Errorf("CloseDesktop: %v", callErr)
		}
		return nil, nil
	})
	return err
}

// There is deliberately no attach() helper any more: it made
// the private desktop the station's input desktop so SendInput
// could reach it, and the permanent path (2026-10-28) needs
// neither. Capture is a PrintWindow composite and input is
// PostMessage to the desk's own windows, so no desk code path
// switches the station's input desktop at all. (The switch
// itself was the first capture's death on 2026-10-27, made
// from Capture on a desktop the child had created on the
// service's own station.)

func (b *windowsDeskBackend) Capture(quality int) (deskFrame, error) {
	v, err := b.do(func(b *windowsDeskBackend) (any, error) {
		// PERMANENT: PrintWindow composite on the attached
		// thread desktop. Never SwitchDesktop. Never
		// captureDesktopJPEG / GetDC(0) BitBlt (FALSIFIED for
		// hidden desk). View still uses gdicapture_windows.go.
		// The per-frame non-black count is ignored here; the
		// Create warm-up is the frame-content gate.
		jpegBytes, _, err := captureDeskPrintWindowJPEG(b.hdesk, b.size.W, b.size.H, quality)
		if err != nil {
			return nil, err
		}
		b.seq++
		return []any{jpegBytes, b.seq}, nil
	})
	if err != nil {
		return deskFrame{}, err
	}
	parts := v.([]any)
	windows, _ := b.enumerate()
	return deskFrame{
		Seq: parts[1].(uint64), W: b.size.W, H: b.size.H,
		JPEG: parts[0].([]byte), Windows: windows,
	}, nil
}

// enumerate lists the private desktop's visible windows.
func (b *windowsDeskBackend) enumerate() ([]deskWindowInfo, error) {
	v, err := b.do(func(b *windowsDeskBackend) (any, error) {
		if b.hdesk == 0 {
			return nil, fmt.Errorf("no background desktop")
		}
		fg, _, _ := procDeskGetForegroundWin.Call()
		out := []deskWindowInfo{}
		cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
			if r, _, _ := procDeskIsWindowVisible.Call(hwnd); r == 0 {
				return 1
			}
			var pid uint32
			procDeskGetWindowThreadId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			titleBuf := make([]uint16, 256)
			n, _, _ := procDeskGetWindowTextW.Call(hwnd,
				uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
			title := ""
			if n > 0 {
				title = syscall.UTF16ToString(titleBuf[:n])
			}
			var rc winRect
			procDeskGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			program := b.procs[pid]
			out = append(out, deskWindowInfo{
				ID:      fmt.Sprintf("hwnd-%d", hwnd),
				Program: program,
				Title:   title,
				X:       int(rc.left), Y: int(rc.top),
				W: int(rc.right - rc.left), H: int(rc.bottom - rc.top),
				Focused: hwnd == fg,
			})
			return 1
		})
		procDeskEnumDesktopWins.Call(b.hdesk, cb, 0)
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]deskWindowInfo), nil
}

func (b *windowsDeskBackend) Windows() []deskWindowInfo {
	windows, err := b.enumerate()
	if err != nil {
		return []deskWindowInfo{}
	}
	return windows
}

func (b *windowsDeskBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	v, err := b.do(func(b *windowsDeskBackend) (any, error) {
		if b.hdesk == 0 {
			return nil, fmt.Errorf("no background desktop")
		}
		si := startupInfoW{desktop: utf16(b.deskPath)}
		si.cb = uint32(unsafe.Sizeof(si))
		parts := []string{quoteArg(program)}
		for _, a := range args {
			parts = append(parts, quoteArg(a))
		}
		cmdline, err := syscall.UTF16FromString(strings.Join(parts, " "))
		if err != nil {
			return nil, err
		}
		var pi processInfo
		r, _, callErr := procDeskCreateProcessW.Call(
			0, uintptr(unsafe.Pointer(&cmdline[0])),
			0, 0, 0, 0, 0, 0,
			uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
		if r == 0 {
			return nil, fmt.Errorf("CreateProcess %s: %v", program, callErr)
		}
		procDeskCloseHandle.Call(pi.hThread)
		procDeskCloseHandle.Call(pi.hProcess)
		b.procs[pi.dwProcessId] = program
		return pi.dwProcessId, nil
	})
	if err != nil {
		return deskWindowInfo{}, err
	}
	pid := v.(uint32)
	// Give the program a moment to put a window up, then report
	// its main window if it has one yet.
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		for _, w := range b.Windows() {
			if w.Program == program && w.Title != "" {
				return w, nil
			}
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, w := range b.Windows() {
		if w.Program == program {
			b.dismissShutdownDialogs()
			if isExplorerProgram(program) {
				b.waitForFullShellTwin()
			}
			return w, nil
		}
	}
	b.dismissShutdownDialogs()
	if isExplorerProgram(program) {
		b.waitForFullShellTwin()
	}
	return deskWindowInfo{
		ID: fmt.Sprintf("pid-%d", pid), Program: program, Title: program,
	}, nil
}

// dismissShutdownDialogs closes any "Shut Down Windows" /
// ExitWindowsDialog that explorer sometimes raises on a fresh
// secondary desktop (Server Shutdown Event Tracker SKUs). Owner
// Open on 202610281006 showed Sign out over the furnished desk.
// WM_CLOSE cancels that dialog; we never call ExitWindowsEx.

// waitForFullShellTwin waits until RelaynDesk shows explorer shell
// twin classes (Progman/WorkerW + Shell_TrayWnd), not only a
// CabinetWClass folder stub. Owner bar: Background must behave like
// the Host explorer/taskbar/Start, privately on RelaynDesk. If the
// taskbar is missing after the first explorer, a second raw
// explorer.exe launch is tried on the same desktop. Never
// SwitchDesktop; Default glass stays untouched.
func (b *windowsDeskBackend) waitForFullShellTwin() {
	// Must run on the desk worker (SetThreadDesktop on RelaynDesk)
	// so EnumDesktopWindows stays off Default glass.
	_, _ = b.do(func(b *windowsDeskBackend) (any, error) {
		if b.hdesk == 0 {
			return nil, nil
		}
		deadline := time.Now().Add(5 * time.Second)
		retried := false
		for {
			b.dismissShutdownDialogs()
			tray, progman, cabinet := b.shellTwinClassCounts()
			if tray > 0 {
				return nil, nil
			}
			// The second raw explorer launch is a tidy repair for a
			// missing taskbar only. It must never fire against a shell
			// already present: if Progman/WorkerW or any folder window is
			// already up on this desk, adopt it and keep waiting, never add
			// a second explorer (the adopt-and-tidy fix).
			shellPresent := progman > 0 || cabinet > 0
			if !retried && !shellPresent && time.Now().After(deadline.Add(-3*time.Second)) {
				retried = true
				b.launchExplorerRaw()
			}
			if time.Now().After(deadline) {
				return nil, nil
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
}

func (b *windowsDeskBackend) shellTwinClassCounts() (tray, progman, cabinet int) {
	wins, err := enumDeskVisibleWindows(b.hdesk)
	if err != nil {
		return 0, 0, 0
	}
	buf := make([]uint16, 256)
	for _, hwnd := range wins {
		n, _, _ := procDeskGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			continue
		}
		cls := strings.ToLower(syscall.UTF16ToString(buf[:n]))
		switch cls {
		case "shell_traywnd", "shell_secondarytraywnd":
			tray++
		case "progman", "workerw":
			progman++
		case "cabinetwclass", "explorewclass":
			cabinet++
		}
	}
	return tray, progman, cabinet
}

// existingShell implements deskShellAdopter on Windows: a shell is present
// when a taskbar or Progman/WorkerW is already up on RelaynDesk, and the
// folder count is the CabinetWClass windows already open. Open reads this
// before furnishing so it adopts a persisted shell instead of launching a
// second explorer. Runs on the desk worker so EnumDesktopWindows stays off
// Default glass.
func (b *windowsDeskBackend) existingShell() (bool, int) {
	var tray, progman, cabinet int
	_, _ = b.do(func(b *windowsDeskBackend) (any, error) {
		if b.hdesk == 0 {
			return nil, nil
		}
		tray, progman, cabinet = b.shellTwinClassCounts()
		return nil, nil
	})
	return tray > 0 || progman > 0, cabinet
}

func (b *windowsDeskBackend) launchExplorerRaw() {
	si := startupInfoW{desktop: utf16(b.deskPath)}
	si.cb = uint32(unsafe.Sizeof(si))
	cmdline, err := syscall.UTF16FromString("explorer.exe")
	if err != nil {
		return
	}
	var pi processInfo
	r, _, _ := procDeskCreateProcessW.Call(
		0, uintptr(unsafe.Pointer(&cmdline[0])),
		0, 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r != 0 {
		procDeskCloseHandle.Call(pi.hThread)
		procDeskCloseHandle.Call(pi.hProcess)
		if b.procs != nil {
			b.procs[pi.dwProcessId] = "explorer.exe"
		}
	}
}

// REFUSED (port, 20261028 open-ux): Grok's applyUserDesktopClone
// called SystemParametersInfoW(SPI_SETDESKWALLPAPER) with
// SPIF_UPDATEINIFILE|SPIF_SENDCHANGE from the desk worker. Wallpaper
// via SPI is a per-user setting, not per-desktop: the call writes the
// user profile and broadcasts WM_SETTINGCHANGE to every top-level
// window in the session, including Default's shell. SetThreadDesktop
// does not scope SPI, and the code cannot prove Default untouched.
// The call is dropped, not reworked: explorer on RelaynDesk paints
// wallpaper from the same user setting itself. If the owner sees no
// wallpaper on Open, that is the documented gap, never a reason to
// re-add a per-user SPI write.

func (b *windowsDeskBackend) dismissShutdownDialogs() {
	if b.hdesk == 0 {
		return
	}
	const wmClose = 0x0010
	cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if r, _, _ := procDeskIsWindowVisible.Call(hwnd); r == 0 {
			return 1
		}
		titleBuf := make([]uint16, 256)
		n, _, _ := procDeskGetWindowTextW.Call(hwnd,
			uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf)))
		if n == 0 {
			return 1
		}
		title := syscall.UTF16ToString(titleBuf[:n])
		lt := strings.ToLower(title)
		if strings.Contains(lt, "shut down windows") ||
			strings.Contains(lt, "shutdown event tracker") ||
			lt == "sign out" {
			procDeskPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
		return 1
	})
	procDeskEnumDesktopWins.Call(b.hdesk, cb, 0)
}

func quoteArg(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func (b *windowsDeskBackend) CloseApps() error {
	_, err := b.do(func(b *windowsDeskBackend) (any, error) {
		if b.hdesk == 0 {
			return nil, nil
		}
		cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
			if r, _, _ := procDeskIsWindowVisible.Call(hwnd); r != 0 {
				procDeskPostMessageW.Call(hwnd, wmClose, 0, 0)
			}
			return 1
		})
		procDeskEnumDesktopWins.Call(b.hdesk, cb, 0)
		return nil, nil
	})
	if err != nil {
		return err
	}
	// A beat for graceful closes to land before Destroy.
	time.Sleep(300 * time.Millisecond)
	return nil
}

// The INPUT record builders (mouseRecord, keyRecord),
// sendInputRecords and virtualKey live in deskhelper_windows.go:
// the helper surface and this backend build and inject the same
// records, so there is one copy of the machinery.

func (b *windowsDeskBackend) Input(ev deskInputEvent) error {
	_, err := b.do(func(b *windowsDeskBackend) (any, error) {
		// PERMANENT input: PostMessage to a window on RelaynDesk.
		// Deep hit-test (ChildWindowFromPointEx) so explorer icons /
		// listviews receive clicks. Capture HWND on down until up so
		// drags stay on the same window. No SwitchDesktop / SendInput.
		if b.hdesk == 0 {
			return nil, fmt.Errorf("no background desktop")
		}
		var target uintptr
		if (ev.Kind == "move" || ev.Kind == "up" || ev.Kind == "wheel") && b.inputCapture != 0 {
			target = b.inputCapture
		} else {
			target = deskWindowAtDeep(b.hdesk, ev.X, ev.Y)
		}
		if target == 0 {
			if wins, err := enumDeskVisibleWindows(b.hdesk); err == nil && len(wins) > 0 {
				target = wins[0]
			}
		}
		if target == 0 {
			return nil, fmt.Errorf("desk input: no window on RelaynDesk to receive PostMessage")
		}
		if ev.Kind == "down" || ev.Kind == "dblclick" {
			b.inputCapture = target
		}
		pt := struct{ x, y int32 }{int32(ev.X), int32(ev.Y)}
		procDeskScreenToClient.Call(target, uintptr(unsafe.Pointer(&pt)))
		lp := uintptr(uint32(uint16(pt.x)) | (uint32(uint16(pt.y)) << 16))
		post := func(msg uintptr, wp uintptr) error {
			r, _, callErr := procDeskPostMessageW.Call(target, msg, wp, lp)
			if r == 0 {
				return fmt.Errorf("PostMessage: %s", formatWin32Err(callErr))
			}
			return nil
		}
		mkForButton := func(button string) uintptr {
			switch button {
			case "right":
				return mkRButton
			case "middle":
				return mkMButton
			default:
				return mkLButton
			}
		}
		switch ev.Kind {
		case "move":
			wp := uintptr(0)
			if ev.Button != "" {
				wp = mkForButton(ev.Button)
			}
			return nil, post(wmMouseMove, wp)
		case "down", "up":
			var down, up uintptr
			var mk uintptr
			switch ev.Button {
			case "right":
				down, up, mk = wmRButtonDown, wmRButtonUp, mkRButton
			case "middle":
				down, up, mk = wmMButtonDown, wmMButtonUp, mkMButton
			default:
				down, up, mk = wmLButtonDown, wmLButtonUp, mkLButton
			}
			msg := down
			wp := mk
			if ev.Kind == "up" {
				msg = up
				wp = 0
				b.inputCapture = 0
			}
			return nil, post(msg, wp)
		case "dblclick":
			var msg, mk uintptr
			switch ev.Button {
			case "right":
				msg, mk = wmRButtonDblClk, mkRButton
			default:
				msg, mk = wmLButtonDblClk, mkLButton
			}
			err := post(msg, mk)
			// Matching up so explorer finishes the open.
			if err == nil {
				upMsg := uintptr(wmLButtonUp)
				if ev.Button == "right" {
					upMsg = uintptr(wmRButtonUp)
				}
				err = post(upMsg, 0)
			}
			b.inputCapture = 0
			return nil, err
		case "wheel":
			wp := uintptr(uint32(uint16(0)) | (uint32(uint16(int16(ev.Delta))) << 16))
			return nil, post(wmMouseWheel, wp)
		case "keydown", "keyup":
			vk, ok := virtualKey(ev.Key)
			if !ok {
				return nil, fmt.Errorf("unknown key %q", ev.Key)
			}
			msg := uintptr(wmKeyDown)
			if ev.Kind == "keyup" {
				msg = wmKeyUp
			}
			r, _, callErr := procDeskPostMessageW.Call(target, msg, uintptr(vk), 0)
			if r == 0 {
				return nil, fmt.Errorf("PostMessage key: %s", formatWin32Err(callErr))
			}
			return nil, nil
		case "text":
			for _, rch := range ev.Text {
				r, _, callErr := procDeskPostMessageW.Call(target, wmChar, uintptr(rch), 0)
				if r == 0 {
					return nil, fmt.Errorf("PostMessage char: %s", formatWin32Err(callErr))
				}
			}
			return nil, nil
		}
		return nil, fmt.Errorf("unknown input kind %q", ev.Kind)
	})
	return err
}

// deskWindowAt returns the topmost visible top-level HWND on
// hdesk whose rect contains (x,y), or 0. EnumDesktopWindows
// enumerates in z-order (topmost first), so the first window
// containing the point is the one the operator sees there in
// the composited frame. Used by PostMessage input. (Grok's
// draft picked the smallest-area window instead, which can
// name a window hidden under a larger one on top of it; the
// port takes the topmost match.)
func deskWindowAt(hdesk uintptr, x, y int) uintptr {
	wins, err := enumDeskVisibleWindows(hdesk)
	if err != nil {
		return 0
	}
	for _, hwnd := range wins {
		var rc winRect
		if r, _, _ := procDeskGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
			continue
		}
		if int32(x) < rc.left || int32(x) >= rc.right || int32(y) < rc.top || int32(y) >= rc.bottom {
			continue
		}
		return hwnd
	}
	return 0
}

// deskWindowAtDeep returns the deepest visible child under (x,y)
// on hdesk so explorer SysListView32 icons receive PostMessage
// clicks (top-level-only hit-test left icons dead).
func deskWindowAtDeep(hdesk uintptr, x, y int) uintptr {
	top := deskWindowAt(hdesk, x, y)
	if top == 0 {
		return 0
	}
	const (
		cwpSkipInvisible = 0x0001
		cwpSkipDisabled  = 0x0002
		cwpFlags         = cwpSkipInvisible | cwpSkipDisabled
	)
	hwnd := top
	for depth := 0; depth < 32; depth++ {
		pt := struct{ x, y int32 }{int32(x), int32(y)}
		procDeskScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		// POINT by value on amd64: low 32 = x, high 32 = y.
		ptVal := uintptr(uint32(pt.x)) | (uintptr(uint32(pt.y)) << 32)
		child, _, _ := procDeskChildWindowFromPointEx.Call(hwnd, ptVal, cwpFlags)
		if child == 0 || child == hwnd {
			return hwnd
		}
		hwnd = child
	}
	return hwnd
}

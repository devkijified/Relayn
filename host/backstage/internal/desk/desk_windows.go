//go:build windows

package desk

// Windows private desktop for the backstage helper.
//
// Non-intrusive law:
//   - CreateDesktop on WinSta0 named RelaynBackstage
//   - SetThreadDesktop so THIS thread paints and posts messages
//     on that desktop
//   - PrintWindow composite for capture
//   - PostMessage for mouse and keys
//   - NEVER SwitchDesktop (that would flash the private desk
//     onto the real screen)
//   - NEVER SendInput / SetCursorPos (those hit the input
//     desktop and move the real OS cursor)
//
// UAC exception, stated plainly: a secure-desktop prompt raised
// by the LOCAL user lives on Winlogon on the real dimmed screen.
// This helper cannot see or answer that prompt, and it does not
// turn UAC or the secure desktop off.

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	deskName          = "RelaynBackstage"
	desktopCreate     = 0x0002 | 0x0004 | 0x0008 | 0x0010 | 0x0020 | 0x0040 | 0x0080 | 0x0100
	pwRenderFull      = 0x00000002
	srcCopy           = 0x00CC0020
	wmMousemove       = 0x0200
	wmLbuttondown     = 0x0201
	wmLbuttonup       = 0x0202
	wmRbuttondown     = 0x0204
	wmRbuttonup       = 0x0205
	wmMbuttondown     = 0x0207
	wmMbuttonup       = 0x0208
	wmMousewheel      = 0x020A
	wmKeydown         = 0x0100
	wmKeyup           = 0x0101
	wmChar            = 0x0102
	mkLbutton         = 0x0001
	createNoWindow    = 0x08000000
	tokenAssign       = 0x0001
	tokenDuplicate    = 0x0002
	tokenQuery        = 0x0008
	tokenAdjust       = 0x0020
	tokenAllAccess    = 0xF01FF
	securityImperson  = 2
	tokenPrimary      = 1
	maxTokenSession   = 12
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
	wtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")

	procCreateDesktopW        = user32.NewProc("CreateDesktopW")
	procOpenDesktopW          = user32.NewProc("OpenDesktopW")
	procCloseDesktop          = user32.NewProc("CloseDesktop")
	procSetThreadDesktop      = user32.NewProc("SetThreadDesktop")
	procOpenWindowStationW    = user32.NewProc("OpenWindowStationW")
	procSetProcessWindowStation = user32.NewProc("SetProcessWindowStation")
	procEnumDesktopWindows    = user32.NewProc("EnumDesktopWindows")
	procIsWindowVisible       = user32.NewProc("IsWindowVisible")
	procGetWindowRect         = user32.NewProc("GetWindowRect")
	procPrintWindow           = user32.NewProc("PrintWindow")
	procGetDC                 = user32.NewProc("GetDC")
	procReleaseDC             = user32.NewProc("ReleaseDC")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procScreenToClient        = user32.NewProc("ScreenToClient")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procGetForegroundWindow   = user32.NewProc("GetForegroundWindow")
	procCreateCompatibleDC    = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject          = gdi32.NewProc("SelectObject")
	procBitBlt                = gdi32.NewProc("BitBlt")
	procDeleteDC              = gdi32.NewProc("DeleteDC")
	procDeleteObject          = gdi32.NewProc("DeleteObject")
	procGetDIBits             = gdi32.NewProc("GetDIBits")
	procCreateProcessW        = kernel32.NewProc("CreateProcessW")
	procCloseHandle           = kernel32.NewProc("CloseHandle")
	procGetCurrentProcess     = kernel32.NewProc("GetCurrentProcess")
	procOpenProcessToken      = advapi32.NewProc("OpenProcessToken")
	procDuplicateTokenEx      = advapi32.NewProc("DuplicateTokenEx")
	procSetTokenInformation   = advapi32.NewProc("SetTokenInformation")
	procCreateProcessAsUserW  = advapi32.NewProc("CreateProcessAsUserW")
	procWTSGetActiveConsoleSessionId = kernel32.NewProc("WTSGetActiveConsoleSessionId")
)

type winRect struct{ left, top, right, bottom int32 }
type point struct{ x, y int32 }

type winSession struct {
	mu     sync.Mutex
	hdesk  uintptr
	w, h   int
	seq    int
	cx, cy int
	thread chan func()
}

func New() Session {
	s := &winSession{thread: make(chan func())}
	go s.loop()
	return s
}

func (s *winSession) loop() {
	runtime.LockOSThread()
	for fn := range s.thread {
		fn()
	}
}

func (s *winSession) do(fn func() error) error {
	errc := make(chan error, 1)
	s.thread <- func() { errc <- fn() }
	return <-errc
}

func utf16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func (s *winSession) Open(width, height int, launch []string) error {
	return s.do(func() error {
		if width <= 0 {
			width = 1280
		}
		if height <= 0 {
			height = 800
		}
		winsta, _, err := procOpenWindowStationW.Call(uintptr(unsafe.Pointer(utf16("WinSta0"))), 0, 0x37F)
		if winsta == 0 {
			return fmt.Errorf("OpenWindowStation(WinSta0): %v", err)
		}
		procSetProcessWindowStation.Call(winsta)
		h, _, err := procCreateDesktopW.Call(
			uintptr(unsafe.Pointer(utf16(deskName))),
			0, 0, 0, desktopCreate, 0)
		if h == 0 {
			h, _, err = procOpenDesktopW.Call(uintptr(unsafe.Pointer(utf16(deskName))), 0, 0, desktopCreate)
		}
		if h == 0 {
			return fmt.Errorf("CreateDesktop %s: %v", deskName, err)
		}
		if r, _, err := procSetThreadDesktop.Call(h); r == 0 {
			procCloseDesktop.Call(h)
			return fmt.Errorf("SetThreadDesktop: %v", err)
		}
		s.hdesk = h
		s.w, s.h = width, height
		s.cx, s.cy = width/2, height/2
		if len(launch) == 0 {
			launch = []string{"explorer.exe"}
		}
		for _, prog := range launch {
			_ = s.launchLocked(prog, nil, false)
		}
		return nil
	})
}

func (s *winSession) Capture() (Frame, error) {
	var fr Frame
	err := s.do(func() error {
		if s.hdesk == 0 {
			return fmt.Errorf("no live backstage session")
		}
		jpegBytes, err := capturePrintWindow(s.hdesk, s.w, s.h)
		if err != nil {
			return err
		}
		s.seq++
		fr = Frame{Seq: s.seq, Width: s.w, Height: s.h, JPEG: jpegBytes}
		return nil
	})
	return fr, err
}

func (s *winSession) Input(events []Event) error {
	return s.do(func() error {
		if s.hdesk == 0 {
			return fmt.Errorf("no live backstage session")
		}
		for _, ev := range events {
			if err := s.apply(ev); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *winSession) Launch(program string, args []string, elevated bool) error {
	return s.do(func() error {
		return s.launchLocked(program, args, elevated)
	})
}

func (s *winSession) Close() error {
	return s.do(func() error {
		if s.hdesk != 0 {
			procCloseDesktop.Call(s.hdesk)
			s.hdesk = 0
		}
		return nil
	})
}

func (s *winSession) DefaultCursor() (int, int, error) {
	// GetCursorPos reads the input-desktop cursor. We only READ it
	// so the proof log can show it did not move. We never write it.
	var p point
	r, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	if r == 0 {
		return 0, 0, fmt.Errorf("GetCursorPos: %v", err)
	}
	return int(p.x), int(p.y), nil
}

func (s *winSession) apply(ev Event) error {
	switch ev.Kind {
	case "move", "down", "up":
		s.cx, s.cy = ev.X, ev.Y
		hwnd := s.hit(ev.X, ev.Y)
		if hwnd == 0 {
			return nil
		}
		pt := point{x: int32(ev.X), y: int32(ev.Y)}
		procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		lp := uintptr(uint32(uint16(pt.x)) | uint32(uint16(pt.y))<<16)
		msg := uintptr(wmMousemove)
		wp := uintptr(0)
		if ev.Kind == "down" {
			msg, wp = buttonMsg(ev.Button, true)
		}
		if ev.Kind == "up" {
			msg, _ = buttonMsg(ev.Button, false)
		}
		procPostMessageW.Call(hwnd, msg, wp, lp)
		return nil
	case "wheel":
		hwnd := s.hit(ev.X, ev.Y)
		if hwnd == 0 {
			return nil
		}
		wp := uintptr(uint32(uint16(ev.Delta)) << 16)
		lp := uintptr(uint32(uint16(ev.X)) | uint32(uint16(ev.Y))<<16)
		procPostMessageW.Call(hwnd, wmMousewheel, wp, lp)
		return nil
	case "keydown", "keyup":
		hwnd, _, _ := procGetForegroundWindow.Call()
		if hwnd == 0 {
			hwnd = s.hit(s.cx, s.cy)
		}
		if hwnd == 0 {
			return nil
		}
		vk := virtualKey(ev.Key)
		msg := uintptr(wmKeydown)
		if ev.Kind == "keyup" {
			msg = wmKeyup
		}
		procPostMessageW.Call(hwnd, msg, uintptr(vk), 0)
		return nil
	case "text":
		hwnd, _, _ := procGetForegroundWindow.Call()
		if hwnd == 0 {
			hwnd = s.hit(s.cx, s.cy)
		}
		if hwnd == 0 {
			return nil
		}
		for _, r := range ev.Text {
			procPostMessageW.Call(hwnd, wmChar, uintptr(r), 0)
		}
		return nil
	default:
		return nil
	}
}

func buttonMsg(button string, down bool) (uintptr, uintptr) {
	switch button {
	case "right":
		if down {
			return wmRbuttondown, 0x0002
		}
		return wmRbuttonup, 0
	case "middle":
		if down {
			return wmMbuttondown, 0x0010
		}
		return wmMbuttonup, 0
	default:
		if down {
			return wmLbuttondown, mkLbutton
		}
		return wmLbuttonup, 0
	}
}

func (s *winSession) hit(x, y int) uintptr {
	var found uintptr
	cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if r, _, _ := procIsWindowVisible.Call(hwnd); r == 0 {
			return 1
		}
		var rc winRect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		if int32(x) >= rc.left && int32(x) < rc.right && int32(y) >= rc.top && int32(y) < rc.bottom {
			found = hwnd
		}
		return 1
	})
	procEnumDesktopWindows.Call(s.hdesk, cb, 0)
	return found
}

func (s *winSession) launchLocked(program string, args []string, elevated bool) error {
	if s.hdesk == 0 {
		return fmt.Errorf("no live backstage session")
	}
	cmdline := quote(program)
	for _, a := range args {
		cmdline += " " + quote(a)
	}
	deskPath := `WinSta0\` + deskName
	if elevated {
		return launchElevated(cmdline, deskPath)
	}
	return launchOnDesktop(cmdline, deskPath)
}

func quote(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

type startupInfo struct {
	cb            uint32
	_             *uint16
	desktop       *uint16
	title         *uint16
	x, y, xSize   uint32
	ySize, xCount uint32
	yCount, fill  uint32
	flags         uint32
	showWindow    uint16
	_             uint16
	_             *byte
	stdin         uintptr
	stdout        uintptr
	stderr        uintptr
}

type processInfo struct {
	process, thread uintptr
	pid, tid        uint32
}

func launchOnDesktop(cmdline, deskPath string) error {
	cl, err := syscall.UTF16FromString(cmdline)
	if err != nil {
		return err
	}
	si := startupInfo{desktop: utf16(deskPath)}
	si.cb = uint32(unsafe.Sizeof(si))
	var pi processInfo
	r, _, callErr := procCreateProcessW.Call(
		0, uintptr(unsafe.Pointer(&cl[0])),
		0, 0, 0, createNoWindow, 0, 0,
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		return fmt.Errorf("CreateProcess %s: %v", cmdline, callErr)
	}
	procCloseHandle.Call(pi.thread)
	procCloseHandle.Call(pi.process)
	return nil
}

// launchElevated starts the program as LocalSystem inside the
// interactive session, on the private desktop. SYSTEM sits above
// UAC, so admin tasks start with no consent prompt. This does not
// disable UAC, the secure desktop, Defender, or code signing.
func launchElevated(cmdline, deskPath string) error {
	self, _, _ := procGetCurrentProcess.Call()
	var tok uintptr
	r, _, err := procOpenProcessToken.Call(self, tokenAllAccess, uintptr(unsafe.Pointer(&tok)))
	if r == 0 {
		return fmt.Errorf("OpenProcessToken: %v", err)
	}
	defer procCloseHandle.Call(tok)
	var dup uintptr
	r, _, err = procDuplicateTokenEx.Call(tok, tokenAllAccess, 0, securityImperson, tokenPrimary, uintptr(unsafe.Pointer(&dup)))
	if r == 0 {
		return fmt.Errorf("DuplicateTokenEx: %v", err)
	}
	defer procCloseHandle.Call(dup)
	sid, _, _ := procWTSGetActiveConsoleSessionId.Call()
	if sid != 0xFFFFFFFF {
		session := uint32(sid)
		procSetTokenInformation.Call(dup, maxTokenSession, uintptr(unsafe.Pointer(&session)), 4)
	}
	cl, err := syscall.UTF16FromString(cmdline)
	if err != nil {
		return err
	}
	si := startupInfo{desktop: utf16(deskPath)}
	si.cb = uint32(unsafe.Sizeof(si))
	var pi processInfo
	r, _, callErr := procCreateProcessAsUserW.Call(
		dup, 0, uintptr(unsafe.Pointer(&cl[0])),
		0, 0, 0, createNoWindow, 0, 0,
		uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		return fmt.Errorf("CreateProcessAsUser(elevated): %v", callErr)
	}
	procCloseHandle.Call(pi.thread)
	procCloseHandle.Call(pi.process)
	return nil
}

func capturePrintWindow(hdesk uintptr, width, height int) ([]byte, error) {
	hdcScreen, _, err := procGetDC.Call(0)
	if hdcScreen == 0 {
		return nil, fmt.Errorf("GetDC: %v", err)
	}
	defer procReleaseDC.Call(0, hdcScreen)
	mem, _, _ := procCreateCompatibleDC.Call(hdcScreen)
	if mem == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(mem)
	bmp, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(width), uintptr(height))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(mem, bmp)
	printed := 0
	cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		if r, _, _ := procIsWindowVisible.Call(hwnd); r == 0 {
			return 1
		}
		var rc winRect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		w := int(rc.right - rc.left)
		h := int(rc.bottom - rc.top)
		if w <= 0 || h <= 0 {
			return 1
		}
		winDC, _, _ := procCreateCompatibleDC.Call(hdcScreen)
		winBmp, _, _ := procCreateCompatibleBitmap.Call(hdcScreen, uintptr(w), uintptr(h))
		prev, _, _ := procSelectObject.Call(winDC, winBmp)
		ok, _, _ := procPrintWindow.Call(hwnd, winDC, pwRenderFull)
		if ok != 0 {
			procBitBlt.Call(mem, uintptr(rc.left), uintptr(rc.top), uintptr(w), uintptr(h), winDC, 0, 0, srcCopy)
			printed++
		}
		procSelectObject.Call(winDC, prev)
		procDeleteObject.Call(winBmp)
		procDeleteDC.Call(winDC)
		return 1
	})
	procEnumDesktopWindows.Call(hdesk, cb, 0)
	procSelectObject.Call(mem, old)
	if printed == 0 {
		return nil, fmt.Errorf("PrintWindow composite printed 0 windows on the private desktop")
	}
	return dibToJPEG(hdcScreen, bmp, width, height)
}

func dibToJPEG(hdc, bmp uintptr, width, height int) ([]byte, error) {
	type bitmapInfoHeader struct {
		size, width, height               uint32
		planes, bitCount                  uint16
		compression, sizeImage            uint32
		xPels, yPels, clrUsed, clrImportant uint32
	}
	hdr := bitmapInfoHeader{
		size: 40, width: uint32(width), height: uint32(-height),
		planes: 1, bitCount: 32,
	}
	buf := make([]byte, width*height*4)
	r, _, err := procGetDIBits.Call(hdc, bmp, 0, uintptr(height),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&hdr)), 0)
	if r == 0 {
		return nil, fmt.Errorf("GetDIBits: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			i := (y*width + x) * 4
			img.Pix[(y*width+x)*4+0] = buf[i+2]
			img.Pix[(y*width+x)*4+1] = buf[i+1]
			img.Pix[(y*width+x)*4+2] = buf[i+0]
			img.Pix[(y*width+x)*4+3] = 255
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 70}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func virtualKey(name string) uint16 {
	switch name {
	case "Enter":
		return 0x0D
	case "Escape":
		return 0x1B
	case "Backspace":
		return 0x08
	case "Tab":
		return 0x09
	case "Delete":
		return 0x2E
	case "Left":
		return 0x25
	case "Up":
		return 0x26
	case "Right":
		return 0x27
	case "Down":
		return 0x28
	case "Shift":
		return 0x10
	case "Control":
		return 0x11
	case "Alt":
		return 0x12
	case "Space":
		return 0x20
	default:
		if len(name) == 1 {
			c := name[0]
			if c >= 'a' && c <= 'z' {
				c -= 32
			}
			return uint16(c)
		}
		return 0
	}
}

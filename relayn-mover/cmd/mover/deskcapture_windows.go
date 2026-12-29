//go:build windows

package main

// Desk-specific capture: EnumDesktopWindows + PrintWindow
// (PW_RENDERFULLCONTENT) composite to JPEG.
//
// This is the PERMANENT hidden-desktop capture path (the
// Backstage shape, landed 2026-10-28). It must NOT call
// GetDC(0) or BitBlt the screen DC: a private desktop's
// windows are rendered by asking each window to paint itself
// into a memory DC (PrintWindow), never by reading a screen
// surface the desktop does not own. View keeps
// captureDesktopJPEG in gdicapture_windows.go; desk Capture
// and the Create warm-up use this file only.
//
// Pixel read: the GetDIBits read path this file shipped with
// was FALSIFIED by the first machine trial (build
// 202610280501, owner's server, 2026-10-28): every
// PrintWindow reported success and then GetDIBits returned
// zero lines with errno 0 ("The operation completed
// successfully.") on a CreateCompatibleBitmap canvas. A
// repair draft that fed GetDIBits a better reference DC
// (GetDC(0) as a bitmap-format reference) was built against
// that verdict and superseded UNSHIPPED. The shipped repair
// removes GetDIBits from the desk path entirely: the canvas
// and the per-window PrintWindow targets are
// CreateDIBSection allocations, and after the composite and
// a GdiFlush the pixels are read straight from the canvas
// DIB's bits pointer. There is no GetDIBits call anywhere in
// this file (trap seventeen pins that).
//
// DIB layout: 32bpp BI_RGB, top-down (biHeight negative) so
// row 0 is the top of the frame, matching image.RGBA.
//
// CODE-PROVEN in tree when tests/build pass. Owner-machine
// PROVEN only after stamp + Open background desktop streams.
//
// INFERENCE (research + falsified session-0 BitBlt stages):
// PrintWindow renders each HWND into a memory DC even when
// RelaynDesk is not the station input desktop, so Create no
// longer SwitchDesktops for warm-up.

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"strings"
	"syscall"
	"unsafe"
)

const (
	// PW_RENDERFULLCONTENT: ask DWM for a full render into the
	// PrintWindow bitmap (Vista+). Fallback without the flag is
	// attempted once if the full-content call returns 0.
	pwRenderFullContent = 0x00000002
	srcCopyROP          = 0x00CC0020 // SRCCOPY: memory-DC blit only
	dibRGBColors        = 0          // DIB_RGB_COLORS
	biRGB               = 0          // BI_RGB
)

var procDeskPrintWindow = user32Desk.NewProc("PrintWindow")

// captureDeskPrintWindowJPEG composites every visible top-level
// window on hdesk into a w*h JPEG via PrintWindow and returns
// the count of non-black pixels in the frame, so the Create
// warm-up can refuse a composite that painted into the void
// (see trap seventeen). The calling thread must already be
// SetThreadDesktop'd onto hdesk (desk worker after Create).
// Never SwitchDesktop. Never BitBlt from GetDC(0). Canvas and
// per-window targets are CreateDIBSection (32bpp BI_RGB
// top-down); pixels come from the canvas DIB bits pointer,
// not GetDIBits.
func captureDeskPrintWindowJPEG(hdesk uintptr, w, h, quality int) ([]byte, int, error) {
	if hdesk == 0 {
		return nil, 0, fmt.Errorf("desk capture: no desktop handle")
	}
	if w < 1 || h < 1 {
		return nil, 0, fmt.Errorf("desk capture: invalid size %dx%d", w, h)
	}
	if quality < 1 {
		quality = 60
	}
	if quality > 100 {
		quality = 100
	}

	hwnds, err := enumDeskVisibleWindows(hdesk)
	if err != nil {
		return nil, 0, fmt.Errorf("desk capture EnumDesktopWindows: %v", err)
	}
	if len(hwnds) == 0 {
		return nil, 0, fmt.Errorf("desk capture: no visible windows on the private desktop (seed missing?). Next: Create must paint RelaynDeskSeed before warm-up/Capture")
	}

	// Compatible DC from a desk HWND (never GetDC(0) / screen BitBlt).
	templateDC, _, callErr := procDeskGetDC.Call(hwnds[0])
	if templateDC == 0 {
		return nil, 0, fmt.Errorf("desk capture GetDC(desk hwnd) template: %v", callErr)
	}
	defer procDeskReleaseDC.Call(hwnds[0], templateDC)
	screenDC := templateDC

	canvasDC, _, callErr := procDeskCreateCompatDC.Call(screenDC)
	if canvasDC == 0 {
		return nil, 0, fmt.Errorf("desk capture CreateCompatibleDC(canvas): %v", callErr)
	}
	defer procDeskDeleteDC.Call(canvasDC)

	canvasBmp, canvasBits, err := createDeskDIBSection(screenDC, w, h)
	if err != nil {
		return nil, 0, fmt.Errorf("desk capture CreateDIBSection(canvas): %v", err)
	}
	defer procDeskDeleteObject.Call(canvasBmp)
	oldCanvas, _, _ := procDeskSelectObject.Call(canvasDC, canvasBmp)
	if oldCanvas == 0 || oldCanvas == ^uintptr(0) {
		return nil, 0, fmt.Errorf("desk capture SelectObject(canvas): refused")
	}
	defer procDeskSelectObject.Call(canvasDC, oldCanvas)

	// Black fill so uncovered areas are defined.
	brush, _, _ := procDeskCreateSolidBrush.Call(0x00000000)
	if brush != 0 {
		rc := winRect{0, 0, int32(w), int32(h)}
		procDeskFillRect.Call(canvasDC, uintptr(unsafe.Pointer(&rc)), brush)
		procDeskDeleteObject.Call(brush)
	}

	printed := 0
	var lastPWErr error
	// Painter's algorithm: EnumDesktopWindows returns windows
	// in z-order, topmost first; paint in reverse so the
	// bottom window lands first and top windows win.
	for i := len(hwnds) - 1; i >= 0; i-- {
		hwnd := hwnds[i]
		// Skip (and cancel) Shutdown / Sign-out dialogs so Open does
		// not stream the power UI over the furnished desk.
		titleBuf := make([]uint16, 256)
		if n, _, _ := procDeskGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&titleBuf[0])), uintptr(len(titleBuf))); n > 0 {
			title := strings.ToLower(syscall.UTF16ToString(titleBuf[:n]))
			if strings.Contains(title, "shut down windows") || strings.Contains(title, "shutdown event tracker") {
				procDeskPostMessageW.Call(hwnd, 0x0010, 0, 0) // WM_CLOSE cancels
				continue
			}
		}
		var rc winRect
		if r, _, _ := procDeskGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
			continue
		}
		ww := int(rc.right - rc.left)
		hh := int(rc.bottom - rc.top)
		if ww < 1 || hh < 1 {
			continue
		}
		winDC, _, callErr := procDeskCreateCompatDC.Call(screenDC)
		if winDC == 0 {
			lastPWErr = fmt.Errorf("CreateCompatibleDC(window): %v", callErr)
			continue
		}
		winBmp, _, err := createDeskDIBSection(screenDC, ww, hh)
		if err != nil {
			procDeskDeleteDC.Call(winDC)
			lastPWErr = fmt.Errorf("CreateDIBSection(window): %v", err)
			continue
		}
		oldWin, _, _ := procDeskSelectObject.Call(winDC, winBmp)
		ok := printWindowInto(hwnd, winDC)
		if !ok {
			lastPWErr = fmt.Errorf("PrintWindow hwnd=0x%X refused", hwnd)
			procDeskSelectObject.Call(winDC, oldWin)
			procDeskDeleteObject.Call(winBmp)
			procDeskDeleteDC.Call(winDC)
			continue
		}
		// Memory-to-memory BitBlt onto the canvas (not screen blit).
		procDeskBitBlt.Call(canvasDC, uintptr(rc.left), uintptr(rc.top),
			uintptr(ww), uintptr(hh), winDC, 0, 0, uintptr(srcCopyROP))
		printed++
		procDeskSelectObject.Call(winDC, oldWin)
		procDeskDeleteObject.Call(winBmp)
		procDeskDeleteDC.Call(winDC)
	}
	if printed == 0 {
		if lastPWErr == nil {
			lastPWErr = fmt.Errorf("no window rectangles")
		}
		return nil, 0, fmt.Errorf("desk capture PrintWindow composite printed 0 windows: %v. Next: seed/app HWNDs must accept PrintWindow(PW_RENDERFULLCONTENT) on RelaynDesk", lastPWErr)
	}

	// Flush GDI batching so the DIB bits pointer is complete,
	// then read BGRA from the canvas DIB directly (no
	// GetDIBits). The bits stay valid until the deferred
	// DeleteObject above; the copy below finishes first.
	procDeskGdiFlush.Call()
	n := w * h * 4
	pixels := (*[1 << 30]byte)(canvasBits)[:n:n]
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	nonBlack := 0
	for i := 0; i+3 < n; i += 4 {
		if pixels[i] != 0 || pixels[i+1] != 0 || pixels[i+2] != 0 {
			nonBlack++
		}
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] =
			pixels[i+2], pixels[i+1], pixels[i], 0xFF
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), nonBlack, nil
}

// createDeskDIBSection allocates a 32bpp BI_RGB top-down DIB
// section whose bits pointer stays valid until DeleteObject.
// hdc is a template only (desk HWND DC); the DIB is not a
// screen surface. biHeight is negative (top-down) so row 0 is
// the top of the frame.
func createDeskDIBSection(hdc uintptr, w, h int) (bmp uintptr, bits unsafe.Pointer, err error) {
	if w < 1 || h < 1 {
		return 0, nil, fmt.Errorf("invalid size %dx%d", w, h)
	}
	bmi := bitmapInfoHeader{
		biSize:        40,
		biWidth:       int32(w),
		biHeight:      -int32(h), // top-down: row 0 = top
		biPlanes:      1,
		biBitCount:    32,
		biCompression: biRGB,
	}
	var bitsPtr unsafe.Pointer
	bmp, _, callErr := procDeskCreateDIBSection.Call(
		hdc,
		uintptr(unsafe.Pointer(&bmi)),
		uintptr(dibRGBColors),
		uintptr(unsafe.Pointer(&bitsPtr)),
		0,
		0,
	)
	if bmp == 0 || bitsPtr == nil {
		return 0, nil, fmt.Errorf("CreateDIBSection %dx%d: %v", w, h, callErr)
	}
	return bmp, bitsPtr, nil
}

func printWindowInto(hwnd, hdc uintptr) bool {
	r, _, _ := procDeskPrintWindow.Call(hwnd, hdc, pwRenderFullContent)
	if r != 0 {
		return true
	}
	// A 0 return can still have painted partially; the flagless
	// retry is the documented fallback for HWNDs that refuse
	// PW_RENDERFULLCONTENT.
	r, _, _ = procDeskPrintWindow.Call(hwnd, hdc, 0)
	return r != 0
}

// The EnumDesktopWindows callback is registered ONCE for the
// process. syscall.NewCallback entries are never released, so
// registering one per enumeration (the draft this file ports
// did) grows the runtime callback table without bound across
// a long desk session. Collection state lives in
// deskEnumCollected, reset around each enumeration;
// enumeration only ever runs on the desk worker thread (the
// Create warm-up and Capture both pass through the backend's
// single-worker do), so no lock is needed.
var deskEnumCollected []uintptr

var deskEnumCallback = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	if r, _, _ := procDeskIsWindowVisible.Call(hwnd); r == 0 {
		return 1
	}
	deskEnumCollected = append(deskEnumCollected, hwnd)
	return 1
})

func enumDeskVisibleWindows(hdesk uintptr) ([]uintptr, error) {
	deskEnumCollected = nil
	r, _, callErr := procDeskEnumDesktopWins.Call(hdesk, deskEnumCallback, 0)
	if r == 0 {
		return nil, callErr
	}
	out := deskEnumCollected
	deskEnumCollected = nil
	return out, nil
}

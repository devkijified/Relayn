//go:build windows

package main

// The ONE GDI screen-capture chain, shared by the background
// desktop (windowsDeskBackend.Capture in backdesk_windows.go)
// and the view helper (helperCapture in
// viewhelper_windows.go). It used to live as two
// near-identical copies, one per door, and on 2026-10-27 the
// copies failed together on the owner's server, each at the
// blit, each under a different name:
//
//   - desk: "BitBlt: The handle is invalid.", on the FIRST
//     capture of the open, after Create had fully succeeded
//     (the 202610272257 station fix held: no switch denial,
//     no wedge, the guard stayed healthy);
//   - view: "BitBlt: Access is denied.", on EVERY frame,
//     with the session live and the attach succeeding.
//
// The chain's shape is the fix, in these parts:
//
//  1. The source DC is the SCREEN context: GetDC with a
//     null window handle. This is a reversal, and the
//     reason is a measurement, not a preference. The first
//     chain took the context from the desktop window of
//     the calling thread's own desktop, on a theory that
//     was never measured: that a null-handle context
//     belongs to the input desktop's surface and would be
//     refused when paired with a bitmap describing
//     another desktop (the private desktop is never the
//     input desktop when it is read). On 2026-10-28 the
//     standalone probe stood in an ordinary session on
//     the owner's server and ran both recipes end to end,
//     with the bitmap lawfully released before the read
//     (point 4): the desktop-window recipe passed every
//     stage through the blit and then read back zero
//     pixels with zero standing as its error, while the
//     null-handle recipe completed the whole chain and
//     read back a real 1536x864 screen. A source that
//     cannot read its own picture back in a plain session
//     cannot feed the shared chain, whatever the pairing
//     theory says. Whether the theory's pairing fear
//     holds on a created desktop is a question the
//     failure tag (point 6) now answers at every
//     refusal, with the ground named instead of inferred.
//  2. Every call is checked, SelectObject included. The old
//     copies let a refused select pass silently, after which
//     the blit drew into the stock 1x1 bitmap and any failure
//     was misread as the blit's own; a refused select now
//     fails under its own name, before the blit runs.
//  3. The blit operation is screenCaptureRop (deskhelper.go):
//     a plain copy. The view copy's extra layered-window
//     flag is gone from the chain for good: it widened the
//     read to the composited overlay above the surface, the
//     one argument that differed between the two failing
//     blits, and the one the Remote Desktop session's
//     surface refused on rights grounds on every frame.
//  4. The bitmap leaves the memory context BEFORE its
//     pixels are read. The GetDIBits remarks prohibit the
//     call while the bitmap is still selected into a device
//     context, and the refusal is silent: zero lines read,
//     no error recorded. The first shared chain deferred
//     the restore to return, which is after the read, so
//     every successful blit was followed by a refused read.
//     The shape was proven on the owner's server on
//     2026-10-28 by the standalone probe's plain-chair run:
//     every stage through the blit passed, then the read
//     returned zero with success standing as its error.
//     The chain restores the old object explicitly between
//     the blit and the read; the deferred restore stays as
//     the net for the paths that leave earlier.
//  5. A blit refused as an invalid handle earns exactly
//     one retry, with a fully rebuilt chain (fresh
//     contexts, bitmap: everything). On the owner's server
//     on 2026-10-28 the view door served real frames and
//     refused sibling requests in the same session under
//     that name: in that context the refusal is transient,
//     whatever lies under it, and rebuilding the chain is
//     the only honest second attempt. A second refusal is
//     reported with the retry named in it, so a hard
//     refusal can never again pose as a one-off, or a
//     one-off hide a hard refusal.
//  6. A failure that ends the capture (a refusal the
//     retry does not cover, or the refusal that follows
//     the retry) carries one bracketed tag naming the
//     ground it died on: the calling thread's current
//     desktop, the window station's input desktop, and
//     whether the two names match. Both doors died at
//     the blit for days under names that said nothing
//     about where the capturing thread stood, and the
//     two doors' threads stand on different ground by
//     construction: the desk's worker attached to a
//     created desktop, the view helper visiting the
//     input desktop per frame. The tag makes a refusal
//     testify about its own context instead of leaving
//     it to inference. Reading the names can itself
//     fail; every failure degrades to a named
//     placeholder inside the tag, never to an error of
//     its own.
//
//  7. Mid-frame instrumentation (helper evidence): every
//     attempt records the thread desktop handle before and
//     after the blit, the nanoseconds to the blit return, the
//     Win32 errno, and a tag (thread-desktop-stable or
//     thread-desktop-changed-midframe). The view helper reads
//     lastCaptureInstrument for its per-frame debug line and
//     may append errno names to helper refusals. The source
//     feed stays GetDC(0); this point adds measurement only.
//
// The caller owns the thread's desktop state: this function
// attaches to nothing and switches nothing, it only reads,
// and it releases everything it took, on the same thread,
// before returning (a screen DC is single-thread property:
// it must be released by the thread that took it).
//
// What the chain still cannot do is the classic GDI limit,
// unchanged: surfaces rendered purely on the GPU or as
// overlays can read back blank.
//
// UNPROVEN until it runs on a real Windows machine, like the
// rest of the Windows capture machinery: CI pins the shape
// (desk_guard_test.go) and executes the layers around it.

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"syscall"
	"time"
	"unsafe"
)

var (
	procDeskGetThreadDesktop   = user32Desk.NewProc("GetThreadDesktop")
	procDeskOpenInputDesktop   = user32Desk.NewProc("OpenInputDesktop")
	procDeskGetCurrentThreadId = kernel32Desk.NewProc("GetCurrentThreadId")
)

// desktopReadObjects is the narrowest desktop right there
// is: enough to read the input desktop's name for the
// failure tag, nothing more (the tag opens the input
// desktop to name it, never to work on it).
const desktopReadObjects = 0x0001 // DESKTOP_READOBJECTS

// captureFrameInstrument holds the last captureDesktopJPEG
// attempt's mid-frame measurements for the view helper's
// per-frame debug line. Desk Capture ignores it. Fields are
// overwritten on every attempt (including the invalid-handle
// retry), so a reader sees the attempt that just finished.
type captureFrameInstrument struct {
	DeskBefore uintptr
	DeskAfter  uintptr
	BlitNs     int64
	Tag        string // "thread-desktop-stable" or "thread-desktop-changed-midframe"
	Errno      uintptr
}

var lastCaptureInstrument captureFrameInstrument

// win32ErrnoName maps the Win32 codes this chain can meet to
// their symbolic names. Unknown codes stay visibly unknown.
func win32ErrnoName(e uintptr) string {
	switch e {
	case 0:
		return "ERROR_SUCCESS"
	case 5:
		return "ERROR_ACCESS_DENIED"
	case 6:
		return "ERROR_INVALID_HANDLE"
	case 8:
		return "ERROR_NOT_ENOUGH_MEMORY"
	case 14:
		return "ERROR_OUTOFMEMORY"
	case 87:
		return "ERROR_INVALID_PARAMETER"
	case 170:
		return "ERROR_BUSY"
	case 998:
		return "ERROR_NOACCESS"
	}
	return "UNKNOWN_ERRNO"
}

// formatWin32Err keeps the platform's own message and appends
// the decimal errno plus symbolic name so a log never has to
// guess which refusal it saw.
func formatWin32Err(err error) string {
	if err == nil {
		return "unknown error"
	}
	if e, ok := err.(syscall.Errno); ok {
		return fmt.Sprintf("%v (errno %d %s)", err, uint32(e), win32ErrnoName(uintptr(e)))
	}
	return err.Error()
}

// threadDesktopHandle returns GetThreadDesktop for the calling
// thread, or 0 when the query fails.
func threadDesktopHandle() uintptr {
	tid, _, _ := procDeskGetCurrentThreadId.Call()
	h, _, _ := procDeskGetThreadDesktop.Call(tid)
	return h
}

// desktopTag names whether the thread's desktop handle moved
// between the start of the attempt and the post-blit re-query.
func desktopTag(before, after uintptr) string {
	if before != 0 && after != 0 && before != after {
		return "thread-desktop-changed-midframe"
	}
	return "thread-desktop-stable"
}

// bitBltInvalidHandleError marks the one blit refusal the
// chain retries once (see captureDesktopJPEG): the platform
// answered the blit with ERROR_INVALID_HANDLE. Its message
// keeps the refusal's plain historical shape, so a reader of
// the error sees no new words for the failure itself; only
// the retry's own report adds any.
type bitBltInvalidHandleError struct{ err error }

func (e *bitBltInvalidHandleError) Error() string {
	return fmt.Sprintf("BitBlt: %v", e.err)
}

func (e *bitBltInvalidHandleError) Unwrap() error { return e.err }

// errorInvalidHandle is the Win32 error the retry keys on:
// a handle the platform would not accept for the blit.
const errorInvalidHandle = 6 // ERROR_INVALID_HANDLE

// captureDesktopJPEG captures the calling thread's current
// desktop once, at w by h, and returns it as JPEG. The
// thread must already be attached to the desktop to read
// (the desk worker attached at Create; the view helper
// attaches per frame). A blit refused as an invalid handle
// is attempted a second time with a fully rebuilt chain
// before the capture is failed (see the file header, point
// 5); every other refusal is reported as it stands.
func captureDesktopJPEG(w, h, quality int) ([]byte, error) {
	attempt := func() ([]byte, error) {
		inst := captureFrameInstrument{}
		inst.DeskBefore = threadDesktopHandle()
		t0 := time.Now()
		// The source is the screen context itself (a null
		// window handle): round-4 feed, unchanged. Mid-frame
		// instrumentation does not alter the source.
		hdc, _, callErr := procDeskGetDC.Call(0)
		if hdc == 0 {
			inst.Tag = desktopTag(inst.DeskBefore, threadDesktopHandle())
			inst.BlitNs = time.Since(t0).Nanoseconds()
			lastCaptureInstrument = inst
			return nil, fmt.Errorf("GetDC: %v", callErr)
		}
		defer procDeskReleaseDC.Call(0, hdc)
		memDC, _, callErr := procDeskCreateCompatDC.Call(hdc)
		if memDC == 0 {
			inst.Tag = desktopTag(inst.DeskBefore, threadDesktopHandle())
			inst.BlitNs = time.Since(t0).Nanoseconds()
			lastCaptureInstrument = inst
			return nil, fmt.Errorf("CreateCompatibleDC: %v", callErr)
		}
		defer procDeskDeleteDC.Call(memDC)
		bmp, _, callErr := procDeskCreateCompatBmp.Call(hdc, uintptr(w), uintptr(h))
		if bmp == 0 {
			inst.Tag = desktopTag(inst.DeskBefore, threadDesktopHandle())
			inst.BlitNs = time.Since(t0).Nanoseconds()
			lastCaptureInstrument = inst
			return nil, fmt.Errorf("CreateCompatibleBitmap: %v", callErr)
		}
		defer procDeskDeleteObject.Call(bmp)
		old, _, _ := procDeskSelectObject.Call(memDC, bmp)
		if old == 0 || old == ^uintptr(0) {
			// NULL, or HGDI_ERROR (the all-ones handle the
			// platform returns on a refused select): both are
			// refusals, and only checking for NULL would let
			// the second pose as a successful select.
			inst.Tag = desktopTag(inst.DeskBefore, threadDesktopHandle())
			inst.BlitNs = time.Since(t0).Nanoseconds()
			lastCaptureInstrument = inst
			return nil, fmt.Errorf("SelectObject: the capture bitmap could not be selected into the memory device context")
		}
		defer procDeskSelectObject.Call(memDC, old)
		deskAtBlit := threadDesktopHandle()
		r, _, callErr := procDeskBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h),
			hdc, 0, 0, uintptr(screenCaptureRop()))
		inst.DeskAfter = threadDesktopHandle()
		inst.BlitNs = time.Since(t0).Nanoseconds()
		inst.Tag = desktopTag(inst.DeskBefore, inst.DeskAfter)
		if deskAtBlit != 0 && inst.DeskAfter != 0 && deskAtBlit != inst.DeskAfter {
			inst.Tag = "thread-desktop-changed-midframe"
		}
		if r == 0 {
			if errno, ok := callErr.(syscall.Errno); ok {
				inst.Errno = uintptr(errno)
				if int(errno) == errorInvalidHandle {
					lastCaptureInstrument = inst
					return nil, &bitBltInvalidHandleError{err: callErr}
				}
			}
			lastCaptureInstrument = inst
			return nil, fmt.Errorf("BitBlt: %v", callErr)
		}
		// The bitmap leaves the memory context NOW, before
		// its pixels are read: GetDIBits refuses a bitmap
		// still selected into a device context, silently
		// (zero lines read, no error recorded; see the file
		// header, point 4). The deferred restore above
		// remains as the net for every earlier return.
		procDeskSelectObject.Call(memDC, old)
		// Top-down 32bpp DIB: biHeight negative keeps row order.
		bmi := bitmapInfoHeader{
			biSize: 40, biWidth: int32(w), biHeight: -int32(h),
			biPlanes: 1, biBitCount: 32,
		}
		pixels := make([]byte, w*h*4)
		r, _, callErr = procDeskGetDIBits.Call(memDC, bmp, 0, uintptr(h),
			uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&bmi)), 0)
		if r == 0 {
			if errno, ok := callErr.(syscall.Errno); ok {
				inst.Errno = uintptr(errno)
			}
			lastCaptureInstrument = inst
			return nil, fmt.Errorf("GetDIBits: %v", callErr)
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for i := 0; i+3 < len(pixels); i += 4 {
			// BGRA -> RGBA; alpha forced opaque (the desktop has no
			// meaningful alpha channel in a GDI capture).
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] =
				pixels[i+2], pixels[i+1], pixels[i], 0xFF
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			lastCaptureInstrument = inst
			return nil, err
		}
		lastCaptureInstrument = inst
		return buf.Bytes(), nil
	}
	frame, err := attempt()
	if err == nil {
		return frame, nil
	}
	var ih *bitBltInvalidHandleError
	if !errors.As(err, &ih) {
		return nil, fmt.Errorf("%v %s", err, captureGroundTag())
	}
	// The blit was refused as an invalid handle: exactly one
	// second attempt, every handle rebuilt (file header,
	// point 5). If it also fails, its own error is reported
	// with the retry named in it.
	frame, err = attempt()
	if err != nil {
		return nil, fmt.Errorf("%v (after one retry with a fully rebuilt capture) %s", err, captureGroundTag())
	}
	return frame, nil
}

// captureDesktopName reads one desktop handle's name
// (UOI_NAME). The boolean half reports whether the name was
// truly read: the failure tag degrades an unread name to a
// placeholder, so a naming failure can never pose as a name.
func captureDesktopName(handle uintptr) (string, bool) {
	if handle == 0 {
		return "", false
	}
	buf := make([]uint16, 128)
	var needed uint32
	r, _, _ := procDeskGetUserObjectInfo.Call(handle, uoiName,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf), true
}

// captureGroundTag names the ground the calling thread
// stood on when a capture failed (file header, point 6):
// the thread's current desktop, the window station's input
// desktop, and whether the two names match. It only ever
// reads: the thread desktop's handle is the platform's own
// and is left unclosed, and the input desktop is opened
// with the narrowest read right and closed again. Every
// read that fails degrades to a named placeholder; the tag
// itself never fails and never becomes an error path.
func captureGroundTag() string {
	threadName := "unreadable"
	tid, _, _ := procDeskGetCurrentThreadId.Call()
	if h, _, _ := procDeskGetThreadDesktop.Call(tid); h != 0 {
		if name, ok := captureDesktopName(h); ok {
			threadName = name
		}
	}
	inputName := "could not be opened"
	same := "unknown"
	if h, _, _ := procDeskOpenInputDesktop.Call(0, 0, desktopReadObjects); h != 0 {
		inputName = "unreadable"
		if name, ok := captureDesktopName(h); ok {
			inputName = name
			if threadName != "unreadable" {
				if name == threadName {
					same = "yes"
				} else {
					same = "no"
				}
			}
		}
		procDeskCloseDesktop.Call(h)
	}
	return fmt.Sprintf("[thread desktop: %s; input desktop: %s; same: %s]",
		threadName, inputName, same)
}

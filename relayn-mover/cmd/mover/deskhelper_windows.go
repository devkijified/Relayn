//go:build windows

package main

// The INPUT record machinery for the Windows desk backends:
// one 40-byte INPUT record per event (amd64 layout: uint32
// type, 4 bytes padding, then the 32-byte union), built byte
// by byte and injected with SendInput. It lives in this file
// because both Windows desk implementations use it: the
// in-process backend (backdesk_windows.go), which today runs
// inside the disposable desk host child (deskhost_windows.go)
// on the service path and in the interactive process on the
// foreground path.
//
// This file once also carried the on-desktop helper surface
// (the old "deskhelper" process the service launched onto the
// desktop it created). That arrangement is retired: the desk
// host now owns the whole backend in its own process, and the
// surface's GDI code went with it (the backend's Capture is
// the one copy now).

import (
	"fmt"
	"unsafe"
)

// INPUT types and MOUSEEVENTF/KEYEVENTF flags, used by the
// record builders below.
const (
	inputMouse    = 0
	inputKeyboard = 1
	mouseMove     = 0x0001
	mouseLeftDown = 0x0002
	mouseLeftUp   = 0x0004
	mouseRightDn  = 0x0008
	mouseRightUp  = 0x0010
	mouseMidDown  = 0x0020
	mouseMidUp    = 0x0040
	mouseWheel    = 0x0800
	mouseAbsolute = 0x8000
	keyKeyUp      = 0x0002
	keyUnicode    = 0x0004
)

func mouseRecord(flags, dx, dy, data uint32) []byte {
	rec := make([]byte, 40)
	putU32(rec, 0, inputMouse)
	putU32(rec, 8, dx)  // LONG dx (signed bits preserved)
	putU32(rec, 12, dy) // LONG dy
	putU32(rec, 16, data)
	putU32(rec, 20, flags)
	return rec
}

func keyRecord(vk, scan uint16, flags uint32) []byte {
	rec := make([]byte, 40)
	putU32(rec, 0, inputKeyboard)
	putU16(rec, 8, vk)
	putU16(rec, 10, scan)
	putU32(rec, 12, flags)
	return rec
}

func putU32(b []byte, off int, v uint32) {
	b[off] = byte(v)
	b[off+1] = byte(v >> 8)
	b[off+2] = byte(v >> 16)
	b[off+3] = byte(v >> 24)
}

func putU16(b []byte, off int, v uint16) {
	b[off] = byte(v)
	b[off+1] = byte(v >> 8)
}

// sendInputRecords injects a batch of INPUT records in order.
func sendInputRecords(records [][]byte) error {
	if len(records) == 0 {
		return nil
	}
	blob := make([]byte, 0, len(records)*40)
	for _, r := range records {
		blob = append(blob, r...)
	}
	sent, _, callErr := procDeskSendInput.Call(
		uintptr(len(records)), uintptr(unsafe.Pointer(&blob[0])), 40)
	if sent != uintptr(len(records)) {
		return fmt.Errorf("SendInput sent %d of %d events: %v", sent, len(records), callErr)
	}
	return nil
}

// virtualKey maps the wire key names to virtual-key codes.
func virtualKey(key string) (uint16, bool) {
	switch key {
	case "Enter":
		return 0x0D, true
	case "Escape":
		return 0x1B, true
	case "Backspace":
		return 0x08, true
	case "Tab":
		return 0x09, true
	case "Space":
		return 0x20, true
	case "Shift":
		return 0x10, true
	case "Control":
		return 0x11, true
	case "Alt":
		return 0x12, true
	case "Delete":
		return 0x2E, true
	case "Home":
		return 0x24, true
	case "End":
		return 0x23, true
	case "PageUp":
		return 0x21, true
	case "PageDown":
		return 0x22, true
	case "Left":
		return 0x25, true
	case "Up":
		return 0x26, true
	case "Right":
		return 0x27, true
	case "Down":
		return 0x28, true
	}
	if len(key) == 1 {
		c := key[0]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			if c >= 'a' {
				c -= 'a' - 'A'
			}
			return uint16(c), true
		}
		if c >= '0' && c <= '9' {
			return uint16(c), true
		}
	}
	if len(key) >= 2 && key[0] == 'F' {
		var n int
		if _, err := fmt.Sscanf(key[1:], "%d", &n); err == nil && n >= 1 && n <= 12 {
			return uint16(0x70 + n - 1), true
		}
	}
	return 0, false
}

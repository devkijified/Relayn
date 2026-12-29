//go:build windows

package main

// Windows bindings for Background path X: Microsoft Child Sessions.
//
// Citations (do not invent beyond these):
//   - Child Sessions overview:
//     https://learn.microsoft.com/en-us/windows/win32/termserv/child-sessions
//   - WTSEnableChildSessions:
//     https://learn.microsoft.com/en-us/windows/win32/api/wtsapi32/nf-wtsapi32-wtsenablechildsessions
//   - WTSIsChildSessionsEnabled:
//     https://learn.microsoft.com/en-us/windows/win32/api/wtsapi32/nf-wtsapi32-wtsischildsessionsenabled
//   - WTSGetChildSessionId:
//     https://learn.microsoft.com/en-us/windows/win32/api/wtsapi32/nf-wtsapi32-wtsgetchildsessionid
//   - ConnectToChildSession (IMsRdpExtendedSettings):
//     https://learn.microsoft.com/en-us/windows/win32/termserv/imsrdpextendedsettings-property
//   - GetProductInfo (Home SKU fail-closed):
//     https://learn.microsoft.com/en-us/windows/win32/api/sysinfoapi/nf-sysinfoapi-getproductinfo
//
// Hard limits from those docs, encoded as refusals:
//   - Child birth is ONLY via Remote Desktop ActiveX from inside a
//     user session. Service/LocalSystem ENABLES and CreateProcessAsUser-
//     launches tools/deskchild (deskchild.exe) into the parent session.
//     See deskchild_birth_windows.go and tools/deskchild/README.md.
//   - One active child session at a time.
//   - No SwitchDesktop on the parent. No Session-0 BitBlt. No mirror
//     of parent Default as Background.
//
// Go 1.20, standard library only (syscall / unsafe for these procs).

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	wtsapi32X = syscall.NewLazyDLL("wtsapi32.dll")
	kernel32X = syscall.NewLazyDLL("kernel32.dll")

	procXEnableChildSessions     = wtsapi32X.NewProc("WTSEnableChildSessions")
	procXIsChildSessionsEnabled  = wtsapi32X.NewProc("WTSIsChildSessionsEnabled")
	procXGetChildSessionId       = wtsapi32X.NewProc("WTSGetChildSessionId")
	procXGetActiveConsoleSession = kernel32X.NewProc("WTSGetActiveConsoleSessionId")
	procXGetProductInfo          = kernel32X.NewProc("GetProductInfo")
)

// readProductType calls GetProductInfo for the current OS mapping.
// dwOSMajor/Minor 6,3 is the documented Windows 10+ query shape
// (GetProductInfo remarks: all Windows 10 based releases list as 6.3).
func readProductType() (uint32, error) {
	if err := procXGetProductInfo.Find(); err != nil {
		return 0, err
	}
	var productType uint32
	r, _, callErr := procXGetProductInfo.Call(6, 3, 0, 0, uintptr(unsafe.Pointer(&productType)))
	if r == 0 {
		return 0, callErr
	}
	return productType, nil
}

// probeXSession reads enable state, Home SKU, and any existing child id.
// It never SwitchDesktops and never captures.
func probeXSession() xSessionProbe {
	p := xSessionProbe{Path: xSessionPathChild}

	if pt, err := readProductType(); err == nil {
		p.ProductType = pt
		if isHomeSKUProductType(pt) {
			p.HomeSKU = true
			p.Path = xSessionPathNone
			p.Refusal = refuseXSession("home-sku")
			p.Notes = mergeXSessionNotes(p.Notes,
				fmt.Sprintf("GetProductInfo productType=0x%X is a Home/Starter SKU; Child Sessions need the RDP server stack", pt))
			return p
		}
	} else {
		p.Notes = mergeXSessionNotes(p.Notes,
			fmt.Sprintf("GetProductInfo unavailable (%v); Home SKU not pre-checked", err))
	}

	if err := procXIsChildSessionsEnabled.Find(); err != nil {
		p.Path = xSessionPathNone
		p.APIPresent = false
		p.Refusal = refuseXSession("no-api")
		p.Notes = mergeXSessionNotes(p.Notes,
			"WTSIsChildSessionsEnabled not found in wtsapi32.dll: "+err.Error())
		return p
	}
	if err := procXEnableChildSessions.Find(); err != nil {
		p.Path = xSessionPathNone
		p.APIPresent = false
		p.Refusal = refuseXSession("no-api")
		p.Notes = mergeXSessionNotes(p.Notes,
			"WTSEnableChildSessions not found in wtsapi32.dll: "+err.Error())
		return p
	}
	if err := procXGetChildSessionId.Find(); err != nil {
		p.Path = xSessionPathNone
		p.APIPresent = false
		p.Refusal = refuseXSession("no-api")
		p.Notes = mergeXSessionNotes(p.Notes,
			"WTSGetChildSessionId not found in wtsapi32.dll: "+err.Error())
		return p
	}
	p.APIPresent = true

	var enabled int32
	r, _, callErr := procXIsChildSessionsEnabled.Call(uintptr(unsafe.Pointer(&enabled)))
	if r == 0 {
		p.Notes = mergeXSessionNotes(p.Notes,
			fmt.Sprintf("WTSIsChildSessionsEnabled failed: %v", callErr))
		p.Refusal = refuseXSession("not-enabled")
	} else {
		p.Enabled = enabled != 0
		if !p.Enabled {
			p.Refusal = refuseXSession("not-enabled")
		}
	}

	var childID uint32 = xChildSessionNone
	r, _, callErr = procXGetChildSessionId.Call(uintptr(unsafe.Pointer(&childID)))
	if r == 0 {
		p.Notes = mergeXSessionNotes(p.Notes,
			fmt.Sprintf("WTSGetChildSessionId failed: %v", callErr))
	} else if childID != xChildSessionNone {
		p.ChildSession = childID
		p.HasChild = true
	}

	consoleRaw, _, _ := procXGetActiveConsoleSession.Call()
	if consoleRaw != 0xFFFFFFFF {
		p.ParentSession = uint32(consoleRaw)
	}

	p.Notes = mergeXSessionNotes(p.Notes,
		"sources: learn.microsoft.com Child Sessions; WTSEnableChildSessions; ConnectToChildSession; deskchild ActiveX birth")
	return p
}

// enableXChildSessions calls WTSEnableChildSessions(TRUE) then
// re-probes. Microsoft: must be enabled before ActiveX can connect.
// LocalSystem Host is the intended caller. Home SKU refuses closed
// before the enable call.
func enableXChildSessions() (xSessionProbe, error) {
	p := probeXSession()
	p.EnableAttempted = true
	if p.HomeSKU {
		return p, fmt.Errorf("%s", p.Refusal)
	}
	if !p.APIPresent {
		return p, fmt.Errorf("%s", p.Refusal)
	}
	if err := procXEnableChildSessions.Find(); err != nil {
		p.EnableOK = false
		p.Refusal = refuseXSession("no-api")
		return p, fmt.Errorf("%s", p.Refusal)
	}
	r, _, callErr := procXEnableChildSessions.Call(uintptr(1))
	if r == 0 {
		p.EnableOK = false
		p.Refusal = refuseXSession("enable-failed")
		p.Notes = mergeXSessionNotes(p.Notes,
			fmt.Sprintf("WTSEnableChildSessions(TRUE) failed: %v", callErr))
		return p, fmt.Errorf("%s", p.Refusal)
	}
	p.EnableOK = true
	p.Notes = mergeXSessionNotes(p.Notes, "WTSEnableChildSessions(TRUE) succeeded")

	after := probeXSession()
	after.EnableAttempted = true
	after.EnableOK = true
	after.Notes = mergeXSessionNotes(p.Notes, after.Notes...)
	if after.HomeSKU {
		return after, fmt.Errorf("%s", after.Refusal)
	}
	if !after.Enabled {
		after.Refusal = refuseXSession("not-enabled")
		return after, fmt.Errorf("%s", after.Refusal)
	}
	after.Refusal = ""
	return after, nil
}

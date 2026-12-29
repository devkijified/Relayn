//go:build windows

package main

// Shared birth launch for the view helper and the viewprobe
// twin. Both children must take the EXACT same route into the
// interactive session: same session selection (sessions.go),
// same WTSQueryUserToken, same CREATE_NO_WINDOW, same NULL
// environment inheritance, same STARTUPINFO desktop
// WinSta0\Default. The only intentional difference is the
// subcommand name (and any trailing args the twin needs).
// Changing this file changes both births; the twin trap pins
// that the two call sites share this helper.

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

// sessionChildLaunch is one service-born child on the view
// route: the open pipe (server side), the process info, and
// the names the launcher used.
type sessionChildLaunch struct {
	Pipe     syscall.Handle
	Proc     processInfo
	PipeName string
	Session  uint32
	User     string
}

// launchViewRouteChild creates the named pipe, takes the
// interactive session's user token, and CreateProcessAsUser-
// launches this same exe with
//
//	<exe> <subcmd> <pipeName>[ <extra>]
//
// on WinSta0\Default. subcmd is "viewhelper" or "viewprobe".
// extra is optional trailing args (the twin's "paint" flag).
// The caller owns ConnectNamedPipe / Stop / reading the
// protocol. On any failure before return, the pipe and any
// partial process are cleaned up.
func launchViewRouteChild(subcmd, extra string) (*sessionChildLaunch, error) {
	sessionID, sessionUser, present, err := interactiveSessionUser()
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, fmt.Errorf("no one is signed in on that machine")
	}
	if subcmd != "viewhelper" && subcmd != "viewprobe" {
		return nil, fmt.Errorf("launchViewRouteChild: unknown subcommand %q", subcmd)
	}

	// Pipe SDDL: SYSTEM plus Everyone GA. The view helper runs
	// as the session user, so the Everyone grant is how that
	// user reaches the pipe. The twin uses the same descriptor
	// so birth matching is not confused with pipe ACL changes.
	sddl, err := syscall.UTF16PtrFromString("D:(A;;GA;;;SY)(A;;GA;;;WD)")
	if err != nil {
		return nil, err
	}
	var sd uintptr
	r, _, callErr := procViewConvertSDDL.Call(uintptr(unsafe.Pointer(sddl)),
		1, uintptr(unsafe.Pointer(&sd)), 0)
	if r == 0 {
		return nil, fmt.Errorf("ConvertStringSecurityDescriptor: %v", callErr)
	}
	defer procViewLocalFree.Call(sd)

	var nameBytes [8]byte
	if _, err := rand.Read(nameBytes[:]); err != nil {
		return nil, err
	}
	prefix := "RelaynView-"
	if subcmd == "viewprobe" {
		prefix = "RelaynViewProbe-"
	}
	pipeName := `\\.\pipe\` + prefix + hex.EncodeToString(nameBytes[:])
	sa := securityAttributes{Length: uint32(unsafe.Sizeof(securityAttributes{})), SecurityDescriptor: sd}
	pipePtr, err := syscall.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	h, _, callErr := procViewCreateNamedPipe.Call(
		uintptr(unsafe.Pointer(pipePtr)), pipeAccessDuplex, pipeWaitByte,
		1, 64*1024, 1<<20, 0, uintptr(unsafe.Pointer(&sa)))
	if h == uintptr(syscall.InvalidHandle) {
		return nil, fmt.Errorf("CreateNamedPipe: %v", callErr)
	}
	pipe := syscall.Handle(h)

	var token syscall.Handle
	r, _, callErr = procViewQueryUserToken.Call(uintptr(sessionID),
		uintptr(unsafe.Pointer(&token)))
	if r == 0 {
		procDeskCloseHandle.Call(uintptr(pipe))
		return nil, fmt.Errorf("WTSQueryUserToken: %v", callErr)
	}
	defer procDeskCloseHandle.Call(uintptr(token))

	exe, err := os.Executable()
	if err != nil {
		procDeskCloseHandle.Call(uintptr(pipe))
		return nil, err
	}
	cmd := quoteArg(exe) + " " + subcmd + " " + pipeName
	if extra != "" {
		cmd = cmd + " " + extra
	}
	cmdline, err := syscall.UTF16PtrFromString(cmd)
	if err != nil {
		procDeskCloseHandle.Call(uintptr(pipe))
		return nil, err
	}
	desktop, err := syscall.UTF16PtrFromString(`WinSta0\Default`)
	if err != nil {
		procDeskCloseHandle.Call(uintptr(pipe))
		return nil, err
	}
	si := startupInfoW{desktop: desktop}
	si.cb = uint32(unsafe.Sizeof(si))
	var pi processInfo
	// Birth shape, pinned: CREATE_NO_WINDOW, lpEnvironment NULL
	// (inherits the service environment), lpCurrentDirectory
	// NULL, bInheritHandles FALSE. The twin exists to measure
	// this shape; changing any of these without changing the
	// twin's launch is forbidden by the birth-matching trap.
	r, _, callErr = procViewCreateProcessAsUser.Call(uintptr(token),
		0, uintptr(unsafe.Pointer(cmdline)), 0, 0, 0, createNoWindowV,
		0, 0, uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		procDeskCloseHandle.Call(uintptr(pipe))
		return nil, fmt.Errorf("CreateProcessAsUser(%s): %v", subcmd, callErr)
	}
	return &sessionChildLaunch{
		Pipe:     pipe,
		Proc:     pi,
		PipeName: pipeName,
		Session:  sessionID,
		User:     sessionUser,
	}, nil
}

// awaitChildPipeConnect waits for the child to connect, with
// the same 15s bound the view helper uses.
func awaitChildPipeConnect(pipe syscall.Handle) error {
	connected := make(chan error, 1)
	go func() {
		r, _, callErr := procViewConnectNamedPipe.Call(uintptr(pipe), 0)
		if r == 0 {
			if errno, ok := callErr.(syscall.Errno); !ok || errno != 535 {
				connected <- fmt.Errorf("ConnectNamedPipe: %v", callErr)
				return
			}
		}
		connected <- nil
	}()
	select {
	case err := <-connected:
		return err
	case <-time.After(15 * time.Second):
		return fmt.Errorf("the session child did not connect in time")
	}
}

// stopSessionChild asks nothing of the protocol: closes the
// pipe (which ends a polite child) and bounds the wait before
// TerminateProcess. Same shape as windowsViewBackend.Stop.
func stopSessionChild(c *sessionChildLaunch) {
	if c == nil {
		return
	}
	if c.Pipe != 0 {
		procDeskCloseHandle.Call(uintptr(c.Pipe))
		c.Pipe = 0
	}
	if c.Proc.hProcess != 0 {
		r, _, _ := procViewWaitSingle.Call(c.Proc.hProcess, 2000)
		if r == waitTimeoutV {
			procViewTerminateProc.Call(c.Proc.hProcess, 0)
		}
		procDeskCloseHandle.Call(c.Proc.hProcess)
		if c.Proc.hThread != 0 {
			procDeskCloseHandle.Call(c.Proc.hThread)
		}
		c.Proc = processInfo{}
	}
}

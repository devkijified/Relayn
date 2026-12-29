//go:build windows

package main

// The desk host: disposable child of the Background Admin
// private desktop (deskhelper.go). PERMANENT Backstage birth
// (08/09): the service CreateProcessAsUser's this same exe
// into the interactive session (WinSta0\Default) with
//
//	RelaynHost.exe deskhost \\.\pipe\RelaynDesk-<random>
//
// The child CreateDesktop(RelaynDesk), PrintWindow-captures,
// and PostMessage-inputs on that private desk, invisible to
// the signed-in user's Default. Death/wedge costs the child
// only. Service never touches a desktop
// (backdesk_service_windows.go).
//
// Backend is marked serviceChild so Create still runs the
// station-move gate if birth somehow lands off WinSta0
// (deskStationMoveNeeded). Capture never SwitchDesktop;
// Input never SwitchDesktop/SendInput.
//
// No UI; diagnostics to the debug stream only.

import (
	"syscall"
	"time"
	"unsafe"
)

// runDeskHost is the "deskhost" subcommand's body. It returns
// the process exit code.
func runDeskHost(args []string) int {
	if len(args) < 1 {
		helperDebug("deskhost: want pipe name")
		return 2
	}
	pipeName := args[0]

	// Connect to the service's pipe (retry briefly: the
	// service creates the pipe before spawning us, but
	// scheduling is not a contract; the retry is bounded, ten
	// seconds at the outside).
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
		helperDebug("deskhost: could not connect to the service pipe")
		return 3
	}
	defer procDeskCloseHandle.Call(uintptr(pipe))

	runDeskHostSession(pipeReadWriter{pipe}, func() deskBackend {
		return &windowsDeskBackend{serviceChild: true}
	})
	return 0
}

// pipeReadWriter adapts the host's pipe handle to the
// io.ReadWriter the shared session loop speaks (pipeReader
// and writeFull live in view_windows.go).
type pipeReadWriter struct{ h syscall.Handle }

func (p pipeReadWriter) Read(b []byte) (int, error) {
	return pipeReader{p.h}.Read(b)
}

func (p pipeReadWriter) Write(b []byte) (int, error) {
	if err := writeFull(p.h, b); err != nil {
		return 0, err
	}
	return len(b), nil
}

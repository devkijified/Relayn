//go:build windows

package main

// One-click elevation for the BETA Host double-click.
//
// The October Host pack plants a service only when the process is
// already SYSTEM or an elevated administrator. It does not raise
// UAC itself. A normal double-click is not elevated, so this BETA
// binary asks Windows once (the standard Allow prompt) and then
// finishes the HostBeta plant with no typed command.

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	betaShell32           = syscall.NewLazyDLL("shell32.dll")
	procBetaShellExecuteW = betaShell32.NewProc("ShellExecuteW")
)

func betaRelaunchElevated() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	// No parameters: the elevated copy is another bare double-click
	// equivalent, and it plants HostBeta itself.
	r, _, callErr := procBetaShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		1, // SW_SHOWNORMAL; the elevated copy exits after planting
	)
	if r <= 32 {
		return fmt.Errorf("Windows elevation was not granted (%v)", callErr)
	}
	return nil
}

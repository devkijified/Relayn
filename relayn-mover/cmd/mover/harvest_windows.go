//go:build windows

package main

// The Windows half of the Host browser harvest: the DPAPI
// unprotect (in the CALLER's context, which is why the worker
// births inside the signed-in user's session) and the birth
// itself, modelled on the standing view-route birth in
// view_birth_windows.go (same session pick, same user token,
// same desktop and no-window flags) but carrying no pipe: the
// worker's only reply is its hand-back file.

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	crypt32Harvest       = syscall.NewLazyDLL("crypt32.dll")
	procHarvestUnprotect = crypt32Harvest.NewProc("CryptUnprotectData")
	kernel32Harvest      = syscall.NewLazyDLL("kernel32.dll")
	procHarvestLocalFree = kernel32Harvest.NewProc("LocalFree")
)

// dpapiBlob mirrors DATA_BLOB.
type dpapiBlob struct {
	cbData uint32
	pbData *byte
}

// platformDPAPIUnprotect opens one DPAPI blob in the current
// user's context. In the SYSTEM service this cannot open a
// user's seal; in the harvest worker (running as that user) it
// is exactly the right context, which is the whole design.
func platformDPAPIUnprotect(blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, fmt.Errorf("empty DPAPI blob")
	}
	in := dpapiBlob{cbData: uint32(len(blob)), pbData: &blob[0]}
	var out dpapiBlob
	r, _, callErr := procHarvestUnprotect.Call(
		uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %v", callErr)
	}
	defer procHarvestLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	plain := make([]byte, out.cbData)
	copy(plain, unsafe.Slice(out.pbData, out.cbData))
	return plain, nil
}

// platformSpawnHarvestWorker births this exe as
// "session-harvest-worker <jobPath>" inside the interactive
// session and waits, bounded, for it to finish.
func platformSpawnHarvestWorker(jobPath string) error {
	sessionID, _, present, err := interactiveSessionUser()
	if err != nil {
		return err
	}
	if !present {
		return fmt.Errorf("no one is signed in on that machine")
	}
	var token syscall.Handle
	r, _, callErr := procViewQueryUserToken.Call(uintptr(sessionID),
		uintptr(unsafe.Pointer(&token)))
	if r == 0 {
		return fmt.Errorf("WTSQueryUserToken: %v", callErr)
	}
	defer procDeskCloseHandle.Call(uintptr(token))
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := quoteArg(exe) + " session-harvest-worker " + quoteArg(jobPath)
	cmdline, err := syscall.UTF16PtrFromString(cmd)
	if err != nil {
		return err
	}
	desktop, err := syscall.UTF16PtrFromString(`WinSta0\Default`)
	if err != nil {
		return err
	}
	si := startupInfoW{desktop: desktop}
	si.cb = uint32(unsafe.Sizeof(si))
	var pi processInfo
	r, _, callErr = procViewCreateProcessAsUser.Call(uintptr(token),
		0, uintptr(unsafe.Pointer(cmdline)), 0, 0, 0, createNoWindowV,
		0, 0, uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		return fmt.Errorf("CreateProcessAsUser(session-harvest-worker): %v", callErr)
	}
	defer procDeskCloseHandle.Call(uintptr(pi.hProcess))
	if pi.hThread != 0 {
		defer procDeskCloseHandle.Call(uintptr(pi.hThread))
	}
	// The worker is short-lived by design; the wait is bounded
	// so a wedged worker can never wedge the command lane
	// forever.
	procViewWaitSingle.Call(uintptr(pi.hProcess), 120000)
	return nil
}

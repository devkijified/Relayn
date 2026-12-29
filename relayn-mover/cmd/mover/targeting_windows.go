//go:build windows

package main

// Windows halves of Backstage targeting detection and console
// user discovery, bound through the standard library's lazy DLL
// mechanism (the same pattern the service control code uses): no
// new dependency enters the build.
//
// Limits, stated plainly: this code can only run on Windows, so it
// is compile-checked in this tree (GOOS=windows) but exercised in
// production by the Backstage runs themselves. Every call is
// best-effort: a failure answers "not machine context" / "no
// console user", and the selection logic falls back to its
// deterministic order rather than guessing at a person.

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var kernel32TG = syscall.NewLazyDLL("kernel32.dll")

var (
	procTGGetCurrentProcess    = kernel32TG.NewProc("GetCurrentProcess")
	procTGProcessIdToSessionId = kernel32TG.NewProc("ProcessIdToSessionId")
	procTGConsoleSessionId     = kernel32TG.NewProc("WTSGetActiveConsoleSessionId")
	procTGSnapshot             = kernel32TG.NewProc("CreateToolhelp32Snapshot")
	procTGProcess32FirstW      = kernel32TG.NewProc("Process32FirstW")
	procTGProcess32NextW       = kernel32TG.NewProc("Process32NextW")
	procTGOpenProcess          = kernel32TG.NewProc("OpenProcess")
	procTGCloseHandle          = kernel32TG.NewProc("CloseHandle")
	// advapi32 is bound in service_windows.go.
	procTGOpenProcessToken    = advapi32.NewProc("OpenProcessToken")
	procTGGetTokenInformation = advapi32.NewProc("GetTokenInformation")
)

const (
	tokenQuery       = 0x0008
	tokenUserClass   = 1 // TOKEN_INFORMATION_CLASS TokenUser
	processQueryInfo = 0x1000 // PROCESS_QUERY_LIMITED_INFORMATION
	th32csSnapProcess = 0x00000002
	noConsoleSession = 0xFFFFFFFF
	systemSID        = "S-1-5-18"
)

// sidString decodes a binary SID (the MS-DTYP layout: revision,
// subauthority count, a 48-bit big-endian identifier authority,
// then little-endian 32-bit subauthorities) into its S-1-5-...
// string form. Pure byte work.
func sidString(b []byte) (string, bool) {
	if len(b) < 8 {
		return "", false
	}
	rev := b[0]
	count := int(b[1])
	if len(b) < 8+4*count {
		return "", false
	}
	var idAuth uint64
	for _, c := range b[2:8] {
		idAuth = idAuth<<8 | uint64(c)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "S-%d-%d", rev, idAuth)
	for i := 0; i < count; i++ {
		fmt.Fprintf(&sb, "-%d", binary.LittleEndian.Uint32(b[8+4*i:]))
	}
	return sb.String(), true
}

// tokenUserSID returns the string SID of the user a process token
// belongs to (for the SYSTEM account: "S-1-5-18").
func tokenUserSID(process uintptr) (string, bool) {
	var token uintptr
	r, _, _ := procTGOpenProcessToken.Call(process, tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r == 0 || token == 0 {
		return "", false
	}
	defer procTGCloseHandle.Call(token)
	var n uint32
	procTGGetTokenInformation.Call(token, tokenUserClass, 0, 0, uintptr(unsafe.Pointer(&n)))
	if n == 0 {
		return "", false
	}
	buf := make([]byte, n)
	r, _, _ = procTGGetTokenInformation.Call(token, tokenUserClass,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(n), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return "", false
	}
	// TOKEN_USER begins with a SID_AND_ATTRIBUTES: the SID address,
	// then attributes. The SID bytes live inside the same buffer
	// the API filled, so the address becomes an offset into buf
	// and the SID is decoded from bytes, with no pointer cast.
	sid := *(*uintptr)(unsafe.Pointer(&buf[0]))
	base := uintptr(unsafe.Pointer(&buf[0]))
	if sid < base || sid-base >= uintptr(len(buf)) {
		return "", false
	}
	return sidString(buf[sid-base:])
}

// currentProcessSID is this process's own token user SID.
func currentProcessSID() (string, bool) {
	h, _, _ := procTGGetCurrentProcess.Call()
	return tokenUserSID(h)
}

// currentSessionID is the Windows session this process runs in
// (0 is the services session: Backstage, services, session 0
// isolation).
func currentSessionID() (uint32, bool) {
	var sid uint32
	r, _, _ := procTGProcessIdToSessionId.Call(uintptr(os.Getpid()),
		uintptr(unsafe.Pointer(&sid)))
	if r == 0 {
		return 0, false
	}
	return sid, true
}

// platformMachineContext implements the targeting detection rule
// for Windows: the process token belongs to the SYSTEM account,
// or the process runs in session 0. Either means "machine
// context": whatever profile this process would resolve is the
// system profile, never a person.
func platformMachineContext() (bool, string) {
	if sid, ok := currentProcessSID(); ok && sid == systemSID {
		return true, "running as the SYSTEM account"
	}
	if id, ok := currentSessionID(); ok && id == 0 {
		return true, "running in session 0"
	}
	return false, ""
}

// processEntry32W mirrors PROCESSENTRY32W for the toolhelp
// snapshot walk.
type processEntry32W struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

// platformConsoleUser discovers who holds the active console
// session: the owner of the explorer.exe shell process running in
// the console session, returned as a SID string (the targeting
// selection matches it against each profile's SID). explorer.exe
// in another session is kept as a fallback pick only when it is
// the sole shell on the machine. Best-effort throughout: any
// failure answers "" and the selection falls back to its order.
func platformConsoleUser() string {
	console, _, _ := procTGConsoleSessionId.Call()
	snap, _, _ := procTGSnapshot.Call(th32csSnapProcess, 0)
	if snap == 0 || snap == uintptr(^uintptr(0)) { // INVALID_HANDLE_VALUE
		return ""
	}
	defer procTGCloseHandle.Call(snap)
	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))
	fallback := ""
	r, _, _ := procTGProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	for r != 0 {
		name := syscall.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, "explorer.exe") && entry.ProcessID != 0 {
			if sid := processUserSID(entry.ProcessID); sid != "" {
				if uint32(console) == noConsoleSession {
					return sid // no console session known: any shell owner is the pick
				}
				if sess, ok := sessionOf(entry.ProcessID); ok && sess == uint32(console) {
					return sid
				}
				if fallback == "" {
					fallback = sid
				}
			}
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		r, _, _ = procTGProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}
	return fallback
}

// sessionOf returns the Windows session a process runs in.
func sessionOf(pid uint32) (uint32, bool) {
	var sid uint32
	r, _, _ := procTGProcessIdToSessionId.Call(uintptr(pid), uintptr(unsafe.Pointer(&sid)))
	if r == 0 {
		return 0, false
	}
	return sid, true
}

// processUserSID opens another process (read-only token query)
// and returns its token user SID. From the SYSTEM context this
// succeeds for every local process; from a normal user context it
// succeeds for that user's own processes, which is all the
// console discovery needs.
func processUserSID(pid uint32) string {
	h, _, _ := procTGOpenProcess.Call(processQueryInfo, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procTGCloseHandle.Call(h)
	sid, _ := tokenUserSID(h)
	return sid
}

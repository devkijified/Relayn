//go:build windows

package main

// The Win32 struct layout pins, in readable form.
//
// Every hand-mirrored struct in the Windows backends is one
// wrong field away from reading a system table as garbage or
// handing CreateProcess a corrupt record, and the failure
// mode is silent: the level-0 WTS table with a wrong stride
// still "works", it just reports nonsense (the machine that
// read zero signed-in users while its owner worked on it,
// 2026-10-27, was a call-shape defect in the same family).
// These assertions pin the documented amd64 layouts, sizes
// AND field offsets, so a drift fails loudly in a Windows
// test run instead of on a customer's machine. Compile-time
// twins of the size pins sit beside the struct definitions
// (view_windows.go, backdesk_windows.go) so even a plain
// Windows build refuses a drifted struct.
//
// Documented layouts pinned:
//   - WTS_SESSION_INFOW: 24 bytes; SessionId 0, pWinStationName 8, State 16.
//   - WTS_SESSION_INFO_1W: 64 bytes; ExecEnvId 0, State 4, SessionId 8,
//     pSessionName 16, pHostName 24, pUserName 32, pDomainName 40,
//     pWorkingDirectory 48, pClientName 56.
//   - STARTUPINFOW: 104 bytes; lpReserved 8, lpDesktop 16, lpTitle 24,
//     dwX 32, dwFlags 60, wShowWindow 64, lpReserved2 72,
//     hStdInput 80, hStdOutput 88, hStdError 96.
//   - PROCESS_INFORMATION: 24 bytes; hProcess 0, hThread 8,
//     dwProcessId 16, dwThreadId 20.
//   - SECURITY_ATTRIBUTES: 24 bytes; nLength 0,
//     lpSecurityDescriptor 8, bInheritHandle 16.

import (
	"testing"
	"unsafe"
)

func pinSize(t *testing.T, name string, got, want uintptr) {
	t.Helper()
	if got != want {
		t.Fatalf("%s size = %d bytes, want %d (documented amd64 layout)", name, got, want)
	}
}

func pinOffset(t *testing.T, structName, field string, got, want uintptr) {
	t.Helper()
	if got != want {
		t.Fatalf("%s.%s offset = %d, want %d (documented amd64 layout)", structName, field, got, want)
	}
}

func TestWTSRecordLayouts(t *testing.T) {
	pinSize(t, "WTS_SESSION_INFOW", unsafe.Sizeof(wtsSessionInfo{}), 24)
	var si wtsSessionInfo
	pinOffset(t, "WTS_SESSION_INFOW", "SessionId", unsafe.Offsetof(si.SessionID), 0)
	pinOffset(t, "WTS_SESSION_INFOW", "pWinStationName", unsafe.Offsetof(si.WinStationName), 8)
	pinOffset(t, "WTS_SESSION_INFOW", "State", unsafe.Offsetof(si.State), 16)

	pinSize(t, "WTS_SESSION_INFO_1W", unsafe.Sizeof(wtsSessionInfo1{}), 64)
	var s1 wtsSessionInfo1
	pinOffset(t, "WTS_SESSION_INFO_1W", "ExecEnvId", unsafe.Offsetof(s1.ExecEnvID), 0)
	pinOffset(t, "WTS_SESSION_INFO_1W", "State", unsafe.Offsetof(s1.State), 4)
	pinOffset(t, "WTS_SESSION_INFO_1W", "SessionId", unsafe.Offsetof(s1.SessionID), 8)
	pinOffset(t, "WTS_SESSION_INFO_1W", "pSessionName", unsafe.Offsetof(s1.SessionName), 16)
	pinOffset(t, "WTS_SESSION_INFO_1W", "pHostName", unsafe.Offsetof(s1.HostName), 24)
	pinOffset(t, "WTS_SESSION_INFO_1W", "pUserName", unsafe.Offsetof(s1.UserName), 32)
	pinOffset(t, "WTS_SESSION_INFO_1W", "pDomainName", unsafe.Offsetof(s1.DomainName), 40)
	pinOffset(t, "WTS_SESSION_INFO_1W", "pWorkingDirectory", unsafe.Offsetof(s1.WorkingDir), 48)
	pinOffset(t, "WTS_SESSION_INFO_1W", "pClientName", unsafe.Offsetof(s1.ClientName), 56)
}

func TestStartupInfoLayout(t *testing.T) {
	pinSize(t, "STARTUPINFOW", unsafe.Sizeof(startupInfoW{}), 104)
	var si startupInfoW
	pinOffset(t, "STARTUPINFOW", "cb", unsafe.Offsetof(si.cb), 0)
	pinOffset(t, "STARTUPINFOW", "lpReserved", unsafe.Offsetof(si.reserved), 8)
	pinOffset(t, "STARTUPINFOW", "lpDesktop", unsafe.Offsetof(si.desktop), 16)
	pinOffset(t, "STARTUPINFOW", "lpTitle", unsafe.Offsetof(si.title), 24)
	pinOffset(t, "STARTUPINFOW", "dwX", unsafe.Offsetof(si.x), 32)
	pinOffset(t, "STARTUPINFOW", "dwFlags", unsafe.Offsetof(si.flags), 60)
	pinOffset(t, "STARTUPINFOW", "wShowWindow", unsafe.Offsetof(si.showWindow), 64)
	pinOffset(t, "STARTUPINFOW", "lpReserved2", unsafe.Offsetof(si.lpReserved2), 72)
	pinOffset(t, "STARTUPINFOW", "hStdInput", unsafe.Offsetof(si.hStdInput), 80)
	pinOffset(t, "STARTUPINFOW", "hStdOutput", unsafe.Offsetof(si.hStdOutput), 88)
	pinOffset(t, "STARTUPINFOW", "hStdError", unsafe.Offsetof(si.hStdError), 96)
}

func TestProcessInfoAndSecurityAttributesLayouts(t *testing.T) {
	pinSize(t, "PROCESS_INFORMATION", unsafe.Sizeof(processInfo{}), 24)
	var pi processInfo
	pinOffset(t, "PROCESS_INFORMATION", "hProcess", unsafe.Offsetof(pi.hProcess), 0)
	pinOffset(t, "PROCESS_INFORMATION", "hThread", unsafe.Offsetof(pi.hThread), 8)
	pinOffset(t, "PROCESS_INFORMATION", "dwProcessId", unsafe.Offsetof(pi.dwProcessId), 16)
	pinOffset(t, "PROCESS_INFORMATION", "dwThreadId", unsafe.Offsetof(pi.dwThreadId), 20)

	pinSize(t, "SECURITY_ATTRIBUTES", unsafe.Sizeof(securityAttributes{}), 24)
	var sa securityAttributes
	pinOffset(t, "SECURITY_ATTRIBUTES", "nLength", unsafe.Offsetof(sa.Length), 0)
	pinOffset(t, "SECURITY_ATTRIBUTES", "lpSecurityDescriptor", unsafe.Offsetof(sa.SecurityDescriptor), 8)
	pinOffset(t, "SECURITY_ATTRIBUTES", "bInheritHandle", unsafe.Offsetof(sa.InheritHandle), 16)
}

// The SCM failure-actions structs the plant pins (the service
// crash belt): SC_ACTION is two uint32s (8 bytes);
// SERVICE_FAILURE_ACTIONSW is 40 bytes with the actions
// pointer at 32. A wrong shape makes ChangeServiceConfig2W
// fail or, worse, write garbage as the service's recovery
// policy.
func TestFailureActionsLayouts(t *testing.T) {
	pinSize(t, "SC_ACTION", unsafe.Sizeof(scAction{}), 8)
	pinSize(t, "SERVICE_FAILURE_ACTIONSW", unsafe.Sizeof(serviceFailureActions{}), 40)
	var fa serviceFailureActions
	pinOffset(t, "SERVICE_FAILURE_ACTIONSW", "dwResetPeriod", unsafe.Offsetof(fa.ResetPeriod), 0)
	pinOffset(t, "SERVICE_FAILURE_ACTIONSW", "cActions", unsafe.Offsetof(fa.ActionsCount), 24)
	pinOffset(t, "SERVICE_FAILURE_ACTIONSW", "lpsaActions", unsafe.Offsetof(fa.Actions), 32)
}

//go:build windows

package main

// deskchild ActiveX birth (path X): LocalSystem enables child
// sessions, then CreateProcessAsUser-launches deskchild.exe into
// the interactive PARENT session. The helper hosts mstscax with
// ConnectToChildSession=true (Microsoft Learn Child Sessions).
//
// Citations: docs/16-desk-x-session.md, tools/deskchild/README.md,
// learn.microsoft.com Child Sessions + IMsRdpExtendedSettings +
// calling-non-scriptable-interfaces.
//
// This file never SwitchDesktops, never BitBlts parent Default,
// never does Session-0 capture. In-child DXGI/BitBlt capture is
// a later slice; this slice only births the child session id.

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// deskchildEmbedded is the deskchild.exe helper built from
// tools/deskchild/deskchild.cpp (raw-COM rework, no ATL) and copied
// to cmd/mover/deskchild.exe by the ship step BEFORE the Windows
// build. It is a generated build input, never hand-edited: the
// helper rides inside the base exe so a Host swap can never lose
// it, and the Host extracts it on first birth use. Linux builds
// never compile this file (windows build tag), so they never need
// the embedded copy.
//
//go:embed deskchild.exe
var deskchildEmbedded []byte

// deskchildEmbeddedSHA256 is the build-time fingerprint the Host
// checks after extraction, so a truncated or stale copy is
// re-extracted instead of launched.
func deskchildEmbeddedSHA256() string {
	sum := sha256.Sum256(deskchildEmbedded)
	return hex.EncodeToString(sum[:])
}

// extractDeskChildHelper writes the embedded helper into the
// Host's one home (<exeDir>/deskchild/, beside the exe itself,
// the flat footprint anchorAppDataDirAt settles for host
// builds) and verifies it by hash. Missing or hash-mismatched
// copies are re-extracted. Returns the extracted path or an
// error; the caller maps failure to the helper-missing
// refusal.
func extractDeskChildHelper(exeDir string) (string, error) {
	if len(deskchildEmbedded) == 0 {
		return "", fmt.Errorf("embedded deskchild.exe is empty (ship step did not copy the helper before the Windows build)")
	}
	dir := filepath.Join(exeDir, "deskchild")
	path := filepath.Join(dir, "deskchild.exe")
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		if b, err := os.ReadFile(path); err == nil {
			sum := sha256.Sum256(b)
			if hex.EncodeToString(sum[:]) == deskchildEmbeddedSHA256() {
				return path, nil
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("deskchild extract mkdir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, deskchildEmbedded, 0o755); err != nil {
		return "", fmt.Errorf("deskchild extract write: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", fmt.Errorf("deskchild extract rename: %w", err)
	}
	if b, err := os.ReadFile(path); err != nil {
		return "", fmt.Errorf("deskchild extract verify: %w", err)
	} else {
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != deskchildEmbeddedSHA256() {
			return "", fmt.Errorf("deskchild extract verify: hash mismatch after write")
		}
	}
	return path, nil
}

// xDeskChildHold keeps the ActiveX helper process alive so the
// child session stays connected (Child Sessions design: the
// ActiveX client holds the loopback session).
type xDeskChildHold struct {
	Proc       processInfo
	HelperPath string
	ChildID    uint32
	PipeName   string
}

var (
	xDeskChildMu   sync.Mutex
	xDeskChildLive *xDeskChildHold
)

// findDeskChildHelper looks for deskchild.exe beside the Host
// executable (a manual drop keeps working), then falls back to the
// embedded copy extracted into the Host's data dir. The embedded
// path is the shipped shape: the helper rides inside the base exe,
// so a Host swap can never lose it, and a missing or stale
// extracted copy self-heals by hash-checked re-extraction.
func findDeskChildHelper() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	candidates := []string{
		filepath.Join(dir, "deskchild.exe"),
		filepath.Join(dir, "tools", "deskchild", "deskchild.exe"),
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	if extracted, err := extractDeskChildHelper(dir); err == nil {
		return extracted, nil
	} else {
		return "", fmt.Errorf("%s (embedded extract failed: %v)", refuseXSession("helper-missing"), err)
	}
}

// birthXChildSession enables child sessions (if needed), launches
// deskchild.exe into the parent interactive session, and waits for
// the OK childSessionId line. Fail closed on Home / enable false /
// missing helper. Returns a hold that must stay alive; a second
// call reuses an existing live child when WTS already reports one.
func birthXChildSession() (xChildBirth, error) {
	xDeskChildMu.Lock()
	defer xDeskChildMu.Unlock()

	if xDeskChildLive != nil && xDeskChildLive.ChildID != 0 {
		return xChildBirth{
			OK:           true,
			ChildSession: xDeskChildLive.ChildID,
			HelperPath:   xDeskChildLive.HelperPath,
			Detail:       "reattached existing deskchild hold",
		}, nil
	}

	probe, err := enableXChildSessions()
	if err != nil {
		return xChildBirth{Refusal: probe.Refusal, Detail: err.Error()}, err
	}
	if probe.HomeSKU {
		return xChildBirth{Refusal: refuseXSession("home-sku")}, fmt.Errorf("%s", refuseXSession("home-sku"))
	}
	if probe.HasChild && probe.ChildSession != 0 {
		// A child already exists (perhaps from a prior helper). Record
		// the id; we still need our own ActiveX hold for a durable
		// session, so continue to launch deskchild unless Connect
		// would violate the "one child" rule. Microsoft: only one
		// active connected child. If one is already connected, report
		// it and skip a second Connect.
		return xChildBirth{
			OK:           true,
			ChildSession: probe.ChildSession,
			Detail:       "WTSGetChildSessionId already reported a child; skipping second ConnectToChildSession",
		}, nil
	}

	helper, err := findDeskChildHelper()
	if err != nil {
		return xChildBirth{Refusal: refuseXSession("helper-missing"), Detail: err.Error()}, err
	}

	sessionID, sessionUser, present, err := interactiveSessionUser()
	if err != nil {
		return xChildBirth{Refusal: refuseXSession("no-parent"), Detail: err.Error()}, err
	}
	if !present {
		return xChildBirth{Refusal: refuseXSession("no-parent")}, fmt.Errorf("%s", refuseXSession("no-parent"))
	}

	sddl, err := syscall.UTF16PtrFromString("D:(A;;GA;;;SY)(A;;GA;;;WD)")
	if err != nil {
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: err.Error()}, err
	}
	var sd uintptr
	r, _, callErr := procViewConvertSDDL.Call(uintptr(unsafe.Pointer(sddl)),
		1, uintptr(unsafe.Pointer(&sd)), 0)
	if r == 0 {
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: fmt.Sprintf("ConvertStringSecurityDescriptor: %v", callErr)}, fmt.Errorf("deskchild pipe SDDL: %v", callErr)
	}
	defer procViewLocalFree.Call(sd)

	var nameBytes [8]byte
	if _, err := rand.Read(nameBytes[:]); err != nil {
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: err.Error()}, err
	}
	pipeName := `\\.\pipe\RelaynDeskChild-` + hex.EncodeToString(nameBytes[:])
	sa := securityAttributes{Length: uint32(unsafe.Sizeof(securityAttributes{})), SecurityDescriptor: sd}
	pipePtr, err := syscall.UTF16PtrFromString(pipeName)
	if err != nil {
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: err.Error()}, err
	}
	h, _, callErr := procViewCreateNamedPipe.Call(
		uintptr(unsafe.Pointer(pipePtr)), pipeAccessDuplex, pipeWaitByte,
		1, 64*1024, 4*1024, 0, uintptr(unsafe.Pointer(&sa)))
	if h == uintptr(syscall.InvalidHandle) {
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: fmt.Sprintf("CreateNamedPipe: %v", callErr)}, fmt.Errorf("deskchild CreateNamedPipe: %v", callErr)
	}
	pipe := syscall.Handle(h)

	var token syscall.Handle
	r, _, callErr = procViewQueryUserToken.Call(uintptr(sessionID),
		uintptr(unsafe.Pointer(&token)))
	if r == 0 {
		procDeskCloseHandle.Call(uintptr(pipe))
		return xChildBirth{Refusal: refuseXSession("no-parent"), Detail: fmt.Sprintf("WTSQueryUserToken: %v", callErr)}, fmt.Errorf("deskchild WTSQueryUserToken: %v", callErr)
	}
	defer procDeskCloseHandle.Call(uintptr(token))

	cmd := quoteArg(helper) + " " + quoteArg(pipeName)
	cmdline, err := syscall.UTF16PtrFromString(cmd)
	if err != nil {
		procDeskCloseHandle.Call(uintptr(pipe))
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: err.Error()}, err
	}
	appName, err := syscall.UTF16PtrFromString(helper)
	if err != nil {
		procDeskCloseHandle.Call(uintptr(pipe))
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: err.Error()}, err
	}
	desktop, err := syscall.UTF16PtrFromString(`WinSta0\Default`)
	if err != nil {
		procDeskCloseHandle.Call(uintptr(pipe))
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: err.Error()}, err
	}
	si := startupInfoW{desktop: desktop}
	si.cb = uint32(unsafe.Sizeof(si))
	var pi processInfo
	r, _, callErr = procViewCreateProcessAsUser.Call(uintptr(token),
		uintptr(unsafe.Pointer(appName)), uintptr(unsafe.Pointer(cmdline)),
		0, 0, 0, createNoWindowV,
		0, 0, uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		procDeskCloseHandle.Call(uintptr(pipe))
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: fmt.Sprintf("CreateProcessAsUser(deskchild): %v", callErr)}, fmt.Errorf("CreateProcessAsUser(deskchild): %v", callErr)
	}

	line, readErr := readDeskChildPipeLine(pipe, 70*time.Second)
	if readErr != nil {
		procViewTerminateProc.Call(pi.hProcess, 1)
		procDeskCloseHandle.Call(pi.hProcess)
		if pi.hThread != 0 {
			procDeskCloseHandle.Call(pi.hThread)
		}
		procDeskCloseHandle.Call(uintptr(pipe))
		return xChildBirth{Refusal: refuseXSession("birth-failed"), Detail: readErr.Error()}, readErr
	}
	procDeskCloseHandle.Call(uintptr(pipe))

	parsed := parseDeskChildResultLine(line)
	parsed.HelperPath = helper
	if !parsed.OK {
		procViewTerminateProc.Call(pi.hProcess, 1)
		procDeskCloseHandle.Call(pi.hProcess)
		if pi.hThread != 0 {
			procDeskCloseHandle.Call(pi.hThread)
		}
		if parsed.Refusal == "" {
			parsed.Refusal = refuseXSession("birth-failed")
		}
		return parsed, fmt.Errorf("%s", parsed.Refusal)
	}

	xDeskChildLive = &xDeskChildHold{
		Proc:       pi,
		HelperPath: helper,
		ChildID:    parsed.ChildSession,
		PipeName:   pipeName,
	}
	_ = sessionUser // kept for host.log via caller describe
	return parsed, nil
}

// readDeskChildPipeLine waits for the helper to connect and write
// one line. Bound is hard: never block the service forever.
func readDeskChildPipeLine(pipe syscall.Handle, bound time.Duration) (string, error) {
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		r, _, callErr := procViewConnectNamedPipe.Call(uintptr(pipe), 0)
		if r == 0 {
			if errno, ok := callErr.(syscall.Errno); !ok || errno != 535 {
				ch <- result{err: fmt.Errorf("ConnectNamedPipe(deskchild): %v", callErr)}
				return
			}
		}
		reader := bufio.NewReader(pipeReader{pipe})
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			ch <- result{err: fmt.Errorf("read deskchild result: %v", err)}
			return
		}
		ch <- result{line: line}
	}()
	select {
	case got := <-ch:
		return got.line, got.err
	case <-time.After(bound):
		return "", fmt.Errorf("deskchild did not return a result line within %s", bound)
	}
}

// stopXChildBirth terminates the ActiveX helper (ends the connected
// child session from the client side). Safe to call when none live.
func stopXChildBirth() {
	xDeskChildMu.Lock()
	defer xDeskChildMu.Unlock()
	if xDeskChildLive == nil {
		return
	}
	h := xDeskChildLive
	xDeskChildLive = nil
	if h.Proc.hProcess != 0 {
		procViewTerminateProc.Call(h.Proc.hProcess, 0)
		procViewWaitSingle.Call(h.Proc.hProcess, 2000)
		procDeskCloseHandle.Call(h.Proc.hProcess)
		if h.Proc.hThread != 0 {
			procDeskCloseHandle.Call(h.Proc.hThread)
		}
	}
}

// probeXChildBirth is the named Open/diagnose entry: enable + birth
// attempt with honest refusals. Does not SwitchDesktop or capture.
func probeXChildBirth() (xSessionProbe, xChildBirth, error) {
	p, err := enableXChildSessions()
	if err != nil {
		return p, xChildBirth{Refusal: p.Refusal, Detail: err.Error()}, err
	}
	b, berr := birthXChildSession()
	if berr != nil {
		p.Notes = mergeXSessionNotes(p.Notes, describeXChildBirth(b))
		if b.Refusal != "" {
			p.Refusal = b.Refusal
		}
		return p, b, berr
	}
	p.HasChild = true
	p.ChildSession = b.ChildSession
	p.Refusal = ""
	p.Notes = mergeXSessionNotes(p.Notes, describeXChildBirth(b))
	return p, b, nil
}

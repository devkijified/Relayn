//go:build windows

package main

// The anchor's Windows platform half: the detached process
// plumbing, the SCM driver the one-shot updater uses in
// service mode (it runs as SYSTEM, spawned by the service it
// replaces), and the host-sibling plant, which spends the
// anchor's own planted rights through the same install path
// the self-plant uses (auto-start, description, the pinned
// service DACL). Bound to advapi32/kernel32 through the lazy
// DLL mechanism, like the rest of the service surface: no new
// dependency.

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"relayn-mover/internal/config"
)

var (
	procAnchorOpenProcess       = kernel32Svc.NewProc("OpenProcess")
	procAnchorTerminateProcess  = kernel32Svc.NewProc("TerminateProcess")
	procAnchorWaitForSingleObj  = kernel32Svc.NewProc("WaitForSingleObject")
	procAnchorCloseHandle       = kernel32Svc.NewProc("CloseHandle")
)

const (
	processTerminateAccess  = 0x0001
	processQuerySyncAccess  = 0x101000 // PROCESS_QUERY_LIMITED_INFORMATION | SYNCHRONIZE
	waitTimeoutCode         = 0x102
	errServiceDoesNotExist  = 1060
)

// spawnDetachedProcess starts path detached from any console
// and in its own process group, so the child (the updater, or
// the relaunched guard) outlives the process that spawned it.
func spawnDetachedProcess(path string, args []string) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// processAlive reports whether pid names a live process.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, _, _ := procAnchorOpenProcess.Call(processQuerySyncAccess, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer procAnchorCloseHandle.Call(h)
	r, _, _ := procAnchorWaitForSingleObj.Call(h, 0)
	return r == waitTimeoutCode
}

// killProcess ends pid.
func killProcess(pid int) error {
	h, _, callErr := procAnchorOpenProcess.Call(processTerminateAccess, 0, uintptr(pid))
	if h == 0 {
		return fmt.Errorf("OpenProcess %d: %v", pid, callErr)
	}
	defer procAnchorCloseHandle.Call(h)
	if r, _, callErr := procAnchorTerminateProcess.Call(h, 0); r == 0 {
		return fmt.Errorf("TerminateProcess %d: %v", pid, callErr)
	}
	return nil
}

// ---------- the SCM driver for the updater ----------

type scmAnchorSys struct{ name string }

// platformServiceAnchorSys drives the guard through the SCM:
// the only driver a service-mode swap can use, because the
// guard's lifetime belongs to the service control manager.
func platformServiceAnchorSys(h *anchorHandoff) anchorSys {
	return scmAnchorSys{name: h.ServiceName}
}

// queryState reads the service's current state. A service that
// does not exist reads as stopped: the swap then proceeds and
// its Start step reports the real problem.
func (s scmAnchorSys) queryState() (uint32, error) {
	mgr, err := openSCManagerConnect()
	if err != nil {
		return 0, err
	}
	defer closeHandle(mgr)
	h, _, callErr := procOpenServiceW.Call(mgr,
		uintptr(unsafe.Pointer(utf16(s.name))), serviceQueryAccess)
	if h == 0 {
		if errnoOf(callErr) == errServiceDoesNotExist {
			return serviceStopped, nil
		}
		return 0, fmt.Errorf("OpenService %s: %v", s.name, callErr)
	}
	defer closeHandle(h)
	var st serviceStatus
	r, _, callErr := procQueryServiceStatus.Call(h, uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return 0, fmt.Errorf("QueryServiceStatus %s: %v", s.name, callErr)
	}
	return st.CurrentState, nil
}

func (s scmAnchorSys) WaitStopped(h *anchorHandoff, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		state, err := s.queryState()
		if err == nil && state == serviceStopped {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (s scmAnchorSys) Start(h *anchorHandoff) error {
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	sh, err := openService(mgr, s.name, serviceStartAccess)
	if err != nil {
		return err
	}
	defer closeHandle(sh)
	if r, _, callErr := procStartServiceW.Call(sh, 0, 0); r == 0 {
		if errnoOf(callErr) == errAlreadyRunning {
			return nil
		}
		if errno := errnoOf(callErr); errno == errFileNotFound || errno == errPathNotFound {
			return fmt.Errorf("%w: StartService: %v", errStartBinaryMissing, callErr)
		}
		return fmt.Errorf("StartService %s: %v", s.name, callErr)
	}
	return nil
}

func (s scmAnchorSys) Stop(h *anchorHandoff) error {
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	sh, err := openService(mgr, s.name, serviceStopAccess|serviceQueryAccess)
	if err != nil {
		return err
	}
	defer closeHandle(sh)
	var st serviceStatus
	procControlService.Call(sh, serviceControlStop, uintptr(unsafe.Pointer(&st)))
	s.WaitStopped(h, 30*time.Second)
	return nil
}

func (s scmAnchorSys) Running(h *anchorHandoff) bool {
	state, err := s.queryState()
	return err == nil && state == serviceRunning
}

// ---------- the host-sibling plant ----------

// serviceBinPath reads the service's registered binary path
// (the full launch line) through QueryServiceConfigW.
func serviceBinPath(name string) (string, error) {
	mgr, err := openSCManagerConnect()
	if err != nil {
		return "", err
	}
	defer closeHandle(mgr)
	h, _, callErr := procOpenServiceW.Call(mgr,
		uintptr(unsafe.Pointer(utf16(name))), serviceQueryCfgAcc)
	if h == 0 {
		return "", fmt.Errorf("OpenService %s: %v", name, callErr)
	}
	defer closeHandle(h)
	var needed uint32
	procQueryServiceConfigW.Call(h, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		return "", fmt.Errorf("QueryServiceConfig %s: no size reported", name)
	}
	buf := make([]byte, needed)
	r, _, callErr := procQueryServiceConfigW.Call(h,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return "", fmt.Errorf("QueryServiceConfig %s: %v", name, callErr)
	}
	cfg := (*queryServiceConfig)(unsafe.Pointer(&buf[0]))
	if cfg.BinaryPathName == nil {
		return "", nil
	}
	return syscall.UTF16ToString(unsafe.Slice(cfg.BinaryPathName, 4096)), nil
}

// binPathExe extracts the executable from a registered launch
// line. Our registrations are always quoted ("<path>" service
// run); an unquoted line falls back to its first field.
func binPathExe(binPath string) string {
	binPath = strings.TrimSpace(binPath)
	if strings.HasPrefix(binPath, "\"") {
		if end := strings.Index(binPath[1:], "\""); end >= 0 {
			return binPath[1 : 1+end]
		}
		return strings.Trim(binPath, "\"")
	}
	if fields := strings.Fields(binPath); len(fields) > 0 {
		return fields[0]
	}
	return binPath
}

func sameServicePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// installServiceAt registers the service at an explicit exe
// path (the suite copy), with the same auto-start, description
// and pinned DACL the self-plant's install writes, then starts
// it. It spends the caller's rights: the anchor runs as SYSTEM.
func installServiceAt(cfg config.Config, exePath string) error {
	name := cfg.Headless.ServiceName
	abs, err := filepath.Abs(exePath)
	if err != nil {
		return err
	}
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	binPath := "\"" + abs + "\" service run"
	h, _, callErr := procCreateServiceW.Call(
		mgr,
		uintptr(unsafe.Pointer(utf16(name))),
		uintptr(unsafe.Pointer(utf16(name))),
		serviceAllAccess, serviceWin32OwnProc, serviceAutoStart, serviceErrorNormal,
		uintptr(unsafe.Pointer(utf16(binPath))),
		0, 0, 0, 0, 0,
	)
	if h == 0 {
		if errnoOf(callErr) == errServiceExists {
			return fmt.Errorf("service %s already exists", name)
		}
		if errnoOf(callErr) == errServiceMarkedForDeleteCode {
			return fmt.Errorf("%w: CreateService: %v", errServiceMarkedForDelete, callErr)
		}
		return fmt.Errorf("CreateService: %v", callErr)
	}
	defer closeHandle(h)
	desc := serviceDescription{Description: utf16(
		"Relayn Mover headless engine: ships cloud-verified moves with no desktop session.")}
	procChangeServiceConfig2W.Call(h, 1, uintptr(unsafe.Pointer(&desc)))
	pinServiceDACL(h)
	if r, _, callErr := procStartServiceW.Call(h, 0, 0); r == 0 &&
		errnoOf(callErr) != errAlreadyRunning {
		return fmt.Errorf("StartService %s: %v", name, callErr)
	}
	return nil
}

// platformAnchorPlantHost is the Windows plant decision for a
// delivered host sibling (see anchorPlantHostFn in anchor.go).
func platformAnchorPlantHost(cfg config.Config, suitePath string) (string, string, string) {
	name := cfg.Headless.ServiceName
	probe := scmProbe{}
	installed, err := probe.Installed(name)
	if err != nil {
		return "placed", "", fmt.Sprintf("The Host service state could not be read (%v), so the build was placed in the suite folder only.", err)
	}
	if !installed {
		if !probe.Privileged() {
			return "placed", "", "This guard is not running with the rights to plant a service, so the Host build was placed in the suite folder only."
		}
		if err := installServiceAt(cfg, suitePath); err != nil {
			return "placed", "", fmt.Sprintf("The Host service could not be planted (%v), so the build was placed in the suite folder only.", err)
		}
		return "planted", "", ""
	}
	reg, err := serviceBinPath(name)
	if err != nil || reg == "" {
		return "placed", "", "The Host service is installed but its registered path could not be read, so the build was placed in the suite folder only."
	}
	regExe := binPathExe(reg)
	if sameServicePath(regExe, suitePath) {
		return "current", "", ""
	}
	return "refresh", regExe, ""
}

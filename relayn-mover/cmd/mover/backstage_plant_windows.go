//go:build windows

package main

// Side-by-side BETA plant. It never writes
// %ProgramData%\Relayn\Host\RelaynHost.exe and never touches the
// live Relayn Host service.

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"
)

const (
	betaServiceName = "RelaynHostBeta"
	betaExeName     = "RelaynHostBeta.exe"
)

func betaPlantHome() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "Relayn", "HostBeta")
}

func runBetaPlantSilent() int {
	exe, err := os.Executable()
	if err != nil {
		logBetaPlant("cannot locate this exe: %v", err)
		return 1
	}
	home := betaPlantHome()
	if err := os.MkdirAll(home, 0o755); err != nil {
		logBetaPlant("cannot create beta home: %v", err)
		return 1
	}
	dst := filepath.Join(home, betaExeName)
	if err := stopBetaServiceIfRunning(); err != nil {
		logBetaPlant("could not stop the BETA service before replacing it: %v", err)
		return 1
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		logBetaPlant("cannot read this exe: %v", err)
		return 1
	}
	if err := os.WriteFile(dst, raw, 0o755); err != nil {
		logBetaPlant("cannot place beta exe (live Host path was not touched): %v", err)
		return 1
	}
	if err := installBetaService(dst); err != nil {
		logBetaPlant("service plant failed: %v", err)
		return 1
	}
	logBetaPlant("BETA Host planted at %s; live Host path was not touched", dst)
	return 0
}

func stopBetaServiceIfRunning() error {
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager: %v", err)
	}
	defer procCloseServiceHandle.Call(scm)
	svc, _, _ := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(utf16(betaServiceName))), serviceAllAccess)
	if svc == 0 {
		return nil
	}
	defer procCloseServiceHandle.Call(svc)
	var st serviceStatus
	procControlService.Call(svc, serviceControlStop, uintptr(unsafe.Pointer(&st)))
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		procQueryServiceStatus.Call(svc, uintptr(unsafe.Pointer(&st)))
		if st.CurrentState == serviceStopped {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

func installBetaService(exePath string) error {
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager: %v (planting needs SYSTEM or an elevated administrator)", err)
	}
	defer procCloseServiceHandle.Call(scm)
	bin := `"` + exePath + `" backstage-service`
	svc, _, err := procCreateServiceW.Call(
		scm,
		uintptr(unsafe.Pointer(utf16(betaServiceName))),
		uintptr(unsafe.Pointer(utf16("Relayn Host BETA"))),
		serviceAllAccess,
		serviceWin32OwnProc,
		serviceAutoStart,
		serviceErrorNormal,
		uintptr(unsafe.Pointer(utf16(bin))),
		0, 0, 0, 0, 0)
	if svc == 0 {
		svc, _, err = procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(utf16(betaServiceName))), serviceAllAccess)
		if svc == 0 {
			return fmt.Errorf("CreateService: %v", err)
		}
	}
	defer procCloseServiceHandle.Call(svc)
	if r, _, callErr := procStartServiceW.Call(svc, 0, 0); r == 0 {
		// Already running is fine after a re-plant of the same build.
		_ = callErr
	}
	return nil
}

func logBetaPlant(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}

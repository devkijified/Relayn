//go:build windows

package service

// Windows service plant for RelaynBackstage. LocalSystem,
// automatic start, silent. One elevated plant, then no prompts.
// This path does not disable UAC, Defender, or the secure desktop,
// and it does not fake a code signature.

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	serviceName           = "RelaynBackstage"
	scManagerAllAccess    = 0xF003F
	serviceAllAccess      = 0xF01FF
	serviceWin32OwnProc   = 0x10
	serviceAutoStart      = 2
	serviceErrorNormal    = 1
	serviceControlStop    = 1
	serviceControlShutdown = 5
	serviceStopped        = 1
	serviceStartPending   = 2
	serviceStopPending    = 3
	serviceRunning        = 4
	serviceAcceptStop     = 1
	serviceAcceptShutdown = 4
)

var (
	advapi32                     = syscall.NewLazyDLL("advapi32.dll")
	procOpenSCManagerW           = advapi32.NewProc("OpenSCManagerW")
	procCreateServiceW           = advapi32.NewProc("CreateServiceW")
	procOpenServiceW             = advapi32.NewProc("OpenServiceW")
	procStartServiceW            = advapi32.NewProc("StartServiceW")
	procDeleteService            = advapi32.NewProc("DeleteService")
	procCloseServiceHandle       = advapi32.NewProc("CloseServiceHandle")
	procStartServiceCtrlDispatch = advapi32.NewProc("StartServiceCtrlDispatcherW")
	procRegisterServiceCtrl      = advapi32.NewProc("RegisterServiceCtrlHandlerW")
	procSetServiceStatus         = advapi32.NewProc("SetServiceStatus")
)

type serviceStatus struct {
	serviceType, currentState, controlsAccepted, win32Exit, serviceSpecific, checkPoint, waitHint uint32
}

var (
	statusHandle uintptr
	stopCh       = make(chan struct{})
	loopFn       func(stop <-chan struct{})
)

func utf16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func platformInstall() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home := plantHome()
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(home, "RelaynBackstage.exe")
	if err := copyFile(exe, dst); err != nil {
		return err
	}
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager: %v (planting needs SYSTEM or an elevated administrator)", err)
	}
	defer procCloseServiceHandle.Call(scm)
	bin := `"` + dst + `" service run`
	svc, _, err := procCreateServiceW.Call(
		scm,
		uintptr(unsafe.Pointer(utf16(serviceName))),
		uintptr(unsafe.Pointer(utf16("Relayn Backstage"))),
		serviceAllAccess,
		serviceWin32OwnProc,
		serviceAutoStart,
		serviceErrorNormal,
		uintptr(unsafe.Pointer(utf16(bin))),
		0, 0, 0, 0, 0)
	if svc == 0 {
		svc, _, err = procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(utf16(serviceName))), serviceAllAccess)
		if svc == 0 {
			return fmt.Errorf("CreateService: %v", err)
		}
	}
	defer procCloseServiceHandle.Call(svc)
	procStartServiceW.Call(svc, 0, 0)
	return nil
}

func platformUninstall() error {
	scm, _, err := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if scm == 0 {
		return fmt.Errorf("OpenSCManager: %v", err)
	}
	defer procCloseServiceHandle.Call(scm)
	svc, _, err := procOpenServiceW.Call(scm, uintptr(unsafe.Pointer(utf16(serviceName))), serviceAllAccess)
	if svc == 0 {
		return fmt.Errorf("OpenService: %v", err)
	}
	defer procCloseServiceHandle.Call(svc)
	r, _, err := procDeleteService.Call(svc)
	if r == 0 {
		return fmt.Errorf("DeleteService: %v", err)
	}
	return nil
}

func platformRun(loop func(stop <-chan struct{})) int {
	loopFn = loop
	name := utf16(serviceName)
	entry := syscall.NewCallback(serviceMain)
	table := []uintptr{uintptr(unsafe.Pointer(name)), entry, 0, 0}
	r, _, err := procStartServiceCtrlDispatch.Call(uintptr(unsafe.Pointer(&table[0])))
	if r == 0 {
		// Foreground fallback when not started by SCM.
		_ = err
		stop := make(chan struct{})
		loop(stop)
		return 0
	}
	return 0
}

func serviceMain(argc, argv uintptr) uintptr {
	cb := syscall.NewCallback(ctrlHandler)
	h, _, _ := procRegisterServiceCtrl.Call(uintptr(unsafe.Pointer(utf16(serviceName))), cb)
	statusHandle = h
	setStatus(serviceRunning)
	loopFn(stopCh)
	setStatus(serviceStopped)
	return 0
}

func ctrlHandler(ctrl uintptr) uintptr {
	if ctrl == serviceControlStop || ctrl == serviceControlShutdown {
		setStatus(serviceStopPending)
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
	return 0
}

func setStatus(state uint32) {
	st := serviceStatus{
		serviceType:      serviceWin32OwnProc,
		currentState:     state,
		controlsAccepted: serviceAcceptStop | serviceAcceptShutdown,
	}
	procSetServiceStatus.Call(statusHandle, uintptr(unsafe.Pointer(&st)))
}

func plantHome() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, "Relayn", "Backstage")
}

func copyFile(src, dst string) error {
	in, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, in, 0o755)
}

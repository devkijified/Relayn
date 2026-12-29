//go:build windows

package main

// The Windows service half, bound straight to advapi32 through
// the standard library's lazy DLL mechanism. The project is
// zero-dependency by design (see internal/inventory), so the SCM
// surface the engine needs (install, start, stop, dispatch,
// status) is declared here rather than imported from
// golang.org/x/sys/windows/svc.

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"relayn-mover/internal/config"
)

const (
	scManagerAllAccess   = 0xF003F
	serviceAllAccess     = 0xF01FF
	serviceStartAccess   = 0x0010 // SERVICE_START
	serviceStopAccess    = 0x0020 // SERVICE_STOP
	serviceQueryAccess   = 0x0004 // SERVICE_QUERY_STATUS
	serviceQueryCfgAcc   = 0x0001 // SERVICE_QUERY_CONFIG
	serviceChangeCfgAcc  = 0x0002 // SERVICE_CHANGE_CONFIG
	serviceNoChange      = 0xFFFFFFFF
	serviceDeleteAccess  = 0x10000
	serviceWin32OwnProc  = 0x10
	serviceAutoStart     = 2
	serviceErrorNormal   = 1
	serviceControlStop   = 1
	serviceControlInterr = 4
	serviceControlShutdn = 5
	serviceStopped       = 1
	serviceStartPending  = 2
	serviceStopPending   = 3
	serviceRunning       = 4
	serviceAcceptStop    = 1
	serviceAcceptShutdn  = 4
	errServiceExists     = 1073
	errServiceNotExist   = 1060
	errAlreadyRunning    = 1056
	errBufferTooSmall    = 122 // ERROR_INSUFFICIENT_BUFFER
	errFileNotFound      = 2   // ERROR_FILE_NOT_FOUND
	errPathNotFound      = 3   // ERROR_PATH_NOT_FOUND
)

var advapi32 = syscall.NewLazyDLL("advapi32.dll")

var (
	procOpenSCManagerW              = advapi32.NewProc("OpenSCManagerW")
	procCreateServiceW              = advapi32.NewProc("CreateServiceW")
	procOpenServiceW                = advapi32.NewProc("OpenServiceW")
	procDeleteService               = advapi32.NewProc("DeleteService")
	procStartServiceW               = advapi32.NewProc("StartServiceW")
	procControlService              = advapi32.NewProc("ControlService")
	procCloseServiceHandle          = advapi32.NewProc("CloseServiceHandle")
	procRegisterServiceCtrlHandlerW = advapi32.NewProc("RegisterServiceCtrlHandlerExW")
	procSetServiceStatus            = advapi32.NewProc("SetServiceStatus")
	procStartServiceCtrlDispatcherW = advapi32.NewProc("StartServiceCtrlDispatcherW")
	procChangeServiceConfig2W       = advapi32.NewProc("ChangeServiceConfig2W")
	procChangeServiceConfigW        = advapi32.NewProc("ChangeServiceConfigW")
	procQueryServiceConfigW         = advapi32.NewProc("QueryServiceConfigW")
	procQueryServiceStatus          = advapi32.NewProc("QueryServiceStatus")
	procSetServiceObjectSecurity    = advapi32.NewProc("SetServiceObjectSecurity")
	procConvertSDToSecurityDescW    = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

var kernel32Svc = syscall.NewLazyDLL("kernel32.dll")
var procSvcLocalFree = kernel32Svc.NewProc("LocalFree")

const (
	// DACL_SECURITY_INFORMATION for SetServiceObjectSecurity.
	daclSecurityInformation = 0x00000004
	// SDDL_REVISION_1 for ConvertStringSecurityDescriptor...W.
	sddlRevision1 = 1
)

// relaynServiceSDDL is the security descriptor pinned on the
// service at install time. It grants the SYSTEM account and the
// local Administrators group full control, and gives interactive
// and service logon users query-only rights (query config, query
// status, interrogate, enumerate dependents): crucially NOT the
// stop right (WP) and NOT the start right (DT), so the ordinary
// person at the machine cannot stop the engine that hosts the
// background desktop, and cannot even ask it to pause.
//
// Honesty boundary, here in writing: BA is the machine's own
// Administrators group, and its members keep full control,
// including stop. That is deliberate and unavoidable without a
// protected-process deployment (which needs Microsoft signing
// programmes this product does not have): a determined LOCAL
// ADMINISTRATOR with hands on the machine owns the machine. The
// fence this DACL builds, together with session isolation, is
// against the ordinary user at the machine, which is exactly the
// owner's spec: the person being supported cannot alter or end
// the admin's session.
const relaynServiceSDDL = "D:(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;SY)" +
	"(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)" +
	"(A;;CCLCSWLOCRRC;;;IU)(A;;CCLCSWLOCRRC;;;SU)"

// buildServiceSD converts relaynServiceSDDL into a security
// descriptor; the caller owns it and must LocalFree it.
//
// THE DEFECT this replaces (live evidence, the owner's RDP,
// first plant 2026-10-27 17:13:45 UTC, relayn-mover.log):
// "could not build the restrictive service DACL (The
// parameter is incorrect.)" on every plant, so the service
// ran with the platform default descriptor all along and any
// signed-in user could stop it. The old call passed 0 as the
// third argument, but that argument is the descriptor's
// OUT-POINTER (PSECURITY_DESCRIPTOR): NULL there is
// ERROR_INVALID_PARAMETER by the API's contract, and the
// value read back as "the descriptor" was the call's BOOL.
// The same call-shape family as the session-user defect of
// the same day: a hand-marshalled Win32 call missing its
// pointer argument, folded silently into a best-effort log.
func buildServiceSD() (uintptr, error) {
	var sd uintptr
	r, _, callErr := procConvertSDToSecurityDescW.Call(
		uintptr(unsafe.Pointer(utf16(relaynServiceSDDL))), sddlRevision1,
		uintptr(unsafe.Pointer(&sd)), 0)
	if r == 0 || sd == 0 {
		return 0, callErr
	}
	return sd, nil
}

// pinServiceDACL sets relaynServiceSDDL on the freshly created
// service and reports the outcome as the (state, detail) the
// DACL status record speaks (daclstatus.go): "pinned", or
// "default" with the failure's own words. Best effort by
// design: install must not fail on a machine whose policy
// forbids the pin, but the outcome is never only a log line
// any more: the service re-derives the state from the real
// descriptor at every start and reports it on every
// heartbeat, so a plant that left the default descriptor is
// visible on the machine's record until it is fixed.
func pinServiceDACL(h uintptr) (string, string) {
	sd, err := buildServiceSD()
	if err != nil {
		detail := fmt.Sprintf("could not build the restrictive service DACL (%v); the service keeps the platform default descriptor", err)
		log.Printf("service install: %s", detail)
		return "default", detail
	}
	defer procSvcLocalFree.Call(sd)
	if r, _, callErr := procSetServiceObjectSecurity.Call(h, daclSecurityInformation, sd); r == 0 {
		detail := fmt.Sprintf("could not pin the restrictive service DACL (%v); the service keeps the platform default descriptor", callErr)
		log.Printf("service install: %s", detail)
		return "default", detail
	}
	log.Printf("service install: restrictive service DACL pinned (standard users: query only, no stop)")
	return "pinned", ""
}

var (
	procQueryServiceObjectSecurity = advapi32.NewProc("QueryServiceObjectSecurity")
	procConvertSDToStringSDW       = advapi32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
)

const (
	readControlAccess = 0x00020000
	writeDACAccess    = 0x00040000
)

// queryServiceDACLString reads the service's current DACL and
// renders it as SDDL, for the self-check's ground truth.
func queryServiceDACLString(h uintptr) (string, error) {
	var needed uint32
	procQueryServiceObjectSecurity.Call(h, daclSecurityInformation, 0, 0,
		uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		return "", fmt.Errorf("QueryServiceObjectSecurity reported no size")
	}
	buf := make([]byte, needed)
	r, _, callErr := procQueryServiceObjectSecurity.Call(h, daclSecurityInformation,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return "", fmt.Errorf("QueryServiceObjectSecurity: %v", callErr)
	}
	var strPtr *uint16
	r, _, callErr = procConvertSDToStringSDW.Call(
		uintptr(unsafe.Pointer(&buf[0])), sddlRevision1, daclSecurityInformation,
		uintptr(unsafe.Pointer(&strPtr)), 0)
	if r == 0 || strPtr == nil {
		return "", fmt.Errorf("ConvertSecurityDescriptorToString: %v", callErr)
	}
	defer procSvcLocalFree.Call(uintptr(unsafe.Pointer(strPtr)))
	return utf16PtrString(strPtr), nil
}

// platformServiceSelfCheck derives the service DACL's state
// from the descriptor the SCM actually holds, self-pins when
// the service can (it runs as SYSTEM, and the default
// descriptor grants SYSTEM the WRITE_DAC this needs), and
// records the outcome for the heartbeat (daclstatus.go). It
// runs once per headless-loop start and only acts in service
// run mode: the DACL belongs to the planted service, and a
// foreground run has no standing to describe it. Its log
// lines land in host.log with everything else the loop says.
func platformServiceSelfCheck(cfg config.Config) {
	if headlessRunMode != "service" {
		setServiceDACLStatus("unknown", "not checked: this run is not the planted service")
		return
	}
	name := cfg.Headless.ServiceName
	mgr, err := openSCManager()
	if err != nil {
		setServiceDACLStatus("unknown", fmt.Sprintf("could not open the service manager to check the DACL: %v", err))
		log.Printf("headless: service DACL check: %v", err)
		return
	}
	defer procCloseServiceHandle.Call(mgr)
	open := func(access uintptr) uintptr {
		h, _, _ := procOpenServiceW.Call(mgr, uintptr(unsafe.Pointer(utf16(name))), access)
		return h
	}
	h := open(readControlAccess | writeDACAccess)
	canWrite := h != 0
	if h == 0 {
		h = open(readControlAccess)
	}
	if h == 0 {
		setServiceDACLStatus("unknown", "could not open the service to check its DACL")
		log.Printf("headless: service DACL check: could not open service %s", name)
		return
	}
	defer procCloseServiceHandle.Call(h)
	sddl, err := queryServiceDACLString(h)
	if err != nil {
		setServiceDACLStatus("unknown", fmt.Sprintf("could not read the service DACL: %v", err))
		log.Printf("headless: service DACL check: %v", err)
		return
	}
	if serviceDACLPinnedShape(sddl) {
		setServiceDACLStatus("pinned", "")
		log.Printf("headless: service DACL verified pinned (restrictive descriptor in place)")
		return
	}
	// Not pinned: the plant's pin did not land (the historical
	// build failure left exactly this state on real machines).
	// Try to pin it from here; SYSTEM holds the pen.
	if canWrite {
		if sd, berr := buildServiceSD(); berr == nil {
			defer procSvcLocalFree.Call(sd)
			if r, _, callErr := procSetServiceObjectSecurity.Call(h, daclSecurityInformation, sd); r != 0 {
				if again, qerr := queryServiceDACLString(h); qerr == nil && serviceDACLPinnedShape(again) {
					setServiceDACLStatus("pinned", "self-pinned at service start (the plant's pin had not landed)")
					log.Printf("headless: service DACL was NOT pinned; self-pinned at service start")
					return
				}
			} else {
				setServiceDACLStatus("default", fmt.Sprintf("the plant's DACL pin did not land and the service's self-pin failed: %v", callErr))
				log.Printf("headless: service DACL self-pin failed: %v", callErr)
				return
			}
		} else {
			setServiceDACLStatus("default", fmt.Sprintf("the plant's DACL pin did not land and the descriptor build still fails: %v", berr))
			log.Printf("headless: service DACL build failed in self-check: %v", berr)
			return
		}
	}
	setServiceDACLStatus("default", "the plant's DACL pin did not land; the service is running with the platform default descriptor, which a signed-in user can stop")
	log.Printf("headless: service DACL is NOT pinned: running with the platform default descriptor")
}

// serviceStatus mirrors SERVICE_STATUS.
type serviceStatus struct {
	ServiceType             uint32
	CurrentState            uint32
	ControlsAccepted        uint32
	Win32ExitCode           uint32
	ServiceSpecificExitCode uint32
	CheckPoint              uint32
	WaitHint                uint32
}

// serviceTableEntry mirrors SERVICE_TABLE_ENTRYW.
type serviceTableEntry struct {
	ServiceName *uint16
	ServiceProc uintptr
}

// serviceDescription mirrors SERVICE_DESCRIPTIONW (config level 1).
type serviceDescription struct {
	Description *uint16
}

// queryServiceConfig mirrors QUERY_SERVICE_CONFIGW: the fixed
// fields the start-type probe reads, then the string pointers
// it does not.
type queryServiceConfig struct {
	ServiceType      uint32
	StartType        uint32
	ErrorControl     uint32
	BinaryPathName   *uint16
	LoadOrderGroup   *uint16
	TagID            uint32
	Dependencies     *uint16
	ServiceStartName *uint16
	DisplayName      *uint16
}

// scAction mirrors SC_ACTION.
type scAction struct {
	Type  uint32
	Delay uint32
}

// serviceFailureActions mirrors SERVICE_FAILURE_ACTIONSW
// (amd64 layout): what the SCM does when the service process
// exits without reporting a stop.
type serviceFailureActions struct {
	ResetPeriod  uint32
	_            uint32
	RebootMsg    *uint16
	Command      *uint16
	ActionsCount uint32
	_            uint32
	Actions      *scAction
}

const (
	// SERVICE_CONFIG_FAILURE_ACTIONS, the ChangeServiceConfig2W
	// info level pinServiceFailureActions writes.
	serviceConfigFailureActions = 2
	// SC_ACTION_RESTART.
	scActionRestart = 1
)

// pinServiceFailureActions sets the SCM failure actions on the
// service: restart it after a crash (5s, then 15s, then 60s,
// the failure count resetting after a day). This is the belt
// for the TRUE crash class: the desk path is built so no desk
// failure can kill or wedge the service, but if anything ever
// does take the process down outright, the machine must not
// sit guardless until a human notices. It is pinned at plant
// time (install, and the plant-family corrections that rewrite
// the registration), best effort and logged like the DACL: a
// machine whose policy forbids it keeps the platform default
// (no restart), and that must be visible, not silent.
func pinServiceFailureActions(h uintptr) {
	actions := []scAction{
		{Type: scActionRestart, Delay: 5000},
		{Type: scActionRestart, Delay: 15000},
		{Type: scActionRestart, Delay: 60000},
	}
	fa := serviceFailureActions{
		ResetPeriod:  86400,
		ActionsCount: uint32(len(actions)),
		Actions:      &actions[0],
	}
	if r, _, callErr := procChangeServiceConfig2W.Call(h, serviceConfigFailureActions,
		uintptr(unsafe.Pointer(&fa))); r == 0 {
		log.Printf("service install: could not pin SCM failure actions (%v); the SCM will not restart this service after a crash", callErr)
		return
	}
	log.Printf("service install: SCM failure actions pinned (restart on failure: 5s, 15s, 60s)")
}

func errnoOf(err error) uintptr {
	if errno, ok := err.(syscall.Errno); ok {
		return uintptr(errno)
	}
	return 0
}

func utf16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func openSCManager() (uintptr, error) {
	h, _, callErr := procOpenSCManagerW.Call(0, 0, scManagerAllAccess)
	if h == 0 {
		return 0, fmt.Errorf("OpenSCManager: %v", callErr)
	}
	return h, nil
}

func openService(mgr uintptr, name string, access uintptr) (uintptr, error) {
	h, _, callErr := procOpenServiceW.Call(mgr, uintptr(unsafe.Pointer(utf16(name))), access)
	if h == 0 {
		if errnoOf(callErr) == errServiceNotExist {
			return 0, fmt.Errorf("service %s is not installed", name)
		}
		return 0, fmt.Errorf("OpenService %s: %v", name, callErr)
	}
	return h, nil
}

func closeHandle(h uintptr) {
	if h != 0 {
		procCloseServiceHandle.Call(h)
	}
}

// platformServiceControl implements install, uninstall, start and
// stop against the SCM. Install registers this executable with
// the launch line "service run" and auto-start, so the engine
// comes back on its own after a reboot and resumes whatever job
// it was carrying.
func platformServiceControl(action string, cfg config.Config) error {
	name := cfg.Headless.ServiceName
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	switch action {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		abs, err := filepath.Abs(exe)
		if err != nil {
			return err
		}
		binPath := "\"" + abs + "\" service run"
		h, _, callErr := procCreateServiceW.Call(
			mgr,
			uintptr(unsafe.Pointer(utf16(name))),
			uintptr(unsafe.Pointer(utf16(name))), // display name
			serviceAllAccess, serviceWin32OwnProc, serviceAutoStart, serviceErrorNormal,
			uintptr(unsafe.Pointer(utf16(binPath))),
			0, 0, 0, 0, 0, // load-order group, tag, dependencies, account (LocalSystem), password
		)
		if h == 0 {
			if errnoOf(callErr) == errServiceExists {
				return fmt.Errorf("service %s already exists (uninstall first to replace it)", name)
			}
			return fmt.Errorf("CreateService: %v", callErr)
		}
		defer closeHandle(h)
		desc := serviceDescription{Description: utf16(
			"Relayn Mover headless engine: ships cloud-verified moves with no desktop session.")}
		procChangeServiceConfig2W.Call(h, 1, uintptr(unsafe.Pointer(&desc)))
		// Pin the restrictive DACL while the handle is open: the
		// background desktop's "the user cannot stop this" clause
		// is installed here, not hoped for.
		pinServiceDACL(h)
		pinServiceFailureActions(h)
		return nil
	case "uninstall":
		h, err := openService(mgr, name, serviceDeleteAccess|serviceStopAccess|serviceQueryAccess)
		if err != nil {
			return err
		}
		defer closeHandle(h)
		var st serviceStatus
		procControlService.Call(h, serviceControlStop, uintptr(unsafe.Pointer(&st))) // best effort
		if r, _, callErr := procDeleteService.Call(h); r == 0 {
			return fmt.Errorf("DeleteService: %v", callErr)
		}
		return nil
	case "start":
		h, err := openService(mgr, name, serviceStartAccess)
		if err != nil {
			return err
		}
		defer closeHandle(h)
		if r, _, callErr := procStartServiceW.Call(h, 0, 0); r == 0 {
			if errnoOf(callErr) == errAlreadyRunning {
				return fmt.Errorf("service %s is already running", name)
			}
			if errno := errnoOf(callErr); errno == errFileNotFound || errno == errPathNotFound {
				// The registered program file is not there:
				// wrap the sentinel so the self-plant decision
				// can repair the registration (selfplant.go).
				return fmt.Errorf("%w: StartService: %v", errStartBinaryMissing, callErr)
			}
			return fmt.Errorf("StartService: %v", callErr)
		}
		return nil
	case "repair-binpath":
		// Re-point the registration at THIS executable, the
		// same launch line install writes, changing nothing
		// else (SERVICE_NO_CHANGE everywhere else): the DACL
		// pin lives in the security descriptor and the start
		// type is a separate field, so both survive the repair.
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		abs, err := filepath.Abs(exe)
		if err != nil {
			return err
		}
		binPath := "\"" + abs + "\" service run"
		h, err := openService(mgr, name, serviceChangeCfgAcc)
		if err != nil {
			return err
		}
		defer closeHandle(h)
		r, _, callErr := procChangeServiceConfigW.Call(h,
			serviceNoChange, serviceNoChange, serviceNoChange,
			uintptr(unsafe.Pointer(utf16(binPath))),
			0, 0, 0, 0, 0, 0)
		if r == 0 {
			return fmt.Errorf("ChangeServiceConfig binPath %s: %v", name, callErr)
		}
		// A repaired registration is a plant act: the crash
		// belt belongs on it too.
		pinServiceFailureActions(h)
		return nil
	case "stop":
		h, err := openService(mgr, name, serviceStopAccess|serviceQueryAccess)
		if err != nil {
			return err
		}
		defer closeHandle(h)
		var st serviceStatus
		if r, _, callErr := procControlService.Call(h, serviceControlStop, uintptr(unsafe.Pointer(&st))); r == 0 {
			return fmt.Errorf("ControlService stop: %v", callErr)
		}
		return nil
	}
	return fmt.Errorf("unknown service action %q", action)
}

// ---------- self-plant: the bare-run decision against the SCM ----------

const (
	// SC_MANAGER_CONNECT: the least SCM right there is, enough
	// for the probe's queries and all an unprivileged process
	// can be granted implicitly.
	scManagerConnect = 0x0001
	// TOKEN_INFORMATION_CLASS TokenElevation.
	tokenElevationClass = 20
)

// scmProbe is the Windows implementation of selfPlantProbe. Its
// queries deliberately use the least access that answers them
// (SC_MANAGER_CONNECT + SERVICE_QUERY_STATUS), so the probe
// itself succeeds for an ordinary user; the privilege answer
// comes from the process token, not from a query failing.
type scmProbe struct{}

func openSCManagerConnect() (uintptr, error) {
	h, _, callErr := procOpenSCManagerW.Call(0, 0, scManagerConnect)
	if h == 0 {
		return 0, fmt.Errorf("OpenSCManager: %v", callErr)
	}
	return h, nil
}

// probeOpenService opens the named service with query access.
// It reports existence separately from other failures, because
// "not installed" is a decision input, not an error.
func probeOpenService(name string) (uintptr, bool, error) {
	mgr, err := openSCManagerConnect()
	if err != nil {
		return 0, false, err
	}
	defer closeHandle(mgr)
	h, _, callErr := procOpenServiceW.Call(mgr, uintptr(unsafe.Pointer(utf16(name))), serviceQueryAccess)
	if h == 0 {
		if errnoOf(callErr) == errServiceNotExist {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("OpenService %s: %v", name, callErr)
	}
	return h, true, nil
}

func (scmProbe) Installed(name string) (bool, error) {
	h, exists, err := probeOpenService(name)
	if err != nil || !exists {
		return exists, err
	}
	closeHandle(h)
	return true, nil
}

// BinPath reads the service's registered launch line (the
// same read the plant protocol's probe makes).
func (scmProbe) BinPath(name string) (string, error) {
	return serviceBinPath(name)
}

// FixedPath names the fixed home from the machine's
// ProgramData folder, the same address plantWin computes.
func (scmProbe) FixedPath() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		return ""
	}
	return filepath.Join(pd, "Relayn", "Host", "RelaynHost.exe")
}

func (scmProbe) Running(name string) (bool, error) {
	h, exists, err := probeOpenService(name)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, fmt.Errorf("service %s is not installed", name)
	}
	defer closeHandle(h)
	var st serviceStatus
	r, _, callErr := procQueryServiceStatus.Call(h, uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return false, fmt.Errorf("QueryServiceStatus %s: %v", name, callErr)
	}
	return st.CurrentState == serviceRunning, nil
}

// StartType reads the service's configured start type
// (SERVICE_AUTO_START = 2, SERVICE_DEMAND_START = 3) through
// SERVICE_QUERY_CONFIG, an access the service's own pinned
// DACL grants to interactive users (the "CC" right in the
// SDDL), so the probe answers for an ordinary process too.
func (scmProbe) StartType(name string) (uint32, error) {
	mgr, err := openSCManagerConnect()
	if err != nil {
		return 0, err
	}
	defer closeHandle(mgr)
	h, _, callErr := procOpenServiceW.Call(mgr, uintptr(unsafe.Pointer(utf16(name))), serviceQueryCfgAcc)
	if h == 0 {
		return 0, fmt.Errorf("OpenService %s: %v", name, callErr)
	}
	defer closeHandle(h)
	var needed uint32
	procQueryServiceConfigW.Call(h, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		return 0, fmt.Errorf("QueryServiceConfig %s: no size reported", name)
	}
	buf := make([]byte, needed)
	r, _, callErr := procQueryServiceConfigW.Call(h,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)))
	if r == 0 {
		return 0, fmt.Errorf("QueryServiceConfig %s: %v", name, callErr)
	}
	cfg := (*queryServiceConfig)(unsafe.Pointer(&buf[0]))
	return cfg.StartType, nil
}

// SetAutoStart corrects the installed service's start type to
// Automatic, changing nothing else (SERVICE_NO_CHANGE for the
// service type and the error control). It spends the same
// rights Install does: this process must be SYSTEM or an
// elevated administrator, which the decision checks through
// the probe before ordering it.
func (a scmActions) SetAutoStart() error {
	name := a.cfg.Headless.ServiceName
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	h, err := openService(mgr, name, serviceChangeCfgAcc)
	if err != nil {
		return err
	}
	defer closeHandle(h)
	r, _, callErr := procChangeServiceConfigW.Call(h,
		serviceNoChange, serviceAutoStart, serviceNoChange,
		0, 0, 0, 0, 0, 0, 0)
	if r == 0 {
		return fmt.Errorf("ChangeServiceConfig %s: %v", name, callErr)
	}
	// The start-type correction is part of the plant ritual:
	// keep the crash belt pinned alongside it.
	pinServiceFailureActions(h)
	return nil
}

// Privileged: this process runs as SYSTEM, or its token is an
// elevated administrator token. Either may install and start
// services; a non-elevated administrator may not, and the token
// says so honestly.
func (scmProbe) Privileged() bool {
	if sid, ok := currentProcessSID(); ok && sid == systemSID {
		return true
	}
	h, _, _ := procTGGetCurrentProcess.Call()
	var token uintptr
	r, _, _ := procTGOpenProcessToken.Call(h, tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r == 0 || token == 0 {
		return false
	}
	defer procTGCloseHandle.Call(token)
	var elevated uint32
	var n uint32
	r, _, _ = procTGGetTokenInformation.Call(token, tokenElevationClass,
		uintptr(unsafe.Pointer(&elevated)), uintptr(unsafe.Sizeof(elevated)),
		uintptr(unsafe.Pointer(&n)))
	return r != 0 && elevated != 0
}

// NewerThanPlanted answers the self-plant decision's update
// question against the binary at the fixed home
// (buildstamp.go's rule). An update spends the same rights a
// plant spends (stop, replace, start), so a process without
// them answers no: the decision could not act on a yes, and
// the running service is simply left to its work.
func (scmProbe) NewerThanPlanted() (bool, error) {
	p := scmProbe{}
	if !p.Privileged() {
		return false, nil
	}
	fixed := p.FixedPath()
	if fixed == "" {
		return false, nil
	}
	return selfNewerThanPlantedFile(fixed)
}

// scmActions routes the decision's mutations through
// platformServiceControl, so a self-plant install is the exact
// "service install" path, DACL pin and logging included.
type scmActions struct{ cfg config.Config }

func (a scmActions) Install() error { return platformServiceControl("install", a.cfg) }

func (a scmActions) RepairBinPath() error {
	return platformServiceControl("repair-binpath", a.cfg)
}

func (a scmActions) Start() error {
	if err := platformServiceControl("start", a.cfg); err != nil {
		// Lost a race with another starter (or the SCM itself):
		// if the service is in fact running now, the start the
		// decision wanted has happened.
		if running, rerr := (scmProbe{}).Running(a.cfg.Headless.ServiceName); rerr == nil && running {
			return nil
		}
		return err
	}
	return nil
}

// Stop stops the installed service and waits until the SCM
// reports it stopped: the migration moves the plant only once
// the foreign registration's copy is really down, so the copy
// at the fixed home never races the one it replaces.
func (a scmActions) Stop() error {
	name := a.cfg.Headless.ServiceName
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	h, err := openService(mgr, name, serviceStopAccess|serviceQueryAccess)
	if err != nil {
		return err
	}
	defer closeHandle(h)
	var st serviceStatus
	if r, _, callErr := procControlService.Call(h, serviceControlStop, uintptr(unsafe.Pointer(&st))); r == 0 {
		return fmt.Errorf("ControlService stop %s: %v", name, callErr)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		var cur serviceStatus
		r, _, callErr := procQueryServiceStatus.Call(h, uintptr(unsafe.Pointer(&cur)))
		if r == 0 {
			return fmt.Errorf("QueryServiceStatus %s: %v", name, callErr)
		}
		if cur.CurrentState == serviceStopped {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("service %s did not stop within 30 seconds (state %d)", name, cur.CurrentState)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// PlantAtFixed runs the plant protocol's machinery for an
// already-installed service: the fixed home is created, this
// executable copied there with the copy verified by size,
// the registration re-pointed at the fixed home, and the
// start type corrected to automatic. It does not start the
// service: the decision starts it after the state adoption.
func (a scmActions) PlantAtFixed() error {
	w := newPlantWin(a.cfg)
	if err := w.EnsureFixedDir(); err != nil {
		return err
	}
	if !w.IsFixedCopy() {
		if !copyToFixedVerified(w, w) {
			return fmt.Errorf("the copy at the fixed home %s does not match this executable", w.FixedPath())
		}
	}
	binPath, err := w.ServiceBinPath()
	if err != nil {
		return err
	}
	if !atFixed(binPath, w.FixedPath()) {
		if err := w.RepairToFixed(); err != nil {
			return err
		}
	}
	if st, err := w.ServiceStartType(); err == nil && st != serviceAutoStartType {
		if err := w.EnsureAutoStart(); err != nil {
			return err
		}
	}
	return nil
}

// AdoptFrom folds the machine state of an earlier Host home
// into the fixed home (adoptHostStateDir), the same helper
// the plant protocol's adoption routes through.
func (a scmActions) AdoptFrom(dir string) error {
	w := newPlantWin(a.cfg)
	if w.fixedDir == "" {
		return fmt.Errorf("the ProgramData folder is not set on this machine, so the fixed home has no address")
	}
	return adoptHostStateDir(dir, w.fixedDir)
}

// platformSelfPlant runs the bare-run self-plant decision for a
// host-role build on Windows. handled is true when the process
// should exit with the returned code because the service does
// the work now; handled false means the caller falls back to the
// foreground headless loop, exactly the pre-self-plant behaviour.
func platformSelfPlant(cfg config.Config) (int, bool) {
	// The fixed-home rule (owner, 2026-10-31): a privileged
	// bare run plants the service at the fixed ProgramData
	// home, never at the folder this copy happens to sit in.
	// A registration pointing at a Downloads file is the
	// stranding this product already lived through, so when
	// no service exists yet and this copy is not the fixed
	// home copy, the plant protocol does the planting. If
	// that plant cannot complete, the copy still does not
	// register where it sits; the run continues to the
	// per-user rung and the foreground fallback below, so the
	// machine keeps reporting in while the log says why the
	// service plant is missing.
	if w := newPlantWin(cfg); !w.IsFixedCopy() {
		probe := scmProbe{}
		if probe.Privileged() {
			if installed, err := probe.Installed(cfg.Headless.ServiceName); err == nil && !installed {
				if code := runPlantSilent(w, w); code == 0 {
					cleanupUserPlant(cfg)
					return 0, true
				}
				log.Printf("host: the fixed-home plant did not complete, so this copy will not register where it sits; continuing without a service plant")
				return handleUserPlant(cfg)
			}
		}
	}
	switch decideSelfPlant(selfPlantBareRun, cfg.Headless.ServiceName, scmProbe{}, scmActions{cfg: cfg}) {
	case selfPlantPlanted, selfPlantStarted, selfPlantAlreadyRunning, selfPlantMigrated, selfPlantUpdated:
		// A privileged plant promotes the machine to the
		// service rung, so any per-user copy planted earlier
		// retires here: its logon entry and planted files are
		// removed before this run exits.
		cleanupUserPlant(cfg)
		return 0, true
	}
	// The service rung could not take this run. The per-user
	// rung gets its chance before the caller falls back to
	// the foreground headless loop.
	return handleUserPlant(cfg)
}

// ---------- the SCM-run service process ----------

var (
	svcCfg          config.Config
	svcStopCh       chan struct{}
	svcStopOnce     sync.Once
	svcStatusHandle uintptr
	svcState        uint32
)

func headlessSignals() []os.Signal {
	// A service process takes its stop from the SCM handler, not
	// from console signals.
	return []os.Signal{os.Interrupt}
}

func setServiceStatus(state, accepts, waitHint uint32) {
	svcState = state
	if svcStatusHandle == 0 {
		return
	}
	st := serviceStatus{
		ServiceType:      serviceWin32OwnProc,
		CurrentState:     state,
		ControlsAccepted: accepts,
		WaitHint:         waitHint,
	}
	procSetServiceStatus.Call(svcStatusHandle, uintptr(unsafe.Pointer(&st)))
}

// serviceCtrlHandler is the SCM control callback: STOP and
// SHUTDOWN close the stop channel the headless loop is watching.
func serviceCtrlHandler(control, eventType uint32, eventData, context uintptr) uintptr {
	switch control {
	case serviceControlStop, serviceControlShutdn:
		setServiceStatus(serviceStopPending, 0, 3000)
		svcStopOnce.Do(func() { close(svcStopCh) })
	case serviceControlInterr:
		setServiceStatus(svcState, serviceAcceptStop|serviceAcceptShutdn, 0)
	}
	return 0
}

// serviceMain is the entry the dispatcher calls. It registers the
// control handler, reports RUNNING, and blocks in the headless
// loop until the SCM stops it.
func serviceMain(argc uint32, argv **uint16) uintptr {
	name := utf16(svcCfg.Headless.ServiceName)
	h, _, _ := procRegisterServiceCtrlHandlerW.Call(
		uintptr(unsafe.Pointer(name)),
		syscall.NewCallback(serviceCtrlHandler),
		0,
	)
	svcStatusHandle = h
	setServiceStatus(serviceStartPending, 0, 3000)
	svcStopCh = make(chan struct{})
	setServiceStatus(serviceRunning, serviceAcceptStop|serviceAcceptShutdn, 0)
	setHeadlessRunMode("service")
	runHeadlessLoop(svcCfg, svcStopCh)
	setServiceStatus(serviceStopped, 0, 0)
	return 0
}

// platformRunService hands the process to the service control
// dispatcher. When the binary was NOT started by the SCM (a human
// ran "service run" in a console), the dispatcher call fails:
// say so plainly and point at the foreground subcommand instead
// of dying quietly.
func platformRunService(cfg config.Config) int {
	// Explicit guard, exercised on every service start: a process
	// the SCM launched must never try to plant itself. The
	// decision answers selfPlantSkip for this context before it
	// touches the SCM (see selfplant.go).
	decideSelfPlant(selfPlantServiceRun, cfg.Headless.ServiceName, scmProbe{}, scmActions{cfg: cfg})
	svcCfg = cfg
	table := []serviceTableEntry{
		{ServiceName: utf16(cfg.Headless.ServiceName), ServiceProc: syscall.NewCallback(serviceMain)},
		{ServiceName: nil, ServiceProc: 0},
	}
	r, _, callErr := procStartServiceCtrlDispatcherW.Call(uintptr(unsafe.Pointer(&table[0])))
	if r == 0 {
		fmt.Fprintf(os.Stderr,
			"service run: the service control dispatcher refused this process (%v). It must be started by the Service Control Manager (service start); for a foreground run use the 'headless' subcommand.\n", callErr)
		return 1
	}
	return 0
}

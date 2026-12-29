package main

// The SC plant protocol: explicit plant operations a caller
// passes as arguments, instead of the bare-run ladder deciding
// on its own (selfplant.go, userplant.go).
//
//   RelaynHost.exe --plant-silent
//       Plant the Host at its fixed home and start the
//       service. No window, no prompt, no foreground fallback:
//       exit 0 when the service is up at the fixed home,
//       exit 1 with the reason in the log otherwise.
//   RelaynHost.exe --plant-verify
//       Read-only report of the plant state. Exit 0 only when
//       the service is running at the fixed home.
//   RelaynHost.exe --plant-uninstall
//       Stop and delete the service, then remove the planted
//       files. Exit 0 when the service is gone.
//
// The caller this protocol is shaped for is a toolbox wrapper
// (the ScreenConnect tool) that already runs as SYSTEM on the
// machine: it points the tool at the exe, the exe is called
// with --plant-silent, and the plant spends the rights the
// wrapper's session already holds. An operator can also run
// any of the three by hand from an elevated prompt.
//
// Why a fixed home: a service is registered at a program path,
// and the path a bare run plants at is wherever that copy of
// the exe happened to sit, Downloads included. When that file
// was later deleted or replaced (a browser even renames the
// replacement, "RelaynHost (1).exe"), the registration pointed
// at a file that was gone and the service could not start,
// found live 2026-10-27. Planting through this protocol always
// copies the exe to one fixed home first,
// %ProgramData%\Relayn\Host\RelaynHost.exe, and registers the
// service there, so the registered path is stable for the life
// of the machine and no user folder can strand it.
//
// The fence, stated plainly: this protocol changes nothing
// about the machine's own protections. It makes no Defender or
// antivirus change of any kind, it does not touch download
// markings or zone data on any file, it installs no
// certificates and nothing into any trust store, and it never
// asks for elevation. It spends only the rights the launching
// process already has, and when those rights are not enough it
// says so in the log and exits 1.
//
// The decision logic is platform-neutral and driven through
// the plantProbe / plantActions seam, so it is unit-tested on
// Linux with fakes. The Windows implementation of the seam
// lives in plantops_windows.go; off Windows every operation
// reports that plant operations are Windows-only.

import (
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
)

// errServiceMarkedForDelete is the sentinel the Windows
// InstallAtFixed wraps when the install failed with Windows
// error 1072: a previous registration of the service is marked
// for deletion but has not finished going away (a handle is
// still open somewhere). The one recovery a plant can do by
// itself is to delete the registration and install once more.
var errServiceMarkedForDelete = errors.New("the service is marked for deletion")

// plantKind is one of the three plant operations.
type plantKind int

const (
	plantSilent plantKind = iota
	plantVerify
	plantUninstall
)

// plantArgKind maps an argv[1] spelling to its operation.
func plantArgKind(arg string) (plantKind, bool) {
	switch arg {
	case "--plant-silent", "plant-silent", "--service-install":
		return plantSilent, true
	case "--plant-verify", "plant-verify", "--harden-verify":
		return plantVerify, true
	case "--plant-uninstall", "plant-uninstall", "--harden-uninstall":
		return plantUninstall, true
	}
	return plantSilent, false
}

// plantProbe abstracts the platform facts the plant decisions
// need, so tests can fake them.
type plantProbe interface {
	// Privileged reports whether this process may install and
	// start services (SYSTEM, or an elevated administrator).
	Privileged() bool
	// IsFixedCopy reports whether this process IS the copy at
	// the fixed home.
	IsFixedCopy() bool
	// FixedPath is the fixed home of the planted exe.
	FixedPath() string
	// FixedSize reports the planted exe's size in bytes.
	FixedSize() (int64, error)
	// SelfSize reports this executable's size in bytes.
	SelfSize() (int64, error)
	// ServiceInstalled reports whether the Relayn service
	// exists on this machine.
	ServiceInstalled() (bool, error)
	// ServiceBinPath reports the service's registered program
	// path (the full registered launch line).
	ServiceBinPath() (string, error)
	// ServiceRunning reports whether the service is running.
	ServiceRunning() (bool, error)
	// ServiceStartType reports the service's start type
	// (SERVICE_AUTO_START = 2, SERVICE_DEMAND_START = 3).
	ServiceStartType() (uint32, error)
	// NewerThanPlanted reports whether this process's build
	// is newer than the binary the service is planted with
	// (the registered exe when the service is installed, the
	// fixed home otherwise), by the stamp-then-size rule
	// (buildstamp.go).
	NewerThanPlanted() (bool, error)
}

// plantActions abstracts the mutations the plant decisions may
// order. On Windows they go through the SCM seam in
// service_windows.go and anchor_windows.go, so a plant here
// writes exactly the registration the rest of the product
// writes, pinned DACL included.
type plantActions interface {
	// EnsureFixedDir creates the fixed home folder.
	EnsureFixedDir() error
	// CopyToFixed copies this executable, byte for byte, to
	// the fixed home. The account binding baked into the
	// executable as its config overlay rides along untouched,
	// so the planted service enrolls under the same admin as
	// the file that was delivered.
	CopyToFixed() error
	// InstallAtFixed registers the service at the fixed home
	// and starts it (installServiceAt).
	InstallAtFixed() error
	// DeleteServiceOnly deletes the service registration
	// without touching any file (the marked-for-delete
	// recovery).
	DeleteServiceOnly() error
	// RepairToFixed re-points an existing registration at the
	// fixed home, changing nothing else.
	RepairToFixed() error
	// EnsureAutoStart corrects the start type to Automatic.
	EnsureAutoStart() error
	// StartService starts the installed service.
	StartService() error
	// StopService stops the installed service and waits
	// until it has stopped: the update ordering, a running
	// service is down before its file is replaced.
	StopService() error
	// StopAndDeleteService stops the service (best effort)
	// and deletes its registration.
	StopAndDeleteService() error
	// RemoveFixedFiles removes the planted files from the
	// fixed home, as far as running state lets it.
	RemoveFixedFiles() error
	// RemoveRegisteredExe removes the file at the given
	// registered program path (used when it is not the fixed
	// home).
	RemoveRegisteredExe(path string) error
	// AdoptFrom adopts the machine identity and job record
	// from an earlier Host home (the old registered exe's
	// folder) into the fixed home, never overwriting state
	// the fixed home already holds (adoptHostStateDir), so a
	// re-pointed service keeps its enrollment instead of
	// enrolling as a new machine.
	AdoptFrom(dir string) error
}

// binPathExe extracts the executable path from a registered
// service launch line: the line is a quoted path followed by
// the subcommand (for example `"C:\...\RelaynHost.exe" service
// run`). An unquoted line is cut at its first space.
func plantBinPathExe(binPath string) string {
	s := strings.TrimSpace(binPath)
	if s == "" {
		return ""
	}
	if s[0] == '"' {
		if end := strings.Index(s[1:], `"`); end >= 0 {
			return s[1 : 1+end]
		}
		return strings.Trim(s, `"`)
	}
	if i := strings.Index(s, " "); i >= 0 {
		return s[:i]
	}
	return s
}

// atFixed reports whether a registered launch line points at
// the fixed home.
func atFixed(binPath, fixedPath string) bool {
	return strings.EqualFold(plantBinPathExe(binPath), fixedPath)
}

// binPathDir returns the folder of a registered exe path,
// splitting on either separator: a real registration is a
// Windows path and filepath would do on Windows, but the
// decisions are exercised on Linux with Windows-shaped paths.
func binPathDir(exe string) string {
	if i := strings.LastIndexAny(exe, `\/`); i >= 0 {
		return exe[:i]
	}
	return ""
}

// runPlantSilent performs the silent plant and returns the
// process exit code. It never falls back to a foreground run:
// a plant that cannot land is a logged failure, because the
// caller is a tool that reports the exit code, not a person
// watching a window.
//
// The copy is stamp-aware (buildstamp.go's rule). A running
// service holds its own image open, so when this launcher is
// a newer build than the planted one the service is stopped
// BEFORE the copy, and every failure after that stop puts
// the service back before the run reports its failure: an
// update must never leave the machine without its Host. When
// the standing plant is already running this build (or a
// newer one), the copy is skipped entirely and the final
// gate below simply verifies the plant that is there.
func runPlantSilent(probe plantProbe, actions plantActions) (code int) {
	if !probe.Privileged() {
		log.Printf("plant-silent: this process has no right to plant a service (planting needs SYSTEM or an elevated administrator); nothing was planted")
		return 1
	}
	if err := actions.EnsureFixedDir(); err != nil {
		log.Printf("plant-silent: creating the fixed home %s failed (%v); nothing was planted", probe.FixedPath(), err)
		return 1
	}
	stoppedForUpdate := false
	defer func() {
		if !stoppedForUpdate || code == 0 {
			return
		}
		if running, rerr := probe.ServiceRunning(); rerr == nil && running {
			return
		}
		if serr := actions.StartService(); serr != nil {
			log.Printf("plant-silent: starting the service again after the failed update failed too (%v); the planted service is auto-start and will run from the next boot", serr)
			return
		}
		log.Printf("plant-silent: the update did not land; the service that was stopped for it has been started again")
	}()
	installedNow, err := probe.ServiceInstalled()
	if err != nil {
		log.Printf("plant-silent: cannot tell whether the service is installed (%v); nothing more was done", err)
		return 1
	}
	skipCopy := false
	if installedNow && !probe.IsFixedCopy() {
		runningNow, rerr := probe.ServiceRunning()
		if rerr != nil {
			log.Printf("plant-silent: cannot tell whether the service is running (%v); nothing more was done", rerr)
			return 1
		}
		if runningNow {
			newer, nerr := probe.NewerThanPlanted()
			switch {
			case nerr != nil:
				log.Printf("plant-silent: cannot tell whether this build is newer than the planted one (%v); leaving the running plant untouched", nerr)
				skipCopy = true
			case newer:
				log.Printf("plant-silent: this build is newer than the one the service is running; stopping the service so its file can be replaced")
				if serr := actions.StopService(); serr != nil {
					log.Printf("plant-silent: stopping the service for the update failed (%v); nothing was planted", serr)
					return 1
				}
				stoppedForUpdate = true
			default:
				log.Printf("plant-silent: the service is already running this build (or a newer one); the standing plant is left in place")
				skipCopy = true
			}
		}
	}
	if !probe.IsFixedCopy() && !skipCopy {
		if !copyToFixedVerified(probe, actions) {
			return 1
		}
	}
	installed, err := probe.ServiceInstalled()
	if err != nil {
		log.Printf("plant-silent: cannot tell whether the service is installed (%v); nothing more was done", err)
		return 1
	}
	if !installed {
		err := actions.InstallAtFixed()
		if err != nil && errors.Is(err, errServiceMarkedForDelete) {
			// A previous registration is marked for deletion
			// and has not finished going away: delete it and
			// install once more.
			log.Printf("plant-silent: the old service registration is marked for deletion; deleting it and installing again")
			if derr := actions.DeleteServiceOnly(); derr != nil {
				log.Printf("plant-silent: deleting the marked registration failed (%v); nothing was planted", derr)
				return 1
			}
			err = actions.InstallAtFixed()
		}
		if err != nil {
			log.Printf("plant-silent: installing the service at the fixed home failed (%v); nothing was planted", err)
			return 1
		}
		log.Printf("plant-silent: service installed at the fixed home %s and started", probe.FixedPath())
	}
	binPath, err := probe.ServiceBinPath()
	if err != nil {
		log.Printf("plant-silent: cannot read the service's registered path (%v)", err)
		return 1
	}
	// A foreign registration names the machine's earlier home:
	// the folder its exe sits in is where its identity lives.
	// Remember it before the repair below re-points the
	// registration, so the state can be adopted into the fixed
	// home before the service starts there.
	oldHome := ""
	if !atFixed(binPath, probe.FixedPath()) {
		oldHome = binPathDir(plantBinPathExe(binPath))
		if err := actions.RepairToFixed(); err != nil {
			log.Printf("plant-silent: the service is registered at %s, and re-pointing it at the fixed home failed (%v)", plantBinPathExe(binPath), err)
			return 1
		}
		log.Printf("plant-silent: the service was registered at %s; re-pointed it at the fixed home %s", plantBinPathExe(binPath), probe.FixedPath())
	}
	if st, err := probe.ServiceStartType(); err != nil {
		log.Printf("plant-silent: cannot read the service's start type (%v); leaving it as it is", err)
	} else if st != serviceAutoStartType {
		if err := actions.EnsureAutoStart(); err != nil {
			log.Printf("plant-silent: correcting the start type to automatic failed (%v); the plant stands, but the service would not come back after a reboot until this is fixed", err)
		} else {
			log.Printf("plant-silent: the service did not start automatically (start type %d); corrected it to automatic", st)
		}
	}
	if oldHome != "" {
		// The same adoption the bare-run migration performs
		// (adoptHostStateDir): the moved plant keeps the
		// machine's enrollment, adopted before its first
		// start at the fixed home.
		if err := actions.AdoptFrom(oldHome); err != nil {
			log.Printf("plant-silent: adopting the machine state from %s into the fixed home failed (%v); the service was not started at the fixed home", oldHome, err)
			return 1
		}
	}
	running, err := probe.ServiceRunning()
	if err != nil {
		log.Printf("plant-silent: cannot tell whether the service is running (%v)", err)
		return 1
	}
	if !running {
		if err := actions.StartService(); err != nil {
			log.Printf("plant-silent: starting the service failed (%v)", err)
			return 1
		}
	}
	// The final gate: the plant counts only when the service
	// is running AND registered at the fixed home, re-read
	// after every repair above.
	running, err = probe.ServiceRunning()
	if err != nil {
		log.Printf("plant-silent: cannot confirm the service is running (%v)", err)
		return 1
	}
	binPath, err = probe.ServiceBinPath()
	if err != nil {
		log.Printf("plant-silent: cannot confirm the service's registered path (%v)", err)
		return 1
	}
	if !running || !atFixed(binPath, probe.FixedPath()) {
		log.Printf("plant-silent: the plant did not settle (running %v, registered at %s); the fixed home is %s", running, plantBinPathExe(binPath), probe.FixedPath())
		return 1
	}
	log.Printf("plant-silent: done. The Relayn service is running at the fixed home %s", probe.FixedPath())
	return 0
}

// copyToFixedVerified copies this executable to the fixed home
// and confirms the copy by size, with one retry: a copy that
// lands short (an interrupted write, a scanner holding the
// file) is copied once more before the plant gives up.
func copyToFixedVerified(probe plantProbe, actions plantActions) bool {
	for attempt := 1; attempt <= 2; attempt++ {
		if err := actions.CopyToFixed(); err != nil {
			log.Printf("plant-silent: copying the Host to the fixed home failed (%v); nothing was planted", err)
			return false
		}
		fixed, ferr := probe.FixedSize()
		self, serr := probe.SelfSize()
		if ferr == nil && serr == nil && fixed == self {
			return true
		}
		if attempt == 1 {
			log.Printf("plant-silent: the copy at the fixed home does not match this executable yet (fixed %d bytes, this file %d bytes); copying once more", fixed, self)
		}
	}
	log.Printf("plant-silent: the copy at the fixed home still does not match this executable after two copies; nothing was planted")
	return false
}

// runPlantVerify reports the plant state, read-only, and
// returns 0 only when the service is running at the fixed
// home. It touches no actions at all.
func runPlantVerify(probe plantProbe, out io.Writer) int {
	yesNo := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	fmt.Fprintf(out, "privileged: %s\n", yesNo(probe.Privileged()))
	if size, err := probe.FixedSize(); err == nil {
		fmt.Fprintf(out, "fixed home: %s present (%d bytes)\n", probe.FixedPath(), size)
	} else {
		fmt.Fprintf(out, "fixed home: %s missing\n", probe.FixedPath())
	}
	installed, err := probe.ServiceInstalled()
	if err != nil {
		fmt.Fprintf(out, "service: state could not be read (%v)\n", err)
		return 1
	}
	if !installed {
		fmt.Fprintf(out, "service: not installed\n")
		fmt.Fprintf(out, "registered path: n/a\n")
		fmt.Fprintf(out, "running: no\n")
		fmt.Fprintf(out, "start type: n/a\n")
		return 1
	}
	fmt.Fprintf(out, "service: installed\n")
	binPath, berr := probe.ServiceBinPath()
	if berr == nil {
		fmt.Fprintf(out, "registered path: %s\n", plantBinPathExe(binPath))
	} else {
		fmt.Fprintf(out, "registered path: could not be read (%v)\n", berr)
	}
	running, rerr := probe.ServiceRunning()
	if rerr == nil {
		fmt.Fprintf(out, "running: %s\n", yesNo(running))
	} else {
		fmt.Fprintf(out, "running: could not be read (%v)\n", rerr)
	}
	if st, serr := probe.ServiceStartType(); serr == nil {
		switch st {
		case serviceAutoStartType:
			fmt.Fprintf(out, "start type: automatic\n")
		case 3:
			fmt.Fprintf(out, "start type: manual\n")
		default:
			fmt.Fprintf(out, "start type: other (%d)\n", st)
		}
	} else {
		fmt.Fprintf(out, "start type: could not be read (%v)\n", serr)
	}
	if berr != nil || rerr != nil || !running || !atFixed(binPath, probe.FixedPath()) {
		return 1
	}
	return 0
}

// runPlantUninstall removes the plant: stop and delete the
// service, then remove the planted files. It returns 0 when
// the service is gone (or never existed), even if a planted
// file could not be removed; it returns 1 only when the
// service itself could not be deleted or its state could not
// be read.
func runPlantUninstall(probe plantProbe, actions plantActions) int {
	installed, err := probe.ServiceInstalled()
	if err != nil {
		log.Printf("plant-uninstall: cannot tell whether the service is installed (%v); nothing was removed", err)
		return 1
	}
	registered := ""
	if installed {
		if binPath, err := probe.ServiceBinPath(); err == nil {
			registered = plantBinPathExe(binPath)
		}
		if err := actions.StopAndDeleteService(); err != nil {
			log.Printf("plant-uninstall: deleting the service failed (%v); the plant is still in place", err)
			return 1
		}
		log.Printf("plant-uninstall: service stopped and deleted")
	} else {
		log.Printf("plant-uninstall: no service is installed; removing any planted files")
	}
	if registered != "" && !strings.EqualFold(registered, probe.FixedPath()) {
		if err := actions.RemoveRegisteredExe(registered); err != nil {
			log.Printf("plant-uninstall: removing the registered program file %s failed (%v); it does no work without the service", registered, err)
		} else {
			log.Printf("plant-uninstall: removed the registered program file %s", registered)
		}
	}
	if err := actions.RemoveFixedFiles(); err != nil {
		log.Printf("plant-uninstall: removing the planted files at the fixed home did not fully finish (%v); leftovers do no work without the service", err)
	} else {
		log.Printf("plant-uninstall: planted files removed from %s", probe.FixedPath())
	}
	log.Printf("plant-uninstall: done")
	return 0
}

// runPlantSubcommand dispatches a plant argument (args[0] is
// the plant argument itself) and returns the process exit
// code. Config loads the same way the headless subcommands
// load it; the log aims at the fixed home's plant.log on
// Windows (platformPlantLog), falling back to the ordinary log
// when that file cannot be opened.
func runPlantSubcommand(args []string) int {
	kind, ok := plantArgKind(args[0])
	if !ok {
		return 2
	}
	cfg := loadHeadlessConfig(args[1:])
	if f := platformPlantLog(); f != nil {
		defer f.Close()
	}
	if cfg.Role != "host" {
		log.Printf("plant: these operations belong to the Host build; this build's role is %q, so nothing was done", cfg.Role)
		return 1
	}
	return platformRunPlant(kind, cfg)
}

package main

// Self-plant: a BARE run of a host-role build on Windows (no
// subcommand, no arguments) plants the Relayn service itself
// and exits, so the owner can plant RelaynHost on a machine
// exactly the way he plants the Mover through the ScreenConnect
// toolbox: upload the exe, Run Tool, done. A Run Tool click
// passes no arguments, so there is no "service install" step for
// him to type.
//
// The bare run decides, in order:
//
//   service installed, but registered at a path that is NOT
//   the fixed home (%ProgramData%\Relayn\Host), and this
//   process is privileged
//       migrate the plant to the fixed home instead of
//   starting or deferring to the foreign registration: stop
//   the service if it runs, plant at the fixed home through
//   the plant protocol's machinery, adopt the machine
//   identity from the old exe's folder into the fixed home
//   (never overwriting an identity the fixed home already
//   holds, so the machine keeps its enrollment), and start
//   the service there; exit 0 only once it is confirmed
//   running at the fixed path. The registration this case
//   repairs is the stranding the owner lived through: an
//   early plant registered the service at a Downloads file,
//   the flat footprint then made that folder the Host's
//   home, and its identity, job record and logs sat in
//   Downloads in plain sight, against the one-home rule.
//   Any step failing logs the plain reason and falls back
//   to the ordinary installed-service ladder below, which
//   is today's behaviour.
//   service already installed and running
//       log that plainly, exit 0. Nothing to plant. One
//   exception: when this copy is a NEWER build than the
//   planted binary (buildstamp.go's rule), the plant updates
//   in place instead: stop the service, replace the binary
//   through the plant machinery, start it, and exit as
//   updated only once the service is confirmed running at
//   the fixed home. Before the stamp comparison existed, a
//   running plant was forever: the owner ran the new Host
//   and the old build kept heartbeating under the same
//   identity, found live 2026-10-31.
//   service installed but stopped
//       start it, log, exit 0. No reinstall. A newer copy
//   first replaces the planted binary through the same
//   machinery, so the service never comes up on the old
//   build for one last run. One exception: if
//   the start fails because the registered program file is
//   MISSING (the owner replaced or deleted the old exe, and a
//   browser download may even have renamed the new copy), the
//   registration is repaired to point at THIS copy and the
//   start retried: a foreground fallback would strand the
//   machine on an open console window for a problem the run
//   can fix itself.
//   either installed case: the service's START TYPE is checked
//   and, when it is not Automatic and this process has the
//   rights, corrected to Automatic through the same seam. A
//   service left at Manual (an older plant did exactly that,
//   found live 2026-10-27 in the owner's Services list) would
//   silently break the rescue promise at the next reboot: the
//   machine restarts, the guard does not, and nobody knows
//   until a door is opened to silence. The correction is best
//   effort and never changes the outcome: the run's real work
//   is the plant/start, the repair rides along and is logged.
//   service not installed, process privileged (SYSTEM or an
//   elevated administrator)
//       run the exact "service install" path (including the
//       restrictive DACL pin), start the service, log, exit 0.
//   service not installed, process NOT privileged
//       log the plain reason and fall back to the foreground
//       headless loop: an ordinary double-click still does
//       something honest and diagnosable instead of failing
//       silently or pretending to have planted.
//   any probe or action error
//       log it plainly and fall back to the foreground loop, for
//       the same reason: never fail silently, never pretend.
//
// The decision logic is platform-neutral and driven through the
// selfPlantProbe / selfPlantActions seam, so it is unit-tested
// on Linux with fakes. The Windows SCM implementation of the
// seam lives in service_windows.go (platformSelfPlant); off
// Windows platformSelfPlant reports "not handled" and the bare
// host run keeps its previous behaviour exactly.
//
// The SCM path ("service run") can never reach this logic as a
// bare run, and the context parameter makes that guard explicit
// rather than implicit: decideSelfPlant answers selfPlantSkip
// for the service-run context BEFORE touching the probe, and
// platformRunService calls it on that path so the guard is
// exercised, and logged, on every service start.

import (
	"errors"
	"log"
)

// errStartBinaryMissing is the sentinel an actions.Start
// implementation wraps when the start failed because the
// service's REGISTERED program file is not there (Windows
// ERROR_FILE_NOT_FOUND / ERROR_PATH_NOT_FOUND out of
// StartService). It is the one start failure a bare run can
// repair by itself: the owner replaced the exe (or deleted the
// old copy), the browser named the new download
// "RelaynHost (1).exe", and the registration still points at
// the file that is gone. The decision repairs the registration
// to point at the CURRENT exe and retries the start, instead
// of abandoning the machine to a foreground window.
var errStartBinaryMissing = errors.New("the service's registered program file is missing")

// selfPlantContext says how this process was launched, so the
// self-plant decision can refuse to act inside a service run.
type selfPlantContext int

const (
	// selfPlantBareRun: a human (or a toolbox Run Tool click)
	// launched the exe with no subcommand.
	selfPlantBareRun selfPlantContext = iota
	// selfPlantServiceRun: the SCM launched the exe as
	// "service run". Planting from here would be recursive
	// nonsense: the service is planted by definition.
	selfPlantServiceRun
)

// selfPlantOutcome is what decideSelfPlant settled on.
type selfPlantOutcome int

const (
	// selfPlantSkip: not applicable in this context; the
	// caller proceeds with whatever it was already doing.
	selfPlantSkip selfPlantOutcome = iota
	// selfPlantForeground: do not exit; the caller runs the
	// headless loop in the foreground.
	selfPlantForeground
	// selfPlantPlanted: installed and started just now; the
	// caller exits 0 and the service does the work.
	selfPlantPlanted
	// selfPlantStarted: was installed but stopped; started
	// just now; the caller exits 0.
	selfPlantStarted
	// selfPlantAlreadyRunning: installed and running; nothing
	// was done; the caller exits 0.
	selfPlantAlreadyRunning
	// selfPlantMigrated: was installed at a foreign path; the
	// plant moved to the fixed home and the service runs
	// there now; the caller exits 0.
	selfPlantMigrated
	// selfPlantUpdated: was installed at the fixed home and
	// running an older build; the plant was updated in place
	// to this build and the service runs it there now; the
	// caller exits 0.
	selfPlantUpdated
)

// selfPlantProbe abstracts the platform facts the decision
// needs, so tests can fake them.
type selfPlantProbe interface {
	// Installed reports whether the named service exists.
	Installed(name string) (bool, error)
	// Running reports whether the named (installed) service
	// is currently running.
	Running(name string) (bool, error)
	// StartType reports the named service's start type
	// (SERVICE_AUTO_START = 2, SERVICE_DEMAND_START = 3).
	StartType(name string) (uint32, error)
	// BinPath reports the named service's registered launch
	// line, so the decision can tell a registration at the
	// fixed home from one stranded in a user folder.
	BinPath(name string) (string, error)
	// FixedPath is the fixed home the service belongs at
	// (%ProgramData%\Relayn\Host\RelaynHost.exe). It is a
	// plain fact about the platform, not a query, and it is
	// empty when the platform names no fixed home.
	FixedPath() string
	// Privileged reports whether this process may install and
	// start services (SYSTEM, or an elevated administrator).
	Privileged() bool
	// NewerThanPlanted reports whether this process's build
	// is newer than the binary planted at the fixed home, by
	// the stamp-then-size rule (buildstamp.go). It is the
	// update question, so the platform answer folds in the
	// rights an update spends: a process that could not stop,
	// replace and start the service answers no, because the
	// decision could not act on a yes.
	NewerThanPlanted() (bool, error)
}

// selfPlantActions abstracts the mutations the decision may
// order. On Windows both go through platformServiceControl, so
// Install is byte-for-byte the "service install" subcommand,
// including the DACL pin and its logging.
type selfPlantActions interface {
	Install() error
	Start() error
	// SetAutoStart corrects the installed service's start
	// type to Automatic (SERVICE_AUTO_START).
	SetAutoStart() error
	// RepairBinPath re-points the installed service's
	// registration at the CURRENT executable (the same launch
	// line Install writes), changing nothing else: the DACL
	// pin lives in the service's security descriptor, which a
	// binary-path change does not touch, and the start type
	// is left exactly as the correction above settled it.
	RepairBinPath() error
	// Stop stops the installed service and waits until it
	// has stopped: a plant cannot move while the foreign
	// registration's copy still runs.
	Stop() error
	// PlantAtFixed plants this executable at the fixed home
	// and points the installed registration at it, through
	// the SC plant protocol's machinery (verified copy,
	// registration repair, automatic start type, the pinned
	// DACL the install path writes), without starting the
	// service.
	PlantAtFixed() error
	// AdoptFrom adopts the machine identity and job record
	// from an earlier Host home (the old registered exe's
	// folder) into the fixed home, never overwriting state
	// the fixed home already holds (adoptHostStateDir).
	AdoptFrom(dir string) error
}

// serviceAutoStartType is SERVICE_AUTO_START: the service
// starts by itself at boot, which is the only start type the
// rescue promise can stand on.
const serviceAutoStartType uint32 = 2

// correctStartType repairs a planted service whose start type
// is not Automatic. It runs on every bare run that finds the
// service installed, whoever planted it and whenever: fresh
// installs through platformServiceControl already request
// Automatic, so a Manual registration is always a leftover
// from an older plant or a manual change, and left alone it
// outlives every fix shipped afterwards. Best effort and
// logged either way; it never changes the caller's outcome.
func correctStartType(name string, probe selfPlantProbe, actions selfPlantActions) {
	st, err := probe.StartType(name)
	if err != nil {
		log.Printf("self-plant: cannot read the start type of service %s (%v); leaving it as it is", name, err)
		return
	}
	if st == serviceAutoStartType {
		return
	}
	if !probe.Privileged() {
		log.Printf("self-plant: service %s does not start automatically (start type %d), so the guard would not come back after a reboot; this process cannot correct it (correcting needs SYSTEM or an elevated administrator). Run the Host as administrator once to fix it", name, st)
		return
	}
	if err := actions.SetAutoStart(); err != nil {
		log.Printf("self-plant: correcting the start type of service %s to automatic failed (%v); the guard would not come back after a reboot until this is fixed", name, err)
		return
	}
	log.Printf("self-plant: service %s did not start automatically (start type %d); corrected it to automatic, so the guard comes back on its own after a reboot", name, st)
}

// migrateForeignPlant moves an installed service whose
// registration points anywhere but the fixed home to the
// fixed home. It reports settled false when the case does not
// apply (no fixed home named, the registration already at the
// fixed home, or this process may not move a plant) and when
// a step fails, in both cases after logging the plain reason:
// the caller then runs the ordinary installed-service ladder,
// which is today's behaviour. A start that fails after the
// plant has moved is settled as a foreground fallback: the
// plant stands at the fixed home and is auto-start, and the
// foreground loop keeps the machine reporting meanwhile.
func migrateForeignPlant(name string, probe selfPlantProbe, actions selfPlantActions) (selfPlantOutcome, bool) {
	fixed := probe.FixedPath()
	if fixed == "" {
		return selfPlantSkip, false
	}
	binPath, err := probe.BinPath(name)
	if err != nil {
		log.Printf("self-plant: cannot read the registered path of service %s (%v); leaving the plant as it is", name, err)
		return selfPlantSkip, false
	}
	if atFixed(binPath, fixed) {
		return selfPlantSkip, false
	}
	oldExe := plantBinPathExe(binPath)
	if !probe.Privileged() {
		log.Printf("self-plant: service %s is registered at %s, not at the fixed home %s, and this process has no right to move it (moving a plant needs SYSTEM or an elevated administrator); leaving the plant as it is", name, oldExe, fixed)
		return selfPlantSkip, false
	}
	oldHome := binPathDir(oldExe)
	log.Printf("self-plant: service %s is registered at %s; moving its plant to the fixed home %s", name, oldExe, fixed)
	running, err := probe.Running(name)
	if err != nil {
		log.Printf("self-plant: cannot tell whether service %s is running (%v); leaving the plant as it is", name, err)
		return selfPlantSkip, false
	}
	if running {
		if err := actions.Stop(); err != nil {
			log.Printf("self-plant: stopping service %s before moving its plant failed (%v); leaving the plant as it is", name, err)
			return selfPlantSkip, false
		}
	}
	if err := actions.PlantAtFixed(); err != nil {
		log.Printf("self-plant: planting at the fixed home %s failed (%v); leaving the plant as it was", fixed, err)
		return selfPlantSkip, false
	}
	if err := actions.AdoptFrom(oldHome); err != nil {
		log.Printf("self-plant: adopting the machine state from %s into the fixed home failed (%v); leaving the start of the moved plant to the ordinary ladder", oldHome, err)
		return selfPlantSkip, false
	}
	if err := actions.Start(); err != nil {
		log.Printf("self-plant: the plant moved to the fixed home %s, but starting service %s failed (%v); running the engine in the foreground instead (the planted service is auto-start and will run from the next boot)", fixed, name, err)
		return selfPlantForeground, true
	}
	// The plant counts only when the service is confirmed
	// running at the fixed path, the same gate the plant
	// protocol's verify applies.
	binPath, err = probe.BinPath(name)
	if err != nil {
		log.Printf("self-plant: the plant moved to the fixed home, but its registered path cannot be confirmed (%v); running the engine in the foreground instead", err)
		return selfPlantForeground, true
	}
	running, err = probe.Running(name)
	if err != nil {
		log.Printf("self-plant: the plant moved to the fixed home, but whether service %s runs cannot be confirmed (%v); running the engine in the foreground instead", name, err)
		return selfPlantForeground, true
	}
	if !running || !atFixed(binPath, fixed) {
		log.Printf("self-plant: the plant moved, but the service did not settle at the fixed home (running %v, registered at %s); running the engine in the foreground instead", running, plantBinPathExe(binPath))
		return selfPlantForeground, true
	}
	log.Printf("self-plant: service %s now runs at the fixed home %s, with the machine state from %s adopted into it. This copy now exits; the service does the work", name, fixed, oldHome)
	return selfPlantMigrated, true
}

// updateRunningPlant replaces the binary of a RUNNING
// fixed-home plant with this newer build, in place: stop,
// replace through the same verified-copy machinery the plant
// protocol uses, start, and confirm the service settled
// running at the fixed home before claiming the update (the
// same gate the migration applies). A step that fails before
// the replacement lands leaves the old build doing the work:
// a stop failure changes nothing, and a replacement failure
// starts the old binary again, because a failed update must
// never leave the machine without its Host. A start failure
// after the replacement, or a plant that will not confirm,
// is the foreground fallback, the migration's shape: the
// plant stands updated and auto-start, and the foreground
// loop keeps the machine reporting meanwhile.
func updateRunningPlant(name string, probe selfPlantProbe, actions selfPlantActions) selfPlantOutcome {
	log.Printf("self-plant: this build is newer than the one service %s is running; updating its plant at the fixed home in place", name)
	if err := actions.Stop(); err != nil {
		log.Printf("self-plant: stopping service %s for the update failed (%v); the build that is running keeps the work", name, err)
		return selfPlantAlreadyRunning
	}
	if err := actions.PlantAtFixed(); err != nil {
		log.Printf("self-plant: replacing the planted binary for the update failed (%v); starting the build that was there again", err)
		if serr := actions.Start(); serr != nil {
			log.Printf("self-plant: starting service %s again after the failed update failed too (%v); running the engine in the foreground instead (the planted service is auto-start and will run from the next boot)", name, serr)
			return selfPlantForeground
		}
		log.Printf("self-plant: the update did not land; service %s runs the build that was there. This copy now exits; the service does the work", name)
		return selfPlantAlreadyRunning
	}
	if err := actions.Start(); err != nil {
		log.Printf("self-plant: the plant was updated at the fixed home %s, but starting service %s failed (%v); running the engine in the foreground instead (the planted service is auto-start and will run from the next boot)", probe.FixedPath(), name, err)
		return selfPlantForeground
	}
	binPath, err := probe.BinPath(name)
	if err != nil {
		log.Printf("self-plant: the plant was updated, but its registered path cannot be confirmed (%v); running the engine in the foreground instead", err)
		return selfPlantForeground
	}
	running, err := probe.Running(name)
	if err != nil {
		log.Printf("self-plant: the plant was updated, but whether service %s runs cannot be confirmed (%v); running the engine in the foreground instead", name, err)
		return selfPlantForeground
	}
	if !running || !atFixed(binPath, probe.FixedPath()) {
		log.Printf("self-plant: the plant was updated, but the service did not settle at the fixed home (running %v, registered at %s); running the engine in the foreground instead", running, plantBinPathExe(binPath))
		return selfPlantForeground
	}
	log.Printf("self-plant: service %s now runs this newer build at the fixed home %s. This copy now exits; the service does the work", name, probe.FixedPath())
	return selfPlantUpdated
}

// decideSelfPlant makes, logs and returns the bare-run decision.
// It performs actions through the seam only in the bare-run
// context; in the service-run context it touches nothing.
func decideSelfPlant(ctx selfPlantContext, name string, probe selfPlantProbe, actions selfPlantActions) selfPlantOutcome {
	if ctx == selfPlantServiceRun {
		log.Printf("self-plant: skipped (this process was started by the Service Control Manager; the service is already planted)")
		return selfPlantSkip
	}
	installed, err := probe.Installed(name)
	if err != nil {
		log.Printf("self-plant: cannot tell whether service %s is installed (%v); running the engine in the foreground instead", name, err)
		return selfPlantForeground
	}
	if installed {
		// The migration case comes before the ordinary
		// ladder: a foreign registration is moved home, not
		// started in place and not deferred to.
		if outcome, settled := migrateForeignPlant(name, probe, actions); settled {
			return outcome
		}
		correctStartType(name, probe, actions)
		running, err := probe.Running(name)
		if err != nil {
			log.Printf("self-plant: cannot tell whether service %s is running (%v); running the engine in the foreground instead", name, err)
			return selfPlantForeground
		}
		if running {
			newer, nerr := probe.NewerThanPlanted()
			if nerr != nil {
				log.Printf("self-plant: cannot tell whether this build is newer than the one service %s is running (%v); leaving the running service to its work", name, nerr)
				return selfPlantAlreadyRunning
			}
			if !newer {
				log.Printf("self-plant: service %s is already installed and running; nothing to plant, the service does the work", name)
				return selfPlantAlreadyRunning
			}
			return updateRunningPlant(name, probe, actions)
		}
		// A stopped plant starts on whatever binary the fixed
		// home holds. When this run carries a newer build, the
		// binary is replaced BEFORE the start, so the service
		// never comes up on the old build for one last run. A
		// replacement that fails does not block the start: the
		// plant that is there is still the machine's guard.
		if newer, nerr := probe.NewerThanPlanted(); nerr != nil {
			log.Printf("self-plant: cannot tell whether this build is newer than the planted one (%v); starting service %s on the binary that is there", nerr, name)
		} else if newer {
			if err := actions.PlantAtFixed(); err != nil {
				log.Printf("self-plant: replacing the planted binary with this newer build failed (%v); starting service %s on the binary that is there", err, name)
			} else {
				log.Printf("self-plant: this build is newer than the planted one; the planted binary was replaced with this copy, and service %s starts on it", name)
			}
		}
		if err := actions.Start(); err != nil {
			if errors.Is(err, errStartBinaryMissing) {
				// The registration points at a program file
				// that is not there: the owner replaced or
				// deleted the old exe (a browser download even
				// renames the new copy). Falling back to the
				// foreground would strand the machine on an
				// open console window; repair the registration
				// to THIS copy and start it again instead.
				log.Printf("self-plant: service %s is installed but its registered program file is missing, so it cannot start; repairing the registration to point at this copy and starting it again", name)
				if rerr := actions.RepairBinPath(); rerr != nil {
					log.Printf("self-plant: repairing the registration of service %s failed (%v); running the engine in the foreground instead", name, rerr)
					return selfPlantForeground
				}
				if err2 := actions.Start(); err2 != nil {
					log.Printf("self-plant: service %s registration repaired, but starting it still failed (%v); running the engine in the foreground instead", name, err2)
					return selfPlantForeground
				}
				log.Printf("self-plant: service %s registration repaired to this copy and started. This copy now exits; the service does the work", name)
				return selfPlantStarted
			}
			log.Printf("self-plant: service %s is installed but stopped, and starting it failed (%v); running the engine in the foreground instead", name, err)
			return selfPlantForeground
		}
		log.Printf("self-plant: service %s was installed but stopped; started it. This copy now exits; the service does the work", name)
		return selfPlantStarted
	}
	if !probe.Privileged() {
		log.Printf("self-plant: service %s is not installed and this process has no right to install it (planting needs SYSTEM or an elevated administrator); running the engine in the foreground instead", name)
		return selfPlantForeground
	}
	if err := actions.Install(); err != nil {
		log.Printf("self-plant: installing service %s failed (%v); running the engine in the foreground instead", name, err)
		return selfPlantForeground
	}
	if err := actions.Start(); err != nil {
		log.Printf("self-plant: service %s is planted but starting it failed (%v); running the engine in the foreground instead (the planted service is auto-start and will run from the next boot)", name, err)
		return selfPlantForeground
	}
	log.Printf("self-plant: planted the Relayn service (%s) and started it; this copy now exits, the service does the work", name)
	return selfPlantPlanted
}

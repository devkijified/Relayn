package main

// Dump a Host: the Host side of the retire deed.
//
// When an admin dumps a machine, the server stamps its record
// retired and every machine-channel call from it answers 403
// MACHINE_RETIRED from then on. The engine's half of the deed
// is the stand-down: on that one answer, and on no other, the
// Host removes itself and stops: it logs the verdict in plain
// words, unplants itself by plant kind (the service
// registration goes and the flat Host home is emptied; the
// per-user plant's logon value and files go; a foreground guard
// just wipes its identity files), and exits.
//
// The line that must never blur: stand-down fires ONLY on
// MACHINE_RETIRED. A licence refusal (LICENSE_REVOKED) is
// account-level and reversible, and a plain failure is just a
// failure; neither may ever unplant a machine. isMachineRetired
// is the single decision point, and the tests pin its edges.

import (
	"errors"
	"log"
	"path/filepath"
	"strings"
	"sync"
)

// isMachineRetired reports whether err is the server's retire
// verdict for THIS machine: a 403 whose body carries the
// MACHINE_RETIRED code. Anything else, including a 403 with a
// LICENSE_REVOKED body, is not a stand-down order.
func isMachineRetired(err error) bool {
	var he *hlHTTPError
	if !errors.As(err, &he) {
		return false
	}
	return he.Status == 403 && strings.Contains(he.Body, "MACHINE_RETIRED")
}

// standDownActions are the platform deeds a stand-down may
// order, behind a seam so the decision logic is unit-testable
// off Windows. The Windows implementations live in
// standdown_windows.go; elsewhere every plant verb reports
// not-applicable and only the foreground wipe applies.
type standDownActions interface {
	// DeleteServiceRegistration removes the service
	// registration (the service plant's unplant).
	DeleteServiceRegistration() error
	// RemoveUserPlant removes the per-user plant: the logon
	// value and the planted files.
	RemoveUserPlant() error
	// SpawnCleaner starts the detached finisher that removes
	// the named files and folders once this process is gone
	// (the running exe and the held-open log cannot be removed
	// from inside).
	SpawnCleaner(files []string, dirs []string) error
}

// standDownOnce and standDownDone make the stand-down fire
// exactly once per process and let tests observe it.
type standDownState struct {
	once sync.Once
	done bool
}

// maybeStandDown is the one call every machine-channel failure
// path makes: it stands the Host down when (and only when) the
// failure is the retire verdict. source names the call that
// heard the verdict, for the log line.
func (r *hlRunner) maybeStandDown(err error, source string) bool {
	if err == nil || !isMachineRetired(err) {
		return false
	}
	sd := r.standDownState()
	sd.once.Do(func() {
		sd.done = true
		r.performStandDown(source)
	})
	return true
}

// standDownState lazily creates the runner's stand-down state
// (the runner struct is also built literally in tests).
func (r *hlRunner) standDownState() *standDownState {
	if r.standDown == nil {
		r.standDown = &standDownState{}
	}
	return r.standDown
}

// standDownFired reports whether the stand-down already ran
// (tests and the run loop's exit path).
func (r *hlRunner) standDownFired() bool {
	return r.standDown != nil && r.standDown.done
}

// performStandDown carries the deed out for this runner's plant
// kind, then asks the loop to stop. Every step is best-effort
// and logged: a step that fails must not leave the Host serving
// a dumped identity, so the loop stops regardless.
func (r *hlRunner) performStandDown(source string) {
	log.Printf("headless: this machine was removed by its admin (the %s was answered MACHINE_RETIRED). "+
		"This Host is standing down: it will remove itself from this computer and stop.", source)
	actions := r.standDownActions()
	stateDir := r.stateDir()
	switch r.runMode {
	case "service":
		if err := actions.DeleteServiceRegistration(); err != nil {
			log.Printf("headless: stand-down: deleting the service registration failed: %v (continuing)", err)
		}
		// The flat Host home: the exe, the identity and job
		// records and the logs. The exe and the live log are
		// locked while this process runs, so the detached
		// cleaner finishes the list after the process exits.
		files := standDownHomeFiles(stateDir)
		if err := actions.SpawnCleaner(files, []string{stateDir}); err != nil {
			log.Printf("headless: stand-down: the cleanup finisher could not be started: %v (continuing)", err)
		}
	case "user":
		if err := actions.RemoveUserPlant(); err != nil {
			log.Printf("headless: stand-down: removing the per-user plant failed: %v (continuing)", err)
		}
		if dir, derr := userPlantDirForClean(); derr == nil && dir != "" {
			if err := actions.SpawnCleaner(nil, []string{dir}); err != nil {
				log.Printf("headless: stand-down: the cleanup finisher could not be started: %v (continuing)", err)
			}
		}
	default:
		// Foreground guard with no plant: wipe the identity
		// files from the state dir and stop. The exe is the
		// operator's own copy and stays.
		for _, name := range []string{"machine.json", "job.json"} {
			_ = removeFileQuiet(filepath.Join(stateDir, name))
		}
	}
	log.Printf("headless: stand-down complete; this Host stops now.")
	if r.stopFn != nil {
		r.stopFn()
	}
}

// standDownHomeFiles is the flat Host home's own file list, the
// contents the retirement removes (anchor state under its own
// subfolder is not part of the flat home list).
func standDownHomeFiles(stateDir string) []string {
	exe, _ := executablePath()
	out := []string{}
	if exe != "" {
		out = append(out, exe)
	}
	for _, name := range []string{"machine.json", "job.json", "host.log", "plant.log"} {
		out = append(out, filepath.Join(stateDir, name))
	}
	return out
}

// standDownActions resolves the runner's platform actions: the
// test seam when one is installed, else the platform build's.
func (r *hlRunner) standDownActions() standDownActions {
	if r.standDownActs != nil {
		return r.standDownActs
	}
	return platformStandDownActions(r.a.cfg)
}

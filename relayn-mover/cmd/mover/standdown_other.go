//go:build !windows

package main

// Stand-down platform deeds off Windows. No service plant and
// no per-user plant exist on this platform (the headless guard
// runs in the foreground), so the plant verbs report
// not-applicable and the decision logic in standdown.go falls
// back to the foreground wipe. The detached cleaner is real: it
// is this same exe re-run with the standdown-clean subcommand,
// so the file-removal half of the deed works everywhere.

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"relayn-mover/internal/config"
)

type standDownOther struct{}

func platformStandDownActions(cfg config.Config) standDownActions {
	return standDownOther{}
}

func (standDownOther) DeleteServiceRegistration() error {
	return fmt.Errorf("no service plant exists on this platform")
}

func (standDownOther) RemoveUserPlant() error {
	return fmt.Errorf("no per-user plant exists on this platform")
}

func (standDownOther) SpawnCleaner(files []string, dirs []string) error {
	return spawnStandDownCleaner(files, dirs)
}

// userPlantDirForClean: no per-user plant lives here.
func userPlantDirForClean() (string, error) {
	return "", nil
}

// executablePath is os.Executable, named for the stand-down
// file lists.
func executablePath() (string, error) {
	return os.Executable()
}

// removeFileQuiet removes one file, saying nothing either way
// (the stand-down logs its own verdict lines).
func removeFileQuiet(path string) error {
	return os.Remove(path)
}

// spawnStandDownCleaner writes the cleanup plan beside the data
// and starts this exe detached as its finisher.
func spawnStandDownCleaner(files []string, dirs []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	planPath, err := writeStandDownPlan(files, dirs)
	if err != nil {
		return err
	}
	_, err = spawnDetachedProcess(exe, []string{"standdown-clean", planPath})
	if err != nil {
		_ = os.Remove(planPath)
		return err
	}
	return nil
}

// standDownPlanPath is where a stand-down leaves its cleanup
// plan: the temp dir, never the Host home it is about to empty.
func standDownPlanPath() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("relayn-standdown-%d.json", os.Getpid()))
}

// waitForProcessExit polls the named process until it is gone
// or the bound passes (off Windows: a zero signal probes
// existence; a dead or reaped process answers an error).
func waitForProcessExit(pid int, bound time.Duration) {
	deadline := time.Now().Add(bound)
	for time.Now().Before(deadline) {
		proc, err := os.FindProcess(pid)
		if err != nil {
			return
		}
		if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

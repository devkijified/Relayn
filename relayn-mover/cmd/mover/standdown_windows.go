//go:build windows

package main

// Stand-down platform deeds on Windows: the service plant
// unplants through the standing plant seam (the same
// registration the plant wrote, pinned DACL and all), the
// per-user plant through its own retire path, and the detached
// finisher is this same exe, exactly as on other platforms.

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"relayn-mover/internal/config"
)

type standDownWin struct {
	cfg config.Config
}

func platformStandDownActions(cfg config.Config) standDownActions {
	return standDownWin{cfg: cfg}
}

func (s standDownWin) DeleteServiceRegistration() error {
	return newPlantWin(s.cfg).DeleteServiceOnly()
}

func (s standDownWin) RemoveUserPlant() error {
	return userPlantWin{cfg: s.cfg}.RemoveArtifacts()
}

func (s standDownWin) SpawnCleaner(files []string, dirs []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	planPath, err := writeStandDownPlan(files, dirs)
	if err != nil {
		return err
	}
	if _, err := spawnDetachedProcess(exe, []string{"standdown-clean", planPath}); err != nil {
		_ = os.Remove(planPath)
		return err
	}
	return nil
}

// userPlantDirForClean resolves the per-user plant's home for
// the cleaner's folder list.
func userPlantDirForClean() (string, error) {
	return userPlantInstallDir()
}

// executablePath is os.Executable, named for the stand-down
// file lists.
func executablePath() (string, error) {
	return os.Executable()
}

// removeFileQuiet removes one file, saying nothing either way.
func removeFileQuiet(path string) error {
	return os.Remove(path)
}

// standDownPlanPath is where a stand-down leaves its cleanup
// plan: the temp dir, never the Host home it is about to empty.
func standDownPlanPath() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("relayn-standdown-%d.json", os.Getpid()))
}

var (
	kernel32SD        = syscall.NewLazyDLL("kernel32.dll")
	procSDOpenProcess = kernel32SD.NewProc("OpenProcess")
	procSDWaitSingle  = kernel32SD.NewProc("WaitForSingleObject")
	procSDCloseHandle = kernel32SD.NewProc("CloseHandle")
	synchronizeAccess = uintptr(0x00100000)
)

// waitForProcessExit waits on the named process handle until it
// signals (the process exited) or the bound passes. A process
// that cannot be opened at all counts as gone.
func waitForProcessExit(pid int, bound time.Duration) {
	h, _, _ := procSDOpenProcess.Call(synchronizeAccess, 0, uintptr(pid))
	if h == 0 {
		return
	}
	defer procSDCloseHandle.Call(h)
	ms := uintptr(bound.Milliseconds())
	if ms == 0 {
		ms = 1
	}
	_, _, _ = procSDWaitSingle.Call(h, ms)
}

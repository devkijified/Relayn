//go:build !windows

package main

// The anchor's non-Windows platform half. There is no service
// manager here: the guard is a plain process, the updater
// drives it as one, and service planting (a Windows SCM act)
// honestly reports itself as not applicable, so a delivered
// host sibling is placed in the suite folder and the result
// says exactly that.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"relayn-mover/internal/config"
)

// spawnDetachedProcess starts path with args as a detached
// process in its own session, so it outlives the process that
// spawned it (the engine stopping is the updater's cue, and
// the new guard must survive the updater too).
func spawnDetachedProcess(path string, args []string) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// processAlive reports whether pid names a live process.
// A zombie (exited, not yet reaped by its parent) still
// answers signal 0, so where /proc exists its state is
// checked too: a zombie is dead for the updater's purposes,
// and treating it as alive once parked a self-update for the
// full 90 second abort (the engine had stopped; its harness
// parent had not reaped it).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if p.Signal(syscall.Signal(0)) != nil {
		return false
	}
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		// comm may contain spaces and parens; the state is
		// the first field after the LAST closing paren.
		s := string(raw)
		if i := strings.LastIndex(s, ")"); i >= 0 && i+2 < len(s) {
			if s[i+2] == 'Z' {
				return false
			}
		}
	}
	return true
}

// killProcess ends pid.
func killProcess(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

// platformServiceAnchorSys: no service mode exists off Windows;
// the process driver covers every run here.
func platformServiceAnchorSys(h *anchorHandoff) anchorSys {
	return procAnchorSys{}
}

// platformAnchorPlantHost: planting a service is a Windows
// act. The build is placed; the deed says so plainly.
func platformAnchorPlantHost(cfg config.Config, suitePath string) (string, string, string) {
	return "placed", "", "Service planting is a Windows path; the build was placed in the suite folder only."
}

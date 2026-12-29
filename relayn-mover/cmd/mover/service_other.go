//go:build !windows

package main

import (
	"fmt"
	"os"
	"syscall"

	"relayn-mover/internal/config"
)

// headlessSignals are the process signals that stop a foreground
// headless run on this platform.
func headlessSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}

// platformServiceControl: there is no Windows SCM on this
// platform. The headless loop itself runs anywhere via the
// foreground "headless" subcommand.
func platformServiceControl(action string, cfg config.Config) error {
	return fmt.Errorf("Windows service control is not available on this platform; run the engine with the 'headless' subcommand")
}

// platformRunService off Windows simply runs the loop in the
// foreground (there is no service dispatcher to report to).
func platformRunService(cfg config.Config) int {
	return runHeadlessLoop(cfg, nil)
}

// platformServiceSelfCheck off Windows: there is no SCM and no
// service DACL to derive; the status stays at its default
// "unknown" (daclstatus.go).
func platformServiceSelfCheck(cfg config.Config) {}

// platformSelfPlant off Windows never handles the run: there is
// no SCM to plant into, so a bare host run keeps today's
// behaviour (the caller runs the headless loop in the
// foreground). The decision logic itself is platform-neutral
// and unit-tested here; only its SCM probe is Windows-only.
func platformSelfPlant(cfg config.Config) (int, bool) {
	return 0, false
}

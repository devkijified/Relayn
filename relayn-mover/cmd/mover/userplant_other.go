//go:build !windows

package main

import (
	"relayn-mover/internal/config"
)

// handleUserPlant off Windows never handles the run: there is
// no SCM to fall short of and no per-user plant, so a bare
// host run keeps today's behaviour (the caller runs the
// headless loop in the foreground). The decision logic itself
// is platform-neutral and unit-tested here; only its registry
// and file actions are Windows-only.
func handleUserPlant(cfg config.Config) (int, bool) {
	return 0, false
}

// cleanupUserPlant off Windows retires nothing: no per-user
// plant can exist on this platform, so there are no leftovers
// to remove when a service plant succeeds.
func cleanupUserPlant(cfg config.Config) {}

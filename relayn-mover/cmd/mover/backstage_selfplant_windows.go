//go:build windows

package main

import "relayn-mover/internal/config"

// platformBetaSelfPlant plants the BETA service when this
// process is elevated, then exits. An unelevated double-click
// falls through to the foreground backstage loop.
func platformBetaSelfPlant(cfg config.Config) (int, bool) {
	_ = cfg
	if !betaProcessElevated() {
		return 0, false
	}
	return runBetaPlantSilent(), true
}

func betaProcessElevated() bool {
	// platformSelfPlant already knows how to ask. Reuse the
	// same privilege probe the live Host uses, without taking
	// the live plant path.
	return scmProbe{}.Privileged()
}

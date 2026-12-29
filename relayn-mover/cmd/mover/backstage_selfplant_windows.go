//go:build windows

package main

import "relayn-mover/internal/config"

// platformBetaSelfPlant is the double-click plant. Unelevated
// runs ask Windows for the one Allow prompt, then the elevated
// copy plants RelaynHostBeta and exits. Live Host is not touched.
func platformBetaSelfPlant(cfg config.Config) (int, bool) {
	_ = cfg
	if !betaProcessElevated() {
		if err := betaRelaunchElevated(); err != nil {
			logBetaPlant("BETA Host plant needs the Windows Allow prompt: %v", err)
			return 1, true
		}
		return 0, true
	}
	return runBetaPlantSilent(), true
}

func betaProcessElevated() bool {
	return scmProbe{}.Privileged()
}

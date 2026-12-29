package main

// Bare-run entry for the side-by-side BETA Host. A host-role
// build has no local UI. This path plants only RelaynHostBeta
// under %ProgramData%\Relayn\HostBeta, or runs the signed
// backstage loop in the foreground. It never calls the live
// Host self-plant.

import (
	"log"

	"relayn-mover/internal/config"
)

func runBetaHostBare(cfg config.Config) int {
	log.Printf("Relayn Host BETA starting: role=host stamp=%s (no Mover UI)", buildStamp)
	// Double-click plants the BETA service and exits. The planted
	// service is the worker. No typed plant command is required.
	if code, handled := platformBetaSelfPlant(cfg); handled {
		return code
	}
	cfg = applyBackstageBetaConfig(cfg)
	return runBackstageLoop(cfg, nil)
}

func refuseLivePlantOnBeta(arg string) {
	log.Printf("Relayn Host BETA refuses %s: that flag plants the live Host. Double-click this BETA binary instead. Live path %%ProgramData%%\\Relayn\\Host was not touched.", arg)
}

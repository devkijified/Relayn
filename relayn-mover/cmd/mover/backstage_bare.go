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
	cfg = applyBackstageBetaConfig(cfg)
	log.Printf("Relayn Host BETA starting: role=host stamp=%s (no Mover UI)", buildStamp)
	if code, handled := platformBetaSelfPlant(cfg); handled {
		return code
	}
	return runBackstageLoop(cfg, nil)
}

func refuseLivePlantOnBeta(arg string) {
	log.Printf("Relayn Host BETA refuses %s: that flag plants the live Host. Use --plant-beta. Live path %%ProgramData%%\\Relayn\\Host was not touched.", arg)
}

//go:build !windows

package main

// The SC plant protocol off Windows: there is no SCM to plant
// into and no fixed home to plant at, so every operation
// reports the plain fact and exits 1. The decision logic
// itself is platform-neutral (plantops.go) and fully tested
// here; only the seam is Windows.

import (
	"fmt"
	"os"

	"relayn-mover/internal/config"
)

// platformPlantLog off Windows: there is no fixed home, so
// there is no plant.log; the caller keeps ordinary logging.
func platformPlantLog() *os.File {
	return nil
}

// platformRunPlant off Windows never plants: it says so and
// returns 1 for every operation.
func platformRunPlant(kind plantKind, cfg config.Config) int {
	fmt.Println("plant: plant operations are Windows-only; nothing was done on this platform")
	return 1
}

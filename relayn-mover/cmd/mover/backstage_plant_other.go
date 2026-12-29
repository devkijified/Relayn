//go:build !windows

package main

func runBetaPlantSilent() int {
	logBetaPlant("BETA Host plant is Windows-only")
	return 1
}

func logBetaPlant(format string, args ...any) {
	println(format)
}

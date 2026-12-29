//go:build !windows

package main

import "relayn-mover/internal/config"

func runBackstageService(cfg config.Config) int {
	return runBackstageLoop(applyBackstageBetaConfig(cfg), nil)
}

//go:build !windows

package main

import "relayn-mover/internal/config"

func platformBetaSelfPlant(cfg config.Config) (int, bool) {
	_ = cfg
	return 0, false
}

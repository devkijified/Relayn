//go:build !windows

package main

import "fmt"

func betaRelaunchElevated() error {
	return fmt.Errorf("BETA Host elevation is Windows-only")
}

//go:build !windows

package main

import (
	"fmt"
	"os"
)

// runViewProbe off Windows: the birth twin exists only inside a
// Windows interactive session (see viewprobe_windows.go). The
// subcommand is still recognised so a stray invocation explains
// itself instead of falling into a UI.
func runViewProbe(args []string) int {
	fmt.Fprintln(os.Stderr, "viewprobe is an internal Windows-only mode of the Relayn host service.")
	return 2
}

// runViewBirthProbe off Windows: the twin is born inside a
// Windows interactive session (see view_windows.go), so there
// is nothing to launch here; the headless dispatch still
// answers the signed command by name.
func runViewBirthProbe(paint bool) (string, error) {
	return "", fmt.Errorf("the view birth probe runs only on Windows")
}

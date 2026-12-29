//go:build !windows

package main

import (
	"fmt"
	"os"
)

// runViewHelper off Windows: the helper exists only inside a
// Windows console session (see viewhelper_windows.go). The
// subcommand is still recognised so a stray invocation explains
// itself instead of falling into a UI.
func runViewHelper(args []string) int {
	fmt.Fprintln(os.Stderr, "viewhelper is an internal Windows-only mode of the Relayn host service.")
	return 2
}

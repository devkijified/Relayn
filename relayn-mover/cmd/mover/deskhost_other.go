//go:build !windows

package main

import (
	"fmt"
	"os"
)

// runDeskHost off Windows: the desk host exists only as the
// Windows service's disposable desktop child (see
// deskhost_windows.go). The subcommand is still recognised so
// a stray invocation explains itself instead of falling into
// a UI.
func runDeskHost(args []string) int {
	fmt.Fprintln(os.Stderr, "deskhost is an internal Windows-only mode of the Relayn host service.")
	return 2
}

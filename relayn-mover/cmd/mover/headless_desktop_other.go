//go:build !windows

package main

import "os"

// detectDesktop reports whether an interactive user session
// exists on this machine. Off Windows (development and test) the
// session markers are the display variables; the e2e harness
// scrubs them from the headless process environment so headless
// behaviour is deterministic there.
func detectDesktop() bool {
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

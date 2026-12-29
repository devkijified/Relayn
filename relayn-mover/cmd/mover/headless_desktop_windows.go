//go:build windows

package main

import (
	"os"
	"os/exec"
	"strings"
)

// detectDesktop reports whether an interactive user session
// currently exists on this Windows machine. The headless service
// runs in session 0 with no desktop of its own; what matters is
// whether a person is signed in somewhere (console or RDP), since
// that is what unlocks their browser payload and profile hives.
// SESSIONNAME is set inside an interactive session; under the
// service it is absent, so the fallback asks the session list:
// an Active session with a username is a signed-in person.
func detectDesktop() bool {
	if os.Getenv("SESSIONNAME") != "" {
		return true
	}
	out, err := exec.Command("query", "session").Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			// "console USER 1 Active": Active sits at index 3
			// when a username column is present, index 2 for a
			// session nobody is signed into.
			if f == "Active" && i >= 3 {
				return true
			}
		}
	}
	return false
}

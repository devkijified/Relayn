//go:build !windows

package inventory

import (
	"os"
	"os/user"
)

// EnumerateProfiles is the non-Windows shape (development and
// test machines): the machine is the current user's profile.
// Headless scans on real multi-user machines are a Windows
// concern; the config override for profile roots covers fixtures
// everywhere else.
func EnumerateProfiles() []Profile {
	home, _ := os.UserHomeDir()
	if home == "" {
		return nil
	}
	name := ""
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	} else if v := os.Getenv("USER"); v != "" {
		name = v
	} else {
		name = "user"
	}
	return []Profile{{User: name, Dir: home}}
}

// profileShellValues has no per-user registry to read on this
// platform: the standard layout under the profile root is the
// resolution, and diagnostics label it so.
func profileShellValues(p Profile) (shell, desktop map[string]string, source string) {
	return map[string]string{}, map[string]string{}, "standard"
}

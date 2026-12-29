//go:build windows

package inventory

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// profileListKey is where Windows records every local user
// profile: one subkey per account SID, with the profile's
// ProfileImagePath.
const profileListKey = `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList`

// EnumerateProfiles lists the machine's real user profiles from
// the registry ProfileList. Built-in service pseudo-profiles
// (system, local service, network service) are skipped: they hold
// no owner data, and their folders are not a person's to move.
// The account name is the profile folder's base name, which is
// how the owner knows the account.
func EnumerateProfiles() []Profile {
	out, err := exec.Command("reg", "query", profileListKey).Output()
	if err != nil {
		return nil
	}
	var profiles []Profile
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if !strings.HasPrefix(line, "HKEY_") {
			continue
		}
		sid := line[strings.LastIndex(line, `\`)+1:]
		if sid == "" || strings.HasSuffix(sid, ".bak") {
			continue
		}
		switch sid {
		case "S-1-5-18", "S-1-5-19", "S-1-5-20":
			continue // system pseudo-profiles
		}
		if !strings.HasPrefix(sid, "S-1-5-21-") && !strings.HasPrefix(sid, "S-1-12-1-") {
			continue // not a user account SID shape this build knows
		}
		vals := regQueryValues(profileListKey + `\` + sid)
		raw, ok := vals["profileimagepath"]
		if !ok || raw == "" {
			continue
		}
		dir := expandWinEnv(raw, os.Getenv)
		if dir == "" {
			continue
		}
		profiles = append(profiles, Profile{
			User: filepath.Base(dir),
			Dir:  dir,
			SID:  sid,
		})
	}
	return profiles
}

// profileShellValues reads one profile's User Shell Folders and
// Desktop values from the user's own registry hive under HKU.
// That hive is loaded only while the user is signed in (or their
// hive was loaded by the system), so on a locked-out machine this
// usually yields nothing and the caller falls back to the standard
// layout, honestly labelled. When the user IS signed in, their
// real (possibly OneDrive-redirected) folders are what the scan
// must use, exactly as the interactive resolver does from HKCU.
func profileShellValues(p Profile) (shell, desktop map[string]string, source string) {
	if p.SID == "" {
		return map[string]string{}, map[string]string{}, "standard"
	}
	base := `HKU\` + p.SID
	shell = regQueryValues(base + `\Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`)
	desktop = regQueryValues(base + `\Control Panel\Desktop`)
	if len(shell) == 0 && len(desktop) == 0 {
		return shell, desktop, "standard"
	}
	return shell, desktop, "registry"
}

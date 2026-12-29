package inventory

import (
	"os"
	"path/filepath"
)

// Profile is one user profile on the machine: the account name (as
// the owner knows it), its profile root directory, and, on Windows,
// the account SID (used to try that user's loaded registry hive for
// their real known-folder values; empty elsewhere).
type Profile struct {
	User string
	Dir  string
	SID  string
}

// ProfileFolders resolves one profile's known folders. Where the
// platform can read the profile's own User Shell Folders values
// (Windows: the user's hive under HKU, present while that user is
// signed in), those values win and the returned source is
// "registry"; otherwise every folder falls back to the standard
// layout under the profile root and the source is "standard". The
// source is labelled so scan diagnostics can say which produced
// the folders, never leaving a silent guess.
func ProfileFolders(p Profile) (FolderSet, string) {
	dir := p.Dir
	getenv := func(key string) string {
		switch key {
		case "USERPROFILE":
			return dir
		case "APPDATA":
			return filepath.Join(dir, "AppData", "Roaming")
		case "LOCALAPPDATA":
			return filepath.Join(dir, "AppData", "Local")
		}
		return os.Getenv(key)
	}
	shell, desktop, source := profileShellValues(p)
	return foldersFromValues(shell, desktop, getenv), source
}

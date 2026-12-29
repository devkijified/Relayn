//go:build windows

package inventory

import (
	"os"
	"os/exec"
)

// ResolveFolders resolves this Windows machine's real folder
// locations from the registry key
// HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\User
// Shell Folders, which is where Windows records the known folders
// AFTER OneDrive redirection (Documents, Desktop and friends
// commonly live under %USERPROFILE%\OneDrive\... on Windows 11).
// Reading %USERPROFILE%\<name> directly would miss every redirected
// folder, which is exactly the failure this replaces.
//
// The registry is read with the `reg query` command rather than a
// registry library on purpose: the project carries zero external
// dependencies, and golang.org/x/sys/windows/registry would be one.
// `reg query` output is a stable line format that has not changed
// across Windows versions, and parseRegQueryOutput is unit-tested
// against captured output. Any failure (reg missing, key absent)
// yields empty value maps, and foldersFromValues falls back to
// %USERPROFILE%\<name> for every folder.
func ResolveFolders() FolderSet {
	shell := regQueryValues(`HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`)
	desktop := regQueryValues(`HKCU\Control Panel\Desktop`)
	return foldersFromValues(shell, desktop, os.Getenv)
}

func regQueryValues(key string) map[string]string {
	out, err := exec.Command("reg", "query", key).Output()
	if err != nil {
		return map[string]string{}
	}
	return parseRegQueryOutput(string(out))
}

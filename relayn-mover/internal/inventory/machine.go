package inventory

import (
	"os"
	"path/filepath"
	"strings"
)

// profileJunctions are the legacy junction names that sit directly
// under a Windows user profile. They are links into AppData or the
// known folders (already covered by their own roots), so the profile
// sweep skips them by name as a backstop to the symlink check.
var profileJunctions = map[string]bool{
	"Application Data": true,
	"Local Settings":   true,
	"My Documents":     true,
	"NetHood":          true,
	"PrintHood":        true,
	"Recent":           true,
	"SendTo":           true,
	"Start Menu":       true,
	"Templates":        true,
	"Cookies":          true,
}

// ScanMachine inventories a real laptop from its resolved folders:
//
//   - files: the six known folders (Documents, Desktop, Downloads,
//     Pictures, Videos, Music), each under files/<Name>/, PLUS every
//     other top-level folder directly under the user profile (the
//     fixed list alone must never be the reason a personal folder is
//     missed). System junctions and anything in skipAbs (the app's
//     own data dir) are excluded; AppData is covered by its own
//     category, not here.
//   - appData: %APPDATA% under appData/Roaming/, %LOCALAPPDATA%
//     under appData/Local/.
//   - setup: .gitconfig (setup/git/), .ssh (setup/ssh/), the
//     per-user fonts folder (setup/fonts/), the current wallpaper
//     file (setup/wallpaper/).
//   - browserPrep: diagnostics entry only; the caller merges the
//     Chrome profile payload into it.
//
// Every category and root reports through diagnostics (see
// inventory.go): nothing vanishes silently.
func ScanMachine(f FolderSet, categories map[string]bool, customFolders, excludePatterns, skipAbs []string) Result {
	res := newResult()
	skip := map[string]bool{}
	for _, p := range skipAbs {
		if p != "" {
			skip[cleanAbs(p)] = true
		}
	}

	if categories["files"] {
		diag := res.Diag("files")
		add := res.adder("files")
		known := []struct{ name, path string }{
			{"Documents", f.Documents},
			{"Desktop", f.Desktop},
			{"Downloads", f.Downloads},
			{"Pictures", f.Pictures},
			{"Videos", f.Videos},
			{"Music", f.Music},
		}
		covered := map[string]bool{}
		for _, k := range known {
			if k.path != "" {
				covered[cleanAbs(k.path)] = true
			}
		}
		if f.Roaming != "" {
			covered[cleanAbs(f.Roaming)] = true
		}
		if f.Local != "" {
			covered[cleanAbs(f.Local)] = true
		}
		for _, k := range known {
			scanRoot(k.path, "files/"+k.name, excludePatterns, diag, add)
		}
		// Every other top-level folder under the profile, so a
		// personal folder the fixed list never heard of is still
		// the owner's to tick or leave.
		if f.Profile != "" {
			entries, err := os.ReadDir(f.Profile)
			if err != nil {
				diag.Errors = append(diag.Errors, ScanError{Path: f.Profile, Error: err.Error()})
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.HasPrefix(name, ".") || profileJunctions[name] {
					continue
				}
				p := filepath.Join(f.Profile, name)
				if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
					continue // a junction/link: its target is covered (or is a system redirect)
				}
				if covered[cleanAbs(p)] || skip[cleanAbs(p)] {
					continue
				}
				if name == "AppData" {
					continue // the appData category covers it
				}
				scanRoot(p, "files/"+name, excludePatterns, diag, add)
			}
		}
	}

	if categories["appData"] {
		diag := res.Diag("appData")
		add := res.adder("appData")
		scanRoot(f.Roaming, "appData/Roaming", excludePatterns, diag, add)
		scanRoot(f.Local, "appData/Local", excludePatterns, diag, add)
	}

	if categories["setup"] {
		diag := res.Diag("setup")
		add := res.adder("setup")
		if f.Profile != "" {
			scanRoot(filepath.Join(f.Profile, ".gitconfig"), "setup/git", excludePatterns, diag, add)
			scanRoot(filepath.Join(f.Profile, ".ssh"), "setup/ssh", excludePatterns, diag, add)
		}
		scanRoot(f.FontsDir, "setup/fonts", excludePatterns, diag, add)
		if f.Wallpaper != "" {
			scanRoot(f.Wallpaper, "setup/wallpaper", excludePatterns, diag, add)
		} else {
			diag.Errors = append(diag.Errors, ScanError{
				Path:  "setup/wallpaper",
				Error: "current wallpaper could not be resolved on this machine",
			})
		}
	}

	if categories["browserPrep"] {
		// Entry exists so the category is never missing from the
		// report; the caller fills roots, counts and errors from the
		// Chrome profile it resolves.
		res.Diag("browserPrep")
	}

	res.scanCustom(customFolders, excludePatterns)
	res.Finish()
	return res
}

// cleanAbs normalises a path for equality checks between resolved
// roots (covered/skip decisions).
func cleanAbs(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(abs)
}

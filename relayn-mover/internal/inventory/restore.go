package inventory

import (
	"path/filepath"
	"strings"

	"relayn-mover/internal/model"
)

// RestoreTarget is the in-place mapping of one pack file onto THIS
// machine: the absolute file path to write, the absolute root it
// sits under, and the pack-path group that chose that root (used by
// the continuity report to name, per group, the root actually
// used).
type RestoreTarget struct {
	Dest  string // absolute destination file path
	Root  string // absolute root the file is restored under
	Group string // pack prefix that chose the root, e.g. "files/Music"
}

// knownFolderByPackName maps the scanner's known-folder pack names
// (title case, as ScanMachine writes them) to FolderSet keys.
var knownFolderByPackName = map[string]string{
	"documents": "documents",
	"desktop":   "desktop",
	"downloads": "downloads",
	"pictures":  "pictures",
	"videos":    "videos",
	"music":     "music",
}

// notFoundReason is the plain-language reason every unplaceable
// file carries on the report's needs-attention list.
func notFoundReason(what string) string {
	return "the " + what + " folder could not be found on this machine"
}

// MapRestore maps one pack file onto this machine's own folders,
// resolved with the same FolderSet the scanner uses. It is the
// inverse of the scan: files/<KnownFolder>/... goes into that known
// folder HERE (registry-resolved, so OneDrive redirection and other
// moves are honoured), other top-level profile folders go to the
// same folder name under this machine's profile, appData splits
// back to the Roaming/Local roots, setup items land at their real
// locations, browserPrep lands in this machine's Chrome profile
// directory, and fixture-scan categories named after a known folder
// map to that folder.
//
// ok=false means the target could not be resolved on this machine.
// There is deliberately NO fallback root: the caller must not write
// the file anywhere, and reports it with the returned reason.
func MapRestore(fs FolderSet, browserProfileDir string, f model.FileMeta) (t RestoreTarget, reason string, ok bool) {
	p := strings.TrimPrefix(f.Path, "/")
	// A headless multi-profile scan namespaces every pack path
	// with the profile it came from: profiles/<user>/<the usual
	// pack path>. The destination is one person's new machine, so
	// the profiles converge: the namespace is stripped here and
	// the remainder maps exactly as an interactive scan's path
	// would. The pack path in the report still names the source
	// profile the file came from.
	if strings.HasPrefix(p, "profiles/") {
		rest := strings.SplitN(p, "/", 3)
		if len(rest) == 3 && rest[1] != "" && rest[2] != "" {
			p = rest[2]
		}
	}
	segs := strings.Split(p, "/")
	join := func(root string, rest []string) string {
		parts := append([]string{root}, rest...)
		return filepath.Join(parts...)
	}
	known := func(name string) (root, label string, found bool) {
		key, is := knownFolderByPackName[strings.ToLower(name)]
		if !is {
			return "", "", false
		}
		return fs.FolderByName(key), name, true
	}

	switch {
	case strings.HasPrefix(p, "browser/"):
		// Browser profile payload (category browserPrep): the
		// destination's own Chrome profile directory, keeping the
		// profile layout paths the scanner captured.
		if browserProfileDir == "" {
			return t, "no Chrome profile directory could be found on this machine", false
		}
		rest := segs[1:]
		return RestoreTarget{Dest: join(browserProfileDir, rest), Root: browserProfileDir, Group: "browser"}, "", true

	case segs[0] == "files" && len(segs) >= 2:
		if len(segs) == 2 {
			// A file that sat directly in the profile root.
			if fs.Profile == "" {
				return t, notFoundReason("user profile"), false
			}
			return RestoreTarget{Dest: join(fs.Profile, segs[1:]), Root: fs.Profile, Group: "files"}, "", true
		}
		name, rest := segs[1], segs[2:]
		if root, label, is := known(name); is {
			if root == "" {
				return t, notFoundReason(label), false
			}
			return RestoreTarget{Dest: join(root, rest), Root: root, Group: "files/" + name}, "", true
		}
		// Any other top-level profile folder keeps its name under
		// this machine's profile.
		if fs.Profile == "" {
			return t, notFoundReason("user profile"), false
		}
		root := filepath.Join(fs.Profile, name)
		return RestoreTarget{Dest: join(root, rest), Root: root, Group: "files/" + name}, "", true

	case segs[0] == "appData" && len(segs) >= 3:
		sub, rest := segs[1], segs[2:]
		var root string
		switch strings.ToLower(sub) {
		case "roaming":
			root = fs.Roaming
		case "local":
			root = fs.Local
		default:
			return t, notFoundReason("AppData (" + sub + ")"), false
		}
		if root == "" {
			return t, notFoundReason("AppData (" + sub + ")"), false
		}
		return RestoreTarget{Dest: join(root, rest), Root: root, Group: "appData/" + sub}, "", true

	case segs[0] == "setup" && len(segs) >= 3:
		kind, rest := segs[1], segs[2:]
		switch kind {
		case "git":
			// .gitconfig and friends sat in the profile root.
			if fs.Profile == "" {
				return t, notFoundReason("user profile"), false
			}
			return RestoreTarget{Dest: join(fs.Profile, rest), Root: fs.Profile, Group: "setup/git"}, "", true
		case "ssh":
			if fs.Profile == "" {
				return t, notFoundReason("user profile"), false
			}
			root := filepath.Join(fs.Profile, ".ssh")
			return RestoreTarget{Dest: join(root, rest), Root: root, Group: "setup/ssh"}, "", true
		case "fonts":
			if fs.FontsDir == "" {
				return t, notFoundReason("Fonts"), false
			}
			return RestoreTarget{Dest: join(fs.FontsDir, rest), Root: fs.FontsDir, Group: "setup/fonts"}, "", true
		case "wallpaper":
			if fs.Wallpaper == "" {
				return t, "no current wallpaper location could be found on this machine", false
			}
			root := filepath.Dir(fs.Wallpaper)
			return RestoreTarget{Dest: join(root, rest), Root: root, Group: "setup/wallpaper"}, "", true
		}
		return t, "no restore location is known for these setup files on this machine", false

	case segs[0] == "custom" && len(segs) >= 3:
		// A custom folder the owner picked: it sat at the profile
		// root under its own name there, so it lands the same way
		// here.
		if fs.Profile == "" {
			return t, notFoundReason("user profile"), false
		}
		root := filepath.Join(fs.Profile, segs[1])
		return RestoreTarget{Dest: join(root, segs[2:]), Root: root, Group: "custom/" + segs[1]}, "", true

	default:
		// Fixture-scan shape: the pack path's first segment is the
		// category itself. A category named after a known folder
		// maps to that folder on this machine; anything else has
		// no known restore location.
		if len(segs) >= 2 {
			if root, label, is := known(segs[0]); is {
				if root == "" {
					return t, notFoundReason(label), false
				}
				return RestoreTarget{Dest: join(root, segs[1:]), Root: root, Group: segs[0]}, "", true
			}
		}
		return t, "no restore location is known for these files on this machine", false
	}
}

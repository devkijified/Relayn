package inventory

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// FolderSet is the resolved set of real OS locations the machine
// scan reads. Paths are absolute. An empty path means the location
// could not be resolved; the scan turns that into a diagnostic
// entry, never a silent skip.
type FolderSet struct {
	Profile   string // user profile root (%USERPROFILE%)
	Documents string
	Desktop   string
	Downloads string
	Pictures  string
	Videos    string
	Music     string
	Roaming   string // %APPDATA%
	Local     string // %LOCALAPPDATA%
	FontsDir  string // per-user fonts folder
	Wallpaper string // current wallpaper file ("" when unknown)
}

// FolderByName returns the resolved path for a known-folder key:
// profile, documents, desktop, downloads, pictures, videos, music,
// roaming, local, fontsDir, wallpaper. Unknown keys return "".
func (fs FolderSet) FolderByName(key string) string {
	switch key {
	case "profile":
		return fs.Profile
	case "documents":
		return fs.Documents
	case "desktop":
		return fs.Desktop
	case "downloads":
		return fs.Downloads
	case "pictures":
		return fs.Pictures
	case "videos":
		return fs.Videos
	case "music":
		return fs.Music
	case "roaming":
		return fs.Roaming
	case "local":
		return fs.Local
	case "fontsDir":
		return fs.FontsDir
	case "wallpaper":
		return fs.Wallpaper
	}
	return ""
}

// WithOverrides returns a copy of fs with individual folders
// replaced from ov (keys as in FolderByName). A key present in ov
// always wins, including with an empty value, which forces that
// folder unresolved. Used by config "folders" overrides (tests,
// support fixtures); production resolution stays the registry /
// profile resolver.
func (fs FolderSet) WithOverrides(ov map[string]string) FolderSet {
	if len(ov) == 0 {
		return fs
	}
	out := fs
	set := func(key string, dst *string) {
		if v, ok := ov[key]; ok {
			*dst = v
		}
	}
	set("profile", &out.Profile)
	set("documents", &out.Documents)
	set("desktop", &out.Desktop)
	set("downloads", &out.Downloads)
	set("pictures", &out.Pictures)
	set("videos", &out.Videos)
	set("music", &out.Music)
	set("roaming", &out.Roaming)
	set("local", &out.Local)
	set("fontsDir", &out.FontsDir)
	set("wallpaper", &out.Wallpaper)
	return out
}

// regValueLine matches one value line of `reg query` output:
//
//	Personal    REG_EXPAND_SZ    %USERPROFILE%\Documents
//	{374DE290-123F-4565-9164-39C4925E467B}    REG_SZ    C:\Users\x\Downloads
//
// Value names can contain spaces ("My Pictures"), so the name group
// is non-greedy up to the REG_* type token. Lines that do not match
// (the key header line, ERROR lines, blanks) are ignored.
var regValueLine = regexp.MustCompile(`^\s+(.+?)\s{2,}(REG_[A-Z_]+)\s{2,}(.*?)\s*$`)

// parseRegQueryOutput parses `reg query` output into a value map
// keyed by lowercased value name. Pure function: unit-tested on any
// OS with captured Windows output.
func parseRegQueryOutput(out string) map[string]string {
	vals := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		m := regValueLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		vals[strings.ToLower(strings.TrimSpace(m[1]))] = m[3]
	}
	return vals
}

// expandWinEnv expands Windows-style %VAR% references using getenv.
// Unknown or empty variables are left as literal %VAR%, matching
// what Windows itself does with an undefined variable.
func expandWinEnv(s string, getenv func(string) string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "%")
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		rest := s[i+1:]
		j := strings.Index(rest, "%")
		if j < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		name := rest[:j]
		if v := getenv(name); v != "" {
			b.WriteString(v)
		} else {
			b.WriteString("%" + name + "%")
		}
		s = rest[j+1:]
	}
}

// downloadsGUID is the User Shell Folders value name for Downloads.
const downloadsGUID = "{374de290-123f-4565-9164-39c4925e467b}"

// foldersFromValues builds a FolderSet from parsed User Shell
// Folders values (shell) and Desktop-key values (desktop, for the
// wallpaper), resolving %VAR% references with getenv. Every known
// folder falls back to %USERPROFILE%\<name> when the registry value
// is absent, so a machine with no OneDrive redirection and sparse
// registry entries still resolves. Pure function: unit-tested with
// fixture values including OneDrive-redirected folders.
func foldersFromValues(shell, desktop map[string]string, getenv func(string) string) FolderSet {
	profile := getenv("USERPROFILE")
	if profile == "" {
		profile, _ = os.UserHomeDir()
	}
	get := func(key string) string {
		if v, ok := shell[key]; ok && v != "" {
			return expandWinEnv(v, getenv)
		}
		return ""
	}
	orProfile := func(v, name string) string {
		if v != "" {
			return v
		}
		if profile == "" {
			return ""
		}
		return filepath.Join(profile, name)
	}
	fs := FolderSet{Profile: profile}
	fs.Documents = orProfile(get("personal"), "Documents")
	fs.Desktop = orProfile(get("desktop"), "Desktop")
	fs.Downloads = orProfile(get(downloadsGUID), "Downloads")
	fs.Pictures = orProfile(get("my pictures"), "Pictures")
	fs.Videos = orProfile(get("my video"), "Videos")
	fs.Music = orProfile(get("my music"), "Music")
	fs.Roaming = getenv("APPDATA")
	if fs.Roaming == "" && profile != "" {
		fs.Roaming = filepath.Join(profile, "AppData", "Roaming")
	}
	fs.Local = getenv("LOCALAPPDATA")
	if fs.Local == "" && profile != "" {
		fs.Local = filepath.Join(profile, "AppData", "Local")
	}
	if fs.Local != "" {
		fs.FontsDir = filepath.Join(fs.Local, "Microsoft", "Windows", "Fonts")
	}
	if v, ok := desktop["wallpaper"]; ok && v != "" {
		fs.Wallpaper = expandWinEnv(v, getenv)
	}
	return fs
}

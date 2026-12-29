package inventory

import (
	"strings"
	"testing"
)

// Captured shape of `reg query` output for User Shell Folders on a
// Windows 11 machine with OneDrive folder redirection on: Desktop
// and Documents are redirected into OneDrive, Downloads is not, and
// the values mix REG_EXPAND_SZ (%VAR% form) with plain REG_SZ.
const sampleUserShellFolders = `
HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders
    AppData    REG_EXPAND_SZ    %USERPROFILE%\AppData\Roaming
    Desktop    REG_EXPAND_SZ    %USERPROFILE%\OneDrive\Desktop
    Personal    REG_EXPAND_SZ    %USERPROFILE%\OneDrive\Documents
    My Pictures    REG_EXPAND_SZ    %USERPROFILE%\Pictures
    My Video    REG_SZ    C:\Users\Boluwatife\Videos
    {374DE290-123F-4565-9164-39C4925E467B}    REG_EXPAND_SZ    %USERPROFILE%\Downloads
    {A520A1A4-1780-4FF6-BD18-167343C5AF16}    REG_EXPAND_SZ    %USERPROFILE%\Downloads
`

const sampleDesktopKey = `
HKEY_CURRENT_USER\Control Panel\Desktop
    Wallpaper    REG_SZ    C:\Users\Boluwatife\OneDrive\Pictures\wall.jpg
    TileWallpaper    REG_SZ    0
`

func TestParseRegQueryOutput(t *testing.T) {
	vals := parseRegQueryOutput(sampleUserShellFolders)
	if got := vals["personal"]; got != `%USERPROFILE%\OneDrive\Documents` {
		t.Fatalf("personal = %q", got)
	}
	if got := vals["desktop"]; got != `%USERPROFILE%\OneDrive\Desktop` {
		t.Fatalf("desktop = %q", got)
	}
	if got := vals["my pictures"]; got != `%USERPROFILE%\Pictures` {
		t.Fatalf("my pictures = %q", got)
	}
	if got := vals[downloadsGUID]; got != `%USERPROFILE%\Downloads` {
		t.Fatalf("downloads = %q", got)
	}
	if got := vals["my video"]; got != `C:\Users\Boluwatife\Videos` {
		t.Fatalf("my video = %q", got)
	}
	// The key header line must not become a value.
	if _, ok := vals["hkey_current_user\\software\\microsoft\\windows\\currentversion\\explorer\\user shell folders"]; ok {
		t.Fatal("header line leaked into values")
	}
	dvals := parseRegQueryOutput(sampleDesktopKey)
	if got := dvals["wallpaper"]; got != `C:\Users\Boluwatife\OneDrive\Pictures\wall.jpg` {
		t.Fatalf("wallpaper = %q", got)
	}
}

func TestExpandWinEnv(t *testing.T) {
	getenv := func(k string) string {
		if k == "USERPROFILE" {
			return `C:\Users\Boluwatife`
		}
		return ""
	}
	if got := expandWinEnv(`%USERPROFILE%\OneDrive\Documents`, getenv); got != `C:\Users\Boluwatife\OneDrive\Documents` {
		t.Fatalf("expand = %q", got)
	}
	// Unknown variables stay literal, like Windows.
	if got := expandWinEnv(`%NOPE%\x`, getenv); got != `%NOPE%\x` {
		t.Fatalf("unknown var expand = %q", got)
	}
	if got := expandWinEnv(`C:\plain\path`, getenv); got != `C:\plain\path` {
		t.Fatalf("plain expand = %q", got)
	}
}

// The resolver pointed at fixture values (OneDrive-redirected
// Documents/Desktop, one folder missing entirely) must produce the
// redirected locations, with the profile fallback for the missing
// one. My Music is absent from the sample, so it must fall back to
// %USERPROFILE%\Music.
func TestFoldersFromValuesRedirected(t *testing.T) {
	getenv := func(k string) string {
		switch k {
		case "USERPROFILE":
			return `C:\Users\Boluwatife`
		case "APPDATA":
			return `C:\Users\Boluwatife\AppData\Roaming`
		case "LOCALAPPDATA":
			return `C:\Users\Boluwatife\AppData\Local`
		}
		return ""
	}
	fs := foldersFromValues(parseRegQueryOutput(sampleUserShellFolders),
		parseRegQueryOutput(sampleDesktopKey), getenv)
	// Compare separator-normalised: registry values carry Windows
	// backslashes, while filepath.Join on this (Linux) test machine
	// joins with slashes. On Windows both sides agree natively.
	norm := func(s string) string { return strings.ReplaceAll(s, `\`, "/") }
	cases := map[string]string{
		"Documents": "C:/Users/Boluwatife/OneDrive/Documents",
		"Desktop":   "C:/Users/Boluwatife/OneDrive/Desktop",
		"Downloads": "C:/Users/Boluwatife/Downloads",
		"Music":     "C:/Users/Boluwatife/Music", // absent from registry: profile fallback
		"Wallpaper": "C:/Users/Boluwatife/OneDrive/Pictures/wall.jpg",
		"FontsDir":  "C:/Users/Boluwatife/AppData/Local/Microsoft/Windows/Fonts",
	}
	got := map[string]string{
		"Documents": fs.Documents, "Desktop": fs.Desktop, "Downloads": fs.Downloads,
		"Music": fs.Music, "Wallpaper": fs.Wallpaper, "FontsDir": fs.FontsDir,
	}
	for name, want := range cases {
		if norm(got[name]) != want {
			t.Fatalf("%s = %q, want %q", name, got[name], want)
		}
	}
}

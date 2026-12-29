package inventory

import (
	"path/filepath"
	"strings"
	"testing"

	"relayn-mover/internal/model"
)

func testFS() FolderSet {
	return FolderSet{
		Profile:   filepath.Join(string(filepath.Separator), "dst", "USER"),
		Documents: filepath.Join(string(filepath.Separator), "dst", "USER", "Documents"),
		Desktop:   filepath.Join(string(filepath.Separator), "dst", "USER", "Desktop"),
		Downloads: filepath.Join(string(filepath.Separator), "dst", "USER", "Downloads"),
		Pictures:  filepath.Join(string(filepath.Separator), "dst", "USER", "Pictures"),
		Videos:    filepath.Join(string(filepath.Separator), "dst", "USER", "Videos"),
		Music:     filepath.Join(string(filepath.Separator), "elsewhere", "My Music"),
		Roaming:   filepath.Join(string(filepath.Separator), "dst", "USER", "AppData", "Roaming"),
		Local:     filepath.Join(string(filepath.Separator), "dst", "USER", "AppData", "Local"),
		FontsDir:  filepath.Join(string(filepath.Separator), "dst", "USER", "AppData", "Local", "Microsoft", "Windows", "Fonts"),
		Wallpaper: filepath.Join(string(filepath.Separator), "dst", "USER", "Pictures", "wall.jpg"),
	}
}

func TestMapRestoreInPlace(t *testing.T) {
	fs := testFS()
	prof := fs.Profile
	browser := filepath.Join(string(filepath.Separator), "dst", "chrome-profile")
	cases := []struct {
		path, category, wantDest, wantRoot, wantGroup string
	}{
		// Machine scan: known folder, redirected Music honoured.
		{"files/Music/a/b.mp3", "files", filepath.Join(fs.Music, "a", "b.mp3"), fs.Music, "files/Music"},
		{"files/Documents/report.txt", "files", filepath.Join(fs.Documents, "report.txt"), fs.Documents, "files/Documents"},
		// Machine scan: other top-level profile folder keeps its name.
		{"files/Projects/p.txt", "files", filepath.Join(prof, "Projects", "p.txt"), filepath.Join(prof, "Projects"), "files/Projects"},
		// Machine scan: file directly in the profile root.
		{"files/notes.txt", "files", filepath.Join(prof, "notes.txt"), prof, "files"},
		// AppData split.
		{"appData/Roaming/App/cfg.ini", "appData", filepath.Join(fs.Roaming, "App", "cfg.ini"), fs.Roaming, "appData/Roaming"},
		{"appData/Local/App/cache.bin", "appData", filepath.Join(fs.Local, "App", "cache.bin"), fs.Local, "appData/Local"},
		// Setup items at their real locations.
		{"setup/git/.gitconfig", "setup", filepath.Join(prof, ".gitconfig"), prof, "setup/git"},
		{"setup/ssh/id_ed25519", "setup", filepath.Join(prof, ".ssh", "id_ed25519"), filepath.Join(prof, ".ssh"), "setup/ssh"},
		{"setup/fonts/arial.ttf", "setup", filepath.Join(fs.FontsDir, "arial.ttf"), fs.FontsDir, "setup/fonts"},
		{"setup/wallpaper/wall.jpg", "setup", filepath.Join(filepath.Dir(fs.Wallpaper), "wall.jpg"), filepath.Dir(fs.Wallpaper), "setup/wallpaper"},
		// Browser payload into the destination Chrome profile layout.
		{"browser/Network/Cookies", "browserPrep", filepath.Join(browser, "Network", "Cookies"), browser, "browser"},
		// Custom folder: same name under the profile.
		{"custom/Stuff/x.bin", "custom", filepath.Join(prof, "Stuff", "x.bin"), filepath.Join(prof, "Stuff"), "custom/Stuff"},
		// Fixture scan: category named after a known folder.
		{"documents/report.txt", "documents", filepath.Join(fs.Documents, "report.txt"), fs.Documents, "documents"},
		{"pictures/photo.bin", "pictures", filepath.Join(fs.Pictures, "photo.bin"), fs.Pictures, "pictures"},
		// Fixture "files" category: a lone file sits in the profile root.
		{"files/blob.bin", "files", filepath.Join(prof, "blob.bin"), prof, "files"},
	}
	for _, c := range cases {
		got, reason, ok := MapRestore(fs, browser, model.FileMeta{Path: c.path, Category: c.category})
		if !ok {
			t.Errorf("%s: not placeable: %s", c.path, reason)
			continue
		}
		if got.Dest != c.wantDest || got.Root != c.wantRoot || got.Group != c.wantGroup {
			t.Errorf("%s: got %+v, want dest=%s root=%s group=%s", c.path, got, c.wantDest, c.wantRoot, c.wantGroup)
		}
	}
}

func TestMapRestoreUnresolvable(t *testing.T) {
	fs := testFS()
	fs.Music = "" // redirected target vanished / never resolved
	fs.Roaming = ""
	browser := ""
	cases := []struct {
		path, category, wantReasonPart string
	}{
		{"files/Music/song.mp3", "files", "Music folder could not be found on this machine"},
		{"appData/Roaming/App/cfg.ini", "appData", "could not be found on this machine"},
		{"browser/History", "browserPrep", "no Chrome profile directory could be found on this machine"},
		{"weirdcat/x.bin", "weirdcat", "no restore location is known"},
	}
	for _, c := range cases {
		_, reason, ok := MapRestore(fs, browser, model.FileMeta{Path: c.path, Category: c.category})
		if ok {
			t.Errorf("%s: unexpectedly placeable", c.path)
			continue
		}
		if !strings.Contains(reason, c.wantReasonPart) {
			t.Errorf("%s: reason %q does not contain %q", c.path, reason, c.wantReasonPart)
		}
	}
}

func TestWithOverrides(t *testing.T) {
	fs := testFS()
	ov := fs.WithOverrides(map[string]string{
		"music": filepath.Join(string(filepath.Separator), "other", "Tunes"),
		"videos": "",
	})
	if ov.Music != filepath.Join(string(filepath.Separator), "other", "Tunes") {
		t.Errorf("music override not applied: %q", ov.Music)
	}
	if ov.Videos != "" {
		t.Errorf("empty override must force unresolved, got %q", ov.Videos)
	}
	if ov.Documents != fs.Documents {
		t.Errorf("untouched folder changed: %q", ov.Documents)
	}
	if fs.Music == "" || fs.Videos == "" {
		t.Errorf("WithOverrides mutated the receiver")
	}
	same := fs.WithOverrides(nil)
	if same != fs {
		t.Errorf("nil overrides must return the set unchanged")
	}
}

package inventory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fake profile tree whose Documents and Desktop are REDIRECTED
// (OneDrive-style: they live outside their usual profile spots).
// Pointing the resolver output (a FolderSet) at those locations
// must inventory the redirected files, the other known folders, a
// personal top-level folder the fixed list does not know about, the
// AppData trees and the setup items.
func TestScanMachineRedirectedProfile(t *testing.T) {
	base := t.TempDir()
	profile := filepath.Join(base, "profile")
	od := filepath.Join(base, "OneDrive") // redirected known folders live here

	write(t, filepath.Join(od, "Documents", "report.txt"), "quarterly")
	write(t, filepath.Join(od, "Desktop", "todo.txt"), "todo")
	write(t, filepath.Join(profile, "Downloads", "setup.exe"), "bin")
	write(t, filepath.Join(profile, "Pictures", "photo.jpg"), "jpg")
	write(t, filepath.Join(profile, "Projects", "app", "main.go"), "package main")
	write(t, filepath.Join(profile, "AppData", "Roaming", "SomeApp", "settings.json"), "{}")
	write(t, filepath.Join(profile, "AppData", "Local", "SomeApp", "cache.db"), "db")
	write(t, filepath.Join(profile, ".gitconfig"), "[user]")
	write(t, filepath.Join(profile, ".ssh", "id_rsa"), "key")
	write(t, filepath.Join(profile, "AppData", "Local", "Microsoft", "Windows", "Fonts", "mine.ttf"), "font")

	f := FolderSet{
		Profile:   profile,
		Documents: filepath.Join(od, "Documents"),
		Desktop:   filepath.Join(od, "Desktop"),
		Downloads: filepath.Join(profile, "Downloads"),
		Pictures:  filepath.Join(profile, "Pictures"),
		Videos:    filepath.Join(profile, "Videos"), // does not exist: diagnostic, not silence
		Music:     filepath.Join(profile, "Music"),  // does not exist either
		Roaming:   filepath.Join(profile, "AppData", "Roaming"),
		Local:     filepath.Join(profile, "AppData", "Local"),
		FontsDir:  filepath.Join(profile, "AppData", "Local", "Microsoft", "Windows", "Fonts"),
	}
	res := ScanMachine(f, map[string]bool{"files": true, "appData": true, "setup": true, "browserPrep": true},
		nil, nil, nil)

	paths := map[string]bool{}
	for _, it := range res.Items {
		paths[it.PackPath] = true
	}
	for _, want := range []string{
		"files/Documents/report.txt", // found in the REDIRECTED location
		"files/Desktop/todo.txt",     // found in the REDIRECTED location
		"files/Downloads/setup.exe",
		"files/Pictures/photo.jpg",
		"files/Projects/app/main.go", // top-level profile folder not on the fixed list
		"appData/Roaming/SomeApp/settings.json",
		"appData/Local/SomeApp/cache.db",
		"setup/git/.gitconfig",
		"setup/ssh/id_rsa",
		"setup/fonts/mine.ttf",
	} {
		if !paths[want] {
			t.Fatalf("missing %s in inventory: %v", want, paths)
		}
	}
	// AppData must not be double-counted through the files sweep.
	for p := range paths {
		if strings.HasPrefix(p, "files/AppData/") {
			t.Fatalf("AppData leaked into files category: %s", p)
		}
	}
	// Diagnostics: every enabled category has an entry; files
	// carries the two missing known folders as errors with paths,
	// not a silent zero.
	for _, cat := range []string{"files", "appData", "setup", "browserPrep"} {
		if _, ok := res.Diagnostics[cat]; !ok {
			t.Fatalf("no diagnostics entry for %s", cat)
		}
	}
	fd := res.Diagnostics["files"]
	if fd.Items == 0 {
		t.Fatal("files diagnostics report zero items")
	}
	var sawVideos, sawMusic bool
	for _, e := range fd.Errors {
		if e.Path == f.Videos {
			sawVideos = true
		}
		if e.Path == f.Music {
			sawMusic = true
		}
	}
	if !sawVideos || !sawMusic {
		t.Fatalf("missing-folder errors not in diagnostics: %+v", fd.Errors)
	}
	// browserPrep entry exists even though the caller has not merged
	// the profile payload yet.
	if res.Diagnostics["browserPrep"].Items != 0 {
		t.Fatal("browserPrep diag should start empty in ScanMachine")
	}
}

// A deliberately unreadable root (a broken symlink: stat always
// fails, even for root) must produce a diagnostic entry naming the
// path, while the category itself stays present with its other
// items. Nothing may vanish silently.
func TestScanMachineUnreadableRootDiagnostics(t *testing.T) {
	base := t.TempDir()
	profile := filepath.Join(base, "profile")
	write(t, filepath.Join(profile, "Documents", "a.txt"), "a")
	broken := filepath.Join(base, "broken-downloads")
	if err := os.Symlink(filepath.Join(base, "does-not-exist"), broken); err != nil {
		t.Fatal(err)
	}
	f := FolderSet{
		Profile:   profile,
		Documents: filepath.Join(profile, "Documents"),
		Desktop:   filepath.Join(profile, "Desktop"),
		Downloads: broken,
		Pictures:  filepath.Join(profile, "Pictures"),
		Videos:    filepath.Join(profile, "Videos"),
		Music:     filepath.Join(profile, "Music"),
	}
	res := ScanMachine(f, map[string]bool{"files": true}, nil, nil, nil)
	fd, ok := res.Diagnostics["files"]
	if !ok {
		t.Fatal("files category missing from diagnostics entirely")
	}
	found := false
	for _, e := range fd.Errors {
		if e.Path == broken && e.Error != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("broken root not reported in diagnostics: %+v", fd.Errors)
	}
	if res.Categories["files"] == 0 {
		t.Fatal("files category lost its readable items alongside the broken root")
	}
}

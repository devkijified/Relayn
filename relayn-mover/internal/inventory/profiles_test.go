package inventory

import (
	"path/filepath"
	"runtime"
	"testing"

	"relayn-mover/internal/model"
)

// A profile with no readable registry hive resolves to the
// standard layout under its root, and the source says so: the
// headless scan must never silently guess a profile's folders.
func TestProfileFoldersStandardLayout(t *testing.T) {
	dir := t.TempDir()
	fs, source := ProfileFolders(Profile{User: "alice", Dir: dir})
	if source != "standard" {
		t.Fatalf("source = %q, want standard", source)
	}
	if fs.Profile != dir {
		t.Fatalf("Profile = %q, want %q", fs.Profile, dir)
	}
	if fs.Documents != filepath.Join(dir, "Documents") {
		t.Fatalf("Documents = %q", fs.Documents)
	}
	if fs.Music != filepath.Join(dir, "Music") {
		t.Fatalf("Music = %q", fs.Music)
	}
	if fs.Roaming != filepath.Join(dir, "AppData", "Roaming") {
		t.Fatalf("Roaming = %q", fs.Roaming)
	}
	if fs.Local != filepath.Join(dir, "AppData", "Local") {
		t.Fatalf("Local = %q", fs.Local)
	}
}

// Off Windows, enumeration yields the current user's profile:
// the headless scan on a dev/test machine covers the person at
// the keyboard. (Windows enumeration reads ProfileList and is
// exercised on real machines.)
func TestEnumerateProfilesNonWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("registry enumeration is platform behaviour, not a fixture")
	}
	profiles := EnumerateProfiles()
	if len(profiles) != 1 {
		t.Fatalf("got %d profiles, want 1", len(profiles))
	}
	if profiles[0].Dir == "" || profiles[0].User == "" {
		t.Fatalf("profile = %+v, want user and dir set", profiles[0])
	}
}

// A headless multi-profile pack path restores exactly where the
// same file from an interactive scan restores: the destination
// converges the profiles into its own folders.
func TestMapRestoreStripsProfileNamespace(t *testing.T) {
	fs := testFS()
	namespaced, _, ok1 := MapRestore(fs, "", model.FileMeta{
		Path: "profiles/alice/files/Music/song.mp3", Category: "files"})
	plain, _, ok2 := MapRestore(fs, "", model.FileMeta{
		Path: "files/Music/song.mp3", Category: "files"})
	if !ok1 || !ok2 {
		t.Fatalf("placeable: namespaced=%v plain=%v", ok1, ok2)
	}
	if namespaced.Dest != plain.Dest {
		t.Fatalf("namespaced dest %q != plain dest %q", namespaced.Dest, plain.Dest)
	}
}

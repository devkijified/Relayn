package inventory

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fakeProfile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Network", "Cookies"), "cookie-db-bytes")
	writeFile(t, filepath.Join(dir, "History"), "history-db")
	writeFile(t, filepath.Join(dir, "Preferences"), "{}")
	writeFile(t, filepath.Join(dir, "Local Storage", "leveldb", "0001.log"), "ls-data")
	writeFile(t, filepath.Join(dir, "IndexedDB", "https_example.com_0.indexeddb.leveldb", "0001.log"), "idb")
	writeFile(t, filepath.Join(dir, "Bookmarks"), `{"roots":{"bookmark_bar":{"type":"folder","children":[
		{"type":"url","name":"Example","url":"https://example.com/home"},
		{"type":"folder","name":"Work","children":[{"type":"url","name":"Mail","url":"https://mail.example.com/inbox"}]}
	]},"other":{"type":"folder","children":[]},"synced":{"type":"folder","children":[]}}}`)
	writeFile(t, filepath.Join(dir, "Extensions", "abcdefgh12345678", "1.2.3", "manifest.json"),
		`{"name":"Test Ext","version":"1.2.3"}`)
	return dir
}

func TestBrowserScan(t *testing.T) {
	dir := fakeProfile(t)
	inv := BrowserScan(dir)
	names := map[string]bool{}
	for _, c := range inv.Components {
		names[c.Name] = true
		if c.Size <= 0 {
			t.Fatalf("component %s has no size", c.Name)
		}
	}
	for _, want := range []string{"cookies", "history", "bookmarksFile", "preferences", "localStorage", "indexedDB"} {
		if !names[want] {
			t.Fatalf("missing component %s (have %v)", want, names)
		}
	}
	if len(inv.Bookmarks) != 2 {
		t.Fatalf("bookmarks = %d, want 2", len(inv.Bookmarks))
	}
	if len(inv.Extensions) != 1 || inv.Extensions[0].Name != "Test Ext" || inv.Extensions[0].Version != "1.2.3" {
		t.Fatalf("extensions = %+v", inv.Extensions)
	}
}

func TestBrowserItems(t *testing.T) {
	dir := fakeProfile(t)
	items := BrowserItems(dir)
	if len(items) == 0 {
		t.Fatal("no browser items")
	}
	saw := map[string]bool{}
	for _, it := range items {
		if it.Category != "browserPrep" {
			t.Fatalf("category = %q", it.Category)
		}
		saw[it.PackPath] = true
	}
	for _, want := range []string{"browser/Network/Cookies", "browser/History", "browser/Bookmarks",
		"browser/Local Storage/leveldb/0001.log"} {
		if !saw[want] {
			t.Fatalf("missing pack path %s (have %v)", want, saw)
		}
	}
}

func TestBrowserScanMissingDir(t *testing.T) {
	inv := BrowserScan(filepath.Join(t.TempDir(), "nope"))
	if len(inv.Components) != 0 || len(inv.Notes) == 0 {
		t.Fatalf("missing dir should give empty inventory with a note, got %+v", inv)
	}
}

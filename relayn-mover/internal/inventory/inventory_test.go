package inventory

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanCategoriesExcludesAndSizes(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "files", "docs", "a.txt"), "hello")
	write(t, filepath.Join(root, "files", "Temp", "junk.bin"), "junkjunk")
	write(t, filepath.Join(root, "setup", ".gitconfig"), "cfg")
	res := Scan(root, map[string]bool{"files": true, "setup": true, "appData": false},
		nil, []string{"Temp", "Cache"})
	if res.TotalFiles != 2 {
		t.Fatalf("expected 2 files (Temp excluded), got %d: %+v", res.TotalFiles, res.Items)
	}
	if res.Categories["files"] != 5 || res.Categories["setup"] != 3 || res.TotalBytes != 8 {
		t.Fatalf("category sizes wrong: %+v", res.Categories)
	}
}

func TestScanCustomFolder(t *testing.T) {
	root := t.TempDir()
	custom := t.TempDir()
	write(t, filepath.Join(custom, "proj", "main.go"), "package main")
	res := Scan(root, map[string]bool{}, []string{custom}, nil)
	if res.TotalFiles != 1 || res.Items[0].Category != "custom" {
		t.Fatalf("custom folder scan wrong: %+v", res)
	}
}

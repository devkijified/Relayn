package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A manifest failure must name the file that caused it (pack path
// and disk path), and the progress callback must count files as
// they are hashed: both are load-bearing for a 20,000-file real
// selection, where a bare OS error or a frozen packing phase reads
// as "nothing is happening".
func TestBuildManifestProgressNamesBadFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.txt")
	if err := os.WriteFile(good, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []SourceFile{
		{DiskPath: good, PackPath: "documents/good.txt", Category: "documents", Size: 5},
		{DiskPath: filepath.Join(dir, "gone.txt"), PackPath: "documents/gone.txt", Category: "documents", Size: 5},
	}
	_, err := BuildManifestProgress("m1", "n", "src", files, 4, 64, nil)
	if err == nil {
		t.Fatal("expected an error for the missing file")
	}
	if !strings.Contains(err.Error(), "documents/gone.txt") {
		t.Errorf("error does not name the pack path: %v", err)
	}
	if !strings.Contains(err.Error(), "gone.txt") {
		t.Errorf("error does not name the disk path: %v", err)
	}
}

func TestBuildManifestProgressCountsFiles(t *testing.T) {
	dir := t.TempDir()
	var files []SourceFile
	for i, name := range []string{"a.bin", "b.bin", "c.bin"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, SourceFile{
			DiskPath: p, PackPath: "documents/" + name,
			Category: "documents", Size: 10,
		})
		_ = i
	}
	var seen [][2]int
	var lastPath string
	m, err := BuildManifestProgress("m1", "n", "src", files, 4, 64,
		func(done, total int, packPath string) {
			seen = append(seen, [2]int{done, total})
			lastPath = packPath
		})
	if err != nil {
		t.Fatal(err)
	}
	if m.TotalFiles != 3 {
		t.Errorf("TotalFiles = %d, want 3", m.TotalFiles)
	}
	if len(seen) != 3 || seen[2] != [2]int{3, 3} || lastPath != "documents/c.bin" {
		t.Errorf("progress callbacks = %v, last %q", seen, lastPath)
	}
}

package main

// The planted-build reader and the comparison rule
// (buildstamp.go), pinned: the reader must find the real
// stamp inside a synthetic binary that also carries a decoy,
// must answer empty on garbage, on a tie and on a missing
// file, and the rule must prefer stamps when both sides have
// one and fall back to size only when a stamp is unreadable.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractPlantedStampReadsTheRealStamp(t *testing.T) {
	raw := []byte("MZ filler 202501010000 decoy bytes ")
	for i := 0; i < 3; i++ {
		raw = append(raw, []byte("xx202610311341yy")...)
	}
	raw = append(raw, []byte(" tail 202501010000")...)
	dir := t.TempDir()
	p := filepath.Join(dir, "RelaynHost.exe")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := extractPlantedStamp(p); got != "202610311341" {
		t.Fatalf("extractPlantedStamp = %q, want the frequent candidate 202610311341", got)
	}
}

func TestExtractPlantedStampEmptyOnGarbage(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "RelaynHost.exe")
	if err := os.WriteFile(p, []byte("no digits worth reading here, 12345 and a short 2026 run"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := extractPlantedStamp(p); got != "" {
		t.Fatalf("extractPlantedStamp on garbage = %q, want empty", got)
	}
	if got := extractPlantedStamp(filepath.Join(dir, "missing.exe")); got != "" {
		t.Fatalf("extractPlantedStamp on a missing file = %q, want empty", got)
	}
}

func TestExtractPlantedStampEmptyOnATie(t *testing.T) {
	raw := []byte("202610311341 202610311341 202602020202 202602020202")
	dir := t.TempDir()
	p := filepath.Join(dir, "RelaynHost.exe")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := extractPlantedStamp(p); got != "" {
		t.Fatalf("extractPlantedStamp on a tie = %q, want empty (no candidate is the stamp)", got)
	}
}

func TestBuildIsNewerPrefersStamps(t *testing.T) {
	cases := []struct {
		name                    string
		selfStamp, plantedStamp string
		selfSize, plantedSize   int64
		want                    bool
	}{
		{"newer stamp", "202610311341", "202610310806", 100, 90, true},
		{"older stamp", "202610310806", "202610311341", 100, 90, false},
		{"same stamp, sizes differ: the stamp rules", "202610311341", "202610311341", 100, 90, false},
		{"self stamp unreadable, sizes differ", "", "202610311341", 100, 90, true},
		{"planted stamp unreadable, sizes differ", "202610311341", "", 100, 90, true},
		{"neither stamp, same size: same build", "", "", 100, 100, false},
		{"planted stamp unreadable, same size: same build", "202610311341", "", 100, 100, false},
	}
	for _, c := range cases {
		if got := buildIsNewer(c.selfStamp, c.selfSize, c.plantedStamp, c.plantedSize); got != c.want {
			t.Errorf("%s: buildIsNewer(%q, %d, %q, %d) = %v, want %v", c.name, c.selfStamp, c.selfSize, c.plantedStamp, c.plantedSize, got, c.want)
		}
	}
}

func TestSelfNewerThanPlantedFileComparesThisBuild(t *testing.T) {
	old := buildStamp
	defer func() { buildStamp = old }()
	buildStamp = "202610311341"
	dir := t.TempDir()

	writePlanted := func(name, stamp string) string {
		raw := []byte("filler ")
		for i := 0; i < 3; i++ {
			raw = append(raw, []byte("xx"+stamp+"yy")...)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	newer, err := selfNewerThanPlantedFile(writePlanted("older.exe", "202610310806"))
	if err != nil || !newer {
		t.Fatalf("against an older stamped plant: newer %v, err %v; want true, nil", newer, err)
	}
	newer, err = selfNewerThanPlantedFile(writePlanted("same.exe", "202610311341"))
	if err != nil || newer {
		t.Fatalf("against a same-stamp plant of a different size: newer %v, err %v; want false, nil (the stamp rules)", newer, err)
	}
	if _, err := selfNewerThanPlantedFile(filepath.Join(dir, "missing.exe")); err == nil {
		t.Fatal("a missing planted file must error: the comparison could not be made")
	}
}

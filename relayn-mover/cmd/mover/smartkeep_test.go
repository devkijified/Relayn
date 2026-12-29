package main

// Smart Keep scorer guards: the scanner flags files worth an
// admin's attention and stays silent on noise. Rules live in
// smartkeep.go; the fixtures below pin each signal, each
// exclusion, the threshold, the ordering and the cap.

import (
	"fmt"
	"testing"
	"time"
)

var smartKeepNow = time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC).UnixMilli()

func smartKeepDaysAgo(days int) int64 {
	return smartKeepNow - int64(days)*24*60*60*1000
}

func smartKeepReasonsContain(reasons []string, want string) bool {
	for _, r := range reasons {
		if r == want {
			return true
		}
	}
	return false
}

func TestSmartKeepFlagsRecentDesktopDocx(t *testing.T) {
	items := scoreSmartKeep([]smartKeepEntry{
		{PackPath: "files/Desktop/Report.docx", Size: 5000, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
	}, smartKeepNow)
	if len(items) != 1 {
		t.Fatalf("recent Desktop docx must flag, got %d items", len(items))
	}
	it := items[0]
	if it.Name != "Report.docx" || it.Score != 8 {
		t.Fatalf("unexpected item: %+v", it)
	}
	for _, want := range []string{"Work file", "Kept on the Desktop", "Worked on recently"} {
		if !smartKeepReasonsContain(it.Reasons, want) {
			t.Errorf("missing reason %q in %v", want, it.Reasons)
		}
	}
}

func TestSmartKeepNeverFlagsNoise(t *testing.T) {
	entries := []smartKeepEntry{
		// Old AppData log: excluded by area and by junk extension.
		{PackPath: "files/Users/Ann/AppData/Local/App/debug.log", Size: 9000, ModTime: smartKeepDaysAgo(120), Availability: "waiting"},
		// Already held: nothing left to decide.
		{PackPath: "files/Desktop/Report.docx", Size: 5000, ModTime: smartKeepDaysAgo(1), Availability: "available"},
		// System noise on the Desktop itself.
		{PackPath: "files/Desktop/desktop.ini", Size: 400, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
		{PackPath: "files/Desktop/Thumbs.db", Size: 4000, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
		// A shortcut is a pointer, not a file worth keeping.
		{PackPath: "files/Desktop/App.lnk", Size: 1200, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
		// Staged setup area never flags.
		{PackPath: "setup/wallpaper/photo.jpg", Size: 3000000, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
		// Empty and half-downloaded files never flag.
		{PackPath: "files/Documents/Empty.pdf", Size: 0, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
		{PackPath: "files/Downloads/Big.crdownload", Size: 9000000, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
		{PackPath: "files/Documents/Notes.tmp", Size: 9000, ModTime: smartKeepDaysAgo(1), Availability: "waiting"},
	}
	if items := scoreSmartKeep(entries, smartKeepNow); len(items) != 0 {
		t.Fatalf("noise must never flag, got %+v", items)
	}
}

func TestSmartKeepOldPhotoInPicturesFlags(t *testing.T) {
	// 89 days old: media weight + the 90-day recency tier + the
	// size weight reach the threshold exactly.
	items := scoreSmartKeep([]smartKeepEntry{
		{PackPath: "files/Pictures/Holiday.jpg", Size: 3 * 1024 * 1024, ModTime: smartKeepDaysAgo(89), Availability: "waiting"},
	}, smartKeepNow)
	if len(items) != 1 {
		t.Fatalf("old Pictures photo must flag, got %d items", len(items))
	}
	it := items[0]
	if it.Score != 4 {
		t.Fatalf("photo score = %d, want 4 (%+v)", it.Score, it)
	}
	for _, want := range []string{"Photo or video", "Worked on recently"} {
		if !smartKeepReasonsContain(it.Reasons, want) {
			t.Errorf("missing reason %q in %v", want, it.Reasons)
		}
	}
	// A fresher photo flags on media + recency alone.
	items = scoreSmartKeep([]smartKeepEntry{
		{PackPath: "files/Pictures/New.png", Size: 2000, ModTime: smartKeepDaysAgo(20), Availability: "waiting"},
	}, smartKeepNow)
	if len(items) != 1 || items[0].Score != 4 {
		t.Fatalf("20-day photo must flag at score 4, got %+v", items)
	}
}

func TestSmartKeepThresholdBoundary(t *testing.T) {
	// Score 3 stays home: an old work file outside the kept
	// areas, untouched for 100 days, small.
	items := scoreSmartKeep([]smartKeepEntry{
		{PackPath: "files/Downloads/Old.pdf", Size: 4000, ModTime: smartKeepDaysAgo(100), Availability: "waiting"},
	}, smartKeepNow)
	if len(items) != 0 {
		t.Fatalf("score-3 file must not flag, got %+v", items)
	}
	// Score 4 flags: same file kept in Documents.
	items = scoreSmartKeep([]smartKeepEntry{
		{PackPath: "files/Documents/Old.pdf", Size: 2 * 1024 * 1024, ModTime: smartKeepDaysAgo(100), Availability: "waiting"},
	}, smartKeepNow)
	if len(items) != 1 || items[0].Score != 6 {
		t.Fatalf("Documents pdf must flag at score 6, got %+v", items)
	}
	if !smartKeepReasonsContain(items[0].Reasons, "Kept in Documents") {
		t.Errorf("missing Documents reason in %v", items[0].Reasons)
	}
}

func TestSmartKeepSecondsShapedModTimeStillScores(t *testing.T) {
	// A host that reported modTime in seconds: the recency
	// signal must still fire (normalised in the scorer).
	sec := smartKeepDaysAgo(2) / 1000
	items := scoreSmartKeep([]smartKeepEntry{
		{PackPath: "files/Desktop/Notes.txt", Size: 3000, ModTime: sec, Availability: "waiting"},
	}, smartKeepNow)
	if len(items) != 1 {
		t.Fatalf("seconds-shaped modTime must still flag, got %d items", len(items))
	}
	if items[0].ModTime != sec*1000 {
		t.Errorf("item modTime = %d, want normalised %d", items[0].ModTime, sec*1000)
	}
	if !smartKeepReasonsContain(items[0].Reasons, "Worked on recently") {
		t.Errorf("missing recency reason in %v", items[0].Reasons)
	}
}

func TestSmartKeepOrderingAndCap(t *testing.T) {
	entries := []smartKeepEntry{}
	// One score-9 standout: recent Desktop docx over 1 MiB.
	entries = append(entries, smartKeepEntry{
		PackPath: "files/Desktop/Standout.docx", Size: 2 * 1024 * 1024,
		ModTime: smartKeepDaysAgo(3), Availability: "waiting",
	})
	// 60 score-8 files with increasing age (1..60 hours old).
	for i := 0; i < 60; i++ {
		entries = append(entries, smartKeepEntry{
			PackPath:     fmt.Sprintf("files/Desktop/File%02d.txt", i),
			Size:         3000,
			ModTime:      smartKeepNow - int64(i+1)*60*60*1000,
			Availability: "waiting",
		})
	}
	items := scoreSmartKeep(entries, smartKeepNow)
	if len(items) != smartKeepCap {
		t.Fatalf("cap: got %d items, want %d", len(items), smartKeepCap)
	}
	if items[0].Name != "Standout.docx" || items[0].Score != 9 {
		t.Fatalf("highest score must lead, got %+v", items[0])
	}
	for i := 1; i < len(items); i++ {
		if items[i-1].Score < items[i].Score {
			t.Fatalf("scores must descend: %+v before %+v", items[i-1], items[i])
		}
		if items[i-1].Score == items[i].Score && items[i-1].ModTime < items[i].ModTime {
			t.Fatalf("equal scores must order newest first: %+v before %+v", items[i-1], items[i])
		}
	}
}

package main

// Smart Keep: Access Computer's own scanner over the machine's
// standing catalog. It flags files that look worth keeping (work
// files, things kept on the Desktop or in Documents, recent work,
// photos and videos, archives) and leaves the decision to the
// admin, file by file. The scorer is pure and local: it reads
// catalog entries the cloud already holds and never touches the
// source machine.

import (
	"path"
	"sort"
	"strings"
)

// smartKeepEntry is one catalog row as the cloud catalog route
// returns it (packPath, size, modTime, availability).
type smartKeepEntry struct {
	PackPath     string `json:"packPath"`
	Size         int64  `json:"size"`
	ModTime      int64  `json:"modTime"` // ms epoch (see normalizeSmartKeepModTime)
	Availability string `json:"availability"`
}

// smartKeepItem is one flagged file in the Smart Keep response.
type smartKeepItem struct {
	PackPath     string   `json:"packPath"`
	Name         string   `json:"name"`
	Size         int64    `json:"size"`
	ModTime      int64    `json:"modTime"`
	Availability string   `json:"availability"`
	Score        int      `json:"score"`
	Reasons      []string `json:"reasons"`
}

const smartKeepThreshold = 4
const smartKeepCap = 50

var smartKeepJunkExts = map[string]bool{
	".tmp": true, ".temp": true, ".log": true, ".cache": true,
	".crdownload": true, ".part": true,
}

var smartKeepWorkExts = map[string]bool{
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true,
	".ppt": true, ".pptx": true, ".pdf": true, ".txt": true,
	".rtf": true, ".odt": true, ".csv": true, ".md": true,
}

var smartKeepMediaExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".heic": true,
	".webp": true, ".gif": true, ".mp4": true, ".mov": true,
	".mkv": true,
}

var smartKeepArchiveExts = map[string]bool{
	".zip": true, ".rar": true, ".7z": true, ".tar": true, ".gz": true,
}

// normalizeSmartKeepModTime returns the entry modTime in ms
// epoch. Hosts have reported both shapes over time: a value that
// reads as seconds (far below any real ms stamp for this era) is
// scaled up; a genuine ms stamp passes through untouched.
func normalizeSmartKeepModTime(mt int64) int64 {
	if mt > 0 && mt < 100_000_000_000 {
		return mt * 1000
	}
	return mt
}

// scoreSmartKeep flags the entries worth an admin's attention.
// now is ms epoch. Files already held, empty files, downloads in
// progress, system noise and the staged setup area never flag.
func scoreSmartKeep(entries []smartKeepEntry, now int64) []smartKeepItem {
	items := []smartKeepItem{}
	const dayMs = int64(24 * 60 * 60 * 1000)
	for _, e := range entries {
		packPath := strings.TrimSpace(e.PackPath)
		if packPath == "" || e.Size <= 0 {
			continue
		}
		if e.Availability == "available" {
			continue // already held; nothing to decide
		}
		if strings.HasPrefix(packPath, "setup/") {
			continue
		}
		if strings.Contains(packPath, "/AppData/") {
			continue
		}
		base := path.Base(packPath)
		lowBase := strings.ToLower(base)
		if lowBase == "desktop.ini" || lowBase == "thumbs.db" {
			continue
		}
		ext := strings.ToLower(path.Ext(base))
		if ext == ".lnk" || smartKeepJunkExts[ext] {
			continue
		}
		score := 0
		reasons := []string{}
		if smartKeepWorkExts[ext] {
			score += 3
			reasons = append(reasons, "Work file")
		}
		if strings.HasPrefix(packPath, "files/Desktop/") {
			score += 2
			reasons = append(reasons, "Kept on the Desktop")
		} else if strings.HasPrefix(packPath, "files/Documents/") {
			score += 2
			reasons = append(reasons, "Kept in Documents")
		}
		mt := normalizeSmartKeepModTime(e.ModTime)
		if mt > 0 {
			age := now - mt
			if age < 0 {
				age = 0
			}
			switch {
			case age <= 7*dayMs:
				score += 3
				reasons = append(reasons, "Worked on recently")
			case age <= 30*dayMs:
				score += 2
				reasons = append(reasons, "Worked on recently")
			case age <= 90*dayMs:
				score += 1
				reasons = append(reasons, "Worked on recently")
			}
		}
		if smartKeepMediaExts[ext] {
			score += 2
			reasons = append(reasons, "Photo or video")
		}
		if smartKeepArchiveExts[ext] {
			score += 1
			reasons = append(reasons, "Archive")
		}
		if e.Size >= 1024*1024 {
			score += 1 // silent weight: a real amount of data
		}
		if score < smartKeepThreshold {
			continue
		}
		items = append(items, smartKeepItem{
			PackPath:     packPath,
			Name:         base,
			Size:         e.Size,
			ModTime:      mt,
			Availability: e.Availability,
			Score:        score,
			Reasons:      reasons,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		return items[i].ModTime > items[j].ModTime
	})
	if len(items) > smartKeepCap {
		items = items[:smartKeepCap]
	}
	return items
}

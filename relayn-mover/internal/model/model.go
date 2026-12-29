// Package model holds the shared data types for Relayn Mover:
// manifests, chunks, moves, presence and import reports.
package model

// ChunkMeta describes one transfer chunk of a file.
type ChunkMeta struct {
	Index  int    `json:"index"` // global chunk index inside the pack
	Path   string `json:"path"`  // pack-relative file path this chunk belongs to
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"` // plaintext size
	SHA256 string `json:"sha256"`
}

// FileMeta describes one file in the pack.
type FileMeta struct {
	Path     string `json:"path"` // <category>/<relpath>, forward slashes
	Category string `json:"category"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Chunks   int    `json:"chunks"`
	// ModTime is the file's modification time on the source
	// machine, unix seconds, recorded at pack time so the Admin
	// can stamp the restored file with its real age instead of
	// the moment of import. Zero (and absent in manifests
	// packed before this field existed) means no recorded
	// time: the file imports exactly as before, with no
	// timestamp restore attempted.
	ModTime int64 `json:"modTime,omitempty"`
}

// Bookmark is one entry of the browser inventory.
type Bookmark struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// ExtensionInfo is one installed browser extension, from its
// on-disk manifest (inventory only; extensions reinstall from the
// browser's own store/sync on the destination).
type ExtensionInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// BrowserComponent is one piece of the browser payload with its size.
type BrowserComponent struct {
	Name string `json:"name"` // cookies, localStorage, indexedDB, history, bookmarksFile, preferences
	Path string `json:"path"` // pack path prefix or file
	Size int64  `json:"size"`
}

// BrowserInventory describes the browser state found on the source:
// the Relayn browser layer's payload (cookies, per-origin
// localStorage, IndexedDB snapshots, history) travels as the
// "browserPrep" category of the pack; this inventory (bookmarks,
// installed extensions, component sizes) rides in the manifest.
type BrowserInventory struct {
	ProfileDir string             `json:"profileDir"`
	Components []BrowserComponent `json:"components"`
	Bookmarks  []Bookmark         `json:"bookmarks"`
	Extensions []ExtensionInfo    `json:"extensions"`
	// OpenTabs is filled only where the Relayn browser layer can see
	// live tabs (the extension); a disk-only scan leaves it empty
	// and says so in Notes.
	OpenTabs []string `json:"openTabs,omitempty"`
	Notes    []string `json:"notes,omitempty"`
}

// OriginReport is one origin's restore outcome, in the style of
// Relayn's restore diagnostics: exactly what restored, what failed,
// and why, never a blanket "browser restored".
type OriginReport struct {
	Origin string `json:"origin"`
	Status string `json:"status"` // restored, inventory-only, failed
	Detail string `json:"detail,omitempty"`
}

// ContinuityReport is the iPhone-transfer standard made visible:
// after an import, everything is either "ready now" (restored in
// place at its original relative path, working) or on the smallest
// possible "needs your attention" list, each with its reason. The
// design target is zero avoidable manual steps: needs-attention is
// only for what is imposed from outside (service-forced
// reauthentication, licence or hardware binding, drivers, Windows
// activation) or not yet automated in this phase, and it says which.
type ContinuityReport struct {
	ReadyNow       []ReportEntry `json:"readyNow"`
	NeedsAttention []ReportEntry `json:"needsAttention"`
	// RestoredTo names, per pack-path group (Path, e.g.
	// "files/Music"), the actual absolute root on this machine
	// the group's files were restored to (Reason).
	RestoredTo []ReportEntry `json:"restoredTo,omitempty"`
	Notes      []string      `json:"notes,omitempty"`
}

// BrowserReport is the distinct Browser section of the import
// report: component outcomes plus per-origin outcomes plus the
// standing limitations, stated on every report.
type BrowserReport struct {
	Components []ReportEntry  `json:"components"`
	Failed     []ReportEntry  `json:"failed"`
	Origins    []OriginReport `json:"origins"`
	Notes      []string       `json:"notes,omitempty"`
}

// Manifest is the full pack description. It is the verification contract:
// the Admin build restores against it and hashes every restored file.
type Manifest struct {
	MoveID     string            `json:"moveId"`
	Name       string            `json:"name"`
	SourceName string            `json:"sourceName"`
	CreatedAt  string            `json:"createdAt"`
	Categories map[string]int64  `json:"categories"` // category -> total plaintext bytes
	Files      []FileMeta        `json:"files"`
	Chunks     []ChunkMeta       `json:"chunks"`
	TotalBytes int64             `json:"totalBytes"`
	TotalFiles int               `json:"totalFiles"`
	Browser    *BrowserInventory `json:"browser,omitempty"`
}

// MoveMeta is what the cloud stores and the Admin inbox lists.
type MoveMeta struct {
	MoveID     string `json:"moveId"`
	Account    string `json:"account"`
	MoverName  string `json:"moverName"`
	Name       string `json:"name"`
	TotalBytes int64  `json:"totalBytes"`
	TotalFiles int    `json:"totalFiles"`
	Chunks     int    `json:"chunks"`
	Status     string `json:"status"` // announced, sending, sent
	CreatedAt  string `json:"createdAt"`
}

// Machine is a presence record registered with the cloud.
type Machine struct {
	Account string `json:"account"`
	Role    string `json:"role"`
	Name    string `json:"name"`
	Address string `json:"address"` // peer base URL, e.g. http://100.64.0.2:8766
}

// Selection is what the owner ticks: empty categories+paths means "all that
// was packed" at import time, and "all inventoried" at pack time when
// All is true.
type Selection struct {
	All        bool     `json:"all"`
	Categories []string `json:"categories"`
	Paths      []string `json:"paths"`
}

// Selected reports whether a pack file is inside the selection.
func (s Selection) Selected(f FileMeta) bool {
	if s.All {
		return true
	}
	for _, c := range s.Categories {
		if f.Category == c {
			return true
		}
	}
	for _, p := range s.Paths {
		if f.Path == p {
			return true
		}
	}
	return false
}

// ReportEntry is one line of the import report.
type ReportEntry struct {
	Path   string `json:"path"`
	Reason string `json:"reason,omitempty"`
}

// Report is the post-import verification report.
type Report struct {
	MoveID     string            `json:"moveId"`
	At         string            `json:"at"`
	Moved      []ReportEntry     `json:"moved"`
	Skipped    []ReportEntry     `json:"skipped"`
	Failed     []ReportEntry     `json:"failed"`
	// Unplaced files could not be restored in place because their
	// target folder could not be resolved on this machine. They
	// were NOT written anywhere and were NOT marked imported, so a
	// later import can place them once the target exists.
	Unplaced   []ReportEntry     `json:"unplaced,omitempty"`
	// Reimport is true when this import restored files of a move
	// that had already been imported before.
	Reimport   bool              `json:"reimport,omitempty"`
	TotalFiles int               `json:"totalFiles"`
	Verified   bool              `json:"verified"` // true when no hash failures occurred
	Notes      []string          `json:"notes,omitempty"`
	Browser    *BrowserReport    `json:"browser,omitempty"`
	Continuity *ContinuityReport `json:"continuity,omitempty"`
}

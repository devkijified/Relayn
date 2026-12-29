// Package inventory scans the Mover machine's source tree.
//
// Two scan shapes share this package:
//
//   - Scan (fixture layout): the source root holds one subfolder per
//     category. This is the layout tests stage and an owner can stage
//     by hand; pack paths are <category>/<relpath>.
//   - ScanMachine (real laptop): categories resolve to the machine's
//     actual locations (known folders, AppData, setup items) via the
//     FolderSet in folders.go; pack paths stay <category>/...
//
// Either way the scan is read-only: it never writes to the source.
//
// Diagnostics rule: a scan NEVER drops a category or a root
// silently. Every enabled category gets a CategoryDiag entry with
// the roots scanned, the item/byte counts, and every scan error with
// its path, so the UI and the log can say exactly what happened.
package inventory

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"relayn-mover/internal/pack"
)

// Item is one inventoried file.
type Item struct {
	DiskPath string `json:"-"`
	PackPath string `json:"path"`
	Category string `json:"category"`
	Size     int64  `json:"size"`
}

// ScanError is one thing that went wrong while scanning, with the
// path it happened at. Diagnostics carry these instead of the scan
// swallowing errors.
type ScanError struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// CategoryDiag is the per-category scan report: roots tried, what
// was found, and every error encountered.
type CategoryDiag struct {
	Category string      `json:"category"`
	Roots    []string    `json:"roots"`
	Items    int         `json:"items"`
	Bytes    int64       `json:"bytes"`
	Errors   []ScanError `json:"errors"`
}

// Result is a full inventory scan.
type Result struct {
	Items       []Item                   `json:"items"`
	Categories  map[string]int64         `json:"categories"`
	Diagnostics map[string]*CategoryDiag `json:"diagnostics"`
	TotalBytes  int64                    `json:"totalBytes"`
	TotalFiles  int                      `json:"totalFiles"`
}

func newResult() Result {
	return Result{
		Items:       []Item{},
		Categories:  map[string]int64{},
		Diagnostics: map[string]*CategoryDiag{},
	}
}

// Diag returns the diagnostics entry for a category, creating it on
// first use. Every enabled category ends up with an entry, even at
// zero items.
func (r *Result) Diag(cat string) *CategoryDiag {
	d, ok := r.Diagnostics[cat]
	if !ok {
		d = &CategoryDiag{Category: cat, Roots: []string{}, Errors: []ScanError{}}
		r.Diagnostics[cat] = d
	}
	return d
}

// adder returns the add function for one category: it appends the
// item and keeps totals and diagnostics in step.
func (r *Result) adder(cat string) func(diskPath, packPath string, size int64) {
	return func(diskPath, packPath string, size int64) {
		r.Items = append(r.Items, Item{DiskPath: diskPath, PackPath: packPath, Category: cat, Size: size})
		r.Categories[cat] += size
		r.TotalBytes += size
		d := r.Diag(cat)
		d.Items++
		d.Bytes += size
	}
}

// Finish sorts the items and fixes the totals. Callers that append
// items after a scan (the browser payload merge in cmd/mover) call
// it again when they are done.
func (r *Result) Finish() {
	sort.Slice(r.Items, func(i, j int) bool { return r.Items[i].PackPath < r.Items[j].PackPath })
	r.TotalFiles = len(r.Items)
}

// Scan walks the fixture layout: one subfolder of sourceRoot per
// enabled category, plus the custom folders.
func Scan(sourceRoot string, categories map[string]bool, customFolders, excludePatterns []string) Result {
	res := newResult()
	for cat, on := range categories {
		if !on {
			continue
		}
		diag := res.Diag(cat)
		if cat == "browserPrep" {
			// browserPrep's canonical source is the Chrome profile,
			// resolved and merged by the caller (cmd/mover). A
			// fixture folder of the same name is honoured when it
			// exists; its absence is not an error, so no diagnostic
			// error is recorded here. The caller fills this entry
			// with the profile root, counts, or a not-found error.
			root := filepath.Join(sourceRoot, cat)
			if st, err := os.Stat(root); err == nil && st.IsDir() {
				scanRoot(root, cat, excludePatterns, diag, res.adder(cat))
			}
			continue
		}
		scanRoot(filepath.Join(sourceRoot, cat), cat, excludePatterns, diag, res.adder(cat))
	}
	res.scanCustom(customFolders, excludePatterns)
	res.Finish()
	return res
}

// scanCustom inventories the owner-configured custom folders under
// the "custom" category. Shared by both scan shapes.
func (r *Result) scanCustom(customFolders, excludePatterns []string) {
	if len(customFolders) == 0 {
		return
	}
	diag := r.Diag("custom")
	for _, folder := range customFolders {
		abs, err := filepath.Abs(folder)
		if err != nil {
			diag.Errors = append(diag.Errors, ScanError{Path: folder, Error: err.Error()})
			continue
		}
		scanRoot(abs, "custom/"+filepath.Base(abs), excludePatterns, diag, r.adder("custom"))
	}
}

// scanRoot inventories one root (a directory tree or a single file)
// under a pack prefix, recording every problem in diag instead of
// dropping it silently. An empty root is a resolution failure and is
// recorded as one.
func scanRoot(root, packPrefix string, excludePatterns []string, diag *CategoryDiag, add func(diskPath, packPath string, size int64)) {
	if root == "" {
		diag.Errors = append(diag.Errors, ScanError{
			Path:  packPrefix,
			Error: "folder could not be resolved on this machine",
		})
		return
	}
	diag.Roots = append(diag.Roots, root)
	info, err := os.Stat(root)
	if err != nil {
		diag.Errors = append(diag.Errors, ScanError{Path: root, Error: err.Error()})
		return
	}
	if !info.IsDir() {
		if info.Mode().IsRegular() {
			add(root, packPrefix+"/"+info.Name(), info.Size())
		}
		return
	}
	walkTree(root, excludePatterns,
		func(p string, e error) {
			diag.Errors = append(diag.Errors, ScanError{Path: p, Error: e.Error()})
		},
		func(diskPath string, size int64) {
			rel, err := filepath.Rel(root, diskPath)
			if err != nil {
				return
			}
			add(diskPath, packPrefix+"/"+filepath.ToSlash(rel), size)
		})
}

// walkTree walks a directory tree, honouring the exclude patterns
// and reporting per-path errors to onErr (nil means ignore, used by
// the browser payload walk where BrowserItems has its own contract).
func walkTree(root string, excludePatterns []string, onErr func(string, error), fn func(string, int64)) {
	_ = filepath.Walk(root, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			if onErr != nil {
				onErr(path, err)
			}
			if fi != nil && fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if excluded(path, excludePatterns) {
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if fi.Mode().IsRegular() {
			fn(path, fi.Size())
		}
		return nil
	})
}

func walk(root string, excludePatterns []string, fn func(string, int64)) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return
	}
	walkTree(root, excludePatterns, nil, fn)
}

func excluded(path string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(path), "/") {
		for _, p := range patterns {
			if p != "" && strings.Contains(strings.ToLower(seg), strings.ToLower(p)) {
				return true
			}
		}
	}
	return false
}

// SourceFiles converts inventory items into pack source files.
func SourceFiles(items []Item) []pack.SourceFile {
	out := make([]pack.SourceFile, 0, len(items))
	for _, it := range items {
		out = append(out, pack.SourceFile{
			DiskPath: it.DiskPath, PackPath: it.PackPath, Category: it.Category, Size: it.Size,
		})
	}
	return out
}

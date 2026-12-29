package main

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"relayn-mover/internal/inventory"
)

// Lazy inventory browsing: the selection screen must open fast and
// expand instantly even when the inventory holds hundreds of
// thousands of files. Shipping the whole item list to the page and
// rendering one DOM row per file (the old shape) made the appData
// group take seconds to open on a real laptop. Instead the page
// loads a summary (per-group counts and sizes, diagnostics) and
// fetches each folder level on demand through the endpoints here:
//
//   GET /api/inventory/summary  totals + group aggregates
//   GET /api/inventory/browse   children of one pack-path prefix,
//                               folders aggregated, paged
//   GET /api/inventory/paths    every file path under a prefix
//                               (the page expands ticked folders
//                               into the start payload with it)
//
// The tree index is built from ONE scan and cached for the life of
// the process. That matches the page's snapshot semantics (the old
// page also held the scan it loaded with), and a move never relies
// on it: buildJobManifest always rescans before packing.

// invGroup is one top-level group of the selection screen: a whole
// category, or one top folder inside files (files/Documents, ...).
// A group key can also BE one file (a file sitting directly under
// files/): then File is set and Size carries that file's size, so
// the page can render it without a browse round trip.
type invGroup struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Category string `json:"category"`
	Count    int    `json:"count"`
	Bytes    int64  `json:"bytes"`
	File     bool   `json:"file,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

type invSummary struct {
	TotalBytes  int64                              `json:"totalBytes"`
	TotalFiles  int                                `json:"totalFiles"`
	Groups      []invGroup                         `json:"groups"`
	Diagnostics map[string]*inventory.CategoryDiag `json:"diagnostics"`
}

// browseNode is one directory prefix of the pack-path tree. Count
// and Bytes aggregate the whole subtree; Files holds only the files
// directly at this level.
type browseNode struct {
	Path  string
	Count int
	Bytes int64

	// diskDir is this folder's directory on disk, derived from
	// the first file under it while the index is built (pack path
	// segments correspond to the trailing disk path segments in
	// every scan shape). The files door stats it for the folder's
	// own modification time; it is never rendered.
	diskDir string

	folders []*browseNode
	byName  map[string]*browseNode
	files   []inventory.Item
}

// diskDirFor ascends diskPath (a file) by asc directories.
func diskDirFor(diskPath string, asc int) string {
	d := filepath.Dir(diskPath)
	for i := 0; i < asc; i++ {
		d = filepath.Dir(d)
	}
	return d
}

type browseIndex struct {
	root   *browseNode
	nodes  map[string]*browseNode
	byPath map[string]inventory.Item
	groups []invGroup
	diag   map[string]*inventory.CategoryDiag
	total  int
	bytes  int64
}

func groupKeyOf(it inventory.Item) (key, label string) {
	if it.Category == "files" {
		segs := strings.SplitN(it.PackPath, "/", 3)
		if len(segs) >= 2 && segs[1] != "" {
			return "files/" + segs[1], "files / " + segs[1]
		}
	}
	return it.Category, it.Category
}

func buildBrowseIndex(res inventory.Result) *browseIndex {
	root := &browseNode{Path: "", byName: map[string]*browseNode{}}
	idx := &browseIndex{
		root:   root,
		nodes:  map[string]*browseNode{"": root},
		byPath: map[string]inventory.Item{},
		diag:   res.Diagnostics,
		total:  res.TotalFiles,
		bytes:  res.TotalBytes,
	}
	groupPos := map[string]int{}
	addGroup := func(key, label, cat string, size int64) {
		if pos, ok := groupPos[key]; ok {
			idx.groups[pos].Count++
			idx.groups[pos].Bytes += size
			return
		}
		groupPos[key] = len(idx.groups)
		idx.groups = append(idx.groups, invGroup{Key: key, Label: label, Category: cat, Count: 1, Bytes: size})
	}
	for _, it := range res.Items {
		idx.byPath[it.PackPath] = it
		key, label := groupKeyOf(it)
		addGroup(key, label, it.Category, it.Size)
		segs := strings.Split(it.PackPath, "/")
		parent := root
		for i := 0; i < len(segs)-1; i++ {
			name := segs[i]
			child, ok := parent.byName[name]
			if !ok {
				p := name
				if parent.Path != "" {
					p = parent.Path + "/" + name
				}
				child = &browseNode{Path: p, byName: map[string]*browseNode{}}
				parent.byName[name] = child
				parent.folders = append(parent.folders, child)
				idx.nodes[p] = child
			}
			if child.diskDir == "" && it.DiskPath != "" {
				// This node is the folder len(segs)-2-i ascents
				// above the file on disk.
				child.diskDir = diskDirFor(it.DiskPath, len(segs)-2-i)
			}
			child.Count++
			child.Bytes += it.Size
			parent = child
		}
		parent.files = append(parent.files, it)
		root.Count++
		root.Bytes += it.Size
	}
	// Items arrive sorted by pack path, so folder first-appearance
	// order is already alphabetical; sort anyway so the index does
	// not depend on it.
	for _, n := range idx.nodes {
		sort.Slice(n.folders, func(i, j int) bool { return n.folders[i].Path < n.folders[j].Path })
	}
	// A category the scan reported on but found nothing in still
	// gets a group (count 0), so its diagnostics have somewhere to
	// hang in the UI: never a silent gap where a category should be.
	seenCat := map[string]bool{}
	for _, g := range idx.groups {
		seenCat[g.Category] = true
	}
	diagCats := make([]string, 0, len(res.Diagnostics))
	for cat := range res.Diagnostics {
		if !seenCat[cat] {
			diagCats = append(diagCats, cat)
		}
	}
	sort.Strings(diagCats)
	for _, cat := range diagCats {
		idx.groups = append(idx.groups, invGroup{Key: cat, Label: cat, Category: cat})
	}
	// Mark groups whose key is a single file rather than a folder.
	for i, g := range idx.groups {
		if _, isNode := idx.nodes[g.Key]; !isNode {
			if it, ok := idx.byPath[g.Key]; ok {
				idx.groups[i].File = true
				idx.groups[i].Size = it.Size
			}
		}
	}
	return idx
}

// The cached index. One app serves per process (a second start
// attaches to the first instance), so a package-level cache is the
// app's cache.
var invCache struct {
	sync.Mutex
	idx *browseIndex
}

func (a *app) inventoryIndex() *browseIndex {
	invCache.Lock()
	defer invCache.Unlock()
	if invCache.idx == nil {
		invCache.idx = buildBrowseIndex(a.scan())
	}
	return invCache.idx
}

// invalidateInventoryIndex drops the cached browse tree. The
// targeting profile switcher calls it: the cached tree belongs to
// the previously aimed profile and must never be served for the
// new one.
func invalidateInventoryIndex() {
	invCache.Lock()
	invCache.idx = nil
	invCache.Unlock()
}

func (idx *browseIndex) summary() invSummary {
	return invSummary{
		TotalBytes:  idx.bytes,
		TotalFiles:  idx.total,
		Groups:      idx.groups,
		Diagnostics: idx.diag,
	}
}

// browseChild is one row of a browse response: a subfolder with its
// subtree aggregates, or a file at this level.
type browseChild struct {
	Kind  string `json:"kind"` // "folder" or "file"
	Name  string `json:"name"`
	Path  string `json:"path"`
	Count int    `json:"count,omitempty"` // folders: files in the subtree
	Bytes int64  `json:"bytes,omitempty"` // folders: subtree bytes
	Size  int64  `json:"size,omitempty"`  // files: the file's size
	// ModTime is the file system modification time (RFC3339),
	// filled only by the files door's browse (filesChildren):
	// the plain browse response leaves it out entirely.
	ModTime string `json:"modTime,omitempty"`
}

// filesChildren is the browse response for the Files door: the
// same children shape as children(), with every child's modTime
// filled from the file system (the file itself, or the folder's
// own directory on disk).
func (idx *browseIndex) filesChildren(prefix string, offset, limit int) (browseResponse, bool) {
	node, ok := idx.nodes[prefix]
	if !ok {
		if it, isFile := idx.byPath[prefix]; isFile {
			node = &browseNode{Path: prefix, Count: 1, Bytes: it.Size,
				files: []inventory.Item{it}}
		} else {
			return browseResponse{}, false
		}
	}
	resp := node.children(offset, limit)
	for i := range resp.Items {
		ch := &resp.Items[i]
		var disk string
		if ch.Kind == "file" {
			if it, ok := idx.byPath[ch.Path]; ok {
				disk = it.DiskPath
			}
		} else if fn, ok := idx.nodes[ch.Path]; ok {
			disk = fn.diskDir
		}
		if disk == "" {
			continue
		}
		if st, err := os.Stat(disk); err == nil {
			ch.ModTime = st.ModTime().UTC().Format(time.RFC3339)
		}
	}
	return resp, true
}

type browseResponse struct {
	Prefix string        `json:"prefix"`
	Count  int           `json:"count"` // files in this subtree
	Bytes  int64         `json:"bytes"`
	Total  int           `json:"total"` // children at this level
	Offset int           `json:"offset"`
	Limit  int           `json:"limit"`
	Items  []browseChild `json:"children"`
}

func (n *browseNode) children(offset, limit int) browseResponse {
	total := len(n.folders) + len(n.files)
	resp := browseResponse{Prefix: n.Path, Count: n.Count, Bytes: n.Bytes, Total: total, Offset: offset, Limit: limit, Items: []browseChild{}}
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	for i := offset; i < end; i++ {
		if i < len(n.folders) {
			f := n.folders[i]
			resp.Items = append(resp.Items, browseChild{
				Kind: "folder", Name: f.Path[strings.LastIndex(f.Path, "/")+1:],
				Path: f.Path, Count: f.Count, Bytes: f.Bytes,
			})
			continue
		}
		it := n.files[i-len(n.folders)]
		resp.Items = append(resp.Items, browseChild{
			Kind: "file", Name: it.PackPath[strings.LastIndex(it.PackPath, "/")+1:],
			Path: it.PackPath, Size: it.Size,
		})
	}
	return resp
}

// pathsUnder returns every file item in the node's subtree.
func (n *browseNode) pathsUnder() []string {
	out := make([]string, 0, n.Count)
	var walk func(x *browseNode)
	walk = func(x *browseNode) {
		for _, it := range x.files {
			out = append(out, it.PackPath)
		}
		for _, f := range x.folders {
			walk(f)
		}
	}
	walk(n)
	return out
}

func (a *app) apiInventorySummary(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.Features.Move {
		writeJSON(w, 403, map[string]string{"error": "inventory is a Mover build feature"})
		return
	}
	writeJSON(w, 200, a.inventoryIndex().summary())
}

func pageParams(r *http.Request) (offset, limit int) {
	offset, limit = 0, 200
	if v, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && v > 0 {
		offset = v
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = v
	}
	if limit > 1000 {
		limit = 1000
	}
	return offset, limit
}

func (a *app) apiInventoryBrowse(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.Features.Move {
		writeJSON(w, 403, map[string]string{"error": "inventory is a Mover build feature"})
		return
	}
	prefix := r.URL.Query().Get("prefix")
	idx := a.inventoryIndex()
	node, ok := idx.nodes[prefix]
	if !ok {
		// A group key that is itself one file browses as a level
		// holding exactly that file.
		if it, isFile := idx.byPath[prefix]; isFile {
			node = &browseNode{Path: prefix, Count: 1, Bytes: it.Size, files: []inventory.Item{it}}
		} else {
			writeJSON(w, 404, map[string]string{"error": "no such folder in the inventory: " + prefix})
			return
		}
	}
	offset, limit := pageParams(r)
	writeJSON(w, 200, node.children(offset, limit))
}

func (a *app) apiInventoryPaths(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.Features.Move {
		writeJSON(w, 403, map[string]string{"error": "inventory is a Mover build feature"})
		return
	}
	idx := a.inventoryIndex()
	prefix := r.URL.Query().Get("prefix")
	if node, ok := idx.nodes[prefix]; ok {
		writeJSON(w, 200, map[string]any{"prefix": prefix, "paths": node.pathsUnder()})
		return
	}
	if it, ok := idx.byPath[prefix]; ok {
		writeJSON(w, 200, map[string]any{"prefix": prefix, "paths": []string{it.PackPath}})
		return
	}
	writeJSON(w, 404, map[string]string{"error": "no such path in the inventory: " + prefix})
}

package inventory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"relayn-mover/internal/model"
)

// The browser payload is a first-class category of the move, not a
// side product: the Relayn browser layer's state (cookies, per-origin
// localStorage, IndexedDB snapshots, history) travels inside the
// pack under the "browserPrep" category, and the browser inventory
// (bookmarks, installed extensions, component sizes) rides in the
// manifest. This file reads a Chrome-style profile directory from
// disk: the payload files themselves, plus the Bookmarks JSON and
// extension manifests for the inventory. Live open tabs are only
// visible to the Relayn extension layer, never to a disk scan, and
// the inventory says so.

var browserFiles = []struct{ name, rel string }{
	{"cookies", "Network/Cookies"},
	{"history", "History"},
	{"bookmarksFile", "Bookmarks"},
	{"preferences", "Preferences"},
}

var browserDirs = []struct{ name, rel string }{
	{"localStorage", "Local Storage/leveldb"},
	{"indexedDB", "IndexedDB"},
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// BrowserScan reads the inventory of one Chrome profile directory.
// A missing directory returns an empty inventory with a note.
func BrowserScan(profileDir string) model.BrowserInventory {
	inv := model.BrowserInventory{ProfileDir: profileDir,
		Components: []model.BrowserComponent{}, Bookmarks: []model.Bookmark{},
		Extensions: []model.ExtensionInfo{}}
	if st, err := os.Stat(profileDir); err != nil || !st.IsDir() {
		inv.Notes = append(inv.Notes, "no browser profile directory found at the configured path; browser category is empty")
		return inv
	}
	for _, f := range browserFiles {
		p := filepath.Join(profileDir, filepath.FromSlash(f.rel))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			inv.Components = append(inv.Components, model.BrowserComponent{
				Name: f.name, Path: "browser/" + f.rel, Size: st.Size()})
		}
	}
	for _, d := range browserDirs {
		p := filepath.Join(profileDir, filepath.FromSlash(d.rel))
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			inv.Components = append(inv.Components, model.BrowserComponent{
				Name: d.name, Path: "browser/" + d.rel, Size: dirSize(p)})
		}
	}
	inv.Bookmarks = parseBookmarks(filepath.Join(profileDir, "Bookmarks"))
	inv.Extensions = parseExtensions(filepath.Join(profileDir, "Extensions"))
	inv.Notes = append(inv.Notes,
		"open tabs are captured only through the Relayn browser extension layer; a disk scan cannot see live tabs")
	return inv
}

// BrowserItems lists the payload files of the profile as pack items
// under the browserPrep category, pack paths browser/<rel>.
func BrowserItems(profileDir string) []Item {
	items := []Item{}
	add := func(diskPath string, size int64) {
		rel, err := filepath.Rel(profileDir, diskPath)
		if err != nil {
			return
		}
		items = append(items, Item{DiskPath: diskPath,
			PackPath: "browser/" + filepath.ToSlash(rel), Category: "browserPrep", Size: size})
	}
	for _, f := range browserFiles {
		p := filepath.Join(profileDir, filepath.FromSlash(f.rel))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			add(p, st.Size())
		}
	}
	for _, d := range browserDirs {
		root := filepath.Join(profileDir, filepath.FromSlash(d.rel))
		if st, err := os.Stat(root); err != nil || !st.IsDir() {
			continue
		}
		walk(root, nil, add)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].PackPath < items[j].PackPath })
	return items
}

// parseBookmarks flattens Chrome's Bookmarks JSON tree.
func parseBookmarks(path string) []model.Bookmark {
	out := []model.Bookmark{}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var doc struct {
		Roots map[string]json.RawMessage `json:"roots"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return out
	}
	var walkNode func(raw json.RawMessage)
	walkNode = func(raw json.RawMessage) {
		var node struct {
			Type     string            `json:"type"`
			Name     string            `json:"name"`
			URL      string            `json:"url"`
			Children []json.RawMessage `json:"children"`
		}
		if json.Unmarshal(raw, &node) != nil {
			return
		}
		if node.Type == "url" && node.URL != "" {
			out = append(out, model.Bookmark{Title: node.Name, URL: node.URL})
		}
		for _, c := range node.Children {
			walkNode(c)
		}
	}
	keys := []string{"bookmark_bar", "other", "synced"}
	for _, k := range keys {
		if rawRoot, ok := doc.Roots[k]; ok {
			walkNode(rawRoot)
		}
	}
	return out
}

// parseExtensions reads Extensions/<id>/<version>/manifest.json.
func parseExtensions(dir string) []model.ExtensionInfo {
	out := []model.ExtensionInfo{}
	ids, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, idEnt := range ids {
		if !idEnt.IsDir() {
			continue
		}
		vers, err := os.ReadDir(filepath.Join(dir, idEnt.Name()))
		if err != nil {
			continue
		}
		for _, v := range vers {
			if !v.IsDir() {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, idEnt.Name(), v.Name(), "manifest.json"))
			if err != nil {
				continue
			}
			var man struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			}
			if json.Unmarshal(raw, &man) == nil {
				out = append(out, model.ExtensionInfo{
					ID: idEnt.Name(), Name: strings.TrimSpace(man.Name), Version: man.Version})
			}
			break // first version dir is enough for inventory
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

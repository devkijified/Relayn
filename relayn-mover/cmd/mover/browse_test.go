package main

import (
	"testing"

	"relayn-mover/internal/inventory"
)

// browseFixture is a small inventory shaped like a real scan: an
// appData tree with nested folders, files under files/<Name>, a
// fixture-layout category, and one diagnostics-only category.
func browseFixture() inventory.Result {
	mk := func(path, cat string, size int64) inventory.Item {
		return inventory.Item{DiskPath: "/src/" + path, PackPath: path, Category: cat, Size: size}
	}
	res := inventory.Result{
		Items: []inventory.Item{
			mk("appData/Local/x.bin", "appData", 40),
			mk("appData/Roaming/App1/a.txt", "appData", 10),
			mk("appData/Roaming/App1/b.txt", "appData", 20),
			mk("appData/Roaming/App2/deep/c.txt", "appData", 30),
			mk("documents/report.txt", "documents", 70),
			mk("files/Documents/doc.txt", "files", 50),
			mk("files/Music/song.mp3", "files", 60),
		},
		Categories:  map[string]int64{},
		Diagnostics: map[string]*inventory.CategoryDiag{},
	}
	res.Diag("missingcat")
	for _, it := range res.Items {
		res.Categories[it.Category] += it.Size
		res.TotalBytes += it.Size
	}
	res.Finish()
	return res
}

func TestBrowseSummaryGroups(t *testing.T) {
	idx := buildBrowseIndex(browseFixture())
	sum := idx.summary()
	if sum.TotalFiles != 7 || sum.TotalBytes != 280 {
		t.Fatalf("totals: files=%d bytes=%d, want 7/280", sum.TotalFiles, sum.TotalBytes)
	}
	want := []invGroup{
		{Key: "appData", Label: "appData", Category: "appData", Count: 4, Bytes: 100},
		{Key: "documents", Label: "documents", Category: "documents", Count: 1, Bytes: 70},
		{Key: "files/Documents", Label: "files / Documents", Category: "files", Count: 1, Bytes: 50},
		{Key: "files/Music", Label: "files / Music", Category: "files", Count: 1, Bytes: 60},
		{Key: "missingcat", Label: "missingcat", Category: "missingcat", Count: 0, Bytes: 0},
	}
	if len(sum.Groups) != len(want) {
		t.Fatalf("groups: got %+v", sum.Groups)
	}
	for i, g := range sum.Groups {
		if g != want[i] {
			t.Errorf("group %d: got %+v, want %+v", i, g, want[i])
		}
	}
}

func TestBrowseChildrenAndPaging(t *testing.T) {
	idx := buildBrowseIndex(browseFixture())
	app, ok := idx.nodes["appData"]
	if !ok {
		t.Fatal("appData node missing")
	}
	resp := app.children(0, 200)
	if resp.Count != 4 || resp.Bytes != 100 || resp.Total != 2 {
		t.Fatalf("appData children head: %+v", resp)
	}
	if resp.Items[0].Kind != "folder" || resp.Items[0].Path != "appData/Local" || resp.Items[0].Count != 1 || resp.Items[0].Bytes != 40 {
		t.Errorf("first child: %+v", resp.Items[0])
	}
	if resp.Items[1].Path != "appData/Roaming" || resp.Items[1].Count != 3 || resp.Items[1].Bytes != 60 {
		t.Errorf("second child: %+v", resp.Items[1])
	}
	// Paging walks the same combined list.
	p1 := app.children(0, 1)
	p2 := app.children(1, 1)
	if len(p1.Items) != 1 || len(p2.Items) != 1 || p1.Items[0].Path == p2.Items[0].Path {
		t.Errorf("paging: %+v / %+v", p1.Items, p2.Items)
	}
	// A folder level lists files directly at that level.
	app1 := idx.nodes["appData/Roaming/App1"].children(0, 200)
	if app1.Total != 2 || app1.Items[0].Kind != "file" || app1.Items[0].Name != "a.txt" || app1.Items[0].Size != 10 {
		t.Errorf("App1 children: %+v", app1)
	}
	// The virtual root aggregates everything.
	root := idx.nodes[""].children(0, 200)
	if root.Count != 7 || root.Bytes != 280 {
		t.Errorf("root: %+v", root)
	}
}

func TestBrowseFileGroup(t *testing.T) {
	// A file directly under files/ forms its own group whose key is
	// the file path: the summary must mark it as a file group.
	res := inventory.Result{
		Items: []inventory.Item{
			{DiskPath: "/src/files/readme.txt", PackPath: "files/readme.txt", Category: "files", Size: 12},
		},
		Categories:  map[string]int64{},
		Diagnostics: map[string]*inventory.CategoryDiag{},
	}
	res.Finish()
	idx := buildBrowseIndex(res)
	if len(idx.groups) != 1 {
		t.Fatalf("groups: %+v", idx.groups)
	}
	g := idx.groups[0]
	if g.Key != "files/readme.txt" || !g.File || g.Size != 12 || g.Count != 1 {
		t.Errorf("file group: %+v", g)
	}
}

func TestBrowsePathsUnder(t *testing.T) {
	idx := buildBrowseIndex(browseFixture())
	paths := idx.nodes["appData"].pathsUnder()
	if len(paths) != 4 {
		t.Fatalf("appData paths: %v", paths)
	}
	seen := map[string]bool{}
	for _, p := range paths {
		seen[p] = true
	}
	for _, want := range []string{"appData/Local/x.bin", "appData/Roaming/App1/a.txt", "appData/Roaming/App1/b.txt", "appData/Roaming/App2/deep/c.txt"} {
		if !seen[want] {
			t.Errorf("missing path %s", want)
		}
	}
	if _, ok := idx.nodes["appData/Nope"]; ok {
		t.Error("unknown prefix resolved to a node")
	}
	if it, ok := idx.byPath["files/Music/song.mp3"]; !ok || it.Size != 60 {
		t.Errorf("byPath lookup: %+v ok=%v", it, ok)
	}
}

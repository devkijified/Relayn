//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestExplorerSortComparatorRuns executes the shared explorer sort
// library, extracted from ui.go between its markers, under node:
// the natural name comparator (file2 before file10, case-insensitive)
// and the Windows folders-first rule across all four columns in both
// directions are proven as behaviour, not just pinned as text.
func TestExplorerSortComparatorRuns(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available for the explorer sort run")
	}
	ui := readSource(t, "ui.go")
	start := strings.Index(ui, "/* explorer-sort-lib:start */")
	end := strings.Index(ui, "/* explorer-sort-lib:end */")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("explorer sort library markers missing in ui.go")
	}
	lib := ui[start:end]

	driver := lib + `
function eq(got, want, what){
  if(got !== want){ console.error('FAIL ' + what + ': got ' + JSON.stringify(got) + ', want ' + JSON.stringify(want)); process.exit(1); }
}
function lt(got, what){ if(!(got < 0)){ console.error('FAIL ' + what + ': got ' + got); process.exit(1); } }
function gt(got, what){ if(!(got > 0)){ console.error('FAIL ' + what + ': got ' + got); process.exit(1); } }
lt(naturalCompare('file2', 'file10'), 'file2 before file10');
gt(naturalCompare('file10', 'file2'), 'file10 after file2');
lt(naturalCompare('File2', 'file10'), 'natural sort is case-insensitive');
lt(naturalCompare('FILE2', 'file10'), 'upper case folds too');
lt(naturalCompare('apple', 'Banana'), 'case-insensitive letters');
eq(naturalCompare('same', 'same'), 0, 'identical names compare equal');
lt(naturalCompare('img9', 'img10'), 'img9 before img10');
lt(naturalCompare('a2b3', 'a2b10'), 'later numeric runs also compare naturally');
eq(naturalCompare('a01', 'a1'), 0, 'leading zeros are a numeric tie at this level');

const D1 = {name: 'Zulu', kind: 'folder', path: 'p/Zulu'};
const D2 = {name: 'Alpha', kind: 'dir', path: 'p/Alpha'};
const F1 = {name: 'zebra.txt', kind: 'file', size: 5, modTime: '2026-01-03T00:00:00Z', path: 'p/zebra.txt'};
const F2 = {name: 'apple.md', kind: 'file', size: 50, modTime: '2026-01-01T00:00:00Z', path: 'p/apple.md'};
const F3 = {name: 'mango.txt', kind: 'file', size: 20, modTime: '2026-01-02T00:00:00Z', path: 'p/mango.txt'};
const ALL = [F1, D1, F3, F2, D2];
function names(kids, st){ return explorerSortKids(kids, st).map(e => e.name).join('|'); }
eq(names(ALL, {col: 'name', dir: 1}), 'Alpha|Zulu|apple.md|mango.txt|zebra.txt', 'name ascending, folders first');
eq(names(ALL, {col: 'name', dir: -1}), 'Zulu|Alpha|zebra.txt|mango.txt|apple.md', 'name descending, folders still first');
eq(names(ALL, {col: 'size', dir: 1}), 'Alpha|Zulu|zebra.txt|mango.txt|apple.md', 'size ascending, folders first');
eq(names(ALL, {col: 'size', dir: -1}), 'Zulu|Alpha|apple.md|mango.txt|zebra.txt', 'size descending, folders still first');
eq(names(ALL, {col: 'date', dir: 1}), 'Alpha|Zulu|apple.md|mango.txt|zebra.txt', 'date ascending by modTime, folders first');
eq(names(ALL, {col: 'date', dir: -1}), 'Zulu|Alpha|zebra.txt|mango.txt|apple.md', 'date descending, folders still first');
eq(names(ALL, {col: 'type', dir: 1}), 'Alpha|Zulu|apple.md|mango.txt|zebra.txt', 'type ascending by extension then name, folders first');
eq(names(ALL, {col: 'type', dir: -1}), 'Zulu|Alpha|zebra.txt|mango.txt|apple.md', 'type descending, folders still first');

const NUMS = [{name: 'file10.txt', kind: 'file'}, {name: 'file2.txt', kind: 'file'}, {name: 'File1.txt', kind: 'file'}];
eq(names(NUMS, {col: 'name', dir: 1}), 'File1.txt|file2.txt|file10.txt', 'listing name sort is natural');

const W = {name: 'mid.txt', kind: 'file', availability: 'waiting', path: 'p/mid.txt'};
eq(names([F1, W, F2], {col: 'name', dir: 1}), 'apple.md|mid.txt|zebra.txt', 'a waiting entry sorts by its known fields');
console.log('explorer sort comparator: all assertions passed');
`
	dir := t.TempDir()
	script := filepath.Join(dir, "sortdriver.js")
	if err := os.WriteFile(script, []byte(driver), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script).CombinedOutput()
	if err != nil {
		t.Fatalf("explorer sort comparator failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "all assertions passed") {
		t.Fatalf("explorer sort comparator did not finish: %s", out)
	}
}

// TestExplorerSortSourcePins pins the wiring the node run cannot see:
// both listing surfaces (the shared details table) carry sortable
// headers driven by the same per-surface state, both context menus
// offer Sort by through the same item builder, the desktop icon grid
// follows the Access Computer sort order, and the config carries the
// menu strings.
func TestExplorerSortSourcePins(t *testing.T) {
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"function naturalCompare",
		"function explorerSortKids",
		"const FILES_SORT = { col: 'name', dir: 1 }",
		"const PT_SORT = { col: 'name', dir: 1 }",
		"function explorerSortState()",
		"function filesSortBy(col)",
		"function filesSortTh(col, cls, label)",
		"data-sortcol=\"",
		"fx-sorthead",
		"fx-sortarrow",
		"filesSortTh('name', 'col-name'",
		"filesSortTh('date', 'col-mod'",
		"filesSortTh('type', 'col-type'",
		"filesSortTh('size', 'col-size'",
		"btn.onclick = () => filesSortBy(btn.dataset.sortcol);",
		"sortFilesTbody(tbody);",
		"function filesSortMenuItems()",
		"fmt('filesSortBy')",
		"fmt('filesSortAscending')",
		"fmt('filesSortDescending')",
		"explorerSortKids(VP.icons, PT_SORT)",
		"function partitionRenderIcons(m)",
		".fx-sorthead:hover",
		"th.sorted",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost explorer sort marker %q", want)
		}
	}

	sortBy := sliceFunc(t, ui, "function filesSortBy(col){", "function filesApplySort(){")
	if !strings.Contains(sortBy, "if(st.col === col) st.dir = -st.dir;") {
		t.Error("header click must toggle direction on the active column")
	}
	if !strings.Contains(sortBy, "else { st.col = col; st.dir = 1; }") {
		t.Error("header click on a new column must select it ascending")
	}

	itemMenu := sliceFunc(t, ui, "function filesItemContextMenu(ev, row){", "function filesEmptyContextMenu(ev){")
	if !strings.Contains(itemMenu, "filesSortMenuItems()") {
		t.Error("the item context menu lost its Sort by group")
	}
	emptyMenu := sliceFunc(t, ui, "function filesEmptyContextMenu(ev){", "async function filesOpenNamed(")
	if !strings.Contains(emptyMenu, "filesSortMenuItems()") {
		t.Error("the empty-area context menu lost its Sort by group")
	}

	level := sliceFunc(t, ui, "async function renderFilesLevel(prefix, container){", "function appendFilesRows(tbody, kids){")
	for _, col := range []string{"'name'", "'date'", "'type'", "'size'"} {
		if !strings.Contains(level, "filesSortTh("+col) {
			t.Errorf("renderFilesLevel lost the sortable %s header", col)
		}
	}
	appendRows := sliceFunc(t, ui, "function appendFilesRows(tbody, kids){", "function appendFilesMore(prefix, container){")
	if !strings.Contains(appendRows, "sortFilesTbody(tbody);") {
		t.Error("appended pages must merge into the active sort order")
	}

	cfg := readSource(t, filepath.Join("..", "..", "internal", "config", "config.go"))
	for _, want := range []string{
		`"filesSortBy":`,
		`"filesSortAscending":`,
		`"filesSortDescending":`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config.go lost explorer sort string %q", want)
		}
	}
}

// sliceFunc returns the source between a function start marker and
// the next marker, failing the test when either is missing.
func sliceFunc(t *testing.T, src, start, next string) string {
	t.Helper()
	i := strings.Index(src, start)
	if i < 0 {
		t.Fatalf("marker %q missing", start)
	}
	j := strings.Index(src[i+len(start):], next)
	if j < 0 {
		t.Fatalf("marker %q missing after %q", next, start)
	}
	return src[i : i+len(start)+j]
}

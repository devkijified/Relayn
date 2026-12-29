//go:build !windows

package main

// Source guards for THE PARTITION slice-1.
// BASE: build stamp 202610281436, commit f987671.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPartitionNeverQueuesHostFilesOrDesk(t *testing.T) {
	// Trap-shape change (auto-pull 202610281718): partition_viewer.go still
	// forbids files-browse/desk; partition_autopull.go intentionally queues
	// Host files-browse/files-fetch. Fence is no files-push and no desk-*.
	for _, file := range []string{"partition_viewer.go", "ui.go"} {
		src := readSource(t, file)
		// Allow the guard string itself and Files-door documentation.
		lines := strings.Split(src, "\n")
		for i, line := range lines {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "//") || strings.HasPrefix(trim, "*") {
				continue
			}
			// partition_viewer must not mention Host files-browse or desk-
			if file == "partition_viewer.go" {
				if strings.Contains(line, "files-browse") || strings.Contains(line, "\"desk-") || strings.Contains(line, "'desk-") {
					t.Errorf("%s:%d Partition viewer must not mention Host files-browse or desk-* commands: %s", file, i+1, trim)
				}
			}
		}
	}
	ap := readSource(t, "partition_autopull.go")
	for i, line := range strings.Split(ap, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "//") {
			continue
		}
		if strings.Contains(line, "files-push") {
			t.Errorf("partition_autopull.go:%d must not contain files-push: %s", i+1, trim)
		}
		if strings.Contains(line, "\"desk-") || strings.Contains(line, "'desk-") {
			t.Errorf("partition_autopull.go:%d must not queue desk-*: %s", i+1, trim)
		}
	}
	ui := readSource(t, "ui.go")
	// Backend switch must exist: Partition Explorer lists from the catalog
	// (slice-2 ruling A). Legacy /api/partition/browse proxy remains for
	// FALLBACK; the UI path is catalog/browse.
	if !strings.Contains(ui, "/api/partition/catalog/browse") {
		t.Fatal("ui.go lost Partition catalog browse backend switch (/api/partition/catalog/browse)")
	}
	if !strings.Contains(ui, "VF.backend === 'partition'") && !strings.Contains(ui, `VF.backend === "partition"`) {
		t.Fatal("ui.go lost VF.backend === 'partition' switch")
	}
	// When backend is partition, must not fall through to vQueue files-browse without the switch.
	if !strings.Contains(ui, "tool === 'partition'") && !strings.Contains(ui, `tool === "partition"`) {
		t.Fatal("ui.go lost tool=partition branch")
	}
	// toolParams must allow partition or the door opens a blank/hub window.
	if !strings.Contains(ui, "tool !== 'partition'") {
		t.Fatal("ui.go toolParams must allow tool=partition (blank Partition window root cause)")
	}
	if !strings.Contains(ui, "partitionRenderEmptyBanner") {
		t.Fatal("ui.go must show an in-shell empty Partition banner")
	}
	if !strings.Contains(ui, "filesToolShellHTML") {
		t.Fatal("ui.go must mount Partition Explorer via filesToolShellHTML without wiping #root")
	}
	pv := readSource(t, "partition_viewer.go")
	for _, want := range []string{
		"apiPartitionBrowse",
		"apiPartitionDocumentOpen",
		"apiPartitionRecipeStage",
		"apiPartitionMutate",
		"partitionSandboxRoot",
	} {
		if !strings.Contains(pv, want) {
			t.Errorf("partition_viewer.go lost %s", want)
		}
	}
	se := readSource(t, "partition_session_export.go")
	if !strings.Contains(se, "apiPartitionSessionExport") {
		t.Error("partition_session_export.go lost apiPartitionSessionExport")
	}
}

func TestPartitionUIKeysAvoidMechanismWords(t *testing.T) {
	cfgPath := filepath.Join("..", "..", "internal", "config", "config.go")
	src := readSource(t, cfgPath)
	// Extract partition* message values from DefaultMessages.
	forbidden := []string{"mock", "mirror", "staged", "replica"}
	// "copy" is forbidden in Partition user-facing strings per rulings.
	// Comment lines that explain the ban may contain the words.
	inPartitionBlock := false
	for i, line := range strings.Split(src, "\n") {
		if strings.Contains(line, `"partitionTitle"`) {
			inPartitionBlock = true
		}
		if inPartitionBlock && strings.HasPrefix(strings.TrimSpace(line), "}") {
			break
		}
		if !inPartitionBlock {
			continue
		}
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "//") {
			continue
		}
		// message value is between the second quote pair roughly: "key": "value",
		if !strings.Contains(trim, `"partition`) {
			continue
		}
		low := strings.ToLower(trim)
		for _, w := range forbidden {
			if strings.Contains(low, w) {
				t.Errorf("config.go:%d Partition message contains forbidden %q: %s", i+1, w, trim)
			}
		}
		// "copy" as a whole word in the value
		if strings.Contains(low, " copy") || strings.Contains(low, "copy ") || strings.Contains(low, `"copy`) {
			// allow the comment above the block only; values should not have copy
			if strings.Contains(trim, `":`) {
				t.Errorf("config.go:%d Partition message must not use the word copy: %s", i+1, trim)
			}
		}
	}
	ui := readSource(t, "ui.go")
	if !strings.Contains(ui, "partitionPlayingHint") {
		t.Fatal("ui.go must surface partitionPlayingHint outside the shell")
	}
	if !strings.Contains(ui, "data-partition") {
		t.Fatal("ui.go must expose Partition on the Machines hub")
	}
}

func TestPartitionRecipeSchemaEmailSorter(t *testing.T) {
	candidates := []string{
		// Local tree layout: cmd/mover is two levels below the mover root,
		// so relayn-mover/docs is ../../docs (pack layout uses ../../../docs).
		filepath.Join("..", "..", "docs", "recipes", "email-sorter-ultimate.json"),
		filepath.Join("..", "..", "..", "docs", "recipes", "email-sorter-ultimate.json"),
		filepath.Join("..", "..", "..", "..", "docs", "recipes", "email-sorter-ultimate.json"),
		"docs/recipes/email-sorter-ultimate.json",
	}
	var raw []byte
	var err error
	for _, c := range candidates {
		raw, err = os.ReadFile(c)
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("email-sorter-ultimate.json not found: %v", err)
	}
	var recipe map[string]any
	if json.Unmarshal(raw, &recipe) != nil {
		t.Fatal("recipe JSON invalid")
	}
	for _, k := range []string{"id", "displayName", "discovery", "launch", "pathRepair", "incompleteAdminNote", "completeWhen"} {
		if _, ok := recipe[k]; !ok {
			t.Errorf("recipe missing field %s", k)
		}
	}
	if recipe["id"] != "email-sorter-ultimate" {
		t.Errorf("id = %v", recipe["id"])
	}
	if recipe["displayName"] != "Email Sorter Ultimate" {
		t.Errorf("displayName = %v", recipe["displayName"])
	}
	note, _ := recipe["incompleteAdminNote"].(string)
	low := strings.ToLower(note)
	for _, w := range []string{"mock", "mirror", "staged", "replica"} {
		if strings.Contains(low, w) {
			t.Errorf("incompleteAdminNote contains %q", w)
		}
	}
	if strings.Contains(low, "copy") {
		t.Errorf("incompleteAdminNote must not use the word copy: %s", note)
	}
	disc, _ := recipe["discovery"].(map[string]any)
	if disc == nil {
		t.Fatal("discovery missing")
	}
	if disc["rule"] != "discover-by-name" {
		t.Errorf("discovery.rule = %v, want discover-by-name", disc["rule"])
	}
}

func TestPartitionSandboxPathRepair(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "settings.ini")
	orig := "DataPath=C:/Users/Owner/AppData/Roaming/EmailSorterUltimate\nOther=ok\n"
	if err := os.WriteFile(cfg, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	rules := []struct {
		Kind           string   `json:"kind"`
		FromPackPrefix string   `json:"fromPackPrefix"`
		ToSandboxRoot  bool     `json:"toSandboxRoot"`
		Glob           string   `json:"glob"`
		Rules          []string `json:"rules"`
	}{
		{Kind: "replace-prefix", FromPackPrefix: "C:/Users/", ToSandboxRoot: true},
	}
	n := partitionPathRepair(dir, rules)
	if n < 1 {
		t.Fatalf("expected at least one repair, got %d", n)
	}
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if strings.Contains(s, "C:/Users/Owner") {
		t.Fatalf("user prefix not repaired: %s", s)
	}
	abs, _ := filepath.Abs(dir)
	if !strings.Contains(filepath.ToSlash(s), filepath.ToSlash(abs)) {
		t.Fatalf("sandbox abs root not present after repair: %s (want contain %s)", s, abs)
	}
}

func TestPartitionMainWiresRoutes(t *testing.T) {
	src := readSource(t, "main.go")
	for _, want := range []string{
		`"/api/partition/status"`,
		`"/api/partition/backup-status"`,
		`"/api/partition/probe-now"`,
		`"/api/partition/smart-keep"`,
		`"/api/partition/browse"`,
		`"/api/partition/mutate"`,
		`"/api/partition/wallpaper-image"`,
		`"/api/partition/app-candidates"`,
		`"/api/partition/document/open"`,
		`"/api/partition/recipe/stage"`,
		`"/api/partition/session-export"`,
		`"/api/partition/chrome/launch"`,
		`"/api/partition/chrome/import-ui"`,
		`"/api/partition/session-staged"`,
		`"/api/partition/session-consume"`,
		`"/api/partition/pull/start"`,
		`"/api/partition/pull/status"`,
		`"/api/partition/pull/topup"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("main.go missing HandleFunc %s", want)
		}
	}
}

func TestPartitionWallpaperPaintsRealImage(t *testing.T) {
	// The desktop must paint the machine's own wallpaper, not a solid
	// fallback: the Viewer serves the pulled file through a fenced
	// local endpoint and the shell sets it as the background image.
	pv := readSource(t, "partition_viewer.go")
	for _, want := range []string{
		"apiPartitionWallpaperImage",
		`"setup/wallpaper/"`,
		"http.ServeFile",
		"private, max-age=3600",
	} {
		if !strings.Contains(pv, want) {
			t.Errorf("partition_viewer.go lost wallpaper-image pin %s", want)
		}
	}
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"backgroundImage",
		"wallpaper-image",
		`\.lnk$/i`,
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost wallpaper/icon fidelity pin %s", want)
		}
	}
}

func TestPartitionAppCandidatesDiscovery(t *testing.T) {
	// Generic app discovery: shortcuts become candidates through
	// the local .lnk parser, never through a new Host door. The
	// endpoint, the parser and the Start panel Apps row all stay
	// wired, and the Apps copy keeps mechanism words out.
	pv := readSource(t, "partition_viewer.go")
	for _, want := range []string{
		"apiPartitionAppCandidates",
		"ParseLNK",
		"partitionRecipeIDForShortcut",
	} {
		if !strings.Contains(pv, want) {
			t.Errorf("partition_viewer.go lost app-candidates pin %s", want)
		}
	}
	lnk := readSource(t, "lnk.go")
	for _, want := range []string{
		"func ParseLNK",
		"ErrLNKBadSignature",
		"ErrLNKMalformed",
	} {
		if !strings.Contains(lnk, want) {
			t.Errorf("lnk.go lost parser pin %s", want)
		}
	}
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"/api/partition/app-candidates",
		"partitionLoadApps",
		"ptappslist",
		"Not set up for one-click play yet",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost app-candidates pin %s", want)
		}
	}
}

func TestViewerBackupStatusDoor(t *testing.T) {
	// The Backup door (Viewer): per-machine status in its own
	// window, fed by ONE merged Viewer-local read of the cloud's
	// standing record (catalog counts + seeder plan). The door
	// never queues a Host command and its copy keeps mechanism
	// words and the old door name out.
	pv := readSource(t, "partition_viewer.go")
	for _, want := range []string{
		"apiPartitionBackupStatus",
		"/catalog",
		"/seeder",
		`"protectedFiles"`,
		`"protectedBytes"`,
		`"waitingFiles"`,
		`"hostCatalogAt"`,
		`"seederState"`,
		// Check now: the manual probe trigger proxies the
		// server's new-file check for this machine.
		"apiPartitionProbeNow",
		"/probe",
	} {
		if !strings.Contains(pv, want) {
			t.Errorf("partition_viewer.go lost Backup status pin %s", want)
		}
	}
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"tool !== 'backup'",
		"data-backup=\"",
		"openToolWindow('backup'",
		"backupDisableReason",
		"renderBackupToolShell",
		"loadBackupStatus",
		"backupStateLine",
		"/api/partition/backup-status",
		"/api/partition/probe-now",
		"bkchecknow",
		"wireBackupCheckNow",
		"backupCheckNow",
		"backupChecking",
		// Check now parity: one shared press helper behind
		// the Backup door's button, the Files window's
		// ribbon button and the Access Computer taskbar
		// button, each wired against its own window's
		// machine and showing the Checking state.
		"probeNowPress",
		"probeNowRestore",
		"ffchecknow",
		"wireFilesCheckNow",
		"ptchecknow",
		"wirePartitionCheckNow",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost Backup door pin %s", want)
		}
	}
	cfg := readSource(t, filepath.Join("..", "..", "internal", "config", "config.go"))
	for _, key := range []string{
		`"backupTitle"`,
		`"backupIntro"`,
		`"backupRefresh"`,
		`"backupProtected"`,
		`"backupProtectedLine"`,
		`"backupWaiting"`,
		`"backupWaitingLine"`,
		`"backupLastChecked"`,
		`"backupNotChecked"`,
		`"backupCheckNow"`,
		`"backupChecking"`,
		`"backupEmpty"`,
		`"backupStateProtected"`,
		`"backupStateCopying"`,
		`"backupStateAsleep"`,
	} {
		if !strings.Contains(cfg, key) {
			t.Errorf("config.go missing Backup message %s", key)
		}
	}
	// New user-facing Backup values: no old door name, no
	// mechanism words, no em dashes.
	for _, line := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, `"backup`) || !strings.Contains(trim, `":`) {
			continue
		}
		parts := strings.SplitN(trim, ": ", 2)
		if len(parts) != 2 {
			continue
		}
		val := parts[1]
		low := strings.ToLower(val)
		if strings.Contains(val, "Partition") {
			t.Errorf("Backup message must not name the old door: %s", trim)
		}
		for _, w := range []string{"mock", "mirror", "staged", "replica"} {
			if strings.Contains(low, w) {
				t.Errorf("Backup message contains mechanism word %q: %s", w, trim)
			}
		}
		if strings.Contains(val, "—") {
			t.Errorf("Backup message carries an em dash: %s", trim)
		}
	}
}

func TestViewerFmtBytesUnitsLaw(t *testing.T) {
	// Size units law (owner's order): sizes read KB, MB, GB or
	// TB, never a raw byte count with a B suffix. fmtBytes is JS
	// inside ui.go, so the shape is pinned by source fragments;
	// every size a user sees flows through this one helper.
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"function fmtBytes",
		"'KB', 'MB', 'GB', 'TB'",
		"return '0 KB'",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go fmtBytes lost units-law pin %s", want)
		}
	}
	if strings.Contains(ui, "toLocaleString('en-US') + ' B'") {
		t.Error("ui.go fmtBytes still prints raw bytes with a B suffix")
	}
}

func TestPartitionSmartKeepScanner(t *testing.T) {
	// Smart Keep: the scanner scores the standing catalog in Go
	// and the Start panel lists what it flags, with the admin
	// deciding per file through the standing bump and document
	// open doors. Its copy names neither the old door nor any
	// mechanism word.
	pv := readSource(t, "partition_viewer.go")
	for _, want := range []string{
		"apiPartitionSmartKeep",
		"/catalog",
		"scoreSmartKeep",
	} {
		if !strings.Contains(pv, want) {
			t.Errorf("partition_viewer.go lost Smart Keep pin %s", want)
		}
	}
	sk := readSource(t, "smartkeep.go")
	for _, want := range []string{
		"func scoreSmartKeep",
		"smartKeepThreshold",
		`"Work file"`,
		`"Photo or video"`,
	} {
		if !strings.Contains(sk, want) {
			t.Errorf("smartkeep.go lost scanner pin %s", want)
		}
	}
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"/api/partition/smart-keep",
		"partitionLoadSmartKeep",
		"ptworthlist",
		"partitionSmartKeepBring",
		"partitionSmartKeepKeepCloud",
		// Files door: the same scanner and actions surface in a
		// collapsible band above the explorer listing, sharing
		// the renderer and action logic with Access Computer.
		"ffworth",
		"ffworthlist",
		"ffworthtoggle",
		"filesLoadSmartKeep(m)",
		"filesLoadSmartKeep(VF.machine)",
		"filesSmartKeepWire",
		"FW.collapsed",
		"smartKeepSurface('files')",
		"smartKeepLoad",
		"smartKeepRender",
		"smartKeepBring(surface",
		"smartKeepKeep(surface",
		"smartKeepAttr(surface, 'bring')",
		"smartKeepAttr(surface, 'keep')",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost Smart Keep pin %s", want)
		}
	}
	cfgPath := filepath.Join("..", "..", "internal", "config", "config.go")
	cfg := readSource(t, cfgPath)
	for _, line := range strings.Split(cfg, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, `"partitionSmartKeep`) || !strings.Contains(trim, `":`) {
			continue
		}
		parts := strings.SplitN(trim, ": ", 2)
		if len(parts) == 2 && strings.Contains(parts[1], "Partition") {
			t.Errorf("Smart Keep message names the old door: %s", trim)
		}
		low := strings.ToLower(trim)
		for _, w := range []string{"mock", "mirror", "staged", "replica", "copy"} {
			if strings.Contains(low, w) {
				t.Errorf("Smart Keep message contains mechanism word %q: %s", w, trim)
			}
		}
		if strings.Contains(trim, "—") {
			t.Errorf("Smart Keep message carries an em dash: %s", trim)
		}
	}
	for _, key := range []string{
		`"partitionSmartKeepTitle"`,
		`"partitionSmartKeepEmpty"`,
		`"partitionSmartKeepBring"`,
		`"partitionSmartKeepKeepCloud"`,
		`"partitionSmartKeepKeptCloud"`,
		`"partitionSmartKeepOnWay"`,
		`"partitionSmartKeepKeeping"`,
	} {
		if !strings.Contains(cfg, key) {
			t.Errorf("config.go missing Smart Keep message %s", key)
		}
	}
}

func TestPartitionStoreDocExists(t *testing.T) {
	candidates := []string{
		// Local tree layout: see the recipe test above.
		filepath.Join("..", "..", "docs", "19-partition-slice1.md"),
		filepath.Join("..", "..", "..", "docs", "19-partition-slice1.md"),
		filepath.Join("..", "..", "..", "..", "docs", "19-partition-slice1.md"),
	}
	found := false
	for _, c := range candidates {
		if _, err := os.ReadFile(c); err == nil {
			found = true
			raw, _ := os.ReadFile(c)
			s := string(raw)
			if !strings.Contains(s, "202610281436") || !strings.Contains(s, "f987671") {
				t.Errorf("%s must name BASE 202610281436 / f987671", c)
			}
			if !strings.Contains(s, "toolParams") && !strings.Contains(s, "blank-window") {
				t.Errorf("%s must document the blank-window toolParams root cause", c)
			}
			if !strings.Contains(s, "CODE-PROVEN") {
				t.Errorf("%s must label CODE-PROVEN vs machine PROVEN", c)
			}
			break
		}
	}
	if !found {
		t.Fatal("docs/19-partition-slice1.md not found")
	}
}

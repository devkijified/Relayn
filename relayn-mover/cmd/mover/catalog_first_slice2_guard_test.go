//go:build !windows

package main

// Source guards for catalog-first Slice-2 (Viewer three-state twins +
// Files offline catalog listing).
// BASE: build stamp 202610281848, commit 504043a.

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCatalogFirstSlice2ThreeStateTwins(t *testing.T) {
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"filesAvailReady",
		"filesAvailPreparing",
		"filesAvailWaiting",
		"filesAvailWaitingHint",
		"filesOfflineBanner",
		"filesRequestQueued",
		"filesUsesAvailability",
		"filesRefreshMachineOnline",
		"/api/partition/catalog/browse",
		"/api/partition/seeder/bump",
		"fx-avail ready",
		"fx-avail preparing",
		"fx-avail waiting",
		"@media (max-width:640px)",
		"@media (min-width:641px)",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go missing slice-2 marker %q", want)
		}
	}
	// Offline/online switch must re-read real machine online state.
	if !strings.Contains(ui, "filesRefreshMachineOnline") || !strings.Contains(ui, "/api/viewer/machines") {
		t.Fatal("offline/online switch must re-read /api/viewer/machines")
	}
	if !strings.Contains(ui, "VF.listingSource = online ? 'live' : 'catalog'") &&
		!strings.Contains(ui, `VF.listingSource = online ? "live" : "catalog"`) {
		t.Fatal("filesBrowse must set listingSource from real online state")
	}
	// Ruling A: never merge live and catalog in one listing. The live
	// path and the catalog path are separate returns.
	if !strings.Contains(ui, "source: 'catalog'") && !strings.Contains(ui, `source: "catalog"`) {
		t.Fatal("catalog listing must tag source catalog")
	}
	if !strings.Contains(ui, "source: 'live'") && !strings.Contains(ui, `source: "live"`) {
		t.Fatal("live listing must tag source live")
	}
	// Files door must no longer refuse offline machines.
	if strings.Contains(ui, "This machine is offline. Wait until it shows online, then open Files.") {
		t.Fatal("filesDisableReason must allow offline (catalog listing)")
	}
}

func TestCatalogFirstSlice2UserCopyAvoidsMechanismWords(t *testing.T) {
	cfgPath := filepath.Join("..", "..", "internal", "config", "config.go")
	src := readSource(t, cfgPath)
	// The new Files status strings must be plain.
	keys := []string{
		`"filesAvailReady"`,
		`"filesAvailPreparing"`,
		`"filesAvailWaiting"`,
		`"filesAvailWaitingHint"`,
		`"filesOfflineBanner"`,
		`"filesRequestQueued"`,
		`"filesRequestQueuedPreparing"`,
		`"filesColStatus"`,
	}
	for _, k := range keys {
		if !strings.Contains(src, k) {
			t.Errorf("config.go missing %s", k)
		}
	}
	forbidden := []string{"catalog", "seed", "bump", "ledger", "offline mode", "seeding", "available"}
	inBlock := false
	for i, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.Contains(line, `"filesColStatus"`) {
			inBlock = true
		}
		if inBlock && strings.Contains(line, `"filesTransferStarting"`) {
			break
		}
		if !inBlock || strings.HasPrefix(trim, "//") {
			continue
		}
		// Only check the message VALUE (after ":").
		colon := strings.Index(trim, `":`)
		if colon < 0 {
			continue
		}
		val := strings.ToLower(trim[colon+2:])
		for _, w := range forbidden {
			if strings.Contains(val, w) {
				t.Errorf("config.go:%d user-facing value contains mechanism word %q: %s", i+1, w, trim)
			}
		}
	}
}

func TestCatalogFirstSlice2ViewerProxies(t *testing.T) {
	pv := readSource(t, "partition_viewer.go")
	for _, want := range []string{
		"apiPartitionCatalogBrowse",
		"apiPartitionSeederBump",
		"/catalog/browse",
		"/seeder/bump",
	} {
		if !strings.Contains(pv, want) {
			t.Errorf("partition_viewer.go missing %s", want)
		}
	}
	main := readSource(t, "main.go")
	for _, want := range []string{
		`"/api/partition/catalog/browse"`,
		`"/api/partition/seeder/bump"`,
	} {
		if !strings.Contains(main, want) {
			t.Errorf("main.go missing HandleFunc %s", want)
		}
	}
}

func TestCatalogFirstSlice2UiTwinsIdentical(t *testing.T) {
	mover := readSource(t, "ui.go")
	// Port note: the admin-viewer mirror lives in the standing code pack,
	// not in the Go module (a mirror dir inside the module would break
	// go vet ./... since ui.go is a fragment of package main, not a
	// standalone package). The pack candidate below is the live mirror.
	twin := readSourceFlexible(t,
		filepath.Join("..", "..", "..", "admin-viewer", "ui.go"),
		filepath.Join("..", "..", "..", "..", "admin-viewer", "ui.go"),
		filepath.Join("..", "..", "..", "your_files", "Relayn-Code-Pack", "admin-viewer", "ui.go"),
	)
	if mover != twin {
		t.Fatal("admin-viewer/ui.go must stay byte-identical to mover/cmd/mover/ui.go")
	}
}

func TestCatalogFirstSlice2LedgerViaCatalogBrowse(t *testing.T) {
	// Ledger-deleted paths never appear in either listing:
	// - catalog listing always hits /api/partition/catalog/browse, which
	//   applies the mutate ledger overlay on the server (slice-1);
	// - live listing is Host files-browse of what is on disk, so a deleted
	//   path is simply absent. Viewer does not invent rows.
	ui := readSource(t, "ui.go")
	if !strings.Contains(ui, "/api/partition/catalog/browse") {
		t.Fatal("catalog listing must use catalog/browse (ledger overlay)")
	}
	if !strings.Contains(ui, "files-browse") {
		t.Fatal("live listing must still use files-browse")
	}
	// Ruling A: separate returns, never merge.
	if strings.Contains(ui, "merge live") && strings.Contains(strings.ToLower(ui), "concat") {
		t.Fatal("must not merge live and catalog rows")
	}
}

func TestCatalogFirstSlice2NoCatalogEmptyState(t *testing.T) {
	// Ruling: Files offline for a machine with NO catalog yet shows a plain
	// empty state inviting one Partition open (opening the Partition is
	// what births a catalog). No server change: the empty catalog listing
	// is already empty, so the Viewer owns the invitation.
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"filesCatalogEmpty",
		"filesCatalogEmptyOpen",
		"fxcatalogopen",
		"openToolWindow('partition'",
		"listingSource === 'catalog'",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go missing no-catalog empty-state piece %s", want)
		}
	}
	cfg := readSource(t, filepath.Join("..", "..", "internal", "config", "config.go"))
	for _, want := range []string{"filesCatalogEmpty", "filesCatalogEmptyOpen"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config.go missing %s", want)
		}
	}
	// The invitation VALUE must not carry mechanism words or em dashes.
	// (The key name itself contains "catalog"; check only the value after
	// the first ": ".)
	for _, line := range strings.Split(cfg, "\n") {
		if strings.Contains(line, "filesCatalogEmpty") && strings.Contains(line, ":") {
			parts := strings.SplitN(line, ": ", 2)
			val := ""
			if len(parts) == 2 {
				val = parts[1]
			}
			for _, w := range []string{"catalog", "seed", "bump", "ledger", "offline mode"} {
				if strings.Contains(strings.ToLower(val), w) {
					t.Errorf("no-catalog copy carries mechanism word %q: %s", w, strings.TrimSpace(line))
				}
			}
			if strings.Contains(val, "—") {
				t.Errorf("no-catalog copy carries an em dash: %s", strings.TrimSpace(line))
			}
		}
	}
}

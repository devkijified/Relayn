//go:build !windows

package main

import (
	"strings"
	"testing"
)

// TestReplantSourceGuards pins the source shapes the replant
// fix stands on:
//
//   - In main.go, the first-run settings write is gated away
//     from the host role, and the host's deferred write lands
//     in the anchored data dir (its home) AFTER the
//     self-plant call, so a host copy that plants and exits
//     leaves nothing beside itself, and a planted copy's
//     settings land at home.
//   - The bare-run migration lives in selfplant.go, and both
//     replant roads (the bare run and --plant-silent) route
//     their state adoption through the same actions.
func TestReplantSourceGuards(t *testing.T) {
	main := readSource(t, "main.go")

	if !strings.Contains(main, `extractPath != "" && !hostDeferred`) {
		t.Fatal("main.go lost the host gate on the first-run settings write")
	}
	deferred := "writeExtractedSettings(filepath.Join(cfg.App.DataDir, perExeConfigName()), cfg, usedOverlay)"
	di := strings.Index(main, deferred)
	if di < 0 {
		t.Fatal("main.go lost the deferred host settings write into the data dir")
	}
	pi := strings.Index(main, "platformSelfPlant(cfg)")
	if pi < 0 {
		t.Fatal("main.go lost the self-plant call")
	}
	if di < pi {
		t.Fatal("the deferred host settings write must come after the self-plant call")
	}

	self := readSource(t, "selfplant.go")
	for _, want := range []string{
		"migrateForeignPlant",
		"selfPlantMigrated",
		"actions.PlantAtFixed()",
		"actions.AdoptFrom(oldHome)",
	} {
		if !strings.Contains(self, want) {
			t.Fatalf("selfplant.go lost the migration marker %q", want)
		}
	}

	plant := readSource(t, "plantops.go")
	if !strings.Contains(plant, "actions.AdoptFrom(oldHome)") {
		t.Fatal("plantops.go lost the plant-silent adoption routing")
	}
}

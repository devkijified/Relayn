package main

// The Host footprint rule (owner, 2026-10-31): on a machine
// the Host guards, its whole home is one flat folder, the
// folder the exe lives in, holding the exe, its identity and
// its log. No mover-data tree, nothing in the user's folders.
// These tests pin the anchor half of the rule and the state
// dir half; the other roles keep the anchored mover-data home
// they have always had.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relayn-mover/internal/config"
)

func hostTestConfig(rel string) config.Config {
	cfg := anchorTestConfig(rel)
	cfg.Role = "host"
	return cfg
}

// A host build carrying the default data dir anchors flat:
// the data dir IS the exe's folder.
func TestAnchorHostFlatDefault(t *testing.T) {
	exeDir := t.TempDir()
	cwd := t.TempDir()
	cfg := hostTestConfig("./mover-data")
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	if cfg.App.DataDir != exeDir {
		t.Fatalf("host dataDir = %q, want the flat exe dir %q", cfg.App.DataDir, exeDir)
	}
}

// Every other role keeps the mover-data home under the exe
// dir, exactly as before.
func TestAnchorNonHostKeepsMoverData(t *testing.T) {
	exeDir := t.TempDir()
	cwd := t.TempDir()
	cfg := anchorTestConfig("./mover-data")
	cfg.Role = "mover"
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	want := filepath.Join(exeDir, "mover-data")
	if cfg.App.DataDir != want {
		t.Fatalf("mover dataDir = %q, want %q", cfg.App.DataDir, want)
	}
}

// An explicitly configured host data dir is respected: the
// flat rule governs the default shape, not an operator's
// deliberate choice.
func TestAnchorHostExplicitRespected(t *testing.T) {
	exeDir := t.TempDir()
	cwd := t.TempDir()
	cfg := hostTestConfig("./custom-data")
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	want := filepath.Join(exeDir, "custom-data")
	if cfg.App.DataDir != want {
		t.Fatalf("host explicit dataDir = %q, want %q", cfg.App.DataDir, want)
	}
}

// The upgrade path: a machine whose older host build kept its
// identity and log under <exeDir>/mover-data wakes up flat.
// The identity crosses to <exeDir>/machine.json, the log is
// folded into <exeDir>/host.log and renamed adopted, and an
// identity already in the flat home is never overwritten.
func TestAnchorHostAdoptsOldAnchoredHome(t *testing.T) {
	exeDir := t.TempDir()
	cwd := t.TempDir()
	old := filepath.Join(exeDir, "mover-data")
	if err := os.MkdirAll(filepath.Join(old, "headless"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "headless", "machine.json"), []byte(`{"machineId":"m-old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "host.log"), []byte("old log line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := hostTestConfig("./mover-data")
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	raw, err := os.ReadFile(filepath.Join(exeDir, "machine.json"))
	if err != nil || !strings.Contains(string(raw), "m-old") {
		t.Fatalf("flat identity = %q, err %v; want the adopted m-old identity", raw, err)
	}
	logRaw, err := os.ReadFile(filepath.Join(exeDir, "host.log"))
	if err != nil || !strings.Contains(string(logRaw), "old log line") {
		t.Fatalf("flat host.log = %q, err %v; want the adopted log", logRaw, err)
	}
	if _, err := os.Stat(filepath.Join(old, "host.log.adopted")); err != nil {
		t.Fatalf("old log not renamed adopted: %v", err)
	}

	// Second run: the flat identity is now the truth and a
	// different stranded identity must not overwrite it.
	if err := os.WriteFile(filepath.Join(old, "headless", "machine.json"), []byte(`{"machineId":"m-other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg = hostTestConfig("./mover-data")
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	raw, err = os.ReadFile(filepath.Join(exeDir, "machine.json"))
	if err != nil || !strings.Contains(string(raw), "m-old") {
		t.Fatalf("flat identity after second anchor = %q, err %v; want m-old kept", raw, err)
	}
}

// The state dir half of the rule: host state files (identity,
// job record) resolve directly in the flat data dir, other
// roles keep the headless subfolder.
func TestStateDirHostFlat(t *testing.T) {
	var cfg config.Config
	cfg.Role = "host"
	cfg.App.DataDir = `C:\ProgramData\Relayn\Host`
	r := &hlRunner{a: &app{cfg: cfg}}
	if got := r.stateDir(); got != cfg.App.DataDir {
		t.Fatalf("host stateDir = %q, want the flat %q", got, cfg.App.DataDir)
	}
	cfg.Role = "mover"
	cfg.App.DataDir = `C:\Relayn`
	r = &hlRunner{a: &app{cfg: cfg}}
	want := filepath.Join(`C:\Relayn`, "headless")
	if got := r.stateDir(); got != want {
		t.Fatalf("mover stateDir = %q, want %q", got, want)
	}
}

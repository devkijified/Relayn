package main

// The data anchor (Fault B, live evidence the owner's machine,
// 2026-10-27): the config's relative ./mover-data resolved
// against the process working directory, so the planted
// service (cwd: System32) kept its host.log and state under
// C:\Windows\System32\mover-data while the identity lived
// beside the exe, and the exe folder's host.log showed only
// the foreground runs. The anchor rule is one home, beside
// the executable, whatever the cwd or run mode, with the
// legacy cwd-anchored state adopted, never stranded. These
// tests drive the anchor over temp dirs (anchorAppDataDirAt
// takes its directories explicitly for exactly this).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relayn-mover/internal/config"
)

func anchorTestConfig(rel string) config.Config {
	var cfg config.Config
	cfg.App.DataDir = rel
	return cfg
}

// A relative data dir anchors at the exe dir even when the
// cwd is somewhere else entirely.
func TestAnchorResolvesAtExeDir(t *testing.T) {
	exeDir := t.TempDir()
	cwd := t.TempDir()
	cfg := anchorTestConfig("./mover-data")
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	want := filepath.Join(exeDir, "mover-data")
	if cfg.App.DataDir != want {
		t.Fatalf("dataDir = %q, want the exe-anchored %q", cfg.App.DataDir, want)
	}
}

// The stranded state is adopted: the identity crosses over
// (and an anchored identity is never overwritten by the
// stranded one), and the orphaned log is folded into the
// anchored log exactly once.
func TestAnchorAdoptsLegacyState(t *testing.T) {
	exeDir := t.TempDir()
	cwd := t.TempDir()
	legacy := filepath.Join(cwd, "mover-data")
	if err := os.MkdirAll(filepath.Join(legacy, "headless"), 0o755); err != nil {
		t.Fatal(err)
	}
	identity := []byte(`{"machineId":"machine-legacy","machineSecret":"s3cret"}`)
	if err := os.WriteFile(filepath.Join(legacy, "headless", "machine.json"), identity, 0o600); err != nil {
		t.Fatal(err)
	}
	orphanLog := "headless: the service's lost years\n"
	if err := os.WriteFile(filepath.Join(legacy, "host.log"), []byte(orphanLog), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := anchorTestConfig("./mover-data")
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	anchor := filepath.Join(exeDir, "mover-data")

	gotID, err := os.ReadFile(filepath.Join(anchor, "headless", "machine.json"))
	if err != nil || string(gotID) != string(identity) {
		t.Fatalf("adopted identity = %q, err %v; the identity must never be stranded", gotID, err)
	}
	gotLog, err := os.ReadFile(filepath.Join(anchor, "host.log"))
	if err != nil || !strings.Contains(string(gotLog), "the service's lost years") {
		t.Fatalf("adopted log = %q, err %v; the orphaned witness must be folded in", gotLog, err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "host.log")); !os.IsNotExist(err) {
		t.Fatalf("legacy host.log still in place (err=%v): it must be renamed after adoption so it happens once", err)
	}
	if _, err := os.Stat(filepath.Join(legacy, "host.log.adopted")); err != nil {
		t.Fatalf("host.log.adopted missing: %v", err)
	}

	// A second anchoring (a later start) must not re-adopt or
	// duplicate, and an identity the anchor has since minted
	// (a re-enroll) is never overwritten by the legacy copy.
	fresh := []byte(`{"machineId":"machine-fresh","machineSecret":"new"}`)
	if err := os.WriteFile(filepath.Join(anchor, "headless", "machine.json"), fresh, 0o600); err != nil {
		t.Fatal(err)
	}
	anchorAppDataDirAt(&cfg, exeDir, cwd)
	gotID, _ = os.ReadFile(filepath.Join(anchor, "headless", "machine.json"))
	if string(gotID) != string(fresh) {
		t.Fatalf("identity after re-anchor = %q, want the fresh one untouched", gotID)
	}
	gotLog, _ = os.ReadFile(filepath.Join(anchor, "host.log"))
	if n := strings.Count(string(gotLog), "lost years"); n != 1 {
		t.Fatalf("orphan log folded %d times, want exactly 1", n)
	}
}

// Same-dir launches (the common foreground case, cwd == exe
// dir) adopt nothing and create nothing extra, and an
// absolute data dir is left exactly as configured.
func TestAnchorSameDirAndAbsolute(t *testing.T) {
	dir := t.TempDir()
	cfg := anchorTestConfig("./mover-data")
	anchorAppDataDirAt(&cfg, dir, dir)
	if cfg.App.DataDir != filepath.Join(dir, "mover-data") {
		t.Fatalf("same-dir dataDir = %q", cfg.App.DataDir)
	}
	if _, err := os.Stat(filepath.Join(dir, "mover-data")); !os.IsNotExist(err) {
		t.Fatalf("anchoring created %s: anchoring must not create the data dir (the loop's own MkdirAll does)", filepath.Join(dir, "mover-data"))
	}

	abs := filepath.Join(dir, "elsewhere")
	cfg2 := anchorTestConfig(abs)
	anchorAppDataDirAt(&cfg2, dir, t.TempDir())
	if cfg2.App.DataDir != abs {
		t.Fatalf("absolute dataDir rewritten to %q", cfg2.App.DataDir)
	}
}

// The heartbeat's log path is absolute and sits inside the
// anchor, so an operator told the path can always find the
// witness.
func TestHostLogPathIsAnchored(t *testing.T) {
	exeDir := t.TempDir()
	cfg := anchorTestConfig("./mover-data")
	anchorAppDataDirAt(&cfg, exeDir, t.TempDir())
	p := hostLogPath(cfg)
	if !filepath.IsAbs(p) || filepath.Dir(p) != filepath.Join(exeDir, "mover-data") {
		t.Fatalf("hostLogPath = %q, want <exe>/mover-data/host.log", p)
	}
}

// The DACL status starts honest (unknown, not pinned-by-hope)
// and records what the deriver set.
func TestServiceDACLStatusRecord(t *testing.T) {
	if st := currentServiceDACLStatus(); st.State != "unknown" {
		t.Fatalf("initial DACL state = %q, want unknown (nothing derived yet)", st.State)
	}
	setServiceDACLStatus("default", "the plant's pin did not land (test)")
	st := currentServiceDACLStatus()
	if st.State != "default" || st.Detail == "" {
		t.Fatalf("DACL status = %+v, want default with its reason", st)
	}
	setServiceDACLStatus("unknown", "not checked in this run")
}

// The pinned-shape check, executed against SDDL strings as
// the SCM renders them: the restrictive descriptor reads as
// pinned (including when a rendering orders an ACE's rights
// differently from the pinned constant), and any descriptor
// that hands the interactive or service user a right over
// the service's life (stop, above all) reads as NOT pinned.
func TestServiceDACLPinnedShape(t *testing.T) {
	pinned := "D:(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;SY)" +
		"(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)" +
		"(A;;CCLCSWLOCRRC;;;IU)(A;;CCLCSWLOCRRC;;;SU)"
	if !serviceDACLPinnedShape(pinned) {
		t.Fatal("the restrictive descriptor does not read as pinned")
	}
	reordered := "D:(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;SY)" +
		"(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)" +
		"(A;;LCCCSWLOCRRC;;;IU)(A;;RCLCSWLOCRCC;;;SU)"
	if !serviceDACLPinnedShape(reordered) {
		t.Fatal("a rendering with reordered ACE rights does not read as pinned: the record would lie about a restrictive descriptor")
	}
	stoppable := "D:(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;SY)" +
		"(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)" +
		"(A;;CCLCSWWPLOCRRC;;;IU)(A;;CCLCSWLOCRRC;;;SU)"
	if serviceDACLPinnedShape(stoppable) {
		t.Fatal("a descriptor granting the interactive user SERVICE_STOP (WP) reads as pinned")
	}
	missing := "D:(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;SY)" +
		"(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)" +
		"(A;;CCLCSWLOCRRC;;;IU)"
	if serviceDACLPinnedShape(missing) {
		t.Fatal("a descriptor with no SU ACE at all reads as pinned")
	}
	if serviceDACLPinnedShape("") {
		t.Fatal("an empty descriptor reads as pinned")
	}
}

// The Fault 3 root cause, pinned as a source fact (the
// Windows call cannot execute in CI): the descriptor build
// must pass the descriptor's out-pointer to
// ConvertStringSecurityDescriptorToSecurityDescriptorW. The
// first plant on the owner's machine passed NULL there,
// which is ERROR_INVALID_PARAMETER by the API's contract,
// and every plant silently kept the platform default
// descriptor behind one log line.
func TestServiceDACLBuildPassesOutPointer(t *testing.T) {
	blob, err := os.ReadFile("service_windows.go")
	if err != nil {
		t.Fatalf("read service_windows.go: %v", err)
	}
	src := string(blob)
	if !strings.Contains(src, "uintptr(unsafe.Pointer(&sd))") {
		t.Error("service_windows.go lost the descriptor out-pointer in the ConvertStringSecurityDescriptor call: NULL there is the 2026-10-27 plant failure (ERROR_INVALID_PARAMETER, default descriptor kept)")
	}
	if !strings.Contains(src, "procSetServiceObjectSecurity") {
		t.Error("service_windows.go lost SetServiceObjectSecurity: the built descriptor is never applied to the service")
	}
}

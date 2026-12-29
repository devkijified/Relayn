package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"relayn-mover/internal/config"
	"relayn-mover/internal/inventory"
)

func prof(user, dir, sid string) inventory.Profile {
	return inventory.Profile{User: user, Dir: dir, SID: sid}
}

// Target selection: the config override wins, a single profile is
// the target, the console user is the default among several, and
// the list order is the deterministic fallback (which is how the
// headless.profiles override order decides on dev and in tests).
func TestSelectTarget(t *testing.T) {
	alice := prof("alice", "/profiles/alice", "S-1-5-21-1001")
	bob := prof("bob", "/profiles/bob", "S-1-5-21-1002")
	cases := []struct {
		name     string
		profiles []inventory.Profile
		forced   string
		console  string
		want     string // "" = no target
	}{
		{"no profiles", nil, "", "", ""},
		{"single profile", []inventory.Profile{alice}, "", "", "alice"},
		{"single profile, other console", []inventory.Profile{alice}, "", "bob", "alice"},
		{"config override wins", []inventory.Profile{alice, bob}, "bob", "alice", "bob"},
		{"config override is case-insensitive", []inventory.Profile{alice, bob}, "BOB", "", "bob"},
		{"config override naming nobody finds nobody", []inventory.Profile{alice, bob}, "carol", "", ""},
		{"console user is the default", []inventory.Profile{alice, bob}, "", "bob", "bob"},
		{"console user by SID", []inventory.Profile{alice, bob}, "", "S-1-5-21-1002", "bob"},
		{"unknown console falls back to first", []inventory.Profile{alice, bob}, "", "carol", "alice"},
		{"no console falls back to first", []inventory.Profile{bob, alice}, "", "", "bob"},
	}
	for _, c := range cases {
		got, ok := selectTarget(c.profiles, c.forced, c.console)
		if c.want == "" {
			if ok {
				t.Errorf("%s: got target %q, want none", c.name, got.User)
			}
			continue
		}
		if !ok || got.User != c.want {
			t.Errorf("%s: got (%q, %v), want %q", c.name, got.User, ok, c.want)
		}
	}
}

// The decision: only a Mover targets; config forces it; otherwise
// the machine context (SYSTEM / session 0) does.
func TestTargetingDecision(t *testing.T) {
	old := detectMachineContextFn
	defer func() { detectMachineContextFn = old }()

	mover := config.Defaults()
	mover.Role = "mover"

	detectMachineContextFn = func() (bool, string) { return false, "" }
	if on, _ := targetingDecision(mover); on {
		t.Error("a normal user session must not target")
	}

	detectMachineContextFn = func() (bool, string) { return true, "running as the SYSTEM account" }
	if on, why := targetingDecision(mover); !on || why == "" {
		t.Error("the machine context must switch targeting on, with its reason")
	}

	detectMachineContextFn = func() (bool, string) { return false, "" }
	forced := mover
	forced.Mover.TargetUser = "alice"
	if on, _ := targetingDecision(forced); !on {
		t.Error("a config targetUser must force targeting on")
	}

	admin := config.Defaults()
	admin.Role = "admin"
	admin.Mover.TargetUser = "alice"
	detectMachineContextFn = func() (bool, string) { return true, "session 0" }
	if on, _ := targetingDecision(admin); on {
		t.Error("an Admin never targets, whatever the context")
	}
}

// stageProfileTree writes a tiny machine-layout profile: one file
// in Documents and one Chrome payload file, and returns its root.
func stageProfileTree(t *testing.T, base, user, marker string) string {
	t.Helper()
	root := filepath.Join(base, user)
	write := func(rel string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(marker+" "+rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join("Documents", user+"-doc.txt"))
	write(filepath.Join("AppData", "Local", "Google", "Chrome", "User Data", "Default", "History"))
	return root
}

// The targeting scan covers the TARGET profile only, under the
// profiles/<user>/ namespace, and never the process profile or
// any other person's files.
func TestTargetScanCoversTargetOnly(t *testing.T) {
	base := t.TempDir()
	aliceDir := stageProfileTree(t, base, "alice", "alice")
	bobDir := stageProfileTree(t, base, "bob", "bob")

	cfg := config.Defaults()
	cfg.Mover.TargetUser = "alice"
	cfg.Headless.Profiles = []string{aliceDir, bobDir}
	cfg.App.DataDir = filepath.Join(base, "data")
	a := newApp(cfg)

	if !a.targetingOn() {
		t.Fatal("targeting must be on with a config targetUser")
	}
	on, user, users := a.targetingState()
	if !on || user != "alice" || len(users) != 2 {
		t.Fatalf("targeting state = (%v, %q, %v), want (true, alice, 2 profiles)", on, user, users)
	}

	res := a.scan() // the interactive scan routes through targeting
	sawDoc, sawBrowser := false, false
	for _, it := range res.Items {
		if !strings.HasPrefix(it.PackPath, "profiles/alice/") {
			t.Errorf("item outside the target namespace: %s", it.PackPath)
		}
		if strings.Contains(it.PackPath, "bob") {
			t.Errorf("another profile's file was scanned: %s", it.PackPath)
		}
		if it.DiskPath == filepath.Join(bobDir, "Documents", "bob-doc.txt") {
			t.Errorf("the scan read bob's disk file: %s", it.DiskPath)
		}
		if strings.HasSuffix(it.PackPath, "files/Documents/alice-doc.txt") {
			sawDoc = true
			if it.DiskPath != filepath.Join(aliceDir, "Documents", "alice-doc.txt") {
				t.Errorf("doc disk path = %s, want alice's own file", it.DiskPath)
			}
		}
		if it.Category == "browserPrep" {
			sawBrowser = true
		}
	}
	if !sawDoc {
		t.Error("the target's Documents file is missing from the scan")
	}
	if !sawBrowser {
		t.Error("the target's browser payload should be inventoried (it is excluded at pack time, not hidden)")
	}
}

// A job carrying the target scan mode (which startMove stamps on
// every interactive job while targeting is on, together with
// ExcludeBrowser) packs from the aimed profile's scan.
func TestScanForJobTargetMode(t *testing.T) {
	base := t.TempDir()
	aliceDir := stageProfileTree(t, base, "alice", "alice")
	cfg := config.Defaults()
	cfg.Mover.TargetUser = "alice"
	cfg.Headless.Profiles = []string{aliceDir}
	cfg.App.DataDir = filepath.Join(base, "data")
	a := newApp(cfg)
	if !a.targetingOn() {
		t.Fatal("targeting must be on")
	}
	res := a.scanForJob(&jobState{ScanMode: "target"})
	for _, it := range res.Items {
		if !strings.HasPrefix(it.PackPath, "profiles/alice/") {
			t.Errorf("target job scan item outside the namespace: %s", it.PackPath)
		}
	}
	if len(res.Items) == 0 {
		t.Error("target job scan found nothing")
	}
}

// The switcher re-aims the scan, and an unknown name is refused
// without moving the aim.
func TestSetTargetUserSwitchesScan(t *testing.T) {
	base := t.TempDir()
	aliceDir := stageProfileTree(t, base, "alice", "alice")
	bobDir := stageProfileTree(t, base, "bob", "bob")
	cfg := config.Defaults()
	cfg.Mover.TargetUser = "alice"
	cfg.Headless.Profiles = []string{aliceDir, bobDir}
	cfg.App.DataDir = filepath.Join(base, "data")
	a := newApp(cfg)

	if a.setTargetUser("carol") {
		t.Error("switching to an unknown profile must fail")
	}
	if _, user, _ := a.targetingState(); user != "alice" {
		t.Fatalf("a refused switch moved the target to %q", user)
	}
	if !a.setTargetUser("bob") {
		t.Fatal("switching to bob must succeed")
	}
	res := a.targetScan()
	for _, it := range res.Items {
		if !strings.HasPrefix(it.PackPath, "profiles/bob/") {
			t.Errorf("after the switch, item outside bob's namespace: %s", it.PackPath)
		}
	}
	if res.TotalFiles == 0 {
		t.Error("after the switch, the scan found nothing in bob's profile")
	}
}

// A forced target that does not exist is the no-profile state:
// targeting is on, there is no target, and the scan is empty. The
// system profile is never silently scanned in its place.
func TestTargetingNoProfile(t *testing.T) {
	base := t.TempDir()
	aliceDir := stageProfileTree(t, base, "alice", "alice")
	cfg := config.Defaults()
	cfg.Mover.TargetUser = "carol"
	cfg.Headless.Profiles = []string{aliceDir}
	cfg.App.DataDir = filepath.Join(base, "data")
	a := newApp(cfg)

	on, user, _ := a.targetingState()
	if !on {
		t.Fatal("targeting must be on (config forced it)")
	}
	if user != "" {
		t.Fatalf("target user = %q, want none", user)
	}
	res := a.targetScan()
	if res.TotalFiles != 0 || len(res.Items) != 0 {
		t.Fatalf("no-profile scan returned %d items, want 0", len(res.Items))
	}
}

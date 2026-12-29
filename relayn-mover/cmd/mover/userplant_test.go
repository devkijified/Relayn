package main

// The per-user plant decision, exercised with fakes on any
// platform: the Windows registry and file actions behind the
// seam are the only parts that cannot run here, and they are
// thin by design. The source guards at the bottom pin the two
// promises this rung makes: it writes only under the current
// user's hive, and it never asks for elevation.

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// fakeUserPlant records every probe and action call in order,
// so a test can assert both the outcome and exactly what the
// decision touched (crucially: nothing, on the skip paths).
type fakeUserPlant struct {
	installed     bool
	installedErr  error
	privileged    bool
	copy          bool
	needed        bool
	neededErr     error
	plantedNewer  bool
	olderErr      error
	copyErr       error
	registerErr   error
	unregisterErr error
	launchErr     error
	removeErr     error
	calls         []string
}

func (f *fakeUserPlant) ServiceInstalled() (bool, error) {
	f.calls = append(f.calls, "serviceinstalled?")
	return f.installed, f.installedErr
}

func (f *fakeUserPlant) Privileged() bool {
	f.calls = append(f.calls, "privileged?")
	return f.privileged
}

func (f *fakeUserPlant) IsInstalledCopy() bool {
	f.calls = append(f.calls, "iscopy?")
	return f.copy
}

func (f *fakeUserPlant) InstallNeeded() (bool, error) {
	f.calls = append(f.calls, "installneeded?")
	return f.needed, f.neededErr
}

func (f *fakeUserPlant) PlantedOlder() (bool, error) {
	f.calls = append(f.calls, "plantedolder?")
	return !f.plantedNewer, f.olderErr
}

func (f *fakeUserPlant) CopySelf() error {
	f.calls = append(f.calls, "copy")
	return f.copyErr
}

func (f *fakeUserPlant) RegisterLogon() error {
	f.calls = append(f.calls, "register")
	return f.registerErr
}

func (f *fakeUserPlant) UnregisterLogon() error {
	f.calls = append(f.calls, "unregister")
	return f.unregisterErr
}

func (f *fakeUserPlant) LaunchInstalled() error {
	f.calls = append(f.calls, "launch")
	return f.launchErr
}

func (f *fakeUserPlant) RemoveArtifacts() error {
	f.calls = append(f.calls, "remove")
	return f.removeErr
}

func checkUserPlant(t *testing.T, f *fakeUserPlant, want userPlantOutcome, wantCalls []string) {
	t.Helper()
	got := decideUserPlant(f, f)
	if got != want {
		t.Fatalf("outcome = %v, want %v (calls %v)", got, want, f.calls)
	}
	if !equalStrings(f.calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", f.calls, wantCalls)
	}
}

// A probe error skips the rung and touches nothing: the run
// falls back exactly as it did before this rung existed.
func TestUserPlantProbeErrorSkips(t *testing.T) {
	f := &fakeUserPlant{installedErr: errors.New("boom")}
	checkUserPlant(t, f, userPlantSkip, []string{"serviceinstalled?"})
}

// Service installed, and this process is not the per-user
// copy: the service owns the machine, the rung skips.
func TestUserPlantServiceInstalledSkipsForOtherCopy(t *testing.T) {
	f := &fakeUserPlant{installed: true}
	checkUserPlant(t, f, userPlantSkip, []string{"serviceinstalled?", "iscopy?"})
}

// Service installed, and this process IS the per-user copy:
// the copy unregisters its logon entry and retires, whether
// or not the removal itself succeeds.
func TestUserPlantInstalledCopyRetiresWhenServicePlanted(t *testing.T) {
	f := &fakeUserPlant{installed: true, copy: true}
	checkUserPlant(t, f, userPlantRetire,
		[]string{"serviceinstalled?", "iscopy?", "unregister"})

	f = &fakeUserPlant{installed: true, copy: true, unregisterErr: errors.New("boom")}
	checkUserPlant(t, f, userPlantRetire,
		[]string{"serviceinstalled?", "iscopy?", "unregister"})
}

// A privileged process never plants per-user: the service
// rung owns its run, and no logon entry may land under the
// administrator's own account by accident.
func TestUserPlantPrivilegedSkips(t *testing.T) {
	f := &fakeUserPlant{privileged: true}
	checkUserPlant(t, f, userPlantSkip, []string{"serviceinstalled?", "privileged?"})
}

// The planted copy starting at logon, no service anywhere:
// it runs the loop in per-user mode and touches nothing.
func TestUserPlantInstalledCopyRunsLoop(t *testing.T) {
	f := &fakeUserPlant{copy: true}
	checkUserPlant(t, f, userPlantRunLoop,
		[]string{"serviceinstalled?", "privileged?", "iscopy?"})
}

// The fresh plant happy path: copy, register, launch, in
// that order, and the run is done. (The differing-bytes case
// now asks the stamp question, plantedolder?, before the
// copy: an older plant is replaced, the case pinned next.)
func TestUserPlantFreshPlantHappyPath(t *testing.T) {
	f := &fakeUserPlant{needed: true}
	checkUserPlant(t, f, userPlantPlanted,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?", "plantedolder?", "copy", "register", "launch"})
}

// The bytes differ because the PLANTED copy is the newer
// build (this run is a stale delivered file): the copy is
// skipped, so an older launcher never downgrades the plant,
// while the logon entry is still written and the planted
// (newer) copy still launched.
func TestUserPlantNeverDowngradesNewerPlant(t *testing.T) {
	f := &fakeUserPlant{needed: true, plantedNewer: true}
	checkUserPlant(t, f, userPlantPlanted,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?", "plantedolder?", "register", "launch"})
}

// The stamp question failing falls back to the bytes rule
// exactly as it stood: the copy goes ahead.
func TestUserPlantOlderCheckErrorCopiesByBytes(t *testing.T) {
	f := &fakeUserPlant{needed: true, olderErr: errors.New("boom")}
	checkUserPlant(t, f, userPlantPlanted,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?", "plantedolder?", "copy", "register", "launch"})
}

// Planted bytes already match: no copy, but the logon entry
// is still written and the planted copy still launched (a
// copy can be in place with its entry missing).
func TestUserPlantNoCopyWhenBytesMatch(t *testing.T) {
	f := &fakeUserPlant{needed: false}
	checkUserPlant(t, f, userPlantPlanted,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?", "register", "launch"})
}

// Failures skip the plant at the step that failed, and no
// later step runs: no launch without a register, no register
// without a copy.
func TestUserPlantPlantFailuresSkip(t *testing.T) {
	boom := errors.New("boom")

	f := &fakeUserPlant{neededErr: boom}
	checkUserPlant(t, f, userPlantSkip,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?"})

	f = &fakeUserPlant{needed: true, copyErr: boom}
	checkUserPlant(t, f, userPlantSkip,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?", "plantedolder?", "copy"})

	f = &fakeUserPlant{needed: true, registerErr: boom}
	checkUserPlant(t, f, userPlantSkip,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?", "plantedolder?", "copy", "register"})

	f = &fakeUserPlant{needed: true, launchErr: boom}
	checkUserPlant(t, f, userPlantSkip,
		[]string{"serviceinstalled?", "privileged?", "iscopy?", "installneeded?", "plantedolder?", "copy", "register", "launch"})
}

// The promotion cleanup goes through RemoveArtifacts and
// never fails its caller, success or failure alike.
func TestUserPlantCleanupBestEffort(t *testing.T) {
	f := &fakeUserPlant{}
	cleanupUserPlantArtifacts(f)
	if !equalStrings(f.calls, []string{"remove"}) {
		t.Fatalf("calls = %v, want [remove]", f.calls)
	}

	f = &fakeUserPlant{removeErr: errors.New("boom")}
	cleanupUserPlantArtifacts(f)
	if !equalStrings(f.calls, []string{"remove"}) {
		t.Fatalf("calls = %v, want [remove]", f.calls)
	}
}

// Source guards: the Windows half writes the logon entry
// under the current user's hive only (the machine hive and
// its root key number must never appear), and the neutral
// decision holds no elevation machinery at all.
func TestUserPlantSourceGuards(t *testing.T) {
	win, err := os.ReadFile("userplant_windows.go")
	if err != nil {
		t.Fatalf("read userplant_windows.go: %v", err)
	}
	winSrc := string(win)
	if !strings.Contains(winSrc, `Software\Microsoft\Windows\CurrentVersion\Run`) {
		t.Fatal("userplant_windows.go does not name the per-user Run key path")
	}
	if !strings.Contains(winSrc, "HKEY_CURRENT_USER") && !strings.Contains(winSrc, "0x80000001") {
		t.Fatal("userplant_windows.go does not name the current user hive")
	}
	if strings.Contains(winSrc, "HKEY_LOCAL_MACHINE") || strings.Contains(winSrc, "0x80000002") {
		t.Fatal("userplant_windows.go touches the machine hive; the per-user rung writes under the current user only")
	}

	neutral, err := os.ReadFile("userplant.go")
	if err != nil {
		t.Fatalf("read userplant.go: %v", err)
	}
	neutralSrc := string(neutral)
	if strings.Contains(neutralSrc, "ShellExecute") || strings.Contains(neutralSrc, "runas") {
		t.Fatal("userplant.go holds elevation machinery; this rung never asks for elevation")
	}
}

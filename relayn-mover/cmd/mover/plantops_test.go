package main

// The SC plant protocol decisions, exercised with fakes on
// any platform: the Windows SCM seam behind plantProbe and
// plantActions is the only part that cannot run here, and it
// is thin by design.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// fakePlant is both the probe and the actions. Probe reads
// answer from the mutable state fields; actions record their
// call order in actions and apply the state change the real
// action would (install registers at the fixed path and
// starts, repair re-points, start runs), unless an error knob
// says otherwise.
type fakePlant struct {
	privileged  bool
	isFixedCopy bool
	fixedPath   string
	fixedSize   int64
	fixedSizes  []int64 // when set, FixedSize pops one per call
	selfSize    int64
	installed   bool
	binPath     string
	running     bool
	startType   uint32

	installedErr  error
	ensureDirErr  error
	newer         bool
	newerErr      error
	copyErr       error
	installErrs   []error // popped one per InstallAtFixed call
	deleteOnlyErr error
	repairErr     error
	autoErr       error
	startErr      error
	stopErr       error
	startNoEffect bool // StartService succeeds but Running stays false
	stopDelErr    error
	removeFixedE  error
	removeRegErr  error
	adoptErr      error

	actions []string
}

func newFakePlant() *fakePlant {
	return &fakePlant{
		fixedPath: `C:\ProgramData\Relayn\Host\RelaynHost.exe`,
		fixedSize: 100,
		selfSize:  100,
		startType: serviceAutoStartType,
	}
}

func (f *fakePlant) Privileged() bool  { return f.privileged }
func (f *fakePlant) IsFixedCopy() bool { return f.isFixedCopy }
func (f *fakePlant) FixedPath() string { return f.fixedPath }
func (f *fakePlant) SelfSize() (int64, error) {
	return f.selfSize, nil
}
func (f *fakePlant) FixedSize() (int64, error) {
	if len(f.fixedSizes) > 0 {
		v := f.fixedSizes[0]
		f.fixedSizes = f.fixedSizes[1:]
		return v, nil
	}
	return f.fixedSize, nil
}
func (f *fakePlant) ServiceInstalled() (bool, error) { return f.installed, f.installedErr }
func (f *fakePlant) ServiceBinPath() (string, error) { return f.binPath, nil }
func (f *fakePlant) ServiceRunning() (bool, error)   { return f.running, nil }
func (f *fakePlant) ServiceStartType() (uint32, error) {
	return f.startType, nil
}
func (f *fakePlant) NewerThanPlanted() (bool, error) { return f.newer, f.newerErr }

func (f *fakePlant) EnsureFixedDir() error {
	f.actions = append(f.actions, "ensuredir")
	return f.ensureDirErr
}
func (f *fakePlant) CopyToFixed() error {
	f.actions = append(f.actions, "copy")
	return f.copyErr
}
func (f *fakePlant) InstallAtFixed() error {
	f.actions = append(f.actions, "install")
	if len(f.installErrs) > 0 {
		err := f.installErrs[0]
		f.installErrs = f.installErrs[1:]
		if err != nil {
			return err
		}
	}
	f.installed = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	f.running = true
	return nil
}
func (f *fakePlant) DeleteServiceOnly() error {
	f.actions = append(f.actions, "deleteonly")
	return f.deleteOnlyErr
}
func (f *fakePlant) RepairToFixed() error {
	f.actions = append(f.actions, "repair")
	if f.repairErr != nil {
		return f.repairErr
	}
	f.binPath = "\"" + f.fixedPath + "\" service run"
	return nil
}
func (f *fakePlant) EnsureAutoStart() error {
	f.actions = append(f.actions, "autostart")
	if f.autoErr != nil {
		return f.autoErr
	}
	f.startType = serviceAutoStartType
	return nil
}
func (f *fakePlant) StartService() error {
	f.actions = append(f.actions, "start")
	if f.startErr != nil {
		return f.startErr
	}
	if !f.startNoEffect {
		f.running = true
	}
	return nil
}
func (f *fakePlant) StopService() error {
	f.actions = append(f.actions, "stop")
	if f.stopErr != nil {
		return f.stopErr
	}
	f.running = false
	return nil
}
func (f *fakePlant) StopAndDeleteService() error {
	f.actions = append(f.actions, "stopdelete")
	if f.stopDelErr != nil {
		return f.stopDelErr
	}
	f.installed = false
	f.running = false
	return nil
}
func (f *fakePlant) RemoveFixedFiles() error {
	f.actions = append(f.actions, "removefixed")
	return f.removeFixedE
}
func (f *fakePlant) RemoveRegisteredExe(path string) error {
	f.actions = append(f.actions, "removereg:"+path)
	return f.removeRegErr
}
func (f *fakePlant) AdoptFrom(dir string) error {
	f.actions = append(f.actions, "adopt:"+dir)
	return f.adoptErr
}

func checkPlantActions(t *testing.T, f *fakePlant, want []string) {
	t.Helper()
	if !equalStrings(f.actions, want) {
		t.Fatalf("actions = %v, want %v", f.actions, want)
	}
}

// Unprivileged: the plant refuses before touching anything.
func TestPlantSilentUnprivilegedTouchesNothing(t *testing.T) {
	f := newFakePlant()
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	checkPlantActions(t, f, nil)
}

// The happy path from a foreign copy (a Downloads file run by
// a SYSTEM tool): ensure the home, copy, install, done.
func TestPlantSilentHappyPathFromForeignCopy(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	if code := runPlantSilent(f, f); code != 0 {
		t.Fatalf("code = %d, want 0 (actions %v)", code, f.actions)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "install"})
}

// Running from the fixed home itself skips the copy entirely.
func TestPlantSilentFromFixedCopySkipsCopy(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.isFixedCopy = true
	f.installed = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	f.running = true
	if code := runPlantSilent(f, f); code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	checkPlantActions(t, f, []string{"ensuredir"})
}

// A running plant and a newer launcher: the service is
// stopped BEFORE the copy (a running service holds its image
// open, and copying over it is the abort this ordering
// closes), then the flow starts the stopped service on the
// new binary and the final gate passes.
func TestPlantSilentRunningNewerStopsBeforeCopy(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.running = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	f.newer = true
	if code := runPlantSilent(f, f); code != 0 {
		t.Fatalf("code = %d, want 0 (actions %v)", code, f.actions)
	}
	checkPlantActions(t, f, []string{"ensuredir", "stop", "copy", "start"})
	if !f.running {
		t.Fatal("the service must be running the new build at the end")
	}
}

// A running plant on this build already (or a newer one): no
// stop, no copy; the final gate verifies the standing plant
// and the run is a quiet success.
func TestPlantSilentRunningSameBuildSkipsCopy(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.running = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	if code := runPlantSilent(f, f); code != 0 {
		t.Fatalf("code = %d, want 0 (actions %v)", code, f.actions)
	}
	checkPlantActions(t, f, []string{"ensuredir"})
}

// The update's copy failing after the stop: the run fails,
// but the old service is started again first, so the machine
// is never left without its Host by a failed update.
func TestPlantSilentRunningUpdateCopyFailureRestartsOld(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.running = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	f.newer = true
	f.copyErr = errors.New("disk full")
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1 (actions %v)", code, f.actions)
	}
	checkPlantActions(t, f, []string{"ensuredir", "stop", "copy", "start"})
	if !f.running {
		t.Fatal("the old service must be running again after the failed update")
	}
}

// A copy that lands short is copied once more, then the plant
// proceeds; a copy that never matches stops the plant after
// exactly two copies.
func TestPlantSilentCopySizeRetry(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.fixedSizes = []int64{10, 100}
	if code := runPlantSilent(f, f); code != 0 {
		t.Fatalf("code = %d, want 0 (actions %v)", code, f.actions)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "copy", "install"})

	f = newFakePlant()
	f.privileged = true
	f.fixedSize = 10
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "copy"})
}

// A copy error stops the plant before any service work.
func TestPlantSilentCopyErrorStops(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.copyErr = errors.New("disk full")
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy"})
}

// The marked-for-delete install failure deletes the old
// registration and installs once more; any other install
// error is final.
func TestPlantSilentMarkedForDeleteRetries(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installErrs = []error{fmt.Errorf("%w: CreateService: The specified service has been marked for deletion.", errServiceMarkedForDelete), nil}
	if code := runPlantSilent(f, f); code != 0 {
		t.Fatalf("code = %d, want 0 (actions %v)", code, f.actions)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "install", "deleteonly", "install"})

	f = newFakePlant()
	f.privileged = true
	f.installErrs = []error{errors.New("access denied")}
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "install"})
}

// Installed but registered at a foreign path (the Downloads
// registration that stranded the owner in October): the plant
// re-points it at the fixed home, corrects a Manual start
// type, adopts the machine state from the old home (so the
// moved service keeps its enrollment), and starts it.
func TestPlantSilentRepairsForeignRegistration(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.binPath = `"C:\Users\Administrator\Downloads\RelaynHost.exe" service run`
	f.startType = 3
	if code := runPlantSilent(f, f); code != 0 {
		t.Fatalf("code = %d, want 0 (actions %v)", code, f.actions)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "repair", "autostart",
		`adopt:C:\Users\Administrator\Downloads`, "start"})
}

// A foreign registration whose state cannot be adopted is a
// failed plant: starting the moved service anyway would
// enroll the machine as a stranger, so the plant stops
// before the start.
func TestPlantSilentAdoptionFailure(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.binPath = `"C:\Users\Administrator\Downloads\RelaynHost.exe" service run`
	f.adoptErr = errors.New("disk full")
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "repair",
		`adopt:C:\Users\Administrator\Downloads`})
}

// A repair failure is a plant failure: the registration still
// points at the wrong file, so the plant must not claim 0.
func TestPlantSilentRepairFailure(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.binPath = `"C:\Users\Administrator\Downloads\RelaynHost.exe" service run`
	f.repairErr = errors.New("access denied")
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	checkPlantActions(t, f, []string{"ensuredir", "copy", "repair"})
}

// The final gate: a start that reports success but leaves the
// service down is a failed plant.
func TestPlantSilentFinalGate(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	f.startNoEffect = true
	if code := runPlantSilent(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
}

// Verify is green only for running-at-fixed, and it never
// touches an action in any case.
func TestPlantVerifyMatrix(t *testing.T) {
	f := newFakePlant()
	f.privileged = true
	f.installed = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	f.running = true
	var out bytes.Buffer
	if code := runPlantVerify(f, &out); code != 0 {
		t.Fatalf("running at fixed: code = %d, want 0\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "running: yes") {
		t.Fatalf("verify output missing the running line:\n%s", out.String())
	}
	checkPlantActions(t, f, nil)

	f = newFakePlant()
	f.installed = true
	f.binPath = `"C:\Users\Administrator\Downloads\RelaynHost.exe" service run`
	f.running = true
	out.Reset()
	if code := runPlantVerify(f, &out); code != 1 {
		t.Fatalf("running at foreign path: code = %d, want 1", code)
	}
	checkPlantActions(t, f, nil)

	f = newFakePlant()
	out.Reset()
	if code := runPlantVerify(f, &out); code != 1 {
		t.Fatalf("not installed: code = %d, want 1", code)
	}
	if !strings.Contains(out.String(), "not installed") {
		t.Fatalf("verify output missing the not-installed line:\n%s", out.String())
	}

	f = newFakePlant()
	f.installed = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	out.Reset()
	if code := runPlantVerify(f, &out); code != 1 {
		t.Fatalf("stopped: code = %d, want 1", code)
	}
	checkPlantActions(t, f, nil)
}

// Uninstall order: delete the service first, then the foreign
// registered file, then the fixed home files.
func TestPlantUninstallOrderAndForeignExe(t *testing.T) {
	f := newFakePlant()
	f.installed = true
	f.binPath = `"C:\Users\Administrator\Downloads\RelaynHost.exe" service run`
	if code := runPlantUninstall(f, f); code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	checkPlantActions(t, f, []string{
		"stopdelete",
		`removereg:C:\Users\Administrator\Downloads\RelaynHost.exe`,
		"removefixed",
	})
}

// Uninstall with the service at the fixed home touches no
// foreign file; uninstall with no service still cleans the
// fixed home and succeeds.
func TestPlantUninstallFixedAndAbsent(t *testing.T) {
	f := newFakePlant()
	f.installed = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	if code := runPlantUninstall(f, f); code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	checkPlantActions(t, f, []string{"stopdelete", "removefixed"})

	f = newFakePlant()
	if code := runPlantUninstall(f, f); code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	checkPlantActions(t, f, []string{"removefixed"})
}

// A failed service delete is the one uninstall failure that
// returns 1, and no file is touched after it.
func TestPlantUninstallDeleteFailure(t *testing.T) {
	f := newFakePlant()
	f.installed = true
	f.binPath = "\"" + f.fixedPath + "\" service run"
	f.stopDelErr = errors.New("access denied")
	if code := runPlantUninstall(f, f); code != 1 {
		t.Fatalf("code = %d, want 1", code)
	}
	checkPlantActions(t, f, []string{"stopdelete"})
}

// The argument spellings, including the toolbox defaults.
func TestPlantArgKindSpellings(t *testing.T) {
	for _, a := range []string{"--plant-silent", "plant-silent", "--service-install"} {
		if k, ok := plantArgKind(a); !ok || k != plantSilent {
			t.Fatalf("plantArgKind(%q) = %v, %v; want plantSilent, true", a, k, ok)
		}
	}
	for _, a := range []string{"--plant-verify", "plant-verify", "--harden-verify"} {
		if k, ok := plantArgKind(a); !ok || k != plantVerify {
			t.Fatalf("plantArgKind(%q) = %v, %v; want plantVerify, true", a, k, ok)
		}
	}
	for _, a := range []string{"--plant-uninstall", "plant-uninstall", "--harden-uninstall"} {
		if k, ok := plantArgKind(a); !ok || k != plantUninstall {
			t.Fatalf("plantArgKind(%q) = %v, %v; want plantUninstall, true", a, k, ok)
		}
	}
	if _, ok := plantArgKind("service"); ok {
		t.Fatal("plantArgKind(\"service\") claimed a plant operation")
	}
}

// The launch-line parser the decisions lean on.
func TestPlantBinPathExe(t *testing.T) {
	cases := map[string]string{
		`"C:\a b\RelaynHost.exe" service run`: `C:\a b\RelaynHost.exe`,
		`C:\RelaynHost.exe service run`:       `C:\RelaynHost.exe`,
		`  "C:\RelaynHost.exe"  `:             `C:\RelaynHost.exe`,
		``:                                    ``,
	}
	for in, want := range cases {
		if got := plantBinPathExe(in); got != want {
			t.Fatalf("plantBinPathExe(%q) = %q, want %q", in, got, want)
		}
	}
}

// The fence, pinned in source: the plant protocol never
// touches the machine's protections and never falls back to a
// foreground run.
func TestPlantOpsSourceGuards(t *testing.T) {
	for _, name := range []string{"plantops.go", "plantops_windows.go", "plantops_other.go"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(raw)
		for _, banned := range []string{
			"Add-MpPreference", "Set-MpPreference", "Zone.Identifier",
			"certutil", "TrustedPublisher", "ShellExecute", "runas",
			"runHeadlessLoop",
		} {
			if strings.Contains(src, banned) {
				t.Fatalf("%s contains banned %q", name, banned)
			}
		}
	}
	raw, err := os.ReadFile("plantops_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ProgramData", "Relayn", "Host"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("plantops_windows.go missing %q", want)
		}
	}
	// The bare-run self-plant routes first installs through
	// the fixed-home plant (service_windows.go): a privileged
	// double-click in Downloads must never register there.
	svc, err := os.ReadFile("service_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"newPlantWin", "runPlantSilent"} {
		if !strings.Contains(string(svc), want) {
			t.Fatalf("service_windows.go missing the fixed-home routing %q", want)
		}
	}
}

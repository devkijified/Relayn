package main

// The self-plant decision, exercised with fakes on any platform:
// the Windows SCM probe behind the seam is the only part that
// cannot run here, and it is thin by design.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// fakeSelfPlant records every probe and action call in order,
// so a test can assert both the outcome and exactly what the
// decision touched (crucially: nothing, in the service-run
// context).
type fakeSelfPlant struct {
	installed  bool
	running    bool
	privileged bool
	startType  uint32 // 0 = the fake reports Automatic (2)
	binPath    string // empty = the fake reports the fixed home
	fixedPath  string // empty = the default fixed home below
	instErr    error
	runErr     error
	stErr      error
	binErr     error
	installErr error
	newer      bool
	newerErr   error
	startErr   error
	startErrs  []error // when set, Start pops one error per call
	repairErr  error
	autoErr    error
	stopErr    error
	plantErr   error
	adoptErr   error
	calls      []string
}

// fakeFixedPath is the fake's fixed home, Windows-shaped like
// the real registration the decisions compare against.
const fakeFixedPath = `C:\ProgramData\Relayn\Host\RelaynHost.exe`

func (f *fakeSelfPlant) Installed(name string) (bool, error) {
	f.calls = append(f.calls, "installed?")
	return f.installed, f.instErr
}

func (f *fakeSelfPlant) Running(name string) (bool, error) {
	f.calls = append(f.calls, "running?")
	return f.running, f.runErr
}

func (f *fakeSelfPlant) StartType(name string) (uint32, error) {
	f.calls = append(f.calls, "starttype?")
	if f.startType == 0 {
		return serviceAutoStartType, f.stErr
	}
	return f.startType, f.stErr
}

func (f *fakeSelfPlant) BinPath(name string) (string, error) {
	f.calls = append(f.calls, "binpath?")
	if f.binPath != "" {
		return f.binPath, f.binErr
	}
	return `"` + f.FixedPath() + `" service run`, f.binErr
}

func (f *fakeSelfPlant) FixedPath() string {
	if f.fixedPath != "" {
		return f.fixedPath
	}
	return fakeFixedPath
}

func (f *fakeSelfPlant) SetAutoStart() error {
	f.calls = append(f.calls, "setautostart")
	return f.autoErr
}

func (f *fakeSelfPlant) Stop() error {
	f.calls = append(f.calls, "stop")
	if f.stopErr != nil {
		return f.stopErr
	}
	f.running = false
	return nil
}

func (f *fakeSelfPlant) PlantAtFixed() error {
	f.calls = append(f.calls, "plantatfixed")
	if f.plantErr != nil {
		return f.plantErr
	}
	f.binPath = `"` + f.FixedPath() + `" service run`
	return nil
}

func (f *fakeSelfPlant) AdoptFrom(dir string) error {
	f.calls = append(f.calls, "adopt:"+dir)
	return f.adoptErr
}

func (f *fakeSelfPlant) Privileged() bool {
	f.calls = append(f.calls, "privileged?")
	return f.privileged
}

func (f *fakeSelfPlant) NewerThanPlanted() (bool, error) {
	f.calls = append(f.calls, "newer?")
	return f.newer, f.newerErr
}

func (f *fakeSelfPlant) Install() error {
	f.calls = append(f.calls, "install")
	return f.installErr
}

func (f *fakeSelfPlant) Start() error {
	f.calls = append(f.calls, "start")
	var err error
	if len(f.startErrs) > 0 {
		err = f.startErrs[0]
		f.startErrs = f.startErrs[1:]
	} else {
		err = f.startErr
	}
	if err == nil {
		f.running = true
	}
	return err
}

func (f *fakeSelfPlant) RepairBinPath() error {
	f.calls = append(f.calls, "repairbinpath")
	return f.repairErr
}

func checkSelfPlant(t *testing.T, f *fakeSelfPlant, ctx selfPlantContext, want selfPlantOutcome, wantCalls []string) {
	t.Helper()
	got := decideSelfPlant(ctx, "RelaynMover", f, f)
	if got != want {
		t.Fatalf("outcome = %v, want %v (calls %v)", got, want, f.calls)
	}
	if !equalStrings(f.calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", f.calls, wantCalls)
	}
}

// Not installed, privileged: install (the full service install
// path behind the action) then start, and exit as planted.
func TestSelfPlantInstallsAndStartsWhenPrivileged(t *testing.T) {
	f := &fakeSelfPlant{privileged: true}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantPlanted,
		[]string{"installed?", "privileged?", "install", "start"})
}

// Installed but stopped: start only, never reinstall. (Every
// installed case now reads the registered path first: the
// migration check that tells a fixed-home plant from a
// foreign one; and every stopped case now asks the stamp
// question, newer?, before the start: a newer launcher
// replaces the binary first, pinned separately below.)
func TestSelfPlantStartsStoppedServiceOnly(t *testing.T) {
	f := &fakeSelfPlant{installed: true}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantStarted,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "start"})
}

// Installed and running, same build: a quiet no-op. (The
// running case now asks the stamp question, newer?, before
// concluding: a newer launcher takes the update path pinned
// separately below.)
func TestSelfPlantNoOpWhenAlreadyRunning(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?"})
}

// Installed with a Manual start type (the leftover the owner
// found live in his Services list, 2026-10-27): a privileged
// run corrects it to Automatic as part of the decision, in
// both the running and the stopped case, without changing the
// outcome.
func TestSelfPlantCorrectsManualStartType(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, privileged: true, startType: 3}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "starttype?", "privileged?", "setautostart", "running?", "newer?"})

	f = &fakeSelfPlant{installed: true, privileged: true, startType: 3}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantStarted,
		[]string{"installed?", "binpath?", "starttype?", "privileged?", "setautostart", "running?", "newer?", "start"})
}

// The same Manual registration under an unprivileged run is
// reported but never corrected: the attempt would only fail,
// and the log line already names the fix (run the Host as
// administrator once).
func TestSelfPlantLeavesManualStartTypeWhenUnprivileged(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, startType: 3}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "starttype?", "privileged?", "running?", "newer?"})
}

// Not installed, no privilege: no install attempt, no pretence;
// fall back to the foreground loop.
func TestSelfPlantForegroundWhenUnprivileged(t *testing.T) {
	f := &fakeSelfPlant{}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "privileged?"})
}

// The service-run context skips before touching the probe at
// all: the SCM path can never self-install recursively.
func TestSelfPlantSkipsInServiceRunContext(t *testing.T) {
	f := &fakeSelfPlant{privileged: true}
	checkSelfPlant(t, f, selfPlantServiceRun, selfPlantSkip, nil)
}

// Failures land in the foreground with a log, never in silence:
// a probe error, an install error and a start error each fall
// back instead of exiting or pretending.
func TestSelfPlantForegroundOnErrors(t *testing.T) {
	boom := errors.New("boom")

	f := &fakeSelfPlant{instErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?"})

	f = &fakeSelfPlant{installed: true, runErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "binpath?", "starttype?", "running?"})

	f = &fakeSelfPlant{privileged: true, installErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "privileged?", "install"})

	f = &fakeSelfPlant{privileged: true, startErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "privileged?", "install", "start"})

	f = &fakeSelfPlant{installed: true, startErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "start"})
}

// The registered program file is missing (the owner deleted
// the old exe; the browser named the replacement
// "RelaynHost (1).exe", found live 2026-10-27): the start
// failure carries the sentinel, and the decision repairs the
// registration to the current copy and retries the start
// instead of falling back to a foreground window the owner
// must babysit. The outcome is Started, like any stopped
// service the run brought up.
func TestSelfPlantRepairsMissingBinaryAndStarts(t *testing.T) {
	missing := fmt.Errorf("%w: StartService: The system cannot find the file specified.", errStartBinaryMissing)
	f := &fakeSelfPlant{installed: true, startErrs: []error{missing, nil}}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantStarted,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "start", "repairbinpath", "start"})
}

// The repair itself failing, or the retried start still
// failing, lands in the foreground with the failure logged,
// exactly like every other unfixable plant problem.
func TestSelfPlantForegroundWhenRepairCannotLand(t *testing.T) {
	boom := errors.New("boom")
	missing := fmt.Errorf("%w: StartService: The system cannot find the file specified.", errStartBinaryMissing)

	f := &fakeSelfPlant{installed: true, startErrs: []error{missing}, repairErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "start", "repairbinpath"})

	f = &fakeSelfPlant{installed: true, startErrs: []error{missing, boom}}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "start", "repairbinpath", "start"})
}

// A start failure that is NOT the missing-binary shape never
// triggers a repair: the registration is not the problem.
func TestSelfPlantNoRepairForOtherStartFailures(t *testing.T) {
	f := &fakeSelfPlant{installed: true, startErr: errors.New("access denied")}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "start"})
}

// fakeForeignBin is a registration stranded in Downloads, the
// shape the owner's early plant left on his server.
const fakeForeignBin = `"C:\Users\Administrator\Downloads\RelaynHost.exe" service run`

const fakeForeignHome = `C:\Users\Administrator\Downloads`

// Installed at a foreign path and RUNNING, under a privileged
// bare run: the plant migrates instead of deferring to the
// foreign service. The service is stopped, the plant moves to
// the fixed home, the machine state is adopted from the old
// home, the service starts, and the run exits only once the
// service is confirmed running at the fixed path.
func TestSelfPlantMigratesForeignRunning(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, privileged: true, binPath: fakeForeignBin}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantMigrated,
		[]string{"installed?", "binpath?", "privileged?", "running?", "stop",
			"plantatfixed", "adopt:" + fakeForeignHome, "start", "binpath?", "running?"})
}

// Installed at a foreign path and STOPPED: the same migration
// with no stop to make.
func TestSelfPlantMigratesForeignStopped(t *testing.T) {
	f := &fakeSelfPlant{installed: true, privileged: true, binPath: fakeForeignBin}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantMigrated,
		[]string{"installed?", "binpath?", "privileged?", "running?",
			"plantatfixed", "adopt:" + fakeForeignHome, "start", "binpath?", "running?"})
}

// Installed at a foreign path but the run is NOT privileged:
// no migration is attempted (moving a plant spends rights
// this process does not hold), and the ordinary ladder rules:
// the running foreign service is left doing the work, exactly
// as today.
func TestSelfPlantForeignRegistrationUnprivilegedStays(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, binPath: fakeForeignBin}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "privileged?", "starttype?", "running?", "newer?"})
}

// Installed at the fixed home under a privileged run: the
// migration check reads the registration, finds it home, and
// steps aside before any privilege question or mutation: the
// ordinary ladder rules untouched.
func TestSelfPlantFixedHomeNeverMigrates(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, privileged: true}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?"})
}

// A migration step that fails falls back to the ordinary
// ladder with the reason logged, never to silence and never
// to a pretended migration: a failed stop leaves the running
// service doing the work; a failed plant or a failed adoption
// leaves the (stopped) service to the ladder's start.
func TestSelfPlantMigrationFailureFallsBack(t *testing.T) {
	boom := errors.New("boom")

	f := &fakeSelfPlant{installed: true, running: true, privileged: true, binPath: fakeForeignBin, stopErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "privileged?", "running?", "stop", "starttype?", "running?", "newer?"})

	f = &fakeSelfPlant{installed: true, privileged: true, binPath: fakeForeignBin, plantErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantStarted,
		[]string{"installed?", "binpath?", "privileged?", "running?", "plantatfixed", "starttype?", "running?", "newer?", "start"})

	f = &fakeSelfPlant{installed: true, privileged: true, binPath: fakeForeignBin, adoptErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantStarted,
		[]string{"installed?", "binpath?", "privileged?", "running?", "plantatfixed",
			"adopt:" + fakeForeignHome, "starttype?", "running?", "newer?", "start"})
}

// Installed at the fixed home and RUNNING, with a newer
// launcher: the plant updates in place. The order is the
// point: stop before the binary is replaced before the start,
// and the run claims Updated only after the service confirms
// running at the fixed home. (The defect this closes: before
// the stamp comparison, this exact run exited as a polite
// no-op and the old build kept the machine.)
func TestSelfPlantUpdatesRunningPlantWhenNewer(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, privileged: true, newer: true}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantUpdated,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?",
			"stop", "plantatfixed", "start", "binpath?", "running?"})
}

// A stop that fails at the head of the update changes
// nothing: the old build keeps the work and the run exits as
// AlreadyRunning, never as a half-update.
func TestSelfPlantUpdateStopFailureKeepsOldService(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, privileged: true, newer: true, stopErr: errors.New("boom")}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "stop"})
}

// A replacement that fails after the stop restarts the old
// binary before the run exits: a failed update never leaves
// the machine without its Host.
func TestSelfPlantUpdateReplaceFailureRestartsOld(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, privileged: true, newer: true, plantErr: errors.New("boom")}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "stop", "plantatfixed", "start"})
}

// A start failure after the replacement landed: the plant
// stands updated and auto-start, so the run falls to the
// foreground like every other unfixable plant problem.
func TestSelfPlantUpdateStartFailureForeground(t *testing.T) {
	f := &fakeSelfPlant{installed: true, running: true, privileged: true, newer: true, startErr: errors.New("boom")}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantForeground,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "stop", "plantatfixed", "start"})
}

// Installed and STOPPED, with a newer launcher: the binary is
// replaced BEFORE the start, so the service never comes up on
// the old build for one last run. The outcome stays Started:
// bringing the service up is still what the run did.
func TestSelfPlantStoppedNewerReplacesBeforeStart(t *testing.T) {
	f := &fakeSelfPlant{installed: true, privileged: true, newer: true}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantStarted,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "plantatfixed", "start"})
}

// The stamp question itself failing never blocks the ladder:
// running stays a quiet no-op, and stopped starts on the
// binary that is there.
func TestSelfPlantNewerCheckErrorFallsBack(t *testing.T) {
	boom := errors.New("boom")

	f := &fakeSelfPlant{installed: true, running: true, newerErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantAlreadyRunning,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?"})

	f = &fakeSelfPlant{installed: true, newerErr: boom}
	checkSelfPlant(t, f, selfPlantBareRun, selfPlantStarted,
		[]string{"installed?", "binpath?", "starttype?", "running?", "newer?", "start"})
}

// The adoption the migration and the plant protocol share
// (adoptHostStateDir), exercised over temp dirs: a flat old
// home's identity, job record and log all land in the new
// home, and the old log is renamed so it folds once.
func TestAdoptHostStateDirFlatHome(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeAdoptFile(t, filepath.Join(src, "machine.json"), `{"machineId":"m1"}`)
	writeAdoptFile(t, filepath.Join(src, "job.json"), `{"moveId":"j1"}`)
	writeAdoptFile(t, filepath.Join(src, "host.log"), "old line\n")
	writeAdoptFile(t, filepath.Join(dst, "host.log"), "new line\n")
	if err := adoptHostStateDir(src, dst); err != nil {
		t.Fatalf("adoptHostStateDir: %v", err)
	}
	if got := readAdoptFile(t, filepath.Join(dst, "machine.json")); got != `{"machineId":"m1"}` {
		t.Fatalf("dst machine.json = %q", got)
	}
	if got := readAdoptFile(t, filepath.Join(dst, "job.json")); got != `{"moveId":"j1"}` {
		t.Fatalf("dst job.json = %q", got)
	}
	if got := readAdoptFile(t, filepath.Join(dst, "host.log")); got != "new line\nold line\n" {
		t.Fatalf("dst host.log = %q, want the old log appended", got)
	}
	if _, err := os.Stat(filepath.Join(src, "host.log.adopted")); err != nil {
		t.Fatalf("the old log was not renamed aside: %v", err)
	}
}

// Adoption never overwrites an identity the new home already
// holds: the fixed home's machine.json is the machine's
// truth. A missing job record is still adopted.
func TestAdoptHostStateDirNeverOverwritesIdentity(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeAdoptFile(t, filepath.Join(src, "machine.json"), `{"machineId":"OLD"}`)
	writeAdoptFile(t, filepath.Join(src, "job.json"), `{"moveId":"j1"}`)
	writeAdoptFile(t, filepath.Join(dst, "machine.json"), `{"machineId":"FIXED"}`)
	if err := adoptHostStateDir(src, dst); err != nil {
		t.Fatalf("adoptHostStateDir: %v", err)
	}
	if got := readAdoptFile(t, filepath.Join(dst, "machine.json")); got != `{"machineId":"FIXED"}` {
		t.Fatalf("dst machine.json = %q, want the fixed home's own identity kept", got)
	}
	if got := readAdoptFile(t, filepath.Join(dst, "job.json")); got != `{"moveId":"j1"}` {
		t.Fatalf("dst job.json = %q, want the old home's record adopted", got)
	}
}

// The older layouts adopt too: an identity an unanchored
// build kept under mover-data/headless lands in the flat new
// home. Adopting a folder into itself is a no-op that leaves
// everything untouched.
func TestAdoptHostStateDirLegacyLayoutAndSelf(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	nested := filepath.Join(src, "mover-data", "headless")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	writeAdoptFile(t, filepath.Join(nested, "machine.json"), `{"machineId":"legacy"}`)
	if err := adoptHostStateDir(src, dst); err != nil {
		t.Fatalf("adoptHostStateDir: %v", err)
	}
	if got := readAdoptFile(t, filepath.Join(dst, "machine.json")); got != `{"machineId":"legacy"}` {
		t.Fatalf("dst machine.json = %q, want the legacy identity adopted", got)
	}

	writeAdoptFile(t, filepath.Join(dst, "host.log"), "still here\n")
	if err := adoptHostStateDir(dst, dst); err != nil {
		t.Fatalf("adoptHostStateDir(self): %v", err)
	}
	if got := readAdoptFile(t, filepath.Join(dst, "host.log")); got != "still here\n" {
		t.Fatalf("self adoption changed the log: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "host.log.adopted")); !os.IsNotExist(err) {
		t.Fatalf("self adoption renamed the log aside: %v", err)
	}
}

func writeAdoptFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readAdoptFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

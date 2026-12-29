//go:build windows

package main

// The Windows half of the SC plant protocol (plantops.go):
// the seam wired to the SCM machinery this package already
// has. The service registration a plant writes is the exact
// one the rest of the product writes: installServiceAt
// (anchor_windows.go) registers at the fixed home with the
// pinned DACL and starts the service, and every other mutation
// routes through the same platformServiceControl and
// scmActions seams the self-plant uses.

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"relayn-mover/internal/config"
)

// errServiceMarkedForDeleteCode is Windows error 1072,
// ERROR_SERVICE_MARKED_FOR_DELETE, as a raw code: the SCM
// reports it from CreateService when a previous registration
// is marked for deletion but has not finished going away.
const errServiceMarkedForDeleteCode = 1072

// plantWin carries the plant facts for one run: the config,
// the fixed home, and this executable's own path.
type plantWin struct {
	cfg       config.Config
	fixedDir  string
	fixedPath string
	selfPath  string
}

func newPlantWin(cfg config.Config) *plantWin {
	w := &plantWin{cfg: cfg}
	if pd := os.Getenv("ProgramData"); pd != "" {
		w.fixedDir = filepath.Join(pd, "Relayn", "Host")
		w.fixedPath = filepath.Join(w.fixedDir, "RelaynHost.exe")
	}
	if exe, err := os.Executable(); err == nil {
		if abs, err := filepath.Abs(exe); err == nil {
			w.selfPath = abs
		}
	}
	return w
}

func (w *plantWin) name() string { return w.cfg.Headless.ServiceName }

// ---------- the probe ----------

func (w *plantWin) Privileged() bool { return (scmProbe{}).Privileged() }

func (w *plantWin) IsFixedCopy() bool {
	if w.fixedPath == "" || w.selfPath == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(w.selfPath), filepath.Clean(w.fixedPath))
}

func (w *plantWin) FixedPath() string { return w.fixedPath }

func (w *plantWin) FixedSize() (int64, error) {
	fi, err := os.Stat(w.fixedPath)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func (w *plantWin) SelfSize() (int64, error) {
	fi, err := os.Stat(w.selfPath)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func (w *plantWin) ServiceInstalled() (bool, error) {
	return (scmProbe{}).Installed(w.name())
}

func (w *plantWin) ServiceBinPath() (string, error) {
	return serviceBinPath(w.name())
}

func (w *plantWin) ServiceRunning() (bool, error) {
	return (scmProbe{}).Running(w.name())
}

func (w *plantWin) ServiceStartType() (uint32, error) {
	return (scmProbe{}).StartType(w.name())
}

// NewerThanPlanted compares this executable's build with the
// binary the service is planted with (buildstamp.go's rule):
// the registered exe when the service is installed, the fixed
// home otherwise, because a foreign registration's file is
// the build that would actually run.
func (w *plantWin) NewerThanPlanted() (bool, error) {
	target := w.fixedPath
	if installed, err := w.ServiceInstalled(); err == nil && installed {
		if binPath, berr := w.ServiceBinPath(); berr == nil {
			if exe := plantBinPathExe(binPath); exe != "" {
				target = exe
			}
		}
	}
	if target == "" {
		return false, fmt.Errorf("this machine names no fixed home, so there is no planted path to compare against")
	}
	return selfNewerThanPlantedFile(target)
}

// ---------- the actions ----------

func (w *plantWin) EnsureFixedDir() error {
	if w.fixedDir == "" {
		return fmt.Errorf("the ProgramData folder is not set on this machine, so the fixed home has no address")
	}
	return os.MkdirAll(w.fixedDir, 0o755)
}

// CopyToFixed copies this executable to the fixed home through
// a temp file renamed into place, so the fixed path never
// holds a half-written file. A target locked by a running
// planted copy is renamed aside first (renaming a running
// exe is allowed, deleting is not), under a sibling name that
// carries the old build's stamp; if the new copy then will
// not land, the old binary is put back, so a failed copy
// never leaves the fixed home empty. Aside siblings left by
// earlier plants are cleaned up on entry, best effort.
func (w *plantWin) CopyToFixed() error {
	if w.fixedDir == "" {
		return fmt.Errorf("the ProgramData folder is not set on this machine, so the fixed home has no address")
	}
	cleanupOldSiblings(w.fixedPath)
	src, err := os.Open(w.selfPath)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(w.fixedDir, "RelaynHost-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, w.fixedPath); err != nil {
		old := asidePathFor(w.fixedPath)
		os.Remove(old)
		if rerr := os.Rename(w.fixedPath, old); rerr != nil {
			os.Remove(tmpName)
			return err
		}
		if rerr := os.Rename(tmpName, w.fixedPath); rerr != nil {
			if berr := os.Rename(old, w.fixedPath); berr != nil {
				return fmt.Errorf("placing the new copy failed (%v), and putting the previous copy back failed too (%v); the previous binary is aside at %s", rerr, berr, old)
			}
			os.Remove(tmpName)
			return rerr
		}
		os.Remove(old)
	}
	return nil
}

func (w *plantWin) InstallAtFixed() error {
	return installServiceAt(w.cfg, w.fixedPath)
}

// DeleteServiceOnly deletes the registration and nothing else:
// the marked-for-delete recovery in runPlantSilent.
func (w *plantWin) DeleteServiceOnly() error {
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	h, err := openService(mgr, w.name(), serviceDeleteAccess)
	if err != nil {
		return err
	}
	defer closeHandle(h)
	if r, _, callErr := procDeleteService.Call(h); r == 0 {
		if errnoOf(callErr) == errServiceMarkedForDeleteCode {
			// Already going away: that is the state the
			// recovery wants.
			return nil
		}
		return fmt.Errorf("DeleteService %s: %v", w.name(), callErr)
	}
	return nil
}

// RepairToFixed re-points the registration at the fixed home,
// changing nothing else: the same ChangeServiceConfigW shape
// scmActions.SetAutoStart uses, with the binary path filled in
// and every other field left at SERVICE_NO_CHANGE.
func (w *plantWin) RepairToFixed() error {
	mgr, err := openSCManager()
	if err != nil {
		return err
	}
	defer closeHandle(mgr)
	h, err := openService(mgr, w.name(), serviceChangeCfgAcc)
	if err != nil {
		return err
	}
	defer closeHandle(h)
	binPath := "\"" + w.fixedPath + "\" service run"
	r, _, callErr := procChangeServiceConfigW.Call(h,
		serviceNoChange, serviceNoChange, serviceNoChange,
		uintptr(unsafe.Pointer(utf16(binPath))),
		0, 0, 0, 0, 0, 0)
	if r == 0 {
		return fmt.Errorf("ChangeServiceConfig %s: %v", w.name(), callErr)
	}
	return nil
}

func (w *plantWin) EnsureAutoStart() error {
	return scmActions{cfg: w.cfg}.SetAutoStart()
}

func (w *plantWin) StartService() error {
	return scmActions{cfg: w.cfg}.Start()
}

func (w *plantWin) StopService() error {
	return scmActions{cfg: w.cfg}.Stop()
}

func (w *plantWin) StopAndDeleteService() error {
	return platformServiceControl("uninstall", w.cfg)
}

// RemoveFixedFiles removes the planted exe and the plant log,
// then the fixed home folder itself when it is empty. An exe
// locked by a still-running copy is renamed aside first; any
// leftover is reported, never hidden.
func (w *plantWin) RemoveFixedFiles() error {
	if w.fixedDir == "" {
		return fmt.Errorf("the ProgramData folder is not set on this machine, so the fixed home has no address")
	}
	var firstErr error
	note := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := os.Remove(w.fixedPath); err != nil && !os.IsNotExist(err) {
		old := w.fixedPath + ".old"
		os.Remove(old)
		if rerr := os.Rename(w.fixedPath, old); rerr == nil {
			note(os.Remove(old))
		} else {
			note(err)
		}
	}
	// The flat host state that lives in the fixed home beside
	// the exe (the footprint rule): the identity, the job
	// record, and the logs.
	for _, name := range []string{"machine.json", "job.json", "host.log", "plant.log"} {
		if err := os.Remove(filepath.Join(w.fixedDir, name)); err != nil && !os.IsNotExist(err) {
			note(err)
		}
	}
	if err := os.Remove(w.fixedDir); err != nil && !os.IsNotExist(err) {
		note(err)
	}
	return firstErr
}

func (w *plantWin) RemoveRegisteredExe(path string) error {
	return os.Remove(path)
}

// AdoptFrom folds the machine state of an earlier Host home
// into the fixed home (adoptHostStateDir): identity and job
// record, never overwriting what the fixed home already
// holds, and the old host log appended.
func (w *plantWin) AdoptFrom(dir string) error {
	if w.fixedDir == "" {
		return fmt.Errorf("the ProgramData folder is not set on this machine, so the fixed home has no address")
	}
	return adoptHostStateDir(dir, w.fixedDir)
}

// ---------- the glue ----------

// platformPlantLog aims the log at the fixed home's plant.log
// (created when missing), keeping stderr as well, and returns
// the file to close. Any failure returns nil and the caller
// keeps ordinary logging: a plant that cannot open its log
// still runs and still reports through the default trail.
func platformPlantLog() *os.File {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		return nil
	}
	dir := filepath.Join(pd, "Relayn", "Host")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(dir, "plant.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	return f
}

// platformRunPlant wires the Windows seam and runs the
// platform-neutral decision for the operation.
func platformRunPlant(kind plantKind, cfg config.Config) int {
	w := newPlantWin(cfg)
	switch kind {
	case plantSilent:
		return runPlantSilent(w, w)
	case plantVerify:
		return runPlantVerify(w, os.Stdout)
	case plantUninstall:
		return runPlantUninstall(w, w)
	}
	return 2
}

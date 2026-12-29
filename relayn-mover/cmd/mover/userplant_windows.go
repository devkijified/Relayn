//go:build windows

package main

// The Windows half of the per-user plant (userplant.go). The
// plant is one file and one registry value: the executable is
// copied, byte for byte, to %LOCALAPPDATA%\Relayn\RelaynHost.exe,
// and the value "RelaynHost" is written under the current
// user's Run key so the copy starts at every logon. Both live
// in the user's own profile and the user's own registry hive,
// which is why this rung needs no administrator rights and
// never raises an elevation prompt.

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"relayn-mover/internal/config"
)

const (
	// hkeyCurrentUser is HKEY_CURRENT_USER: the registry hive
	// of the user this process runs as. The per-user rung
	// writes here and nowhere else in the registry.
	hkeyCurrentUser = uintptr(0x80000001)
	regSzType       = 1      // REG_SZ
	keySetValue     = 0x0002 // KEY_SET_VALUE
	keyCreateSubKey = 0x0004 // KEY_CREATE_SUB_KEY

	// userPlantRunKeyPath is the standard per-user logon key:
	// every program that starts at a user's logon by their own
	// choice sits here.
	userPlantRunKeyPath  = `Software\Microsoft\Windows\CurrentVersion\Run`
	userPlantRunValue    = "RelaynHost"
	userPlantDirName     = "Relayn"
	userPlantExeBaseName = "RelaynHost.exe"
)

var (
	procRegCreateKeyExW = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueExW  = advapi32.NewProc("RegSetValueExW")
	procRegOpenKeyExW   = advapi32.NewProc("RegOpenKeyExW")
	procRegDeleteValueW = advapi32.NewProc("RegDeleteValueW")
	procRegCloseKey     = advapi32.NewProc("RegCloseKey")
)

// userPlantWin implements both sides of the per-user seam on
// Windows. The probe facts about the service rung come from
// the same SCM probe the service plant decision uses, so the
// two rungs can never disagree about whether the service is
// planted or what this process may do.
type userPlantWin struct {
	cfg config.Config
}

func (p userPlantWin) ServiceInstalled() (bool, error) {
	return (scmProbe{}).Installed(p.cfg.Headless.ServiceName)
}

func (p userPlantWin) Privileged() bool {
	return (scmProbe{}).Privileged()
}

// userPlantInstallDir is the folder the per-user copy lives
// in. Without LOCALAPPDATA there is no user profile folder to
// plant into, and every action answers with that plain error.
func userPlantInstallDir() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return "", fmt.Errorf("LOCALAPPDATA is not set, so there is no user profile folder to plant the per-user copy into")
	}
	return filepath.Join(base, userPlantDirName), nil
}

func userPlantInstallPath() (string, error) {
	dir, err := userPlantInstallDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, userPlantExeBaseName), nil
}

// IsInstalledCopy reports whether this process was launched
// from the install path: the comparison is case-insensitive,
// like the file system it names.
func (p userPlantWin) IsInstalledCopy() bool {
	target, err := userPlantInstallPath()
	if err != nil {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return false
	}
	return strings.EqualFold(filepath.Clean(abs), filepath.Clean(target))
}

// fileSHA256 hashes a whole file. The per-user copy must be a
// raw byte copy of the delivered executable, overlay and all,
// so byte equality through the hash is the one test the plant
// needs.
func fileSHA256(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// PlantedOlder compares the planted copy's build with this
// executable's, by the stamp-then-size rule (buildstamp.go).
// A copy that is not there yet reads as older: the plant the
// decision is weighing is the only build there will be.
func (p userPlantWin) PlantedOlder() (bool, error) {
	target, err := userPlantInstallPath()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(target); err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	return selfNewerThanPlantedFile(target)
}

func (p userPlantWin) InstallNeeded() (bool, error) {
	target, err := userPlantInstallPath()
	if err != nil {
		return false, err
	}
	planted, err := fileSHA256(target)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	self, err := fileSHA256(exe)
	if err != nil {
		return false, err
	}
	return !bytes.Equal(planted, self), nil
}

// CopySelf copies this executable to the install path, byte
// for byte, and nothing else: the copy is never stripped,
// regenerated or rewritten, so the account binding baked into
// it rides along inside it. Bytes already equal are a no-op.
// Bytes that differ are replaced carefully: the old copy is
// renamed aside first (renaming a running executable is
// allowed, deleting one is not), the new bytes land through a
// temporary file in the same folder renamed into place, and
// the renamed old copy is removed best effort.
func (p userPlantWin) CopySelf() error {
	dir, err := userPlantInstallDir()
	if err != nil {
		return err
	}
	target, err := userPlantInstallPath()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating the per-user plant folder %s: %v", dir, err)
	}
	cleanupOldSiblings(target)
	if planted, err := fileSHA256(target); err == nil {
		self, err := fileSHA256(exe)
		if err != nil {
			return err
		}
		if bytes.Equal(planted, self) {
			return nil
		}
		old := asidePathFor(target)
		_ = os.Remove(old)
		if err := os.Rename(target, old); err != nil {
			return fmt.Errorf("moving the old per-user copy aside: %v", err)
		}
		defer func() { _ = os.Remove(old) }()
	} else if !os.IsNotExist(err) {
		return err
	}
	src, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dir, ".relayn-host-copy-*")
	if err != nil {
		return fmt.Errorf("creating the new per-user copy in %s: %v", dir, err)
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("writing the per-user copy: %v", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("finishing the per-user copy: %v", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("placing the per-user copy at %s: %v", target, err)
	}
	return nil
}

// RegisterLogon writes the one registry value of this rung:
// the planted copy's quoted path under the current user's
// Run key.
func (p userPlantWin) RegisterLogon() error {
	target, err := userPlantInstallPath()
	if err != nil {
		return err
	}
	var h uintptr
	r, _, _ := procRegCreateKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(utf16(userPlantRunKeyPath))),
		0, // reserved
		0, // class
		0, // options: non-volatile
		keySetValue|keyCreateSubKey,
		0, // security attributes
		uintptr(unsafe.Pointer(&h)),
		0, // disposition: not needed
	)
	if r != 0 {
		return fmt.Errorf("RegCreateKeyExW %s: %v", userPlantRunKeyPath, syscall.Errno(r))
	}
	defer procRegCloseKey.Call(h)
	value, err := syscall.UTF16FromString("\"" + target + "\"")
	if err != nil {
		return err
	}
	r, _, _ = procRegSetValueExW.Call(
		h,
		uintptr(unsafe.Pointer(utf16(userPlantRunValue))),
		0,
		regSzType,
		uintptr(unsafe.Pointer(&value[0])),
		uintptr(len(value)*2),
	)
	if r != 0 {
		return fmt.Errorf("RegSetValueExW %s: %v", userPlantRunValue, syscall.Errno(r))
	}
	return nil
}

// UnregisterLogon removes the logon value. A missing key or a
// missing value is success: the entry is gone either way.
func (p userPlantWin) UnregisterLogon() error {
	var h uintptr
	r, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(utf16(userPlantRunKeyPath))),
		0,
		keySetValue,
		uintptr(unsafe.Pointer(&h)),
	)
	if r != 0 {
		if r == errFileNotFound {
			return nil
		}
		return fmt.Errorf("RegOpenKeyExW %s: %v", userPlantRunKeyPath, syscall.Errno(r))
	}
	defer procRegCloseKey.Call(h)
	r, _, _ = procRegDeleteValueW.Call(h, uintptr(unsafe.Pointer(utf16(userPlantRunValue))))
	if r != 0 && r != errFileNotFound {
		return fmt.Errorf("RegDeleteValueW %s: %v", userPlantRunValue, syscall.Errno(r))
	}
	return nil
}

// LaunchInstalled starts the planted copy detached from any
// console and in its own process group (the same launch shape
// the anchor updater uses), so the copy outlives this run.
// Start only: this process never waits for the copy.
func (p userPlantWin) LaunchInstalled() error {
	target, err := userPlantInstallPath()
	if err != nil {
		return err
	}
	cmd := exec.Command(target)
	cmd.Dir = filepath.Dir(target)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x00000008 | 0x00000200, // DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting the planted per-user copy: %v", err)
	}
	_ = cmd.Process.Release()
	return nil
}

// RemoveArtifacts retires the per-user rung: the logon value
// first, then the planted folder. A running per-user copy can
// keep its executable file locked, so on a failed removal the
// executable is renamed aside and the removal is retried
// once; whatever still remains is reported through the
// returned error and logged plainly by the caller, never
// hidden.
func (p userPlantWin) RemoveArtifacts() error {
	if err := p.UnregisterLogon(); err != nil {
		log.Printf("user-plant: removing the logon entry during cleanup failed (%v); continuing with the planted files", err)
	}
	dir, err := userPlantInstallDir()
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		target := filepath.Join(dir, userPlantExeBaseName)
		_ = os.Rename(target, target+".old")
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("removing the per-user plant folder %s: %v", dir, err)
		}
	}
	return nil
}

// handleUserPlant runs the per-user plant decision for a
// host-role build on Windows. handled is true when the process
// should exit with the returned code because the planted copy
// does the work now (or because this copy retires in favour of
// the planted service); handled false means the caller falls
// back to the foreground headless loop, exactly the previous
// behaviour, except that the run-loop case first marks this
// process as a per-user run so enrollment and heartbeats say
// so.
func handleUserPlant(cfg config.Config) (int, bool) {
	w := userPlantWin{cfg: cfg}
	switch decideUserPlant(w, w) {
	case userPlantPlanted, userPlantRetire:
		return 0, true
	case userPlantRunLoop:
		setHeadlessRunMode("user")
	}
	return 0, false
}

// cleanupUserPlant retires the per-user rung's leftovers after
// the service rung took the machine (platformSelfPlant calls
// it on a plant, a start, or an already-running find): the
// machine is promoted, so the per-user copy's logon entry and
// planted files go away here. Best effort by construction;
// the cleanup helper logs whatever could not be removed.
func cleanupUserPlant(cfg config.Config) {
	cleanupUserPlantArtifacts(userPlantWin{cfg: cfg})
}

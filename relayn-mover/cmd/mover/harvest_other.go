//go:build !windows

package main

// The Host browser harvest off Windows: DPAPI and the
// interactive-session birth are Windows machinery, so the
// seams answer plainly. The harvest logic itself (the SQLite
// read, the v10 open, the seal) is platform-neutral and tested
// here; only the unprotect and the birth need Windows.

import "fmt"

// platformDPAPIUnprotect: there is no DPAPI on this platform.
func platformDPAPIUnprotect(blob []byte) ([]byte, error) {
	return nil, fmt.Errorf("DPAPI is not available on this platform")
}

// platformSpawnHarvestWorker: the worker birth needs the
// Windows session machinery.
func platformSpawnHarvestWorker(jobPath string) error {
	return fmt.Errorf("the sign-in reader can only start on Windows")
}

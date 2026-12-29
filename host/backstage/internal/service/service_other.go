//go:build !windows

package service

import "fmt"

func platformRun(loop func(stop <-chan struct{})) int {
	stop := make(chan struct{})
	loop(stop)
	return 0
}

func platformInstall() error {
	return fmt.Errorf("service install is Windows-only")
}

func platformUninstall() error {
	return fmt.Errorf("service uninstall is Windows-only")
}

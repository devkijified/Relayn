//go:build windows

package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"relayn-mover/internal/config"
)

func runBackstageService(cfg config.Config) int {
	setHeadlessRunMode("service")
	svcCfg = applyBackstageBetaConfig(cfg)
	table := []serviceTableEntry{
		{ServiceName: utf16(betaServiceName), ServiceProc: syscall.NewCallback(backstageServiceMain)},
		{ServiceName: nil, ServiceProc: 0},
	}
	r, _, callErr := procStartServiceCtrlDispatcherW.Call(uintptr(unsafe.Pointer(&table[0])))
	if r == 0 {
		fmt.Fprintf(os.Stderr, "backstage-service: SCM refused this process (%v). For a foreground BETA run use: RelaynHostBeta.exe backstage\n", callErr)
		return 1
	}
	return 0
}

func backstageServiceMain(argc, argv uintptr) uintptr {
	_ = argc
	_ = argv
	setHeadlessRunMode("service")
	stop := make(chan struct{})
	// The existing service control handler stops the headless
	// loop through svcStop. The beta loop watches the same
	// channel when the process is a service.
	go func() {
		runBackstageLoop(svcCfg, stop)
	}()
	select {}
}

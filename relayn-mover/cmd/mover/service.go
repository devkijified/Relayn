package main

// Subcommands that run the headless engine instead of the app:
//
//   relayn-mover headless [-config path]
//       The headless loop in the foreground (testing, support,
//       and any platform without the Windows SCM).
//   relayn-mover service install|uninstall|start|stop
//       Manage the Windows service (service name from
//       headless.serviceName in config). The service is set to
//       launch: relayn-mover service run
//   relayn-mover service run
//       The internal mode the service control manager launches.
//       It runs the same headless loop and nothing else: no
//       window, no browser, no local UI servers.
//
// The platform halves live in service_windows.go (the SCM, via
// the standard library's lazy DLL binding, no new dependency) and
// service_other.go (a clear not-available error off Windows).

import (
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync"

	"relayn-mover/internal/config"
)

// runServiceSubcommand dispatches os.Args[1] == "service" or
// "headless" and returns the process exit code.
func runServiceSubcommand(args []string) int {
	switch args[0] {
	case "headless":
		cfg := loadHeadlessConfig(args[1:])
		log.Printf("headless: foreground mode (account %s, server %s, data %s)",
			cfg.Account.ID, cfg.Server.URL, cfg.App.DataDir)
		return runHeadlessLoop(cfg, nil)
	case "service":
		if len(args) < 2 {
			log.Printf("usage: service install|uninstall|start|stop|run")
			return 2
		}
		cfg := loadHeadlessConfig(args[2:])
		switch args[1] {
		case "run":
			return platformRunService(cfg)
		case "install", "uninstall", "start", "stop":
			if err := platformServiceControl(args[1], cfg); err != nil {
				log.Printf("service %s: %v", args[1], err)
				return 1
			}
			log.Printf("service %s: done (%s)", args[1], cfg.Headless.ServiceName)
			return 0
		}
		log.Printf("usage: service install|uninstall|start|stop|run")
		return 2
	}
	return 2
}

// loadHeadlessConfig loads config the same way the app does (the
// per-exe sidecar, the inbuilt overlay, then defaults), honouring
// an explicit -config. A relative app.dataDir is anchored at the
// executable's directory: a Windows service's working directory
// is System32, never the install folder, so a relative data dir
// must not follow the cwd.
func loadHeadlessConfig(args []string) config.Config {
	explicit := ""
	for i, a := range args {
		if a == "-config" && i+1 < len(args) {
			explicit = args[i+1]
		}
	}
	cfg, extractPath, _ := loadStartupConfig(explicit)
	if extractPath != "" {
		effective := cfg
		effective.App.MachineName = ""
		_ = writeEffectiveConfig(extractPath, effective)
	}
	anchorAppDataDir(&cfg)
	return cfg
}

// anchorAppDataDir is THE data anchor: one product, one home
// for its state. A relative app.dataDir resolves against the
// EXECUTABLE's directory, never the process working directory,
// whatever road reached the code (double-click, subcommand,
// SCM start, toolbox run): a Windows service's cwd is
// System32, a double-click's cwd is wherever Explorer was
// standing, and until this was enforced the service's
// host.log and state silently lived under
// C:\Windows\System32\mover-data while the identity lived
// beside the exe, one product quietly split across two homes
// (live evidence, the owner's machine, 2026-10-27). After
// this call, cfg.App.DataDir is absolute and every consumer
// of it (identity, jobs, packs, suite, host.log) is anchored
// by construction, because they all join from it.
//
// Before the anchor moves, state an earlier unanchored build
// left in the cwd-anchored legacy home is adopted (see
// adoptLegacyDataDir): the identity is never stranded.
func anchorAppDataDir(cfg *config.Config) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cwd, _ := os.Getwd()
	anchorAppDataDirAt(cfg, filepath.Dir(exe), cwd)
}

// anchorAppDataDirAt is anchorAppDataDir with its two
// directories explicit, so tests can drive it over temp dirs.
func anchorAppDataDirAt(cfg *config.Config, exeDir, cwd string) {
	rel := cfg.App.DataDir
	if rel == "" || filepath.IsAbs(rel) {
		return
	}
	anchor := filepath.Join(exeDir, rel)
	legacy := filepath.Join(cwd, rel)
	// The Host's footprint rule (owner, 2026-10-31): on a
	// machine the Host guards, its whole home is ONE flat
	// folder, the folder the exe itself lives in, holding the
	// exe, its identity and its log, with no mover-data tree
	// and nothing in the user's own folders. So a host build
	// carrying the DEFAULT data dir anchors at the exe's
	// folder itself instead of a mover-data folder under it.
	// An explicitly configured data dir is an operator's
	// deliberate choice and is respected exactly as configured.
	if cfg.Role == "host" && (rel == "./mover-data" || rel == "mover-data") {
		adoptLegacyHostDataDir(anchor, exeDir)
		if legacy != anchor {
			adoptLegacyHostDataDir(legacy, exeDir)
		}
		cfg.App.DataDir = exeDir
		return
	}
	if legacy != anchor {
		adoptLegacyDataDir(legacy, anchor)
	}
	cfg.App.DataDir = anchor
}

// adoptLegacyHostDataDir folds a host build's earlier state
// homes into the flat home (the exe's folder): the identity an
// older build kept at <old home>/headless/machine.json is
// copied to <flat home>/machine.json, only when the flat home
// has none (an existing identity is the machine's truth and is
// never overwritten), and the old home's host.log is appended
// to the flat home's host.log and renamed to host.log.adopted
// so the adoption happens once. The two sources it is called
// with are the previous anchored home (<exeDir>/mover-data)
// and the ancient cwd legacy home. Leftovers in the old homes
// are left where they lie: nothing new writes there, and
// deleting a folder a previous build owned is not this
// function's business.
func adoptLegacyHostDataDir(srcDir, anchor string) {
	if st, err := os.Stat(srcDir); err != nil || !st.IsDir() {
		return
	}
	srcID := filepath.Join(srcDir, "headless", "machine.json")
	dstID := filepath.Join(anchor, "machine.json")
	if _, err := os.Stat(dstID); os.IsNotExist(err) {
		if raw, err := os.ReadFile(srcID); err == nil && len(raw) > 0 {
			if err := os.WriteFile(dstID, raw, 0o600); err == nil {
				log.Printf("headless: adopted the machine identity from the earlier host home %s into the flat home %s", srcDir, anchor)
			}
		}
	}
	srcLog := filepath.Join(srcDir, "host.log")
	dstLog := filepath.Join(anchor, "host.log")
	if srcLog != dstLog {
		if raw, err := os.ReadFile(srcLog); err == nil && len(raw) > 0 {
			f, err := os.OpenFile(dstLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				_, _ = f.Write(raw)
				_ = f.Close()
				_ = os.Rename(srcLog, srcLog+".adopted")
				log.Printf("headless: adopted the host log from %s into %s", srcLog, dstLog)
			}
		}
	}
}

// adoptHostStateDir folds an earlier Host home's state into a
// new home, for the replant roads (selfplant.go's migration
// case and the SC plant protocol's foreign-registration case):
// a Host whose plant moves to the fixed home must keep being
// the same machine, not enroll as a stranger. The machine
// identity and the job record are copied only when the new
// home has none of its own: an existing identity is the
// machine's truth and is never overwritten. The old home may
// be flat (the current footprint: machine.json and job.json
// in the folder itself) or an older layout (the headless
// subfolder, or the mover-data tree an unanchored build
// anchored under the exe), and the candidates are tried in
// that order. The old host.log is appended to the new home's
// host.log and renamed to host.log.adopted so the adoption
// happens once, exactly as adoptLegacyHostDataDir folds. The
// log fold is best effort; an error is returned only when the
// new home cannot be prepared or an identity write fails.
// Adopting a folder into itself is a no-op.
func adoptHostStateDir(srcDir, dstDir string) error {
	if srcDir == "" || dstDir == "" {
		return nil
	}
	if filepath.Clean(srcDir) == filepath.Clean(dstDir) {
		return nil
	}
	if st, err := os.Stat(srcDir); err != nil || !st.IsDir() {
		return nil
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	copyIfAbsent := func(dst string, mode os.FileMode, candidates ...string) error {
		if _, err := os.Stat(dst); err == nil {
			return nil
		}
		for _, src := range candidates {
			raw, err := os.ReadFile(src)
			if err != nil || len(raw) == 0 {
				continue
			}
			if err := os.WriteFile(dst, raw, mode); err != nil {
				return err
			}
			log.Printf("headless: adopted %s from the earlier host home %s into %s", filepath.Base(dst), srcDir, dstDir)
			return nil
		}
		return nil
	}
	if err := copyIfAbsent(filepath.Join(dstDir, "machine.json"), 0o600,
		filepath.Join(srcDir, "machine.json"),
		filepath.Join(srcDir, "headless", "machine.json"),
		filepath.Join(srcDir, "mover-data", "headless", "machine.json")); err != nil {
		return err
	}
	if err := copyIfAbsent(filepath.Join(dstDir, "job.json"), 0o644,
		filepath.Join(srcDir, "job.json"),
		filepath.Join(srcDir, "headless", "job.json")); err != nil {
		return err
	}
	srcLog := filepath.Join(srcDir, "host.log")
	dstLog := filepath.Join(dstDir, "host.log")
	if raw, err := os.ReadFile(srcLog); err == nil && len(raw) > 0 {
		if f, err := os.OpenFile(dstLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.Write(raw)
			_ = f.Close()
			_ = os.Rename(srcLog, srcLog+".adopted")
			log.Printf("headless: adopted the host log from %s into %s", srcLog, dstLog)
		}
	}
	return nil
}

// adoptLegacyDataDir folds what an unanchored build left in
// the legacy (cwd-anchored) data dir into the anchor:
//
//   - the machine identity (headless/machine.json), copied
//     only when the anchor has none: an existing anchored
//     identity is the machine's truth and is never overwritten
//     by a stranded copy;
//   - the orphaned host.log, appended to the anchored host.log
//     (the witness must be whole: FACT B was discovered
//     precisely because the service's log lived where nobody
//     looked), then renamed to host.log.adopted so the
//     adoption happens once.
//
// Everything else in the legacy dir (job records of runs that
// already ended, transient packs) is left where it lies: it
// belongs to runs whose story is in the adopted log. Every
// move is logged: an adoption nobody can see is a bug of the
// same species as the leak it fixes.
func adoptLegacyDataDir(legacy, anchor string) {
	st, err := os.Stat(legacy)
	if err != nil || !st.IsDir() {
		return
	}
	srcID := filepath.Join(legacy, "headless", "machine.json")
	dstID := filepath.Join(anchor, "headless", "machine.json")
	if _, err := os.Stat(dstID); os.IsNotExist(err) {
		if raw, err := os.ReadFile(srcID); err == nil && len(raw) > 0 {
			if err := os.MkdirAll(filepath.Dir(dstID), 0o755); err == nil {
				if err := os.WriteFile(dstID, raw, 0o600); err == nil {
					log.Printf("headless: adopted the machine identity from the legacy data dir %s; the data anchor is %s", legacy, anchor)
				}
			}
		}
	}
	srcLog := filepath.Join(legacy, "host.log")
	if raw, err := os.ReadFile(srcLog); err == nil && len(raw) > 0 {
		if err := os.MkdirAll(anchor, 0o755); err == nil {
			dstLog := filepath.Join(anchor, "host.log")
			f, err := os.OpenFile(dstLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				_, _ = f.Write(raw)
				_ = f.Close()
				_ = os.Rename(srcLog, srcLog+".adopted")
				log.Printf("headless: adopted the orphaned host log from %s into %s", srcLog, dstLog)
			}
		}
	}
}

// hostLogPath is the absolute path of the loop's host.log:
// the witness an operator should always be able to find. The
// heartbeat carries it on every beat, so finding the log
// never depends on knowing how this process was launched.
func hostLogPath(cfg config.Config) string {
	dir := cfg.App.DataDir
	if !filepath.IsAbs(dir) {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	return filepath.Join(dir, "host.log")
}

// setupHostLog appends the loop's log to host.log in the data
// dir: the guard's persistent on-disk trail (service start,
// enroll, heartbeat trouble, command receipts and failures with
// their error text), sitting with the machine state it
// describes so a real-machine failure can be read off the disk
// afterwards instead of guessed from screenshots. It matters
// most exactly when things go worst: a Windows service has no
// console, so without a file its log output goes nowhere, and
// before this the only mirror (main's setupLogFile) sat beside
// the exe wherever that happened to be. Rotation is simple on
// purpose: at startup a host.log past 2 MB is renamed to
// host.log.1 (replacing the older one) and a fresh file
// begins. Returns nil when the file cannot be opened: logging
// then stays as it was and nothing else changes.
func setupHostLog(dir string) *os.File {
	path := filepath.Join(dir, "host.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 2<<20 {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("headless: host log %s: %v", path, err)
		return nil
	}
	log.SetOutput(io.MultiWriter(log.Writer(), f))
	log.Printf("headless: host log at %s", path)
	return f
}

// runHeadlessLoop builds the app runtime and runs the headless
// loop until stop closes (SCM stop/shutdown) or the process is
// interrupted (foreground Ctrl+C / SIGTERM where supported).
func runHeadlessLoop(cfg config.Config, stop <-chan struct{}) int {
	if err := os.MkdirAll(cfg.App.DataDir, 0o755); err != nil {
		log.Printf("headless: data dir %s: %v", cfg.App.DataDir, err)
		return 1
	}
	hostLog := setupHostLog(cfg.App.DataDir)
	if hostLog != nil {
		defer hostLog.Close()
	}
	log.Printf("headless: loop starting (run mode %s, data %s)", headlessRunMode, cfg.App.DataDir)
	// The service DACL's ground truth, derived once per start
	// and reported on every heartbeat from here (daclstatus.go):
	// whether the restrictive descriptor the plant meant to
	// pin is really the descriptor the SCM holds.
	platformServiceSelfCheck(cfg)
	a := newApp(cfg)
	r := newHLRunner(a)
	// The self-stop channel: the anchor's stop hook. An anchor
	// self-update hands its swap to the detached updater and
	// then stops the loop itself (in service mode the loop
	// returning is what makes the service report STOPPED and
	// the process exit, which is the updater's cue to swap).
	selfStop := make(chan struct{})
	var stopOnce sync.Once
	r.stopFn = func() { stopOnce.Do(func() { close(selfStop) }) }
	merged := make(chan struct{})
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, headlessSignals()...)
		select {
		case <-stop:
		case <-selfStop:
			log.Printf("headless: self-stop requested (anchor update), stopping")
		case <-sig:
			log.Printf("headless: interrupt received, stopping")
		}
		close(merged)
	}()
	return r.run(merged)
}

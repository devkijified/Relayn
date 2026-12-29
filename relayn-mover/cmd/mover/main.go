// Relayn Mover app: ONE binary, two builds by config.json.
//
// role/features in config decide the build: the Mover build (source:
// inventory, pack, send) or the Admin build (destination: inbox,
// one-tap Import, restore, verify, report). It serves a local web UI
// on app.httpAddr and a peer data-plane API on app.peerAddr. The peer
// API rides whatever network connects the two machines (Tailscale,
// Radmin, LAN: they are only addresses here); the cloud coordination
// server introduces the pair and relays chunks when no direct lane
// forms.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"relayn-mover/internal/config"
	"relayn-mover/internal/inventory"
	"relayn-mover/internal/model"
)

func main() {
	// Headless subcommands run before everything else: they never
	// open the app, its window or its servers. The log file is set
	// up first here too, so a service run leaves the same trail a
	// double-clicked build does.
	if len(os.Args) > 1 && os.Args[1] == "backstage" {
		logFile := setupLogFile()
		if logFile != nil {
			defer logFile.Close()
		}
		os.Exit(runBackstageCommand(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "backstage-service" {
		logFile := setupLogFile()
		if logFile != nil {
			defer logFile.Close()
		}
		cfg := loadHeadlessConfig(os.Args[2:])
		os.Exit(runBackstageService(cfg))
	}
	if len(os.Args) > 1 && (os.Args[1] == "--plant-beta" || os.Args[1] == "plant-beta") {
		cfg := loadHeadlessConfig(nil)
		code, _ := platformBetaSelfPlant(cfg)
		os.Exit(code)
	}
	if betaHostBuild && len(os.Args) > 1 {
		if _, ok := plantArgKind(os.Args[1]); ok {
			refuseLivePlantOnBeta(os.Args[1])
			os.Exit(1)
		}
	}
	if len(os.Args) > 1 && (os.Args[1] == "service" || os.Args[1] == "headless") {
		logFile := setupLogFile()
		if logFile != nil {
			defer logFile.Close()
		}
		os.Exit(runServiceSubcommand(os.Args[1:]))
	}
	// The SC plant protocol (plantops.go): explicit plant
	// arguments a toolbox wrapper or an operator passes
	// (--plant-silent, --plant-verify, --plant-uninstall).
	// Handled here, before the app opens, like the other
	// subcommands; the plant run sets up its own log inside
	// runPlantSubcommand.
	if len(os.Args) > 1 {
		if _, ok := plantArgKind(os.Args[1]); ok {
			os.Exit(runPlantSubcommand(os.Args[1:]))
		}
	}
	// The view helper (viewhelper_windows.go) runs before
	// everything too, and deliberately WITHOUT the log file:
	// it lives inside a person's interactive session and must
	// leave no trail there; its diagnostics go to the debug
	// stream only.
	if len(os.Args) > 1 && os.Args[1] == "viewhelper" {
		os.Exit(runViewHelper(os.Args[2:]))
	}
	// The viewprobe twin (viewprobe_windows.go): same birth as
	// the view helper, measurement-only. Workshop/debug trigger
	// launches it via runViewBirthProbe; not on the ordinary
	// view-open path.
	if len(os.Args) > 1 && os.Args[1] == "viewprobe" {
		os.Exit(runViewProbe(os.Args[2:]))
	}
	// The desk host (deskhost_windows.go) likewise: the
	// service spawns it as a disposable child that owns the
	// private desktop end to end, serving the desk protocol
	// over a pipe, so no desktop work ever runs in the
	// service's own process. Its diagnostics go to the debug
	// stream only.
	if len(os.Args) > 1 && os.Args[1] == "deskhost" {
		os.Exit(runDeskHost(os.Args[2:]))
	}
	// The anchor updater (anchor.go) likewise: the engine
	// spawns it detached during a self-update or a sibling
	// refresh, and it finishes the swap after the engine has
	// stopped. It needs no config and no log file: its trail is
	// the anchor log named inside the handoff it is given.
	if len(os.Args) > 1 && os.Args[1] == "anchor-updater" {
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		os.Exit(runAnchorUpdater(os.Args[2]))
	}
	// The stand-down finisher (standdown_clean.go): a Host that
	// was dumped by its admin spawns it detached as its last
	// act; it waits for the Host process to exit, then removes
	// the retired plant's files named in its plan.
	if len(os.Args) > 1 && os.Args[1] == "standdown-clean" {
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		os.Exit(runStandDownCleaner(os.Args[2]))
	}
	// The Host session harvest worker (harvest.go): the Host
	// service births it inside the signed-in user's session; it
	// reads that user's Chrome sign-ins there (the only context
	// that can open their seal), seals them, and leaves the
	// envelope in the hand-back file its job names.
	if len(os.Args) > 1 && os.Args[1] == "session-harvest-worker" {
		if len(os.Args) < 3 {
			os.Exit(2)
		}
		os.Exit(runHarvestWorker(os.Args[2]))
	}
	cfgPath := flag.String("config", "", "path to config.json (default: beside the executable, then the working directory)")
	flag.Parse()
	// The log file is set up before anything else can happen, so a
	// double-clicked build always leaves its startup story beside
	// the exe even if its console window is long gone.
	logFile := setupLogFile()
	if logFile != nil {
		defer logFile.Close()
	}
	cfg, extractPath, usedOverlay := loadStartupConfig(*cfgPath)
	if betaHostBuild {
		// The BETA Host never opens the Mover window, even if a
		// sidecar tried to change the role.
		cfg.Role = "host"
		os.Exit(runBetaHostBare(cfg))
	}
	// The Host's first-run settings write is deferred to the
	// host branch below: a host copy that plants the service
	// and exits must leave nothing beside itself, so a
	// throwaway copy (a Downloads file) stays a single file.
	// For the host role the write happens after the self-plant
	// decision and lands in the anchored data dir, the copy's
	// home. Every other role keeps the write here, beside the
	// executable, exactly as before.
	hostDeferred := cfg.Role == "host"
	if extractPath != "" && !hostDeferred {
		writeExtractedSettings(extractPath, cfg, usedOverlay)
	}
	// THE data anchor, for every role and every road in (see
	// anchorAppDataDir, service.go): a relative app.dataDir
	// resolves at the executable's folder from here on, never
	// at the working directory, and state an unanchored build
	// stranded in a cwd-anchored dir is adopted on the way.
	anchorAppDataDir(&cfg)
	if !config.AccountIDValid(cfg.Account.ID) {
		log.Printf("warning: account.id missing or invalid; pairing will not work until this build is baked with, or config.json carries, a valid assigned account id")
	}
	if err := os.MkdirAll(cfg.App.DataDir, 0o755); err != nil {
		log.Fatal(err)
	}
	// The host role is the Background Admin service face: headless
	// enrollment and the private desktop, with NO local UI at all.
	// A host build double-clicked or started plainly therefore
	// goes straight into the headless loop (the "headless"
	// subcommand and the Windows service reach the same loop);
	// there is no window to open and no local surface to offer.
	if cfg.Role == "host" {
		log.Printf("%s starting: role=host (background admin service, no local UI)", cfg.Brand.Name)
		// The data dir was anchored at the executable's folder
		// for every role just after the config loaded (see
		// anchorAppDataDir above): a bare run's working
		// directory is wherever the exe was launched from, and
		// without the anchor the foreground fallback and the
		// planted service would keep two state dirs, two
		// machine.json files, two enrollments of "the same"
		// machine, re-enrolling over each other. One machine,
		// one state dir, whichever road the loop was reached by.
		// A bare run on Windows first tries to plant the Relayn
		// service and exit, leaving the service to do the work:
		// that is how Host is planted through the ScreenConnect
		// toolbox, one Run Tool click with no arguments (see
		// selfplant.go). When planting does not apply (already
		// running is handled too: it exits), or cannot be done
		// from this process, the headless loop runs in the
		// foreground exactly as before.
		if code, handled := platformSelfPlant(cfg); handled {
			os.Exit(code)
		}
		// The deferred host settings write: this copy fell
		// back to the foreground loop, so its settings belong
		// in its anchored home, the data dir, under the same
		// per-exe name the write beside the exe would have
		// used. A copy that planted and exited above wrote
		// nothing anywhere: the planted service's own startup
		// writes its settings inside its fixed home.
		if extractPath != "" {
			writeExtractedSettings(filepath.Join(cfg.App.DataDir, perExeConfigName()), cfg, usedOverlay)
		}
		os.Exit(runHeadlessLoop(cfg, nil))
	}
	a := newApp(cfg)
	log.Printf("%s starting: role=%s features=%+v config=%s machine=%s",
		cfg.Brand.Name, cfg.Role, cfg.Features, cfg.Source, cfg.App.MachineName)

	// Single instance, checked before anything binds, with the
	// newer-wins takeover (see stamp.go): if OUR app already
	// serves the UI address, compare build stamps. A live peer of
	// the same role with an OLDER stamp is asked to shut down and
	// this build takes over: the owner kept meeting the old
	// build's face because the running instance answered every
	// new launch. An equal or newer peer, a peer of the other
	// role, and a peer that cannot be asked (a pre-stamp build has
	// no shutdown endpoint) all defer exactly as single instance
	// always did: surface the running instance and exit cleanly.
	if info, running := probeInstance(cfg.App.HTTPAddr); running {
		tookOver := false
		if info.Role == cfg.Role && peerIsOlder(info.BuildStamp, currentBuildStamp()) {
			log.Printf("takeover: a running instance (build %s) serves http://%s; this build is %s and takes over",
				stampLabel(info.BuildStamp), cfg.App.HTTPAddr, stampLabel(currentBuildStamp()))
			asked, supported := requestInstanceShutdown(cfg.App.HTTPAddr, cfg.Account.ID)
			switch {
			case asked && waitInstanceGone(cfg.App.HTTPAddr, 12*time.Second):
				log.Printf("takeover: the older instance shut down; this build takes over at http://%s", cfg.App.HTTPAddr)
				tookOver = true
			case !supported:
				log.Printf("takeover: the running instance predates the shutdown endpoint, so it cannot be asked to close; close it by hand and start this build again")
			case !asked:
				log.Printf("takeover: the running instance refused the shutdown request (account mismatch?); leaving it in place")
			default:
				log.Printf("takeover: the running instance did not stop in time; leaving it in place")
			}
		}
		if !tookOver {
			log.Printf("already running: a Relayn Mover instance already serves the UI at http://%s; opening its window and exiting", cfg.App.HTTPAddr)
			openAppWindow(cfg)
			return
		}
	}

	go a.presenceLoop()

	peer := http.NewServeMux()
	peer.HandleFunc("/peer/health", a.peerHealth)
	peer.HandleFunc("/peer/moves/", a.peerMoves)
	peerLn, err := net.Listen("tcp", cfg.App.PeerAddr)
	if err != nil {
		log.Fatalf("peer API: cannot listen on %s: %v", cfg.App.PeerAddr, err)
	}
	go func() {
		log.Printf("peer API on %s", cfg.App.PeerAddr)
		if err := http.Serve(peerLn, peer); err != nil {
			log.Fatalf("peer API: %v", err)
		}
	}()

	ui := http.NewServeMux()
	ui.HandleFunc("/assets/fonts/aeonik-pro-bold.woff2", fontHandler(fontAeonikProBold))
	ui.HandleFunc("/assets/fonts/figtree-variable.woff2", fontHandler(fontFigtreeVariable))
	ui.HandleFunc("/", a.uiHandler)
	ui.HandleFunc("/api/state", a.apiState)
	ui.HandleFunc("/api/inventory", a.apiInventory)
	ui.HandleFunc("/api/inventory/summary", a.apiInventorySummary)
	ui.HandleFunc("/api/inventory/browse", a.apiInventoryBrowse)
	ui.HandleFunc("/api/inventory/paths", a.apiInventoryPaths)
	ui.HandleFunc("/api/moves/start", a.apiMoveStart)
	ui.HandleFunc("/api/moves/incomplete", a.apiIncomplete)
	ui.HandleFunc("/api/target", a.apiTarget)     // Backstage targeting profile switcher
	ui.HandleFunc("/api/shutdown", a.apiShutdown) // newer-wins takeover (stamp.go)
	ui.HandleFunc("/api/moves/", a.apiMoveSub)    // progress + resume
	ui.HandleFunc("/api/inbox", a.apiInbox)
	ui.HandleFunc("/api/inbox/", a.apiInboxSub) // fetch, import, report
	if cfg.Role == "viewer" {
		// The Viewer build's own API: thin account-authed proxies
		// to the cloud's headless operator channel (viewer.go). It
		// is registered only on the viewer role: the Mover and
		// Admin builds never carry the Background Admin surface.
		ui.HandleFunc("/api/viewer/machines", a.apiViewerMachines)
		ui.HandleFunc("/api/viewer/command", a.apiViewerCommand)
		ui.HandleFunc("/api/viewer/anchor-update", a.apiViewerAnchorUpdate)
		ui.HandleFunc("/api/viewer/retire", a.apiViewerRetire)
		ui.HandleFunc("/api/viewer/result/", a.apiViewerResult)
		// The Files door's local endpoints (viewer.go): download
		// a fetched move into a folder here, and upload a file
		// here as a sealed move plus a signed files-push.
		ui.HandleFunc("/api/files/download", a.apiFilesDownload)
		ui.HandleFunc("/api/files/download/status", a.apiFilesDownloadStatus)
		ui.HandleFunc("/api/files/upload", a.apiFilesUpload)
		// THE PARTITION door: cloud partition-* proxies + Viewer-local
		// document open / recipe stage / auto-pull. partition_viewer.go never
		// queues files-browse or desk-*; partition_autopull.go may queue
		// files-browse/files-fetch only (no files-push, no desk-*).
		ui.HandleFunc("/api/partition/status", a.apiPartitionStatus)
		ui.HandleFunc("/api/partition/rebuild", a.apiPartitionRebuild)
		ui.HandleFunc("/api/partition/browse", a.apiPartitionBrowse)
		ui.HandleFunc("/api/partition/catalog/browse", a.apiPartitionCatalogBrowse)
		ui.HandleFunc("/api/partition/live/browse", a.apiPartitionLiveBrowse)
		ui.HandleFunc("/api/partition/seeder/bump", a.apiPartitionSeederBump)
		ui.HandleFunc("/api/partition/backup-status", a.apiPartitionBackupStatus)
		ui.HandleFunc("/api/partition/probe-now", a.apiPartitionProbeNow)
		ui.HandleFunc("/api/partition/smart-keep", a.apiPartitionSmartKeep)
		ui.HandleFunc("/api/partition/document", a.apiPartitionDocumentMeta)
		ui.HandleFunc("/api/partition/wallpaper", a.apiPartitionWallpaper)
		ui.HandleFunc("/api/partition/wallpaper-image", a.apiPartitionWallpaperImage)
		ui.HandleFunc("/api/partition/desktop-icons", a.apiPartitionDesktopIcons)
		ui.HandleFunc("/api/partition/icon-layout", a.apiPartitionIconLayout)
		ui.HandleFunc("/api/partition/pins", a.apiPartitionPins)
		ui.HandleFunc("/api/partition/app-candidates", a.apiPartitionAppCandidates)
		ui.HandleFunc("/api/partition/mutate", a.apiPartitionMutate)
		ui.HandleFunc("/api/partition/document/open", a.apiPartitionDocumentOpen)
		ui.HandleFunc("/api/partition/document/open/status", a.apiPartitionDocumentOpenStatus)
		ui.HandleFunc("/api/partition/recipe/stage", a.apiPartitionRecipeStage)
		ui.HandleFunc("/api/partition/recipe/launch", a.apiPartitionRecipeLaunch)
		ui.HandleFunc("/api/partition/session-export", a.apiPartitionSessionExport)
		ui.HandleFunc("/api/partition/session-arm", a.apiPartitionSessionArm)
		ui.HandleFunc("/api/partition/session-auto", a.apiPartitionSessionAuto)
		ui.HandleFunc("/api/partition/chrome/launch", a.apiPartitionChromeLaunch)
		ui.HandleFunc("/api/partition/chrome/import-ui", a.apiPartitionChromeImportUI)
		ui.HandleFunc("/api/partition/session-staged", a.apiPartitionSessionStaged)
		ui.HandleFunc("/api/partition/session-consume", a.apiPartitionSessionConsume)
		ui.HandleFunc("/api/partition/pull/start", a.apiPartitionPullStart)
		ui.HandleFunc("/api/partition/pull/status", a.apiPartitionPullStatus)
		ui.HandleFunc("/api/partition/pull/topup", a.apiPartitionPullTopUp)
	}
	uiLn, err := net.Listen("tcp", cfg.App.HTTPAddr)
	if err != nil {
		// The early probe said no instance was running, so this is
		// a stranger holding the port (or a race): report the real
		// error, in the log where it can be found.
		log.Fatalf("web UI: cannot listen on http://%s: %v", cfg.App.HTTPAddr, err)
	}
	log.Printf("web UI on http://%s", cfg.App.HTTPAddr)
	go openAppWindow(cfg)
	log.Fatal(http.Serve(uiLn, ui))
}

// setupLogFile mirrors all log output to relayn-mover.log beside
// the executable (append; the log package timestamps every line).
// Falls back to the working directory when the exe's folder is not
// writable. Returns nil when no file could be opened: logging then
// stays console-only and nothing else changes.
func setupLogFile() *os.File {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "relayn-mover.log"))
	}
	if wd, err := os.Getwd(); err == nil {
		p := filepath.Join(wd, "relayn-mover.log")
		if len(candidates) == 0 || candidates[0] != p {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(io.MultiWriter(os.Stderr, f))
			log.Printf("log: writing to %s", p)
			return f
		}
	}
	return nil
}

// perExeConfigName is this executable's own sidecar config file
// name, derived from the executable's base name: relayn-mover.exe
// reads relayn-mover.config.json, relayn-mover-admin.exe reads
// relayn-mover-admin.config.json. Both role exes sit in the SAME
// folder on the owner's machine; a single shared config.json let
// whichever role extracted last win, and the other exe then booted
// in the wrong role. Per-exe names end that structurally.
func perExeConfigName() string {
	base := ""
	if len(os.Args) > 0 {
		base = filepath.Base(os.Args[0])
	}
	if base == "" || base == "." {
		if exe, err := os.Executable(); err == nil {
			base = filepath.Base(exe)
		}
	}
	if ext := filepath.Ext(base); ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	if base == "" {
		base = "relayn-mover"
	}
	return base + ".config.json"
}

// loadStartupConfig implements the configuration precedence:
// this exe's sidecar > inbuilt overlay config > compile-time
// defaults. An explicit -config is a sidecar and always wins.
// Sidecar candidates, in order: <exe-name>.config.json beside the
// executable, the legacy config.json beside the executable, then
// both names again in the working directory.
//
// ROLE GUARD: a sidecar is honoured only when its role matches
// this build's role: the baked role for the packaged builds, or
// the inbuilt overlay's role for a plain build (the generic
// console base exe carries its role in the overlay). A mismatched
// sidecar is ignored with a log line and the overlay/defaults
// apply; it is never loaded and never overwritten. A role-less
// sidecar guards nothing and loads as before.
//
// extractPath is set only when no usable sidecar exists: it is
// this exe's own config path beside the executable, where the
// effective config is written out on first run (the extracted
// inbuilt config, or the baked defaults). It stays empty when a
// file already sits at that path (a role-rejected file is not
// ours to overwrite).
func loadStartupConfig(explicit string) (cfg config.Config, extractPath string, usedOverlay bool) {
	if explicit != "" {
		return config.Load(explicit), "", false
	}
	ownName := perExeConfigName()
	exe, exeErr := os.Executable()
	exeDir := ""
	if exeErr == nil {
		exeDir = filepath.Dir(exe)
	}
	wd, _ := os.Getwd()

	// The inbuilt overlay is read once: a plain build takes its
	// guard role from it, and it is the config source when no
	// sidecar is usable.
	var overlayRaw []byte
	hasOverlay := false
	if exeErr == nil {
		overlayRaw, hasOverlay = config.ReadOverlay(exe)
	}
	wantRole, hasWant := config.BuildRole()
	if !hasWant && hasOverlay {
		wantRole, hasWant = config.RawRole(overlayRaw)
	}

	dirs := []string{}
	if exeDir != "" {
		dirs = append(dirs, exeDir)
	}
	if wd != "" && wd != exeDir {
		dirs = append(dirs, wd)
	}
	for _, dir := range dirs {
		for _, name := range []string{ownName, "config.json"} {
			p := filepath.Join(dir, name)
			if !regularFileExists(p) {
				continue
			}
			if hasWant {
				if raw, err := os.ReadFile(p); err == nil {
					if r, ok := config.RawRole(raw); ok && r != wantRole {
						log.Printf("ignored %s: role %s, this build is %s", name, r, wantRole)
						continue
					}
				}
			}
			return config.Load(p), "", false
		}
	}

	// No usable sidecar anywhere.
	if exeDir != "" {
		extractPath = filepath.Join(exeDir, ownName)
		if regularFileExists(extractPath) {
			// A file sits at this exe's own path but was rejected
			// above (wrong role): leave it untouched and run on
			// the overlay/defaults without extracting.
			extractPath = ""
			if hasOverlay {
				return config.LoadInbuilt(overlayRaw), "", true
			}
			return config.DefaultsMissing(), "", false
		}
		if hasOverlay {
			return config.LoadInbuilt(overlayRaw), extractPath, true
		}
		// No sidecar, no overlay: plain defaults. Loading the
		// (missing) own path keeps Config.Source honest.
		return config.Load(extractPath), extractPath, false
	}
	if wd != "" {
		p := filepath.Join(wd, ownName)
		if hasOverlay {
			return config.LoadInbuilt(overlayRaw), p, true
		}
		return config.Load(p), p, false
	}
	return config.Load("./" + ownName), "./" + ownName, false
}

func regularFileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// writeExtractedSettings writes the effective config out on
// a first run with no sidecar config: an editable copy the
// owner can change without rebuilding. The source is the
// inbuilt overlay when this exe carries one (the
// console/packaging merged shape), otherwise the compiled-in
// defaults. It never overwrites an existing sidecar: callers
// only reach it when loadStartupConfig found none.
func writeExtractedSettings(path string, cfg config.Config, usedOverlay bool) {
	effective := cfg
	effective.App.MachineName = "" // empty means "use this machine's hostname"
	if err := writeEffectiveConfig(path, effective); err != nil {
		kind := "baked defaults"
		if usedOverlay {
			kind = "inbuilt config"
		}
		log.Printf("config: running on %s (could not create %s: %v)", kind, path, err)
	} else if usedOverlay {
		log.Printf("config: extracted inbuilt config to %s", path)
	} else {
		log.Printf("config: created %s from baked defaults", path)
	}
}

func writeEffectiveConfig(path string, cfg config.Config) error {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func openURL(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(v)
}

// ---------- peer API (admin side receives; both roles serve it) ----------

func (a *app) accountOK(r *http.Request) bool {
	return r.Header.Get("X-Account-Id") == a.cfg.Account.ID && a.cfg.Account.ID != ""
}

func (a *app) peerHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "role": a.cfg.Role, "machine": a.cfg.App.MachineName,
		"buildStamp": currentBuildStamp()})
}

// apiShutdown is the answering half of the newer-wins takeover: a
// launching build with a newer stamp asks the running instance to
// exit so it can take the ports over. The trust is the peer API's
// own: the request must carry this pair's account id. The exit is
// delayed a beat so the answer reaches the launcher first. Job
// state is already persisted as it goes, so a move interrupted by
// a takeover resumes in the new build like any restart.
func (a *app) apiShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !a.accountOK(r) {
		writeJSON(w, 403, map[string]string{"error": "account mismatch"})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "shuttingDown": true, "buildStamp": currentBuildStamp()})
	log.Printf("shutdown: a newer build (same account) asked this instance (build %s) to close; exiting so it can take over",
		stampLabel(currentBuildStamp()))
	go func() {
		time.Sleep(400 * time.Millisecond)
		os.Exit(0)
	}()
}

func (a *app) peerMoves(w http.ResponseWriter, r *http.Request) {
	if !a.accountOK(r) {
		writeJSON(w, 403, map[string]string{"error": "account mismatch"})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/peer/moves/")
	parts := strings.Split(rest, "/")
	moveID := parts[0]
	dir := filepath.Join(a.stagingDir(moveID), "chunks")
	switch {
	case len(parts) == 2 && parts[1] == "announce" && r.Method == "POST":
		var m model.Manifest
		if err := readJSON(r, &m); err != nil || m.MoveID != moveID {
			writeJSON(w, 400, map[string]string{"error": "manifest required"})
			return
		}
		if err := saveJSON(filepath.Join(a.stagingDir(moveID), "manifest.json"), m); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"ok": "true"})
	case len(parts) == 2 && parts[1] == "chunks" && r.Method == "GET":
		writeJSON(w, 200, map[string]any{"present": a.localChunks(moveID)})
	case len(parts) == 3 && parts[1] == "chunks" && r.Method == "PUT":
		n, err := strconv.Atoi(parts[2])
		if err != nil || n < 0 {
			w.WriteHeader(400)
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		tmp := filepath.Join(dir, parts[2]+".tmp")
		if err := os.WriteFile(tmp, b, 0o644); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if err := os.Rename(tmp, filepath.Join(dir, parts[2])); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"ok": "true"})
	default:
		w.WriteHeader(404)
	}
}

// ---------- local UI API ----------

func (a *app) apiState(w http.ResponseWriter, r *http.Request) {
	tgtOn, tgtUser, tgtProfiles := a.targetingState()
	writeJSON(w, 200, map[string]any{
		"product": "relayn-mover", // single-instance marker: a second start probes for this
		"brand":   a.cfg.ShellBrand().Name, "role": a.cfg.Role, "features": a.cfg.Features,
		"selectAllByDefault": a.cfg.Mover.SelectAllByDefault,
		"machine":            a.cfg.App.MachineName, "configSource": a.cfg.Source,
		"accountLinked": config.AccountIDValid(a.cfg.Account.ID),
		"accountId":     a.cfg.Account.ID,
		"mode":          a.cfg.Mode, "spacePolicy": a.cfg.Space.Policy,
		"buildStamp":       currentBuildStamp(), // the takeover handshake and the header read this
		"targeting":        tgtOn,               // Backstage targeting mode (targeting.go)
		"targetUser":       tgtUser,
		"targetProfiles":   tgtProfiles,
		"filesEnabled":     a.cfg.Files.Enabled,  // the Files door capability of this build's config
		"filesDownloadDir": a.filesDownloadDir(), // the Viewer Files panel's default save folder
	})
}

// folders resolves THIS machine's known folders with the one
// resolver both directions share: the scanner reads from it and
// the importer maps pack paths back onto it, so a file restored on
// this machine lands at the counterpart of where it was scanned.
// Config "folders" overrides are applied on top (tests, support).
func (a *app) folders() inventory.FolderSet {
	return inventory.ResolveFolders().WithOverrides(a.cfg.Folders)
}

// browserProfileDir resolves the Chrome profile for the Browser
// category: the configured path, else the standard Chrome "Default"
// profile location for this OS when it exists.
func (a *app) browserProfileDir() string {
	if a.cfg.Mover.BrowserProfileDir != "" {
		return a.cfg.Mover.BrowserProfileDir
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "User Data", "Default"),
		filepath.Join(home, "AppData", "Local", "Google", "Chrome", "User Data", "Default"),
		filepath.Join(home, ".config", "google-chrome", "Default"),
		filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "Default"),
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return ""
}

func (a *app) scan() inventory.Result {
	if a.targetingOn() {
		// Backstage targeting: the inventory is the AIMED user's
		// profile, never this process's own (system) profile.
		return a.targetScan()
	}
	var res inventory.Result
	if st, err := os.Stat(a.cfg.Mover.SourceRoot); err == nil && st.IsDir() {
		// Staged layout: the source root's named subfolders are the
		// categories (the test harness and owner-staged trees).
		res = inventory.Scan(a.cfg.Mover.SourceRoot, a.cfg.Mover.Categories,
			a.cfg.Mover.CustomFolders, a.cfg.Mover.ExcludePatterns)
	} else {
		// A real machine: resolve the laptop's actual folders
		// (registry known folders including OneDrive-redirected
		// ones, AppData, setup items, and the rest of the profile).
		// The app's own data dir stays out of the profile sweep.
		folders := a.folders()
		skip := []string{}
		if abs, err := filepath.Abs(a.cfg.App.DataDir); err == nil {
			skip = append(skip, abs)
		}
		res = inventory.ScanMachine(folders, a.cfg.Mover.Categories,
			a.cfg.Mover.CustomFolders, a.cfg.Mover.ExcludePatterns, skip)
	}
	// The Browser category: Relayn browser-layer payload (cookies,
	// localStorage, IndexedDB, history) captured from the Chrome
	// profile, inside the same inventory and selection as everything
	// else. Unticked, it is never packed or sent. Its diagnostics are
	// filled in here, from the profile this machine actually has.
	if a.cfg.Mover.Categories["browserPrep"] {
		diag := res.Diag("browserPrep")
		if dir := a.browserProfileDir(); dir == "" {
			diag.Errors = append(diag.Errors, inventory.ScanError{
				Path: "browserPrep", Error: "no Chrome profile directory found on this machine"})
		} else {
			diag.Roots = append(diag.Roots, dir)
			items := inventory.BrowserItems(dir)
			if len(items) == 0 {
				diag.Errors = append(diag.Errors, inventory.ScanError{
					Path: dir, Error: "Chrome profile found, but it holds no browser payload files"})
			}
			for _, it := range items {
				res.Items = append(res.Items, it)
				res.Categories[it.Category] += it.Size
				res.TotalBytes += it.Size
				diag.Items++
				diag.Bytes += it.Size
			}
			res.Finish()
		}
	}
	// The same diagnostics the UI shows are mirrored to the log, so
	// a scan problem stays visible after the window is closed.
	cats := make([]string, 0, len(res.Diagnostics))
	for cat := range res.Diagnostics {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	for _, cat := range cats {
		d := res.Diagnostics[cat]
		if len(d.Errors) > 0 {
			log.Printf("inventory: category %s: %d items, %d bytes, %d problem(s); first: %s: %s",
				cat, d.Items, d.Bytes, len(d.Errors), d.Errors[0].Path, d.Errors[0].Error)
		}
	}
	return res
}

func (a *app) apiInventory(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.Features.Move {
		writeJSON(w, 403, map[string]string{"error": "inventory is a Mover build feature"})
		return
	}
	writeJSON(w, 200, a.scan())
}

func (a *app) apiMoveStart(w http.ResponseWriter, r *http.Request) {
	// Every start request is logged on receipt, and every rejection
	// with its reason. A Start move click must never leave a cold
	// trail: if the move did not start, the log says why, and the
	// caller gets the same reason in the response.
	if !a.cfg.Features.Move {
		log.Printf("move start rejected: this is not a Mover build (role %s)", a.cfg.Role)
		writeJSON(w, 403, map[string]string{"error": "this is not a Mover build"})
		return
	}
	var in struct {
		Selection model.Selection `json:"selection"`
		Name      string          `json:"name"`
	}
	if r.Method != "POST" {
		log.Printf("move start rejected: method %s, want POST", r.Method)
		writeJSON(w, 400, map[string]string{"error": "selection required"})
		return
	}
	if err := readJSON(r, &in); err != nil {
		log.Printf("move start rejected: unreadable request body: %v", err)
		writeJSON(w, 400, map[string]string{"error": "selection required"})
		return
	}
	sel := in.Selection
	log.Printf("move start requested: %d paths, %d categories, all=%v, name %q (cloud %s)",
		len(sel.Paths), len(sel.Categories), sel.All, in.Name, a.cfg.Server.URL)
	if !sel.All && len(sel.Paths) == 0 && len(sel.Categories) == 0 {
		log.Printf("move start rejected: selection is empty")
		writeJSON(w, 400, map[string]string{"error": "selection is empty: tick at least one item to move"})
		return
	}
	name := in.Name
	if name == "" {
		name = "Move from " + a.cfg.App.MachineName
	}
	// The job registers and returns immediately; scanning and
	// manifest building happen in its goroutine (see startMove), so
	// the UI can show a live progress screen in the same frame as
	// the click. Selection problems (over limits, unreadable files)
	// surface as the job's failed state on that screen, never as
	// silence.
	id, err := a.startMove(newMoveID(), name, sel)
	if err != nil {
		log.Printf("move start rejected: could not register the job: %v", err)
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"moveId": id})
}

func (a *app) apiIncomplete(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"incomplete": a.incompleteMoves()})
}

func (a *app) apiMoveSub(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/moves/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		w.WriteHeader(404)
		return
	}
	moveID, sub := parts[0], parts[1]
	switch sub {
	case "progress":
		p, err := a.progress(moveID)
		if err != nil {
			writeJSON(w, 404, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, p)
	case "cancel":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		job, err := a.loadJob(moveID)
		if err != nil {
			writeJSON(w, 404, map[string]string{"error": err.Error()})
			return
		}
		job.requestCancel()
		job.mu.Lock()
		running, status := job.running, job.Status
		job.mu.Unlock()
		if !running && status != "sent" && status != "failed" && status != "cancelled" {
			// No goroutine owns this job in this process (it was
			// loaded from disk): the cancel lands immediately.
			job.setCancelled()
			_ = a.persistJobForced(job)
		}
		writeJSON(w, 200, map[string]string{"status": "cancelling"})
	case "resume":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		job, err := a.loadJob(moveID)
		if err != nil {
			writeJSON(w, 404, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]string{"status": a.resumeJob(job)})
	default:
		w.WriteHeader(404)
	}
}

// ---------- admin inbox API ----------

type inboxEntry struct {
	model.MoveMeta
	LocalChunks int `json:"localChunks"`
	// CloudChunks counts the chunks the cloud store already holds
	// for a move that is still transferring, so the inbox row can
	// show how much of it has arrived. Only read for moves whose
	// status is not "sent" yet; 0 for the rest.
	CloudChunks int `json:"cloudChunks"`
	TotalChunks int `json:"totalChunks"`
	Imported    int `json:"imported"`
}

func (a *app) apiInbox(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.Features.Inbox {
		writeJSON(w, 403, map[string]string{"error": "inbox is an Admin build feature"})
		return
	}
	moves, err := a.cloud.ListMoves()
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	out := []inboxEntry{}
	for _, mv := range moves {
		e := inboxEntry{MoveMeta: mv, TotalChunks: mv.Chunks, LocalChunks: len(a.localChunks(mv.MoveID))}
		if mv.Status != "sent" {
			if present, err := a.cloud.PresentChunks(mv.MoveID); err == nil {
				e.CloudChunks = len(present)
			}
		}
		var st importedState
		if loadJSON(filepath.Join(a.stagingDir(mv.MoveID), "imported.json"), &st) == nil {
			e.Imported = len(st.Files)
		}
		out = append(out, e)
	}
	// The inbox reads newest first: the move that just arrived
	// is the one the owner is looking for, so it sits at the
	// top. Sorted here, on the Admin's own read path, so the
	// cloud's moves list (oldest first) and its other consumers
	// are undisturbed. CreatedAt is RFC3339; an unparseable
	// value keeps its relative order behind the dated moves.
	sort.SliceStable(out, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339, out[i].CreatedAt)
		tj, ej := time.Parse(time.RFC3339, out[j].CreatedAt)
		if ei != nil || ej != nil {
			return ei == nil && ej != nil
		}
		return ti.After(tj)
	})
	writeJSON(w, 200, out)
}

func (a *app) apiInboxSub(w http.ResponseWriter, r *http.Request) {
	if !a.cfg.Features.Import {
		writeJSON(w, 403, map[string]string{"error": "import is an Admin build feature"})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/inbox/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		w.WriteHeader(404)
		return
	}
	moveID, sub := parts[0], parts[1]
	switch sub {
	case "import-progress":
		if snap, ok := a.importSnapshot(moveID); ok {
			writeJSON(w, 200, snap)
		} else {
			writeJSON(w, 200, map[string]any{"status": "idle", "phase": "idle"})
		}
	case "import-cancel":
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		a.trackerFor(moveID).requestCancel()
		writeJSON(w, 200, map[string]string{"status": "cancelling"})
	case "fetch":
		if err := a.fetchPack(moveID); err != nil {
			var refusal *stillTransferringError
			if errors.As(err, &refusal) {
				writeJSON(w, 409, map[string]string{"error": refusal.Error()})
				return
			}
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"localChunks": len(a.localChunks(moveID))})
	case "import":
		var in struct {
			Selection model.Selection `json:"selection"`
			// Reimport restores the selected files again even when
			// an earlier import of this same move already placed
			// them (the report notes that it is a re-import).
			Reimport bool `json:"reimport"`
		}
		if r.Method != "POST" || readJSON(r, &in) != nil {
			writeJSON(w, 400, map[string]string{"error": "selection required"})
			return
		}
		rep, err := a.importMove(moveID, in.Selection, in.Reimport)
		if err != nil {
			if errors.Is(err, errCancelled) {
				writeJSON(w, 200, map[string]any{"cancelled": true})
				return
			}
			var refusal *stillTransferringError
			if errors.As(err, &refusal) {
				writeJSON(w, 409, map[string]string{"error": refusal.Error()})
				return
			}
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, rep)
	case "report":
		var rep model.Report
		if err := loadJSON(filepath.Join(a.stagingDir(moveID), "report.json"), &rep); err != nil {
			writeJSON(w, 404, map[string]string{"error": "no report yet"})
			return
		}
		writeJSON(w, 200, rep)
	default:
		w.WriteHeader(404)
	}
}

var _ = fmt.Sprintf

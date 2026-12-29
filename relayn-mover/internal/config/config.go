// Package config loads and validates config.json for Relayn Mover.
//
// CONFIG AUDIT RULE (owner instruction, Relayn extension standard):
// anything someone might plausibly want to change lives in config.json
// with a sane baked-in default, never hardcoded: ports, directories,
// TTLs, retries, timeouts, poll intervals, limits, report options,
// brand, and the full messages section carrying every user-facing
// string with {placeholder} support.
//
// Loading is the Relayn way: values merge over the defaults, each value
// is type/length/URL/hex checked, bad values are rejected back to the
// default, and a missing or corrupt file falls back to the defaults
// wholesale so the app still boots. Load reports which happened in
// Config.Source.
package config

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strings"
)

type Account struct {
	ID       string `json:"id"`
	AdminKey string `json:"adminKey,omitempty"`
}

type Server struct {
	URL string `json:"url"`
}

type Brand struct {
	Name              string `json:"name"`
	Tagline           string `json:"tagline"`
	Bio               string `json:"bio"`
	PrimaryColor      string `json:"primaryColor"`
	SuccessBackground string `json:"successBackground"`
	SuccessColor      string `json:"successColor"`
}

// defaultBrand is the compiled-in product identity. It speaks in
// the Mover's voice because the Mover is the original face of the
// product; ShellBrand swaps in the Admin and Viewer voices per
// role when a config still carries these exact words.
var defaultBrand = Brand{
	Name: "Relayn Mover", Tagline: "Move this laptop, keep everything",
	Bio:               "Moves your files, apps data and setup from an old laptop to a new one, encrypted and verified.",
	PrimaryColor:      "#AC244D",
	SuccessBackground: "#e6f4ea",
	SuccessColor:      "#137333",
}

// ShellBrand returns the identity the app shell shows for this
// config's role: the window title, the wordmark, the tagline and
// the intro line under the section nav. The Admin and the Viewer
// are not the Mover, so when the brand block still carries the
// compiled product defaults (the shape every shipped overlay has),
// each field that is still the default takes the role's own words
// from the messages (brandNameAdmin, brandTaglineViewer and kin),
// where a whitelabel config can override them like any other copy.
// A field the owner deliberately changed is respected as is, per
// field: setting a custom product name keeps that name in every
// role. The Host has no local face and never calls this for a UI;
// it resolves to the product brand like the Mover does.
func (c Config) ShellBrand() Brand {
	b := c.Brand
	pick := func(cur, def, key string) string {
		if cur == def {
			if v := c.Messages[key]; v != "" {
				return v
			}
		}
		return cur
	}
	switch c.Role {
	case "viewer":
		b.Name = pick(b.Name, defaultBrand.Name, "brandNameViewer")
		b.Tagline = pick(b.Tagline, defaultBrand.Tagline, "brandTaglineViewer")
		b.Bio = pick(b.Bio, defaultBrand.Bio, "brandBioViewer")
	case "admin":
		b.Name = pick(b.Name, defaultBrand.Name, "brandNameAdmin")
		b.Tagline = pick(b.Tagline, defaultBrand.Tagline, "brandTaglineAdmin")
		b.Bio = pick(b.Bio, defaultBrand.Bio, "brandBioAdmin")
	}
	return b
}

type Features struct {
	Move   bool `json:"move"`
	Inbox  bool `json:"inbox"`
	Import bool `json:"import"`
}

type Mover struct {
	SelectAllByDefault bool            `json:"selectAllByDefault"`
	Categories         map[string]bool `json:"categories"`
	CustomFolders      []string        `json:"customFolders"`
	ExcludePatterns    []string        `json:"excludePatterns"`
	SourceRoot         string          `json:"sourceRoot"`
	// BrowserProfileDir is the Chrome profile the Browser category
	// (browserPrep) is captured from. Empty means auto-detect the
	// standard Chrome "Default" profile path for the OS at runtime.
	BrowserProfileDir string `json:"browserProfileDir"`
	// TargetUser names the person whose profile a targeting-mode
	// Mover moves (see the Backstage targeting mode in cmd/mover).
	// Empty means auto: targeting still activates when the process
	// runs in the machine context (SYSTEM account or session 0 on
	// Windows), and the target is then the console user. A non-empty
	// value forces targeting on and names the target; it exists so
	// operators and tests can aim the Mover explicitly.
	TargetUser string `json:"targetUser"`
}

type Transfer struct {
	Profile            string   `json:"profile"` // standard | flash (see ApplyProfile)
	LaneOrder          []string `json:"laneOrder"`
	ChunkSizeMB        int      `json:"chunkSizeMB"`
	ChunkSizeBytes     int      `json:"chunkSizeBytes"` // fine-grained override (tests, tuning); 0 = use ChunkSizeMB
	Resume             bool     `json:"resume"`
	Encryption         bool     `json:"encryption"`
	BandwidthLimitMbps int      `json:"bandwidthLimitMbps"` // 0 = unlimited; nothing else throttles
	ParallelStreams    int      `json:"parallelStreams"`    // concurrent chunk streams
	IOBufferKB         int      `json:"ioBufferKB"`         // streaming I/O buffer
	RetryCount         int      `json:"retryCount"`         // retries per chunk after the first attempt
	RetryBackoffMs     int      `json:"retryBackoffMs"`     // base backoff, doubles per retry
	ChunkTimeoutSec    int      `json:"chunkTimeoutSec"`    // per-chunk HTTP timeout
	ChunkDelayMs       int      `json:"chunkDelayMs"`       // optional pacing, default 0 = full speed
	PreferDirect       bool     `json:"preferDirect"`       // try the paired Admin's peer API before the cloud relay
}

type Space struct {
	Policy string `json:"policy"` // warn-only is the owner's standing decision
}

type RestoreSetup struct {
	Git       bool `json:"git"`
	SSH       bool `json:"ssh"`
	Fonts     bool `json:"fonts"`
	Wallpaper bool `json:"wallpaper"`
	WiFi      bool `json:"wifi"`
}

type Admin struct {
	ImportDefault       string       `json:"importDefault"`
	ReinstallApps       bool         `json:"reinstallApps"`
	RestoreAppData      bool         `json:"restoreAppData"`
	RestoreSetup        RestoreSetup `json:"restoreSetup"`
	VerifyHashes        bool         `json:"verifyHashes"`
	KeepPackAfterImport bool         `json:"keepPackAfterImport"`
	// DestinationRoot is DEPRECATED and no longer used by import.
	// Restore used to write every pack file under this one root,
	// which on a real machine meant files landed in a folder beside
	// the Admin exe instead of the machine's own folders. Import now
	// always maps pack paths onto the destination machine's resolved
	// known folders (see Config.Folders and inventory.MapRestore).
	// The field stays only so existing configs keep parsing.
	DestinationRoot string `json:"destinationRoot"`
}

type Limits struct {
	MaxFileSizeMB int `json:"maxFileSizeMB"` // 0 = no limit
	MaxPackSizeMB int `json:"maxPackSizeMB"` // 0 = no limit
}

type ReportCfg struct {
	Format        string `json:"format"` // json | text | both
	IncludeHashes bool   `json:"includeHashes"`
}

type App struct {
	HTTPAddr          string `json:"httpAddr"`          // local web UI listen address
	PeerAddr          string `json:"peerAddr"`          // peer data-plane listen address
	DataDir           string `json:"dataDir"`           // app state (outgoing jobs, staged packs, reports)
	MachineName       string `json:"machineName"`       // display name; empty = hostname
	PresenceSec       int    `json:"presenceSec"`       // cloud presence refresh interval
	UIPollMs          int    `json:"uiPollMs"`          // UI progress/inbox poll interval
	RequestTimeoutSec int    `json:"requestTimeoutSec"` // cloud API request timeout
}

// UI carries launch-time user-interface behaviour. It is separate
// from App because these are presentation choices, not transport or
// storage settings.
type UI struct {
	// OpenBrowserOnStart opens the local web UI in the default
	// browser once the app is listening. A double-clicked shipped
	// build therefore lands on its UI instead of leaving the owner
	// looking at console output. Defaults to true.
	OpenBrowserOnStart bool `json:"openBrowserOnStart"`
}

// Headless configures the headless engine: the Mover running with
// no desktop and no signed-in user, driven by signed commands from
// the cloud (see cmd/mover/headless.go). The engine itself is
// started by the "headless" subcommand or the Windows service; this
// section tunes how it polls and which profiles it scans.
type Headless struct {
	// PollSec is the heartbeat and command-poll interval in
	// seconds. Heartbeats carry the machine state (including
	// whether an interactive desktop session currently exists).
	PollSec int `json:"pollSec"`
	// ServiceName is the Windows service name used by the
	// "service install" subcommand.
	ServiceName string `json:"serviceName"`
	// Profiles lists profile ROOT directories the headless scan
	// covers, replacing machine enumeration. Empty means enumerate
	// the machine's real user profiles. Tests and support use it
	// to point the engine at fixture profiles.
	Profiles []string `json:"profiles"`
}

// Desk configures the Background Admin mode: the headless service
// hosting a private desktop that the account's admin can open,
// watch and drive (from the Viewer app or the cloud console),
// invisible to the person at the machine. The desktop exists only
// while an admin session is open on it; see cmd/mover/backdesk.go.
// The mode ships as its own face (the host role service plus the
// viewer role app), never as part of the Mover build's surface.
type Desk struct {
	// Enabled is the capability flag: false removes the background
	// desktop capability from enrollment entirely.
	Enabled bool `json:"enabled"`
	// DesktopName is the private desktop's name on the service
	// window station (Windows). It never appears in any user
	// session.
	DesktopName string `json:"desktopName"`
	// Width and Height are the private desktop's default
	// resolution; a desk-open command may ask for another.
	Width  int `json:"width"`
	Height int `json:"height"`
	// JPEGQuality is the frame encoding quality (1 to 95).
	JPEGQuality int `json:"jpegQuality"`
	// MaxDimension caps a frame's longest edge (frames are scaled
	// down to fit); 0 means no scaling.
	MaxDimension int `json:"maxDimension"`
	// FrameFloorMs is the minimum milliseconds between two
	// captures, however fast frame requests arrive.
	FrameFloorMs int `json:"frameFloorMs"`
	// IdleTTLSec ends a session on its own after this many seconds
	// with no frame served and no input received: a forgotten
	// session must not live forever. 0 disables the safety (the
	// session then ends only by the admin's End command).
	IdleTTLSec int `json:"idleTtlSec"`
	// Launch lists programs opened on the private desktop when a
	// session opens (before any desk-launch command). Empty means
	// the platform default shell (explorer.exe on Windows).
	Launch []string `json:"launch"`
	// SimulateCaptureFailure makes the NON-WINDOWS synthetic
	// backend's captures fail, so the desk-open first-frame
	// check (and its named error) is testable headlessly.
	// Ignored by the Windows backend. Tests and support use it.
	SimulateCaptureFailure bool `json:"simulateCaptureFailure"`
}

// View configures the View Screen mode: a VIEW-ONLY stream of the
// interactive desktop of whoever is signed in on the host machine,
// watched from the Viewer app or the cloud console. It is a
// separate mode from the background desktop (the Desk section):
// the desk is a private desktop the admin works IN; the view is
// the person's real screen, which the admin can only watch. The
// view protocol carries no input at all, by product rule. See
// cmd/mover/view.go.
type View struct {
	// Enabled is the capability flag: false removes the view
	// screen capability from enrollment entirely.
	Enabled bool `json:"enabled"`
	// Width and Height are the synthetic backend's scene size and
	// the size a view-open asks the capture to aim at. A real
	// interactive screen has its own size; frames are still
	// scaled to MaxDimension for the channel.
	Width  int `json:"width"`
	Height int `json:"height"`
	// JPEGQuality is the frame encoding quality (1 to 95).
	JPEGQuality int `json:"jpegQuality"`
	// MaxDimension caps a frame's longest edge (frames are scaled
	// down to fit); 0 means no scaling.
	MaxDimension int `json:"maxDimension"`
	// FrameFloorMs is the minimum milliseconds between two
	// captures, however fast frame requests arrive.
	FrameFloorMs int `json:"frameFloorMs"`
	// IdleTTLSec ends a view session on its own after this many
	// seconds with no frame served: a forgotten view must not
	// watch forever. 0 disables the safety (the view then ends
	// only by the admin's End command or the session going away).
	IdleTTLSec int `json:"idleTtlSec"`
	// SimulateUser names the signed-in person the NON-WINDOWS
	// synthetic backend pretends is at the machine (empty means
	// nobody is signed in). Ignored by the Windows backend,
	// which selects from the machine's real session list.
	// Tests and support use it; SimulateSessions below is the
	// richer simulation and wins when set.
	SimulateUser string `json:"simulateUser"`
	// SimulateSessionFrames makes the synthetic backend's
	// session end itself (the person "signs out") after this
	// many frames have been served; 0 means it never does.
	// Ignored by the Windows backend.
	SimulateSessionFrames int `json:"simulateSessionFrames"`
	// SimulateSessions, when non-empty, replaces SimulateUser
	// in the NON-WINDOWS simulation: the synthetic session list
	// the interactive-session selection rule (cmd/mover
	// sessions.go) runs over, so tests can stage the real
	// shapes a machine presents: console only, RDP only, both,
	// none. Ignored by the Windows backend, which enumerates
	// the machine's real sessions.
	SimulateSessions []SimSession `json:"simulateSessions"`
}

// SimSession is one simulated terminal-services session for the
// synthetic view backend: who is signed in ("" is nobody),
// whether it is the physical console session, and whether it is
// active (an RDP session the person disconnected from is
// present but not active). State is the explicit WTS
// connection state (0 Active, 1 Connected, 4 Disconnected)
// and wins over the Active flag when non-zero.
type SimSession struct {
	User    string `json:"user"`
	Console bool   `json:"console"`
	Active  bool   `json:"active"`
	State   int    `json:"state"`
}

// Files configures the Files door: operator-driven file browsing,
// fetch (machine to cloud to the Viewer) and push (cloud to a
// folder on the machine) over the headless command channel. It
// follows the desk/view defaulting pattern: the block's defaults
// are merged under the file's values, so a config written before
// this block existed (every shipped overlay) parses with files
// ENABLED, and only an explicit "enabled": false turns it off.
type Files struct {
	// Enabled is the capability flag: false removes the files
	// capability from enrollment entirely, and the engine refuses
	// every files command with a plain reason.
	Enabled bool `json:"enabled"`
	// DownloadDir is the Viewer app's default save folder for
	// files it downloads from a machine. Empty means
	// ./relayn-downloads beside the app.
	DownloadDir string `json:"downloadDir"`
}

// Anchor configures the suite anchor: the planted Host service
// acting as the Relayn family's own SYSTEM carrier on its
// machine (see cmd/mover/anchor.go). Once a Host is planted, the
// anchor renews the Host itself and delivers sibling builds to
// the suite folder on signed operator command, so no Relayn work
// on that machine ever needs a human administrator or an outside
// tool again. The block follows the files pattern: defaults are
// merged under the file's values, so a config written before
// this block existed parses with the anchor ENABLED, and only an
// explicit "enabled": false turns it off (every anchor command
// then refuses with the one plain anchorDisabled message).
type Anchor struct {
	// Enabled is the capability flag: false removes the anchor
	// capability from enrollment entirely, and the engine
	// refuses every anchor command with a plain reason.
	Enabled bool `json:"enabled"`
	// SuiteDir is the folder sibling builds are delivered to.
	// Empty means <dataDir>/suite.
	SuiteDir string `json:"suiteDir"`
	// UpdateProofSec bounds how long the one-shot updater waits
	// for the new build to prove itself (a post-enroll alive
	// marker carrying the new stamp) before it rolls back to
	// the previous binary.
	UpdateProofSec int `json:"updateProofSec"`
}

// Cloud configures the coordination server binary (cmd/cloud reads the
// same config.json shape; flags override these values).
type Cloud struct {
	Addr            string `json:"addr"`
	DataDir         string `json:"dataDir"`
	RetentionHours  int    `json:"retentionHours"` // store-and-forward TTL; 0 = keep forever
	CleanupEveryMin int    `json:"cleanupEveryMin"`
	MaxChunkMB      int    `json:"maxChunkMB"` // per-chunk upload cap; 0 = 256MB hard cap
	// BaseExe is the path of the generic base executable the
	// cloud stamps role builds from for the anchor download
	// endpoint (GET /api/headless/build). Empty disables the
	// endpoint: it answers 501 BASE_EXE_NOT_CONFIGURED, the
	// same refusal the console pair download uses.
	BaseExe string `json:"baseExe"`
}

// Config is the full config.json shape.
type Config struct {
	Account  Account  `json:"account"`
	Role     string   `json:"role"`
	Server   Server   `json:"server"`
	Brand    Brand    `json:"brand"`
	Features Features `json:"features"`
	Mode     string   `json:"mode"`
	Mover    Mover    `json:"mover"`
	Transfer Transfer `json:"transfer"`
	Space    Space    `json:"space"`
	Admin    Admin    `json:"admin"`
	Limits   Limits   `json:"limits"`
	// Folders overrides individual entries of the machine's
	// resolved known-folder set (inventory.ResolveFolders). Keys:
	// profile, documents, desktop, downloads, pictures, videos,
	// music, roaming, local, fontsDir, wallpaper. A key that is
	// present replaces that folder; a key set to "" forces that
	// folder unresolved (imports of it go to needs-attention, never
	// to a fallback root). Normally absent: the registry/profile
	// resolver is the source of truth. Tests and support use it to
	// model redirected or missing folders.
	Folders  map[string]string `json:"folders"`
	Report   ReportCfg         `json:"report"`
	App      App               `json:"app"`
	Headless Headless          `json:"headless"`
	Desk     Desk              `json:"desk"`
	View     View              `json:"view"`
	Files    Files             `json:"files"`
	Anchor   Anchor            `json:"anchor"`
	Cloud    Cloud             `json:"cloud"`
	UI       UI                `json:"ui"`
	Messages map[string]string `json:"messages"`

	Source string `json:"-"` // file | inbuilt | defaults (missing file) | defaults (corrupt file) | defaults (corrupt inbuilt config)
}

// DefaultMessages carries every user-facing string of both UIs.
// {placeholder} tokens are substituted at render time.
func DefaultMessages() map[string]string {
	return map[string]string{
		"appTitle":               "Relayn Mover",
		"brandNameAdmin":         "Relayn Admin",
		"brandTaglineAdmin":      "Receive the move, keep everything",
		"brandBioAdmin":          "Moves sent from your linked Mover arrive here on their own. Import puts every file back in its own place on this machine, verified as it lands.",
		"brandNameViewer":        "Relayn Admin Viewer",
		"brandTaglineViewer":     "Watch and work on your machines from this chair",
		"brandBioViewer":         "Every machine enrolled on this account, in one list. Open a machine's background desktop, view its screen, or move files to and from it, all through the Relayn cloud.",
		"loading":                "Loading...",
		"noFeatures":             "This build has no features enabled in config.json.",
		"errorPrefix":            "Error: ",
		"moverIntro":             "This is the Mover build. Tick what moves, then tap the move button. Everything after that is automatic.",
		"adminIntro":             "This is the Admin build. Incoming moves from your linked Mover appear below on their own. Import is one tap.",
		"inventoryTitle":         "What is on this laptop",
		"inventoryEmpty":         "Nothing found to move.",
		"itemsWord":              "items",
		"nothingHere":            "Nothing found here.",
		"scanProblems":           "{count} scan problem(s) in this category:",
		"totalLine":              "Total: {count} items, {size}",
		"showMore":               "Show more",
		"showingOf":              "Showing {shown} of {total}",
		"selectAll":              "Select all",
		"clearAll":               "Clear",
		"selectedTotal":          "Selected: {count} paths, {size}",
		"etaLine":                "About {eta} left (estimate, from your current upload speed)",
		"startMove":              "Start move",
		"sending":                "Sending",
		"chunksWord":             "chunks",
		"moveSent":               "Move sent. It is waiting in the Admin inbox on the new machine.",
		"resumeLine":             "Unfinished move {id}",
		"resume":                 "Resume",
		"inboxTitle":             "Incoming moves",
		"inboxEmpty":             "No incoming moves yet. When your Mover sends one, it appears here on its own.",
		"listening":              "Listening",
		"reconnecting":           "Reconnecting...",
		"stillTransferring":      "Still transferring: {arrived} of {total} chunks have arrived.",
		"stillTransferringHint":  "Import unlocks on its own as soon as this move finishes sending.",
		"colMove":                "Move",
		"colFrom":                "From",
		"colSize":                "Size",
		"colFiles":               "Files",
		"colStatus":              "Status",
		"import":                 "Import",
		"reimport":               "Re-import",
		"importParts":            "Import parts...",
		"report":                 "Report",
		"importDone":             "Import finished. Report:",
		"continuityTitle":        "Continuity: how this machine feels now",
		"readyNow":               "Ready now",
		"needsAttention":         "Needs your attention",
		"partsPrompt":            "Pack paths to import, comma separated (example: documents/report.pdf, pictures/cat.jpg). Leave a category out to import the rest later.",
		"phasePreparing":         "Preparing",
		"phasePacking":           "Packing",
		"phaseWaiting":           "Waiting for the other machine",
		"phaseFetching":          "Fetching",
		"phaseImporting":         "Importing",
		"startBusy":              "Starting...",
		"importBusy":             "Importing...",
		"waitingText":            "Waiting for {destination}. This cannot continue until that machine is reachable. Retrying on its own; keep this window open.",
		"destinationUnknown":     "your other machine",
		"buildStampLabel":        "Build {stamp}",
		"targetingFor":           "Moving {user}'s files from this machine",
		"targetingNone":          "No user profile found on this machine",
		"targetingNoneHint":      "This window opened in the machine context, and no person's profile was found to move. Sign a user in on this machine first, or open the Mover from that person's own session.",
		"targetingSwitch":        "Move a different person's files:",
		"browserLeftTitle":       "Browser data left behind",
		"browserLeftNote":        "Browser sign-ins and saved site data can only move from the owner's own signed-in session, so these were not sent:",
		"viewerTitle":            "Background desktop",
		"viewerIntro":            "Host machines for this account are listed below. Open a machine's background desktop to work on it privately: the desktop is yours alone, nothing of it shows on that machine's screen, and only you can end the session.",
		"viewerMachinesEmpty":    "No host machines are enrolled for this account yet.",
		"viewerOpenDesktop":      "Open background desktop",
		"viewerEndSession":       "End session",
		"viewerLaunch":           "Launch",
		"viewerProgramHint":      "Program (example: notepad.exe)",
		"viewerArgsHint":         "Arguments (optional)",
		"viewerSessionLive":      "Session live on {machine}",
		"viewerSessionBadge":     "background desktop live",
		"viewerSessionEnded":     "Session ended.",
		"viewerWaiting":          "Waiting for the machine to answer...",
		"viewerOnline":           "online",
		"viewerOffline":          "offline",
		"viewerFramesWord":       "frames served",
		"viewerRefresh":          "Refresh machines",
		"viewerViewScreen":       "View screen",
		"viewerViewBadge":        "screen view live",
		"viewerViewLive":         "Viewing the screen on {machine}",
		"viewerViewingNote":      "You are only viewing this screen. Nothing here can click, type or change anything on it.",
		"viewerViewUser":         "Signed in as {user}",
		"viewerUserAway":         "Last seen signed in as {user} (session away)",
		"viewerPollFailing":      "Cannot hear orders: {reason}",
		"viewerEndView":          "End view",
		"viewerViewEnded":        "View ended.",
		"viewerNoSession":        "No one is signed in on this machine",
		"viewerTempMode":         "Temporary mode",
		"viewerTempModeNote":     "Temporary mode: this guard stops when its window closes. Run the Host as administrator once to plant it permanently.",
		"viewerServiceMode":      "Service mode",
		"viewerCloudUnreachable": "Cannot reach the cloud. Check the connection on this computer; this page keeps trying on its own.",
		"anchorDisabled":         "The anchor is turned off on this machine (disabled in config).",
		"viewerBuildStamp":       "build {stamp}",
		"viewerAnchorLast":       "Anchor: {outcome}",
		"filesTitle":             "Files",
		"filesDisabled":          "Files is turned off on this machine (disabled in config).",
		"filesEmpty":             "No files here.",
		"filesDownload":          "Download",
		"filesUpload":            "Upload",
		"filesConfirmFetch":      "Review the files below. Nothing moves until you confirm.",
		"filesSaveTo":            "Save downloads to",
		"filesDestFolder":        "Destination folder on that machine",
		"cancel":                 "Cancel",
		"moveCancelled":          "Move cancelled",
		"importCancelled":        "Import cancelled",
		"back":                   "Back",
	}
}

// Build-specific baked defaults. The two packaged app builds use Go
// build tags to register their role and features here from an init
// function in cmd/mover. The account ID itself is the generated
// bakedAccountID constant, shared by both builds of a pair.
var (
	buildRole        string
	buildFeatures    Features
	buildFeaturesSet bool
)

// SetBuildDefaults registers compile-time defaults for a shipped
// build. Passing an empty role clears the registration (used by
// tests). This happens at compile/init time only: no configuration
// is ever patched into a compiled or signed executable afterwards.
func SetBuildDefaults(role string, features Features) {
	buildRole = role
	buildFeatures = features
	buildFeaturesSet = role != ""
}

// BuildRole returns the role baked into this build by build tags
// (the packaged Mover and Admin exes). ok is false for a plain
// build with no baked role, like the generic console base exe:
// there the inbuilt overlay carries the role instead.
func BuildRole() (role string, ok bool) {
	return buildRole, buildFeaturesSet
}

// RawRole peeks at just the role a config blob declares, without
// loading or merging it. It exists for the sidecar role guard: the
// app must know a config file's role BEFORE honouring it, because
// both role exes live in the same folder on the owner's machine
// and a config written for the other role must never boot this
// one. ok is false when the blob is unreadable or declares no role
// (a role-less config guards nothing and loads as before). The
// value is normalised the way validate does: the four known roles
// (mover, admin, host, viewer) pass through; anything else present
// reads as mover.
func RawRole(raw []byte) (role string, ok bool) {
	var probe struct {
		Role *string `json:"role"`
	}
	if json.Unmarshal(raw, &probe) != nil || probe.Role == nil {
		return "", false
	}
	switch *probe.Role {
	case "admin", "host", "viewer":
		return *probe.Role, true
	}
	return "mover", true
}

// DefaultsMissing returns the baked defaults exactly as Load
// reports them for a missing file. The app uses it when every
// sidecar was rejected by the role guard: the guard must be able
// to land on pure defaults without naming a real file.
func DefaultsMissing() Config {
	cfg := Defaults()
	cfg.Source = "defaults (missing file)"
	finish(&cfg)
	return cfg
}

// Defaults returns the baked-in configuration for this build.
func Defaults() Config {
	cfg := Config{
		Account:  Account{ID: bakedAccountID},
		Role:     "mover",
		Server:   Server{URL: "https://relayn-server.onrender.com"},
		Brand:    defaultBrand,
		Features: Features{Move: true, Inbox: false, Import: false},
		Mode:     "fresh-import",
		Mover: Mover{
			SelectAllByDefault: true,
			Categories:         map[string]bool{"files": true, "appData": true, "setup": true, "browserPrep": true},
			CustomFolders:      []string{},
			ExcludePatterns:    []string{"Temp", "Cache"},
			SourceRoot:         "./source",
		},
		Transfer: Transfer{
			Profile: "standard",
			// Internet first (owner decision): the move is announced
			// and relayed over the internet and works between machines
			// anywhere. Direct peer (tunnel or LAN addresses) is an
			// opportunistic accelerator only, never the assumed route.
			LaneOrder:       []string{"internet", "tailscale", "radmin", "lan", "drive"},
			ChunkSizeMB:     8,
			Resume:          true,
			Encryption:      true,
			ParallelStreams: 8,
			IOBufferKB:      256,
			RetryCount:      3,
			RetryBackoffMs:  250,
			ChunkTimeoutSec: 120,
			PreferDirect:    false,
		},
		Space: Space{Policy: "warn-only"},
		Admin: Admin{
			ImportDefault:  "all",
			RestoreAppData: true,
			RestoreSetup:   RestoreSetup{Git: true, SSH: true, Fonts: true, Wallpaper: true, WiFi: true},
			VerifyHashes:   true, KeepPackAfterImport: true,
			// DestinationRoot intentionally has no default: restore
			// maps onto this machine's own folders, never a root.
		},
		Limits: Limits{},
		Report: ReportCfg{Format: "both", IncludeHashes: true},
		App: App{
			HTTPAddr: "127.0.0.1:8770", PeerAddr: "127.0.0.1:8771", DataDir: "./mover-data",
			PresenceSec: 10, UIPollMs: 700, RequestTimeoutSec: 60,
		},
		Headless: Headless{
			PollSec: 5, ServiceName: "RelaynMover",
		},
		Desk: Desk{
			Enabled: true, DesktopName: "RelaynDesk",
			Width: 1280, Height: 800, JPEGQuality: 70,
			MaxDimension: 1600, FrameFloorMs: 250, IdleTTLSec: 900,
			Launch: []string{},
		},
		View: View{
			Enabled: true,
			Width:   1280, Height: 720, JPEGQuality: 70,
			MaxDimension: 1600, FrameFloorMs: 250, IdleTTLSec: 900,
		},
		Files: Files{
			Enabled: true, DownloadDir: "",
		},
		Anchor: Anchor{
			Enabled: true, SuiteDir: "", UpdateProofSec: 120,
		},
		Cloud: Cloud{
			Addr: "127.0.0.1:8780", DataDir: "./cloud-data",
			RetentionHours: 168, CleanupEveryMin: 60, MaxChunkMB: 64,
		},
		UI:       UI{OpenBrowserOnStart: true},
		Messages: DefaultMessages(),
		Source:   "defaults",
	}
	if buildFeaturesSet {
		cfg.Role = buildRole
		cfg.Features = buildFeatures
	}
	return cfg
}

// IOBufferBytes is the streaming buffer size for file reads/writes.
func (t Transfer) IOBufferBytes() int {
	if t.IOBufferKB <= 0 {
		return 256 * 1024
	}
	return t.IOBufferKB * 1024
}

// ChunkSize resolves the effective chunk size in bytes.
func (c Config) ChunkSize() int64 {
	if c.Transfer.ChunkSizeBytes > 0 {
		return int64(c.Transfer.ChunkSizeBytes)
	}
	if c.Transfer.ChunkSizeMB > 0 {
		return int64(c.Transfer.ChunkSizeMB) * 1024 * 1024
	}
	return 8 * 1024 * 1024
}

// IOBuffer resolves the streaming buffer size.
func (c Config) IOBuffer() int {
	if c.Transfer.IOBufferKB > 0 {
		return c.Transfer.IOBufferKB * 1024
	}
	return 256 * 1024
}

// Msg returns a message with {placeholder} substitution; unknown keys
// render as the key itself so a missing string is visible, not silent.
func (c Config) Msg(key string, subs map[string]string) string {
	s, ok := c.Messages[key]
	if !ok {
		s = key
	}
	for k, v := range subs {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// Load reads config.json at path. It never fails: worst case it
// returns pure defaults with Source saying why.
func Load(path string) Config {
	raw, err := os.ReadFile(path)
	if err != nil {
		return DefaultsMissing()
	}
	return loadRaw(raw, "file", "defaults (corrupt file)")
}

// LoadInbuilt parses a config carried inside the executable itself
// (the overlay written by packaging or the online console; see
// overlay.go). Validation and merging are identical to Load; only
// the recorded Source differs.
func LoadInbuilt(raw []byte) Config {
	return loadRaw(raw, "inbuilt", "defaults (corrupt inbuilt config)")
}

// loadRaw is the shared parse/validate path for a config from any
// source: a sidecar file or the inbuilt overlay.
func loadRaw(raw []byte, source, corruptSource string) Config {
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	_, roleInFile := keys["role"]
	_, featuresInFile := keys["features"]
	// Did the owner explicitly set transfer.preferDirect? Flash Mode
	// defaults it on, but an explicit value in the file always wins.
	preferDirectSet := false
	if rawTransfer, ok := keys["transfer"]; ok {
		var tmap map[string]json.RawMessage
		if json.Unmarshal(rawTransfer, &tmap) == nil {
			_, preferDirectSet = tmap["preferDirect"]
		}
	}

	cfg := Defaults()
	if err := json.Unmarshal(raw, &cfg); err != nil {
		cfg = Defaults()
		cfg.Source = corruptSource
		finish(&cfg)
		return cfg
	}
	cfg.Source = source
	// messages merge: file values override defaults per key.
	merged := DefaultMessages()
	for k, v := range cfg.Messages {
		merged[k] = v
	}
	cfg.Messages = merged
	validate(&cfg)
	ApplyProfile(&cfg, preferDirectSet)
	applyRoleFeatures(&cfg, roleInFile, featuresInFile)
	finish(&cfg)
	return cfg
}

// ApplyProfile applies the named transfer profile. "flash" is the
// owner's Flash Mode: it removes every software bottleneck so the
// transfer saturates the slowest hardware link (NIC, disk, uplink):
// direct peer first, big chunks, many parallel streams, large I/O
// buffers, no pacing, no bandwidth cap. It raises floors only: a value
// the owner set higher in config.json is kept, and an explicit
// transfer.preferDirect in the file always wins over the profile.
// It makes no speed guarantee: the cap is whatever the hardware
// link allows.
func ApplyProfile(c *Config, preferDirectExplicit bool) {
	if c.Transfer.Profile != "flash" {
		c.Transfer.Profile = "standard"
		return
	}
	t := &c.Transfer
	if !preferDirectExplicit {
		t.PreferDirect = true
	}
	t.BandwidthLimitMbps = 0
	t.ChunkDelayMs = 0
	if t.ParallelStreams < 32 {
		t.ParallelStreams = 32
	}
	if t.IOBufferKB < 4096 {
		t.IOBufferKB = 4096
	}
	if t.ChunkSizeBytes == 0 && t.ChunkSizeMB < 32 {
		t.ChunkSizeMB = 32
	}
}

func finish(c *Config) {
	if c.App.MachineName == "" {
		if hn, err := os.Hostname(); err == nil {
			c.App.MachineName = hn
		} else {
			c.App.MachineName = "this machine"
		}
	}
}

var hexColor = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

func validate(c *Config) {
	d := Defaults()
	if !AccountIDValid(c.Account.ID) {
		// A sidecar config may omit or mistype the account ID. The
		// compiled-in pair ID (when this is a packaged build) is the
		// safe fallback; an invalid value must never replace it.
		c.Account.ID = d.Account.ID
	}
	if c.Role != "admin" && c.Role != "host" && c.Role != "viewer" {
		// Four roles exist: mover (the migration sender), admin
		// (the migration receiver), host (the background admin
		// service: headless enrollment + private desktop, no local
		// face) and viewer (the background admin viewer app).
		// Anything unrecognised normalises to mover, as before.
		c.Role = "mover"
	}
	if u, err := url.Parse(c.Server.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		c.Server.URL = d.Server.URL
	}
	c.Server.URL = strings.TrimRight(c.Server.URL, "/")
	if c.Mode != "fresh-import" {
		c.Mode = "fresh-import"
	}
	if c.Space.Policy != "warn-only" {
		c.Space.Policy = "warn-only"
	}
	// brand: hex + length checks
	if !hexColor.MatchString(c.Brand.PrimaryColor) {
		c.Brand.PrimaryColor = d.Brand.PrimaryColor
	}
	if !hexColor.MatchString(c.Brand.SuccessBackground) {
		c.Brand.SuccessBackground = d.Brand.SuccessBackground
	}
	if !hexColor.MatchString(c.Brand.SuccessColor) {
		c.Brand.SuccessColor = d.Brand.SuccessColor
	}
	if len(c.Brand.Name) == 0 || len(c.Brand.Name) > 60 {
		c.Brand.Name = d.Brand.Name
	}
	if len(c.Brand.Tagline) > 120 {
		c.Brand.Tagline = d.Brand.Tagline
	}
	if len(c.Brand.Bio) > 500 {
		c.Brand.Bio = d.Brand.Bio
	}
	// transfer bounds
	t := &c.Transfer
	if t.ChunkSizeMB < 0 || t.ChunkSizeMB > 512 {
		t.ChunkSizeMB = 8
	}
	if t.ChunkSizeBytes < 0 || t.ChunkSizeBytes > 512*1024*1024 {
		t.ChunkSizeBytes = 0
	}
	if t.ParallelStreams < 1 || t.ParallelStreams > 64 {
		t.ParallelStreams = 8
	}
	if t.IOBufferKB < 4 || t.IOBufferKB > 65536 {
		t.IOBufferKB = 256
	}
	if t.RetryCount < 0 || t.RetryCount > 20 {
		t.RetryCount = 3
	}
	if t.RetryBackoffMs < 0 || t.RetryBackoffMs > 60000 {
		t.RetryBackoffMs = 250
	}
	if t.ChunkTimeoutSec < 5 || t.ChunkTimeoutSec > 3600 {
		t.ChunkTimeoutSec = 120
	}
	if t.ChunkDelayMs < 0 || t.ChunkDelayMs > 60000 {
		t.ChunkDelayMs = 0
	}
	if t.BandwidthLimitMbps < 0 {
		t.BandwidthLimitMbps = 0
	}
	if len(t.LaneOrder) == 0 {
		t.LaneOrder = d.Transfer.LaneOrder
	}
	// app bounds
	if c.App.PresenceSec < 1 || c.App.PresenceSec > 3600 {
		c.App.PresenceSec = 10
	}
	if c.App.UIPollMs < 100 || c.App.UIPollMs > 60000 {
		c.App.UIPollMs = 700
	}
	if c.App.RequestTimeoutSec < 5 || c.App.RequestTimeoutSec > 3600 {
		c.App.RequestTimeoutSec = 60
	}
	if c.App.HTTPAddr == "" {
		c.App.HTTPAddr = d.App.HTTPAddr
	}
	if c.App.PeerAddr == "" {
		c.App.PeerAddr = d.App.PeerAddr
	}
	if c.App.DataDir == "" {
		c.App.DataDir = d.App.DataDir
	}
	// headless bounds
	if c.Headless.PollSec < 1 || c.Headless.PollSec > 3600 {
		c.Headless.PollSec = 5
	}
	if c.Headless.ServiceName == "" || len(c.Headless.ServiceName) > 80 {
		c.Headless.ServiceName = "RelaynMover"
	}
	// background desktop bounds
	dk := &c.Desk
	if dk.DesktopName == "" || len(dk.DesktopName) > 64 {
		dk.DesktopName = "RelaynDesk"
	}
	if dk.Width < 320 || dk.Width > 7680 {
		dk.Width = 1280
	}
	if dk.Height < 200 || dk.Height > 4320 {
		dk.Height = 800
	}
	if dk.JPEGQuality < 10 || dk.JPEGQuality > 95 {
		dk.JPEGQuality = 70
	}
	if dk.MaxDimension < 0 || (dk.MaxDimension > 0 && dk.MaxDimension < 160) || dk.MaxDimension > 7680 {
		dk.MaxDimension = 1600
	}
	if dk.FrameFloorMs < 50 || dk.FrameFloorMs > 60000 {
		dk.FrameFloorMs = 250
	}
	if dk.IdleTTLSec < 0 || (dk.IdleTTLSec > 0 && dk.IdleTTLSec < 5) || dk.IdleTTLSec > 86400 {
		dk.IdleTTLSec = 900
	}
	// view screen bounds
	vw := &c.View
	if vw.Width < 320 || vw.Width > 7680 {
		vw.Width = 1280
	}
	if vw.Height < 200 || vw.Height > 4320 {
		vw.Height = 720
	}
	if vw.JPEGQuality < 10 || vw.JPEGQuality > 95 {
		vw.JPEGQuality = 70
	}
	if vw.MaxDimension < 0 || (vw.MaxDimension > 0 && vw.MaxDimension < 160) || vw.MaxDimension > 7680 {
		vw.MaxDimension = 1600
	}
	if vw.FrameFloorMs < 50 || vw.FrameFloorMs > 60000 {
		vw.FrameFloorMs = 250
	}
	if vw.IdleTTLSec < 0 || (vw.IdleTTLSec > 0 && vw.IdleTTLSec < 5) || vw.IdleTTLSec > 86400 {
		vw.IdleTTLSec = 900
	}
	if len(vw.SimulateUser) > 128 {
		vw.SimulateUser = ""
	}
	if vw.SimulateSessionFrames < 0 {
		vw.SimulateSessionFrames = 0
	}
	if len(vw.SimulateSessions) > 16 {
		vw.SimulateSessions = vw.SimulateSessions[:16]
	}
	for i := range vw.SimulateSessions {
		if len(vw.SimulateSessions[i].User) > 128 {
			vw.SimulateSessions[i].User = ""
		}
	}
	// files bounds: the download dir is a plain folder path; an
	// absurd one falls back to the app-relative default (empty).
	c.Files.DownloadDir = strings.TrimSpace(c.Files.DownloadDir)
	if len(c.Files.DownloadDir) > 1024 {
		c.Files.DownloadDir = ""
	}
	// anchor bounds: the suite dir is a plain folder path; an
	// absurd one falls back to the data-dir default (empty). The
	// proof window is bounded so a typo can neither brick an
	// update at ten seconds nor park a rollback for a day.
	c.Anchor.SuiteDir = strings.TrimSpace(c.Anchor.SuiteDir)
	if len(c.Anchor.SuiteDir) > 1024 {
		c.Anchor.SuiteDir = ""
	}
	if c.Anchor.UpdateProofSec < 10 || c.Anchor.UpdateProofSec > 3600 {
		c.Anchor.UpdateProofSec = 120
	}
	// cloud bounds
	if c.Cloud.Addr == "" {
		c.Cloud.Addr = d.Cloud.Addr
	}
	if c.Cloud.DataDir == "" {
		c.Cloud.DataDir = d.Cloud.DataDir
	}
	if c.Cloud.RetentionHours < 0 || c.Cloud.RetentionHours > 24*365 {
		c.Cloud.RetentionHours = 168
	}
	if c.Cloud.CleanupEveryMin < 1 || c.Cloud.CleanupEveryMin > 24*60 {
		c.Cloud.CleanupEveryMin = 60
	}
	if c.Cloud.MaxChunkMB < 0 || c.Cloud.MaxChunkMB > 4096 {
		c.Cloud.MaxChunkMB = 64
	}
	// limits + report
	if c.Limits.MaxFileSizeMB < 0 {
		c.Limits.MaxFileSizeMB = 0
	}
	if c.Limits.MaxPackSizeMB < 0 {
		c.Limits.MaxPackSizeMB = 0
	}
	switch c.Report.Format {
	case "json", "text", "both":
	default:
		c.Report.Format = "json"
	}
	if c.Admin.ImportDefault != "parts" {
		c.Admin.ImportDefault = "all"
	}
	if c.Mover.Categories == nil {
		c.Mover.Categories = d.Mover.Categories
	}
	if c.Mover.SourceRoot == "" {
		c.Mover.SourceRoot = d.Mover.SourceRoot
	}
	c.Mover.TargetUser = strings.TrimSpace(c.Mover.TargetUser)
	if len(c.Mover.TargetUser) > 128 {
		c.Mover.TargetUser = ""
	}
	// admin.destinationRoot is deprecated and ignored (see Admin).
	// It is deliberately NOT backfilled with a default any more.
	// message sanity: cap lengths, drop empty overrides
	for k, v := range c.Messages {
		if len(v) > 1000 {
			c.Messages[k] = DefaultMessages()[k]
		}
	}
}

// applyRoleFeatures reconciles role and features. An explicit role in
// the file with no explicit features derives features from the role.
func applyRoleFeatures(c *Config, roleInFile, featuresInFile bool) {
	if roleInFile && (c.Role == "host" || c.Role == "viewer") {
		// The Background Admin faces are role-defined, full stop:
		// no feature flags in any file can give the host a local
		// surface or the viewer a migration surface, so an explicit
		// host or viewer role always derives the empty feature set
		// (unlike mover/admin below, where explicit features win).
		c.Features = Features{Move: false, Inbox: false, Import: false}
		return
	}
	if roleInFile && !featuresInFile {
		switch c.Role {
		case "admin":
			c.Features = Features{Move: false, Inbox: true, Import: true}
		default:
			c.Features = Features{Move: true, Inbox: false, Import: false}
		}
		return
	}
	if featuresInFile && !roleInFile {
		if (c.Features.Inbox || c.Features.Import) && !c.Features.Move {
			c.Role = "admin"
		}
	}
}

// AccountIDValid mirrors Relayn's account rule: 8-64 URL-safe chars.
func AccountIDValid(id string) bool {
	if len(id) < 8 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

package main

// Backstage targeting mode.
//
// ScreenConnect Backstage (and any "run as SYSTEM" toolbox launch)
// starts tools as NT AUTHORITY\SYSTEM in session 0, on a hidden
// desktop the technician can see and drive, while the signed-in
// user sees nothing. A Mover launched there resolves its OWN
// process profile (C:\Windows\system32\config\systemprofile): an
// empty stranger's home with no files and no Chrome profile. The
// first live Backstage run (2026-10-26) scanned exactly that and
// found 0 items everywhere.
//
// Targeting mode fixes the aim instead of the identity: the Mover
// keeps running as SYSTEM (that is what makes it reachable without
// disturbing the signed-in user) but scans, selects and sends ONE
// real person's profile, chosen explicitly and stated in the
// window header ("Moving <user>'s files from this machine"). The
// pack paths carry the headless multi-profile namespace
// (profiles/<user>/...), so the destination Admin restores into
// that same person's profile. The systemprofile is never scanned
// as if it were a person; when no real profile exists the window
// says so plainly and nothing is scanned at all.
//
// The browser category is the one exception, mirroring the
// headless no-session rule exactly: DPAPI-wrapped browser data is
// bound to the owner's own logon session and cannot be unwrapped
// from the machine context, so browser payload entries are
// excluded at manifest time and named on the job (BrowserExcluded)
// as needing the owner's own session. Files, appData, setup items
// and custom folders move fully.

import (
	"log"
	"net/http"
	"strings"

	"relayn-mover/internal/config"
	"relayn-mover/internal/inventory"
)

// Platform hooks, swapped by unit tests. The real implementations
// live in targeting_windows.go and targeting_other.go.
var (
	// detectMachineContextFn reports whether this process runs in
	// the machine context (SYSTEM token or session 0), and why.
	detectMachineContextFn = platformMachineContext
	// consoleUserFn names the holder of the active console
	// session: a profile user name or SID, "" when unknown.
	consoleUserFn = platformConsoleUser
)

// targetingDecision decides whether this process aims at another
// user's profile. Only a Mover targets: the Admin restores onto the
// machine it runs on and is never aimed at someone else. A config
// targetUser forces targeting on (operators, tests). Otherwise the
// machine context decides: a Mover running as SYSTEM or in
// session 0 is on a hidden desktop by construction, and its own
// profile is never the right thing to scan.
func targetingDecision(cfg config.Config) (on bool, reason string) {
	if cfg.Role != "mover" {
		return false, ""
	}
	if strings.TrimSpace(cfg.Mover.TargetUser) != "" {
		return true, "config targetUser"
	}
	if machine, why := detectMachineContextFn(); machine {
		return true, why
	}
	return false, ""
}

// selectTarget picks the profile a targeting move covers.
//   - A forced name (config targetUser) wins, matched case
//     insensitively against profile user names. A forced name that
//     matches nobody yields no target at all: an explicit aim at a
//     person who is not there must surface as the no-profile state,
//     never silently re-aim at someone else.
//   - Exactly one real profile is the target.
//   - With several, the console user (the person actually signed
//     in at the keyboard) is the default; consoleUser may be a
//     user name or a SID, both are matched.
//   - Otherwise the first profile wins. On non-Windows machines
//     and in tests the headless.profiles override order is the
//     profile list, so its first entry is the deterministic pick.
func selectTarget(profiles []inventory.Profile, forced, consoleUser string) (inventory.Profile, bool) {
	if len(profiles) == 0 {
		return inventory.Profile{}, false
	}
	if forced = strings.TrimSpace(forced); forced != "" {
		for _, p := range profiles {
			if strings.EqualFold(p.User, forced) {
				return p, true
			}
		}
		return inventory.Profile{}, false
	}
	if len(profiles) == 1 {
		return profiles[0], true
	}
	if consoleUser != "" {
		for _, p := range profiles {
			if strings.EqualFold(p.User, consoleUser) ||
				(p.SID != "" && strings.EqualFold(p.SID, consoleUser)) {
				return p, true
			}
		}
	}
	return profiles[0], true
}

// initTargeting resolves this process's targeting state once: the
// profile list (the headless enumeration, system pseudo-profiles
// already excluded there) and the chosen target. The result is
// cached on the app; the profile switcher updates the choice.
func (a *app) initTargeting() {
	a.tgtMu.Lock()
	defer a.tgtMu.Unlock()
	if a.tgtInit {
		return
	}
	a.tgtInit = true
	on, reason := targetingDecision(a.cfg)
	if !on {
		return
	}
	a.tgtOn = true
	a.tgtReason = reason
	a.tgtProfiles = headlessProfiles(a.cfg)
	if t, ok := selectTarget(a.tgtProfiles, a.cfg.Mover.TargetUser, consoleUserFn()); ok {
		a.tgtUser = t.User
	}
	log.Printf("targeting: active (%s): %d user profile(s) on this machine, target %q",
		reason, len(a.tgtProfiles), a.tgtUser)
	if a.tgtUser == "" {
		log.Printf("targeting: NO user profile found: nothing will be scanned (the system profile is not a person)")
	}
}

// targetingOn reports whether this process is in targeting mode.
func (a *app) targetingOn() bool {
	a.initTargeting()
	a.tgtMu.Lock()
	defer a.tgtMu.Unlock()
	return a.tgtOn
}

// targetProfile returns the profile the targeting scan covers.
func (a *app) targetProfile() (inventory.Profile, bool) {
	a.initTargeting()
	a.tgtMu.Lock()
	defer a.tgtMu.Unlock()
	if !a.tgtOn || a.tgtUser == "" {
		return inventory.Profile{}, false
	}
	for _, p := range a.tgtProfiles {
		if p.User == a.tgtUser {
			return p, true
		}
	}
	return inventory.Profile{}, false
}

// targetingState is the /api/state view of targeting: whether it
// is active, whose move this is, and every profile the switcher
// can aim at.
func (a *app) targetingState() (on bool, user string, users []string) {
	a.initTargeting()
	a.tgtMu.Lock()
	defer a.tgtMu.Unlock()
	users = []string{}
	if !a.tgtOn {
		return false, "", users
	}
	for _, p := range a.tgtProfiles {
		users = append(users, p.User)
	}
	return true, a.tgtUser, users
}

// setTargetUser moves the aim to another enumerated profile (the
// UI profile switcher). It reports whether the name is one of the
// machine's profiles; an unknown name changes nothing. A switch
// drops the cached browse index: the tree on screen belongs to
// the previous target.
func (a *app) setTargetUser(name string) bool {
	a.initTargeting()
	a.tgtMu.Lock()
	found := false
	if a.tgtOn {
		for _, p := range a.tgtProfiles {
			if strings.EqualFold(p.User, name) {
				a.tgtUser = p.User
				found = true
				break
			}
		}
	}
	a.tgtMu.Unlock()
	if found {
		invalidateInventoryIndex()
		log.Printf("targeting: target switched to %q", name)
	}
	return found
}

// targetScan is the targeting inventory: ONE profile scanned with
// the headless per-profile machinery (its own known folders, its
// own Chrome directory merged for the browser category), with
// every pack path namespaced profiles/<user>/... so the move is
// self-describing and the destination Admin restores it into that
// person's profile. With no target it scans nothing and says why
// in diagnostics.
func (a *app) targetScan() inventory.Result {
	p, ok := a.targetProfile()
	if !ok {
		res := inventory.Result{
			Items:       []inventory.Item{},
			Categories:  map[string]int64{},
			Diagnostics: map[string]*inventory.CategoryDiag{},
		}
		d := res.Diag("files")
		d.Errors = append(d.Errors, inventory.ScanError{
			Path:  "targeting",
			Error: "no user profile found on this machine; nothing was scanned",
		})
		return res
	}
	res, source := a.headlessScanProfile(p)
	label := strings.NewReplacer("/", "_", "\\", "_").Replace(p.User)
	for i := range res.Items {
		res.Items[i].PackPath = "profiles/" + label + "/" + res.Items[i].PackPath
	}
	res.Finish()
	log.Printf("targeting: scanned profile %s (%s, folders via %s): %d items, %d bytes",
		p.User, p.Dir, source, res.TotalFiles, res.TotalBytes)
	return res
}

// apiTarget is the profile switcher endpoint: POST {"user": name}
// re-aims a targeting Mover at another profile on this machine.
// The scan, the browse tree and the next Start all follow the new
// target; nothing is sent by the switch itself.
func (a *app) apiTarget(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if !a.targetingOn() {
		writeJSON(w, 409, map[string]string{"error": "targeting is not active on this instance"})
		return
	}
	var in struct {
		User string `json:"user"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.User) == "" {
		writeJSON(w, 400, map[string]string{"error": "user required"})
		return
	}
	if !a.setTargetUser(in.User) {
		writeJSON(w, 404, map[string]string{"error": "no user profile named " + in.User + " on this machine"})
		return
	}
	_, user, users := a.targetingState()
	writeJSON(w, 200, map[string]any{"ok": true, "targetUser": user, "targetProfiles": users})
}

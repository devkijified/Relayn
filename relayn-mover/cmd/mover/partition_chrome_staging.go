package main

// THE PARTITION: Chrome-staging slice (on top of session-export).
//
// BASE: build stamp 202610281609, commit d86e185.
//
// Shape, per from-claude-chrome-staging-go and the six session-export
// rulings:
//
//   1. The Partition shell's Chrome icon launches Chrome with the machine's
//      Partition profile (relayn-partition/<machine>/profile) as
//      --user-data-dir. Operator-triggered only; nothing launches silently.
//   2. Paste/confirm of a child share stays on the EXISTING
//      POST /api/partition/session-export endpoint (operator-confirmed,
//      single-use). This file adds no second share-pull endpoint.
//   3. On the launched Chrome's first open, the EXT imports the delivered
//      session file (relayn-session-export.json) on the operator's confirm
//      inside that Chrome. After a SUCCESSFUL import the file is deleted
//      via POST /api/partition/session-consume. A FAILED import leaves the
//      file and names the reason. Session auto delivery adds one branch:
//      for a machine the admin has ARMED on the server, this import page
//      carries an auto marker and the same import fires on its own, with
//      no confirm. Unarmed machines keep the confirm flow unchanged.
//   4. Writes stay inside the Partition sandbox profile. No live browser
//      profile is ever written. No OS secret-store unwrap. Envelope stays v:2.
//   5. Limits stay honest: cookie jar only; no localStorage/IDB restore.
//
// The EXT cannot read the sandbox filesystem itself, so the Viewer mediates
// the already-delivered jar (GET session-staged) and the delete-or-leave
// decision (POST session-consume). That is not a second share-pull: the
// single-use child-share was already consumed by session-export.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// partitionChromeProfileDir is the only user-data-dir Chrome-staging may
// name: the machine's Partition sandbox profile. Never a live browser
// profile under AppData or elsewhere.
func (a *app) partitionChromeProfileDir(machineID string) string {
	return filepath.Join(a.partitionSandboxRoot(machineID), "profile")
}

// partitionFindExtensionDir locates the unpacked Relayn EXT so the staged
// Chrome can load it with --load-extension. Walks a few pack-relative
// candidates; returns "" when none exist (launch still opens Chrome, the
// operator installs the EXT by hand in that case).
func partitionFindExtensionDir() string {
	candidates := []string{
		filepath.Join("extension"),
		filepath.Join("..", "extension"),
		filepath.Join("..", "..", "extension"),
		filepath.Join("..", "..", "..", "extension"),
	}
	for _, c := range candidates {
		mani := filepath.Join(c, "manifest.json")
		if st, err := os.Stat(mani); err == nil && !st.IsDir() {
			abs, err := filepath.Abs(c)
			if err == nil {
				return abs
			}
			return c
		}
	}
	return ""
}

// partitionChromeExe resolves a Chrome / Chromium binary the same way the
// Viewer window opener does (window.go chromeCandidates). Empty string means
// none found; the launch handler refuses by name.
func partitionChromeExe() string {
	return findBrowserExe(chromeCandidates())
}

// apiPartitionChromeLaunch starts Chrome against the Partition profile for
// one machine. POST {machineId}. Operator-triggered only (the Partition
// shell's Chrome icon). The profile path is always under
// relayn-partition/<machine>/profile; a path that escapes that root is
// refused. Opens the in-Chrome import UI so the operator can confirm the
// EXT import of a previously delivered session file.
func (a *app) apiPartitionChromeLaunch(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	profile := a.partitionChromeProfileDir(in.MachineID)
	absProfile, err := filepath.Abs(profile)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "could not resolve the Partition profile path"})
		return
	}
	// Fence: the user-data-dir MUST stay inside the sandbox. Never a live
	// browser profile.
	absRoot, err := filepath.Abs(a.partitionSandboxRoot(in.MachineID))
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "could not resolve the Partition sandbox"})
		return
	}
	sep := string(filepath.Separator)
	if absProfile != absRoot && !strings.HasPrefix(absProfile, absRoot+sep) {
		writeJSON(w, 500, map[string]string{"error": "refused: Chrome profile path escaped the Partition sandbox"})
		return
	}
	if err := os.MkdirAll(absProfile, 0o755); err != nil {
		writeJSON(w, 500, map[string]string{"error": "could not prepare the Partition profile"})
		return
	}

	exe := partitionChromeExe()
	if exe == "" {
		writeJSON(w, 409, map[string]string{"error": "Chrome was not found on this computer: install Google Chrome, then try again"})
		return
	}

	extDir := partitionFindExtensionDir()
	importURL := "http://" + a.cfg.App.HTTPAddr + "/api/partition/chrome/import-ui?machineId=" + urlQueryEscape(in.MachineID)

	args := []string{
		"--user-data-dir=" + absProfile,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-sync",
	}
	if extDir != "" {
		args = append(args,
			"--disable-extensions-except="+extDir,
			"--load-extension="+extDir,
		)
	}
	args = append(args, importURL)

	cmd := exec.Command(exe, args...)
	// Detach: the Viewer must not wait on Chrome. Platform-specific hold
	// is best-effort; Start alone is enough for the operator trial.
	if err := cmd.Start(); err != nil {
		writeJSON(w, 500, map[string]string{"error": "could not start Chrome: " + err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":          true,
		"machineId":   in.MachineID,
		"profileDir":  absProfile,
		"chromeExe":   exe,
		"extension":   extDir,
		"importURL":   importURL,
		"pid":         cmd.Process.Pid,
		"limits":      "cookie jar only; no localStorage or IndexedDB restore",
		"sandboxOnly": true,
	})
}

// urlQueryEscape is a tiny local helper so this file does not pull net/url
// just for one machineId. machineId is already sandbox-safe (alphanumeric
// plus -_), so a conservative escape is enough.
func urlQueryEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// apiPartitionChromeImportUI serves the operator-confirm page that the
// staged Chrome opens on first launch. The EXT content script on this
// path wires the Confirm button to importPartitionSession.
func (a *app) apiPartitionChromeImportUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		http.Error(w, "machineId required", http.StatusBadRequest)
		return
	}
	staged := a.partitionExportStagedPath(machineID)
	has := false
	if st, err := os.Stat(staged); err == nil && !st.IsDir() {
		has = true
	}
	// Session auto delivery: for an ARMED machine with a session
	// waiting, the import fires on its own (the extension content
	// script reads autoImport below and runs the same import the
	// Confirm button runs). Unarmed machines, and any machine
	// whose arm state cannot be read, get the manual page exactly
	// as before: autoImport is simply absent from the boot script.
	autoImport := false
	if has {
		if armed, err := a.partitionCloudArm(machineID); err == nil && armed {
			autoImport = true
		}
	}
	autoArg := ""
	if autoImport {
		autoArg = ",\n  autoImport: true"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	statusLine := "No delivered session is waiting in this Partition profile."
	btnDisabled := " disabled"
	if has && autoImport {
		statusLine = "A delivered session is waiting. It will be brought into this Chrome on its own. Cookie jar only; localStorage and IndexedDB are not restored."
		btnDisabled = ""
	} else if has {
		statusLine = "A delivered session is waiting. Confirm to import the cookie jar into this Chrome. Cookie jar only; localStorage and IndexedDB are not restored."
		btnDisabled = ""
	}
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Partition session import</title>
<style>
 body{font:15px/1.45 system-ui,sans-serif;max-width:36rem;margin:2.5rem auto;padding:0 1rem;color:#1a1511;background:#f7f1ea}
 h1{font-size:1.25rem;margin:0 0 .75rem}
 p{margin:.5rem 0}
 button{font:inherit;padding:.55rem 1rem;border-radius:6px;border:1px solid #3a3028;background:#1a1511;color:#f2ebe3;cursor:pointer}
 button[disabled]{opacity:.45;cursor:not-allowed}
 #ptImportStatus{margin-top:1rem;color:#5a4a3a}
 #ptImportStatus.err{color:#a12828}
</style></head><body>
<h1>Partition session import</h1>
<p id="ptImportHint">%s</p>
<p>Limits: cookie jar only. localStorage and IndexedDB are not restored.</p>
<p>Machine: <code id="ptImportMachine">%s</code></p>
<button id="ptImportConfirm"%s>Confirm import</button>
<p id="ptImportStatus"></p>
<script>
window.__RELAYN_PARTITION_IMPORT__ = {
  machineId: %q,
  viewerBase: location.origin,
  hasSession: %v%s
};
</script>
</body></html>`, statusLine, machineID, btnDisabled, machineID, has, autoArg)
}

// apiPartitionSessionStaged returns the delivered session file for the EXT
// inside the staged Chrome to import. GET ?machineId=. 404 when absent
// (already consumed, or never delivered). This is not a share-pull: the
// child share was already consumed by session-export.
func (a *app) apiPartitionSessionStaged(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	path := a.partitionExportStagedPath(machineID)
	raw, err := os.ReadFile(path)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "no delivered session is waiting in this Partition profile"})
		return
	}
	var staged partitionExportStaged
	if json.Unmarshal(raw, &staged) != nil {
		writeJSON(w, 500, map[string]string{"error": "delivered session file is malformed"})
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":          true,
		"machineId":   staged.MachineID,
		"accountId":   staged.AccountID,
		"requestId":   staged.RequestID,
		"cookieCount": staged.CookieCount,
		"siteCount":   staged.SiteCount,
		"cookies":     staged.Cookies,
		"origins":     staged.Origins,
		"v":           staged.V,
		"limits":      "cookie jar only; origins recorded verbatim, never restored",
	})
}

// apiPartitionSessionConsume finalises an EXT import attempt. POST
// {machineId, ok, reason?}. On ok=true the delivered session file is
// deleted (it must not become a reusable session token). On ok=false the
// file is left in place and the named reason is echoed so the operator
// can see why.
func (a *app) apiPartitionSessionConsume(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		OK        bool   `json:"ok"`
		Reason    string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	path := a.partitionExportStagedPath(in.MachineID)
	if _, err := os.Stat(path); err != nil {
		writeJSON(w, 404, map[string]string{"error": "no delivered session file to finalise"})
		return
	}
	if in.OK {
		if err := os.Remove(path); err != nil {
			writeJSON(w, 500, map[string]string{"error": "could not remove the delivered session file after a successful import: " + err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{
			"ok":        true,
			"deleted":   true,
			"machineId": in.MachineID,
		})
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "import failed (unnamed reason)"
	}
	// Leave the file. Record the reason next to it so a later trial can
	// read why, by name, without losing the jar.
	reasonPath := path + ".last-failure.txt"
	_ = os.WriteFile(reasonPath, []byte(reason+"\n"), 0o600)
	writeJSON(w, 200, map[string]any{
		"ok":        true,
		"deleted":   false,
		"machineId": in.MachineID,
		"reason":    reason,
		"leftPath":  path,
	})
}

// partitionChromeProfileIsSandbox reports whether candidate resolves inside
// the machine's Partition sandbox. Used by the launch fence and by tests.
func (a *app) partitionChromeProfileIsSandbox(machineID, candidate string) bool {
	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	absRoot, err := filepath.Abs(a.partitionSandboxRoot(machineID))
	if err != nil {
		return false
	}
	sep := string(filepath.Separator)
	return absCand == absRoot || strings.HasPrefix(absCand, absRoot+sep)
}

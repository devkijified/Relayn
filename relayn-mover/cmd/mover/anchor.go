package main

// The suite anchor: the planted RelaynHost service as the Relayn
// family's own SYSTEM carrier on its machine (owner, 2026-10-27:
// "we can have our own suite that carries system write and it
// can care for her other siblings, without ever needing
// screenconnect"). The anchor adds two signed operator commands
// to the headless protocol, in the same family as desk-end and
// files-push (machine-secret HMAC over the canonical command;
// see headless.go):
//
//	anchor-update  {stamp}
//	    The anchor renews ITSELF. It fetches the fresh Host
//	    build for its own account from the server's build
//	    endpoint (GET /api/headless/build, machine-authenticated,
//	    account-scoped, license-gated like the pair downloads),
//	    verifies the download (the declared byte size must match
//	    and the build stamp embedded in the binary must equal
//	    the commanded stamp; mismatches are refused BY NAME),
//	    stages it beside the registered exe, and hands the swap
//	    to a detached one-shot updater process (the same exe,
//	    internal subcommand "anchor-updater", spawned by the
//	    service so it runs as SYSTEM, the deskhelper/viewhelper
//	    pattern). The engine then stops itself; the updater
//	    waits for the stop, replaces the exe at the registered
//	    path (keeping the old binary as <exe>.prev), restarts
//	    the service, and waits for the new instance to prove
//	    itself with a post-enroll alive marker carrying the new
//	    stamp. No proof inside anchor.updateProofSec: the
//	    updater ROLLS BACK to the .prev binary and restarts it.
//	    A failed update never leaves a machine with no guard:
//	    the old service is either never stopped (staging and
//	    verification happen first, while it runs) or is
//	    restarted by the rollback.
//
//	anchor-deliver {role, stamp?}
//	    The anchor tends the family: it fetches a sibling build
//	    (mover, admin, viewer or host) from the same endpoint,
//	    verifies the fetched binary's overlay account equals
//	    THIS machine's account (foreign-account builds are
//	    refused BY NAME) and its role equals the commanded role,
//	    and places it in the suite folder (<dataDir>/suite/
//	    <role>.exe, or anchor.suiteDir when configured). A
//	    host-role sibling is planted or refreshed through the
//	    existing service plant path where the platform and the
//	    anchor's rights allow; elsewhere it is placed and the
//	    result says so plainly.
//
// Every deed is recorded three ways: the local anchor log
// (<dataDir>/anchor/anchor.log), the persisted anchor state
// (<dataDir>/anchor/state.json) whose snapshot rides every
// enroll and heartbeat as "anchor" (so the machine record shows
// the last action and its outcome), and the result the command
// posts, which the servers fold into the anchor ledger the
// console shows beside the files ledger.
//
// There are NO silent auto-updates: an admin orders each update
// from the console (which names the exact target stamp in its
// confirm step), the anchor executes it. Config block "anchor"
// {enabled, suiteDir, updateProofSec}; disabled refuses every
// anchor command with the one plain anchorDisabled message.

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"relayn-mover/internal/config"
)

// anchorDirName is the state folder under the app data dir.
const anchorDirName = "anchor"

// anchorState is one anchor deed (or the deed in flight). It is
// persisted to <dataDir>/anchor/state.json, carried on enroll
// and heartbeat bodies as "anchor", and posted inside anchor
// command results, where the servers fold it into the ledger.
type anchorState struct {
	Action    string `json:"action"` // "update" | "deliver"
	Role      string `json:"role,omitempty"`
	FromStamp string `json:"fromStamp,omitempty"`
	ToStamp   string `json:"toStamp,omitempty"`
	Outcome   string `json:"outcome"` // updating | updated | rolled back | delivered | refused | failed | already current
	Detail    string `json:"detail,omitempty"`
	At        string `json:"at"` // RFC3339
}

// anchorHandoff is the deed passed to the one-shot updater
// process: everything it needs to finish a swap after the
// engine that ordered it has stopped. Written by the engine to
// <dataDir>/anchor/handoff.json; the updater deletes it when
// the deed concludes, whatever the outcome.
type anchorHandoff struct {
	Action       string   `json:"action"` // "update" | "deliver"
	Role         string   `json:"role"`
	TargetPath   string   `json:"targetPath"` // the registered exe the swap replaces
	StagedPath   string   `json:"stagedPath"` // the verified new binary waiting beside it
	PrevPath     string   `json:"prevPath"`   // where the old binary is kept during the deed
	FromStamp    string   `json:"fromStamp"`
	ToStamp      string   `json:"toStamp"`
	DataDir      string   `json:"dataDir"`
	AnchorDir    string   `json:"anchorDir"`
	Mode         string   `json:"mode"` // the engine's run mode: "service" | "foreground"
	ServiceName  string   `json:"serviceName"`
	Argv         []string `json:"argv"` // engine argv (process-mode relaunch)
	PID          int      `json:"pid"`  // engine process id (process-mode stop watch)
	ChildPID     int      `json:"childPid,omitempty"`
	ProofWaitSec int      `json:"proofWaitSec"`
}

func (h *anchorHandoff) statePath() string  { return filepath.Join(h.AnchorDir, "state.json") }
func (h *anchorHandoff) logPath() string    { return filepath.Join(h.AnchorDir, "anchor.log") }
func (h *anchorHandoff) alivePath() string  { return filepath.Join(h.AnchorDir, "alive.json") }
func (h *anchorHandoff) selfPath(dir string) string {
	return filepath.Join(dir, "handoff.json")
}

// anchorAlive is the proof marker the engine writes right after
// a successful enroll: the updater reads it to know the new
// build actually came up and checked in.
type anchorAlive struct {
	Stamp     string `json:"stamp"`
	MachineID string `json:"machineId"`
	At        string `json:"at"`
}

// ---------- state + log (engine and updater share these) ----------

// anchorMu serializes anchor state reads and writes inside the
// engine process (leaf lock; the updater is a separate process
// and only ever writes when the engine is stopped).
var anchorMu sync.Mutex

func (r *hlRunner) anchorDir() string {
	return filepath.Join(r.a.cfg.App.DataDir, anchorDirName)
}

func (r *hlRunner) suiteDir() string {
	if d := r.a.cfg.Anchor.SuiteDir; d != "" {
		return d
	}
	return filepath.Join(r.a.cfg.App.DataDir, "suite")
}

// loadAnchorState reads the persisted deed, if any.
func loadAnchorState(dir string) (anchorState, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return anchorState{}, false
	}
	var st anchorState
	if json.Unmarshal(raw, &st) != nil || st.Outcome == "" {
		return anchorState{}, false
	}
	return st, true
}

func writeAnchorStateFile(dir string, st anchorState) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	tmp := filepath.Join(dir, "state.json.tmp")
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(dir, "state.json"))
	}
}

// setAnchorState records a deed on the runner, on disk, and in
// the anchor log in one step.
func (r *hlRunner) setAnchorState(st anchorState) {
	if st.At == "" {
		st.At = time.Now().UTC().Format(time.RFC3339)
	}
	anchorMu.Lock()
	r.anchorLast = st
	anchorMu.Unlock()
	writeAnchorStateFile(r.anchorDir(), st)
	r.anchorLogf("anchor %s (%s): %s %s", st.Action, st.Role, st.Outcome, st.Detail)
}

// anchorSnapshot returns the current deed for enroll/heartbeat
// bodies, or nil when no deed has ever been recorded.
func (r *hlRunner) anchorSnapshot() *anchorState {
	anchorMu.Lock()
	defer anchorMu.Unlock()
	if r.anchorLast.Outcome == "" {
		return nil
	}
	st := r.anchorLast
	return &st
}

// anchorLogf appends one line to the anchor log and mirrors it
// to the process log. The updater process uses anchorLogTo with
// its own file handle; the engine uses this.
func (r *hlRunner) anchorLogf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	log.Printf("headless: %s", line)
	appendAnchorLog(r.anchorDir(), line)
}

func appendAnchorLog(dir, line string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "anchor.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), line)
}

// anchorCapable reports the enrollment capability: the anchor
// enabled AND this build the Host, the family's planted guard.
// Anchor commands themselves re-check both conditions.
func (r *hlRunner) anchorCapable() bool {
	return r.a.cfg.Anchor.Enabled && r.a.cfg.Role == "host"
}

// noteAnchorAlive writes the proof marker after a successful
// enroll and reconciles a deed the updater may not have lived
// to conclude: a handoff whose target stamp equals the running
// stamp means THIS process is the update's proof.
func (r *hlRunner) noteAnchorAlive() {
	dir := r.anchorDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	mid, _ := r.client.creds()
	raw, _ := json.Marshal(anchorAlive{
		Stamp: currentBuildStamp(), MachineID: mid,
		At: time.Now().UTC().Format(time.RFC3339),
	})
	_ = os.WriteFile(filepath.Join(dir, "alive.json"), raw, 0o644)
	if st, ok := loadAnchorState(dir); ok && st.Outcome == "updating" &&
		st.ToStamp != "" && st.ToStamp == currentBuildStamp() {
		done := st
		done.Outcome = "updated"
		done.Detail = fmt.Sprintf("The Host is now running build %s (it was %s).",
			st.ToStamp, stampOrNone(st.FromStamp))
		done.At = time.Now().UTC().Format(time.RFC3339)
		anchorMu.Lock()
		r.anchorLast = done
		anchorMu.Unlock()
		writeAnchorStateFile(dir, done)
		r.anchorLogf("anchor %s (%s): updated %s", done.Action, done.Role, done.Detail)
		_ = os.Remove(filepath.Join(dir, "handoff.json"))
	}
}

func stampOrNone(s string) string {
	if s == "" {
		return "an unstamped build"
	}
	return s
}

// ---------- the build download ----------

// getBuild fetches one role build for this machine's account
// from the server's build endpoint with the machine credentials
// (the endpoint is account-scoped and license-gated server-side).
// It returns the bytes plus the server's declared stamp and size
// headers; the caller verifies all three against each other.
func (c *hlClient) getBuild(role string) (data []byte, stamp string, declared int64, err error) {
	url := c.base + "/api/headless/build?role=" + role
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("X-Account-Id", c.account)
	if mid, sec := c.creds(); mid != "" {
		req.Header.Set("X-Machine-Id", mid)
		req.Header.Set("X-Machine-Secret", sec)
	}
	// Builds are ~10 MB; give the fetch its own generous client
	// rather than the short request timeout the JSON calls use.
	hc := &http.Client{Timeout: 10 * time.Minute}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 96<<20))
	if resp.StatusCode >= 300 {
		return nil, "", 0, &hlHTTPError{
			Status: resp.StatusCode,
			Body:   strings.TrimSpace(string(raw)),
			msg: fmt.Sprintf("headless GET /api/headless/build?role=%s: %d: %s",
				role, resp.StatusCode, strings.TrimSpace(string(raw))),
		}
	}
	declared = resp.ContentLength
	if v := resp.Header.Get("X-Build-Size"); v != "" {
		var n int64
		if _, serr := fmt.Sscanf(v, "%d", &n); serr == nil && n > 0 {
			declared = n
		}
	}
	return raw, resp.Header.Get("X-Build-Stamp"), declared, nil
}

// verifyFetchedBuild is the anchor's trust check on a download,
// pure so the tests pin it directly. wantStamp may be empty
// (the command named no stamp: the fetched build's own stamp is
// then the record). Every refusal names its reason.
func verifyFetchedBuild(data []byte, declaredSize int64, wantStamp, wantRole string, cfg config.Config) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("the downloaded build is empty; refused")
	}
	if declaredSize > 0 && int64(len(data)) != declaredSize {
		return "", fmt.Errorf("the downloaded build is %d bytes but the server declared %d bytes; refused",
			len(data), declaredSize)
	}
	stamp := config.ExtractBuildStamp(data)
	if stamp == "" {
		return "", fmt.Errorf("the downloaded build carries no build stamp; refused")
	}
	if wantStamp != "" && stamp != wantStamp {
		return "", fmt.Errorf("the downloaded build carries stamp %s, not the commanded stamp %s; refused",
			stamp, wantStamp)
	}
	raw, ok := config.ExtractOverlay(data)
	if !ok {
		return "", fmt.Errorf("the downloaded build carries no account overlay; refused")
	}
	var probe struct {
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
		Role string `json:"role"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return "", fmt.Errorf("the downloaded build's overlay does not parse; refused")
	}
	if probe.Account.ID != cfg.Account.ID {
		return "", fmt.Errorf("the downloaded build belongs to account %s, not this machine's account %s; refused as a foreign build",
			probe.Account.ID, cfg.Account.ID)
	}
	if probe.Role != wantRole {
		return "", fmt.Errorf("the downloaded build is a %s build, not the %s build this command asked for; refused",
			probe.Role, wantRole)
	}
	return stamp, nil
}

// ---------- command execution ----------

// anchorRefused posts the standard signed-command refusal.
func (r *hlRunner) anchorRefused(cmd hlCommand, kind, why string) {
	log.Printf("headless: REFUSED %s command %s: %s", kind, cmd.ID, why)
	r.postResult(cmd.ID, map[string]any{
		"status": "refused",
		"error":  "signature verification failed: " + kind + " refused",
	})
}

// anchorGate applies the checks every anchor command shares:
// the config flag, the Host-only rule, and the signature. It
// posts the refusal itself and reports whether to proceed.
func (r *hlRunner) anchorGate(cmd hlCommand, kind string) bool {
	if !r.a.cfg.Anchor.Enabled {
		r.postResult(cmd.ID, map[string]any{"error": r.a.cfg.Msg("anchorDisabled", nil)})
		return false
	}
	if r.a.cfg.Role != "host" {
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error": fmt.Sprintf("the anchor lives on the Host build; this machine runs the %s build, so anchor commands do not apply here",
				r.a.cfg.Role),
		})
		return false
	}
	if !verifyCommandSignature(r.client.secretValue(), cmd) {
		r.anchorRefused(cmd, kind, "signature verification failed; nothing was done")
		return false
	}
	return true
}

// execAnchorUpdate runs the self-update: fetch, verify, stage,
// hand the swap to the detached updater, report, stop. The old
// guard keeps running until the updater confirms it stopped,
// so every failure before the handoff leaves it untouched.
func (r *hlRunner) execAnchorUpdate(cmd hlCommand, obj map[string]any) {
	if !r.anchorGate(cmd, "anchor-update") {
		return
	}
	want := payloadString(obj, "stamp")
	if want == "" {
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "the update command carried no target build stamp; an update names its exact target stamp",
		})
		return
	}
	cur := currentBuildStamp()
	if want == cur {
		st := anchorState{Action: "update", Role: "host", FromStamp: cur, ToStamp: want,
			Outcome: "already current",
			Detail:  fmt.Sprintf("The Host is already on build %s; nothing to do.", want)}
		r.setAnchorState(st)
		r.postResult(cmd.ID, map[string]any{
			"status": "done", "fromStamp": cur, "toStamp": want, "anchor": st,
			"note": "already on the commanded build",
		})
		return
	}
	data, _, declared, err := r.client.getBuild("host")
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "failed",
			"error": fmt.Sprintf("the Host build could not be downloaded: %v", err)})
		return
	}
	if _, err := verifyFetchedBuild(data, declared, want, "host", r.a.cfg); err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "refused", "error": err.Error()})
		return
	}
	if err := r.beginAnchorSwap(cmd, "update", "host", data, want); err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "failed", "error": err.Error()})
		return
	}
	st := r.anchorSnapshot()
	res := map[string]any{"status": "updating", "fromStamp": cur, "toStamp": want}
	if st != nil {
		res["anchor"] = *st
	}
	r.postResult(cmd.ID, res)
	r.stopForAnchor()
}

// beginAnchorSwap stages a verified build and spawns the
// detached updater for a swap whose target is THIS executable
// (the self-update, and the host-sibling refresh when this
// engine is the service being refreshed).
func (r *hlRunner) beginAnchorSwap(cmd hlCommand, action, role string, data []byte, stamp string) error {
	return r.beginAnchorSwapAt(cmd, action, role, data, stamp, "")
}

// beginAnchorSwapAt is beginAnchorSwap with an explicit swap
// target (the service's registered path when it differs from
// the running executable, the host-sibling refresh case).
func (r *hlRunner) beginAnchorSwapAt(cmd hlCommand, action, role string, data []byte, stamp, targetOverride string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("the running executable could not be located: %w", err)
	}
	target := exe
	if targetOverride != "" {
		target = targetOverride
	}
	dir := r.anchorDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("the anchor folder could not be created: %w", err)
	}
	staged := filepath.Join(dir, fmt.Sprintf("stage-%s-%s.exe", role, stamp))
	if err := writeFileAtomic(staged, data); err != nil {
		return fmt.Errorf("the new build could not be staged: %w", err)
	}
	h := anchorHandoff{
		Action: action, Role: role,
		TargetPath: target, StagedPath: staged,
		PrevPath:  target + ".prev",
		FromStamp: currentBuildStamp(), ToStamp: stamp,
		DataDir:   r.a.cfg.App.DataDir, AnchorDir: dir,
		Mode: r.runMode, ServiceName: r.a.cfg.Headless.ServiceName,
		Argv: os.Args[1:], PID: os.Getpid(),
		ProofWaitSec: r.a.cfg.Anchor.UpdateProofSec,
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	hpath := h.selfPath(dir)
	if err := os.WriteFile(hpath, raw, 0o644); err != nil {
		return fmt.Errorf("the updater handoff could not be written: %w", err)
	}
	verb := "updated"
	if action == "deliver" {
		verb = "refreshed"
	}
	r.setAnchorState(anchorState{
		Action: action, Role: role, FromStamp: h.FromStamp, ToStamp: stamp,
		Outcome: "updating",
		Detail: fmt.Sprintf("The Host is restarting onto build %s so the %s build is %s; the previous build is kept until the new one proves itself.",
			stamp, role, verb),
	})
	if err := spawnAnchorUpdater(exe, hpath); err != nil {
		r.setAnchorState(anchorState{
			Action: action, Role: role, FromStamp: h.FromStamp, ToStamp: stamp,
			Outcome: "failed",
			Detail:  fmt.Sprintf("The updater process could not be started: %v. The current build is untouched.", err),
		})
		return fmt.Errorf("the updater process could not be started: %w", err)
	}
	r.anchorLogf("anchor %s (%s): updater spawned for the swap to build %s (target %s)",
		action, role, stamp, target)
	return nil
}

// stopForAnchor asks the loop to stop shortly after the result
// post has landed, so the updater finds the old guard down.
func (r *hlRunner) stopForAnchor() {
	if r.stopFn == nil {
		log.Printf("headless: anchor: no stop hook wired; the updater will wait for this process to end")
		return
	}
	go func() {
		time.Sleep(time.Second)
		r.stopFn()
	}()
}

// writeFileAtomic writes via a sibling .part file and a rename,
// the files-push discipline: a half-written build never sits at
// its final name.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	part := path + ".part"
	if err := os.WriteFile(part, data, 0o755); err != nil {
		return err
	}
	return os.Rename(part, path)
}

// execAnchorDeliver runs a sibling delivery: fetch, verify
// (account + role), place in the suite folder, and plant or
// refresh a host sibling's service where that applies.
func (r *hlRunner) execAnchorDeliver(cmd hlCommand, obj map[string]any) {
	if !r.anchorGate(cmd, "anchor-deliver") {
		return
	}
	role := payloadString(obj, "role")
	switch role {
	case "mover", "admin", "viewer", "host":
	default:
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  fmt.Sprintf("anchor-deliver names a sibling role (mover, admin, viewer or host); %q is not one", role),
		})
		return
	}
	want := payloadString(obj, "stamp")
	data, _, declared, err := r.client.getBuild(role)
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "failed",
			"error": fmt.Sprintf("the %s build could not be downloaded: %v", role, err)})
		return
	}
	stamp, err := verifyFetchedBuild(data, declared, want, role, r.a.cfg)
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "refused", "error": err.Error()})
		return
	}
	dest := filepath.Join(r.suiteDir(), role+".exe")
	if err := writeFileAtomic(dest, data); err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "failed",
			"error": fmt.Sprintf("the %s build could not be placed in the suite folder: %v", role, err)})
		return
	}
	detail := fmt.Sprintf("The %s build %s was placed in the suite folder at %s.", role, stamp, dest)
	outcome := "delivered"
	note := "placed in the suite folder"
	if role == "host" {
		action, regPath, plantNote := anchorPlantHostFn(r.a.cfg, dest)
		switch action {
		case "planted":
			detail += " Its service was planted at that path and started."
			note = "placed in the suite folder; service planted and started"
		case "current":
			detail += " The Host service is already registered at that path."
			note = "placed in the suite folder; service already registered there"
		case "refresh":
			// The service points at another path: the deed
			// becomes a swap onto the delivered build through
			// the same updater discipline as a self-update.
			detail += fmt.Sprintf(" The Host service is registered at %s; it is being restarted onto the delivered build.", regPath)
			note = "placed in the suite folder; service refresh onto the delivered build queued"
			st := anchorState{Action: "deliver", Role: role,
				FromStamp: currentBuildStamp(), ToStamp: stamp,
				Outcome: "delivered", Detail: detail}
			if err := r.beginAnchorSwapAt(cmd, "deliver", "host", data, stamp, regPath); err != nil {
				r.postResult(cmd.ID, map[string]any{"status": "failed",
					"error": fmt.Sprintf("the delivered build was placed, but its service refresh could not start: %v", err),
					"anchor": st})
				return
			}
			r.postResult(cmd.ID, map[string]any{
				"status": "done", "role": role, "toStamp": stamp,
				"placed": dest, "note": note, "anchor": st,
			})
			if r.runMode == "service" {
				// This engine IS that service: it stops so
				// the updater can swap the registered path.
				r.stopForAnchor()
			}
			return
		default: // "placed"
			if plantNote != "" {
				detail += " " + plantNote
				note = "placed in the suite folder only: " + plantNote
			}
		}
	}
	st := anchorState{Action: "deliver", Role: role, ToStamp: stamp,
		Outcome: outcome, Detail: detail}
	r.setAnchorState(st)
	r.postResult(cmd.ID, map[string]any{
		"status": "done", "role": role, "toStamp": stamp,
		"placed": dest, "note": note, "anchor": st,
	})
}

// anchorPlantHostFn is the platform seam for the host-role
// sibling plant (Windows: the real SCM plant; elsewhere: an
// honest placed-only answer). Tests replace it.
//
// Returns (action, regPath, note):
//
//	"planted"  a fresh service was installed at suitePath and started
//	"current"  the service is already registered at suitePath
//	"refresh"  the service is registered at regPath instead; the
//	           caller swaps it onto the delivered build
//	"placed"   no plant happened; note says why, in plain words
var anchorPlantHostFn = platformAnchorPlantHost

// ---------- the one-shot updater ----------

// runAnchorUpdater executes a handoff: it is the second half of
// every anchor swap, run as a detached process (same exe,
// "anchor-updater" subcommand) so it survives the engine it
// replaces. SYSTEM when the service spawned it, which is what
// makes the swap rights-free for everyone else forever after.
func runAnchorUpdater(handoffPath string) int {
	raw, err := os.ReadFile(handoffPath)
	if err != nil {
		return 1
	}
	var h anchorHandoff
	if err := json.Unmarshal(raw, &h); err != nil {
		return 1
	}
	ulog := func(format string, args ...any) {
		line := "updater: " + fmt.Sprintf(format, args...)
		appendAnchorLog(h.AnchorDir, line)
		log.Printf("anchor %s", line)
	}
	sys := anchorSysFor(&h)
	proofWait := time.Duration(h.ProofWaitSec) * time.Second
	if proofWait <= 0 {
		proofWait = 120 * time.Second
	}
	// A stale alive marker must never prove a new build: the
	// marker only counts when written after this moment.
	_ = os.Remove(h.alivePath())
	ulog("deed started: %s (%s) build %s to build %s at %s",
		h.Action, h.Role, stampOrNone(h.FromStamp), h.ToStamp, h.TargetPath)
	if !sys.WaitStopped(&h, 90*time.Second) {
		ulog("the old guard did not stop within 90 seconds; the update is aborted and nothing was replaced")
		writeAnchorStateFile(h.AnchorDir, anchorState{
			Action: h.Action, Role: h.Role, FromStamp: h.FromStamp, ToStamp: h.ToStamp,
			Outcome: "failed",
			Detail:  "The update was aborted: the old guard did not stop, so nothing was replaced. The current build is still on duty.",
			At:      time.Now().UTC().Format(time.RFC3339),
		})
		return 1
	}
	// The swap itself: keep the old binary as .prev until the
	// new one proves itself.
	hadPrev := false
	if _, err := os.Stat(h.TargetPath); err == nil {
		_ = os.Remove(h.PrevPath)
		if err := os.Rename(h.TargetPath, h.PrevPath); err != nil {
			ulog("the current build could not be set aside: %v; aborting with the guard untouched", err)
			_ = sys.Start(&h)
			return 1
		}
		hadPrev = true
	}
	if err := os.Rename(h.StagedPath, h.TargetPath); err != nil {
		ulog("the new build could not be placed at %s: %v; restoring the previous build", h.TargetPath, err)
		if hadPrev {
			_ = os.Rename(h.PrevPath, h.TargetPath)
		}
		_ = sys.Start(&h)
		writeAnchorStateFile(h.AnchorDir, anchorState{
			Action: h.Action, Role: h.Role, FromStamp: h.FromStamp, ToStamp: h.ToStamp,
			Outcome: "failed",
			Detail:  "The new build could not be placed; the previous build is on duty again.",
			At:      time.Now().UTC().Format(time.RFC3339),
		})
		return 1
	}
	ulog("new build placed at %s; starting it", h.TargetPath)
	if err := sys.Start(&h); err != nil {
		return anchorRollback(&h, sys, ulog, fmt.Sprintf("the new build could not be started: %v", err))
	}
	// Proof: the alive marker carrying the new stamp, inside
	// the bound. Fail fast when the new guard dies young.
	deadline := time.Now().Add(proofWait)
	graceUntil := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(h.alivePath()); err == nil {
			var alive anchorAlive
			if json.Unmarshal(raw, &alive) == nil && alive.Stamp == h.ToStamp {
				ulog("the new build %s checked in; the deed is done", h.ToStamp)
				detail := fmt.Sprintf("The Host updated itself from build %s to build %s.",
					stampOrNone(h.FromStamp), h.ToStamp)
				if h.Action == "deliver" {
					detail = fmt.Sprintf("The Host service was refreshed onto the delivered build %s (it was %s).",
						h.ToStamp, stampOrNone(h.FromStamp))
				}
				writeAnchorStateFile(h.AnchorDir, anchorState{
					Action: h.Action, Role: h.Role, FromStamp: h.FromStamp, ToStamp: h.ToStamp,
					Outcome: "updated",
					Detail:  detail,
					At:      time.Now().UTC().Format(time.RFC3339),
				})
				_ = os.Remove(h.PrevPath)
				_ = os.Remove(handoffPath)
				return 0
			}
		}
		if time.Now().After(graceUntil) && !sys.Running(&h) {
			return anchorRollback(&h, sys, ulog,
				"the new build started and then stopped again")
		}
		time.Sleep(time.Second)
	}
	return anchorRollback(&h, sys, ulog,
		fmt.Sprintf("the new build did not check in within %d seconds", h.ProofWaitSec))
}

// anchorRollback puts the previous binary back on duty. The
// invariant the owner ordered: a failed update leaves the OLD
// guard running or restarted, never no guard.
func anchorRollback(h *anchorHandoff, sys anchorSys, ulog func(string, ...any), reason string) int {
	ulog("rolling back: %s", reason)
	_ = sys.Stop(h)
	failed := h.TargetPath + ".failed"
	_ = os.Remove(failed)
	if err := os.Rename(h.TargetPath, failed); err != nil {
		ulog("the failed build could not be set aside: %v", err)
		_ = os.Remove(h.TargetPath)
	}
	if _, err := os.Stat(h.PrevPath); err == nil {
		if err := os.Rename(h.PrevPath, h.TargetPath); err != nil {
			ulog("the previous build could not be restored: %v; the failed build is kept at %s", err, failed)
			writeAnchorStateFile(h.AnchorDir, anchorState{
				Action: h.Action, Role: h.Role, FromStamp: h.FromStamp, ToStamp: h.ToStamp,
				Outcome: "failed",
				Detail:  "The update failed and the previous build could not be restored automatically; the anchor log has the details.",
				At:      time.Now().UTC().Format(time.RFC3339),
			})
			return 1
		}
	}
	if err := sys.Start(h); err != nil {
		ulog("the previous build could not be restarted: %v", err)
	} else {
		for i := 0; i < 30 && !sys.Running(h); i++ {
			time.Sleep(time.Second)
		}
	}
	writeAnchorStateFile(h.AnchorDir, anchorState{
		Action: h.Action, Role: h.Role, FromStamp: h.FromStamp, ToStamp: h.ToStamp,
		Outcome: "rolled back",
		Detail: fmt.Sprintf("The update to build %s was rolled back: %s. The previous build %s is on duty again.",
			h.ToStamp, reason, stampOrNone(h.FromStamp)),
		At: time.Now().UTC().Format(time.RFC3339),
	})
	ulog("rollback complete: the previous build %s is on duty again", stampOrNone(h.FromStamp))
	return 1
}

// ---------- updater platform seam ----------

// anchorSys is how the updater watches and drives the guard it
// replaces: the SCM on Windows in service mode, a plain process
// everywhere else. Unit tests drive the whole updater through a
// fake at this seam.
type anchorSys interface {
	// WaitStopped reports whether the old guard is fully down
	// inside the timeout.
	WaitStopped(h *anchorHandoff, timeout time.Duration) bool
	// Start launches the (new or restored) build at
	// h.TargetPath and records what it launched on the handoff
	// (the child pid in process mode).
	Start(h *anchorHandoff) error
	// Stop ends whatever Start launched (or the service).
	Stop(h *anchorHandoff) error
	// Running reports whether the guard is up right now.
	Running(h *anchorHandoff) bool
}

// anchorSysFor picks the driver for a handoff. It is a variable
// so tests can substitute the fake without a build tag.
var anchorSysFor = func(h *anchorHandoff) anchorSys {
	if h.Mode == "service" {
		return platformServiceAnchorSys(h)
	}
	return procAnchorSys{}
}

// procAnchorSys drives the guard as a plain detached process:
// the foreground headless mode, and every non-Windows run.
type procAnchorSys struct{}

func (procAnchorSys) WaitStopped(h *anchorHandoff, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if h.PID <= 0 || !processAlive(h.PID) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (procAnchorSys) Start(h *anchorHandoff) error {
	pid, err := spawnDetachedProcess(h.TargetPath, h.Argv)
	if err != nil {
		return err
	}
	h.ChildPID = pid
	return nil
}

func (procAnchorSys) Stop(h *anchorHandoff) error {
	pid := h.ChildPID
	if pid <= 0 {
		pid = h.PID
	}
	if pid <= 0 {
		return nil
	}
	return killProcess(pid)
}

func (procAnchorSys) Running(h *anchorHandoff) bool {
	pid := h.ChildPID
	if pid <= 0 {
		pid = h.PID
	}
	return pid > 0 && processAlive(pid)
}

// spawnAnchorUpdater launches this executable's anchor-updater
// subcommand detached from the engine: it must outlive the
// engine it is about to replace. A variable so tests can fake
// the handoff without spawning real processes.
var spawnAnchorUpdater = func(exe, handoffPath string) error {
	_, err := spawnDetachedProcess(exe, []string{"anchor-updater", handoffPath})
	return err
}

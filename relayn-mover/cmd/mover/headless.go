package main

// The headless engine: the Mover running with no desktop and no
// signed-in user, driven by commands from the account's cloud
// server (the same server.url the interactive app uses). It is
// started by the "headless" subcommand (foreground, for testing
// and support) or by the Windows service (see service*.go), and it
// runs ONLY this loop: no window, no browser, no local UI.
//
// The operating law is unchanged: automate the carrying, never the
// deciding. A human on the cloud side composes and signs every
// shipment. The engine verifies the HMAC signature on every
// "start" command before executing it and refuses unsigned or
// badly signed starts, logging the refusal. Scan, browse and paths
// commands move no data and are unsigned, exactly as the console
// issues them.
//
// Protocol (shared with the cloud server and the console):
//
//   POST /api/headless/enroll    {machineId, name, os,
//     profiles:[{user, profileDir}], capabilities:{desktop}}
//     -> {machineId, machineSecret}. Re-enrolling mints a FRESH
//     secret and drops pending commands server-side, so the
//     returned secret is persisted the moment it arrives.
//   POST /api/headless/heartbeat {state, jobId, progress,
//     capabilities:{desktop}} on the poll interval (capped so a
//     heartbeat lands at least every 15s: the server's online
//     window is 30s from the last heartbeat).
//   GET  /api/headless/commands  -> [{id, type, payload,
//     signature}]; signature is HMAC-SHA256 hex of the canonical
//     JSON of {id, type, payload} keyed by the machineSecret.
//   POST /api/headless/commands/{id}/result {"result": <payload>}
//
// Command types: "scan", "browse" {prefix}, "paths" {prefix},
// "start" {moveName, paths:[concrete pack paths]}, "cancel"
// {jobId} where jobId is the start command's id (the same id the
// heartbeat reports while the job runs). Plus the Background Admin
// family: "desk-open", "desk-frame", "desk-input", "desk-launch"
// and "desk-end" (see backdesk.go); desk-end is signed and
// verified exactly like "start", because ending the admin's
// session is fenced to the admin alone. Plus "viewprobe"
// {paint} (see view_windows.go): the view helper's birth twin,
// launched for measurement only; it is signed and verified
// exactly like "start" too, because it launches a child into
// the signed-in user's session. Plus "host-log" {lines?}:
// the tail of this machine's own host.log, read-only, signed
// and verified exactly like "start" too, because the log names
// this machine's inner workings and goes only to the account's
// admin (see execHostLog below).

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"relayn-mover/internal/config"
	"relayn-mover/internal/inventory"
	"relayn-mover/internal/model"
)

// ---------- canonical JSON + command signatures ----------

// canonicalJSON renders v (decoded with json.Decoder.UseNumber)
// exactly as the server's canonical form: object keys sorted at
// every level, arrays in order, no whitespace. String escaping
// matches the server's JSON.stringify-of-sorted-copy semantics as
// produced by the Python twin used in tests: only the quote, the
// backslash and control characters are escaped (short forms where
// they exist, else \u00xx), and non-ASCII passes through as raw
// UTF-8. Numbers keep their literal form.
func canonicalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := writeCanonical(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeCanonical(b *bytes.Buffer, v any) error {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case json.Number:
		b.WriteString(t.String())
	case string:
		writeCanonicalString(b, t)
	case []any:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanonical(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonicalString(b, k)
			b.WriteByte(':')
			if err := writeCanonical(b, t[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		// Anything the decoder did not produce (a value built in
		// code): round-trip it through JSON so numbers normalise
		// the same way.
		raw, err := json.Marshal(t)
		if err != nil {
			return err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var norm any
		if err := dec.Decode(&norm); err != nil {
			return err
		}
		return writeCanonical(b, norm)
	}
	return nil
}

func writeCanonicalString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// hlCommand is one command as the cloud delivers it.
type hlCommand struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	Signature string          `json:"signature"`
}

// payloadObj decodes the command payload as a JSON object with
// numbers preserved. A missing payload is the empty object.
func (c hlCommand) payloadObj() (map[string]any, error) {
	if len(c.Payload) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(c.Payload))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("command payload is not a JSON object")
	}
	return obj, nil
}

// signCommand computes the HMAC-SHA256 signature of a command:
// the canonical JSON of {id, type, payload}, keyed by the raw
// machineSecret string, lowercase hex.
func signCommand(secret string, cmd hlCommand) (string, error) {
	payload, err := cmd.payloadObj()
	if err != nil {
		return "", err
	}
	canon, err := canonicalJSON(map[string]any{
		"id": cmd.ID, "type": cmd.Type, "payload": payload,
	})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(canon)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// verifyCommandSignature reports whether the command carries the
// signature the holder of the machine secret would have produced.
// A missing or malformed signature never verifies.
func verifyCommandSignature(secret string, cmd hlCommand) bool {
	if cmd.Signature == "" || secret == "" {
		return false
	}
	want, err := signCommand(secret, cmd)
	if err != nil {
		return false
	}
	return hmac.Equal([]byte(want), []byte(strings.ToLower(cmd.Signature)))
}

func payloadString(obj map[string]any, key string) string {
	if v, ok := obj[key].(string); ok {
		return v
	}
	return ""
}

func payloadStrings(obj map[string]any, key string) []string {
	raw, ok := obj[key].([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, e := range raw {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// ---------- cloud client (machine-authenticated) ----------

// hlClient talks to the account's cloud server with the headless
// machine credentials. The X-Account-Id header rides on every
// call, as everywhere else in the product; the machine headers
// ride on everything except enroll itself.
type hlClient struct {
	base    string
	account string
	// adminKey is the licence binding key from this build's
	// config, sent on calls that pass through admin-side doors
	// (the partition session doors the harvest stages through).
	// Machine doors ignore the header. Empty when unbound.
	adminKey string
	http     *http.Client

	// mu guards the credentials: commands execute on their own
	// goroutines (see pollCommands) and read them for every
	// result post, while the loop lane can rotate them at any
	// moment through a re-enroll. Every access goes through it.
	mu        sync.Mutex
	machineID string
	secret    string
}

// creds snapshots the current credentials under the lock.
func (c *hlClient) creds() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.machineID, c.secret
}

// setCreds installs fresh credentials under the lock (enroll).
func (c *hlClient) setCreds(machineID, secret string) {
	c.mu.Lock()
	c.machineID, c.secret = machineID, secret
	c.mu.Unlock()
}

// secretValue reads just the secret under the lock (the
// command signature checks).
func (c *hlClient) secretValue() string {
	_, s := c.creds()
	return s
}

func (c *hlClient) do(method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		return 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Account-Id", c.account)
	if c.adminKey != "" {
		req.Header.Set("X-Admin-Key", c.adminKey)
	}
	if path != "/api/headless/enroll" {
		if mid, sec := c.creds(); mid != "" {
			req.Header.Set("X-Machine-Id", mid)
			req.Header.Set("X-Machine-Secret", sec)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, &hlHTTPError{
			Status: resp.StatusCode,
			Body:   strings.TrimSpace(string(raw)),
			msg: fmt.Sprintf("headless %s %s: %d: %s",
				method, path, resp.StatusCode, strings.TrimSpace(string(raw))),
		}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("headless %s %s: bad response: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

// hlHTTPError is a non-2xx answer from the headless server,
// carrying the status and the response body so callers can key
// recovery decisions on the server's actual error shape instead
// of a bare status code.
type hlHTTPError struct {
	Status int
	Body   string
	msg    string
}

func (e *hlHTTPError) Error() string { return e.msg }

// isUnknownMachine reports whether err is the server saying it
// does not know this machine: the machine was forgotten (the
// server's registry is in-memory; a redeploy or restart wipes
// it) or its secret was rotated away. The shapes are the two
// servers' actual answers, pinned by unit tests:
//
//   - TS store needMachine (mover-headless.ts) and Go cloud
//     hlAuth alike: 401 {"error":"machine auth failed"}.
//   - The operator-side "machine not enrolled" 404 exists on
//     the enqueue path of both servers; no machine call gets
//     it today, but the shape is recognised so a future route
//     answering it still triggers recovery.
//
// A 401 with any other body (a missing account header, a
// license refusal) is NOT this: re-enrolling cannot fix those,
// and must not be attempted for them.
func isUnknownMachine(err error) bool {
	var he *hlHTTPError
	if !errors.As(err, &he) {
		return false
	}
	switch he.Status {
	case 401:
		return strings.Contains(he.Body, "machine auth failed")
	case 404:
		return strings.Contains(he.Body, "machine not enrolled")
	}
	return false
}

// ---------- persisted machine + job state ----------

// hlMachineState is the enrolled identity, persisted in the data
// dir: the stable per-install machineId and the CURRENT secret
// (re-enrollment rotates it; the newest is always what is saved).
type hlMachineState struct {
	MachineID string `json:"machineId"`
	Secret    string `json:"machineSecret"`
}

// hlJobRecord is the headless job bookkeeping that must survive a
// service restart or a machine reboot: which signed command the
// current move belongs to, and whether its result was reported.
// The move itself (selection, manifest, acked chunks) lives in the
// engine's own outgoing job state beside it; this record is the
// link between the two.
type hlJobRecord struct {
	CommandID       string   `json:"commandId"`
	MoveID          string   `json:"moveId"`
	Name            string   `json:"name"`
	Paths           []string `json:"paths"`
	Phase           string   `json:"phase"`
	Kind            string   `json:"kind,omitempty"` // "" = start move; "files-fetch" = Files door fetch
	BrowserExcluded []string `json:"browserExcluded,omitempty"`
	Resumed         bool     `json:"resumed,omitempty"`
	ResultPosted    bool     `json:"resultPosted"`
	StartedAt       string   `json:"startedAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

func (r *hlRunner) stateDir() string {
	if r.a.cfg.Role == "host" {
		// The Host's footprint is one flat home (see
		// anchorAppDataDirAt): the identity and job records
		// sit directly in the data dir, beside the exe, with
		// no headless subfolder.
		return r.a.cfg.App.DataDir
	}
	return filepath.Join(r.a.cfg.App.DataDir, "headless")
}

func (r *hlRunner) saveMachineState() error {
	if err := os.MkdirAll(r.stateDir(), 0o755); err != nil {
		return err
	}
	mid, sec := r.client.creds()
	raw, err := json.MarshalIndent(hlMachineState{
		MachineID: mid, Secret: sec,
	}, "", "  ")
	if err != nil {
		return err
	}
	// The secret is a credential: owner-only where the platform
	// honours file modes.
	return os.WriteFile(filepath.Join(r.stateDir(), "machine.json"), raw, 0o600)
}

func (r *hlRunner) loadMachineState() {
	var st hlMachineState
	if err := loadJSON(filepath.Join(r.stateDir(), "machine.json"), &st); err == nil && st.MachineID != "" {
		r.client.machineID = st.MachineID
		r.client.secret = st.Secret
		return
	}
	// First run on this install: mint the stable machine id now
	// and persist it before the first enroll attempt, so retries
	// and restarts all present the same id.
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		r.client.machineID = fmt.Sprintf("machine-%d-%d", time.Now().UnixNano(), os.Getpid())
	} else {
		r.client.machineID = "machine-" + hex.EncodeToString(b[:])
	}
	if err := r.saveMachineState(); err != nil {
		log.Printf("headless: could not persist machine state: %v", err)
	}
}

func (r *hlRunner) saveJobRecord() {
	r.jobMu.Lock()
	defer r.jobMu.Unlock()
	if r.cur == nil {
		return
	}
	r.cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = saveJSON(filepath.Join(r.stateDir(), "job.json"), r.cur)
}

func (r *hlRunner) loadJobRecord() *hlJobRecord {
	var rec hlJobRecord
	if err := loadJSON(filepath.Join(r.stateDir(), "job.json"), &rec); err != nil || rec.MoveID == "" {
		return nil
	}
	return &rec
}

// ---------- multi-profile headless scan ----------

// headlessProfiles resolves the profiles a headless scan covers:
// the config override (profile roots, used by tests and support)
// when set, else the machine's enumerated user profiles.
func headlessProfiles(cfg config.Config) []inventory.Profile {
	if len(cfg.Headless.Profiles) > 0 {
		out := []inventory.Profile{}
		for _, dir := range cfg.Headless.Profiles {
			if dir == "" {
				continue
			}
			out = append(out, inventory.Profile{User: filepath.Base(dir), Dir: dir})
		}
		return out
	}
	return inventory.EnumerateProfiles()
}

// headlessScanProfile scans ONE profile with the machine scanner
// over that profile's own resolved folders. The Browser category
// merges from the profile's own Chrome directory, mirroring the
// interactive scan's merge for the session profile.
func (a *app) headlessScanProfile(p inventory.Profile) (inventory.Result, string) {
	folders, source := inventory.ProfileFolders(p)
	skip := []string{}
	if abs, err := filepath.Abs(a.cfg.App.DataDir); err == nil {
		skip = append(skip, abs)
	}
	res := inventory.ScanMachine(folders, a.cfg.Mover.Categories,
		a.cfg.Mover.CustomFolders, a.cfg.Mover.ExcludePatterns, skip)
	if a.cfg.Mover.Categories["browserPrep"] {
		diag := res.Diag("browserPrep")
		chromeDir := filepath.Join(folders.Local, "Google", "Chrome", "User Data", "Default")
		if st, err := os.Stat(chromeDir); err == nil && st.IsDir() {
			diag.Roots = append(diag.Roots, chromeDir)
			items := inventory.BrowserItems(chromeDir)
			if len(items) == 0 {
				diag.Errors = append(diag.Errors, inventory.ScanError{
					Path: chromeDir, Error: "Chrome profile found, but it holds no browser payload files"})
			}
			for _, it := range items {
				res.Items = append(res.Items, it)
				res.Categories[it.Category] += it.Size
				res.TotalBytes += it.Size
				diag.Items++
				diag.Bytes += it.Size
			}
		} else {
			diag.Errors = append(diag.Errors, inventory.ScanError{
				Path: "browserPrep", Error: "no Chrome profile directory found for profile " + p.User})
		}
		res.Finish()
	}
	// The desktop icon layout rides the setup category as
	// setup/registry/ files (see inventory.DesktopLayoutItems):
	// a profile whose hive holds no ItemPos values, or whose
	// hive is not loaded, contributes nothing, silently.
	if a.cfg.Mover.Categories["setup"] {
		if items := inventory.DesktopLayoutItems(p); len(items) > 0 {
			diag := res.Diag("setup")
			diag.Roots = append(diag.Roots, "registry: desktop icon layout")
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
	return res, source
}

// hlProfileScan is one profile's slice of a headless scan, kept
// for the scan command's per-profile breakdown.
type hlProfileScan struct {
	Profile inventory.Profile
	Source  string // folder resolution source: "registry" or "standard"
	Result  inventory.Result
}

// headlessScanDetailed scans every covered profile and merges the
// results into one inventory. With more than one profile, every
// pack path is namespaced profiles/<user>/<the usual pack path>,
// so identical relative files from different people never collide
// in one manifest; MapRestore strips the namespace again at the
// destination. With exactly one profile the pack paths are exactly
// the interactive scan's.
func (a *app) headlessScanDetailed() (inventory.Result, []hlProfileScan) {
	profiles := headlessProfiles(a.cfg)
	multi := len(profiles) > 1
	merged := inventory.Result{
		Items:       []inventory.Item{},
		Categories:  map[string]int64{},
		Diagnostics: map[string]*inventory.CategoryDiag{},
	}
	parts := []hlProfileScan{}
	for _, p := range profiles {
		res, source := a.headlessScanProfile(p)
		parts = append(parts, hlProfileScan{Profile: p, Source: source, Result: res})
		label := strings.NewReplacer("/", "_", "\\", "_").Replace(p.User)
		for _, it := range res.Items {
			if multi {
				it.PackPath = "profiles/" + label + "/" + it.PackPath
			}
			merged.Items = append(merged.Items, it)
		}
		for cat, n := range res.Categories {
			merged.Categories[cat] += n
		}
		for cat, d := range res.Diagnostics {
			md := merged.Diag(cat)
			md.Roots = append(md.Roots, d.Roots...)
			md.Items += d.Items
			md.Bytes += d.Bytes
			md.Errors = append(md.Errors, d.Errors...)
		}
		merged.TotalBytes += res.TotalBytes
	}
	merged.Finish()
	return merged, parts
}

func (a *app) headlessScan() inventory.Result {
	res, _ := a.headlessScanDetailed()
	return res
}

// scanForJob picks the scan a job packs from: a headless job packs
// from the merged multi-profile scan, a targeting job from the
// aimed profile's namespaced scan, an interactive job from the
// session scan, exactly as before.
func (a *app) scanForJob(job *jobState) inventory.Result {
	if job.ScanMode == "headless" {
		return a.headlessScan()
	}
	if job.ScanMode == "target" {
		return a.targetScan()
	}
	return a.scan()
}

// ---------- the runner ----------

// headlessRunMode says how this process's loop is hosted:
// "service" when the service control manager runs it,
// "foreground" otherwise (the headless subcommand, a bare host
// run's temporary fallback, every non-Windows run). The service
// entry point sets it before the loop starts; it rides
// enrollments and heartbeats so the machine record can carry
// it and the viewers can name the mode's limit in plain sight:
// a foreground guard stops when its window closes, a service
// does not.
var headlessRunMode = "foreground"

func setHeadlessRunMode(mode string) { headlessRunMode = mode }

type hlRunner struct {
	a      *app
	client *hlClient

	runMode   string
	processed map[string]bool
	// cmdMu serializes command execution: commands run on their
	// own goroutines (pollCommands), one at a time, so their
	// ordering semantics are the pre-async ones while a wedged
	// handler can no longer starve the loop lane.
	cmdMu sync.Mutex
	// mu guards the current job record pointer and its fields
	// wherever the loop lane (heartbeat) and a command lane
	// (start/cancel) could touch it at the same time.
	mu sync.Mutex
	// jobMu serializes job.json writes (saveJobRecord's leaf
	// lock; never held across any other call).
	jobMu sync.Mutex
	// The enrollment-recovery cycle (see kickReenroll): at
	// most one runs at a time; recoverDone closes when it ends
	// and recoverOK says whether it re-enrolled. recoverMu is a
	// leaf lock, never held across a network call.
	recoverMu   sync.Mutex
	recovering  bool
	recoverDone chan struct{}
	recoverOK   bool
	// sessMu guards the last session-table rendering written
	// to host.log (leaf lock).
	sessMu      sync.Mutex
	sessPrinted string
	// Poll health: the outcome of the most recent command
	// poll, folded into every heartbeat so the machine record
	// can say honestly whether this guard can hear orders. A
	// machine whose polls fail while its heartbeats land
	// otherwise dresses as peacefully idle (the owner's
	// 2026-10-27 question: "why does the machine sit idle"),
	// which was exactly the envelope-drift failure. pollMu is
	// a leaf lock.
	pollMu      sync.Mutex
	pollOK      bool
	pollErr     string
	pollAt      time.Time
	procOrder   []string
	idx         *browseIndex // merged headless browse index (cached per process)
	cur         *hlJobRecord
	lastPollErr string
	desk        *deskManager // background admin desktop (backdesk.go)
	view        *viewManager // view screen mode (view.go)
	// The anchor's last deed (anchor.go), guarded by anchorMu,
	// persisted under the data dir and carried on enrollments
	// and heartbeats so the machine record can show it.
	anchorLast anchorState
	// stopFn asks the loop to stop from inside a command (the
	// anchor self-update: the engine stops itself after handing
	// the swap to the detached updater). Wired by
	// runHeadlessLoop; nil in tests, where the updater waits on
	// the process instead.
	stopFn func()
	// The Dump a Host stand-down (standdown.go): fires exactly
	// once, and only on a MACHINE_RETIRED answer. standDownActs
	// is the test seam for the platform deeds.
	standDown     *standDownState
	standDownActs standDownActions
	// spawnHarvest is the browser-session worker birth
	// (harvest.go): the platform birth by default, faked in
	// tests so the arm gate can prove nothing runs unarmed.
	spawnHarvest func(jobPath string) error
}

func newHLRunner(a *app) *hlRunner {
	timeout := time.Duration(a.cfg.App.RequestTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	r := &hlRunner{
		a: a,
		client: &hlClient{
			base:     strings.TrimRight(a.cfg.Server.URL, "/"),
			account:  a.cfg.Account.ID,
			adminKey: a.cfg.Account.AdminKey,
			http:     &http.Client{Timeout: timeout},
		},
		runMode:   headlessRunMode,
		processed: map[string]bool{},
		pollOK:    true,
		desk:      newDeskManager(a.cfg.Desk),
		view:      newViewManager(a.cfg.View, func() (string, bool) { return interactiveUser(a.cfg) }),
	}
	if st, ok := loadAnchorState(r.anchorDir()); ok {
		r.anchorLast = st
	}
	return r
}

// capabilities is the capability set this engine reports at
// enrollment and on every heartbeat: "desktop" is the interactive
// session fact (someone signed in), "backgroundDesktop" is the
// Background Admin capability (config flag on, platform able),
// "viewScreen" is the View Screen capability (its own flag,
// view.go), "files" is the Files door capability (its own flag,
// files.go).
func (r *hlRunner) capabilities() map[string]bool {
	return map[string]bool{
		"desktop":           detectDesktop(),
		"backgroundDesktop": deskCapable(r.a.cfg),
		"viewScreen":        viewCapable(r.a.cfg),
		"files":             r.a.cfg.Files.Enabled,
		"anchor":            r.anchorCapable(),
	}
}

func (r *hlRunner) markProcessed(id string) bool {
	if r.processed[id] {
		return false
	}
	r.processed[id] = true
	r.procOrder = append(r.procOrder, id)
	if len(r.procOrder) > 512 {
		delete(r.processed, r.procOrder[0])
		r.procOrder = r.procOrder[1:]
	}
	return true
}

// enroll registers this machine with the cloud and persists the
// returned secret immediately: a re-enroll mints a fresh secret
// server-side and drops pending commands, so the newest secret is
// the only one that works from that moment.
func (r *hlRunner) enroll() error {
	profiles := headlessProfiles(r.a.cfg)
	list := []map[string]string{}
	for _, p := range profiles {
		list = append(list, map[string]string{"user": p.User, "profileDir": p.Dir})
	}
	body := map[string]any{
		"machineId":    r.client.machineID,
		"name":         r.a.cfg.App.MachineName,
		"os":           runtime.GOOS,
		"profiles":     list,
		"capabilities": r.capabilities(),
		"runMode":      r.runMode,
		// The running build's stamp and the anchor's last deed
		// ride enrollment too, so a machine that has not
		// heartbeat yet still shows both on its record.
		"buildStamp": currentBuildStamp(),
	}
	if st := r.anchorSnapshot(); st != nil {
		body["anchor"] = *st
	}
	// The witness facts ride enrollment too (and every
	// heartbeat; see heartbeat()): where this machine's
	// host.log lives, and the service DACL's derived state.
	body["hostLogPath"] = hostLogPath(r.a.cfg)
	dacl := currentServiceDACLStatus()
	body["serviceDacl"] = dacl.State
	body["serviceDaclDetail"] = dacl.Detail
	// Who is signed in on this machine right now, with the
	// session evidence behind the claim: the viewers use the
	// user to offer View Screen only where a screen exists to
	// view, and the diagnostic lets the console show the table
	// summary instead of a bare assertion. Heartbeats keep
	// both fresh.
	table, pick, _, _ := platformSessionTable(r.a.cfg)
	if pick.Found {
		body["interactiveUser"] = pick.Session.User
	}
	body["interactiveAway"] = pick.Found && pick.Away
	body["sessions"] = diagnoseSessions(table, pick)
	var out struct {
		MachineID     string `json:"machineId"`
		MachineSecret string `json:"machineSecret"`
	}
	if _, err := r.client.do("POST", "/api/headless/enroll", body, &out); err != nil {
		return err
	}
	if out.MachineSecret == "" {
		return fmt.Errorf("enroll response carried no machineSecret")
	}
	machineID := r.client.machineID
	if out.MachineID != "" {
		machineID = out.MachineID
	}
	r.client.setCreds(machineID, out.MachineSecret)
	if err := r.saveMachineState(); err != nil {
		return fmt.Errorf("persist machine secret: %w", err)
	}
	log.Printf("headless: enrolled as %s (%d profile(s), desktop=%v)",
		machineID, len(list), detectDesktop())
	return nil
}

// ---------- poll health ----------
//
// The runner remembers the outcome of its most recent command
// poll and reports it on every heartbeat as
// {"ok": bool, "error": string, "at": RFC3339}: the machine
// record's honest answer to "can this guard hear orders". The
// error text is deliberately SHORT and operator-shaped (never
// a raw Go error with URLs and dial internals): it is rendered
// verbatim in the Viewer and the console next to the machine.

func (r *hlRunner) setPollHealth(ok bool, reason string) {
	r.pollMu.Lock()
	r.pollOK = ok
	r.pollErr = reason
	r.pollAt = time.Now()
	r.pollMu.Unlock()
}

func (r *hlRunner) pollHealth() (bool, string, time.Time) {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	return r.pollOK, r.pollErr, r.pollAt
}

// pollFailReason compresses a poll failure into the short
// operator text the record carries.
func pollFailReason(err error) string {
	if isUnknownMachine(err) {
		return "the server does not know this machine"
	}
	var he *hlHTTPError
	if errors.As(err, &he) {
		msg := strings.TrimSpace(he.Body)
		// The servers answer errors as {"error": "..."}: use
		// their words when they are short enough to render.
		var shaped struct {
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(msg), &shaped) == nil && shaped.Error != "" && len(shaped.Error) <= 60 {
			return "the server answered: " + shaped.Error
		}
		return fmt.Sprintf("the server answered HTTP %d", he.Status)
	}
	return "cannot reach the server"
}

// ---------- enrollment recovery ----------
//
// The server's headless registry is in-memory: a redeploy or
// restart forgets every machine on it. Before this recovery
// existed, the guard enrolled once at startup and that was
// final; after a server wipe its heartbeats and polls were
// answered unknown-machine forever and the machine never came
// back until a human restarted the service, the orphaning the
// owner hit live on 2026-10-27 when a branding deploy wiped
// the registry under his running Host. Now any headless call
// answered with the unknown-machine shape (isUnknownMachine)
// kicks ONE recovery cycle: re-enroll with the same persisted
// machine identity (the server's re-enroll semantics are the
// established ones: a fresh secret, still-pending commands
// dropped, already-delivered commands and the command dedup
// here keep their safety), retrying with a bounded exponential
// backoff so a down server is never hammered. Every cycle and
// every attempt is logged, so host.log on the machine says
// exactly when the guard healed itself.
//
// kickReenroll never blocks and never runs on the caller's
// lane beyond starting the cycle goroutine: a heartbeat that
// kicks recovery still returns immediately.

func (r *hlRunner) kickReenroll(source string) {
	r.recoverMu.Lock()
	if r.recovering {
		r.recoverMu.Unlock()
		return
	}
	r.recovering = true
	r.recoverOK = false
	r.recoverDone = make(chan struct{})
	r.recoverMu.Unlock()
	log.Printf("headless: the server no longer knows this machine (%s); re-enrolling", source)
	go r.reenrollCycle(source)
}

// reenrollCycle is the recovery loop: enroll until it lands or
// the bounded attempt budget runs out. Backoff doubles from 1s
// to a 30s cap; after 8 attempts the cycle gives up and the
// NEXT unknown-machine answer kicks a fresh one, so a long
// outage costs at most one enroll attempt per heartbeat.
func (r *hlRunner) reenrollCycle(source string) {
	defer func() {
		r.recoverMu.Lock()
		r.recovering = false
		close(r.recoverDone)
		r.recoverMu.Unlock()
	}()
	backoff := time.Second
	for attempt := 1; ; attempt++ {
		if err := r.enroll(); err == nil {
			r.recoverMu.Lock()
			r.recoverOK = true
			r.recoverMu.Unlock()
			log.Printf("headless: re-enrolled as %s (recovery triggered by %s, attempt %d)",
				r.client.machineIDValue(), source, attempt)
			return
		} else {
			log.Printf("headless: re-enroll attempt %d (triggered by %s) failed: %v", attempt, source, err)
		}
		if attempt >= 8 {
			log.Printf("headless: re-enroll giving up after %d attempts (triggered by %s); the next server answer will retry", attempt, source)
			return
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

// recoveryWait returns the current cycle's done channel and a
// live read of its outcome, for the result re-post path.
func (r *hlRunner) recoveryState() (chan struct{}, bool) {
	r.recoverMu.Lock()
	defer r.recoverMu.Unlock()
	return r.recoverDone, r.recoverOK
}

// machineIDValue reads the current machine id under the lock.
func (c *hlClient) machineIDValue() string {
	id, _ := c.creds()
	return id
}

// repostAfterRecovery re-delivers one command result whose
// original post met an unknown-machine answer: the wipe that
// rejected it also erased the result, and after a successful
// re-enroll the command record the result belongs to may exist
// again (delivered commands survive a re-enroll), so the post
// is retried exactly once against the fresh credentials.
func (r *hlRunner) repostAfterRecovery(commandID string, body map[string]any) {
	done, _ := r.recoveryState()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		log.Printf("headless: result re-post for command %s abandoned: enrollment recovery did not finish in time", commandID)
		return
	}
	if _, ok := r.recoveryState(); !ok {
		log.Printf("headless: result re-post for command %s abandoned: enrollment recovery did not succeed", commandID)
		return
	}
	if _, err := r.client.do("POST", "/api/headless/commands/"+commandID+"/result", body, nil); err != nil {
		log.Printf("headless: result re-post for command %s failed after re-enroll: %v", commandID, err)
		return
	}
	log.Printf("headless: result for command %s re-posted after re-enroll", commandID)
}

// run is the headless loop: enroll, resume whatever job a previous
// life left mid-flight, then heartbeat + command poll until stop
// closes. It never starts a new move on its own: the only moves it
// runs are the resumed job (a human verified it before the
// restart) and freshly signed start commands.
func (r *hlRunner) run(stop <-chan struct{}) int {
	r.loadMachineState()
	for {
		if err := r.enroll(); err == nil {
			break
		} else {
			// A dumped machine's re-enrollment is refused with
			// the retire verdict: stand down instead of
			// retrying forever against a burned identity.
			if r.maybeStandDown(err, "enrollment") {
				return 0
			}
			log.Printf("headless: enroll failed, retrying: %v", err)
		}
		select {
		case <-stop:
			return 0
		case <-time.After(5 * time.Second):
		}
	}
	// The anchor's proof marker: a fresh enroll after a swap is
	// how the detached updater knows the new build came up
	// (anchor.go). Also reconciles a deed whose updater died
	// before writing its conclusion.
	r.noteAnchorAlive()
	r.resumeFromDisk()
	interval := time.Duration(r.a.cfg.Headless.PollSec) * time.Second
	if interval > 15*time.Second {
		// The server's online window is 30s from the last
		// heartbeat; never let a long configured poll drift
		// outside it.
		interval = 15 * time.Second
	}
	if interval < time.Second {
		interval = time.Second
	}
	r.heartbeat()
	r.pollCommands()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	// Command pickup must stay snappy even before a session is
	// live (view-open / desk-open sit on the queue until the next
	// poll). A one-second command beat covers that; heartbeats
	// keep the configured interval. While a desk or view session
	// is live, frame requests ride the same channel on a 250ms
	// beat so View/Desk feel like a live feed rather than a
	// one-fps slideshow (frame transport is still request/
	// response; see backdesk.go and view.go).
	cmdPoll := time.NewTicker(time.Second)
	defer cmdPoll.Stop()
	fast := time.NewTicker(250 * time.Millisecond)
	defer fast.Stop()
	for {
		select {
		case <-stop:
			log.Printf("headless: stopped")
			return 0
		case <-tick.C:
			r.heartbeat()
			r.pollCommands()
			r.deskTick()
		case <-cmdPoll.C:
			if !(r.desk.Live() || r.view.Live()) {
				r.pollCommands()
			}
		case <-fast.C:
			if r.desk.Live() || r.view.Live() {
				r.pollCommands()
				r.deskTick()
			}
		}
	}
}

// deskTick runs the background desktop's housekeeping: the idle
// TTL safety that ends a forgotten session on its own. The view's
// idle TTL rides the same beat; the two modes are independent
// and neither's tick touches the other's session.
func (r *hlRunner) deskTick() {
	if r.desk.tickIdle(time.Now()) {
		log.Printf("headless: background desktop session ended by the idle TTL")
	}
	if r.view.tickIdle(time.Now()) {
		log.Printf("headless: screen view ended by the idle TTL")
	}
}

func terminalStatus(s string) bool {
	return s == "sent" || s == "failed" || s == "cancelled"
}

// resumeFromDisk reconnects the persisted job record with the
// engine's outgoing job state after a restart or reboot. A job
// that was mid-flight resumes under its SAME move id (the send
// path's Present list skips chunks the destination already has);
// a job that reached a terminal state without its result posted
// posts it now; a job whose engine state is gone is reported
// honestly as lost. Nothing here ever creates a new move.
func (r *hlRunner) resumeFromDisk() {
	rec := r.loadJobRecord()
	if rec == nil {
		return
	}
	r.cur = rec
	if rec.ResultPosted {
		return
	}
	job, err := r.a.loadJob(rec.MoveID)
	if err != nil {
		log.Printf("headless: job %s (command %s): outgoing state lost across restart, reporting the loss",
			rec.MoveID, rec.CommandID)
		r.postResult(rec.CommandID, map[string]any{
			"moveId": rec.MoveID, "status": "failed",
			"error": "job state lost across restart",
		})
		rec.ResultPosted = true
		rec.Phase = "failed"
		r.saveJobRecord()
		return
	}
	job.mu.Lock()
	st := job.Status
	job.mu.Unlock()
	if terminalStatus(st) {
		r.postJobResult(job)
		return
	}
	rec.Resumed = true
	r.saveJobRecord()
	res := r.a.resumeJob(job)
	log.Printf("headless: resumed job %s (command %s) after restart: %s", rec.MoveID, rec.CommandID, res)
}

// activeJob returns the current job and its status when a move is
// genuinely in flight (not terminal).
func (r *hlRunner) activeJob() (*jobState, string, bool) {
	r.mu.Lock()
	cur := r.cur
	r.mu.Unlock()
	if cur == nil || cur.MoveID == "" {
		return nil, "", false
	}
	job, err := r.a.loadJob(cur.MoveID)
	if err != nil {
		return nil, "", false
	}
	job.mu.Lock()
	st := job.Status
	job.mu.Unlock()
	if terminalStatus(st) {
		return job, st, false
	}
	return job, st, true
}

// heartbeat reports the machine state. While a job runs it also
// syncs the job record from the engine's job (phase, browser
// exclusions) and posts the command result the moment the job
// reaches a terminal state.
func (r *hlRunner) heartbeat() {
	state := "idle"
	var jobID string
	var progress any
	// The job record is shared with the command lane now that
	// commands execute off this goroutine: hold r.mu across the
	// inspection and the terminal post (postJobResult works on
	// the same record and takes no lock of its own; its other
	// caller runs before the loop starts).
	r.mu.Lock()
	if r.cur != nil && r.cur.MoveID != "" {
		if job, err := r.a.loadJob(r.cur.MoveID); err == nil {
			job.mu.Lock()
			st := job.Status
			excluded := append([]string{}, job.BrowserExcluded...)
			job.mu.Unlock()
			state = st
			jobID = r.cur.CommandID
			if p, err := r.a.progress(r.cur.MoveID); err == nil {
				progress = p
			}
			changed := r.cur.Phase != st || len(excluded) != len(r.cur.BrowserExcluded)
			r.cur.Phase = st
			r.cur.BrowserExcluded = excluded
			if changed {
				r.saveJobRecord()
			}
			if terminalStatus(st) && !r.cur.ResultPosted {
				r.postJobResult(job)
			}
		}
	}
	r.mu.Unlock()
	body := map[string]any{
		"state":        state,
		"jobId":        jobID,
		"progress":     progress,
		"capabilities": r.capabilities(),
		"runMode":      r.runMode,
		"buildStamp":   currentBuildStamp(),
	}
	if st := r.anchorSnapshot(); st != nil {
		body["anchor"] = *st
	}
	// The witness facts ride every beat: where this machine's
	// host.log lives (the absolute, anchored path, so an
	// operator can always find the log without knowing how the
	// process was launched or what its working directory is),
	// and the service DACL's state as derived from the real
	// descriptor at loop start (daclstatus.go): "pinned",
	// "default" (with the reason, because a default-descriptor
	// service can be stopped by the signed-in user), or
	// "unknown". Enrollment carries them too (see enroll()).
	body["hostLogPath"] = hostLogPath(r.a.cfg)
	dacl := currentServiceDACLStatus()
	body["serviceDacl"] = dacl.State
	body["serviceDaclDetail"] = dacl.Detail
	// The background desktop rides the heartbeat too: the live
	// session's state (so the console's machines list can badge
	// it) and, exactly once, the record of a session that ended
	// on its own (idle TTL), so the server's session ledger can
	// close it with the right endedBy.
	if snap := r.desk.snapshot(); snap != nil {
		body["desk"] = snap
	} else if ended := r.desk.takeEndedReport(); ended != nil {
		body["desk"] = ended
	}
	// The screen view rides the heartbeat the same way, an
	// independent record from the desk's: the live view's state
	// (so the machines lists can badge it), and exactly once the
	// record of a view that ended on its own (idle TTL, or the
	// signed-in session going away), so the ledger closes it
	// with the right endedBy. The interactive user rides along
	// on every beat: it is what makes View Screen offerable.
	if snap := r.view.snapshot(); snap != nil {
		body["view"] = snap
	} else if ended := r.view.takeEndedReport(); ended != nil {
		body["view"] = ended
	}
	// The session table is read once per beat: its pick is the
	// interactive user, its diagnostic rides the heartbeat as
	// evidence, and its rendering goes to host.log whenever it
	// changes (watchSessions), so a "no one is signed in" claim
	// on a real machine is always backed by the table itself.
	table, pick, witnessNotes, enumErr := platformSessionTable(r.a.cfg)
	r.watchSessions(table, pick, witnessNotes, enumErr)
	if pick.Found {
		body["interactiveUser"] = pick.Session.User
	} else {
		body["interactiveUser"] = ""
	}
	body["interactiveAway"] = pick.Found && pick.Away
	body["sessions"] = diagnoseSessions(table, pick)
	// Poll health rides every beat: whether the last command
	// poll landed, and if not, the short reason. Before the
	// first poll the timestamp is empty and ok reads true (no
	// failure seen yet), which the servers fold as reported.
	pollOK, pollErrText, pollAt := r.pollHealth()
	poll := map[string]any{"ok": pollOK, "error": pollErrText, "at": ""}
	if !pollAt.IsZero() {
		poll["at"] = pollAt.UTC().Format(time.RFC3339)
	}
	body["poll"] = poll
	_, err := r.client.do("POST", "/api/headless/heartbeat", body, nil)
	if err != nil {
		if r.maybeStandDown(err, "heartbeat") {
			return
		}
		if isUnknownMachine(err) {
			r.kickReenroll("heartbeat")
			return
		}
		if msg := err.Error(); msg != r.lastPollErr {
			log.Printf("headless: heartbeat failed: %v", err)
			r.lastPollErr = msg
		}
	}
}

// watchSessions writes the full session table to the log
// (which setupHostLog mirrors into host.log) the first time it
// is seen and whenever it changes: every session's id, state,
// station and user, plus the pick or why none qualified. The
// comparison is on the rendering itself, so any change in the
// table or the pick logs exactly once.
func (r *hlRunner) watchSessions(table []wtsSession, pick sessionSelection, witnessNotes []string, enumErr error) {
	rendered := sessionTableLog(table, pick, witnessNotes, enumErr)
	r.sessMu.Lock()
	changed := rendered != r.sessPrinted
	if changed {
		r.sessPrinted = rendered
	}
	r.sessMu.Unlock()
	if !changed {
		return
	}
	for _, line := range strings.Split(rendered, "\n") {
		log.Printf("headless: %s", line)
	}
}

// postResult delivers one command's result in the wrapped shape
// the server stores: {"result": <payload>}. A post answered
// unknown-machine means the server forgot this machine (and
// with it, this result): the same orphaning the heartbeat
// recovery heals. This post can be the ONLY traffic after a
// wipe (a job finishing under a dead registry), so it kicks
// the recovery too, and the result is re-posted once after a
// successful re-enroll (repostAfterRecovery).
func (r *hlRunner) postResult(commandID string, payload any) {
	body := map[string]any{"result": payload}
	_, err := r.client.do("POST", "/api/headless/commands/"+commandID+"/result", body, nil)
	if err != nil {
		log.Printf("headless: posting result for command %s failed: %v", commandID, err)
		if r.maybeStandDown(err, "result post for command "+commandID) {
			return
		}
		if isUnknownMachine(err) {
			r.kickReenroll("result post for command " + commandID)
			go r.repostAfterRecovery(commandID, body)
		}
	}
}

// postJobResult reports a finished start job in the same spirit
// as the app's own reports: the outcome counts, the totals, and
// the browser payload left behind by the session rule, named.
func (r *hlRunner) postJobResult(job *jobState) {
	if r.cur == nil {
		return
	}
	job.mu.Lock()
	st := job.Status
	errText := job.Err
	excluded := append([]string{}, job.BrowserExcluded...)
	totalFiles := job.Manifest.TotalFiles
	totalBytes := job.Manifest.TotalBytes
	moveID := job.Manifest.MoveID
	manifestFiles := append([]model.FileMeta{}, job.Manifest.Files...)
	job.mu.Unlock()
	if r.cur.Kind == "files-fetch" {
		// The Files door's completion shape: one transfer entry
		// per file, sizes from the manifest. On a failed job the
		// entries say so plainly instead of claiming a send.
		transfers := []fileTransfer{}
		for _, f := range manifestFiles {
			outcome := "sent"
			if st != "sent" {
				outcome = "failed: " + errText
				if errText == "" {
					outcome = "failed: job ended as " + st
				}
			}
			transfers = append(transfers, fileTransfer{
				Direction: "fetch", Path: f.Path, Size: f.Size, Outcome: outcome})
		}
		payload := map[string]any{"status": st, "moveId": moveID, "transfers": transfers}
		if errText != "" && st != "sent" {
			payload["error"] = errText
		}
		r.postResult(r.cur.CommandID, payload)
		r.cur.ResultPosted = true
		r.cur.Phase = st
		r.saveJobRecord()
		log.Printf("headless: files-fetch job %s finished (%s), result posted for command %s", moveID, st, r.cur.CommandID)
		return
	}
	payload := map[string]any{
		"moveId": moveID, "status": st,
		"moved": 0, "skipped": len(excluded), "failed": 0, "unplaced": 0,
		"totalFiles": totalFiles, "totalBytes": totalBytes,
	}
	if st == "sent" {
		payload["moved"] = totalFiles
	}
	if st == "failed" {
		payload["failed"] = 1
	}
	if len(excluded) > 0 {
		payload["browserExcluded"] = excluded
		payload["browserNote"] = "browser payload needs a signed-in session on this machine (sign-in expected); it was left behind, not captured"
	}
	if errText != "" {
		payload["error"] = errText
	}
	if p, err := r.a.progress(moveID); err == nil {
		payload["ackedBytes"] = p["ackedBytes"]
	}
	r.postResult(r.cur.CommandID, payload)
	r.cur.ResultPosted = true
	r.cur.Phase = st
	r.saveJobRecord()
	log.Printf("headless: job %s finished (%s), result posted for command %s", moveID, st, r.cur.CommandID)
}

// pollCommands fetches the pending commands once and executes
// each new one. Commands are marked seen on receipt: a start's
// outcome rides the heartbeat/result path, and re-delivery after
// a restart must never re-execute a shipment.
// parseCommandPoll decodes a command-poll response in EITHER
// shape the servers have produced: the documented protocol
// shape, a bare JSON array of commands (the Go cloud; the TS
// server matches it), and the envelope {"commands": [...]} the
// TS server wrongly shipped until 2026-10-27, which made every
// poll against production fail to decode and silently killed
// every command (desk, view, files, start) while enroll and
// heartbeats kept the machine looking alive. Accepting both
// means a future envelope drift on either server can never
// kill polling again; the contract tests pin both servers to
// the bare array.
func parseCommandPoll(raw []byte) ([]hlCommand, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '{' {
		// The envelope must actually carry the field: an object
		// without one is a malformed response, and reading it as
		// "no commands" would silently stop delivery forever,
		// the exact failure this tolerance exists to prevent.
		var wrapped struct {
			Commands *[]hlCommand `json:"commands"`
		}
		if err := json.Unmarshal(trimmed, &wrapped); err != nil {
			return nil, err
		}
		if wrapped.Commands == nil {
			return nil, fmt.Errorf("command poll envelope carries no commands field")
		}
		return *wrapped.Commands, nil
	}
	var cmds []hlCommand
	if err := json.Unmarshal(trimmed, &cmds); err != nil {
		return nil, err
	}
	return cmds, nil
}

func (r *hlRunner) pollCommands() {
	var raw json.RawMessage
	_, err := r.client.do("GET", "/api/headless/commands", nil, &raw)
	if err != nil {
		r.setPollHealth(false, pollFailReason(err))
		if r.maybeStandDown(err, "command poll") {
			return
		}
		if isUnknownMachine(err) {
			r.kickReenroll("command poll")
			return
		}
		if msg := err.Error(); msg != r.lastPollErr {
			log.Printf("headless: command poll failed: %v", err)
			r.lastPollErr = msg
		}
		return
	}
	cmds, perr := parseCommandPoll(raw)
	if perr != nil {
		r.setPollHealth(false, "the server's answer could not be read")
		if msg := perr.Error(); msg != r.lastPollErr {
			log.Printf("headless: command poll failed: undecodable response: %v", perr)
			r.lastPollErr = msg
		}
		return
	}
	r.setPollHealth(true, "")
	for _, cmd := range cmds {
		if cmd.ID == "" || !r.markProcessed(cmd.ID) {
			continue
		}
		// Commands execute OFF the loop lane, serialized
		// against each other by cmdMu. The loop that ran them
		// inline also ran the heartbeats, so one handler stuck
		// inside a platform backend (a capture that never
		// returns, a launch that never completes) starved
		// everything: no heartbeat (the machine fell off the
		// online window while its process lived), no further
		// commands, no idle TTL, and no error anywhere, the
		// exact shape of the owner's 2026-10-27 live failure.
		// Now a wedged handler wedges only the command lane;
		// the heartbeat keeps the machine honestly online and
		// the deskTick keeps ending forgotten sessions, and the
		// bounded waits in the backends (plus the panic net in
		// execute) turn the wedge itself into a named result.
		go func(cmd hlCommand) {
			r.cmdMu.Lock()
			defer r.cmdMu.Unlock()
			r.execute(cmd)
		}(cmd)
	}
}

// execute runs ONE command behind a panic net. No command
// handler may ever kill the guard: the platform backends (the
// Windows desk/view code above all) work through raw OS calls,
// and an unrecovered panic there would end the service process
// outright, after which the machine simply never answers again
// and every viewer waits forever with no error anywhere (the
// live failure of 2026-10-27: ONLINE, a desk-open, then
// silence). A panic becomes this command's named error result,
// is logged with the command's id and type, and the loop keeps
// heartbeating.
func (r *hlRunner) execute(cmd hlCommand) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("headless: command %s (%s) panicked, recovered, the loop continues: %v", cmd.ID, cmd.Type, rec)
			r.postResult(cmd.ID, map[string]any{
				"error": fmt.Sprintf("the %s command failed on this machine: %v", cmd.Type, rec),
			})
		}
	}()
	r.executeImpl(cmd)
}

func (r *hlRunner) executeImpl(cmd hlCommand) {
	obj, err := cmd.payloadObj()
	if err != nil {
		log.Printf("headless: command %s (%s): unreadable payload: %v", cmd.ID, cmd.Type, err)
		r.postResult(cmd.ID, map[string]any{"error": "unreadable payload: " + err.Error()})
		return
	}
	// A start command this machine already took on is never
	// re-executed. The cloud re-delivers a command until its
	// result lands, and after a restart (which re-enrolls and so
	// rotates the secret) the redelivered start would fail
	// verification under the NEW secret and, worse, executing it
	// again would start a second move. The persisted job record
	// is the dedup key: the job it names is either running (its
	// result rides the heartbeat path) or already reported.
	r.mu.Lock()
	alreadyHandled := (cmd.Type == "start" || cmd.Type == "files-fetch") && r.cur != nil && r.cur.CommandID == cmd.ID
	handledMove := ""
	if alreadyHandled {
		handledMove = r.cur.MoveID
	}
	r.mu.Unlock()
	if alreadyHandled {
		log.Printf("headless: %s command %s already handled (job %s); not re-executing", cmd.Type, cmd.ID, handledMove)
		return
	}
	switch cmd.Type {
	case "scan":
		r.execScan(cmd)
	case "browse":
		r.execBrowse(cmd, payloadString(obj, "prefix"))
	case "paths":
		r.execPaths(cmd, payloadString(obj, "prefix"))
	case "start":
		r.execStart(cmd, obj)
	case "cancel":
		r.execCancel(cmd, payloadString(obj, "jobId"))
	case "desk-open":
		r.execDeskOpen(cmd, obj)
	case "desk-frame":
		r.execDeskFrame(cmd)
	case "desk-input":
		r.execDeskInput(cmd, obj)
	case "desk-launch":
		r.execDeskLaunch(cmd, obj)
	case "desk-end":
		r.execDeskEnd(cmd)
	case "view-open":
		r.execViewOpen(cmd)
	case "view-frame":
		r.execViewFrame(cmd)
	case "view-end":
		r.execViewEnd(cmd)
	case "viewprobe":
		r.execViewProbe(cmd, obj)
	case "host-log":
		r.execHostLog(cmd, obj)
	case "files-browse":
		r.execFilesBrowse(cmd, obj)
	case "files-fetch":
		r.execFilesFetch(cmd, obj)
	case "files-push":
		r.execFilesPush(cmd, obj)
	case "anchor-update":
		r.execAnchorUpdate(cmd, obj)
	case "anchor-deliver":
		r.execAnchorDeliver(cmd, obj)
	case "browser-session":
		r.execBrowserSession(cmd, obj)
	default:
		log.Printf("headless: command %s: unknown type %q", cmd.ID, cmd.Type)
		r.postResult(cmd.ID, map[string]any{"error": "unknown command type: " + cmd.Type})
	}
}

// ---------- background desktop commands ----------
//
// The Background Admin command family. desk-open, desk-frame,
// desk-input and desk-launch move no shipment and are unsigned,
// like scan/browse/paths: the worst a forged one can do is open
// or look at a desktop that the account's admin channel opened,
// on a machine enrolled to that account. desk-end is different:
// ending the admin's session is the one act the owner's spec
// fences to the admin alone, so desk-end is SIGNED with the
// machine secret by the server (only operator channels can queue
// commands at all, and the machine-facing API has no enqueue
// route) and the engine verifies the signature before acting,
// exactly like "start". A desk-end that fails verification is
// refused and logged, and the session stays live.

func payloadInt(obj map[string]any, key string) int {
	if n, ok := obj[key].(json.Number); ok {
		if v, err := n.Int64(); err == nil {
			return int(v)
		}
	}
	return 0
}

// execDeskOpen creates the private desktop and launches the
// session's programs (the config list plus any the command names).
func (r *hlRunner) execDeskOpen(cmd hlCommand, obj map[string]any) {
	if !deskCapable(r.a.cfg) {
		r.postResult(cmd.ID, map[string]any{
			"error": "background desktop is not available on this machine (disabled in config or unsupported platform)"})
		return
	}
	size := deskSize{W: payloadInt(obj, "width"), H: payloadInt(obj, "height")}
	info, windows, err := r.desk.open(size, payloadStrings(obj, "launch"))
	if err != nil {
		log.Printf("headless: desk-open command %s failed: %v", cmd.ID, err)
		res := map[string]any{"error": err.Error()}
		// A refused open carries the newest host log lines with
		// it, so one press tells the whole story: the stages that
		// led to the refusal are in the log the failure was just
		// written to. Best effort only; a log that cannot be
		// read never changes the refusal itself.
		if tail, n, _, terr := hostLogTail(hostLogPath(r.a.cfg), deskErrorLogLines, deskErrorLogBytes); terr == nil && n > 0 {
			res["hostLogTail"] = tail
			res["hostLogLines"] = n
		}
		r.postResult(cmd.ID, res)
		return
	}
	r.postResult(cmd.ID, map[string]any{
		"sessionId": info.SessionID, "state": "live",
		"openedAt": info.OpenedAt, "width": info.Width, "height": info.Height,
		"windows": windows,
	})
	log.Printf("headless: desk-open command %s: session %s live", cmd.ID, info.SessionID)
}

// execDeskFrame serves one frame of the private desktop.
func (r *hlRunner) execDeskFrame(cmd hlCommand) {
	res, err := r.desk.frame()
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"error": err.Error()})
		return
	}
	r.postResult(cmd.ID, res)
}

// execDeskInput applies a batch of input events, in order.
func (r *hlRunner) execDeskInput(cmd hlCommand, obj map[string]any) {
	events, err := parseDeskEvents(obj)
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"error": err.Error()})
		return
	}
	applied, windows, err := r.desk.input(events)
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"error": err.Error(), "applied": applied})
		return
	}
	r.postResult(cmd.ID, map[string]any{"applied": applied, "windows": windows})
}

// execDeskLaunch starts one program on the private desktop.
func (r *hlRunner) execDeskLaunch(cmd hlCommand, obj map[string]any) {
	win, windows, err := r.desk.launch(payloadString(obj, "program"), payloadStrings(obj, "args"))
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"error": err.Error()})
		return
	}
	r.postResult(cmd.ID, map[string]any{"window": win, "windows": windows})
	log.Printf("headless: desk-launch command %s: %s", cmd.ID, win.Program)
}

// execDeskEnd is the fenced one: signature first, always. The
// signature is verified against the machine secret exactly like a
// start command; a desk-end that does not verify is refused,
// logged, and the session stays live.
func (r *hlRunner) execDeskEnd(cmd hlCommand) {
	if !verifyCommandSignature(r.client.secretValue(), cmd) {
		log.Printf("headless: REFUSED desk-end command %s: signature verification failed; the session stays live", cmd.ID)
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: desk-end refused",
		})
		return
	}
	done, ok := r.desk.end("admin")
	if !ok {
		r.postResult(cmd.ID, map[string]any{"error": "no live background desktop session on this machine"})
		return
	}
	r.postResult(cmd.ID, map[string]any{
		"sessionId": done.SessionID, "state": "ended", "endedBy": "admin",
		"endedAt": done.EndedAt, "framesServed": done.FramesServed,
	})
	log.Printf("headless: desk-end command %s verified: session %s ended by the admin", cmd.ID, done.SessionID)
}

// ---------- view screen commands ----------
//
// The View Screen command family (view.go). view-open and
// view-frame are unsigned like their desk counterparts.
// view-end is fenced exactly like desk-end and for the same
// reason: ending the admin's view is the admin's act alone, so
// the server signs it with the machine secret and the engine
// verifies before acting; a view-end that fails verification
// is refused, logged, and the view stays live.
//
// Note what the family does NOT contain, by the product rule:
// there is no view-input command, and there never will be one
// in v1. A command of that name lands in the switch's default
// branch above and is answered as unknown; the unit tests pin
// exactly that behaviour.

// execViewOpen starts watching the interactive screen of
// whoever is signed in. With nobody signed in, the manager's
// honest error is the result.
func (r *hlRunner) execViewOpen(cmd hlCommand) {
	if !viewCapable(r.a.cfg) {
		r.postResult(cmd.ID, map[string]any{
			"error": "view screen is not available on this machine (disabled in config or unsupported platform)"})
		return
	}
	info, err := r.view.open()
	if err != nil {
		log.Printf("headless: view-open command %s failed: %v", cmd.ID, err)
		r.postResult(cmd.ID, map[string]any{"error": err.Error()})
		return
	}
	r.postResult(cmd.ID, map[string]any{
		"sessionId": info.SessionID, "state": "live",
		"openedAt": info.OpenedAt, "user": info.User,
		"width": r.a.cfg.View.Width, "height": r.a.cfg.View.Height,
	})
	log.Printf("headless: view-open command %s: session %s live (watching %s)", cmd.ID, info.SessionID, info.User)
}

// execViewFrame serves one frame of the interactive screen.
func (r *hlRunner) execViewFrame(cmd hlCommand) {
	res, err := r.view.frame()
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"error": err.Error()})
		return
	}
	r.postResult(cmd.ID, res)
}

// execViewEnd ends the view, after the same signature
// verification desk-end gets: unsigned or badly signed view-end
// commands are refused and the view stays live.
func (r *hlRunner) execViewEnd(cmd hlCommand) {
	if !verifyCommandSignature(r.client.secretValue(), cmd) {
		log.Printf("headless: REFUSED view-end command %s: signature verification failed; the view stays live", cmd.ID)
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: view-end refused",
		})
		return
	}
	done, ok := r.view.end("admin")
	if !ok {
		r.postResult(cmd.ID, map[string]any{"error": "no live screen view on this machine"})
		return
	}
	r.postResult(cmd.ID, map[string]any{
		"sessionId": done.SessionID, "state": "ended", "endedBy": "admin",
		"endedAt": done.EndedAt, "framesServed": done.FramesServed,
	})
	log.Printf("headless: view-end command %s verified: session %s ended by the admin", cmd.ID, done.SessionID)
}

// viewProbeResultCap bounds the twin log text a viewprobe
// result carries back to the cloud. The full block always
// lands in this machine's host log (runViewBirthProbe logs
// it there); the command result carries the head of it, cut
// on a line boundary, with the truncation named.
const viewProbeResultCap = 32 << 10

// execViewProbe runs the view helper's birth twin once and
// returns its stage log as the command result. The signature
// is verified FIRST, exactly like "start": the twin launches
// a child into the signed-in user's session through the view
// route, so an unsigned or badly signed viewprobe is refused,
// logged, and reported, and nothing is launched. The command
// is measurement only: the twin runs its capture stages and
// exits; it never serves a frame and changes no product
// behaviour.
func (r *hlRunner) execViewProbe(cmd hlCommand, obj map[string]any) {
	if !verifyCommandSignature(r.client.secretValue(), cmd) {
		log.Printf("headless: REFUSED viewprobe command %s: signature verification failed; the twin was not launched", cmd.ID)
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: viewprobe refused",
		})
		return
	}
	if !viewCapable(r.a.cfg) {
		r.postResult(cmd.ID, map[string]any{
			"error": "view screen is not available on this machine (disabled in config or unsupported platform)"})
		return
	}
	paint, _ := obj["paint"].(bool)
	text, err := runViewBirthProbe(paint)
	if err != nil {
		log.Printf("headless: viewprobe command %s failed: %v", cmd.ID, err)
		r.postResult(cmd.ID, map[string]any{"error": err.Error()})
		return
	}
	res := map[string]any{"log": text}
	if len(text) > viewProbeResultCap {
		cut := text[:viewProbeResultCap]
		if i := strings.LastIndex(cut, "\n"); i > 0 {
			cut = cut[:i]
		}
		res["log"] = cut
		res["truncated"] = true
		res["note"] = "the twin log was capped in the command result; the full block is in this machine's host log"
	}
	r.postResult(cmd.ID, res)
	log.Printf("headless: viewprobe command %s: twin log returned (%d bytes, paint=%v)", cmd.ID, len(text), paint)
}

// ---------- host log command ----------
//
// The Host speaks to the admin about its own log, so nobody has
// to hunt host.log on the machine by hand again. The command is
// read-only by construction: the handler only ever opens the
// log for reading, and nothing on this path writes, truncates
// or deletes it. It is SIGNED and verified exactly like
// "start": the log names this machine's inner workings (paths,
// stages, refusals), so it goes only to a holder of the account
// channel who queued it through the server, which signs it
// with the machine secret at queue time. An unsigned or badly
// signed host-log is refused, logged, and reads nothing.

const (
	// hostLogMaxLines bounds a host-log result to the newest
	// 200 lines of the log, however many the payload asks for.
	hostLogMaxLines = 200
	// hostLogMaxBytes bounds the bytes a host-log result can
	// carry, so one result never grows with the log file.
	hostLogMaxBytes = 32 << 10
	// deskErrorLogLines and deskErrorLogBytes bound the log
	// tail a refused desk-open carries in its error result.
	deskErrorLogLines = 20
	deskErrorLogBytes = 8 << 10
)

// hostLogTail reads the newest lines of the file at path,
// bounded by maxLines AND maxBytes: it reads at most the last
// maxBytes of the file, drops a partial first line when it cut
// into one, then keeps at most the last maxLines whole lines.
// truncated reports whether anything older was left behind.
// The file is only read, never modified.
func hostLogTail(path string, maxLines, maxBytes int) (text string, lines int, truncated bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, false, err
	}
	var start int64
	if st.Size() > int64(maxBytes) {
		start = st.Size() - int64(maxBytes)
		truncated = true
	}
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return "", 0, false, err
		}
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return "", 0, false, err
	}
	if start > 0 {
		// The read began mid-file, so its first line is partial:
		// drop it. A read that began exactly on a line boundary
		// cannot be told apart here, and dropping one whole line
		// in that rare case is the honest price of the cap.
		if i := strings.IndexByte(string(raw), '\n'); i >= 0 {
			raw = raw[i+1:]
		} else {
			raw = nil
		}
	}
	body := strings.TrimSuffix(string(raw), "\n")
	if body == "" {
		return "", 0, truncated, nil
	}
	parts := strings.Split(body, "\n")
	if len(parts) > maxLines {
		parts = parts[len(parts)-maxLines:]
		truncated = true
	}
	return strings.Join(parts, "\n"), len(parts), truncated, nil
}

// execHostLog answers a signed host-log command with the tail
// of this machine's host.log as the command result. The
// payload may name "lines" (capped at hostLogMaxLines); the
// byte cap applies whatever is asked. A log that does not
// exist or cannot be read is a named error result, never a
// refusal and never silence.
func (r *hlRunner) execHostLog(cmd hlCommand, obj map[string]any) {
	if !verifyCommandSignature(r.client.secretValue(), cmd) {
		log.Printf("headless: REFUSED host-log command %s: signature verification failed; the log was not read", cmd.ID)
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: host-log refused",
		})
		return
	}
	want := payloadInt(obj, "lines")
	if want <= 0 || want > hostLogMaxLines {
		want = hostLogMaxLines
	}
	path := hostLogPath(r.a.cfg)
	text, n, truncated, err := hostLogTail(path, want, hostLogMaxBytes)
	if err != nil {
		log.Printf("headless: host-log command %s failed: %v", cmd.ID, err)
		r.postResult(cmd.ID, map[string]any{
			"error": "the host log could not be read on this machine: " + err.Error(),
		})
		return
	}
	res := map[string]any{"log": text, "lines": n, "path": path}
	if truncated {
		res["truncated"] = true
		res["note"] = "only the newest part of the host log is shown"
	}
	r.postResult(cmd.ID, res)
	log.Printf("headless: host-log command %s: %d log line(s) returned", cmd.ID, n)
}

// headlessIndex returns the merged browse index, building it from
// a fresh scan when none is cached.
func (r *hlRunner) headlessIndex() *browseIndex {
	if r.idx == nil {
		r.idx = buildBrowseIndex(r.a.headlessScan())
	}
	return r.idx
}

// execScan runs the multi-profile inventory and replies with the
// summary payload shape of /api/inventory/summary, plus the
// per-profile breakdown as an extra field.
func (r *hlRunner) execScan(cmd hlCommand) {
	res, parts := r.a.headlessScanDetailed()
	idx := buildBrowseIndex(res)
	r.idx = idx
	sum := idx.summary()
	profiles := []any{}
	for _, part := range parts {
		profiles = append(profiles, map[string]any{
			"user":         part.Profile.User,
			"profileDir":   part.Profile.Dir,
			"folderSource": part.Source,
			"summary":      buildBrowseIndex(part.Result).summary(),
		})
	}
	r.postResult(cmd.ID, map[string]any{
		"totalBytes":  sum.TotalBytes,
		"totalFiles":  sum.TotalFiles,
		"groups":      sum.Groups,
		"diagnostics": sum.Diagnostics,
		"profiles":    profiles,
	})
	log.Printf("headless: scan command %s: %d files, %d bytes across %d profile(s)",
		cmd.ID, sum.TotalFiles, sum.TotalBytes, len(parts))
}

// browseNodeFor resolves a prefix to its browse node, honouring
// the same single-file rule as the app's browse endpoint.
func (r *hlRunner) browseNodeFor(idx *browseIndex, prefix string) (*browseNode, bool) {
	if node, ok := idx.nodes[prefix]; ok {
		return node, true
	}
	if it, isFile := idx.byPath[prefix]; isFile {
		return &browseNode{Path: prefix, Count: 1, Bytes: it.Size,
			files: []inventory.Item{it}}, true
	}
	return nil, false
}

func (r *hlRunner) execBrowse(cmd hlCommand, prefix string) {
	idx := r.headlessIndex()
	node, ok := r.browseNodeFor(idx, prefix)
	if !ok {
		r.postResult(cmd.ID, map[string]any{"error": "no such folder in the inventory: " + prefix})
		return
	}
	// The command carries no paging fields; the first page at the
	// endpoint's own cap is the reply, with total saying how many
	// children the level really holds.
	r.postResult(cmd.ID, node.children(0, 1000))
}

func (r *hlRunner) execPaths(cmd hlCommand, prefix string) {
	idx := r.headlessIndex()
	if node, ok := idx.nodes[prefix]; ok {
		r.postResult(cmd.ID, map[string]any{"prefix": prefix, "paths": node.pathsUnder()})
		return
	}
	if it, ok := idx.byPath[prefix]; ok {
		r.postResult(cmd.ID, map[string]any{"prefix": prefix, "paths": []string{it.PackPath}})
		return
	}
	r.postResult(cmd.ID, map[string]any{"error": "no such path in the inventory: " + prefix})
}

// execStart executes a shipment. The signature is verified FIRST:
// an unsigned or badly signed start is refused, logged, and
// reported, and nothing is started. A verified start runs through
// the engine's existing send path (launchJob), so the move lands
// in the normal cloud moves list and the destination Admin inbox,
// with progress carried by the heartbeat.
func (r *hlRunner) execStart(cmd hlCommand, obj map[string]any) {
	if !verifyCommandSignature(r.client.secretValue(), cmd) {
		log.Printf("headless: REFUSED start command %s: signature verification failed; nothing was started", cmd.ID)
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: start command refused",
		})
		return
	}
	paths := payloadStrings(obj, "paths")
	if len(paths) == 0 {
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "start command carries no paths: a verified shipment names concrete files",
		})
		return
	}
	if _, _, busy := r.activeJob(); busy {
		r.mu.Lock()
		busyWith := ""
		if r.cur != nil {
			busyWith = r.cur.CommandID
		}
		r.mu.Unlock()
		r.postResult(cmd.ID, map[string]any{
			"status": "busy",
			"error":  "machine is busy with job " + busyWith + "; start refused",
		})
		return
	}
	name := payloadString(obj, "moveName")
	if name == "" {
		name = "Move from " + r.a.cfg.App.MachineName
	}
	job := &jobState{
		Manifest: model.Manifest{MoveID: newMoveID(), Name: name},
		FileMap:  map[string]string{}, Acked: map[int]bool{},
		Status: "packing", Selection: model.Selection{Paths: paths},
		ScanMode: "headless", CommandID: cmd.ID,
		ExcludeBrowser: !detectDesktop(),
		running:        true,
	}
	if err := r.a.launchJob(job); err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "failed", "error": err.Error()})
		return
	}
	r.mu.Lock()
	r.cur = &hlJobRecord{
		CommandID: cmd.ID, MoveID: job.Manifest.MoveID, Name: name,
		Paths: paths, Phase: "packing",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	r.mu.Unlock()
	r.saveJobRecord()
	log.Printf("headless: start command %s verified and started: move %s, %d path(s), browser excluded=%v",
		cmd.ID, job.Manifest.MoveID, len(paths), job.ExcludeBrowser)
}

// execCancel cancels the running job a start command created.
// jobId names the start command's id (the heartbeat's jobId), or
// the move id itself.
func (r *hlRunner) execCancel(cmd hlCommand, jobID string) {
	r.mu.Lock()
	cur := r.cur
	r.mu.Unlock()
	if cur == nil || (jobID != cur.CommandID && jobID != cur.MoveID) {
		r.postResult(cmd.ID, map[string]any{"error": "no running job with id " + jobID})
		return
	}
	job, err := r.a.loadJob(cur.MoveID)
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"error": "job not found: " + err.Error()})
		return
	}
	job.requestCancel()
	job.mu.Lock()
	running, status := job.running, job.Status
	job.mu.Unlock()
	if !running && !terminalStatus(status) {
		job.setCancelled()
		_ = r.a.persistJobForced(job)
	}
	r.postResult(cmd.ID, map[string]any{"jobId": jobID, "status": "cancelling"})
	log.Printf("headless: cancel command %s: job %s cancelling", cmd.ID, cur.MoveID)
}

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"relayn-mover/internal/cloudapi"
	"relayn-mover/internal/config"
	"relayn-mover/internal/inventory"
	"relayn-mover/internal/model"
	"relayn-mover/internal/pack"
)

// app is the single binary's runtime. Role and features from config
// decide which halves are live.
type app struct {
	cfg   config.Config
	cloud *cloudapi.Client
	key   []byte

	mu      sync.Mutex
	jobs    map[string]*jobState    // mover-side outgoing jobs by moveId
	imports map[string]*importState // admin-side import progress by moveId
	filesDL map[string]*filesDLJob  // viewer-side files download jobs by moveId (viewer.go)

	// Backstage targeting state (see targeting.go), resolved once
	// by initTargeting and afterwards guarded by tgtMu.
	tgtMu       sync.Mutex
	tgtInit     bool
	tgtOn       bool
	tgtReason   string
	tgtProfiles []inventory.Profile
	tgtUser     string
}

type jobState struct {
	Manifest model.Manifest    `json:"manifest"`
	FileMap  map[string]string `json:"fileMap"` // pack path -> disk path
	Acked    map[int]bool      `json:"acked"`
	Lane     string            `json:"lane"`
	Status   string            `json:"status"` // packing, waiting, sending, sent, failed, cancelled
	Err      string            `json:"error,omitempty"`

	Selection       model.Selection `json:"selection"`                 // kept so a job cancelled while packing can be resumed
	ScanMode        string          `json:"scanMode,omitempty"`        // "" = interactive scan of this session's profile; "headless" = merged multi-profile scan; "target" = Backstage targeting scan of the aimed profile
	CommandID       string          `json:"commandId,omitempty"`       // the signed headless command that created this job, when it came from the cloud
	ExcludeBrowser  bool            `json:"excludeBrowser,omitempty"`  // headless with no interactive session: browser payload stays behind (see BrowserExcluded)
	BrowserExcluded []string        `json:"browserExcluded,omitempty"` // browser payload paths left behind by the headless session rule
	DestinationName string          `json:"destination,omitempty"`     // the paired Admin's machine name, once known
	CurrentPath     string          `json:"currentPath,omitempty"`     // file most recently confirmed, for the progress screen
	PackDone        int             `json:"packDone,omitempty"`        // files hashed so far in the packing phase
	PackTotal       int             `json:"packTotal,omitempty"`       // files the packing phase has to hash

	cancelReq   bool       `json:"-"`
	running     bool       `json:"-"` // a goroutine in this process owns the job right now
	lastPersist time.Time  `json:"-"`
	mu          sync.Mutex `json:"-"`
}

// setStatus updates the job status under its lock.
func (j *jobState) setStatus(s string) {
	j.mu.Lock()
	j.Status = s
	j.mu.Unlock()
}

// requestCancel asks the owning goroutine to stop at its next
// checkpoint: between scan and manifest, between announce retries,
// and between chunks. It never interrupts a chunk mid-flight.
func (j *jobState) requestCancel() {
	j.mu.Lock()
	j.cancelReq = true
	j.mu.Unlock()
}

func (j *jobState) isCancelled() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cancelReq
}

func (j *jobState) setCancelled() {
	j.mu.Lock()
	j.Status = "cancelled"
	j.mu.Unlock()
}

// errCancelled unwinds transfers and imports the user cancelled.
var errCancelled = errors.New("cancelled")

func newApp(cfg config.Config) *app {
	return &app{
		cfg:     cfg,
		cloud:   cloudapi.New(cfg.Server.URL, cfg.Account.ID, cfg.App.RequestTimeoutSec, cfg.Transfer.ChunkTimeoutSec),
		key:     pack.DeriveKey(cfg.Account.ID),
		jobs:    map[string]*jobState{},
		imports: map[string]*importState{},
		filesDL: map[string]*filesDLJob{},
	}
}

// ---------- shared helpers ----------

func (a *app) outgoingDir(moveID string) string {
	return filepath.Join(a.cfg.App.DataDir, "outgoing", moveID)
}

func (a *app) stagingDir(moveID string) string {
	return filepath.Join(a.cfg.App.DataDir, "packs", moveID)
}

func saveJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

func loadJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func newMoveID() string {
	// time+pid uniqueness is enough for a local move id.
	return fmt.Sprintf("move-%d-%d", time.Now().UnixNano(), os.Getpid())
}

// ---------- mover: transfer engine ----------

// startMove registers a job for the selection and returns at once.
// Scanning this machine and building the manifest (which hashes every
// selected file) run in the job's goroutine, so the caller's click
// gets a move id, and a live progress screen, in the same frame. The
// previous shape did all of that inside the HTTP request: on a real
// laptop that was minutes of nothing reacting after Start move.
func (a *app) startMove(id, name string, sel model.Selection) (string, error) {
	job := &jobState{
		Manifest: model.Manifest{MoveID: id, Name: name},
		FileMap:  map[string]string{}, Acked: map[int]bool{},
		Status: "packing", Selection: sel, running: true,
	}
	if a.targetingOn() {
		// Backstage targeting: the job packs from the aimed
		// profile's namespaced scan, and browser payload stays
		// behind under the same rule the headless engine applies
		// with no interactive session: DPAPI-wrapped data cannot
		// be unwrapped from the machine context. The excluded
		// entries are named on the job (BrowserExcluded).
		job.ScanMode = "target"
		job.ExcludeBrowser = true
	}
	return id, a.launchJob(job)
}

// launchJob registers a fully built job, persists it and starts
// its transfer goroutine. startMove (the interactive path) and
// the headless command handler both build their job and come
// through here, so every job obeys the same lifecycle.
func (a *app) launchJob(job *jobState) error {
	id := job.Manifest.MoveID
	a.mu.Lock()
	a.jobs[id] = job
	a.mu.Unlock()
	if err := a.persistJobForced(job); err != nil {
		return err
	}
	log.Printf("move %s: job created (name %q, selection: %d paths, %d categories, all=%v)",
		id, job.Manifest.Name, len(job.Selection.Paths), len(job.Selection.Categories), job.Selection.All)
	go a.prepareAndTransfer(job)
	return nil
}

// resumeJob restarts a persisted job that no goroutine in this
// process owns (after a cancel, a process exit, or a machine
// reboot). A job whose manifest exists goes straight back to
// transferring (the sink's Present list skips chunks the
// destination already has); a job cancelled or killed before its
// manifest existed re-prepares from its stored selection. The
// move keeps its id throughout: a restart never starts a new
// move. Returns the resulting status word for the caller.
func (a *app) resumeJob(job *jobState) string {
	job.mu.Lock()
	if job.Status == "sent" {
		job.mu.Unlock()
		return "sent"
	}
	if job.running {
		st := job.Status
		job.mu.Unlock()
		return st
	}
	job.cancelReq = false
	job.Err = ""
	job.running = true
	needPrep := len(job.Manifest.Chunks) == 0
	if needPrep {
		job.Status = "packing"
	} else {
		job.Status = "sending"
	}
	job.mu.Unlock()
	_ = a.persistJobForced(job)
	if needPrep {
		go a.prepareAndTransfer(job)
	} else {
		go func() {
			defer func() {
				job.mu.Lock()
				job.running = false
				job.mu.Unlock()
			}()
			a.runTransfer(job)
		}()
	}
	return "resumed"
}

// prepareAndTransfer is the first half of a move job's goroutine:
// scan, select, build the manifest, then hand over to runTransfer.
// The manifest build runs in a sub-goroutine purely so a cancel
// lands promptly even while a large selection is still hashing.
func (a *app) prepareAndTransfer(job *jobState) {
	defer func() {
		job.mu.Lock()
		job.running = false
		job.mu.Unlock()
	}()
	type prepResult struct {
		fileMap  map[string]string
		manifest model.Manifest
		err      error
	}
	// Packing progress lands on the job as files are hashed, so
	// the progress screen counts up through a large selection
	// instead of showing an unchanging spinner.
	onPack := func(done, total int, packPath string) {
		job.mu.Lock()
		job.PackDone = done
		job.PackTotal = total
		job.CurrentPath = packPath
		job.mu.Unlock()
		_ = a.persistJob(job)
	}
	ch := make(chan prepResult, 1)
	buildStart := time.Now()
	go func() {
		fm, m, err := a.buildJobManifest(job, onPack)
		ch <- prepResult{fm, m, err}
	}()
	var res prepResult
loop:
	for {
		select {
		case res = <-ch:
			break loop
		case <-time.After(200 * time.Millisecond):
			if job.isCancelled() {
				job.setCancelled()
				_ = a.persistJobForced(job)
				return
			}
		}
	}
	if res.err != nil {
		log.Printf("move %s: manifest build failed after %s: %v",
			job.Manifest.MoveID, time.Since(buildStart).Round(time.Millisecond), res.err)
		job.mu.Lock()
		job.Status = "failed"
		job.Err = res.err.Error()
		job.mu.Unlock()
		_ = a.persistJobForced(job)
		return
	}
	log.Printf("move %s: manifest built in %s: %d files, %d chunks, %d bytes",
		job.Manifest.MoveID, time.Since(buildStart).Round(time.Millisecond),
		res.manifest.TotalFiles, len(res.manifest.Chunks), res.manifest.TotalBytes)
	if job.isCancelled() {
		job.setCancelled()
		_ = a.persistJobForced(job)
		return
	}
	job.mu.Lock()
	job.Manifest = res.manifest
	job.FileMap = res.fileMap
	job.mu.Unlock()
	_ = a.persistJobForced(job)
	a.runTransfer(job)
}

// buildJobManifest scans this machine, applies the job's selection
// and the configured size limits, and builds the pack manifest. The
// scan source follows the job: the interactive scan of this
// session's profile, or the headless merged multi-profile scan for
// a cloud-commanded job (see scanForJob). The browser inventory
// rides in the manifest whenever any browser payload was packed, so
// the destination report can be exact. onPack reports files hashed
// so far (see pack.BuildManifestProgress).
func (a *app) buildJobManifest(job *jobState, onPack func(done, total int, packPath string)) (map[string]string, model.Manifest, error) {
	sel := job.Selection
	moveID, name := job.Manifest.MoveID, job.Manifest.Name
	res := a.scanForJob(job)
	chosen := []inventory.Item{}
	have := map[string]bool{}
	for _, it := range res.Items {
		have[it.PackPath] = true
		if !sel.Selected(model.FileMeta{Path: it.PackPath, Category: it.Category}) {
			continue
		}
		if lim := a.cfg.Limits.MaxFileSizeMB; lim > 0 && it.Size > int64(lim)*1024*1024 {
			continue // oversize single file: skipped by config limit
		}
		chosen = append(chosen, it)
	}
	// A selection naming concrete paths (the headless contract, and
	// the selection screen's own expansion) must be exact: a named
	// file this machine does not have fails the job loudly, naming
	// the file, instead of the move silently shipping less than
	// was verified.
	if len(sel.Paths) > 0 {
		for _, p := range sel.Paths {
			if !have[p] {
				return nil, model.Manifest{}, fmt.Errorf("file not found in inventory: %s (the selection names a file this machine does not have)", p)
			}
		}
	}
	// Headless with no interactive session: browser payload files
	// are locked to the signed-in user's context, so they are left
	// behind and named on the job (the command result reports them
	// as needing a signed-in session). They are never silently
	// packed as if captured.
	if job.ExcludeBrowser {
		kept := []inventory.Item{}
		dropped := []string{}
		for _, it := range chosen {
			if it.Category == "browserPrep" {
				dropped = append(dropped, it.PackPath)
				continue
			}
			kept = append(kept, it)
		}
		if len(dropped) > 0 {
			job.mu.Lock()
			job.BrowserExcluded = dropped
			job.mu.Unlock()
			_ = a.persistJobForced(job)
			log.Printf("move %s: %d browser payload file(s) left behind: no interactive session on this machine (sign-in expected)", moveID, len(dropped))
			chosen = kept
			if len(chosen) == 0 {
				return nil, model.Manifest{}, fmt.Errorf("every selected file is browser payload, which needs a signed-in session on this machine; nothing else was selected")
			}
		}
	}
	if len(chosen) == 0 {
		return nil, model.Manifest{}, fmt.Errorf("selection is empty")
	}
	var totalBytes int64
	for _, it := range chosen {
		totalBytes += it.Size
	}
	if lim := a.cfg.Limits.MaxPackSizeMB; lim > 0 && totalBytes > int64(lim)*1024*1024 {
		return nil, model.Manifest{}, fmt.Errorf("selection exceeds limits.maxPackSizeMB in config")
	}
	log.Printf("move %s: packing %d files, %d bytes", moveID, len(chosen), totalBytes)
	manifest, err := pack.BuildManifestProgress(moveID, name, a.cfg.App.MachineName,
		inventory.SourceFiles(chosen), a.cfg.ChunkSize(), a.cfg.IOBuffer(), onPack)
	if err != nil {
		return nil, model.Manifest{}, err
	}
	for _, it := range chosen {
		if it.Category == "browserPrep" {
			inv := inventory.BrowserScan(a.browserProfileDir())
			manifest.Browser = &inv
			break
		}
	}
	fileMap := map[string]string{}
	for _, it := range chosen {
		fileMap[it.PackPath] = it.DiskPath
	}
	return fileMap, manifest, nil
}

// persistJob saves resume state. Mid-transfer calls are debounced to
// at most one write per 250ms so bookkeeping never becomes the
// bottleneck; phase boundaries pass force=true via persistJobForced.
func (a *app) persistJob(job *jobState) error {
	if time.Since(job.lastPersist) < 250*time.Millisecond {
		return nil
	}
	job.lastPersist = time.Now()
	return a.persistJobForced(job)
}

func (a *app) persistJobForced(job *jobState) error {
	job.mu.Lock()
	defer job.mu.Unlock()
	job.lastPersist = time.Now()
	return saveJSON(filepath.Join(a.outgoingDir(job.Manifest.MoveID), "state.json"), job)
}

func (a *app) loadJob(moveID string) (*jobState, error) {
	a.mu.Lock()
	if j, ok := a.jobs[moveID]; ok {
		a.mu.Unlock()
		return j, nil
	}
	a.mu.Unlock()
	var job jobState
	if err := loadJSON(filepath.Join(a.outgoingDir(moveID), "state.json"), &job); err != nil {
		return nil, err
	}
	if job.Acked == nil {
		job.Acked = map[int]bool{}
	}
	a.mu.Lock()
	a.jobs[moveID] = &job
	a.mu.Unlock()
	return &job, nil
}

// incompleteMoves lists resumable outgoing moves from disk.
func (a *app) incompleteMoves() []string {
	base := filepath.Join(a.cfg.App.DataDir, "outgoing")
	entries, _ := os.ReadDir(base)
	out := []string{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		job, err := a.loadJob(e.Name())
		if err != nil {
			continue
		}
		job.mu.Lock()
		sent := job.Status == "sent"
		job.mu.Unlock()
		if !sent {
			out = append(out, e.Name())
		}
	}
	return out
}

type chunkSink interface {
	Present(moveID string) ([]int, error)
	Put(moveID string, idx int, payload []byte) error
	Name() string
}

// cloudSink sends through the cloud relay.
type cloudSink struct{ a *app }

func (s cloudSink) Name() string { return "cloud" }
func (s cloudSink) Present(moveID string) ([]int, error) {
	return s.a.cloud.PresentChunks(moveID)
}
func (s cloudSink) Put(moveID string, idx int, payload []byte) error {
	return s.a.cloud.PutChunk(moveID, idx, payload)
}

// peerSink sends directly to the paired Admin's peer API.
type peerSink struct {
	a    *app
	base string
}

func (s peerSink) Name() string { return "direct" }
func (s peerSink) peerDo(method, path string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequest(method, s.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Account-Id", s.a.cfg.Account.ID)
	client := &http.Client{Timeout: time.Duration(s.a.cfg.Transfer.ChunkTimeoutSec) * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	return buf.Bytes(), resp.StatusCode, nil
}
func (s peerSink) Present(moveID string) ([]int, error) {
	b, code, err := s.peerDo("GET", "/peer/moves/"+moveID+"/chunks", nil)
	if err != nil {
		return nil, err
	}
	if code >= 300 {
		return nil, fmt.Errorf("peer chunks list: %d", code)
	}
	var out struct {
		Present []int `json:"present"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out.Present == nil {
		out.Present = []int{}
	}
	return out.Present, nil
}
func (s peerSink) Put(moveID string, idx int, payload []byte) error {
	_, code, err := s.peerDo("PUT", fmt.Sprintf("/peer/moves/%s/chunks/%d", moveID, idx), payload)
	if err != nil {
		return err
	}
	if code >= 300 {
		return fmt.Errorf("peer chunk PUT: %d", code)
	}
	return nil
}
func (s peerSink) Announce(m model.Manifest) error {
	raw, _ := json.Marshal(m)
	_, code, err := s.peerDo("POST", "/peer/moves/"+m.MoveID+"/announce", raw)
	if err != nil {
		return err
	}
	if code >= 300 {
		return fmt.Errorf("peer announce: %d", code)
	}
	return nil
}
func (s peerSink) Healthy() bool {
	// A health probe gets its own short timeout, never the chunk
	// timeout (120s by default): a peer address that black-holes
	// packets (firewall drop, dead VPN) must not stall the lane
	// choice, and with it the whole start, for minutes.
	req, err := http.NewRequest("GET", s.base+"/peer/health", nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Account-Id", s.a.cfg.Account.ID)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == 200
}

// pickSink chooses the data lane. The internet route (cloud relay) is
// the default: it works between machines anywhere. The direct peer
// lane is an opportunistic accelerator, used first only when the
// owner enabled transfer.preferDirect (or the Flash profile): it
// rides whatever address reaches the paired Admin (Tailscale, Radmin
// or LAN) and falls back to the internet route when unreachable.
func (a *app) pickSink(job *jobState) chunkSink {
	if a.cfg.Transfer.PreferDirect {
		if machines, err := a.cloud.Machines(); err == nil {
			for _, m := range machines {
				if m.Role != "admin" || m.Address == "" {
					continue
				}
				ps := peerSink{a: a, base: strings.TrimRight(m.Address, "/")}
				if ps.Healthy() {
					if err := ps.Announce(job.Manifest); err != nil {
						// The peer is up but would not take the
						// manifest: say so, and still send direct
						// (the manifest also reached the Admin via
						// the cloud announce in runTransfer).
						log.Printf("move %s: direct announce to %s failed, continuing direct: %v",
							job.Manifest.MoveID, m.Name, err)
					}
					return ps
				}
				log.Printf("move %s: direct peer %s at %s unreachable, using the cloud lane",
					job.Manifest.MoveID, m.Name, m.Address)
			}
		}
	}
	return cloudSink{a: a}
}

func (a *app) runTransfer(job *jobState) {
	fail := func(err error) {
		log.Printf("move %s: failed: %v", job.Manifest.MoveID, err)
		job.mu.Lock()
		job.Status = "failed"
		job.Err = err.Error()
		job.mu.Unlock()
		_ = a.persistJobForced(job)
	}
	// Announce through the cloud: this is what makes the move appear in
	// the paired Admin's inbox on its own. If the cloud cannot be
	// reached, the route to the destination does not exist right now:
	// the job waits (status "waiting", so the progress screen says so
	// in plain language) and retries on its own until the route opens
	// or the user cancels. It never fails silently in the first second
	// and never pretends to be sending when nothing can move.
	waiting := false
	for {
		if job.isCancelled() {
			job.setCancelled()
			_ = a.persistJobForced(job)
			return
		}
		if _, err := a.cloud.Announce(job.Manifest, a.cfg.App.MachineName); err == nil {
			break
		} else {
			if !waiting {
				log.Printf("move %s: cloud announce failed, waiting and retrying: %v",
					job.Manifest.MoveID, err)
				waiting = true
			}
			job.mu.Lock()
			job.Status = "waiting"
			job.Err = "cloud announce: " + err.Error()
			job.mu.Unlock()
			_ = a.persistJobForced(job)
			a.noteDestination(job)
			sleepOrCancel(job, 3*time.Second)
		}
	}
	a.noteDestination(job)
	job.mu.Lock()
	destName := job.DestinationName
	job.mu.Unlock()
	log.Printf("move %s: announced to the cloud (destination: %s)",
		job.Manifest.MoveID, destName)
	job.mu.Lock()
	if job.Status == "waiting" {
		job.Status = "packing"
	}
	job.Err = ""
	job.mu.Unlock()
	_ = a.cloud.SetStatus(job.Manifest.MoveID, "sending")
	sink := a.pickSink(job)
	job.mu.Lock()
	job.Lane = sink.Name()
	job.mu.Unlock()
	log.Printf("move %s: sending via the %s lane (%d chunks, %d bytes)",
		job.Manifest.MoveID, sink.Name(), len(job.Manifest.Chunks), job.Manifest.TotalBytes)
	if present, err := sink.Present(job.Manifest.MoveID); err == nil {
		have := map[int]bool{}
		for _, n := range present {
			have[n] = true
		}
		// Resume: chunks the destination already confirms are skipped,
		// and chunks this process already acked stay acked.
		job.mu.Lock()
		for _, ch := range job.Manifest.Chunks {
			if have[ch.Index] {
				job.Acked[ch.Index] = true
			}
		}
		job.mu.Unlock()
		_ = a.persistJob(job)
	}
	job.setStatus("sending")
	// Parallel chunk streams: transfer.parallelStreams workers pull
	// from one queue, so a single connection never caps throughput.
	// Each worker reads, seals and sends its chunk: the pipeline is
	// per-chunk streamed, nothing loads a whole file into memory.
	// Chunks the destination already confirmed (Acked, restored from
	// state or from the sink Present list) are never re-sent.
	pending := []model.ChunkMeta{}
	job.mu.Lock()
	for _, ch := range job.Manifest.Chunks {
		if !job.Acked[ch.Index] {
			pending = append(pending, ch)
		}
	}
	job.mu.Unlock()
	workers := a.cfg.Transfer.ParallelStreams
	if workers < 1 {
		workers = 1
	}
	if workers > len(pending) && len(pending) > 0 {
		workers = len(pending)
	}
	queue := make(chan model.ChunkMeta)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once
	failChunk := func(err error) { errOnce.Do(func() { firstErr = err }) }
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ch := range queue {
				// Cancel is checked per chunk; workers keep
				// draining the queue so the feeder never blocks,
				// they just stop doing work.
				if job.isCancelled() {
					continue
				}
				if err := a.sendChunk(job, sink, ch); err != nil {
					failChunk(err)
					continue
				}
				job.mu.Lock()
				job.Acked[ch.Index] = true
				job.CurrentPath = ch.Path
				job.mu.Unlock()
				_ = a.persistJob(job)
			}
		}()
	}
	for _, ch := range pending {
		queue <- ch
	}
	close(queue)
	wg.Wait()
	if job.isCancelled() {
		job.setCancelled()
		_ = a.persistJobForced(job)
		_ = a.cloud.SetStatus(job.Manifest.MoveID, "cancelled")
		return
	}
	if firstErr != nil {
		fail(firstErr)
		return
	}
	job.setStatus("sent")
	_ = a.persistJobForced(job)
	_ = a.cloud.SetStatus(job.Manifest.MoveID, "sent")
	log.Printf("move %s: sent: %d chunks, %d bytes via %s",
		job.Manifest.MoveID, len(job.Manifest.Chunks), job.Manifest.TotalBytes, job.Lane)
}

// sendChunk reads one chunk from its source file, seals it and puts it
// on the sink, with the configured retry count and doubling backoff.
// Optional pacing (chunkDelayMs) and an optional bandwidth cap apply
// only when the owner set them above zero; both default to off.
func (a *app) sendChunk(job *jobState, sink chunkSink, ch model.ChunkMeta) error {
	diskPath := job.FileMap[ch.Path]
	plain, err := pack.ReadSlice(diskPath, ch.Offset, ch.Size)
	if err != nil {
		return fmt.Errorf("read %s: %w", ch.Path, err)
	}
	payload, err := a.seal(plain)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt <= a.cfg.Transfer.RetryCount; attempt++ {
		if job.isCancelled() {
			return errCancelled
		}
		if attempt > 0 {
			backoff := a.cfg.Transfer.RetryBackoffMs << (attempt - 1)
			time.Sleep(time.Duration(backoff) * time.Millisecond)
		}
		if err := sink.Put(job.Manifest.MoveID, ch.Index, payload); err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return fmt.Errorf("send chunk %d: %w", ch.Index, lastErr)
	}
	if d := a.cfg.Transfer.ChunkDelayMs; d > 0 {
		time.Sleep(time.Duration(d) * time.Millisecond)
	}
	if bw := a.cfg.Transfer.BandwidthLimitMbps; bw > 0 {
		ms := float64(len(payload)*8) / (float64(bw) * 1000.0)
		if ms > 1 {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	}
	return nil
}

// seal wraps a plaintext chunk: 0x01 + AES-GCM when encryption is on,
// 0x00 + raw when the owner turned it off in config.
func (a *app) seal(plain []byte) ([]byte, error) {
	if !a.cfg.Transfer.Encryption {
		return append([]byte{0x00}, plain...), nil
	}
	sealed, err := pack.EncryptChunk(a.key, plain)
	if err != nil {
		return nil, err
	}
	return append([]byte{0x01}, sealed...), nil
}

func (a *app) open(payload []byte) ([]byte, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("empty chunk payload")
	}
	switch payload[0] {
	case 0x01:
		return pack.DecryptChunk(a.key, payload[1:])
	case 0x00:
		return payload[1:], nil
	}
	return nil, fmt.Errorf("unknown chunk prefix %d", payload[0])
}

// progress reports a mover job's numbers.
func (a *app) progress(moveID string) (map[string]any, error) {
	job, err := a.loadJob(moveID)
	if err != nil {
		return nil, err
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	ackedBytes := int64(0)
	for _, ch := range job.Manifest.Chunks {
		if job.Acked[ch.Index] {
			ackedBytes += ch.Size
		}
	}
	return map[string]any{
		"moveId": moveID, "status": job.Status, "phase": job.Status, "lane": job.Lane, "error": job.Err,
		"totalChunks": len(job.Manifest.Chunks), "ackedChunks": len(job.Acked),
		"totalBytes": job.Manifest.TotalBytes, "ackedBytes": ackedBytes,
		"totalFiles":  job.Manifest.TotalFiles,
		"destination": job.DestinationName, "currentPath": job.CurrentPath,
		"packDone": job.PackDone, "packTotal": job.PackTotal,
		"browserExcluded": job.BrowserExcluded,
	}, nil
}

// noteDestination records the paired Admin's machine name on the job
// (best effort, from the cloud's machine list) so the progress and
// waiting screens can name the machine they are talking about.
func (a *app) noteDestination(job *jobState) {
	job.mu.Lock()
	known := job.DestinationName
	job.mu.Unlock()
	if known != "" {
		return
	}
	machines, err := a.cloud.Machines()
	if err != nil {
		return
	}
	for _, m := range machines {
		if m.Role == "admin" && m.Name != "" {
			job.mu.Lock()
			job.DestinationName = m.Name
			job.mu.Unlock()
			return
		}
	}
}

// sleepOrCancel waits in small steps so a cancel lands within a
// fraction of a second even inside a long retry pause.
func sleepOrCancel(job *jobState, d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if job.isCancelled() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// ---------- admin: receive + import ----------

// stagingManifest loads the manifest for a move on this Admin.
func (a *app) stagingManifest(moveID string) (model.Manifest, error) {
	var m model.Manifest
	if err := loadJSON(filepath.Join(a.stagingDir(moveID), "manifest.json"), &m); err == nil {
		return m, nil
	}
	m, code, err := a.cloud.Manifest(moveID)
	if err != nil {
		return m, fmt.Errorf("manifest fetch (%d): %w", code, err)
	}
	_ = saveJSON(filepath.Join(a.stagingDir(moveID), "manifest.json"), m)
	return m, nil
}

// localChunks lists chunk indexes present in local staging.
func (a *app) localChunks(moveID string) []int {
	entries, _ := os.ReadDir(filepath.Join(a.stagingDir(moveID), "chunks"))
	out := []int{}
	for _, e := range entries {
		var n int
		if _, err := fmt.Sscanf(e.Name(), "%d", &n); err == nil {
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

// importState is the live progress of one Admin-side import: the
// import screen polls it, and the cancel button writes to it. Status
// values: fetching, waiting, importing, done, failed, cancelled.
type importState struct {
	mu          sync.Mutex
	Status      string
	ChunksDone  int
	ChunksTotal int
	FilesDone   int
	FilesTotal  int
	CurrentPath string
	SourceName  string
	Err         string
	cancelReq   bool
}

func (s *importState) setStatus(st string) {
	s.mu.Lock()
	s.Status = st
	s.mu.Unlock()
}

func (s *importState) requestCancel() {
	s.mu.Lock()
	s.cancelReq = true
	s.mu.Unlock()
}

func (s *importState) isCancelled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelReq
}

func (s *importState) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]any{
		"status": s.Status, "phase": s.Status,
		"chunksDone": s.ChunksDone, "chunksTotal": s.ChunksTotal,
		"filesDone": s.FilesDone, "filesTotal": s.FilesTotal,
		"currentPath": s.CurrentPath, "sourceName": s.SourceName,
		"error": s.Err,
	}
}

// trackerFor returns the import tracker for a move, creating it on
// first use. A fresh run resets it, so a remainder import starts
// from clean numbers.
func (a *app) trackerFor(moveID string) *importState {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.imports[moveID]
	if !ok {
		st = &importState{Status: "fetching"}
		a.imports[moveID] = st
	}
	return st
}

func (a *app) importSnapshot(moveID string) (map[string]any, bool) {
	a.mu.Lock()
	st, ok := a.imports[moveID]
	a.mu.Unlock()
	if !ok {
		return nil, false
	}
	return st.snapshot(), true
}

// stillTransferringError refuses an import of a move whose
// transfer has not finished. A transferred move is served from the
// cloud store alone: the receiver never waits for the source
// machine again, so an import attempted too early ends here,
// promptly and in plain language, instead of parking on a waiting
// panel. The inbox row explains the same state and unlocks on its
// own when the move finishes sending.
type stillTransferringError struct {
	Arrived int
	Total   int
}

func (e *stillTransferringError) Error() string {
	return fmt.Sprintf("This move is still transferring: %d of %d chunks have arrived. Import unlocks as soon as the move finishes sending.", e.Arrived, e.Total)
}

// Import lanes, decided once per fetch by importLane.
const (
	laneLocal  = "local"  // every chunk is already in local staging
	laneCloud  = "cloud"  // chunks come from the cloud store only
	laneDirect = "direct" // chunks are arriving on this disk via the peer lane
)

// cloudMove finds one move in the cloud's list for this account.
func (a *app) cloudMove(moveID string) (model.MoveMeta, bool) {
	moves, err := a.cloud.ListMoves()
	if err != nil {
		return model.MoveMeta{}, false
	}
	for _, mv := range moves {
		if mv.MoveID == moveID {
			return mv, true
		}
	}
	return model.MoveMeta{}, false
}

// importLane decides where an import of this move may get its
// chunks. A move the cloud still shows as transferring is refused
// (stillTransferringError) unless its data is provably arriving on
// this disk through the peer lane: the cloud store holds none of it
// while local staging already holds some. That direct case is the
// one place the source machine genuinely is the store, and it keeps
// the established fetch behaviour. A finished ("sent") move, and
// any move whose chunks are all staged already, imports from what
// the cloud store and this disk hold, never from the source.
func (a *app) importLane(moveID string, total int) (string, *stillTransferringError) {
	local := len(a.localChunks(moveID))
	if total == 0 || local >= total {
		return laneLocal, nil
	}
	meta, known := a.cloudMove(moveID)
	if !known || meta.Status == "sent" {
		return laneCloud, nil
	}
	present, perr := a.cloud.PresentChunks(moveID)
	cloudHave := -1
	if perr == nil {
		cloudHave = len(present)
	}
	if cloudHave == 0 && local > 0 {
		return laneDirect, nil
	}
	arrived := local
	if cloudHave > arrived {
		arrived = cloudHave
	}
	return "", &stillTransferringError{Arrived: arrived, Total: total}
}

// fetchPack makes sure every chunk of the move is in local staging.
// The cloud lane pulls from the cloud store only and never waits:
// passes continue while chunks keep landing, and a short run of
// passes that land nothing ends the fetch with an error naming what
// is missing (the import then fails exactly those files in its
// report and carries on with the rest). Only the direct lane, where
// chunks arrive on this disk through the peer API while the fetch
// runs, keeps the older behaviour of watching local staging fill,
// with the "waiting" state for its slow stretches.
func (a *app) fetchPack(moveID string) error {
	m, err := a.stagingManifest(moveID)
	if err != nil {
		return err
	}
	tr := a.trackerFor(moveID)
	tr.mu.Lock()
	tr.SourceName = m.SourceName
	tr.ChunksTotal = len(m.Chunks)
	tr.mu.Unlock()
	dir := filepath.Join(a.stagingDir(moveID), "chunks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	lane, refusal := a.importLane(moveID, len(m.Chunks))
	if refusal != nil {
		tr.mu.Lock()
		tr.Status = "failed"
		tr.Err = refusal.Error()
		tr.mu.Unlock()
		return refusal
	}
	switch lane {
	case laneLocal:
		tr.mu.Lock()
		tr.ChunksDone = len(m.Chunks)
		tr.mu.Unlock()
		tr.setStatus("fetching")
		return nil
	case laneDirect:
		return a.fetchPackArriving(moveID, m, tr, dir)
	default:
		return a.fetchPackCloud(moveID, m, tr, dir)
	}
}

// fetchPackCloud pulls the missing chunks from the cloud store.
// The state stays "fetching" throughout: this path never enters
// the "waiting" state and never retries in the hope that the source
// machine appears. A few no-progress passes are allowed for a
// store that answers slowly; after that the fetch ends with an
// error naming the chunks the store does not hold.
func (a *app) fetchPackCloud(moveID string, m model.Manifest, tr *importState, dir string) error {
	stalls := 0
	for {
		if tr.isCancelled() {
			tr.setStatus("cancelled")
			return errCancelled
		}
		have := map[int]bool{}
		for _, n := range a.localChunks(moveID) {
			have[n] = true
		}
		tr.mu.Lock()
		tr.ChunksDone = len(have)
		tr.mu.Unlock()
		missing := []model.ChunkMeta{}
		for _, ch := range m.Chunks {
			if !have[ch.Index] {
				missing = append(missing, ch)
			}
		}
		if len(missing) == 0 {
			tr.setStatus("fetching")
			return nil
		}
		before := len(have)
		perr := a.pullChunks(moveID, dir, missing)
		if tr.isCancelled() {
			tr.setStatus("cancelled")
			return errCancelled
		}
		now := len(a.localChunks(moveID))
		tr.mu.Lock()
		tr.ChunksDone = now
		tr.mu.Unlock()
		if perr == nil {
			continue
		}
		if now > before {
			stalls = 0
			continue
		}
		stalls++
		if stalls >= 3 {
			err := fmt.Errorf("the cloud store does not hold %d of this move's chunks (first missing is chunk %d): %w",
				len(missing), missing[0].Index, perr)
			tr.mu.Lock()
			tr.Status = "failed"
			tr.Err = err.Error()
			tr.mu.Unlock()
			return err
		}
		for i := 0; i < 5 && !tr.isCancelled(); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// fetchPackArriving is the direct lane's fetch, unchanged: chunks
// are landing in local staging through this machine's peer API
// while the fetch runs, so missing chunks are retried in passes and
// a pass that lands nothing parks the state at "waiting" (the
// import screen shows a waiting panel with a Cancel button) until a
// later pass lands more or the stall limit gives up.
func (a *app) fetchPackArriving(moveID string, m model.Manifest, tr *importState, dir string) error {
	stalls := 0
	for {
		if tr.isCancelled() {
			tr.setStatus("cancelled")
			return errCancelled
		}
		have := map[int]bool{}
		for _, n := range a.localChunks(moveID) {
			have[n] = true
		}
		tr.mu.Lock()
		tr.ChunksDone = len(have)
		tr.mu.Unlock()
		missing := []model.ChunkMeta{}
		for _, ch := range m.Chunks {
			if !have[ch.Index] {
				missing = append(missing, ch)
			}
		}
		if len(missing) == 0 {
			tr.setStatus("fetching")
			return nil
		}
		before := len(have)
		perr := a.pullChunks(moveID, dir, missing)
		if tr.isCancelled() {
			tr.setStatus("cancelled")
			return errCancelled
		}
		now := len(a.localChunks(moveID))
		tr.mu.Lock()
		tr.ChunksDone = now
		tr.mu.Unlock()
		if perr == nil {
			continue
		}
		if now > before {
			stalls = 0
			tr.setStatus("fetching")
			continue
		}
		stalls++
		if stalls > 20 {
			tr.mu.Lock()
			tr.Status = "failed"
			tr.Err = perr.Error()
			tr.mu.Unlock()
			return perr
		}
		tr.mu.Lock()
		tr.Status = "waiting"
		tr.Err = perr.Error()
		tr.mu.Unlock()
		for i := 0; i < 15 && !tr.isCancelled(); i++ {
			time.Sleep(200 * time.Millisecond)
		}
	}
}

// pullChunks runs one parallel pass over the missing chunks and
// returns the first error any pull hit, if any.
func (a *app) pullChunks(moveID, dir string, missing []model.ChunkMeta) error {
	workers := a.cfg.Transfer.ParallelStreams
	if workers < 1 {
		workers = 1
	}
	if workers > len(missing) && len(missing) > 0 {
		workers = len(missing)
	}
	queue := make(chan model.ChunkMeta)
	var wg sync.WaitGroup
	var firstErr error
	var errOnce sync.Once
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ch := range queue {
				b, err := a.cloud.GetChunk(moveID, ch.Index)
				if err == nil {
					err = os.WriteFile(filepath.Join(dir, fmt.Sprint(ch.Index)), b, 0o644)
				}
				if err != nil {
					errOnce.Do(func() { firstErr = fmt.Errorf("pull chunk %d: %w", ch.Index, err) })
				}
			}
		}()
	}
	for _, ch := range missing {
		queue <- ch
	}
	close(queue)
	wg.Wait()
	return firstErr
}

type importedState struct {
	Files map[string]bool `json:"files"`
}

// desktopIniSkipReason is what the owner reads when a desktop.ini
// could not be restored: the outcome is a skip, not a failure.
const desktopIniSkipReason = "Windows manages this file itself on the new machine, so it was left as is."

// isDesktopIni reports whether a pack path names a desktop.ini:
// the folder-settings file Windows itself generates and protects
// in known folders. The destination already has its own, managed
// by Windows, so the source's copy is neither needed there nor
// acceptable as an overwrite.
func isDesktopIni(packPath string) bool {
	return strings.EqualFold(path.Base(filepath.ToSlash(packPath)), "desktop.ini")
}

// permissionErr reports whether err is an access-denied or
// permission-class error. Windows ERROR_ACCESS_DENIED and POSIX
// EACCES both unwrap to fs.ErrPermission; the message check keeps
// the classification certain even when an error arrived wrapped
// as plain text.
func permissionErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "access is denied") || strings.Contains(msg, "permission denied")
}

// sortReportFiles orders the report's per-file lists by the
// files' restored modification times, newest first, so the
// report reads in the same descending order the owner's file
// manager shows on the destination. Files with no recorded
// time (manifests packed before the field existed) keep their
// relative order at the end of their list. The lists
// themselves stay in their established order: only the order
// inside each list changes.
func sortReportFiles(rep *model.Report, m model.Manifest) {
	mtime := map[string]int64{}
	for _, f := range m.Files {
		mtime[f.Path] = f.ModTime
	}
	byTime := func(entries []model.ReportEntry) {
		sort.SliceStable(entries, func(i, j int) bool {
			return mtime[entries[i].Path] > mtime[entries[j].Path]
		})
	}
	byTime(rep.Moved)
	byTime(rep.Skipped)
	byTime(rep.Failed)
	byTime(rep.Unplaced)
}

// importMove restores the selected parts of a pack IN PLACE: every
// file is mapped onto this machine's own resolved known folders
// (inventory.MapRestore over a.folders(), the same resolver the
// scanner uses), never under a single fallback root. A file whose
// target folder cannot be resolved here is not written anywhere: it
// lands in the report's Unplaced list with the reason, and is not
// marked imported, so a later import can still place it. With
// reimport=true the selected files of an already-imported move are
// restored again (the report says so). Unselected parts stay in the
// pack and remain importable later.
func (a *app) importMove(moveID string, sel model.Selection, reimport bool) (model.Report, error) {
	rep := model.Report{MoveID: moveID, At: time.Now().UTC().Format(time.RFC3339),
		Moved: []model.ReportEntry{}, Skipped: []model.ReportEntry{}, Failed: []model.ReportEntry{},
		Unplaced: []model.ReportEntry{}}
	// The import screen polls this tracker from the moment the
	// Import button is clicked; a fresh run starts from clean numbers.
	tr := a.trackerFor(moveID)
	tr.mu.Lock()
	tr.Status = "fetching"
	tr.ChunksDone, tr.ChunksTotal, tr.FilesDone, tr.FilesTotal = 0, 0, 0, 0
	tr.CurrentPath, tr.Err, tr.SourceName = "", "", ""
	tr.cancelReq = false
	tr.mu.Unlock()
	m, err := a.stagingManifest(moveID)
	if err != nil {
		tr.mu.Lock()
		tr.Status = "failed"
		tr.Err = err.Error()
		tr.mu.Unlock()
		return rep, err
	}
	rep.TotalFiles = m.TotalFiles
	tr.mu.Lock()
	tr.FilesTotal = m.TotalFiles
	tr.SourceName = m.SourceName
	tr.mu.Unlock()
	if err := a.fetchPack(moveID); err != nil {
		if errors.Is(err, errCancelled) {
			return rep, errCancelled
		}
		var refusal *stillTransferringError
		if errors.As(err, &refusal) {
			// Still transferring: nothing is imported, no report
			// is written, and the caller answers at once. The
			// fetch already put the refusal on the tracker.
			return rep, refusal
		}
		rep.Notes = append(rep.Notes, "pack fetch incomplete: "+err.Error())
	}
	tr.setStatus("importing")
	statePath := filepath.Join(a.stagingDir(moveID), "imported.json")
	state := importedState{Files: map[string]bool{}}
	_ = loadJSON(statePath, &state)
	if state.Files == nil {
		state.Files = map[string]bool{}
	}
	hadImported := len(state.Files) > 0
	if reimport {
		// Explicit re-import of the same move: forget the selected
		// files' imported marks so they restore again, in place.
		// Unselected files keep their state.
		for _, f := range m.Files {
			if sel.Selected(f) {
				delete(state.Files, f.Path)
			}
		}
		if hadImported {
			rep.Reimport = true
			rep.Notes = append(rep.Notes,
				"Re-import: this move was imported before. The files selected here were restored again at their locations on this machine, replacing the copies placed by the earlier import.")
		}
	}
	// chunks grouped by file, in order
	byFile := map[string][]model.ChunkMeta{}
	for _, ch := range m.Chunks {
		byFile[ch.Path] = append(byFile[ch.Path], ch)
	}
	// The destination machine's own folders, resolved here, once:
	// every file below is mapped onto them individually.
	fs := a.folders()
	browserDir := a.browserProfileDir()
	movedDest := map[string]string{}     // pack path -> absolute file path written
	restoredRoots := map[string]string{} // pack group -> absolute root used
	hashFailed := false
	stampFailed := []string{} // files whose recorded time could not be re-applied
	// failOrSkip classifies one file's restore error. A
	// desktop.ini refused with a permission error is a SKIP with
	// a plain-language reason: Windows protects its own copy on
	// the destination, so there is nothing for the owner to fix
	// and nothing was lost. Every other error is a failure as
	// before. A desktop.ini that writes successfully stays a
	// normal moved file: packing is untouched and some
	// destinations accept the file.
	failOrSkip := func(f model.FileMeta, err error) {
		if isDesktopIni(f.Path) && permissionErr(err) {
			rep.Skipped = append(rep.Skipped, model.ReportEntry{Path: f.Path, Reason: desktopIniSkipReason})
			return
		}
		rep.Failed = append(rep.Failed, model.ReportEntry{Path: f.Path, Reason: err.Error()})
	}
	for idx, f := range m.Files {
		if tr.isCancelled() {
			tr.setStatus("cancelled")
			return rep, errCancelled
		}
		tr.mu.Lock()
		tr.FilesDone = idx
		tr.CurrentPath = f.Path
		tr.mu.Unlock()
		if state.Files[f.Path] {
			rep.Skipped = append(rep.Skipped, model.ReportEntry{Path: f.Path, Reason: "already imported"})
			continue
		}
		if !sel.Selected(f) {
			rep.Skipped = append(rep.Skipped, model.ReportEntry{Path: f.Path, Reason: "not selected at import"})
			continue
		}
		// restore honours the admin restore toggles by category
		if f.Category == "appData" && !a.cfg.Admin.RestoreAppData {
			rep.Skipped = append(rep.Skipped, model.ReportEntry{Path: f.Path, Reason: "appData restore off in config (Phase 2 data, held)"})
			continue
		}
		// In-place mapping: the file's destination is its
		// counterpart location on THIS machine. If that target
		// cannot be resolved, the file is not written anywhere
		// (no fallback root) and is not marked imported.
		target, reason, placeable := inventory.MapRestore(fs, browserDir, f)
		if !placeable {
			rep.Unplaced = append(rep.Unplaced, model.ReportEntry{Path: f.Path, Reason: reason})
			continue
		}
		// Streamed assembly: chunks are opened, hash-checked and
		// written to the destination file one at a time, with the
		// whole-file hash computed as they pass. A file is never
		// held in memory, however large it is.
		dest := target.Dest
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			failOrSkip(f, err)
			continue
		}
		out, err := os.Create(dest)
		if err != nil {
			failOrSkip(f, err)
			continue
		}
		fh := sha256.New()
		w := io.MultiWriter(out, fh)
		badChunk := -1
		var writeErr error
		for _, ch := range byFile[f.Path] {
			raw, err := os.ReadFile(filepath.Join(a.stagingDir(moveID), "chunks", fmt.Sprint(ch.Index)))
			if err != nil {
				badChunk = ch.Index
				break
			}
			plain, err := a.open(raw)
			if err != nil || pack.SHA256Hex(plain) != ch.SHA256 {
				badChunk = ch.Index
				break
			}
			if _, err := w.Write(plain); err != nil {
				writeErr = err
				break
			}
		}
		_ = out.Close()
		if badChunk >= 0 {
			hashFailed = true
			_ = os.Remove(dest)
			rep.Failed = append(rep.Failed, model.ReportEntry{Path: f.Path, Reason: fmt.Sprintf("chunk %d missing or corrupt", badChunk)})
			continue
		}
		if writeErr != nil {
			_ = os.Remove(dest)
			failOrSkip(f, writeErr)
			continue
		}
		if a.cfg.Admin.VerifyHashes && f.Size > 0 && hex.EncodeToString(fh.Sum(nil)) != f.SHA256 {
			hashFailed = true
			_ = os.Remove(dest)
			rep.Failed = append(rep.Failed, model.ReportEntry{Path: f.Path, Reason: "file hash mismatch after assembly"})
			continue
		}
		// The file is complete and verified, so it now takes
		// back its real age: the manifest recorded the source
		// file's modification time at pack time, and the
		// restored file is stamped with it (both time fields;
		// the access time is not carried). A manifest packed
		// before the field existed carries no time (zero) and
		// the file keeps the import-moment stamp it always
		// had. A stamp that fails never fails the file: the
		// file is in place and verified, so the paths are
		// collected and named in one report note below.
		if f.ModTime > 0 {
			mt := time.Unix(f.ModTime, 0)
			if err := os.Chtimes(dest, mt, mt); err != nil {
				stampFailed = append(stampFailed, f.Path)
			}
		}
		state.Files[f.Path] = true
		movedDest[f.Path] = dest
		restoredRoots[target.Group] = target.Root
		rep.Moved = append(rep.Moved, model.ReportEntry{Path: f.Path})
	}
	tr.mu.Lock()
	tr.FilesDone = rep.TotalFiles
	tr.mu.Unlock()
	if len(stampFailed) > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf(
			"The original dates of %d file(s) could not be set on this machine (first: %s). The files themselves are in place and verified; only their dates show the import time.",
			len(stampFailed), stampFailed[0]))
	}
	// The report's file lists read newest first, in the same
	// descending order the owner scans the destination folders
	// in. Done here, before the browser and continuity sections
	// are built from these lists, so they inherit the order.
	sortReportFiles(&rep, m)
	rep.Verified = !hashFailed
	rep.Browser = buildBrowserReport(m, rep)
	rep.Continuity = buildContinuity(m, rep, movedDest, restoredRoots)
	if a.cfg.Admin.ReinstallApps {
		rep.Notes = append(rep.Notes, "app reinstall (winget) is Phase 2 and is not performed by this build")
	}
	_ = saveJSON(statePath, state)
	a.writeReport(moveID, rep, m)
	if !a.cfg.Admin.KeepPackAfterImport && len(state.Files) == m.TotalFiles {
		_ = os.RemoveAll(filepath.Join(a.stagingDir(moveID), "chunks"))
	}
	tr.setStatus("done")
	return rep, nil
}

// buildContinuity assembles the Continuity Report: the owner's
// "feels like an iPhone transfer" standard. Every restored file is
// ready now, in place at its original location on this machine:
// movedDest names the actual absolute path each file was written
// to, and RestoredTo names, per pack group, the actual absolute
// root used. The in-place claim is only made for files that truly
// went through the machine-folder mapping: a file whose target
// folder could not be resolved was written nowhere and appears
// under NeedsAttention with the reason instead. Needs-attention
// also carries failed items, apply steps not yet automated in this
// phase, and the externally imposed items.
func buildContinuity(m model.Manifest, rep model.Report, movedDest map[string]string, restoredRoots map[string]string) *model.ContinuityReport {
	cr := &model.ContinuityReport{ReadyNow: []model.ReportEntry{}, NeedsAttention: []model.ReportEntry{}}
	failed := map[string]string{}
	for _, e := range rep.Failed {
		failed[e.Path] = e.Reason
	}
	setupKind := func(f model.FileMeta) string {
		p := strings.ToLower(f.Path)
		switch {
		case strings.Contains(p, "font") || strings.HasSuffix(p, ".ttf") || strings.HasSuffix(p, ".otf"):
			return "Font"
		case strings.Contains(p, "wallpaper"):
			return "Wallpaper"
		case strings.Contains(p, "wifi") || strings.Contains(p, "wlan"):
			return "WiFi profile"
		case strings.Contains(p, ".gitconfig") || strings.Contains(p, "git/"):
			return "Git settings"
		case strings.Contains(p, ".ssh") || strings.Contains(p, "ssh/"):
			return "SSH keys/settings"
		}
		return ""
	}
	seenSetup := map[string]bool{}
	for _, e := range rep.Moved {
		cr.ReadyNow = append(cr.ReadyNow, model.ReportEntry{
			Path: e.Path, Reason: "in place at " + movedDest[e.Path]})
	}
	groups := make([]string, 0, len(restoredRoots))
	for g := range restoredRoots {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		cr.RestoredTo = append(cr.RestoredTo, model.ReportEntry{Path: g, Reason: restoredRoots[g]})
	}
	for _, e := range rep.Unplaced {
		cr.NeedsAttention = append(cr.NeedsAttention, model.ReportEntry{Path: e.Path, Reason: e.Reason})
	}
	for _, f := range m.Files {
		if kind := setupKind(f); kind != "" && !seenSetup[kind] {
			// A restored setup file whose OS-level apply step (font
			// registration, wallpaper set, WiFi import) is not yet
			// automated in this phase.
			restored := false
			for _, e := range rep.Moved {
				if e.Path == f.Path {
					restored = true
				}
			}
			if restored {
				seenSetup[kind] = true
				cr.NeedsAttention = append(cr.NeedsAttention, model.ReportEntry{
					Path: kind, Reason: "file restored in place; the apply step is not automated yet in this phase"})
			}
		}
	}
	appDataMoved := false
	for _, e := range rep.Moved {
		for _, f := range m.Files {
			if f.Path == e.Path && f.Category == "appData" {
				appDataMoved = true
			}
		}
	}
	if appDataMoved {
		cr.NeedsAttention = append(cr.NeedsAttention, model.ReportEntry{
			Path: "Installed apps", Reason: "app data restored in place; the apps themselves reinstall in Phase 2 (winget), with their data already waiting"})
	}
	for path, reason := range failed {
		cr.NeedsAttention = append(cr.NeedsAttention, model.ReportEntry{Path: path, Reason: "restore failed: " + reason})
	}
	if rep.Browser != nil {
		restoredOrigins := 0
		for _, o := range rep.Browser.Origins {
			if o.Status == "restored" {
				restoredOrigins++
			} else {
				cr.NeedsAttention = append(cr.NeedsAttention, model.ReportEntry{
					Path: o.Origin, Reason: "sign-in expected: " + o.Detail})
			}
		}
		if restoredOrigins > 0 {
			cr.ReadyNow = append(cr.ReadyNow, model.ReportEntry{
				Path: "Browser sessions", Reason: fmt.Sprintf("%d origins restored with the browser payload", restoredOrigins)})
		}
		cr.Notes = append(cr.Notes,
			"Some services may still ask for a sign-in after an IP or device change. That is imposed by the service, not a gap in the move.")
	}
	skippedByChoice := 0
	for _, e := range rep.Skipped {
		if e.Reason == "not selected at import" {
			skippedByChoice++
		}
	}
	if skippedByChoice > 0 {
		cr.Notes = append(cr.Notes, fmt.Sprintf(
			"%d files were left in the pack by your import selection; they remain importable later and are not listed as problems.", skippedByChoice))
	}
	if len(rep.Unplaced) == 0 {
		cr.Notes = append(cr.Notes,
			"Everything under Ready now was restored in place, at its original location on this machine. Nothing was placed in a Mover dump folder for you to sort out.")
	} else {
		cr.Notes = append(cr.Notes, fmt.Sprintf(
			"Everything under Ready now was restored in place, at its original location on this machine. %d file(s) under Needs your attention could not be placed on this machine and were not written anywhere; they stay in the pack, and a later import can place them once the target folder exists.", len(rep.Unplaced)))
	}
	return cr
}

// buildBrowserReport produces the distinct Browser section of the
// import report when the pack carried browser payload: exactly which
// components restored, which failed, and per-origin outcomes in
// Relayn's restore-diagnostics style, with the standing limitations
// stated every time. Returns nil when the move had no browser part.
func buildBrowserReport(m model.Manifest, rep model.Report) *model.BrowserReport {
	hasBrowser := m.Browser != nil
	if !hasBrowser {
		for _, f := range m.Files {
			if f.Category == "browserPrep" {
				hasBrowser = true
				break
			}
		}
	}
	if !hasBrowser {
		return nil
	}
	br := &model.BrowserReport{Components: []model.ReportEntry{}, Failed: []model.ReportEntry{},
		Origins: []model.OriginReport{}}
	moved := map[string]bool{}
	failed := map[string]string{}
	unplaced := map[string]string{}
	for _, e := range rep.Moved {
		moved[e.Path] = true
	}
	for _, e := range rep.Failed {
		failed[e.Path] = e.Reason
	}
	for _, e := range rep.Unplaced {
		unplaced[e.Path] = e.Reason
	}
	// Files skipped because Windows manages them itself
	// (desktop.ini) are neutral for their component: not moved,
	// but not a component failure either.
	managedSkip := map[string]bool{}
	for _, e := range rep.Skipped {
		if e.Reason == desktopIniSkipReason {
			managedSkip[e.Path] = true
		}
	}
	compOK := map[string]bool{}
	if m.Browser != nil {
		for _, comp := range m.Browser.Components {
			ok, failReason := true, ""
			seen := false
			for _, f := range m.Files {
				if f.Path == comp.Path || strings.HasPrefix(f.Path, comp.Path+"/") {
					seen = true
					if r, bad := failed[f.Path]; bad {
						ok, failReason = false, r
					} else if r, np := unplaced[f.Path]; np {
						ok, failReason = false, "not placed: "+r
					} else if managedSkip[f.Path] {
						// Left as is on purpose (Windows manages
						// the file itself): neither moved nor failed.
					} else if !moved[f.Path] {
						ok, failReason = false, "not imported (not selected, or already imported earlier)"
					}
				}
			}
			if !seen {
				continue
			}
			compOK[comp.Name] = ok
			if ok {
				br.Components = append(br.Components, model.ReportEntry{Path: comp.Name})
			} else {
				br.Failed = append(br.Failed, model.ReportEntry{Path: comp.Name, Reason: failReason})
			}
		}
		// Per-origin outcomes, from the bookmark inventory. Session
		// state itself travels inside the cookies/localStorage
		// components, so an origin counts as restored when both did.
		sessionsOK := compOK["cookies"] && compOK["localStorage"]
		seenOrigin := map[string]bool{}
		for _, bm := range m.Browser.Bookmarks {
			origin := bm.URL
			if u, err := url.Parse(bm.URL); err == nil && u.Host != "" {
				origin = u.Scheme + "://" + u.Host
			}
			if seenOrigin[origin] {
				continue
			}
			seenOrigin[origin] = true
			switch {
			case sessionsOK:
				br.Origins = append(br.Origins, model.OriginReport{Origin: origin, Status: "restored",
					Detail: "session payload (cookies, localStorage) restored; whether the service accepts the session is its own decision"})
			case compOK["cookies"] || compOK["localStorage"]:
				br.Origins = append(br.Origins, model.OriginReport{Origin: origin, Status: "inventory-only",
					Detail: "only part of the session payload restored; expect a sign-in on this origin"})
			default:
				br.Origins = append(br.Origins, model.OriginReport{Origin: origin, Status: "inventory-only",
					Detail: "bookmark inventoried; no session payload restored for this origin"})
			}
		}
	}
	browserUnplaced := false
	for p := range unplaced {
		if strings.HasPrefix(p, "browser/") {
			browserUnplaced = true
		}
	}
	placementNote := "Browser payload restored into this machine's Chrome profile directory, at the profile's own layout paths. Keep Chrome fully closed while importing: a running Chrome can overwrite restored profile files, and restored session files only take effect when Chrome next starts. A guided live merge is a Phase 2 step."
	if browserUnplaced {
		placementNote = "Browser payload could not be placed: no Chrome profile directory was found on this machine. Those files were not written anywhere; they stay in the pack, and a later import can place them once Chrome has a profile here."
	}
	br.Notes = []string{
		placementNote,
		"Saved passwords do NOT move with a raw profile payload: Chrome encrypts them with Windows DPAPI, bound to the old machine and user.",
		"Security-sensitive services (banks and similar) can reject a restored session after an IP or device change and ask for sign-in again. Ordinary sites are expected to open already logged in, with no site-by-site re-login.",
		"WhatsApp Web restoration is unproven in Relayn's own testing and is not promised.",
		"Extensions are inventoried in the manifest, not copied: they reinstall from the browser store or account sync on the destination.",
	}
	return br
}

// writeReport persists the report in the configured format(s):
// json, text or both (report.format in config.json).
func (a *app) writeReport(moveID string, rep model.Report, m model.Manifest) {
	dir := a.stagingDir(moveID)
	format := a.cfg.Report.Format
	if format == "json" || format == "both" {
		_ = saveJSON(filepath.Join(dir, "report.json"), rep)
	}
	if format == "text" || format == "both" {
		hashByPath := map[string]string{}
		if a.cfg.Report.IncludeHashes {
			for _, f := range m.Files {
				hashByPath[f.Path] = f.SHA256
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Relayn Mover import report\nMove: %s\nAt: %s\nTotal files: %d\nVerified: %v\n",
			rep.MoveID, rep.At, rep.TotalFiles, rep.Verified)
		section := func(title string, entries []model.ReportEntry) {
			fmt.Fprintf(&b, "\n%s (%d):\n", title, len(entries))
			for _, e := range entries {
				line := "  " + e.Path
				if e.Reason != "" {
					line += " : " + e.Reason
				}
				if h := hashByPath[e.Path]; h != "" {
					line += " [sha256 " + h + "]"
				}
				b.WriteString(line + "\n")
			}
		}
		section("Moved", rep.Moved)
		section("Skipped", rep.Skipped)
		section("Failed", rep.Failed)
		section("Not placed in place", rep.Unplaced)
		if rep.Continuity != nil && len(rep.Continuity.RestoredTo) > 0 {
			section("Restored to (pack group : root on this machine)", rep.Continuity.RestoredTo)
		}
		for _, n := range rep.Notes {
			b.WriteString("\nNote: " + n + "\n")
		}
		_ = os.WriteFile(filepath.Join(dir, "report.txt"), []byte(b.String()), 0o644)
	}
}

// presenceLoop keeps this machine registered with the cloud.
func (a *app) presenceLoop() {
	addr := "http://" + a.cfg.App.PeerAddr
	for {
		_ = a.cloud.RegisterMachine(model.Machine{
			Account: a.cfg.Account.ID, Role: a.cfg.Role,
			Name: a.cfg.App.MachineName, Address: addr,
		})
		time.Sleep(time.Duration(a.cfg.App.PresenceSec) * time.Second)
	}
}

var _ = strings.TrimRight

package main

// THE PARTITION: auto-pull orchestrator (Viewer-local).
//
// BASE: build stamp 202610281718, commit 92d1e66.
//
// Opening a machine Partition with no bound sealed moves (or only stale
// ones) STARTS the pull by itself. The empty card becomes a progress
// state. Enumeration uses Host files-browse; sealed pulls use signed
// Host files-fetch. Source machine stays read-only: this file never
// queues files-push or desk-*. Binding is by construction (Host announce
// uses MachineName as moverName/sourceName).
//
// Trap-shape note: partition_viewer.go still forbids files-browse/desk;
// this file intentionally queues files-browse/files-fetch. The fence is
// no files-push and no desk-*.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	partitionHeavyRootBytes  int64 = 32 << 20  // 32 MiB
	partitionFirstWaveCap    int64 = 512 << 20 // 512 MiB
	partitionFetchBatchMax         = 20
	partitionFetchBatchBytes int64 = 32 << 20
	partitionCmdPollStep           = 500 * time.Millisecond
	// AppData batches ride smaller caps: one heavy folder (a live
	// browser profile's storage, say) must not hold a whole batch
	// command hostage, so appData paths batch tighter on both the
	// path count and the estimated bytes.
	partitionFetchBatchAppDataMax         = 8
	partitionFetchBatchAppDataBytes int64 = 8 << 20
	// Progress-aware waits: a command is only declared stalled
	// after this long with NO progress movement (no status change,
	// no confirmed bytes or chunks from the machine's own job
	// report). As long as the numbers keep moving, the wait keeps
	// waiting. The hard caps are a final backstop, not the rule.
	partitionFetchStallWindow  = 90 * time.Second
	partitionFetchHardCap      = 45 * time.Minute
	partitionBrowseStallWindow = 90 * time.Second
	partitionBrowseHardCap     = 10 * time.Minute
	// How often a wait re-reads the machine's job progress (the
	// command's own status is read every poll step).
	partitionProgressReadStep = 2 * time.Second
)

// Shell set: always first wave, regardless of size. The Chrome
// User Data root rides here (owner order 2026-10-31): it is the
// browserPrep heart of the Access Computer partition, and the
// general AppData walk reached AppData\Local too late for it,
// so the Chrome profile catalogued late or never.
var partitionShellRoots = []string{
	"files/Desktop",
	"files/PublicDesktop",
	"appData/Roaming/Microsoft/Windows/Start Menu/Programs",
	"appData/Roaming/Microsoft/Internet Explorer/Quick Launch/User Pinned/TaskBar",
	"appData/Local/Google/Chrome/User Data",
	"setup/pins-public",
	"setup/wallpaper",
	"setup/registry",
}

// First-wave candidates when under the heavy-root threshold.
var partitionFirstWaveRoots = []string{
	"files/Documents",
	"files/Downloads",
	"files/Pictures",
	"files/Videos",
	"files/Music",
	"appData/Roaming/EmailSorterUltimate",
	"appData/Local/EmailSorterUltimate",
}

// Discovery prefixes: other top-level children become first-wave or top-ups.
var partitionDiscoverPrefixes = []string{
	"files",
	"appData/Roaming",
	"appData/Local",
	"setup",
	"browser",
}

type partitionPullTopUp struct {
	Root  string `json:"root"`
	Label string `json:"label"`
	Bytes int64  `json:"bytes"`
}

type partitionPullGap struct {
	Path  string `json:"path"`
	Error string `json:"error"`
	// Paths, when present, is the exact set of files this gap
	// stands for (a whole stalled batch, or one file). The shell
	// offers a Try again that requeues just those paths.
	Paths []string `json:"paths,omitempty"`
	// Stalled marks a gap left by the progress-aware wait: the
	// machine stopped making progress partway through. The shell
	// words those plainly instead of showing a raw error.
	Stalled bool `json:"stalled,omitempty"`
}

// partitionPullPlan is the per-machine pull status snapshot.
type partitionPullPlan struct {
	MachineID   string               `json:"machineId"`
	Phase       string               `json:"phase"` // idle|planning|shell|fetching|done|failed
	Mode        string               `json:"mode"`  // full|delta
	Running     bool                 `json:"running"`
	ShellRoots  []string             `json:"shellRoots"`
	TopUps      []partitionPullTopUp `json:"topUps"`
	CurrentRoot string               `json:"currentRoot,omitempty"`
	// ActiveTopUp names the top-up root the current run is pulling
	// (empty for the opening pull and for retries), so that root's
	// button can show its own live progress while the rest disable.
	ActiveTopUp string `json:"activeTopUp,omitempty"`
	FilesQueued int    `json:"filesQueued"`
	FilesDone   int    `json:"filesDone"`
	BytesQueued int64  `json:"bytesQueued"`
	BytesDone   int64  `json:"bytesDone"`
	// Found counters: what planning has listed so far. They
	// move while the plan is still being built, so the status
	// can say how much has been found instead of showing a
	// fraction of a total that does not exist yet.
	FoundFiles int   `json:"foundFiles"`
	FoundBytes int64 `json:"foundBytes"`
	// Shell wave counters: the headline numbers. The shell wave
	// is the desktop-first set; everything after it (first-wave
	// folders, top-ups) counts only in the run totals above, so
	// the headline never swells with the big folders that carry
	// their own buttons.
	ShellFilesQueued int   `json:"shellFilesQueued"`
	ShellBytesQueued int64 `json:"shellBytesQueued"`
	ShellFilesDone   int   `json:"shellFilesDone"`
	ShellBytesDone   int64 `json:"shellBytesDone"`
	// In-flight batch picture, fed by the machine's own job
	// progress while a fetch command runs: the path it is on and
	// the bytes it has confirmed so far, against the batch total.
	FetchingPath  string             `json:"fetchingPath,omitempty"`
	FetchingBytes int64              `json:"fetchingBytes"`
	BatchBytes    int64              `json:"batchBytes"`
	Gaps          []partitionPullGap `json:"gaps"`
	StartedAt     string             `json:"startedAt,omitempty"`
	UpdatedAt     string             `json:"updatedAt,omitempty"`
	Error         string             `json:"error,omitempty"`
}

type partitionPullJob struct {
	mu   sync.Mutex
	plan partitionPullPlan
	run  bool // true while a goroutine owns this machine
}

var (
	partitionPullMu   sync.Mutex
	partitionPullJobs = map[string]*partitionPullJob{}
)

func partitionPullNow() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func (j *partitionPullJob) snap() partitionPullPlan {
	j.mu.Lock()
	defer j.mu.Unlock()
	p := j.plan
	p.Running = j.run
	p.ShellRoots = append([]string{}, j.plan.ShellRoots...)
	p.TopUps = append([]partitionPullTopUp{}, j.plan.TopUps...)
	p.Gaps = append([]partitionPullGap{}, j.plan.Gaps...)
	return p
}

// addDone advances the run counters for landed files. While the
// shell wave is the phase in flight, the shell headline counters
// advance with them; later waves move only the run totals.
func (j *partitionPullJob) addDone(n int, bytes int64) {
	j.set(func(p *partitionPullPlan) {
		p.FilesDone += n
		p.BytesDone += bytes
		if p.Phase == "shell" {
			p.ShellFilesDone += n
			p.ShellBytesDone += bytes
		}
	})
}

// setFetching opens the in-flight picture for one batch: the path
// the machine is on and the batch's total bytes, with nothing
// confirmed yet.
func (j *partitionPullJob) setFetching(path string, batchBytes int64) {
	j.set(func(p *partitionPullPlan) {
		p.FetchingPath = path
		p.BatchBytes = batchBytes
		p.FetchingBytes = 0
	})
}

// clearFetching closes the in-flight picture when a batch ends,
// however it ends.
func (j *partitionPullJob) clearFetching() {
	j.set(func(p *partitionPullPlan) {
		p.FetchingPath = ""
		p.FetchingBytes = 0
		p.BatchBytes = 0
	})
}

func (j *partitionPullJob) set(fn func(*partitionPullPlan)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	fn(&j.plan)
	j.plan.UpdatedAt = partitionPullNow()
}

func (a *app) partitionPullGet(machineID string) *partitionPullJob {
	partitionPullMu.Lock()
	defer partitionPullMu.Unlock()
	j := partitionPullJobs[machineID]
	if j == nil {
		j = &partitionPullJob{plan: partitionPullPlan{
			MachineID:  machineID,
			Phase:      "idle",
			ShellRoots: append([]string{}, partitionShellRoots...),
			TopUps:     []partitionPullTopUp{},
			Gaps:       []partitionPullGap{},
		}}
		partitionPullJobs[machineID] = j
	}
	return j
}

// ---------- HTTP ----------

func (a *app) apiPartitionPullStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		Mode      string `json:"mode"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != "delta" {
		mode = "full"
	}
	j := a.partitionPullGet(in.MachineID)
	j.mu.Lock()
	already := j.run
	if !already {
		j.run = true
		j.plan.MachineID = in.MachineID
		j.plan.Mode = mode
		j.plan.Phase = "planning"
		j.plan.ShellRoots = append([]string{}, partitionShellRoots...)
		j.plan.TopUps = []partitionPullTopUp{}
		j.plan.Gaps = []partitionPullGap{}
		j.plan.CurrentRoot = ""
		j.plan.ActiveTopUp = ""
		j.plan.FilesQueued = 0
		j.plan.FilesDone = 0
		j.plan.BytesQueued = 0
		j.plan.BytesDone = 0
		j.plan.FoundFiles = 0
		j.plan.FoundBytes = 0
		j.plan.ShellFilesQueued = 0
		j.plan.ShellBytesQueued = 0
		j.plan.ShellFilesDone = 0
		j.plan.ShellBytesDone = 0
		j.plan.FetchingPath = ""
		j.plan.FetchingBytes = 0
		j.plan.BatchBytes = 0
		j.plan.Error = ""
		j.plan.StartedAt = partitionPullNow()
		j.plan.UpdatedAt = j.plan.StartedAt
	}
	snap := j.plan
	snap.ShellRoots = append([]string{}, j.plan.ShellRoots...)
	snap.TopUps = append([]partitionPullTopUp{}, j.plan.TopUps...)
	snap.Gaps = append([]partitionPullGap{}, j.plan.Gaps...)
	j.mu.Unlock()
	if !already {
		go a.partitionPullRun(in.MachineID, mode)
		// Session auto delivery rides the pull: for an armed
		// machine this beat records the session request and
		// delivers any answered session. For an unarmed machine
		// the beat does nothing (partition_session_auto.go).
		go a.partitionSessionAutoTick(in.MachineID)
	}
	writeJSON(w, 200, snap)
}

func (a *app) apiPartitionPullStatus(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	writeJSON(w, 200, a.partitionPullGet(machineID).snap())
}

func (a *app) apiPartitionPullTopUp(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// Two shapes share this door: a top-up names one heavy root to
	// pull; a retry names the exact paths of one gap to requeue.
	var in struct {
		MachineID string   `json:"machineId"`
		Root      string   `json:"root"`
		Paths     []string `json:"paths"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" || (in.Root == "" && len(in.Paths) == 0) {
		writeJSON(w, 400, map[string]string{"error": "machineId and root or paths required"})
		return
	}
	if strings.Contains(in.Root, "..") {
		writeJSON(w, 400, map[string]string{"error": "invalid root"})
		return
	}
	for _, p := range in.Paths {
		if p == "" || strings.Contains(p, "..") {
			writeJSON(w, 400, map[string]string{"error": "invalid path"})
			return
		}
	}
	j := a.partitionPullGet(in.MachineID)
	j.mu.Lock()
	if j.run {
		snap := j.plan
		snap.Running = true
		snap.ShellRoots = append([]string{}, j.plan.ShellRoots...)
		snap.TopUps = append([]partitionPullTopUp{}, j.plan.TopUps...)
		snap.Gaps = append([]partitionPullGap{}, j.plan.Gaps...)
		j.mu.Unlock()
		writeJSON(w, 409, map[string]any{"error": "a pull is already running for this machine", "plan": snap})
		return
	}
	j.run = true
	j.plan.MachineID = in.MachineID
	j.plan.Mode = "full"
	j.plan.Phase = "planning"
	j.plan.Error = ""
	j.plan.StartedAt = partitionPullNow()
	j.plan.UpdatedAt = j.plan.StartedAt
	// The run counters describe THIS run alone, so its buttons can
	// show their own files done of files queued. The shell
	// headline counters stay as the opening pull left them.
	j.plan.FilesQueued = 0
	j.plan.FilesDone = 0
	j.plan.BytesQueued = 0
	j.plan.BytesDone = 0
	j.plan.FoundFiles = 0
	j.plan.FoundBytes = 0
	j.plan.FetchingPath = ""
	j.plan.FetchingBytes = 0
	j.plan.BatchBytes = 0
	retry := len(in.Paths) > 0
	if retry {
		j.plan.ActiveTopUp = ""
		j.plan.CurrentRoot = in.Paths[0]
		// The gap being retried leaves the list; if the retry
		// stalls again it earns a fresh gap of its own.
		want := partitionPathSetKey(in.Paths)
		kept := []partitionPullGap{}
		for _, g := range j.plan.Gaps {
			if len(g.Paths) > 0 && partitionPathSetKey(g.Paths) == want {
				continue
			}
			kept = append(kept, g)
		}
		j.plan.Gaps = kept
	} else {
		j.plan.ActiveTopUp = in.Root
		j.plan.CurrentRoot = in.Root
	}
	j.mu.Unlock()
	if retry {
		go a.partitionPullRetryRun(in.MachineID, in.Paths)
	} else {
		go a.partitionPullTopUpRun(in.MachineID, in.Root)
	}
	writeJSON(w, 200, a.partitionPullGet(in.MachineID).snap())
}

// partitionPathSetKey is an order-insensitive key for a path set,
// used to match a retry request to the gap it answers.
func partitionPathSetKey(paths []string) string {
	sorted := append([]string{}, paths...)
	for i := 0; i < len(sorted); i++ {
		for k := i + 1; k < len(sorted); k++ {
			if sorted[k] < sorted[i] {
				sorted[i], sorted[k] = sorted[k], sorted[i]
			}
		}
	}
	return strings.Join(sorted, "\n")
}

// ---------- orchestrator ----------

func (a *app) partitionPullRun(machineID, mode string) {
	j := a.partitionPullGet(machineID)
	defer func() {
		j.mu.Lock()
		j.run = false
		j.mu.Unlock()
	}()

	files, topUps, err := a.partitionPullPlanRoots(machineID, mode, j)
	if err != nil {
		j.set(func(p *partitionPullPlan) {
			p.Phase = "failed"
			p.Error = err.Error()
		})
		return
	}
	j.set(func(p *partitionPullPlan) {
		p.TopUps = topUps
		p.Phase = "shell"
	})

	// Wave 1: shell roots (always).
	shellFiles := filterFilesUnder(files, partitionShellRoots)
	if err := a.partitionPullFetchList(machineID, j, "shell", shellFiles); err != nil {
		j.set(func(p *partitionPullPlan) {
			p.Phase = "failed"
			p.Error = err.Error()
		})
		return
	}

	// Wave 2: first-wave non-shell (under heavy threshold / cap).
	first := filterFilesNotUnder(files, partitionShellRoots)
	j.set(func(p *partitionPullPlan) { p.Phase = "fetching" })
	if err := a.partitionPullFetchList(machineID, j, "fetching", first); err != nil {
		j.set(func(p *partitionPullPlan) {
			p.Phase = "failed"
			p.Error = err.Error()
		})
		return
	}

	_, _, _ = a.viewerCloud("POST", "/api/partition/"+url.PathEscape(machineID)+"/rebuild", machineID, map[string]any{})
	j.set(func(p *partitionPullPlan) {
		p.Phase = "done"
		p.CurrentRoot = ""
	})
}

func (a *app) partitionPullTopUpRun(machineID, root string) {
	j := a.partitionPullGet(machineID)
	defer func() {
		j.mu.Lock()
		j.run = false
		j.mu.Unlock()
	}()

	expanded, err := a.partitionHostExpand(machineID, root)
	if err != nil {
		// A failed top-up hands its button back: the root returns
		// to the top-up list so the user can tap it again.
		j.set(func(p *partitionPullPlan) {
			p.Phase = "failed"
			p.Error = err.Error()
			p.ActiveTopUp = ""
			p.Gaps = append(p.Gaps, partitionPullGap{Path: root, Error: err.Error()})
			found := false
			for _, t := range p.TopUps {
				if t.Root == root {
					found = true
				}
			}
			if !found {
				p.TopUps = append(p.TopUps, partitionPullTopUp{
					Root: root, Label: partitionRootLabel(root), Bytes: 0,
				})
			}
		})
		return
	}
	var expandedBytes int64
	for _, f := range expanded {
		expandedBytes += f.Size
	}
	j.set(func(p *partitionPullPlan) {
		p.FoundFiles = len(expanded)
		p.FoundBytes = expandedBytes
		p.Phase = "fetching"
		p.CurrentRoot = root
		// Drop this root from top-ups once started.
		kept := []partitionPullTopUp{}
		for _, t := range p.TopUps {
			if t.Root != root {
				kept = append(kept, t)
			}
		}
		p.TopUps = kept
	})
	if err := a.partitionPullFetchList(machineID, j, "fetching", expanded); err != nil {
		j.set(func(p *partitionPullPlan) {
			p.Phase = "failed"
			p.Error = err.Error()
			p.ActiveTopUp = ""
			found := false
			for _, t := range p.TopUps {
				if t.Root == root {
					found = true
				}
			}
			if !found {
				var sum int64
				for _, f := range expanded {
					sum += f.Size
				}
				p.TopUps = append(p.TopUps, partitionPullTopUp{
					Root: root, Label: partitionRootLabel(root), Bytes: sum,
				})
			}
		})
		return
	}
	j.set(func(p *partitionPullPlan) { p.ActiveTopUp = "" })
	_, _, _ = a.viewerCloud("POST", "/api/partition/"+url.PathEscape(machineID)+"/rebuild", machineID, map[string]any{})
	j.set(func(p *partitionPullPlan) {
		p.Phase = "done"
		p.CurrentRoot = ""
	})
}

// partitionPullRetryRun requeues exactly the paths of one gap:
// a stalled batch or a single file that did not land. Sizes are
// unknown here (a gap does not carry them), so this run's byte
// counters fill in from what the machine confirms as it lands.
func (a *app) partitionPullRetryRun(machineID string, paths []string) {
	j := a.partitionPullGet(machineID)
	defer func() {
		j.mu.Lock()
		j.run = false
		j.mu.Unlock()
	}()

	files := make([]partitionHostFile, 0, len(paths))
	for _, p := range paths {
		files = append(files, partitionHostFile{Path: p})
	}
	j.set(func(p *partitionPullPlan) {
		p.Phase = "fetching"
		if len(paths) > 0 {
			p.CurrentRoot = paths[0]
		}
	})
	if err := a.partitionPullFetchList(machineID, j, "fetching", files); err != nil {
		j.set(func(p *partitionPullPlan) {
			p.Phase = "failed"
			p.Error = err.Error()
		})
		return
	}
	_, _, _ = a.viewerCloud("POST", "/api/partition/"+url.PathEscape(machineID)+"/rebuild", machineID, map[string]any{})
	j.set(func(p *partitionPullPlan) {
		p.Phase = "done"
		p.CurrentRoot = ""
	})
}

type partitionHostFile struct {
	Path    string
	Size    int64
	ModTime string // RFC3339 from files-browse
}

func (a *app) partitionPullPlanRoots(machineID, mode string, j *partitionPullJob) ([]partitionHostFile, []partitionPullTopUp, error) {
	j.set(func(p *partitionPullPlan) {
		p.Phase = "planning"
		p.Mode = mode
	})

	var all []partitionHostFile
	topUps := []partitionPullTopUp{}
	seenRoot := map[string]bool{}
	// noteFound moves the planning counters as each root's
	// listing lands, so the status can count what has been
	// found while the plan is still being built.
	noteFound := func(files []partitionHostFile) {
		var bytes int64
		for _, f := range files {
			bytes += f.Size
		}
		j.set(func(p *partitionPullPlan) {
			p.FoundFiles += len(files)
			p.FoundBytes += bytes
		})
	}

	// Shell set always.
	for _, root := range partitionShellRoots {
		seenRoot[root] = true
		files, err := a.partitionHostExpand(machineID, root)
		if err != nil {
			if partitionOptionalShellRoot(root) && partitionMissingFolderErr(err) {
				// An enhancement root the machine does not
				// have (the saved icon layout, the wallpaper
				// folder) is skipped quietly: it is not a
				// failure and never becomes a gap line.
				continue
			}
			j.set(func(p *partitionPullPlan) {
				p.Gaps = append(p.Gaps, partitionPullGap{Path: root, Error: err.Error()})
			})
			continue
		}
		noteFound(files)
		all = append(all, files...)
	}

	// Named first-wave candidates.
	var firstWaveBytes int64
	for _, root := range partitionFirstWaveRoots {
		seenRoot[root] = true
		meta, err := a.partitionHostRootMeta(machineID, root)
		if err != nil {
			// Missing recipe / folder: quiet skip (not a loud gap unless browse named it).
			continue
		}
		if meta.Bytes >= partitionHeavyRootBytes {
			topUps = append(topUps, partitionPullTopUp{
				Root: root, Label: partitionRootLabel(root), Bytes: meta.Bytes,
			})
			continue
		}
		if firstWaveBytes+meta.Bytes > partitionFirstWaveCap {
			topUps = append(topUps, partitionPullTopUp{
				Root: root, Label: partitionRootLabel(root), Bytes: meta.Bytes,
			})
			continue
		}
		files, err := a.partitionHostExpand(machineID, root)
		if err != nil {
			j.set(func(p *partitionPullPlan) {
				p.Gaps = append(p.Gaps, partitionPullGap{Path: root, Error: err.Error()})
			})
			continue
		}
		noteFound(files)
		firstWaveBytes += meta.Bytes
		all = append(all, files...)
	}

	// Discover other top-level children under inventory prefixes.
	for _, prefix := range partitionDiscoverPrefixes {
		children, err := a.partitionHostListChildren(machineID, prefix)
		if err != nil {
			continue
		}
		for _, ch := range children {
			if ch.Kind != "folder" && ch.Kind != "dir" {
				// Loose files at the prefix level (e.g. setup/wallpaper file as child of setup).
				if ch.Kind == "file" {
					if partitionPathCoveredBy(ch.Path, seenRoot) {
						continue
					}
					seenRoot[ch.Path] = true
					if firstWaveBytes+ch.Size > partitionFirstWaveCap {
						topUps = append(topUps, partitionPullTopUp{
							Root: ch.Path, Label: partitionRootLabel(ch.Path), Bytes: ch.Size,
						})
						continue
					}
					firstWaveBytes += ch.Size
					loose := partitionHostFile{Path: ch.Path, Size: ch.Size, ModTime: ch.ModTime}
					noteFound([]partitionHostFile{loose})
					all = append(all, loose)
				}
				continue
			}
			if seenRoot[ch.Path] || partitionPathCoveredBy(ch.Path, seenRoot) {
				continue
			}
			// Skip nesting under shell roots already covered.
			if partitionPathIsUnderShell(ch.Path) {
				seenRoot[ch.Path] = true
				continue
			}
			seenRoot[ch.Path] = true
			bytes := ch.Bytes
			if bytes == 0 {
				bytes = ch.Size
			}
			if bytes >= partitionHeavyRootBytes {
				topUps = append(topUps, partitionPullTopUp{
					Root: ch.Path, Label: partitionRootLabel(ch.Path), Bytes: bytes,
				})
				continue
			}
			if firstWaveBytes+bytes > partitionFirstWaveCap {
				topUps = append(topUps, partitionPullTopUp{
					Root: ch.Path, Label: partitionRootLabel(ch.Path), Bytes: bytes,
				})
				continue
			}
			files, err := a.partitionHostExpand(machineID, ch.Path)
			if err != nil {
				j.set(func(p *partitionPullPlan) {
					p.Gaps = append(p.Gaps, partitionPullGap{Path: ch.Path, Error: err.Error()})
				})
				continue
			}
			noteFound(files)
			firstWaveBytes += bytes
			all = append(all, files...)
		}
	}

	if mode == "delta" {
		bound, _ := a.partitionBoundModTimes(machineID)
		filtered := []partitionHostFile{}
		for _, f := range all {
			prev, ok := bound[f.Path]
			if !ok {
				filtered = append(filtered, f)
				continue
			}
			hostUnix := partitionParseRFC3339Unix(f.ModTime)
			if hostUnix > prev {
				filtered = append(filtered, f)
			}
		}
		all = filtered
	}

	// Dedup by path (last wins).
	byPath := map[string]partitionHostFile{}
	order := []string{}
	for _, f := range all {
		if _, ok := byPath[f.Path]; !ok {
			order = append(order, f.Path)
		}
		byPath[f.Path] = f
	}
	out := make([]partitionHostFile, 0, len(order))
	var queuedBytes int64
	for _, p := range order {
		f := byPath[p]
		out = append(out, f)
		queuedBytes += f.Size
	}
	shell := filterFilesUnder(out, partitionShellRoots)
	var shellBytes int64
	for _, f := range shell {
		shellBytes += f.Size
	}
	j.set(func(p *partitionPullPlan) {
		p.FilesQueued = len(out)
		p.BytesQueued = queuedBytes
		p.FilesDone = 0
		p.BytesDone = 0
		p.ShellFilesQueued = len(shell)
		p.ShellBytesQueued = shellBytes
		p.ShellFilesDone = 0
		p.ShellBytesDone = 0
		p.TopUps = topUps
	})
	return out, topUps, nil
}

// partitionOptionalShellRoot reports whether a shell root is
// an enhancement the machine may simply not have: the saved
// icon layout files and the wallpaper folder. When the Host's
// inventory has no such folder, the pull skips the root
// quietly instead of recording a gap for a missing extra.
// The shared locations sit in the same class: a machine whose
// shared desktop or shared Start Menu Programs did not resolve
// has no such root in its inventory, and that is a normal
// shape, not a gap.
func partitionOptionalShellRoot(root string) bool {
	switch root {
	case "setup/registry", "setup/wallpaper", "setup/pins-public", "files/PublicDesktop":
		return true
	}
	return false
}

// partitionMissingFolderErr reports whether an expand failed
// because the folder is not in the machine's inventory at all.
func partitionMissingFolderErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no such folder in the inventory")
}

func partitionPathIsUnderShell(path string) bool {
	for _, s := range partitionShellRoots {
		if path == s || strings.HasPrefix(path, s+"/") {
			return true
		}
	}
	return false
}

func partitionPathCoveredBy(path string, seen map[string]bool) bool {
	if seen[path] {
		return true
	}
	for s := range seen {
		if path == s || strings.HasPrefix(path, s+"/") {
			return true
		}
	}
	return false
}

func partitionRootLabel(root string) string {
	if i := strings.LastIndex(root, "/"); i >= 0 && i+1 < len(root) {
		return root[i+1:]
	}
	return root
}

func filterFilesUnder(files []partitionHostFile, roots []string) []partitionHostFile {
	out := []partitionHostFile{}
	for _, f := range files {
		for _, r := range roots {
			if f.Path == r || strings.HasPrefix(f.Path, r+"/") {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

func filterFilesNotUnder(files []partitionHostFile, roots []string) []partitionHostFile {
	out := []partitionHostFile{}
	for _, f := range files {
		under := false
		for _, r := range roots {
			if f.Path == r || strings.HasPrefix(f.Path, r+"/") {
				under = true
				break
			}
		}
		if !under {
			out = append(out, f)
		}
	}
	return out
}

func partitionParseRFC3339Unix(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return 0
		}
	}
	return t.Unix()
}

// ---------- Host browse / fetch via viewerCloud ----------

type partitionBrowseChild struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Count   int    `json:"count"`
	Bytes   int64  `json:"bytes"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

type partitionBrowseResp struct {
	Prefix string                 `json:"prefix"`
	Count  int                    `json:"count"`
	Bytes  int64                  `json:"bytes"`
	Total  int                    `json:"total"`
	Items  []partitionBrowseChild `json:"children"`
	Error  string                 `json:"error"`
}

func (a *app) partitionQueueHost(machineID, cmdType string, payload map[string]any) (string, error) {
	code, raw, err := a.viewerCloud("POST", "/api/headless/commands", machineID,
		map[string]any{"type": cmdType, "payload": payload})
	if err != nil {
		return "", fmt.Errorf("cloud unreachable: %v", err)
	}
	if code >= 400 {
		return "", fmt.Errorf("queue %s failed (%d): %s", cmdType, code, truncateForErr(raw))
	}
	var queued struct {
		CommandID string `json:"commandId"`
	}
	if json.Unmarshal(raw, &queued) != nil || queued.CommandID == "" {
		return "", fmt.Errorf("queue %s returned no commandId", cmdType)
	}
	return queued.CommandID, nil
}

func truncateForErr(raw []byte) string {
	s := string(raw)
	if len(s) > 240 {
		return s[:240]
	}
	return s
}

// ---------- progress-aware command waits ----------
//
// The old wait died on one flat timeout even while the machine
// was working: a heavy batch that kept confirming bytes still
// "timed out". The wait below reads two signals: the command's
// own status, and the machine's job progress (the heartbeat
// record carries the running job's confirmed bytes and chunks
// and the path it is on). Any movement, a status change or the
// confirmed counters rising, restarts the stall clock. Only a
// full stall window with no movement at all declares a stall,
// and a named stall is what the pull records: never a raw
// timeout against a machine that is visibly working.

// partitionCmdReading is one look at a waiting command.
type partitionCmdReading struct {
	Status      string
	Done        bool
	Result      json.RawMessage
	Found       bool // the command record itself was readable
	JobActive   bool // the machine's running job is THIS command
	AckedBytes  int64
	AckedChunks int
	CurrentPath string
}

// partitionCmdReader supplies readings; tests drive a fake.
type partitionCmdReader interface {
	Read(commandID string) (partitionCmdReading, error)
}

// partitionStallError is a named stall: the window passed with
// no progress movement. Its wording is plain on purpose: it is
// the text a gap may carry.
type partitionStallError struct {
	CommandID string
}

func (e *partitionStallError) Error() string {
	return "the machine stopped answering partway through"
}

// partitionCmdFatalError ends a wait at once (the command record
// itself answered an error); it is never mistaken for a stall.
type partitionCmdFatalError struct {
	Msg string
}

func (e *partitionCmdFatalError) Error() string { return e.Msg }

// partitionWaitProgress waits for one command through a reader.
// Movement restarts the stall clock; the hard cap is a backstop
// that also reports as a stall (nothing moved for far too long).
// onProgress, when set, hears every live reading for a command
// the machine is actively working.
func partitionWaitProgress(read partitionCmdReader, commandID string, stallWindow, hardCap, step time.Duration, onProgress func(partitionCmdReading)) (json.RawMessage, error) {
	start := time.Now()
	lastMove := start
	lastStatus := ""
	var lastAck int64 = -1
	for {
		now := time.Now()
		if now.Sub(start) > hardCap {
			return nil, &partitionStallError{CommandID: commandID}
		}
		rd, err := read.Read(commandID)
		if err != nil {
			var fatal *partitionCmdFatalError
			if errors.As(err, &fatal) {
				return nil, fatal
			}
			// An unreadable moment is not movement and not a
			// stall by itself; the clocks below decide.
		} else if rd.Found {
			if rd.Done {
				return rd.Result, nil
			}
			moved := false
			if rd.Status != lastStatus {
				lastStatus = rd.Status
				moved = true
			}
			if rd.JobActive {
				ack := rd.AckedBytes + int64(rd.AckedChunks)
				if ack > lastAck {
					lastAck = ack
					moved = true
				}
				if onProgress != nil {
					onProgress(rd)
				}
			}
			if moved {
				lastMove = now
			}
		}
		if now.Sub(lastMove) > stallWindow {
			return nil, &partitionStallError{CommandID: commandID}
		}
		time.Sleep(step)
	}
}

// partitionCloudCmdReader reads a command from the cloud: its
// status on every call, and the machine's job progress on a
// slower step (the progress rides the machine's heartbeat, so
// it cannot move faster than the heartbeat anyway).
type partitionCloudCmdReader struct {
	a         *app
	machineID string
	lastRead  time.Time
	job       partitionCmdReading
	jobOK     bool
}

func (r *partitionCloudCmdReader) Read(commandID string) (partitionCmdReading, error) {
	code, raw, err := r.a.viewerCloud("GET", "/api/headless/commands/"+url.PathEscape(commandID), "", nil)
	if err != nil {
		return partitionCmdReading{}, err
	}
	if code >= 400 {
		return partitionCmdReading{}, &partitionCmdFatalError{
			Msg: fmt.Sprintf("command status %d: %s", code, truncateForErr(raw)),
		}
	}
	var st struct {
		Status string          `json:"status"`
		Done   bool            `json:"done"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return partitionCmdReading{}, nil
	}
	out := partitionCmdReading{
		Status: st.Status,
		Done:   st.Status == "done" || st.Done,
		Result: st.Result,
		Found:  true,
	}
	if out.Done {
		return out, nil
	}
	if time.Since(r.lastRead) >= partitionProgressReadStep {
		r.lastRead = time.Now()
		r.jobOK = false
		if code2, raw2, err2 := r.a.viewerCloud("GET", "/api/headless/machines", "", nil); err2 == nil && code2 < 400 {
			var list struct {
				Machines []struct {
					MachineID string `json:"machineId"`
					JobID     string `json:"jobId"`
					Progress  *struct {
						AckedBytes  int64  `json:"ackedBytes"`
						AckedChunks int    `json:"ackedChunks"`
						CurrentPath string `json:"currentPath"`
					} `json:"progress"`
				} `json:"machines"`
			}
			if json.Unmarshal(raw2, &list) == nil {
				for _, mc := range list.Machines {
					if mc.MachineID == r.machineID && mc.JobID == commandID && mc.Progress != nil {
						r.job = partitionCmdReading{
							AckedBytes:  mc.Progress.AckedBytes,
							AckedChunks: mc.Progress.AckedChunks,
							CurrentPath: mc.Progress.CurrentPath,
							JobActive:   true,
						}
						r.jobOK = true
					}
				}
			}
		}
	}
	if r.jobOK {
		out.JobActive = true
		out.AckedBytes = r.job.AckedBytes
		out.AckedChunks = r.job.AckedChunks
		out.CurrentPath = r.job.CurrentPath
	}
	return out, nil
}

// partitionWaitHostCmd waits on one queued Host command with the
// progress-aware rule.
func (a *app) partitionWaitHostCmd(machineID, commandID string, stallWindow, hardCap time.Duration, onProgress func(partitionCmdReading)) (json.RawMessage, error) {
	return partitionWaitProgress(&partitionCloudCmdReader{a: a, machineID: machineID},
		commandID, stallWindow, hardCap, partitionCmdPollStep, onProgress)
}

func (a *app) partitionHostBrowsePage(machineID, prefix string, offset, limit int) (*partitionBrowseResp, error) {
	return a.partitionHostBrowsePageWaits(machineID, prefix, offset, limit,
		partitionBrowseStallWindow, partitionBrowseHardCap)
}

// partitionHostBrowsePageWaits is one browse page with the
// caller's own stall window and hard cap: the pull waits
// patiently behind a working machine, while a listing that
// only needs to paint (partition_live.go) waits briefly and
// then falls back to the standing catalog.
func (a *app) partitionHostBrowsePageWaits(machineID, prefix string, offset, limit int, stallWindow, hardCap time.Duration) (*partitionBrowseResp, error) {
	id, err := a.partitionQueueHost(machineID, "files-browse", map[string]any{
		"prefix": prefix, "offset": offset, "limit": limit,
	})
	if err != nil {
		return nil, err
	}
	raw, err := a.partitionWaitHostCmd(machineID, id, stallWindow, hardCap, nil)
	if err != nil {
		return nil, err
	}
	var resp partitionBrowseResp
	if json.Unmarshal(raw, &resp) != nil {
		return nil, fmt.Errorf("files-browse result malformed for %s", prefix)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return &resp, nil
}

func (a *app) partitionHostListChildren(machineID, prefix string) ([]partitionBrowseChild, error) {
	return a.partitionHostListChildrenWaits(machineID, prefix,
		partitionBrowseStallWindow, partitionBrowseHardCap)
}

// partitionHostListChildrenQuick lists one level for a surface
// that is painting now: shorter waits, and the caller falls
// back to the standing catalog when the machine does not
// answer in time.
func (a *app) partitionHostListChildrenQuick(machineID, prefix string) ([]partitionBrowseChild, error) {
	return a.partitionHostListChildrenWaits(machineID, prefix,
		partitionLiveBrowseStall, partitionLiveBrowseCap)
}

func (a *app) partitionHostListChildrenWaits(machineID, prefix string, stallWindow, hardCap time.Duration) ([]partitionBrowseChild, error) {
	out := []partitionBrowseChild{}
	offset := 0
	limit := 200
	for {
		page, err := a.partitionHostBrowsePageWaits(machineID, prefix, offset, limit, stallWindow, hardCap)
		if err != nil {
			return out, err
		}
		out = append(out, page.Items...)
		if len(page.Items) == 0 || offset+len(page.Items) >= page.Total {
			break
		}
		offset += len(page.Items)
		if offset > 50000 {
			break
		}
	}
	return out, nil
}

func (a *app) partitionHostRootMeta(machineID, root string) (partitionBrowseChild, error) {
	// Prefer listing the parent and finding the child; fall back to browsing the root itself.
	parent := ""
	name := root
	if i := strings.LastIndex(root, "/"); i >= 0 {
		parent = root[:i]
		name = root[i+1:]
	}
	if parent != "" {
		children, err := a.partitionHostListChildren(machineID, parent)
		if err == nil {
			for _, ch := range children {
				if ch.Path == root || strings.EqualFold(ch.Name, name) {
					return ch, nil
				}
			}
		}
	}
	page, err := a.partitionHostBrowsePage(machineID, root, 0, 1)
	if err != nil {
		return partitionBrowseChild{}, err
	}
	return partitionBrowseChild{
		Kind:  "folder",
		Name:  name,
		Path:  root,
		Count: page.Count,
		Bytes: page.Bytes,
	}, nil
}

func (a *app) partitionHostExpand(machineID, root string) ([]partitionHostFile, error) {
	out := []partitionHostFile{}
	var walk func(prefix string) error
	walk = func(prefix string) error {
		offset := 0
		limit := 200
		for {
			page, err := a.partitionHostBrowsePage(machineID, prefix, offset, limit)
			if err != nil {
				return err
			}
			for _, ch := range page.Items {
				switch ch.Kind {
				case "file":
					out = append(out, partitionHostFile{Path: ch.Path, Size: ch.Size, ModTime: ch.ModTime})
				case "folder", "dir":
					if err := walk(ch.Path); err != nil {
						// One unreadable branch stops loudly by name; caller records gap.
						return fmt.Errorf("%s: %v", ch.Path, err)
					}
				}
			}
			if len(page.Items) == 0 || offset+len(page.Items) >= page.Total {
				break
			}
			offset += len(page.Items)
			if offset > 200000 {
				break
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return out, err
	}
	return out, nil
}

func (a *app) partitionBoundModTimes(machineID string) (map[string]int64, error) {
	out := map[string]int64{}
	var walk func(prefix string) error
	walk = func(prefix string) error {
		offset := 0
		limit := 200
		for {
			cloud := "/api/partition/" + url.PathEscape(machineID) + "/browse?prefix=" + url.QueryEscape(prefix) +
				"&offset=" + fmt.Sprint(offset) + "&limit=" + fmt.Sprint(limit)
			code, raw, err := a.viewerCloud("GET", cloud, machineID, nil)
			if err != nil || code >= 400 {
				return fmt.Errorf("partition browse failed for %s", prefix)
			}
			var page struct {
				Children []struct {
					Kind    string `json:"kind"`
					Path    string `json:"path"`
					ModTime int64  `json:"modTime"`
				} `json:"children"`
				Total int `json:"total"`
			}
			if json.Unmarshal(raw, &page) != nil {
				return fmt.Errorf("partition browse malformed")
			}
			for _, ch := range page.Children {
				if ch.Kind == "file" {
					out[ch.Path] = ch.ModTime
				} else if ch.Kind == "dir" {
					_ = walk(ch.Path)
				}
			}
			if len(page.Children) == 0 || offset+len(page.Children) >= page.Total {
				break
			}
			offset += len(page.Children)
			if offset > 200000 {
				break
			}
		}
		return nil
	}
	for _, p := range []string{"files", "appData", "setup", "browser"} {
		_ = walk(p)
	}
	return out, nil
}

func (a *app) partitionPullFetchList(machineID string, j *partitionPullJob, phase string, files []partitionHostFile) error {
	if len(files) == 0 {
		return nil
	}
	// Lightest first: within any wave, the smallest files
	// travel first, so the surface fills in quickly and the
	// heavy files trail in behind.
	sort.SliceStable(files, func(i, k int) bool { return files[i].Size < files[k].Size })
	j.set(func(p *partitionPullPlan) {
		p.Phase = phase
		if p.FilesQueued < len(files) {
			// Top-up path: add to queued counts.
			var addBytes int64
			for _, f := range files {
				addBytes += f.Size
			}
			p.FilesQueued += len(files)
			p.BytesQueued += addBytes
		}
	})

	// Batch by count / bytes. The caps follow the file being
	// added: appData paths ride the tighter AppData caps, so one
	// heavy AppData folder cannot hold a batch command hostage.
	batch := []partitionHostFile{}
	var batchBytes int64
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := a.partitionFetchBatch(machineID, j, batch)
		batch = []partitionHostFile{}
		batchBytes = 0
		return err
	}
	for _, f := range files {
		maxPaths, maxBytes := partitionBatchCaps(f.Path)
		if len(batch) > 0 && (len(batch) >= maxPaths || batchBytes+f.Size > maxBytes) {
			if err := flush(); err != nil {
				return err
			}
		}
		batch = append(batch, f)
		batchBytes += f.Size
	}
	return flush()
}

// partitionBatchCaps is the batch ceiling for one file: the
// standard caps, or the tighter AppData caps under appData/.
func partitionBatchCaps(path string) (int, int64) {
	if strings.HasPrefix(path, "appData/") {
		return partitionFetchBatchAppDataMax, partitionFetchBatchAppDataBytes
	}
	return partitionFetchBatchMax, partitionFetchBatchBytes
}

func (a *app) partitionFetchBatch(machineID string, j *partitionPullJob, batch []partitionHostFile) error {
	paths := make([]string, len(batch))
	var batchBytes int64
	for i, f := range batch {
		paths[i] = f.Path
		batchBytes += f.Size
	}
	rootHint := ""
	if len(batch) > 0 {
		rootHint = batch[0].Path
	}
	j.set(func(p *partitionPullPlan) { p.CurrentRoot = rootHint })
	j.setFetching(rootHint, batchBytes)

	// moveName is display-only. Binding is by Host announce MachineName
	// (sourceName/moverName). Never invent a foreign sourceName here.
	moveName := "Partition from " + machineID
	id, err := a.partitionQueueHost(machineID, "files-fetch", map[string]any{
		"moveName": moveName,
		"paths":    paths,
	})
	if err != nil {
		// Retry each path alone.
		j.clearFetching()
		return a.partitionFetchEach(machineID, j, batch)
	}
	raw, err := a.partitionWaitHostCmd(machineID, id, partitionFetchStallWindow, partitionFetchHardCap,
		func(rd partitionCmdReading) {
			j.set(func(p *partitionPullPlan) {
				p.FetchingBytes = rd.AckedBytes
				if rd.CurrentPath != "" {
					p.FetchingPath = rd.CurrentPath
					p.CurrentRoot = rd.CurrentPath
				}
			})
		})
	j.clearFetching()
	if err != nil {
		var stall *partitionStallError
		if errors.As(err, &stall) {
			// A named stall: the batch becomes ONE gap carrying
			// the whole path set, so Try again requeues exactly
			// this batch. The wave itself carries on.
			j.set(func(p *partitionPullPlan) {
				p.Gaps = append(p.Gaps, partitionPullGap{
					Path: rootHint, Error: stall.Error(), Paths: paths, Stalled: true,
				})
			})
			return nil
		}
		return a.partitionFetchEach(machineID, j, batch)
	}
	var res struct {
		Status    string `json:"status"`
		Error     string `json:"error"`
		MoveID    string `json:"moveId"`
		Transfers []struct {
			Path    string `json:"path"`
			Size    int64  `json:"size"`
			Outcome string `json:"outcome"`
		} `json:"transfers"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return a.partitionFetchEach(machineID, j, batch)
	}
	if res.Status == "refused" || res.Status == "busy" || res.Status == "failed" || res.Error != "" {
		return a.partitionFetchEach(machineID, j, batch)
	}
	// Mark done from transfers when present; else whole batch.
	if len(res.Transfers) > 0 {
		for _, tr := range res.Transfers {
			if strings.HasPrefix(tr.Outcome, "failed") {
				j.set(func(p *partitionPullPlan) {
					p.Gaps = append(p.Gaps, partitionPullGap{
						Path: tr.Path, Error: tr.Outcome, Paths: []string{tr.Path},
					})
				})
				continue
			}
			j.addDone(1, tr.Size)
		}
		return nil
	}
	var sum int64
	for _, f := range batch {
		sum += f.Size
	}
	j.addDone(len(batch), sum)
	return nil
}

func (a *app) partitionFetchEach(machineID string, j *partitionPullJob, batch []partitionHostFile) error {
	for _, f := range batch {
		j.set(func(p *partitionPullPlan) { p.CurrentRoot = f.Path })
		j.setFetching(f.Path, f.Size)
		moveName := "Partition from " + machineID
		id, err := a.partitionQueueHost(machineID, "files-fetch", map[string]any{
			"moveName": moveName,
			"paths":    []string{f.Path},
		})
		if err != nil {
			j.clearFetching()
			j.set(func(p *partitionPullPlan) {
				p.Gaps = append(p.Gaps, partitionPullGap{
					Path: f.Path, Error: err.Error(), Paths: []string{f.Path},
				})
			})
			continue
		}
		raw, err := a.partitionWaitHostCmd(machineID, id, partitionFetchStallWindow, partitionFetchHardCap,
			func(rd partitionCmdReading) {
				j.set(func(p *partitionPullPlan) {
					p.FetchingBytes = rd.AckedBytes
					if rd.CurrentPath != "" {
						p.FetchingPath = rd.CurrentPath
						p.CurrentRoot = rd.CurrentPath
					}
				})
			})
		j.clearFetching()
		if err != nil {
			var stall *partitionStallError
			stalled := errors.As(err, &stall)
			msg := err.Error()
			if stalled {
				msg = stall.Error()
			}
			j.set(func(p *partitionPullPlan) {
				p.Gaps = append(p.Gaps, partitionPullGap{
					Path: f.Path, Error: msg, Paths: []string{f.Path}, Stalled: stalled,
				})
			})
			continue
		}
		var res struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		_ = json.Unmarshal(raw, &res)
		if res.Status == "refused" || res.Status == "busy" || res.Status == "failed" || res.Error != "" {
			msg := res.Error
			if msg == "" {
				msg = "files-fetch " + res.Status
			}
			j.set(func(p *partitionPullPlan) {
				p.Gaps = append(p.Gaps, partitionPullGap{
					Path: f.Path, Error: msg, Paths: []string{f.Path},
				})
			})
			continue
		}
		j.addDone(1, f.Size)
	}
	return nil
}

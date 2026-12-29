package main

// THE PARTITION slice-1: Viewer-local helpers for the Partition door.
// Cloud partition-* APIs are thin account-authed proxies (same operator
// model as headless doors). Local endpoints materialise a document into
// a per-machine sandbox and open it with the OS default, and stage a
// recipe (Email Sorter Ultimate) with path repair. This file never
// queues Host commands itself; the live listings and the pull live in
// partition_live.go and partition_autopull.go.
//
// BASE: build stamp 202610281436, commit f987671.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"relayn-mover/internal/inventory"
)

// partitionSandboxRoot is <workdir>/relayn-partition/<machineId>/.
func (a *app) partitionSandboxRoot(machineID string) string {
	safe := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, machineID)
	if safe == "" {
		safe = "machine"
	}
	return filepath.Join("relayn-partition", safe)
}

// proxyPartitionCloud forwards one Partition cloud call with account auth.
func (a *app) proxyPartitionCloud(w http.ResponseWriter, method, cloudPath, machineID string, in any) {
	code, raw, err := a.viewerCloud(method, cloudPath, machineID, in)
	proxyCloudJSON(w, code, raw, err)
}

func (a *app) apiPartitionStatus(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	a.proxyPartitionCloud(w, "GET", "/api/partition/"+url.PathEscape(machineID)+"/status", machineID, nil)
}

func (a *app) apiPartitionRebuild(w http.ResponseWriter, r *http.Request) {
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
	a.proxyPartitionCloud(w, "POST", "/api/partition/"+url.PathEscape(in.MachineID)+"/rebuild", in.MachineID, map[string]any{})
}

func (a *app) apiPartitionBrowse(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	q := r.URL.Query()
	path := "/api/partition/" + url.PathEscape(machineID) + "/browse?prefix=" + url.QueryEscape(q.Get("prefix"))
	if v := q.Get("offset"); v != "" {
		path += "&offset=" + url.QueryEscape(v)
	}
	if v := q.Get("limit"); v != "" {
		path += "&limit=" + url.QueryEscape(v)
	}
	a.proxyPartitionCloud(w, "GET", path, machineID, nil)
}

// apiPartitionCatalogBrowse proxies catalog-only browse (ruling A).
// Used by Files when the machine is offline, and by Partition Explorer
// always. Never merges a live Host browse.
func (a *app) apiPartitionCatalogBrowse(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	q := r.URL.Query()
	path := "/api/partition/" + url.PathEscape(machineID) + "/catalog/browse?prefix=" + url.QueryEscape(q.Get("prefix"))
	if v := q.Get("offset"); v != "" {
		path += "&offset=" + url.QueryEscape(v)
	}
	if v := q.Get("limit"); v != "" {
		path += "&limit=" + url.QueryEscape(v)
	}
	a.proxyPartitionCloud(w, "GET", path, machineID, nil)
}

// apiPartitionSeederBump queues an on-demand front-of-queue request for
// one pack path. Viewer-local proxy only; cloud holds the plan.
// With express set, the cloud puts this one file ahead of every
// ordinary request: the caller is opening the file right now, so it
// is the next thing the machine sends. The file still lands in the
// same place as any other arrival; only the order changes.
func (a *app) apiPartitionSeederBump(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		Path      string `json:"path"`
		Express   bool   `json:"express"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" || in.Path == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId and path required"})
		return
	}
	if strings.Contains(in.Path, "..") {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	a.proxyPartitionCloud(w, "POST",
		"/api/partition/"+url.PathEscape(in.MachineID)+"/seeder/bump",
		in.MachineID, map[string]any{"path": in.Path, "express": in.Express})
}

// apiPartitionProbeNow is the Backup door's Check now: it asks the
// server to run its new-file check for this machine at once,
// instead of waiting for the scheduled pass. Viewer-local proxy
// only; the server holds the checker and its fences. The cloud
// answer ({machineId, probe}) passes straight through.
func (a *app) apiPartitionProbeNow(w http.ResponseWriter, r *http.Request) {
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
	a.proxyPartitionCloud(w, "POST",
		"/api/partition/"+url.PathEscape(in.MachineID)+"/probe",
		in.MachineID, map[string]any{})
}

// apiPartitionBackupStatus merges the machine's catalog counts and
// its seeder plan into ONE Backup status shape for the Viewer:
// what is protected, what is still waiting, and when the machine
// was last checked. Both facts already live on the server; this
// handler only reads them (catalog + seeder plan) and folds them.
// A machine with no catalog yet is an honest empty state (zeros
// with empty:true), never an error: a fresh machine has simply
// not been checked yet. The seeder read is best effort: if it
// fails, the catalog facts still stand on their own.
func (a *app) apiPartitionBackupStatus(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	out := map[string]any{
		"machineId":      machineID,
		"protectedFiles": 0,
		"protectedBytes": int64(0),
		"waitingFiles":   0,
		"hostCatalogAt":  "",
		"revisedAt":      "",
		"seederState":    "",
		"pending":        0,
		"hostAwake":      false,
	}
	escID := url.PathEscape(machineID)
	code, raw, err := a.viewerCloud("GET", "/api/partition/"+escID+"/catalog", machineID, nil)
	catalogOK := false
	if err == nil && code < 400 {
		var cat struct {
			RevisedAt     string `json:"revisedAt"`
			HostCatalogAt string `json:"hostCatalogAt"`
			Counts        struct {
				Total     int `json:"total"`
				Available int `json:"available"`
				Seeding   int `json:"seeding"`
				Waiting   int `json:"waiting"`
			} `json:"counts"`
			Entries []struct {
				Size         int64  `json:"size"`
				Availability string `json:"availability"`
			} `json:"entries"`
		}
		if json.Unmarshal(raw, &cat) == nil {
			catalogOK = true
			var protectedBytes int64
			for _, e := range cat.Entries {
				if e.Availability == "available" {
					protectedBytes += e.Size
				}
			}
			out["protectedFiles"] = cat.Counts.Available
			out["protectedBytes"] = protectedBytes
			out["waitingFiles"] = cat.Counts.Seeding + cat.Counts.Waiting
			out["hostCatalogAt"] = cat.HostCatalogAt
			out["revisedAt"] = cat.RevisedAt
			if cat.Counts.Total == 0 {
				out["empty"] = true
			}
		}
	}
	if !catalogOK {
		out["empty"] = true
	}
	if code2, raw2, err2 := a.viewerCloud("GET", "/api/partition/"+escID+"/seeder", machineID, nil); err2 == nil && code2 < 400 {
		var plan struct {
			State     string `json:"state"`
			Pending   int    `json:"pending"`
			HostAwake bool   `json:"hostAwake"`
		}
		if json.Unmarshal(raw2, &plan) == nil {
			out["seederState"] = plan.State
			out["pending"] = plan.Pending
			out["hostAwake"] = plan.HostAwake
		}
	}
	writeJSON(w, 200, out)
}

// apiPartitionSmartKeep runs the Smart Keep scanner (smartkeep.go)
// over the machine's standing catalog and returns the flagged
// files with their reasons. Read only: scoring happens here in
// the Viewer over facts the cloud already holds, and the admin
// decides per file afterwards (Bring here / Keep in cloud ride
// the standing seeder bump and document open doors). A machine
// with no catalog yet returns an empty list, never an error.
func (a *app) apiPartitionSmartKeep(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	out := map[string]any{
		"machineId": machineID,
		"items":     []smartKeepItem{},
	}
	escID := url.PathEscape(machineID)
	code, raw, err := a.viewerCloud("GET", "/api/partition/"+escID+"/catalog", machineID, nil)
	if err == nil && code < 400 {
		var cat struct {
			Entries []smartKeepEntry `json:"entries"`
		}
		if json.Unmarshal(raw, &cat) == nil {
			out["items"] = scoreSmartKeep(cat.Entries, time.Now().UnixMilli())
		}
	}
	writeJSON(w, 200, out)
}

func (a *app) apiPartitionDocumentMeta(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	packPath := r.URL.Query().Get("path")
	if machineID == "" || packPath == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId and path required"})
		return
	}
	cloud := "/api/partition/" + url.PathEscape(machineID) + "/document?path=" + url.QueryEscape(packPath)
	a.proxyPartitionCloud(w, "GET", cloud, machineID, nil)
}

func (a *app) apiPartitionWallpaper(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	// Same well as Files: a sealed wallpaper answers at once,
	// and one that is only listed so far is already on its way
	// (partition_live.go asks for that one file early).
	out, err := a.partitionLiveWallpaper(machineID)
	if err != nil {
		a.proxyPartitionCloud(w, "GET", "/api/partition/"+url.PathEscape(machineID)+"/wallpaper", machineID, nil)
		return
	}
	writeJSON(w, 200, out)
}

// apiPartitionWallpaperImage serves the pulled wallpaper file itself so
// the Partition desktop paints the machine's real wallpaper. It
// materialises just that file's move into the sandbox (the same
// assembleMove call the document-open worker makes) and serves the
// local bytes. Fenced to setup/wallpaper/ paths: nothing else in the
// Partition can be read through this endpoint.
func (a *app) apiPartitionWallpaperImage(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	machineID := q.Get("machineId")
	moveID := q.Get("moveId")
	packPath := q.Get("path")
	if machineID == "" || moveID == "" || packPath == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId, moveId and path required"})
		return
	}
	if !strings.HasPrefix(packPath, "setup/wallpaper/") || strings.Contains(packPath, "..") {
		writeJSON(w, 400, map[string]string{"error": "invalid wallpaper path"})
		return
	}
	root := a.partitionSandboxRoot(machineID)
	_ = os.MkdirAll(root, 0o755)
	if _, err := a.assembleMove(moveID, root, "partition", "written", nil); err != nil {
		writeJSON(w, 502, map[string]string{"error": "wallpaper materialise failed"})
		return
	}
	local := filepath.Join(root, filepath.FromSlash(packPath))
	if _, err := os.Stat(local); err != nil {
		writeJSON(w, 404, map[string]string{"error": "wallpaper file missing after materialise"})
		return
	}
	switch strings.ToLower(filepath.Ext(packPath)) {
	case ".jpg", ".jpeg":
		w.Header().Set("Content-Type", "image/jpeg")
	case ".png":
		w.Header().Set("Content-Type", "image/png")
	case ".bmp":
		w.Header().Set("Content-Type", "image/bmp")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeFile(w, r, local)
}

func (a *app) apiPartitionDesktopIcons(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	// The desktop lists from the joined well (partition_live.go):
	// the machine's live desktop while it is awake, the standing
	// catalog and the sealed store either way. Opening paints
	// from this list at once; no pull gates it.
	kids, err := a.partitionLiveDesktopIcons(machineID)
	if err != nil {
		a.proxyPartitionCloud(w, "GET", "/api/partition/"+url.PathEscape(machineID)+"/desktop-icons", machineID, nil)
		return
	}
	if kids == nil {
		kids = []partitionLiveChild{}
	}
	writeJSON(w, 200, map[string]any{"machineId": machineID, "children": kids, "total": len(kids)})
}

// apiPartitionIconLayout serves the machine's saved desktop
// icon layout, parsed here in the Viewer from the pulled
// setup/registry files (partition_iconpos.go). The Host
// exports every ItemPos resolution the machine has saved; the
// one in play is the biggest screen, and the rest are older
// screens' leftovers. A candidate whose bytes do not parse
// falls through to the next, and a machine with no usable
// layout answers found:false: the desktop then renders in
// plain sorted order, exactly as it did before layouts.
// GET ?machineId=
func (a *app) apiPartitionIconLayout(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	out := map[string]any{"machineId": machineID, "found": false}
	escID := url.PathEscape(machineID)
	// The desktop's own namespace prefix ("" on a one-profile
	// machine, "profiles/<user>/" when several profiles were
	// scanned in), taken from the icons themselves so the
	// layout read stays on the same person's desktop.
	prefix := ""
	if icons, err := a.partitionLiveDesktopIcons(machineID); err == nil {
		for _, c := range icons {
			if i := strings.Index(c.Path, "files/Desktop"); i >= 0 {
				prefix = c.Path[:i]
				break
			}
		}
	}
	code, raw, err := a.viewerCloud("GET", "/api/partition/"+escID+"/catalog", machineID, nil)
	if err != nil || code >= 400 {
		writeJSON(w, 200, out)
		return
	}
	var cat struct {
		Entries []struct {
			PackPath     string `json:"packPath"`
			Path         string `json:"path"`
			Availability string `json:"availability"`
		} `json:"entries"`
	}
	if json.Unmarshal(raw, &cat) != nil {
		writeJSON(w, 200, out)
		return
	}
	type layoutFile struct {
		packPath string
		name     string
		w, h     int
	}
	cands := []layoutFile{}
	for _, e := range cat.Entries {
		p := e.PackPath
		if p == "" {
			p = e.Path
		}
		if !strings.HasPrefix(p, prefix+"setup/registry/") {
			continue
		}
		if e.Availability != "" && e.Availability != "available" {
			continue
		}
		base := p[strings.LastIndex(p, "/")+1:]
		_, wdt, hgt, ok := inventory.ItemPosFileName(strings.TrimSuffix(base, ".bin"))
		if !ok {
			continue
		}
		cands = append(cands, layoutFile{p, base, wdt, hgt})
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].w*cands[i].h > cands[j].w*cands[j].h
	})
	root := a.partitionSandboxRoot(machineID)
	_ = os.MkdirAll(root, 0o755)
	assembled := map[string]error{}
	for _, c := range cands {
		moveID := ""
		if code2, raw2, err2 := a.viewerCloud("GET",
			"/api/partition/"+escID+"/document?path="+url.QueryEscape(c.packPath), machineID, nil); err2 == nil && code2 < 400 {
			var meta struct {
				MoveID string `json:"moveId"`
			}
			if json.Unmarshal(raw2, &meta) == nil {
				moveID = meta.MoveID
			}
		}
		if moveID == "" {
			continue
		}
		if _, done := assembled[moveID]; !done {
			_, assembled[moveID] = a.assembleMove(moveID, root, "partition", "written", nil)
		}
		if assembled[moveID] != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.packPath)))
		if err != nil {
			continue
		}
		parsed, ok := parseItemPosValue(data)
		if !ok {
			continue
		}
		named := []iconPosItem{}
		for _, it := range parsed {
			if it.Name != "" {
				named = append(named, it)
			}
		}
		out["found"] = true
		out["source"] = c.name
		out["width"] = c.w
		out["height"] = c.h
		out["items"] = named
		break
	}
	writeJSON(w, 200, out)
}

func (a *app) apiPartitionPins(w http.ResponseWriter, r *http.Request) {
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	taskbar, start, err := a.partitionLivePins(machineID)
	if err != nil {
		a.proxyPartitionCloud(w, "GET", "/api/partition/"+url.PathEscape(machineID)+"/pins", machineID, nil)
		return
	}
	if taskbar == nil {
		taskbar = []partitionLiveChild{}
	}
	if start == nil {
		start = []partitionLiveChild{}
	}
	writeJSON(w, 200, map[string]any{
		"machineId": machineID, "taskbar": taskbar, "startPrograms": start,
	})
}

func (a *app) apiPartitionMutate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		Op        string `json:"op"`
		Path      string `json:"path"`
		NewName   string `json:"newName"`
		Confirmed bool   `json:"confirmed"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	body := map[string]any{
		"op": in.Op, "path": in.Path, "confirmed": in.Confirmed,
	}
	if in.NewName != "" {
		body["newName"] = in.NewName
	}
	a.proxyPartitionCloud(w, "POST", "/api/partition/"+url.PathEscape(in.MachineID)+"/mutate", in.MachineID, body)
}

// partitionOpenJobs tracks local materialise+OS-open work.
var partitionOpenMu sync.Mutex
var partitionOpenJobs = map[string]*partitionOpenJob{}

type partitionOpenJob struct {
	mu     sync.Mutex
	State  string `json:"state"` // running | done | failed
	Path   string `json:"path"`
	Local  string `json:"localPath,omitempty"`
	Err    string `json:"error,omitempty"`
	MoveID string `json:"moveId,omitempty"`
}

func (j *partitionOpenJob) snap() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	return map[string]any{
		"state": j.State, "path": j.Path, "localPath": j.Local,
		"error": j.Err, "moveId": j.MoveID,
	}
}

// apiPartitionDocumentOpen materialises one Partition document into the
// sandbox (via assembleMove on its moveId) and opens it with the OS
// default handler. POST {machineId, path, moveId?}.
func (a *app) apiPartitionDocumentOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		Path      string `json:"path"`
		MoveID    string `json:"moveId"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" || in.Path == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId and path required"})
		return
	}
	if strings.Contains(in.Path, "..") {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	moveID := in.MoveID
	if moveID == "" {
		code, raw, err := a.viewerCloud("GET",
			"/api/partition/"+url.PathEscape(in.MachineID)+"/document?path="+url.QueryEscape(in.Path), in.MachineID, nil)
		if err != nil || code >= 400 {
			writeJSON(w, 502, map[string]string{"error": "document meta unavailable"})
			return
		}
		var meta struct {
			MoveID string `json:"moveId"`
		}
		if json.Unmarshal(raw, &meta) != nil || meta.MoveID == "" {
			writeJSON(w, 404, map[string]string{"error": "document has no moveId"})
			return
		}
		moveID = meta.MoveID
	}
	jobKey := in.MachineID + "|" + in.Path
	job := &partitionOpenJob{State: "running", Path: in.Path, MoveID: moveID}
	partitionOpenMu.Lock()
	partitionOpenJobs[jobKey] = job
	partitionOpenMu.Unlock()

	go func() {
		root := a.partitionSandboxRoot(in.MachineID)
		_ = os.MkdirAll(root, 0o755)
		_, err := a.assembleMove(moveID, root, "partition", "written", nil)
		job.mu.Lock()
		defer job.mu.Unlock()
		if err != nil {
			job.State = "failed"
			job.Err = err.Error()
			return
		}
		local := filepath.Join(root, filepath.FromSlash(in.Path))
		if _, err := os.Stat(local); err != nil {
			job.State = "failed"
			job.Err = "file missing after materialise: " + in.Path
			return
		}
		if err := partitionOSOpen(local); err != nil {
			job.State = "failed"
			job.Err = err.Error()
			job.Local = local
			return
		}
		job.State = "done"
		job.Local = local
	}()

	writeJSON(w, 200, map[string]any{"ok": true, "jobKey": jobKey, "state": "running"})
}

func (a *app) apiPartitionDocumentOpenStatus(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("jobKey")
	partitionOpenMu.Lock()
	job := partitionOpenJobs[key]
	partitionOpenMu.Unlock()
	if job == nil {
		writeJSON(w, 404, map[string]string{"error": "unknown job"})
		return
	}
	writeJSON(w, 200, job.snap())
}

func partitionOSOpen(path string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("cmd", "/c", "start", "", path).Start()
	case "darwin":
		return exec.Command("open", path).Start()
	default:
		return exec.Command("xdg-open", path).Start()
	}
}

// apiPartitionRecipeStage lays a recipe's footprint into the sandbox
// (discovery-by-name for Email Sorter Ultimate) and reports completeness.
// POST {machineId, recipeId}. Does not launch until completeWhen passes.
func (a *app) apiPartitionRecipeStage(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		RecipeID  string `json:"recipeId"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" || in.RecipeID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId and recipeId required"})
		return
	}
	recipe, err := a.resolvePartitionRecipe(in.MachineID, in.RecipeID)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	root := a.partitionSandboxRoot(in.MachineID)
	_ = os.MkdirAll(root, 0o755)

	// Rebuild cloud index so desktop discovery sees bound moves.
	_, _, _ = a.viewerCloud("POST", "/api/partition/"+url.PathEscape(in.MachineID)+"/rebuild", in.MachineID, map[string]any{})

	code, raw, err := a.viewerCloud("GET",
		"/api/partition/"+url.PathEscape(in.MachineID)+"/desktop-icons", in.MachineID, nil)
	discovered := ""
	if err == nil && code < 400 {
		var icons struct {
			Children []struct {
				Name string `json:"name"`
				Path string `json:"path"`
			} `json:"children"`
		}
		_ = json.Unmarshal(raw, &icons)
		for _, c := range icons.Children {
			for _, match := range recipe.Discovery.Match {
				if strings.EqualFold(strings.TrimSuffix(c.Name, filepath.Ext(c.Name)), match) ||
					strings.Contains(strings.ToLower(c.Name), strings.ToLower(match)) {
					discovered = c.Path
					break
				}
			}
			if discovered != "" {
				break
			}
		}
	}

	missing := []string{}
	if discovered == "" && len(recipe.Discovery.Match) > 0 {
		missing = append(missing, "desktop icon matching "+strings.Join(recipe.Discovery.Match, " / "))
	}
	launchRel := recipe.Launch.RelativeExe
	launchPath := partitionRecipeSandboxExePath(root, recipe)
	if _, err := os.Stat(launchPath); err != nil {
		missing = append(missing, "launch exe "+launchRel+" in sandbox program/")
	}
	for _, p := range recipe.AppData.Roaming {
		if strings.Contains(p, "*") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			missing = append(missing, p)
		}
	}

	complete := len(missing) == 0
	note := ""
	if !complete {
		note = recipe.IncompleteAdminNote
	}

	// Path repair: rewrite absolute C:/Users/ prefixes inside sandbox configs.
	repaired := 0
	if complete || discovered != "" {
		repaired = partitionPathRepair(root, recipe.PathRepair)
	}

	writeJSON(w, 200, map[string]any{
		"recipeId":            recipe.ID,
		"displayName":         recipe.DisplayName,
		"discoveredIcon":      discovered,
		"complete":            complete,
		"missing":             missing,
		"incompleteAdminNote": note,
		"sandboxRoot":         root,
		"pathRepairCount":     repaired,
		"launch": map[string]any{
			"relativeExe": recipe.Launch.RelativeExe,
			"workingDir":  recipe.Launch.WorkingDir,
			"args":        recipe.Launch.Args,
		},
	})
}

// apiPartitionRecipeLaunch starts the sandbox exe when complete.
func (a *app) apiPartitionRecipeLaunch(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		RecipeID  string `json:"recipeId"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" || in.RecipeID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId and recipeId required"})
		return
	}
	recipe, err := a.resolvePartitionRecipe(in.MachineID, in.RecipeID)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	root := a.partitionSandboxRoot(in.MachineID)
	work := partitionRecipeSandboxWorkDir(root, recipe)
	exe := filepath.Join(work, recipe.Launch.RelativeExe)
	if _, err := os.Stat(exe); err != nil {
		writeJSON(w, 409, map[string]any{
			"error":               "launch exe not prepared",
			"incompleteAdminNote": recipe.IncompleteAdminNote,
		})
		return
	}
	cmd := exec.Command(exe, recipe.Launch.Args...)
	cmd.Dir = work
	if err := cmd.Start(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "pid": cmd.Process.Pid})
}

// partitionAppCandidate is one shortcut found in the pulled
// Desktop or Start lists, read and understood here in the
// Viewer. RecipeID is set when a hand recipe's discovery
// matches the shortcut name, or, for an unmatched shortcut
// whose target resolved, to the generated recipe id for that
// target (generic:<exeBase>); either is what makes the app
// one-click playable in the shell. ParseError replaces the
// target fields when the shortcut itself cannot be read.
type partitionAppCandidate struct {
	Name     string `json:"name"`
	IconPath string `json:"iconPath"`
	// IconPaths holds the other shortcut paths that folded
	// into this candidate when the same app was found in more
	// than one place (see partitionFoldAppCandidates): every
	// one of them is this app, wherever it was found.
	IconPaths  []string `json:"iconPaths,omitempty"`
	TargetPath string   `json:"targetPath,omitempty"`
	TargetExe  string   `json:"targetExe,omitempty"`
	Arguments  string   `json:"arguments,omitempty"`
	WorkingDir string   `json:"workingDir,omitempty"`
	RecipeID   string   `json:"recipeId"`
	ParseError string   `json:"parseError,omitempty"`
}

// apiPartitionAppCandidates is GENERIC app discovery for Access
// Computer (the Partition). Every shortcut in the machine's
// pulled Desktop icons and Start pins becomes a candidate: the
// shortcut file is brought into the sandbox like a document,
// parsed with ParseLNK, and reported with what it points at.
// GET ?machineId=. Response JSON only; nothing launches here.
func (a *app) apiPartitionAppCandidates(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	machineID := r.URL.Query().Get("machineId")
	if machineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId required"})
		return
	}
	candidates, _ := a.partitionDiscoverAppCandidates(machineID)
	writeJSON(w, 200, map[string]any{"machineId": machineID, "candidates": candidates})
}

// partitionSharedPackPath reports whether a pack path lives in
// one of the machine's shared locations (the shared desktop or
// the shared Start Menu Programs), as opposed to a signed-in
// profile's own folders.
func partitionSharedPackPath(p string) bool {
	if partitionSharedDesktopPath(p) {
		return true
	}
	rest := p
	if strings.HasPrefix(rest, "profiles/") {
		rest = strings.TrimPrefix(rest, "profiles/")
		i := strings.Index(rest, "/")
		if i < 0 {
			return false
		}
		rest = rest[i+1:]
	}
	return rest == "setup/pins-public" || strings.HasPrefix(rest, "setup/pins-public/")
}

// partitionFoldAppCandidates merges same-name candidates the
// way the machine itself merges its desktop and Start menu: an
// app whose shortcut sits in more than one place (the desktop
// and a Programs folder, a profile's own folder and the shared
// one) is one app, not a row per shortcut. The winner for a
// name is the first candidate that resolved to a program; among
// equals, a profile's own shortcut beats a shared one, and the
// earliest collected wins what is left. Names keep their first
// collected order. The winner carries every folded shortcut's
// path in IconPaths, so a surface that meets the app by any of
// its paths (a desktop tile, say) still finds the one app.
func partitionFoldAppCandidates(cands []partitionAppCandidate) []partitionAppCandidate {
	wins := func(a, b partitionAppCandidate) bool {
		// True when challenger b should stand over winner a.
		ar, br := a.RecipeID != "", b.RecipeID != ""
		if br != ar {
			return br
		}
		as, bs := partitionSharedPackPath(a.IconPath), partitionSharedPackPath(b.IconPath)
		if as != bs {
			return !bs
		}
		return false
	}
	absorb := func(winner, loser partitionAppCandidate) partitionAppCandidate {
		seen := map[string]bool{winner.IconPath: true}
		for _, p := range winner.IconPaths {
			seen[p] = true
		}
		add := func(p string) {
			if p != "" && !seen[p] {
				seen[p] = true
				winner.IconPaths = append(winner.IconPaths, p)
			}
		}
		add(loser.IconPath)
		for _, p := range loser.IconPaths {
			add(p)
		}
		return winner
	}
	pos := map[string]int{}
	out := []partitionAppCandidate{}
	for _, c := range cands {
		key := strings.ToLower(c.Name)
		if i, ok := pos[key]; ok {
			if wins(out[i], c) {
				out[i] = absorb(c, out[i])
			} else {
				out[i] = absorb(out[i], c)
			}
			continue
		}
		pos[key] = len(out)
		out = append(out, c)
	}
	return out
}

// partitionDiscoverAppCandidates is the discovery work behind
// apiPartitionAppCandidates, split out so the recipe stage
// lookup can rebuild the same candidates (and so the same
// generated recipes) without a second discovery path. It also
// returns the machine's catalog paths, the standing list the
// generated recipes check their AppData folders against.
// Discovery reads both desktops and both Start Menu Programs
// folders: the listings it drinks from already carry the shared
// locations (partitionLiveDesktopIcons, partitionLivePins), and
// same-name candidates fold into one (partitionFoldAppCandidates).
func (a *app) partitionDiscoverAppCandidates(machineID string) ([]partitionAppCandidate, []string) {

	// Rebuild cloud index so discovery sees bound moves, the
	// same first step the recipe handler takes.
	_, _, _ = a.viewerCloud("POST", "/api/partition/"+url.PathEscape(machineID)+"/rebuild", machineID, map[string]any{})

	type cloudChild struct {
		Name   string `json:"name"`
		Path   string `json:"path"`
		Kind   string `json:"kind"`
		MoveID string `json:"moveId"`
	}
	var shortcuts []cloudChild
	seen := map[string]bool{}
	collect := func(children []partitionLiveChild) {
		for _, c := range children {
			if c.Path == "" || !partitionIsLNK(c.Name) {
				continue
			}
			key := strings.ToLower(c.Path)
			if seen[key] {
				continue
			}
			seen[key] = true
			shortcuts = append(shortcuts, cloudChild{
				Name: c.Name, Path: c.Path, Kind: c.Kind, MoveID: c.MoveID,
			})
		}
	}
	// Discovery drinks from the same joined well as the
	// desktop and the Start panel: shortcuts the machine lists
	// right now are candidates even before their bytes land.
	if icons, err := a.partitionLiveDesktopIcons(machineID); err == nil {
		collect(icons)
	}
	if taskbar, start, err := a.partitionLivePins(machineID); err == nil {
		collect(taskbar)
		collect(start)
	}
	// A shortcut cannot be read until its own small file is
	// here: ask for just those files, lightest work there is,
	// then read back where each one landed.
	if a.partitionMachineOnline(machineID) {
		missing := []string{}
		for _, c := range shortcuts {
			if c.MoveID == "" && len(missing) < 32 {
				missing = append(missing, c.Path)
			}
		}
		if len(missing) > 0 && a.partitionFetchPaths(machineID, missing) == nil {
			for i := range shortcuts {
				if shortcuts[i].MoveID == "" {
					shortcuts[i].MoveID = a.partitionDocumentMoveID(machineID, shortcuts[i].Path)
				}
			}
		}
	}
	kept := shortcuts[:0]
	for _, c := range shortcuts {
		if c.MoveID != "" {
			kept = append(kept, c)
		}
	}
	shortcuts = kept

	catalogPaths := a.partitionCatalogPaths(machineID)

	root := a.partitionSandboxRoot(machineID)
	_ = os.MkdirAll(root, 0o755)
	assembled := map[string]error{}
	candidates := []partitionAppCandidate{}
	for _, c := range shortcuts {
		label := partitionTrimLNKSuffix(c.Name)
		cand := partitionAppCandidate{
			Name:     label,
			IconPath: c.Path,
			RecipeID: partitionRecipeIDForShortcut(label),
		}
		if _, done := assembled[c.MoveID]; !done {
			_, assembled[c.MoveID] = a.assembleMove(c.MoveID, root, "partition", "written", nil)
		}
		if assembled[c.MoveID] != nil {
			cand.ParseError = "shortcut could not be read here: " + assembled[c.MoveID].Error()
			candidates = append(candidates, cand)
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(c.Path)))
		if err != nil {
			cand.ParseError = "shortcut file missing here"
			candidates = append(candidates, cand)
			continue
		}
		if len(raw) > 1<<20 {
			cand.ParseError = "shortcut file is unexpectedly large"
			candidates = append(candidates, cand)
			continue
		}
		tgt, err := ParseLNK(raw)
		if err != nil {
			cand.ParseError = err.Error()
			candidates = append(candidates, cand)
			continue
		}
		cand.TargetPath = tgt.TargetPath
		cand.TargetExe = partitionWinBase(tgt.TargetPath)
		cand.Arguments = tgt.Arguments
		cand.WorkingDir = tgt.WorkingDir
		if cand.RecipeID == "" {
			if recipe, ok := partitionGenericRecipeForCandidate(cand, catalogPaths); ok {
				cand.RecipeID = recipe.ID
			}
		}
		candidates = append(candidates, cand)
	}
	return partitionFoldAppCandidates(candidates), catalogPaths
}

func partitionIsLNK(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".lnk")
}

// partitionTrimLNKSuffix drops a trailing .lnk (any case), the
// way the machine's own desktop shows the shortcut's label.
func partitionTrimLNKSuffix(name string) string {
	if len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".lnk") {
		return name[:len(name)-4]
	}
	return name
}

// partitionWinBase is the final element of a Windows path,
// whichever separator it uses.
func partitionWinBase(p string) string {
	p = strings.TrimRight(p, `\/`)
	if i := strings.LastIndexAny(p, `\/`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// partitionWinDir is the directory part of a Windows path,
// whichever separator it uses. A file at a drive root keeps
// the root itself (C:\), and a bare file name has no directory.
func partitionWinDir(p string) string {
	p = strings.TrimRight(p, `\/`)
	i := strings.LastIndexAny(p, `\/`)
	if i < 0 {
		return ""
	}
	if i == 0 {
		return p[:1]
	}
	if i == 2 && len(p) > 1 && p[1] == ':' {
		return p[:3]
	}
	return p[:i]
}

// partitionExeBaseName is an exe file name without its
// extension: EmailSorterUltimate.exe reads as
// EmailSorterUltimate, the name its AppData folders use.
func partitionExeBaseName(exe string) string {
	base := partitionWinBase(exe)
	if i := strings.LastIndex(base, "."); i > 0 {
		return base[:i]
	}
	return base
}

// partitionGenericRecipePrefix marks a generated recipe id:
// generic:<exeBase>, built by convention from the shortcut
// itself rather than written by hand.
const partitionGenericRecipePrefix = "generic:"

// partitionCatalogHasPathUnder reports whether the catalog
// holds at least one entry at or under the given pack path.
// The match is on a path boundary, so a folder named FooBar
// never counts as the folder Foo.
func partitionCatalogHasPathUnder(catalogPaths []string, prefix string) bool {
	want := strings.ToLower(strings.Trim(strings.ReplaceAll(prefix, `\`, "/"), "/"))
	if want == "" {
		return false
	}
	for _, p := range catalogPaths {
		got := strings.ToLower(strings.Trim(strings.ReplaceAll(p, `\`, "/"), "/"))
		if got == want || strings.HasPrefix(got, want+"/") {
			return true
		}
	}
	return false
}

// partitionSplitArgs splits a shortcut's argument string the
// way a command line is read: spaces separate arguments
// unless they sit inside double quotes, the quotes themselves
// are dropped, and a backslash before a quote keeps the quote
// as a plain character. An empty string splits to no arguments.
func partitionSplitArgs(s string) []string {
	args := []string{}
	var cur strings.Builder
	inQuotes := false
	started := false
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == '\\' && i+1 < len(runes) && runes[i+1] == '"':
			cur.WriteRune('"')
			started = true
			i++
		case c == '"':
			inQuotes = !inQuotes
			started = true
		case (c == ' ' || c == '\t') && !inQuotes:
			if started {
				args = append(args, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(c)
			started = true
		}
	}
	if started {
		args = append(args, cur.String())
	}
	return args
}

// partitionGenericRecipeForCandidate builds the generated
// recipe for one candidate whose shortcut target resolved.
// The program folder is the target exe's own directory. The
// AppData folders are the Roaming and Local folders named
// after the exe base name, and each one is included only when
// the catalog actually holds entries under it. The launch is
// the target exe with the shortcut's arguments and working
// dir (the program folder when the shortcut names none).
// A candidate with no target, a target that is not an exe, or
// a target with no directory gets no generated recipe.
func partitionGenericRecipeForCandidate(cand partitionAppCandidate, catalogPaths []string) (*partitionRecipe, bool) {
	target := strings.TrimSpace(cand.TargetPath)
	exe := cand.TargetExe
	if exe == "" {
		exe = partitionWinBase(target)
	}
	if target == "" || exe == "" {
		return nil, false
	}
	if !strings.HasSuffix(strings.ToLower(exe), ".exe") {
		return nil, false
	}
	programFolder := partitionWinDir(target)
	if programFolder == "" {
		return nil, false
	}
	exeBase := partitionExeBaseName(exe)
	if exeBase == "" {
		return nil, false
	}
	displayName := cand.Name
	if displayName == "" {
		displayName = exeBase
	}
	workingDir := strings.TrimSpace(cand.WorkingDir)
	if workingDir == "" {
		workingDir = programFolder
	}
	recipe := &partitionRecipe{
		ID:                  partitionGenericRecipePrefix + exeBase,
		DisplayName:         displayName,
		IncompleteAdminNote: displayName + " needs its program folder, AppData and settings in this Partition before it can open. Add the missing paths to the machine pull, then try again.",
		ProgramFolder:       programFolder,
	}
	if cand.Name != "" {
		recipe.Discovery.Match = []string{cand.Name}
	} else {
		recipe.Discovery.Match = []string{exeBase}
	}
	if roaming := "appData/Roaming/" + exeBase; partitionCatalogHasPathUnder(catalogPaths, roaming) {
		recipe.AppData.Roaming = []string{roaming}
	}
	if local := "appData/Local/" + exeBase; partitionCatalogHasPathUnder(catalogPaths, local) {
		recipe.AppData.Local = []string{local}
	}
	recipe.Launch.RelativeExe = exe
	recipe.Launch.WorkingDir = workingDir
	recipe.Launch.Args = partitionSplitArgs(cand.Arguments)
	return recipe, true
}

// partitionGenericRecipeByID rebuilds the generated recipe
// with the given id from a candidate list, using the same
// generation logic the candidate list itself was built with.
// It matches only candidates that already carry that exact
// generated id, so a hand matched candidate never answers a
// generic lookup.
func partitionGenericRecipeByID(candidates []partitionAppCandidate, catalogPaths []string, recipeID string) (*partitionRecipe, bool) {
	if !strings.HasPrefix(recipeID, partitionGenericRecipePrefix) {
		return nil, false
	}
	for _, cand := range candidates {
		if cand.RecipeID != recipeID {
			continue
		}
		recipe, ok := partitionGenericRecipeForCandidate(cand, catalogPaths)
		if ok && recipe.ID == recipeID {
			return recipe, true
		}
	}
	return nil, false
}

// partitionCatalogPaths reads the machine's standing catalog
// from the cloud and returns its entry paths. A machine with
// no catalog yet, or a catalog that cannot be read, returns
// no paths: generated recipes then simply name no AppData
// folders, never a wrong folder.
func (a *app) partitionCatalogPaths(machineID string) []string {
	code, raw, err := a.viewerCloud("GET",
		"/api/partition/"+url.PathEscape(machineID)+"/catalog", machineID, nil)
	if err != nil || code >= 400 {
		return nil
	}
	var cat struct {
		Entries []struct {
			PackPath string `json:"packPath"`
			Path     string `json:"path"`
		} `json:"entries"`
	}
	if json.Unmarshal(raw, &cat) != nil {
		return nil
	}
	paths := []string{}
	for _, e := range cat.Entries {
		p := e.PackPath
		if p == "" {
			p = e.Path
		}
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// resolvePartitionRecipe is the one recipe lookup the stage
// and launch handlers share. A hand recipe loads the usual
// way. A generated id (generic:<exeBase>) resolves by
// rebuilding it from the candidate: discovery runs again and
// the same generation logic builds the recipe fresh, rather
// than adding a second staging path.
func (a *app) resolvePartitionRecipe(machineID, recipeID string) (*partitionRecipe, error) {
	if strings.HasPrefix(recipeID, partitionGenericRecipePrefix) {
		candidates, catalogPaths := a.partitionDiscoverAppCandidates(machineID)
		if recipe, ok := partitionGenericRecipeByID(candidates, catalogPaths, recipeID); ok {
			return recipe, nil
		}
		return nil, fmt.Errorf("recipe %q not found", recipeID)
	}
	return loadPartitionRecipe(recipeID)
}

// partitionRecipeSandboxExePath is where a recipe's launch
// exe is expected inside the sandbox: the program folder
// laid out under program/.
func partitionRecipeSandboxExePath(root string, recipe *partitionRecipe) string {
	return filepath.Join(root, "program", recipe.Launch.RelativeExe)
}

// partitionRecipeSandboxWorkDir is the sandbox folder a
// recipe launches from. A recipe whose working dir reads
// "program", and every generated recipe (whose working dir
// names the app's own folder on the source machine), launch
// from the sandbox program folder where their exe was laid.
func partitionRecipeSandboxWorkDir(root string, recipe *partitionRecipe) string {
	if recipe == nil {
		return root
	}
	if recipe.Launch.WorkingDir == "program" ||
		strings.HasPrefix(recipe.ID, partitionGenericRecipePrefix) {
		return filepath.Join(root, "program")
	}
	return root
}

// partitionRecipeIDForShortcut returns the id of the hand
// recipe whose discovery-by-name matches this shortcut label,
// or "". Recipe files are looked for in the same docs/recipes
// places loadPartitionRecipe uses; the built-in Email Sorter
// recipe is always among the candidates.
func partitionRecipeIDForShortcut(label string) string {
	ids := []string{"email-sorter-ultimate"}
	seen := map[string]bool{"email-sorter-ultimate": true}
	for _, dir := range []string{
		filepath.Join("docs", "recipes"),
		filepath.Join("..", "..", "..", "docs", "recipes"),
		filepath.Join("..", "..", "..", "..", "docs", "recipes"),
	} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		recipe, err := loadPartitionRecipe(id)
		if err != nil {
			continue
		}
		for _, match := range recipe.Discovery.Match {
			if match == "" {
				continue
			}
			if strings.EqualFold(label, match) ||
				strings.Contains(strings.ToLower(label), strings.ToLower(match)) {
				return recipe.ID
			}
		}
	}
	return ""
}

type partitionRecipe struct {
	ID                  string `json:"id"`
	DisplayName         string `json:"displayName"`
	IncompleteAdminNote string `json:"incompleteAdminNote"`
	// ProgramFolder is the directory the launch exe lives in
	// on the source machine. Hand recipe files carry it as an
	// object, so it is not read from JSON here; generated
	// recipes set it from the shortcut target.
	ProgramFolder string `json:"-"`
	Discovery     struct {
		Match []string `json:"match"`
	} `json:"discovery"`
	AppData struct {
		Roaming []string `json:"roaming"`
		Local   []string `json:"local"`
	} `json:"appData"`
	Launch struct {
		RelativeExe string   `json:"relativeExe"`
		WorkingDir  string   `json:"workingDir"`
		Args        []string `json:"args"`
	} `json:"launch"`
	PathRepair []struct {
		Kind           string   `json:"kind"`
		FromPackPrefix string   `json:"fromPackPrefix"`
		ToSandboxRoot  bool     `json:"toSandboxRoot"`
		Glob           string   `json:"glob"`
		Rules          []string `json:"rules"`
	} `json:"pathRepair"`
}

func loadPartitionRecipe(id string) (*partitionRecipe, error) {
	// Prefer docs/recipes next to the pack; fall back to embedded Email Sorter shape.
	candidates := []string{
		filepath.Join("docs", "recipes", id+".json"),
		filepath.Join("..", "..", "..", "docs", "recipes", id+".json"),
		filepath.Join("..", "..", "..", "..", "docs", "recipes", id+".json"),
	}
	for _, c := range candidates {
		raw, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		var r partitionRecipe
		if json.Unmarshal(raw, &r) != nil || r.ID == "" {
			continue
		}
		return &r, nil
	}
	if id == "email-sorter-ultimate" {
		r := &partitionRecipe{
			ID:                  "email-sorter-ultimate",
			DisplayName:         "Email Sorter Ultimate",
			IncompleteAdminNote: "Email Sorter Ultimate needs its program folder, AppData and settings in this Partition before it can open. Add the missing paths to the machine pull, then try again.",
		}
		r.Discovery.Match = []string{"Email Sorter Ultimate"}
		r.Launch.RelativeExe = "EmailSorterUltimate.exe"
		r.Launch.WorkingDir = "program"
		return r, nil
	}
	return nil, fmt.Errorf("recipe %q not found", id)
}

func partitionPathRepair(root string, rules []struct {
	Kind           string   `json:"kind"`
	FromPackPrefix string   `json:"fromPackPrefix"`
	ToSandboxRoot  bool     `json:"toSandboxRoot"`
	Glob           string   `json:"glob"`
	Rules          []string `json:"rules"`
}) int {
	count := 0
	absRoot, _ := filepath.Abs(root)
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		switch ext {
		case ".ini", ".json", ".xml", ".config", ".txt":
		default:
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		s := string(raw)
		orig := s
		for _, rule := range rules {
			if rule.Kind == "replace-prefix" && rule.FromPackPrefix != "" && rule.ToSandboxRoot {
				// Rewrite C:/Users/<any>/ style prefixes to the sandbox root.
				s = partitionRewriteUserPrefix(s, rule.FromPackPrefix, absRoot)
			}
			if rule.Kind == "rewrite-config" {
				s = partitionRewriteUserPrefix(s, "C:/Users/", absRoot)
				s = partitionRewriteUserPrefix(s, `C:\Users\`, absRoot)
			}
		}
		if s != orig {
			if os.WriteFile(path, []byte(s), 0o644) == nil {
				count++
			}
		}
		return nil
	})
	return count
}

func partitionRewriteUserPrefix(s, fromPrefix, sandboxAbs string) string {
	// Replace C:/Users/<name>/... with sandboxAbs/...
	fromSlash := strings.ReplaceAll(fromPrefix, `\`, `/`)
	out := s
	for {
		idx := strings.Index(strings.ToLower(out), strings.ToLower(fromSlash))
		if idx < 0 {
			break
		}
		rest := out[idx+len(fromSlash):]
		// skip user segment
		slash := strings.IndexAny(rest, `/\`)
		if slash < 0 {
			break
		}
		after := rest[slash:]
		out = out[:idx] + filepath.ToSlash(sandboxAbs) + after
	}
	return out
}

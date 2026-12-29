package main

// The Viewer build (role "viewer"): the dedicated Background
// Admin app. It opens to the account's host machine list and
// carries the one viewer implementation: open a machine's private
// desktop, watch its frames, aim input at it, launch programs,
// and end the session (the only End control, beside the console
// mirror).
//
// These handlers are thin proxies to the cloud's headless
// OPERATOR channel (account header auth, the standing Relayn
// model: possession of the pair's account ID is the
// authorization). The cloud queues the command for the machine
// and signs the sensitive ones (start, desk-end) with the machine
// secret server-side, so this app never holds a machine secret
// and a command it queues has exactly the authority of the
// account it belongs to. The browser page talks only to this
// local API, same-origin, like every other Relayn app surface.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"relayn-mover/internal/pack"
)

func (a *app) viewerCloud(method, path string, machineID string, in any) (int, []byte, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	url := strings.TrimRight(a.cfg.Server.URL, "/") + path
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return 0, nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Account-Id", a.cfg.Account.ID)
	if a.cfg.Account.AdminKey != "" {
		// The licence binding: a bound account's builds carry its
		// admin key and send it on every admin-side call. Unbound
		// builds send nothing extra, exactly as before.
		req.Header.Set("X-Admin-Key", a.cfg.Account.AdminKey)
	}
	if machineID != "" {
		req.Header.Set("X-Machine-Id", machineID)
	}
	timeout := time.Duration(a.cfg.App.RequestTimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func proxyCloudJSON(w http.ResponseWriter, code int, raw []byte, err error) {
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "cloud unreachable: " + err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}

// apiViewerMachines lists the account's enrolled headless
// machines (with online state and any live desktop session).
func (a *app) apiViewerMachines(w http.ResponseWriter, r *http.Request) {
	code, raw, err := a.viewerCloud("GET", "/api/headless/machines", "", nil)
	proxyCloudJSON(w, code, raw, err)
}

// apiViewerCommand queues one headless command for a machine:
// {machineId, type, payload}. The cloud assigns the command id
// and signs start/desk-end; the response carries the id.
func (a *app) apiViewerCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string          `json:"machineId"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" || in.Type == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId and type are required"})
		return
	}
	payload := in.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`{}`)
	}
	code, raw, err := a.viewerCloud("POST", "/api/headless/commands", in.MachineID,
		map[string]any{"type": in.Type, "payload": json.RawMessage(payload)})
	proxyCloudJSON(w, code, raw, err)
}

// apiViewerAnchorUpdate is the hub's Update Host deed:
// {machineId, stamp}. The page names this Viewer's own build
// stamp as the target (the four roles ship in lockstep); the
// cloud's operator door applies the deed's standing rules
// before anything queues (the stamp must be the exact build
// the server serves, the license gate, the machine enrolled
// under this account), and its answer, the command id or its
// own plain refusal message, passes back to the page unchanged.
func (a *app) apiViewerAnchorUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
		Stamp     string `json:"stamp"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId is required"})
		return
	}
	code, raw, err := a.viewerCloud("POST", "/api/headless/anchor-update", in.MachineID,
		map[string]any{"stamp": in.Stamp})
	proxyCloudJSON(w, code, raw, err)
}

// apiViewerRetire is the hub's Dump a Host deed: {machineId}.
// It proxies the cloud's retire door (account header, plus the
// binding key when this build carries one, through viewerCloud).
// The deed's own answer, the retired stamp or its plain refusal
// message, passes back to the page unchanged, like the anchor
// deed beside it.
func (a *app) apiViewerRetire(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MachineID string `json:"machineId"`
	}
	if err := readJSON(r, &in); err != nil || in.MachineID == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId is required"})
		return
	}
	code, raw, err := a.viewerCloud("POST", "/api/headless/machines/"+in.MachineID+"/retire", in.MachineID,
		map[string]any{})
	proxyCloudJSON(w, code, raw, err)
}

// ---------- the Files door: local download + upload ----------

// filesDownloadDir resolves the Viewer's default save folder: the
// config files.downloadDir when set, else ./relayn-downloads
// beside the app (relative to the working directory, like every
// other app-relative default here).
func (a *app) filesDownloadDir() string {
	if a.cfg.Files.DownloadDir != "" {
		return a.cfg.Files.DownloadDir
	}
	return "./relayn-downloads"
}

// filesDLJob is one local download of a cloud move into a folder
// on THIS machine: the page starts it with POST
// /api/files/download and polls GET /api/files/download/status.
// The pull itself is assembleMove (files.go): staged chunks are
// reused, so an interrupted download resumed by starting it again
// asks the cloud only for the chunks it is missing.
type filesDLJob struct {
	mu          sync.Mutex
	MoveID      string         `json:"moveId"`
	Dir         string         `json:"dir"`
	State       string         `json:"state"` // running | done | failed
	ChunksDone  int            `json:"chunksDone"`
	ChunksTotal int            `json:"chunksTotal"`
	FilesDone   int            `json:"filesDone"`
	FilesTotal  int            `json:"filesTotal"`
	Bytes       int64          `json:"bytes"`
	Err         string         `json:"error,omitempty"`
	Transfers   []fileTransfer `json:"transfers,omitempty"`
}

func (j *filesDLJob) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	return map[string]any{
		"moveId": j.MoveID, "dir": j.Dir, "state": j.State,
		"chunksDone": j.ChunksDone, "chunksTotal": j.ChunksTotal,
		"filesDone": j.FilesDone, "filesTotal": j.FilesTotal,
		"bytes": j.Bytes, "error": j.Err, "transfers": j.Transfers,
	}
}

// apiFilesDownload starts a local download job:
// POST /api/files/download {moveId, dir}. An empty dir uses the
// page's folder field default resolved server-side (the config
// files.downloadDir, else ./relayn-downloads).
func (a *app) apiFilesDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		MoveID string `json:"moveId"`
		Dir    string `json:"dir"`
	}
	if err := readJSON(r, &in); err != nil || in.MoveID == "" {
		writeJSON(w, 400, map[string]string{"error": "moveId is required"})
		return
	}
	dir := in.Dir
	if dir == "" {
		dir = a.filesDownloadDir()
	}
	job := &filesDLJob{MoveID: in.MoveID, Dir: dir, State: "running"}
	a.mu.Lock()
	a.filesDL[in.MoveID] = job
	a.mu.Unlock()
	go func() {
		m, merr := a.stagingManifest(in.MoveID)
		if merr == nil {
			job.mu.Lock()
			job.FilesTotal = m.TotalFiles
			job.ChunksTotal = len(m.Chunks)
			job.mu.Unlock()
		}
		transfers, err := a.assembleMove(in.MoveID, dir, "fetch", "written",
			func(done, total int) {
				job.mu.Lock()
				job.ChunksDone, job.ChunksTotal = done, total
				job.mu.Unlock()
			})
		job.mu.Lock()
		defer job.mu.Unlock()
		if err != nil {
			job.State = "failed"
			job.Err = err.Error()
			return
		}
		job.Transfers = transfers
		job.State = "done"
		done := 0
		var bytes int64
		for _, t := range transfers {
			job.FilesTotal = len(transfers)
			if t.Outcome == "written" {
				done++
				bytes += t.Size
			}
		}
		job.FilesDone = done
		job.Bytes = bytes
		job.ChunksDone = job.ChunksTotal
	}()
	writeJSON(w, 200, map[string]any{"moveId": in.MoveID, "dir": dir, "state": "running"})
}

// apiFilesDownloadStatus reports one download job:
// GET /api/files/download/status?moveId=<id>.
func (a *app) apiFilesDownloadStatus(w http.ResponseWriter, r *http.Request) {
	moveID := r.URL.Query().Get("moveId")
	a.mu.Lock()
	job := a.filesDL[moveID]
	a.mu.Unlock()
	if job == nil {
		writeJSON(w, 200, map[string]any{"moveId": moveID, "state": "idle",
			"filesDone": 0, "filesTotal": 0, "bytes": 0})
		return
	}
	writeJSON(w, 200, job.snapshot())
}

// apiFilesUpload seals one uploaded file as a one-file move on
// the cloud, then queues the signed files-push that writes it
// into a folder on the target machine:
// POST /api/files/upload (multipart: file, machineId, destDir).
// The sealing reuses the send path's own machinery (pack manifest,
// account-key seal, cloud announce + chunk PUTs); the push
// command is queued through the viewer command proxy, so the
// cloud signs it server-side like every operator command.
func (a *app) apiFilesUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeJSON(w, 400, map[string]string{"error": "multipart form required: " + err.Error()})
		return
	}
	machineID := r.FormValue("machineId")
	destDir := r.FormValue("destDir")
	if machineID == "" || destDir == "" {
		writeJSON(w, 400, map[string]string{"error": "machineId and destDir are required"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "file is required"})
		return
	}
	defer file.Close()
	base := filepath.Base(header.Filename)
	if base == "" || base == "." || base == ".." {
		writeJSON(w, 400, map[string]string{"error": "file name is required"})
		return
	}
	stageDir := filepath.Join(a.cfg.App.DataDir, "files-upload")
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	tmpPath := filepath.Join(stageDir, base)
	out, err := os.Create(tmpPath)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := io.Copy(out, file); err != nil {
		_ = out.Close()
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	_ = out.Close()
	st, err := os.Stat(tmpPath)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	moveID := newMoveID()
	manifest, err := pack.BuildManifest(moveID, base, a.cfg.App.MachineName,
		[]pack.SourceFile{{DiskPath: tmpPath, PackPath: base, Category: "files", Size: st.Size()}},
		a.cfg.ChunkSize(), a.cfg.IOBuffer())
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if _, err := a.cloud.Announce(manifest, a.cfg.App.MachineName); err != nil {
		writeJSON(w, 502, map[string]string{"error": "cloud announce: " + err.Error()})
		return
	}
	// Send the sealed chunks (the send path's seal + cloud sink).
	job := &jobState{Manifest: manifest, FileMap: map[string]string{base: tmpPath}, Acked: map[int]bool{}}
	sink := cloudSink{a: a}
	for _, ch := range manifest.Chunks {
		if err := a.sendChunk(job, sink, ch); err != nil {
			writeJSON(w, 502, map[string]string{"error": fmt.Sprintf("send chunk %d: %v", ch.Index, err)})
			return
		}
	}
	_ = a.cloud.SetStatus(moveID, "sent")
	// Queue the signed files-push for the target machine.
	payload, _ := json.Marshal(map[string]any{"moveId": moveID, "destDir": destDir})
	code, raw, err := a.viewerCloud("POST", "/api/headless/commands", machineID,
		map[string]any{"type": "files-push", "payload": json.RawMessage(payload)})
	if err != nil || code >= 300 {
		writeJSON(w, 502, map[string]string{"error": fmt.Sprintf("queue files-push: %d %s %v", code, string(raw), err)})
		return
	}
	var queued struct {
		CommandID string `json:"commandId"`
	}
	if err := json.Unmarshal(raw, &queued); err != nil || queued.CommandID == "" {
		writeJSON(w, 502, map[string]string{"error": "files-push queued without a command id; the machine was not asked to write the file"})
		return
	}
	writeJSON(w, 200, map[string]any{
		"moveId": moveID, "commandId": queued.CommandID, "name": base, "size": st.Size(),
	})
}

// apiViewerResult reads one queued command's state/result back:
// GET /api/viewer/result/{commandId}.
func (a *app) apiViewerResult(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/viewer/result/")
	if id == "" || strings.Contains(id, "/") {
		w.WriteHeader(404)
		return
	}
	code, raw, err := a.viewerCloud("GET", "/api/headless/commands/"+id, "", nil)
	proxyCloudJSON(w, code, raw, err)
}

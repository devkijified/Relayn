package main

// The Files door: operator-driven file browsing, fetch and push
// over the existing headless command channel (see headless.go).
//
//   "files-browse" {prefix, offset, limit}   UNSIGNED like browse.
//     The browse command's result shape, with every child also
//     carrying its file system modification time (modTime,
//     RFC3339).
//   "files-fetch" {moveName, paths:[concrete file paths]}
//     SIGNED like start, verified first. Folder pulls are refused
//     by name: the operator (the Viewer app) expands folders to
//     concrete files first and the user confirms the exact list
//     before anything is queued (the confirm rule). Execution
//     reuses the start path (job record, dedup on redelivery,
//     launchJob) so the files land on the cloud as a normal sealed
//     move; progress rides the heartbeat like start. The result
//     is {status:"sent", moveId, transfers:[{direction:"fetch",
//     path, size, outcome:"sent"}]}.
//   "files-push" {moveId, destDir}   SIGNED like start, verified
//     first. The engine downloads that move from the cloud (the
//     import side's machinery: manifest, sealed chunks, account
//     key decrypt, per-file SHA-256 verification) and writes each
//     file into destDir by its manifest relative path. A hash
//     mismatch fails that file loudly in the result and the bad
//     bytes are never written. The result is {status:"done",
//     moveId, destDir, transfers:[{direction:"push", path, size,
//     outcome:"written"|"failed: <reason>"}]}.
//
// Capability: enroll/heartbeat capabilities carry "files" from
// config. When the files block is disabled, all three commands
// refuse with the plain filesDisabled message and nothing is read
// or written.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"relayn-mover/internal/model"
	"relayn-mover/internal/pack"
)

// filesDisabledMessage is the one plain refusal every files
// command gives when the door is turned off in config. It is the
// filesDisabled message string verbatim.
const filesDisabledMessage = "Files is turned off on this machine (disabled in config)."

// fileTransfer is one ledger-shaped transfer record: the unit the
// files command results carry, the cloud files ledger folds, and
// the Viewer download status reports.
type fileTransfer struct {
	Direction string `json:"direction"` // fetch | push
	Path      string `json:"path"`      // manifest (pack) path
	Size      int64  `json:"size"`
	Outcome   string `json:"outcome"` // sent | written | failed: <reason>
}

// ---------- files-browse ----------

func (r *hlRunner) execFilesBrowse(cmd hlCommand, obj map[string]any) {
	if !r.a.cfg.Files.Enabled {
		r.postResult(cmd.ID, map[string]any{"error": filesDisabledMessage})
		return
	}
	prefix := payloadString(obj, "prefix")
	offset := payloadInt(obj, "offset")
	limit := payloadInt(obj, "limit")
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	idx := r.headlessIndex()
	resp, ok := idx.filesChildren(prefix, offset, limit)
	if !ok {
		r.postResult(cmd.ID, map[string]any{"error": "no such folder in the inventory: " + prefix})
		return
	}
	r.postResult(cmd.ID, resp)
}

// ---------- files-fetch ----------

func (r *hlRunner) execFilesFetch(cmd hlCommand, obj map[string]any) {
	if !r.a.cfg.Files.Enabled {
		r.postResult(cmd.ID, map[string]any{"error": filesDisabledMessage})
		return
	}
	if !verifyCommandSignature(r.client.secret, cmd) {
		log.Printf("headless: REFUSED files-fetch command %s: signature verification failed; nothing was fetched", cmd.ID)
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: files-fetch refused",
		})
		return
	}
	paths := payloadStrings(obj, "paths")
	if len(paths) == 0 {
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "files-fetch command carries no paths: a verified fetch names concrete files",
		})
		return
	}
	// The confirm rule, enforced on the machine: every named path
	// must be a concrete file. A folder is refused BY NAME: the
	// operator expands folders to concrete files and the user
	// confirms that exact list before anything is queued.
	idx := r.headlessIndex()
	for _, p := range paths {
		if _, isFile := idx.byPath[p]; isFile {
			continue
		}
		if _, isFolder := idx.nodes[p]; isFolder {
			r.postResult(cmd.ID, map[string]any{
				"status": "refused",
				"error":  "files-fetch refused: " + p + " is a folder; expand folders to concrete files first and confirm the list",
			})
			return
		}
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "files-fetch refused: file not found in inventory: " + p,
		})
		return
	}
	if _, _, busy := r.activeJob(); busy {
		r.postResult(cmd.ID, map[string]any{
			"status": "busy",
			"error":  "machine is busy with job " + r.cur.CommandID + "; files-fetch refused",
		})
		return
	}
	name := payloadString(obj, "moveName")
	if name == "" {
		name = "Files from " + r.a.cfg.App.MachineName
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
	r.cur = &hlJobRecord{
		CommandID: cmd.ID, MoveID: job.Manifest.MoveID, Name: name,
		Paths: paths, Phase: "packing", Kind: "files-fetch",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	r.saveJobRecord()
	log.Printf("headless: files-fetch command %s verified and started: move %s, %d file(s)",
		cmd.ID, job.Manifest.MoveID, len(paths))
}

// ---------- files-push and the shared move assembly ----------

// resolveFilesDestDir resolves a files-push destination. An
// absolute path is used as given. A "files/<Folder>/..." target is
// resolved against the target profile's known folders the way
// imports resolve (the FolderSet the app resolves, config folder
// overrides included): files/Documents/... lands in the profile's
// Documents, any other top folder keeps its name under the
// profile, and a bare "files" means the profile root. Any other
// relative path is used as given (the fake/Linux path).
func (a *app) resolveFilesDestDir(destDir string) (string, error) {
	if destDir == "" {
		return "", fmt.Errorf("files-push carries no destDir")
	}
	if destDir == "files" || strings.HasPrefix(destDir, "files/") {
		rest := strings.TrimPrefix(strings.TrimPrefix(destDir, "files"), "/")
		fs := a.folders()
		if rest == "" {
			if fs.Profile == "" {
				return "", fmt.Errorf("the user profile folder could not be found on this machine")
			}
			return fs.Profile, nil
		}
		segs := strings.Split(rest, "/")
		name, tail := segs[0], segs[1:]
		known := map[string]string{
			"documents": fs.Documents, "desktop": fs.Desktop, "downloads": fs.Downloads,
			"pictures": fs.Pictures, "videos": fs.Videos, "music": fs.Music,
		}
		root, isKnown := known[strings.ToLower(name)]
		if !isKnown {
			if fs.Profile == "" {
				return "", fmt.Errorf("the user profile folder could not be found on this machine")
			}
			root = filepath.Join(fs.Profile, name)
		} else if root == "" {
			return "", fmt.Errorf("the %s folder could not be found on this machine", name)
		}
		parts := append([]string{root}, tail...)
		return filepath.Join(parts...), nil
	}
	return destDir, nil
}

// assembleMove downloads a move from the cloud and writes its
// files under destRoot, each by its manifest relative path. It
// reuses the import side's cloud fetch machinery: the manifest
// and sealed chunks come through the staging area (chunks already
// staged are never pulled again, so an interrupted run resumes by
// asking only for missing chunks), chunks are opened with the
// account key, every chunk's SHA-256 is checked as it passes,
// and the whole file's SHA-256 is verified against the manifest
// before the file is renamed into place: bad bytes are never
// written. A file that fails is named loudly in its transfer
// outcome and the rest still land. onChunks, when set, reports
// (chunks staged, chunks total) as the fetch progresses.
func (a *app) assembleMove(moveID, destRoot, direction, successOutcome string, onChunks func(done, total int)) ([]fileTransfer, error) {
	m, err := a.stagingManifest(moveID)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(a.stagingDir(moveID), "chunks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	// Pull the missing chunks in passes. The cloud store's
	// Present list is what the staging check reads back each
	// pass: chunks already on this disk are skipped, so a run
	// interrupted mid-download resumes with only the missing
	// chunks. A few no-progress passes are tolerated, then the
	// files those chunks belong to fail loudly below.
	stalls := 0
	for {
		have := map[int]bool{}
		for _, n := range a.localChunks(moveID) {
			have[n] = true
		}
		if onChunks != nil {
			onChunks(len(have), len(m.Chunks))
		}
		missing := []model.ChunkMeta{}
		for _, ch := range m.Chunks {
			if !have[ch.Index] {
				missing = append(missing, ch)
			}
		}
		if len(missing) == 0 {
			break
		}
		before := len(have)
		perr := a.pullChunks(moveID, dir, missing)
		now := len(a.localChunks(moveID))
		if perr == nil {
			continue
		}
		if now > before {
			stalls = 0
			continue
		}
		stalls++
		if stalls >= 3 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	byFile := map[string][]model.ChunkMeta{}
	for _, ch := range m.Chunks {
		byFile[ch.Path] = append(byFile[ch.Path], ch)
	}
	transfers := []fileTransfer{}
	for _, f := range m.Files {
		tr := fileTransfer{Direction: direction, Path: f.Path, Size: f.Size, Outcome: successOutcome}
		fail := func(reason string) {
			tr.Outcome = "failed: " + reason
			transfers = append(transfers, tr)
		}
		rel := filepath.Clean(filepath.FromSlash(f.Path))
		if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			fail("manifest path escapes the destination folder: " + f.Path)
			continue
		}
		dest := filepath.Join(destRoot, rel)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			fail(err.Error())
			continue
		}
		// Assemble to a temp file in the destination folder and
		// rename only after the whole-file hash verifies: a bad
		// chunk or a corrupt assembly never lands as the file.
		tmp := dest + ".relayn-part"
		out, err := os.Create(tmp)
		if err != nil {
			fail(err.Error())
			continue
		}
		fh := sha256.New()
		w := io.MultiWriter(out, fh)
		bad := ""
		for _, ch := range byFile[f.Path] {
			raw, err := os.ReadFile(filepath.Join(dir, fmt.Sprint(ch.Index)))
			if err != nil {
				bad = fmt.Sprintf("chunk %d missing or corrupt", ch.Index)
				break
			}
			plain, err := a.open(raw)
			if err != nil || pack.SHA256Hex(plain) != ch.SHA256 {
				bad = fmt.Sprintf("chunk %d missing or corrupt", ch.Index)
				break
			}
			if _, err := w.Write(plain); err != nil {
				bad = err.Error()
				break
			}
		}
		_ = out.Close()
		if bad != "" {
			_ = os.Remove(tmp)
			fail(bad)
			continue
		}
		if f.SHA256 != "" && hex.EncodeToString(fh.Sum(nil)) != f.SHA256 {
			_ = os.Remove(tmp)
			fail("file hash mismatch after assembly")
			continue
		}
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.Remove(tmp)
			fail(err.Error())
			continue
		}
		if f.ModTime > 0 {
			mt := time.Unix(f.ModTime, 0)
			_ = os.Chtimes(dest, mt, mt)
		}
		transfers = append(transfers, tr)
	}
	return transfers, nil
}

func (r *hlRunner) execFilesPush(cmd hlCommand, obj map[string]any) {
	if !r.a.cfg.Files.Enabled {
		r.postResult(cmd.ID, map[string]any{"error": filesDisabledMessage})
		return
	}
	if !verifyCommandSignature(r.client.secret, cmd) {
		log.Printf("headless: REFUSED files-push command %s: signature verification failed; nothing was written", cmd.ID)
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: files-push refused",
		})
		return
	}
	moveID := payloadString(obj, "moveId")
	if moveID == "" {
		r.postResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "files-push command carries no moveId",
		})
		return
	}
	destDir, err := r.a.resolveFilesDestDir(payloadString(obj, "destDir"))
	if err != nil {
		r.postResult(cmd.ID, map[string]any{"status": "refused", "error": err.Error()})
		return
	}
	transfers, err := r.a.assembleMove(moveID, destDir, "push", "written", nil)
	if err != nil {
		log.Printf("headless: files-push command %s failed: %v", cmd.ID, err)
		r.postResult(cmd.ID, map[string]any{"status": "failed", "moveId": moveID, "destDir": destDir, "error": err.Error()})
		return
	}
	r.postResult(cmd.ID, map[string]any{
		"status": "done", "moveId": moveID, "destDir": destDir, "transfers": transfers,
	})
	log.Printf("headless: files-push command %s done: move %s into %s (%d file(s))",
		cmd.ID, moveID, destDir, len(transfers))
}

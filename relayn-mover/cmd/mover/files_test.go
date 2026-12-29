package main

// Files door unit tests: browse scoping across profiles with
// modTimes, the fetch and push round trips against a local test
// cloud, the disabled-config refusal for all three commands, and
// the confirm rule fences (folders, empty paths, unsigned).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"relayn-mover/internal/config"
	"relayn-mover/internal/model"
	"relayn-mover/internal/pack"
)

// filesTestCloud is a small in-process cloud for the files tests:
// the move store (announce, manifest, chunks, status) plus the
// headless result sink and heartbeat the engine posts to.
type filesTestCloud struct {
	mu        sync.Mutex
	manifests map[string]model.Manifest
	chunks    map[string]map[int][]byte
	results   map[string]map[string]any
}

func newFilesTestCloud() *filesTestCloud {
	return &filesTestCloud{
		manifests: map[string]model.Manifest{},
		chunks:    map[string]map[int][]byte{},
		results:   map[string]map[string]any{},
	}
}

func (c *filesTestCloud) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/machines", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":"true"}`))
	})
	mux.HandleFunc("/api/moves", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			c.mu.Lock()
			defer c.mu.Unlock()
			out := []model.MoveMeta{}
			for id, m := range c.manifests {
				out = append(out, model.MoveMeta{MoveID: id, Name: m.Name,
					TotalBytes: m.TotalBytes, TotalFiles: m.TotalFiles,
					Chunks: len(m.Chunks), Status: "sent"})
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		var in struct {
			MoverName string         `json:"moverName"`
			Manifest  model.Manifest `json:"manifest"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			w.WriteHeader(400)
			return
		}
		c.mu.Lock()
		c.manifests[in.Manifest.MoveID] = in.Manifest
		if c.chunks[in.Manifest.MoveID] == nil {
			c.chunks[in.Manifest.MoveID] = map[int][]byte{}
		}
		c.mu.Unlock()
		_ = json.NewEncoder(w).Encode(model.MoveMeta{MoveID: in.Manifest.MoveID, Status: "announced"})
	})
	mux.HandleFunc("/api/moves/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/moves/")
		parts := strings.Split(rest, "/")
		moveID := parts[0]
		switch {
		case len(parts) == 2 && parts[1] == "manifest":
			c.mu.Lock()
			m, ok := c.manifests[moveID]
			c.mu.Unlock()
			if !ok {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(m)
		case len(parts) == 2 && parts[1] == "status":
			_, _ = w.Write([]byte(`{"ok":"true"}`))
		case len(parts) == 2 && parts[1] == "chunks":
			c.mu.Lock()
			present := []int{}
			for n := range c.chunks[moveID] {
				present = append(present, n)
			}
			c.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"present": present})
		case len(parts) == 3 && parts[1] == "chunks":
			var n int
			_, _ = fmt.Sscanf(parts[2], "%d", &n)
			if r.Method == "PUT" {
				b := make([]byte, 0)
				buf := make([]byte, 64<<10)
				for {
					m, err := r.Body.Read(buf)
					b = append(b, buf[:m]...)
					if err != nil {
						break
					}
				}
				c.mu.Lock()
				if c.chunks[moveID] == nil {
					c.chunks[moveID] = map[int][]byte{}
				}
				c.chunks[moveID][n] = b
				c.mu.Unlock()
				_, _ = w.Write([]byte(`{"ok":"true"}`))
				return
			}
			c.mu.Lock()
			b, ok := c.chunks[moveID][n]
			c.mu.Unlock()
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(b)
		default:
			w.WriteHeader(404)
		}
	})
	mux.HandleFunc("/api/headless/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":"true"}`))
	})
	mux.HandleFunc("/api/headless/commands/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 5 || parts[4] != "result" {
			w.WriteHeader(404)
			return
		}
		var body struct {
			Result map[string]any `json:"result"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.mu.Lock()
		c.results[parts[3]] = body.Result
		c.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":"true"}`))
	})
	return mux
}

func (c *filesTestCloud) result(id string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.results[id]
}

// filesFixture builds an app + headless runner over two fake
// profiles (profA, profB) against the test cloud.
func filesFixture(t *testing.T, enabled bool) (*app, *hlRunner, *filesTestCloud, string, string) {
	t.Helper()
	tc := newFilesTestCloud()
	srv := httptest.NewServer(tc.handler())
	t.Cleanup(srv.Close)
	base := t.TempDir()
	profA := filepath.Join(base, "profA")
	profB := filepath.Join(base, "profB")
	write := func(root, rel, content string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	aFile := write(profA, "Documents/a.txt", "alpha file content\n")
	write(profA, "Music/song.bin", "song-bytes")
	write(profB, "Documents/b.txt", "bravo file content\n")
	known := time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := os.Chtimes(aFile, known, known); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Account.ID = "files-test-account"
	cfg.Server.URL = srv.URL
	cfg.App.DataDir = filepath.Join(base, "data")
	cfg.App.MachineName = "files-machine"
	cfg.Headless.Profiles = []string{profA, profB}
	cfg.Mover.Categories = map[string]bool{"files": true, "appData": false, "setup": false, "browserPrep": false}
	cfg.Transfer.ChunkSizeBytes = 1024
	cfg.Transfer.ParallelStreams = 2
	cfg.Files.Enabled = enabled
	a := newApp(cfg)
	r := newHLRunner(a)
	r.client.machineID = "machine-files-test"
	r.client.secret = "files-secret-0123456789"
	return a, r, tc, profA, profB
}

func signedFilesCmd(t *testing.T, r *hlRunner, id, typ string, payload map[string]any) hlCommand {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	cmd := hlCommand{ID: id, Type: typ, Payload: raw}
	sig, err := signCommand(r.client.secret, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Signature = sig
	return cmd
}

func TestFilesBrowseAcrossProfilesWithModTimes(t *testing.T) {
	_, r, tc, _, _ := filesFixture(t, true)
	if !r.capabilities()["files"] {
		t.Fatal("capabilities must report files=true when enabled")
	}
	r.execute(hlCommand{ID: "fb-profiles", Type: "files-browse",
		Payload: json.RawMessage(`{"prefix":"profiles"}`)})
	res := tc.result("fb-profiles")
	children, ok := res["children"].([]any)
	if !ok || len(children) != 2 {
		t.Fatalf("profiles browse = %v, want 2 profile children", res)
	}
	names := map[string]bool{}
	for _, c := range children {
		cm, _ := c.(map[string]any)
		names[fmt.Sprint(cm["name"])] = true
		if cm["modTime"] == nil || cm["modTime"] == "" {
			t.Fatalf("profile child carries no modTime: %v", cm)
		}
	}
	if !names["profA"] || !names["profB"] {
		t.Fatalf("browse must span more than one profile, got %v", names)
	}
	r.execute(hlCommand{ID: "fb-docs", Type: "files-browse",
		Payload: json.RawMessage(`{"prefix":"profiles/profA/files/Documents","offset":0,"limit":50}`)})
	res = tc.result("fb-docs")
	children, ok = res["children"].([]any)
	if !ok || len(children) != 1 {
		t.Fatalf("documents browse = %v", res)
	}
	cm, _ := children[0].(map[string]any)
	if cm["kind"] != "file" || cm["name"] != "a.txt" {
		t.Fatalf("file child = %v", cm)
	}
	if cm["modTime"] != "2021-03-04T05:06:07Z" {
		t.Fatalf("file modTime = %v, want the stamped RFC3339 time", cm["modTime"])
	}
	if int64(cm["size"].(float64)) != int64(len("alpha file content\n")) {
		t.Fatalf("file size = %v", cm["size"])
	}
	// The other profile browses too.
	r.execute(hlCommand{ID: "fb-docs-b", Type: "files-browse",
		Payload: json.RawMessage(`{"prefix":"profiles/profB/files/Documents"}`)})
	res = tc.result("fb-docs-b")
	children, _ = res["children"].([]any)
	if len(children) != 1 {
		t.Fatalf("profB documents browse = %v", res)
	}
	cm, _ = children[0].(map[string]any)
	if cm["name"] != "b.txt" || cm["modTime"] == nil || cm["modTime"] == "" {
		t.Fatalf("profB file child = %v", cm)
	}
}

func waitFilesJob(t *testing.T, a *app, moveID string) string {
	t.Helper()
	end := time.Now().Add(60 * time.Second)
	for time.Now().Before(end) {
		job, err := a.loadJob(moveID)
		if err == nil {
			job.mu.Lock()
			st := job.Status
			job.mu.Unlock()
			if terminalStatus(st) {
				return st
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("job %s never reached a terminal state", moveID)
	return ""
}

func TestFilesFetchRoundTrip(t *testing.T) {
	a, r, tc, _, _ := filesFixture(t, true)
	packPath := "profiles/profA/files/Documents/a.txt"
	cmd := signedFilesCmd(t, r, "ff-1", "files-fetch", map[string]any{
		"moveName": "Files test pull", "paths": []string{packPath},
	})
	r.execute(cmd)
	if r.cur == nil || r.cur.MoveID == "" {
		t.Fatalf("files-fetch did not start a job: %+v", r.cur)
	}
	moveID := r.cur.MoveID
	if st := waitFilesJob(t, a, moveID); st != "sent" {
		t.Fatalf("fetch job status = %s", st)
	}
	// The completion result rides the heartbeat like start.
	r.heartbeat()
	res := tc.result("ff-1")
	if res == nil || res["status"] != "sent" || res["moveId"] != moveID {
		t.Fatalf("fetch result = %v", res)
	}
	transfers, ok := res["transfers"].([]any)
	if !ok || len(transfers) != 1 {
		t.Fatalf("fetch transfers = %v", res["transfers"])
	}
	tr, _ := transfers[0].(map[string]any)
	if tr["direction"] != "fetch" || tr["path"] != packPath || tr["outcome"] != "sent" ||
		int64(tr["size"].(float64)) != int64(len("alpha file content\n")) {
		t.Fatalf("fetch transfer entry = %v", tr)
	}
	// Assemble the move back off the cloud and hash-verify.
	outDir := t.TempDir()
	got, err := a.assembleMove(moveID, outDir, "fetch", "written", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Outcome != "written" {
		t.Fatalf("assembled transfers = %v", got)
	}
	b, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(packPath)))
	if err != nil {
		t.Fatal(err)
	}
	if pack.SHA256Hex(b) != pack.SHA256Hex([]byte("alpha file content\n")) {
		t.Fatalf("assembled bytes hash mismatch: %q", b)
	}
}

// sealFilesMove packs one file into a sealed move on the test
// cloud through the app's own send machinery.
func sealFilesMove(t *testing.T, a *app, moveID, diskPath, packPath string) model.Manifest {
	t.Helper()
	st, err := os.Stat(diskPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := pack.BuildManifest(moveID, packPath, "files-machine",
		[]pack.SourceFile{{DiskPath: diskPath, PackPath: packPath, Category: "files", Size: st.Size()}},
		a.cfg.ChunkSize(), a.cfg.IOBuffer())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.cloud.Announce(m, "files-machine"); err != nil {
		t.Fatal(err)
	}
	job := &jobState{Manifest: m, FileMap: map[string]string{packPath: diskPath}, Acked: map[int]bool{}}
	sink := cloudSink{a: a}
	for _, ch := range m.Chunks {
		if err := a.sendChunk(job, sink, ch); err != nil {
			t.Fatal(err)
		}
	}
	_ = a.cloud.SetStatus(moveID, "sent")
	return m
}

func TestFilesPushRoundTrip(t *testing.T) {
	a, r, tc, _, _ := filesFixture(t, true)
	src := filepath.Join(t.TempDir(), "hello.txt")
	content := []byte("push me to the machine\n" + strings.Repeat("0123456789", 40))
	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatal(err)
	}
	sealFilesMove(t, a, "move-push-1", src, "hello.txt")
	destDir := filepath.Join(t.TempDir(), "dest")
	cmd := signedFilesCmd(t, r, "fp-1", "files-push", map[string]any{
		"moveId": "move-push-1", "destDir": destDir,
	})
	r.execute(cmd)
	res := tc.result("fp-1")
	if res == nil || res["status"] != "done" || res["moveId"] != "move-push-1" || res["destDir"] != destDir {
		t.Fatalf("push result = %v", res)
	}
	transfers, ok := res["transfers"].([]any)
	if !ok || len(transfers) != 1 {
		t.Fatalf("push transfers = %v", res)
	}
	tr, _ := transfers[0].(map[string]any)
	if tr["direction"] != "push" || tr["path"] != "hello.txt" || tr["outcome"] != "written" {
		t.Fatalf("push transfer entry = %v", tr)
	}
	b, err := os.ReadFile(filepath.Join(destDir, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if pack.SHA256Hex(b) != pack.SHA256Hex(content) {
		t.Fatal("pushed bytes differ from the sealed source")
	}
}

func TestFilesPushHashMismatchFailsLoudly(t *testing.T) {
	a, r, tc, _, _ := filesFixture(t, true)
	src := filepath.Join(t.TempDir(), "corrupt.txt")
	if err := os.WriteFile(src, []byte("good bytes in a sealed move"), 0o644); err != nil {
		t.Fatal(err)
	}
	sealFilesMove(t, a, "move-push-bad", src, "corrupt.txt")
	// Corrupt the sealed chunk in the cloud store.
	tc.mu.Lock()
	tc.chunks["move-push-bad"][0] = []byte{0x01, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9}
	tc.mu.Unlock()
	destDir := filepath.Join(t.TempDir(), "dest")
	cmd := signedFilesCmd(t, r, "fp-bad", "files-push", map[string]any{
		"moveId": "move-push-bad", "destDir": destDir,
	})
	r.execute(cmd)
	res := tc.result("fp-bad")
	transfers, ok := res["transfers"].([]any)
	if !ok || len(transfers) != 1 {
		t.Fatalf("push transfers = %v", res)
	}
	tr, _ := transfers[0].(map[string]any)
	outcome, _ := tr["outcome"].(string)
	if !strings.HasPrefix(outcome, "failed:") {
		t.Fatalf("corrupt push outcome = %q, want a loud failure", outcome)
	}
	if _, err := os.Stat(filepath.Join(destDir, "corrupt.txt")); !os.IsNotExist(err) {
		t.Fatalf("bad bytes were written to the destination: %v", err)
	}
}

func TestFilesDisabledRefusesAllThree(t *testing.T) {
	_, r, tc, _, _ := filesFixture(t, false)
	if r.capabilities()["files"] {
		t.Fatal("capabilities must report files=false when disabled")
	}
	r.execute(hlCommand{ID: "fd-browse", Type: "files-browse", Payload: json.RawMessage(`{"prefix":""}`)})
	fetch := signedFilesCmd(t, r, "fd-fetch", "files-fetch", map[string]any{
		"paths": []string{"profiles/profA/files/Documents/a.txt"}})
	r.execute(fetch)
	push := signedFilesCmd(t, r, "fd-push", "files-push", map[string]any{
		"moveId": "move-x", "destDir": t.TempDir()})
	r.execute(push)
	for _, id := range []string{"fd-browse", "fd-fetch", "fd-push"} {
		res := tc.result(id)
		if res == nil || res["error"] != filesDisabledMessage {
			t.Fatalf("disabled %s result = %v, want the plain disabled refusal", id, res)
		}
	}
	if r.cur != nil {
		t.Fatal("a disabled files-fetch must not start a job")
	}
}

func TestFilesFetchConfirmRuleFences(t *testing.T) {
	_, r, tc, _, _ := filesFixture(t, true)
	// Unsigned: refused, nothing started.
	r.execute(hlCommand{ID: "fc-unsigned", Type: "files-fetch",
		Payload: json.RawMessage(`{"paths":["profiles/profA/files/Documents/a.txt"]}`)})
	if res := tc.result("fc-unsigned"); res == nil || res["status"] != "refused" {
		t.Fatalf("unsigned fetch result = %v, want refused", res)
	}
	// Empty paths: refused.
	empty := signedFilesCmd(t, r, "fc-empty", "files-fetch", map[string]any{"paths": []string{}})
	r.execute(empty)
	if res := tc.result("fc-empty"); res == nil || res["status"] != "refused" {
		t.Fatalf("empty fetch result = %v, want refused", res)
	}
	// A directory in the paths: refused, naming it.
	dirPath := "profiles/profA/files/Documents"
	dirCmd := signedFilesCmd(t, r, "fc-dir", "files-fetch", map[string]any{"paths": []string{dirPath}})
	r.execute(dirCmd)
	res := tc.result("fc-dir")
	errText, _ := res["error"].(string)
	if res == nil || res["status"] != "refused" || !strings.Contains(errText, dirPath) {
		t.Fatalf("folder fetch result = %v, want refused naming the folder", res)
	}
	if r.cur != nil {
		t.Fatal("refused fetches must not start a job")
	}
	// Unsigned push: refused too.
	r.execute(hlCommand{ID: "fc-push-unsigned", Type: "files-push",
		Payload: json.RawMessage(`{"moveId":"move-x","destDir":"/tmp/x"}`)})
	if res := tc.result("fc-push-unsigned"); res == nil || res["status"] != "refused" {
		t.Fatalf("unsigned push result = %v, want refused", res)
	}
}

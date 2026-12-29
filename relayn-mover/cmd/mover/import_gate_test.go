package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"relayn-mover/internal/config"
	"relayn-mover/internal/model"
	"relayn-mover/internal/pack"
)

// fakeGateCloud is a stand-in cloud store for the import gate
// tests: it lists one move with a settable status, reports a
// settable set of held chunks, and never serves a chunk body, so
// any chunk the Admin does not already hold stays missing.
type fakeGateCloud struct {
	status  string
	present map[int]bool
	meta    model.MoveMeta
}

func (f *fakeGateCloud) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		rest := strings.TrimPrefix(r.URL.Path, "/api/moves")
		switch {
		case r.URL.Path == "/api/moves":
			_ = json.NewEncoder(w).Encode([]model.MoveMeta{f.meta})
		case strings.HasSuffix(rest, "/chunks"):
			present := []int{}
			for n := range f.present {
				present = append(present, n)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"present": present})
		default:
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not held"})
		}
	})
}

// gateFixture builds an app pointed at the fake cloud, with a
// one-file, four-chunk manifest already staged, the way an inbox
// import would find it after the manifest fetch.
func gateFixture(t *testing.T, fc *fakeGateCloud) (*app, string, [][]byte) {
	t.Helper()
	srv := httptest.NewServer(fc.handler(t))
	t.Cleanup(srv.Close)
	dataDir := t.TempDir()
	machine := t.TempDir()
	cfg := config.Config{}
	cfg.Server.URL = srv.URL
	cfg.Account.ID = "gate-test-account"
	cfg.App.DataDir = dataDir
	cfg.App.RequestTimeoutSec = 10
	cfg.Transfer.ChunkTimeoutSec = 10
	cfg.Transfer.ParallelStreams = 2
	cfg.Folders = map[string]string{
		"profile": machine, "documents": filepath.Join(machine, "Documents"),
		"desktop": filepath.Join(machine, "Desktop"), "downloads": filepath.Join(machine, "Downloads"),
		"pictures": filepath.Join(machine, "Pictures"), "videos": filepath.Join(machine, "Videos"),
		"music": filepath.Join(machine, "Music"), "roaming": filepath.Join(machine, "AppData", "Roaming"),
		"local":    filepath.Join(machine, "AppData", "Local"),
		"fontsDir": filepath.Join(machine, "AppData", "Local", "Microsoft", "Windows", "Fonts"),
	}
	a := newApp(cfg)
	plain := []byte("gate test payload, split across four chunks for the import gate")
	var chunks [][]byte
	var metas []model.ChunkMeta
	off := int64(0)
	for i := 0; i < 4; i++ {
		lo := i * len(plain) / 4
		hi := (i + 1) * len(plain) / 4
		c := plain[lo:hi]
		chunks = append(chunks, c)
		metas = append(metas, model.ChunkMeta{Index: i, Path: "documents/a.txt",
			Offset: off, Size: int64(len(c)), SHA256: pack.SHA256Hex(c)})
		off += int64(len(c))
	}
	m := model.Manifest{
		MoveID: "move-gate-1", Name: "Move from gate", SourceName: "gate-source",
		Files: []model.FileMeta{{Path: "documents/a.txt", Category: "documents",
			Size: int64(len(plain)), SHA256: pack.SHA256Hex(plain), Chunks: 4}},
		Chunks: metas, TotalBytes: int64(len(plain)), TotalFiles: 1,
	}
	fc.meta = model.MoveMeta{MoveID: m.MoveID, Status: fc.status, Chunks: 4, TotalFiles: 1}
	if err := saveJSON(filepath.Join(a.stagingDir(m.MoveID), "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	return a, m.MoveID, chunks
}

// A cloud move still in "sending" with only some chunks arrived is
// refused at once: the import returns the still-transferring error,
// the tracker never enters the waiting state, and no report is
// written. This is the exact shape of the 2026-10-26 live defect.
func TestImportRefusesStillTransferringCloudMove(t *testing.T) {
	fc := &fakeGateCloud{status: "sending", present: map[int]bool{0: true, 1: true}}
	a, moveID, _ := gateFixture(t, fc)
	start := time.Now()
	_, err := a.importMove(moveID, model.Selection{All: true}, false)
	elapsed := time.Since(start)
	var refusal *stillTransferringError
	if !errors.As(err, &refusal) {
		t.Fatalf("import error = %v, want a stillTransferringError", err)
	}
	if refusal.Arrived != 2 || refusal.Total != 4 {
		t.Fatalf("refusal = %+v, want 2 of 4 chunks arrived", refusal)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("refusal took %v; an import of a transferring move must answer promptly", elapsed)
	}
	snap, ok := a.importSnapshot(moveID)
	if !ok {
		t.Fatal("no import tracker for the refused import")
	}
	if snap["status"] == "waiting" {
		t.Fatal("tracker entered the waiting state for a cloud move")
	}
	if snap["status"] != "failed" || !strings.Contains(fmt.Sprint(snap["error"]), "still transferring") {
		t.Fatalf("tracker = %v, want failed with the still-transferring message", snap)
	}
	if _, err := os.Stat(filepath.Join(a.stagingDir(moveID), "report.json")); !os.IsNotExist(err) {
		t.Fatal("a report was written for a refused import")
	}
}

// A "sent" move with a chunk missing from the cloud store imports
// what it can and fails the affected file honestly in the report,
// naming the missing chunk, promptly and without ever waiting.
func TestImportSentMoveWithMissingCloudChunk(t *testing.T) {
	fc := &fakeGateCloud{status: "sent", present: map[int]bool{0: true, 1: true}}
	a, moveID, chunks := gateFixture(t, fc)
	dir := filepath.Join(a.stagingDir(moveID), "chunks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		sealed, err := a.seal(chunks[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), sealed, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	rep, err := a.importMove(moveID, model.Selection{All: true}, false)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("import of a sent move returned error: %v", err)
	}
	if elapsed > 20*time.Second {
		t.Fatalf("import took %v; a missing store chunk must fail promptly, not wait", elapsed)
	}
	if len(rep.Moved) != 0 || len(rep.Failed) != 1 {
		t.Fatalf("report moved=%v failed=%v, want exactly one failed file", rep.Moved, rep.Failed)
	}
	if rep.Failed[0].Path != "documents/a.txt" || !strings.Contains(rep.Failed[0].Reason, "chunk 2") {
		t.Fatalf("failure = %+v, want documents/a.txt naming chunk 2", rep.Failed[0])
	}
	snap, _ := a.importSnapshot(moveID)
	if snap["status"] == "waiting" {
		t.Fatal("tracker entered the waiting state for a cloud move")
	}
}

package main

// The host-log door, pinned: the tail helper honours BOTH caps
// (lines and bytes) and only ever reads; the host-log command
// is fenced by the machine-secret signature exactly like start
// and desk-end, and answers with the log tail as its result; a
// refused desk-open carries the newest log lines in its error
// result, so one press tells the whole story.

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

	"relayn-mover/internal/config"
)

func writeHostLog(t *testing.T, dir string, lines []string) string {
	t.Helper()
	path := filepath.Join(dir, "host.log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func numberedLines(prefix string, n int, pad int) []string {
	out := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		line := fmt.Sprintf("%s %d", prefix, i)
		if pad > len(line) {
			line += strings.Repeat(".", pad-len(line))
		}
		out = append(out, line)
	}
	return out
}

func TestHostLogTailLineCap(t *testing.T) {
	dir := t.TempDir()
	path := writeHostLog(t, dir, numberedLines("line", 300, 0))
	text, n, truncated, err := hostLogTail(path, 200, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if n != 200 || !truncated {
		t.Fatalf("tail = %d lines, truncated=%v; want 200 lines, truncated", n, truncated)
	}
	if !strings.HasPrefix(text, "line 101\n") || !strings.HasSuffix(text, "line 300") {
		t.Fatalf("tail spans the wrong lines: %.40q ... %.40q", text, text)
	}
}

func TestHostLogTailByteCap(t *testing.T) {
	dir := t.TempDir()
	// 500 lines of exactly 100 bytes each: about 50 KB on disk.
	path := writeHostLog(t, dir, numberedLines("logline", 500, 100))
	text, n, truncated, err := hostLogTail(path, 200, 8192)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Fatal("a byte-capped tail must report truncated")
	}
	if len(text) > 8192 {
		t.Fatalf("tail carries %d bytes, over the 8192 byte cap", len(text))
	}
	parts := strings.Split(text, "\n")
	if len(parts) != n {
		t.Fatalf("reported %d lines but the text holds %d", n, len(parts))
	}
	// The first returned line is whole (never a mid-line cut) and
	// the tail ends at the file's own last line.
	if len(parts[0]) != 100 || !strings.HasPrefix(parts[0], "logline ") {
		t.Fatalf("first tail line is not a whole log line: %q", parts[0])
	}
	if !strings.HasPrefix(parts[len(parts)-1], "logline 500") {
		t.Fatalf("tail does not end at the last line: %q", parts[len(parts)-1])
	}
}

func TestHostLogTailSmallFileAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	want := []string{"first", "second", "third"}
	path := writeHostLog(t, dir, want)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text, n, truncated, err := hostLogTail(path, 200, 32<<10)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 || truncated || text != strings.Join(want, "\n") {
		t.Fatalf("small tail = %q (%d lines, truncated=%v)", text, n, truncated)
	}
	// Read-only, proven: the bytes are identical afterwards and
	// no sibling file (rotation, temp, anything) appeared.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("hostLogTail changed the log file it read")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "host.log" {
		t.Fatalf("the log dir gained files from a read: %v", entries)
	}
}

func TestHostLogTailMissingFile(t *testing.T) {
	if _, _, _, err := hostLogTail(filepath.Join(t.TempDir(), "host.log"), 200, 1024); err == nil {
		t.Fatal("a missing host log must be a named error, not an empty tail")
	}
}

// hostLogSink is this file's own result sink: it records every
// command result the engine posts. It lives here, not in the
// desk tests, because those carry a !windows build tag (they
// drive a synthetic desk backend) while the host-log tests are
// platform-neutral and must compile on Windows too.
type hostLogSink struct {
	mu      sync.Mutex
	results map[string]map[string]any
}

func (s *hostLogSink) handler() http.Handler {
	mux := http.NewServeMux()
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
		s.mu.Lock()
		s.results[parts[3]] = body.Result
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":"true"}`))
	})
	return mux
}

func (s *hostLogSink) get(id string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.results[id]
}

// hostLogTestDeskConfig mirrors the desk tests' config without
// depending on them (same !windows reason as hostLogSink): the
// desk-open refusal test only needs a capable desk config so
// the wedged manager, not the config, is what refuses.
func hostLogTestDeskConfig() config.Desk {
	return config.Desk{
		Enabled: true, DesktopName: "RelaynDesk",
		Width: 640, Height: 400, JPEGQuality: 80,
		MaxDimension: 0, FrameFloorMs: 0, IdleTTLSec: 0,
		Launch: []string{"FakeShell"},
	}
}

// hostLogTestRunner builds a runner over a result sink, with
// the data dir (and so host.log) inside a temp dir.
func hostLogTestRunner(t *testing.T, sink *hostLogSink) (*hlRunner, string) {
	t.Helper()
	srv := httptest.NewServer(sink.handler())
	t.Cleanup(srv.Close)
	cfg := config.Defaults()
	cfg.Server.URL = srv.URL
	cfg.Account.ID = "hostlog-test-account"
	cfg.App.DataDir = t.TempDir()
	cfg.Desk = hostLogTestDeskConfig()
	r := newHLRunner(newApp(cfg))
	r.client.machineID = "machine-hostlog-test"
	return r, cfg.App.DataDir
}

func TestHostLogCommandSignatureFence(t *testing.T) {
	sink := &hostLogSink{results: map[string]map[string]any{}}
	r, dir := hostLogTestRunner(t, sink)
	secret := "machine-secret-hostlog"
	r.client.secret = secret
	lines := numberedLines("entry", 5, 0)
	path := writeHostLog(t, dir, lines)
	before, _ := os.ReadFile(path)

	// Unsigned: refused, and the result carries no log at all.
	r.execute(hlCommand{ID: "c-log-forged", Type: "host-log", Payload: json.RawMessage(`{}`)})
	res := sink.get("c-log-forged")
	if res == nil || res["status"] != "refused" || res["log"] != nil {
		t.Fatalf("unsigned host-log result = %v, want refused with no log", res)
	}

	// Wrongly signed: refused the same way.
	forged := hlCommand{ID: "c-log-wrong", Type: "host-log", Payload: json.RawMessage(`{}`)}
	sig, err := signCommand("some-other-secret", forged)
	if err != nil {
		t.Fatal(err)
	}
	forged.Signature = sig
	r.execute(forged)
	res = sink.get("c-log-wrong")
	if res == nil || res["status"] != "refused" || res["log"] != nil {
		t.Fatalf("wrongly signed host-log result = %v, want refused with no log", res)
	}

	// Signed: the tail is the result, with its count and path.
	genuine := hlCommand{ID: "c-log", Type: "host-log", Payload: json.RawMessage(`{}`)}
	sig, err = signCommand(secret, genuine)
	if err != nil {
		t.Fatal(err)
	}
	genuine.Signature = sig
	r.execute(genuine)
	res = sink.get("c-log")
	if res == nil || res["log"] != strings.Join(lines, "\n") {
		t.Fatalf("signed host-log result = %v, want the log tail", res)
	}
	if res["lines"] != float64(5) {
		t.Fatalf("signed host-log lines = %v, want 5", res["lines"])
	}
	if p, _ := res["path"].(string); !strings.HasSuffix(p, "host.log") {
		t.Fatalf("signed host-log path = %v, want the host.log path", res["path"])
	}

	// Signed with a smaller ask: only the newest lines come back.
	small := hlCommand{ID: "c-log-2", Type: "host-log", Payload: json.RawMessage(`{"lines":2}`)}
	sig, err = signCommand(secret, small)
	if err != nil {
		t.Fatal(err)
	}
	small.Signature = sig
	r.execute(small)
	res = sink.get("c-log-2")
	if res == nil || res["log"] != "entry 4\nentry 5" || res["lines"] != float64(2) {
		t.Fatalf("host-log lines=2 result = %v, want the newest two lines", res)
	}

	// The whole exchange only read the log.
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("the host-log command changed the log file")
	}
}

func TestHostLogCommandMissingLogIsNamedError(t *testing.T) {
	sink := &hostLogSink{results: map[string]map[string]any{}}
	r, _ := hostLogTestRunner(t, sink)
	secret := "machine-secret-hostlog"
	r.client.secret = secret
	cmd := hlCommand{ID: "c-log-none", Type: "host-log", Payload: json.RawMessage(`{}`)}
	sig, err := signCommand(secret, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Signature = sig
	r.execute(cmd)
	res := sink.get("c-log-none")
	if res == nil || res["error"] == nil || res["log"] != nil {
		t.Fatalf("missing-log host-log result = %v, want a named error and no log", res)
	}
}

// A refused desk-open carries the newest host log lines in its
// error result: the failure and its evidence land together.
func TestDeskOpenRefusalCarriesHostLogTail(t *testing.T) {
	sink := &hostLogSink{results: map[string]map[string]any{}}
	r, dir := hostLogTestRunner(t, sink)
	writeHostLog(t, dir, numberedLines("stage", 5, 0))
	// Wedge the manager in "opening": open refuses by name.
	r.desk.mu.Lock()
	r.desk.state = "opening"
	r.desk.mu.Unlock()

	r.execute(hlCommand{ID: "c-open-wedged", Type: "desk-open", Payload: json.RawMessage(`{}`)})
	res := sink.get("c-open-wedged")
	if res == nil || res["error"] == nil {
		t.Fatalf("wedged desk-open result = %v, want an error", res)
	}
	tail, _ := res["hostLogTail"].(string)
	if !strings.Contains(tail, "stage 1") || !strings.Contains(tail, "stage 5") {
		t.Fatalf("wedged desk-open hostLogTail = %q, want the log lines", tail)
	}
	if res["hostLogLines"] != float64(5) {
		t.Fatalf("wedged desk-open hostLogLines = %v, want 5", res["hostLogLines"])
	}
}

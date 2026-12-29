//go:build !windows

package main

// Guard + shape tests for THE PARTITION auto-pull slice.
// BASE: build stamp 202610281718, commit 92d1e66.

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPartitionAutoPullReadOnlyFence(t *testing.T) {
	src := readSource(t, "partition_autopull.go")
	for i, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "//") {
			continue
		}
		if strings.Contains(line, "files-push") {
			t.Errorf("partition_autopull.go:%d must not queue files-push (read-only fence): %s", i+1, trim)
		}
		if strings.Contains(line, "\"desk-") || strings.Contains(line, "'desk-") || strings.Contains(line, "desk-*") {
			// Allow the fence documentation string "desk-*" in comments only (already skipped).
			if !strings.Contains(line, "desk-*") {
				t.Errorf("partition_autopull.go:%d must not queue desk-* (read-only fence): %s", i+1, trim)
			}
		}
	}
	if !strings.Contains(src, "files-browse") {
		t.Fatal("partition_autopull.go must queue Host files-browse")
	}
	if !strings.Contains(src, "files-fetch") {
		t.Fatal("partition_autopull.go must queue Host files-fetch")
	}
}

func TestPartitionAutoPullAutoBindShape(t *testing.T) {
	// Auto-bind: files-fetch carries moveName+paths only; Host announce
	// sets moverName/sourceName from MachineName. Never invent a foreign
	// sourceName in the Viewer orchestrator.
	src := readSource(t, "partition_autopull.go")
	if strings.Contains(src, `"sourceName"`) || strings.Contains(src, "'sourceName'") {
		t.Fatal("partition_autopull.go must not invent sourceName; Host announce binds by MachineName")
	}
	if !strings.Contains(src, `"moveName"`) {
		t.Fatal("partition_autopull.go must pass moveName on files-fetch")
	}
	if !strings.Contains(src, `"paths"`) {
		t.Fatal("partition_autopull.go must pass paths on files-fetch")
	}
	if !strings.Contains(src, "MachineName") {
		t.Fatal("partition_autopull.go must document that Host announce sets moverName via MachineName")
	}
}

func TestPartitionAutoPullStartWiredInUI(t *testing.T) {
	ui := readSource(t, "ui.go")
	if !strings.Contains(ui, "/api/partition/pull/start") {
		t.Fatal("ui.go must call /api/partition/pull/start from the Partition open path")
	}
	if !strings.Contains(ui, "openPartitionPanel") {
		t.Fatal("ui.go lost openPartitionPanel")
	}
	// Auto-start: openPartitionPanel path must reach pull/start (empty or stale).
	idx := strings.Index(ui, "async function openPartitionPanel")
	if idx < 0 {
		t.Fatal("openPartitionPanel not found")
	}
	chunk := ui[idx:]
	if end := strings.Index(chunk, "\nasync function "); end > 0 {
		chunk = chunk[:end]
	}
	if !strings.Contains(chunk, "/api/partition/pull/start") {
		t.Fatal("openPartitionPanel must call /api/partition/pull/start (auto-start)")
	}
	if !strings.Contains(ui, "partitionRenderPullProgress") {
		t.Fatal("ui.go must render pull progress (partitionRenderPullProgress)")
	}
	if !strings.Contains(ui, "/api/partition/pull/topup") {
		t.Fatal("ui.go must wire top-up clicks to /api/partition/pull/topup")
	}
}

func TestPartitionAutoPullMainWiresRoutes(t *testing.T) {
	src := readSource(t, "main.go")
	for _, want := range []string{
		`"/api/partition/pull/start"`,
		`"/api/partition/pull/status"`,
		`"/api/partition/pull/topup"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("main.go missing HandleFunc %s", want)
		}
	}
}

func TestPartitionAutoPullPlanConstants(t *testing.T) {
	src := readSource(t, "partition_autopull.go")
	if !strings.Contains(src, "32 << 20") {
		t.Fatal("heavy-root threshold must be 32 MiB (32 << 20)")
	}
	if !strings.Contains(src, "512 << 20") {
		t.Fatal("first-wave cap must be 512 MiB (512 << 20)")
	}
	for _, root := range []string{
		"files/Desktop",
		"appData/Roaming/Microsoft/Windows/Start Menu/Programs",
		"appData/Roaming/Microsoft/Internet Explorer/Quick Launch/User Pinned/TaskBar",
		"setup/wallpaper",
	} {
		if !strings.Contains(src, root) {
			t.Errorf("shell set missing %q", root)
		}
	}
}

// ---------- progress-aware waits ----------

type fakeCmdReader struct {
	reads int
	fn    func(n int) (partitionCmdReading, error)
}

func (f *fakeCmdReader) Read(commandID string) (partitionCmdReading, error) {
	f.reads++
	return f.fn(f.reads)
}

func TestPartitionWaitProgressMovingNeverStalls(t *testing.T) {
	// The confirmed bytes rise on every read and the command
	// finishes well past the stall window: movement must defeat
	// the window, where the old flat wait would have died.
	r := &fakeCmdReader{fn: func(n int) (partitionCmdReading, error) {
		rd := partitionCmdReading{
			Status: "delivered", Found: true, JobActive: true,
			AckedBytes: int64(n * 100), CurrentPath: "files/Desktop/a.txt",
		}
		if n >= 40 {
			rd.Done = true
			rd.Result = json.RawMessage(`{"status":"sent"}`)
		}
		return rd, nil
	}}
	start := time.Now()
	raw, err := partitionWaitProgress(r, "cmd-x", 60*time.Millisecond, 10*time.Second, 5*time.Millisecond, nil)
	if err != nil {
		t.Fatalf("moving progress must not stall: %v", err)
	}
	if time.Since(start) < 120*time.Millisecond {
		t.Fatalf("wait returned too early (%v); the moving case must outlast the stall window", time.Since(start))
	}
	var res struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(raw, &res) != nil || res.Status != "sent" {
		t.Fatalf("result = %s, want the done result", raw)
	}
}

func TestPartitionWaitProgressFrozenStalls(t *testing.T) {
	// Delivered once, then the confirmed counters never move
	// again: the wait must declare a named stall shortly after
	// the window, not hang on the hard cap.
	r := &fakeCmdReader{fn: func(n int) (partitionCmdReading, error) {
		return partitionCmdReading{
			Status: "delivered", Found: true, JobActive: true, AckedBytes: 500,
		}, nil
	}}
	start := time.Now()
	_, err := partitionWaitProgress(r, "cmd-y", 80*time.Millisecond, 30*time.Second, 10*time.Millisecond, nil)
	var stall *partitionStallError
	if !errors.As(err, &stall) {
		t.Fatalf("frozen progress must stall, got %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 60*time.Millisecond {
		t.Fatalf("stalled too early (%v), before the window", elapsed)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("stalled too late (%v); the window, not the cap, must decide", elapsed)
	}
	if strings.Contains(stall.Error(), "cmd-") || strings.Contains(stall.Error(), "timed out") {
		t.Fatalf("stall wording must be plain, got %q", stall.Error())
	}
}

func TestPartitionWaitProgressDoneAtOnce(t *testing.T) {
	r := &fakeCmdReader{fn: func(n int) (partitionCmdReading, error) {
		return partitionCmdReading{
			Status: "done", Done: true, Found: true,
			Result: json.RawMessage(`{"status":"sent"}`),
		}, nil
	}}
	raw, err := partitionWaitProgress(r, "cmd-z", time.Second, 10*time.Second, 5*time.Millisecond, nil)
	if err != nil || string(raw) != `{"status":"sent"}` {
		t.Fatalf("done-at-once = %s, %v", raw, err)
	}
}

// ---------- headline counters and batch caps ----------

func TestPartitionShellHeadlineCounters(t *testing.T) {
	j := &partitionPullJob{}
	j.plan.Phase = "shell"
	j.addDone(3, 300)
	if j.plan.FilesDone != 3 || j.plan.ShellFilesDone != 3 || j.plan.ShellBytesDone != 300 {
		t.Fatalf("shell wave must move headline counters too: %+v", j.plan)
	}
	j.plan.Phase = "fetching"
	j.addDone(2, 200)
	if j.plan.FilesDone != 5 {
		t.Fatalf("run totals must keep moving: %+v", j.plan)
	}
	if j.plan.ShellFilesDone != 3 || j.plan.ShellBytesDone != 300 {
		t.Fatalf("later waves must not swell the shell headline: %+v", j.plan)
	}
	// The shell binds its headline to the shell counters.
	ui := readSource(t, "ui.go")
	if !strings.Contains(ui, "shellFilesQueued") || !strings.Contains(ui, "shellBytesDone") {
		t.Fatal("ui.go headline must bind to the shell counters")
	}
	src := readSource(t, "partition_autopull.go")
	for _, want := range []string{
		`"shellFilesQueued"`, `"shellBytesDone"`, `"fetchingBytes"`, `json:"activeTopUp`, `"running"`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("plan is missing the live-progress field %s", want)
		}
	}
}

func TestPartitionBatchCapsAppDataTighter(t *testing.T) {
	maxPaths, maxBytes := partitionBatchCaps("appData/Roaming/live-browser/Local Storage/x")
	if maxPaths >= partitionFetchBatchMax || maxBytes >= partitionFetchBatchBytes {
		t.Fatalf("appData caps (%d, %d) must be tighter than the standard caps", maxPaths, maxBytes)
	}
	maxPaths, maxBytes = partitionBatchCaps("files/Documents/report.pdf")
	if maxPaths != partitionFetchBatchMax || maxBytes != partitionFetchBatchBytes {
		t.Fatalf("standard paths must ride the standard caps, got (%d, %d)", maxPaths, maxBytes)
	}
}

// ---------- the surface is the progress ----------

func TestPartitionPullSurfaceIsTheProgress(t *testing.T) {
	ui := readSource(t, "ui.go")
	// The strip, not the modal: the pull renders as a slim strip
	// docked over a visible desktop.
	for _, want := range []string{
		"pt-pull-strip", ".pt-empty.strip", "pt-icon-arriving",
		"partitionRefreshSurface", "partitionPullFetching",
		"data-ptretry", "paths: g.paths",
		"partitionPullTopUpPulling", "activeTopUp",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go missing %q", want)
		}
	}
	// The batch-landed path: the watch sees the done count grow
	// and refreshes the surface in place.
	idx := strings.Index(ui, "async function partitionWatchPull")
	if idx < 0 {
		t.Fatal("partitionWatchPull not found")
	}
	chunk := ui[idx:]
	if end := strings.Index(chunk, "\nasync function "); end > 0 {
		chunk = chunk[:end]
	}
	if !strings.Contains(chunk, "plan.filesDone > lastDone") {
		t.Fatal("partitionWatchPull must watch for landed batches (filesDone growth)")
	}
	if !strings.Contains(chunk, "partitionRefreshSurface(m)") {
		t.Fatal("partitionWatchPull must refresh the surface in place when a batch lands")
	}
	// The blocking modal no longer gates the desktop: the pull
	// render must not use the centered empty-card class.
	idx = strings.Index(ui, "function partitionRenderPullProgress")
	if idx < 0 {
		t.Fatal("partitionRenderPullProgress not found")
	}
	chunk = ui[idx:]
	if end := strings.Index(chunk, "\nasync function "); end > 0 {
		chunk = chunk[:end]
	}
	if strings.Contains(chunk, "pt-empty-card") {
		t.Fatal("the pull render must use the strip, not the blocking pt-empty-card modal")
	}
	if !strings.Contains(chunk, "classList.add('strip')") {
		t.Fatal("the pull render must dock its container as the strip")
	}
	// Buttons disable while their work runs.
	if !strings.Contains(chunk, "btn.disabled = true") && !strings.Contains(ui, "btn.disabled = true") {
		t.Fatal("pull buttons must disable while their work runs")
	}
	// The wait is progress-aware in the engine: stall window and
	// the machine's confirmed-bytes signal are both named there.
	src := readSource(t, "partition_autopull.go")
	for _, want := range []string{
		"partitionFetchStallWindow", "partitionStallError", "AckedBytes", "partitionWaitProgress",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("partition_autopull.go missing %q", want)
		}
	}
	if strings.Contains(src, "timed out waiting for command") {
		t.Fatal("the raw flat-timeout wording must never reach a user again")
	}
}

func TestPartitionAutoPullFilterHelpers(t *testing.T) {
	files := []partitionHostFile{
		{Path: "files/Desktop/a.txt", Size: 1},
		{Path: "files/Documents/b.txt", Size: 2},
		{Path: "setup/wallpaper/w.jpg", Size: 3},
	}
	shell := filterFilesUnder(files, partitionShellRoots)
	if len(shell) != 2 {
		t.Fatalf("shell filter got %d, want 2", len(shell))
	}
	rest := filterFilesNotUnder(files, partitionShellRoots)
	if len(rest) != 1 || rest[0].Path != "files/Documents/b.txt" {
		t.Fatalf("non-shell filter = %+v", rest)
	}
}

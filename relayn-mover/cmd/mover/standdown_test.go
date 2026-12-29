//go:build !windows

package main

// Dump a Host, the stand-down half: the decision table (the
// MACHINE_RETIRED line versus everything else, LICENSE_REVOKED
// above all) and the exactly-once deed through the runner.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestIsMachineRetiredDecisionTable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"retired verdict", &hlHTTPError{Status: 403, Body: `{"error":"MACHINE_RETIRED","message":"gone"}`}, true},
		{"licence revoked is NOT a stand-down", &hlHTTPError{Status: 403, Body: `{"error":"LICENSE_REVOKED"}`}, false},
		{"plain failure", &hlHTTPError{Status: 500, Body: `{"error":"boom"}`}, false},
		{"unauthorized other body", &hlHTTPError{Status: 401, Body: `{"error":"machine auth failed"}`}, false},
		{"not found", &hlHTTPError{Status: 404, Body: `{"error":"machine not enrolled"}`}, false},
		{"retired code on the wrong status", &hlHTTPError{Status: 200, Body: "MACHINE_RETIRED"}, false},
		{"generic error", errors.New("connection refused"), false},
		{"no error", nil, false},
	}
	for _, c := range cases {
		if got := isMachineRetired(c.err); got != c.want {
			t.Fatalf("%s: isMachineRetired = %v, want %v", c.name, got, c.want)
		}
	}
}

// fakeStandDownActions records the platform deeds.
type fakeStandDownActions struct {
	mu       sync.Mutex
	deletes  int
	userGone int
	cleaners [][]string
}

func (f *fakeStandDownActions) DeleteServiceRegistration() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes++
	return nil
}

func (f *fakeStandDownActions) RemoveUserPlant() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.userGone++
	return nil
}

func (f *fakeStandDownActions) SpawnCleaner(files []string, dirs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleaners = append(f.cleaners, append(append([]string{}, files...), dirs...))
	return nil
}

// verdictCloud answers every machine-channel call with the
// given status and body.
func verdictCloud(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
}

func TestStandDownFiresOnceAcrossHeartbeatAndPoll(t *testing.T) {
	srv := verdictCloud(t, 403, `{"error":"MACHINE_RETIRED","message":"This machine was removed by its admin."}`)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.runMode = "service"
	fake := &fakeStandDownActions{}
	r.standDownActs = fake
	stops := 0
	r.stopFn = func() { stops++ }
	r.client.machineID = "m-dumped"
	r.client.secret = "s-dumped"

	r.heartbeat()
	if !r.standDownFired() {
		t.Fatal("the heartbeat's retire verdict did not fire the stand-down")
	}
	r.pollCommands()
	r.postResult("cmd-1", map[string]any{"ok": true})
	if fake.deletes != 1 || len(fake.cleaners) != 1 || stops != 1 {
		t.Fatalf("stand-down deeds ran deletes=%d cleaners=%d stops=%d, want exactly 1 each", fake.deletes, len(fake.cleaners), stops)
	}
	joined := strings.Join(fake.cleaners[0], " ")
	for _, want := range []string{"machine.json", "job.json", "host.log"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the cleaner plan %q does not name %s", joined, want)
		}
	}
}

func TestStandDownNeverFiresOnLicenceRevoked(t *testing.T) {
	srv := verdictCloud(t, 403, `{"error":"LICENSE_REVOKED","message":"revoked"}`)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.runMode = "service"
	fake := &fakeStandDownActions{}
	r.standDownActs = fake
	stops := 0
	r.stopFn = func() { stops++ }
	r.client.machineID = "m-revoked"
	r.client.secret = "s-revoked"

	r.heartbeat()
	r.pollCommands()
	if r.standDownFired() || fake.deletes != 0 || stops != 0 {
		t.Fatal("a licence revocation triggered the stand-down; revocation is reversible and must never unplant")
	}
}

func TestStandDownForegroundWipesIdentityOnly(t *testing.T) {
	srv := verdictCloud(t, 403, `{"error":"MACHINE_RETIRED"}`)
	defer srv.Close()
	r := testHLRunner(t, srv.URL)
	r.runMode = ""
	fake := &fakeStandDownActions{}
	r.standDownActs = fake
	stops := 0
	r.stopFn = func() { stops++ }
	r.client.machineID = "m-fg"
	r.client.secret = "s-fg"
	dir := r.stateDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"machine.json", "job.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r.heartbeat()
	if !r.standDownFired() || stops != 1 {
		t.Fatal("the foreground stand-down did not fire and stop the loop")
	}
	for _, name := range []string{"machine.json", "job.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("the foreground identity file %s survived the stand-down", name)
		}
	}
	if fake.deletes != 0 || fake.userGone != 0 || len(fake.cleaners) != 0 {
		t.Fatal("the foreground stand-down ran plant deeds it has no plant for")
	}
}

func TestStandDownCleanerRemovesThePlan(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "RelaynHost.exe")
	home := filepath.Join(dir, "home")
	if err := os.WriteFile(victim, []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "machine.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	planPath, err := writeStandDownPlanAt(t, []string{victim}, []string{home})
	if err != nil {
		t.Fatal(err)
	}
	if code := runStandDownCleaner(planPath); code != 0 {
		t.Fatalf("cleaner exit = %d", code)
	}
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Fatal("the cleaner left the exe behind")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("the cleaner left the Host home behind")
	}
}

// writeStandDownPlanAt writes a plan with no process to wait
// for (PID 0), so the cleaner goes straight to the removals.
func writeStandDownPlanAt(t *testing.T, files []string, dirs []string) (string, error) {
	t.Helper()
	plan := standDownPlan{PID: 0, Files: files, Dirs: dirs}
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

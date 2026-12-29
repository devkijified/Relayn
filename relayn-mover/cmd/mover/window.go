package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"relayn-mover/internal/config"
)

// openAppWindow makes the app appear the way the owner expects a
// desktop app to appear: in its own window, not as a console window
// plus a hope that a browser tab was noticed. It waits until the UI
// answers, then opens it (see launchAppWindow). Governed by
// ui.openBrowserOnStart (default true): the name is the original
// config key and is kept so existing configs keep working; it now
// means "open the app window on start". Failures are logged, never
// fatal: the app keeps serving and the URL is in the log.
func openAppWindow(cfg config.Config) {
	if !cfg.UI.OpenBrowserOnStart {
		return
	}
	url := "http://" + cfg.App.HTTPAddr
	client := &http.Client{Timeout: 300 * time.Millisecond}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url + "/api/state")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := launchAppWindow(cfg, url); err != nil {
		log.Printf("window: could not open the app window: %v (the app is running at %s)", err, url)
	}
}

// launchAppWindow opens the UI in an app-mode window: Chrome first,
// Edge second, the default browser last. The app-mode window is
// isolated under the app's data dir so it behaves like the app's own
// window (own profile, own taskbar presence), never a stray tab in
// the owner's everyday browsing profile.
func launchAppWindow(cfg config.Config, url string) error {
	if runtime.GOOS == "windows" {
		profileDir := filepath.Join(cfg.App.DataDir, "app-window")
		if abs, err := filepath.Abs(profileDir); err == nil {
			profileDir = abs
		}
		args := []string{"--app=" + url, "--window-size=1100,800", "--user-data-dir=" + profileDir}
		if chrome := findBrowserExe(chromeCandidates()); chrome != "" {
			log.Printf("window: opening app window in Chrome (app mode) at %s", url)
			return exec.Command(chrome, args...).Start()
		}
		if edge := findBrowserExe(edgeCandidates()); edge != "" {
			log.Printf("window: opening app window in Edge (app mode) at %s", url)
			return exec.Command(edge, args...).Start()
		}
		log.Printf("window: no Chrome or Edge found; opening the default browser at %s", url)
	}
	return openURL(url)
}

func chromeCandidates() []string {
	cands := []string{"chrome", "chrome.exe"}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
		if base != "" {
			cands = append(cands, filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"))
		}
	}
	return cands
}

func edgeCandidates() []string {
	cands := []string{"msedge", "msedge.exe"}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
		if base != "" {
			cands = append(cands, filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
	}
	return cands
}

// findBrowserExe returns the first candidate that exists: a bare
// name is resolved on PATH, anything with a path separator must
// exist as a file.
func findBrowserExe(cands []string) string {
	for _, c := range cands {
		if filepath.Base(c) == c {
			if p, err := exec.LookPath(c); err == nil {
				return p
			}
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// instanceInfo is what the local handshake learns about the
// instance already serving the UI address: that it is one of ours
// at all, its role, and its build stamp (empty for builds that
// predate stamps).
type instanceInfo struct {
	Role       string
	BuildStamp string
}

// probeInstance performs the single-instance handshake: GET
// /api/state on the UI address and check the product marker.
// ok=false means nothing of ours is serving there (a free port, a
// stranger's service, or an answer that is not our state shape).
func probeInstance(httpAddr string) (instanceInfo, bool) {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get("http://" + httpAddr + "/api/state")
	if err != nil {
		return instanceInfo{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return instanceInfo{}, false
	}
	var state struct {
		Product    string `json:"product"`
		Role       string `json:"role"`
		BuildStamp string `json:"buildStamp"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		return instanceInfo{}, false
	}
	if state.Product != "relayn-mover" {
		return instanceInfo{}, false
	}
	return instanceInfo{Role: state.Role, BuildStamp: state.BuildStamp}, true
}

// instanceRunning reports whether one of our instances already
// serves the UI address (see probeInstance).
func instanceRunning(httpAddr string) bool {
	_, ok := probeInstance(httpAddr)
	return ok
}

// requestInstanceShutdown asks the running instance to exit so a
// newer build can take over (see stamp.go for the rule). The peer
// honours the request only when the account header matches its
// own pair account: the same trust the peer API already uses.
// asked=true means the peer accepted and is exiting. supported
// reports whether the peer implements the endpoint at all: a
// pre-stamp build answers 404, and no amount of asking will move
// it; the caller defers and says so.
func requestInstanceShutdown(httpAddr, accountID string) (asked, supported bool) {
	req, err := http.NewRequest(http.MethodPost, "http://"+httpAddr+"/api/shutdown", nil)
	if err != nil {
		return false, false
	}
	req.Header.Set("X-Account-Id", accountID)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false, false
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, true
	case http.StatusNotFound:
		return false, false
	}
	return false, true
}

// waitInstanceGone polls the handshake until the serving instance
// stops answering (its process exited and the ports are free) or
// the timeout runs out.
func waitInstanceGone(httpAddr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if _, ok := probeInstance(httpAddr); !ok {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

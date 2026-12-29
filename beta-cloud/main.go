package main

// One-click BETA cloud for the planted HostBeta.
// Listens on 127.0.0.1:8788, stores state in beta-data beside the
// exe, and adopts the live Host machine id/secret on first contact.
// It refuses port 4000 and never talks to relayn.evanceo.online.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed viewer.html
var viewerFS embed.FS

const (
	betaPort       = "8788"
	consoleKey     = "beta-console-key"
	livePortRefuse = "4000"
)

type machine struct {
	Account   string `json:"account"`
	MachineID string `json:"machineId"`
	Secret    string `json:"secret"`
	Hostname  string `json:"hostname"`
	LastSeen  string `json:"lastSeen"`
}

type command struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	Signature string          `json:"signature"`
	Account   string          `json:"-"`
	MachineID string          `json:"-"`
	Status    string          `json:"-"`
	Result    any             `json:"-"`
}

type cloud struct {
	mu       sync.Mutex
	dataDir  string
	machines map[string]*machine
	commands map[string]*command
	pending  map[string][]string
	frames   map[string]map[string]any
	sessions map[string]map[string]any
}

func keyOf(account, machineID string) string { return account + "/" + machineID }

func main() {
	if os.Getenv("PORT") == livePortRefuse || betaPort == livePortRefuse {
		log.Fatal("BETA cloud refuses port 4000")
	}
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Dir(exe)
	c := &cloud{
		dataDir:  filepath.Join(dir, "beta-data"),
		machines: map[string]*machine{},
		commands: map[string]*command{},
		pending:  map[string][]string{},
		frames:   map[string]map[string]any{},
		sessions: map[string]map[string]any{},
	}
	if err := os.MkdirAll(c.dataDir, 0o755); err != nil {
		log.Fatal(err)
	}
	c.load()

	mux := http.NewServeMux()
	mux.HandleFunc("/health", c.health)
	mux.HandleFunc("/beta", c.landing)
	mux.HandleFunc("/beta/status", c.status)
	mux.HandleFunc("/api/backstage/heartbeat", c.heartbeat)
	mux.HandleFunc("/api/backstage/commands", c.poll)
	mux.HandleFunc("/api/backstage/commands/", c.result)
	mux.HandleFunc("/api/backstage/frame", c.putFrame)
	mux.HandleFunc("/api/backstage/signal", c.signal)
	mux.HandleFunc("/mover/console/backstage/", c.viewer)
	mux.HandleFunc("/mover/console/api/machines/", c.console)

	addr := "127.0.0.1:" + betaPort
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Relayn BETA cloud on http://%s  data %s", addr, c.dataDir)
	log.Printf("Not live Relayn. Waiting for HostBeta.")
	go func() {
		time.Sleep(400 * time.Millisecond)
		openBrowser("http://127.0.0.1:" + betaPort + "/beta")
	}()
	log.Fatal(http.Serve(ln, mux))
}

func (c *cloud) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"status": "ok", "beta": true, "service": "relayn-beta-cloud"})
}

func (c *cloud) landing(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, `<!doctype html><html><head><meta charset="utf-8"><title>Relayn BETA cloud</title>
<style>body{font:16px/1.45 system-ui,sans-serif;max-width:40rem;margin:2rem auto;padding:0 1rem}</style></head>
<body>
<h1>Relayn BETA cloud</h1>
<p>This is not live Relayn. Waiting for the planted HostBeta on this laptop.</p>
<p id="s">HostBeta is not connected yet.</p>
<script>
async function tick(){
  const r = await fetch("/beta/status");
  const j = await r.json();
  if (j.viewerUrl) { location.href = j.viewerUrl; return; }
  document.getElementById("s").textContent = "HostBeta is not connected yet.";
  setTimeout(tick, 1000);
}
tick();
</script>
</body></html>`)
}

func (c *cloud) status(w http.ResponseWriter, _ *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var latest *machine
	for _, m := range c.machines {
		if latest == nil || m.LastSeen > latest.LastSeen {
			latest = m
		}
	}
	out := map[string]any{"connected": latest != nil, "beta": true}
	if latest != nil {
		out["machineId"] = latest.MachineID
		out["accountId"] = latest.Account
		out["viewerUrl"] = viewerURL(latest.Account, latest.MachineID)
	}
	writeJSON(w, 200, out)
}

func viewerURL(account, machineID string) string {
	return "http://127.0.0.1:" + betaPort + "/mover/console/backstage/" + machineID + "?key=" + consoleKey + "&accountId=" + account
}

func (c *cloud) heartbeat(w http.ResponseWriter, r *http.Request) {
	m := c.adopt(w, r)
	if m == nil {
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	c.mu.Lock()
	if host, _ := body["hostname"].(string); host != "" {
		m.Hostname = host
	}
	m.LastSeen = time.Now().UTC().Format(time.RFC3339)
	c.saveLocked()
	sess := c.sessions[keyOf(m.Account, m.MachineID)]
	c.mu.Unlock()
	log.Printf("HostBeta connected machine %s account %s", m.MachineID, m.Account)
	log.Printf("Viewer: %s", viewerURL(m.Account, m.MachineID))
	writeJSON(w, 200, map[string]any{"ok": "true", "session": sess})
}

func (c *cloud) poll(w http.ResponseWriter, r *http.Request) {
	m := c.adopt(w, r)
	if m == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := keyOf(m.Account, m.MachineID)
	ids := c.pending[k]
	c.pending[k] = nil
	out := []command{}
	for _, id := range ids {
		if cmd := c.commands[id]; cmd != nil {
			out = append(out, *cmd)
		}
	}
	writeJSON(w, 200, out)
}

func (c *cloud) result(w http.ResponseWriter, r *http.Request) {
	m := c.adopt(w, r)
	if m == nil {
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/backstage/commands/")
	id = strings.TrimSuffix(id, "/result")
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	result := body["result"]
	c.mu.Lock()
	defer c.mu.Unlock()
	cmd := c.commands[id]
	if cmd == nil || cmd.MachineID != m.MachineID {
		writeJSON(w, 404, map[string]any{"error": "command not found"})
		return
	}
	cmd.Status = "done"
	cmd.Result = result
	if cmd.Type == "backstage-open" {
		if rep, ok := result.(map[string]any); ok && rep["error"] == nil {
			c.sessions[keyOf(m.Account, m.MachineID)] = map[string]any{
				"sessionId": rep["sessionId"], "state": "live",
			}
		}
	}
	if cmd.Type == "backstage-end" {
		delete(c.sessions, keyOf(m.Account, m.MachineID))
	}
	writeJSON(w, 200, map[string]any{"ok": "true"})
}

func (c *cloud) putFrame(w http.ResponseWriter, r *http.Request) {
	m := c.adopt(w, r)
	if m == nil {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, 400, map[string]any{"error": "frame required"})
		return
	}
	c.mu.Lock()
	c.frames[keyOf(m.Account, m.MachineID)] = body
	c.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": "true"})
}

func (c *cloud) signal(w http.ResponseWriter, r *http.Request) {
	if c.adopt(w, r) == nil {
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"signals": []any{}})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": "true"})
}

func (c *cloud) viewer(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("key") != consoleKey {
		http.NotFound(w, r)
		return
	}
	html, err := viewerFS.ReadFile("viewer.html")
	if err != nil {
		http.Error(w, "viewer missing", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(html)
}

func (c *cloud) console(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Console-Key") != consoleKey && r.URL.Query().Get("key") != consoleKey {
		http.NotFound(w, r)
		return
	}
	// /mover/console/api/machines/:id/backstage/:tail
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/mover/console/api/machines/"), "/")
	if len(parts) < 3 || parts[1] != "backstage" {
		http.NotFound(w, r)
		return
	}
	machineID := parts[0]
	tail := parts[2]
	account := r.URL.Query().Get("accountId")
	var body map[string]any
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&body)
		if account == "" {
			account, _ = body["accountId"].(string)
		}
	}
	c.mu.Lock()
	m := c.machines[keyOf(account, machineID)]
	c.mu.Unlock()
	if m == nil {
		writeJSON(w, 404, map[string]any{"error": "MACHINE_NOT_FOUND"})
		return
	}
	switch {
	case tail == "session":
		c.mu.Lock()
		sess := c.sessions[keyOf(account, machineID)]
		c.mu.Unlock()
		writeJSON(w, 200, map[string]any{"session": sess, "helper": map[string]any{"hostname": m.Hostname}})
	case tail == "frame":
		c.mu.Lock()
		fr := c.frames[keyOf(account, machineID)]
		c.mu.Unlock()
		if fr == nil {
			writeJSON(w, 200, map[string]any{"data": nil})
			return
		}
		writeJSON(w, 200, fr)
	case tail == "result" && len(parts) >= 4:
		c.mu.Lock()
		cmd := c.commands[parts[3]]
		c.mu.Unlock()
		if cmd == nil {
			writeJSON(w, 404, map[string]any{"error": "command not found"})
			return
		}
		writeJSON(w, 200, map[string]any{"commandId": cmd.ID, "type": cmd.Type, "status": cmd.Status, "result": cmd.Result})
	case r.Method == http.MethodPost && (tail == "open" || tail == "input" || tail == "launch" || tail == "end" || tail == "signal"):
		payload := map[string]any{}
		typ := "backstage-" + tail
		if tail == "open" {
			if body["width"] != nil {
				payload["width"] = body["width"]
			}
			if body["height"] != nil {
				payload["height"] = body["height"]
			}
		}
		if tail == "input" {
			payload["events"] = body["events"]
		}
		if tail == "launch" {
			payload["program"] = body["program"]
			payload["args"] = body["args"]
		}
		if tail == "signal" {
			payload["kind"] = body["kind"]
			payload["payload"] = body["payload"]
			payload["from"] = "viewer"
		}
		cmd, err := c.queue(m, typ, payload)
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"commandId": cmd.ID, "signature": cmd.Signature})
	default:
		http.NotFound(w, r)
	}
}

func (c *cloud) queue(m *machine, typ string, payload map[string]any) (*command, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	id := "bsc-" + randHex(10)
	sig, err := sign(m.Secret, id, typ, raw)
	if err != nil {
		return nil, err
	}
	cmd := &command{ID: id, Type: typ, Payload: raw, Signature: sig, Account: m.Account, MachineID: m.MachineID, Status: "pending"}
	c.mu.Lock()
	c.commands[id] = cmd
	k := keyOf(m.Account, m.MachineID)
	c.pending[k] = append(c.pending[k], id)
	c.mu.Unlock()
	return cmd, nil
}

func (c *cloud) adopt(w http.ResponseWriter, r *http.Request) *machine {
	account := r.Header.Get("X-Account-Id")
	machineID := r.Header.Get("X-Machine-Id")
	secret := r.Header.Get("X-Machine-Secret")
	if account == "" || machineID == "" || secret == "" {
		writeJSON(w, 401, map[string]any{"error": "machine auth failed"})
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	k := keyOf(account, machineID)
	if held := c.machines[k]; held != nil {
		if held.Secret != secret {
			writeJSON(w, 401, map[string]any{"error": "machine auth failed"})
			return nil
		}
		held.LastSeen = time.Now().UTC().Format(time.RFC3339)
		return held
	}
	m := &machine{Account: account, MachineID: machineID, Secret: secret, LastSeen: time.Now().UTC().Format(time.RFC3339)}
	c.machines[k] = m
	c.saveLocked()
	return m
}

func (c *cloud) load() {
	raw, err := os.ReadFile(filepath.Join(c.dataDir, "machines.json"))
	if err != nil {
		return
	}
	var list []*machine
	if json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, m := range list {
		c.machines[keyOf(m.Account, m.MachineID)] = m
	}
}

func (c *cloud) saveLocked() {
	list := []*machine{}
	for _, m := range c.machines {
		list = append(list, m)
	}
	raw, _ := json.MarshalIndent(list, "", "  ")
	_ = os.WriteFile(filepath.Join(c.dataDir, "machines.json"), raw, 0o600)
}

func sign(secret, id, typ string, payload json.RawMessage) (string, error) {
	var obj any
	if len(payload) == 0 {
		obj = map[string]any{}
	} else if err := json.Unmarshal(payload, &obj); err != nil {
		return "", err
	}
	canon, err := canonical(map[string]any{"id": id, "type": typ, "payload": obj})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(canon)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func canonical(v any) ([]byte, error) {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			cb, err := canonical(t[k])
			if err != nil {
				return nil, err
			}
			b.Write(cb)
		}
		b.WriteByte('}')
		return []byte(b.String()), nil
	case []any:
		var b strings.Builder
		b.WriteByte('[')
		for i, item := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			cb, err := canonical(item)
			if err != nil {
				return nil, err
			}
			b.Write(cb)
		}
		b.WriteByte(']')
		return []byte(b.String()), nil
	default:
		return json.Marshal(v)
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

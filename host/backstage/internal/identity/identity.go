package identity

// Load the existing Host enrollment so the backstage helper speaks
// as the same machine. The helper never re-enrolls and never mints
// a second secret: it reuses headless/machine.json.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Machine struct {
	AccountID string
	ServerURL string
	MachineID string
	Secret    string
	DataDir   string
}

type machineFile struct {
	MachineID string `json:"machineId"`
	Secret    string `json:"machineSecret"`
}

type configFile struct {
	Account struct {
		ID string `json:"id"`
	} `json:"account"`
	Server struct {
		URL string `json:"url"`
	} `json:"server"`
	App struct {
		DataDir string `json:"dataDir"`
	} `json:"app"`
}

func Load() (Machine, error) {
	var m Machine
	m.ServerURL = envOr("RELAYN_SERVER_URL", "https://relayn.evanceo.online")
	m.AccountID = os.Getenv("RELAYN_ACCOUNT_ID")
	m.MachineID = os.Getenv("RELAYN_MACHINE_ID")
	m.Secret = os.Getenv("RELAYN_MACHINE_SECRET")

	for _, dir := range candidateDirs() {
		if m.DataDir == "" {
			m.DataDir = dir
		}
		tryConfig(filepath.Join(dir, "config.json"), &m)
		tryMachine(filepath.Join(dir, "headless", "machine.json"), &m)
		tryMachine(filepath.Join(dir, "machine.json"), &m)
	}

	if m.MachineID == "" || m.Secret == "" {
		return m, fmt.Errorf("no Host machine.json found; plant the Host first so this helper can reuse its enrollment")
	}
	if m.AccountID == "" {
		return m, fmt.Errorf("account id missing: set RELAYN_ACCOUNT_ID or place the Host config.json beside the plant")
	}
	// Env wins over Host config.json so a beta helper cannot be
	// pulled back onto the live cloud by the planted Host config.
	if v := os.Getenv("RELAYN_SERVER_URL"); v != "" {
		m.ServerURL = v
	}
	if os.Getenv("RELAYN_BETA") == "1" || os.Getenv("RELAYN_BETA") == "true" {
		if isLiveRelaynURL(m.ServerURL) {
			return m, fmt.Errorf("RELAYN_BETA=1 refuses the live cloud %s; point RELAYN_SERVER_URL at the beta instance", m.ServerURL)
		}
	}
	return m, nil
}

func isLiveRelaynURL(raw string) bool {
	return strings.Contains(strings.ToLower(raw), "relayn.evanceo.online")
}

func candidateDirs() []string {
	var out []string
	if v := os.Getenv("RELAYN_DATA_DIR"); v != "" {
		out = append(out, v)
	}
	if exe, err := os.Executable(); err == nil {
		out = append(out, filepath.Dir(exe))
	}
	if runtime.GOOS == "windows" {
		if pd := os.Getenv("ProgramData"); pd != "" {
			out = append(out, filepath.Join(pd, "Relayn", "Host"))
			out = append(out, filepath.Join(pd, "Relayn", "Backstage"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".relayn-host"))
	}
	return out
}

func tryMachine(path string, m *Machine) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var st machineFile
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	if st.MachineID != "" && st.Secret != "" {
		m.MachineID = st.MachineID
		m.Secret = st.Secret
		m.DataDir = filepath.Dir(filepath.Dir(path))
		if filepath.Base(filepath.Dir(path)) != "headless" {
			m.DataDir = filepath.Dir(path)
		}
	}
}

func tryConfig(path string, m *Machine) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cfg configFile
	if json.Unmarshal(raw, &cfg) != nil {
		return
	}
	if cfg.Account.ID != "" {
		m.AccountID = cfg.Account.ID
	}
	if cfg.Server.URL != "" {
		m.ServerURL = cfg.Server.URL
	}
	if cfg.App.DataDir != "" {
		m.DataDir = cfg.App.DataDir
		tryMachine(filepath.Join(cfg.App.DataDir, "headless", "machine.json"), m)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

package identity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBetaRefusesLiveCloud(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "headless"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "headless", "machine.json"), []byte(`{"machineId":"m-beta","machineSecret":"s-beta"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELAYN_DATA_DIR", dir)
	t.Setenv("RELAYN_ACCOUNT_ID", "acctBetaTest01")
	t.Setenv("RELAYN_BETA", "1")
	t.Setenv("RELAYN_SERVER_URL", "https://relayn.evanceo.online")
	if _, err := Load(); err == nil {
		t.Fatal("beta helper must refuse the live cloud")
	}
}

func TestEnvServerURLWinsOverHostConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "headless"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "headless", "machine.json"), []byte(`{"machineId":"m-beta","machineSecret":"s-beta"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"account":{"id":"acctBetaTest01"},"server":{"url":"https://relayn.evanceo.online"},"app":{"dataDir":"`+dir+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELAYN_DATA_DIR", dir)
	t.Setenv("RELAYN_BETA", "1")
	t.Setenv("RELAYN_SERVER_URL", "http://127.0.0.1:8788")
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.ServerURL != "http://127.0.0.1:8788" {
		t.Fatalf("server URL = %q, want beta URL", got.ServerURL)
	}
}

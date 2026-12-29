package config

import (
	"os"
	"path/filepath"
	"testing"
)

// The files block follows the desk/view defaulting pattern: a
// config written before the block existed keeps files ENABLED,
// and only an explicit "enabled": false turns the door off.

func TestFilesDefaultsEnabled(t *testing.T) {
	c := Defaults()
	if !c.Files.Enabled {
		t.Fatal("files must default to enabled")
	}
	if c.Files.DownloadDir != "" {
		t.Fatalf("files downloadDir must default to empty (app-relative), got %q", c.Files.DownloadDir)
	}
}

func TestFilesBlockAbsentKeepsEnabled(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"pair-files-001"},"role":"viewer"}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c := Load(p)
	if !c.Files.Enabled {
		t.Fatal("a config with no files block (every shipped overlay) must keep files enabled")
	}
}

func TestFilesExplicitDisableAndDownloadDir(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"pair-files-002"},"files":{"enabled":false,"downloadDir":"/tmp/relayn-dl"}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c := Load(p)
	if c.Files.Enabled {
		t.Fatal("an explicit files.enabled=false must be honoured")
	}
	if c.Files.DownloadDir != "/tmp/relayn-dl" {
		t.Fatalf("files.downloadDir = %q", c.Files.DownloadDir)
	}
}

func TestFilesMessagesPresent(t *testing.T) {
	c := Defaults()
	for _, k := range []string{
		"filesTitle", "filesDisabled", "filesEmpty", "filesDownload",
		"filesUpload", "filesConfirmFetch", "filesSaveTo", "filesDestFolder",
	} {
		if c.Messages[k] == "" {
			t.Fatalf("missing default files message %q", k)
		}
	}
	if c.Messages["filesDisabled"] != "Files is turned off on this machine (disabled in config)." {
		t.Fatalf("filesDisabled = %q", c.Messages["filesDisabled"])
	}
}

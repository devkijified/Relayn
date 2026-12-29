package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsOnMissingFile(t *testing.T) {
	cfg := Load(filepath.Join(t.TempDir(), "nope.json"))
	if cfg.Role != "mover" || !cfg.Features.Move {
		t.Fatalf("expected mover defaults, got role=%s features=%+v", cfg.Role, cfg.Features)
	}
	if cfg.Source == "file" {
		t.Fatalf("source should record a fallback, got %q", cfg.Source)
	}
}

func TestDefaultsOnCorruptFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, []byte("{ this is not json !!!"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := Load(p)
	if cfg.Role != "mover" || cfg.ChunkSize() != 8*1024*1024 || cfg.Space.Policy != "warn-only" {
		t.Fatalf("corrupt config must fall back to defaults, got %+v", cfg)
	}
	if cfg.Source != "defaults (corrupt file)" {
		t.Fatalf("expected corrupt fallback source, got %q", cfg.Source)
	}
}

func TestAdminRoleFromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"pair-test-1234"},"role":"admin","server":{"url":"http://127.0.0.1:8780"}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := Load(p)
	if cfg.Role != "admin" || !cfg.Features.Inbox || !cfg.Features.Import || cfg.Features.Move {
		t.Fatalf("admin role must enable inbox+import only, got %+v", cfg.Features)
	}
	if cfg.Account.ID != "pair-test-1234" || cfg.Server.URL != "http://127.0.0.1:8780" {
		t.Fatalf("file values must survive the merge: %+v", cfg)
	}
	if !AccountIDValid(cfg.Account.ID) || AccountIDValid("bad id!") || AccountIDValid("short") {
		t.Fatal("account id validation wrong")
	}
}

func TestAuditDefaultsSane(t *testing.T) {
	c := Defaults()
	if c.Transfer.ParallelStreams < 1 || c.Transfer.ParallelStreams > 64 {
		t.Fatalf("parallelStreams default out of range: %d", c.Transfer.ParallelStreams)
	}
	if c.Transfer.BandwidthLimitMbps != 0 {
		t.Fatal("bandwidth limit must default to 0 (unlimited)")
	}
	if c.Transfer.ChunkDelayMs != 0 {
		t.Fatal("chunk delay must default to 0 (no artificial pacing)")
	}
	if c.Transfer.Profile != "standard" {
		t.Fatalf("profile default = %q", c.Transfer.Profile)
	}
	if c.Report.Format != "both" || !c.Report.IncludeHashes {
		t.Fatalf("report defaults = %+v", c.Report)
	}
	if c.Cloud.RetentionHours <= 0 || c.Cloud.MaxChunkMB <= 0 {
		t.Fatalf("cloud defaults = %+v", c.Cloud)
	}
	if c.App.UIPollMs <= 0 || c.App.PresenceSec <= 0 || c.App.RequestTimeoutSec <= 0 {
		t.Fatalf("app defaults = %+v", c.App)
	}
	if len(c.Messages) < 20 {
		t.Fatalf("messages section too small: %d keys", len(c.Messages))
	}
	for _, k := range []string{"appTitle", "inventoryTitle", "inboxTitle", "startMove", "import", "moveSent", "inboxEmpty", "errorPrefix"} {
		if c.Messages[k] == "" {
			t.Fatalf("missing default message %q", k)
		}
	}
}

func TestFlashProfile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"pair-flash-01"},"transfer":{"profile":"flash","chunkDelayMs":50,"bandwidthLimitMbps":10}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c := Load(p)
	if c.Transfer.Profile != "flash" {
		t.Fatalf("profile = %q", c.Transfer.Profile)
	}
	if c.Transfer.ParallelStreams < 32 {
		t.Fatalf("flash streams = %d", c.Transfer.ParallelStreams)
	}
	if c.Transfer.IOBufferKB < 4096 {
		t.Fatalf("flash ioBufferKB = %d", c.Transfer.IOBufferKB)
	}
	if c.Transfer.ChunkSizeMB < 32 {
		t.Fatalf("flash chunkSizeMB = %d", c.Transfer.ChunkSizeMB)
	}
	if c.Transfer.BandwidthLimitMbps != 0 || c.Transfer.ChunkDelayMs != 0 || !c.Transfer.PreferDirect {
		t.Fatalf("flash must zero caps and prefer direct: %+v", c.Transfer)
	}
}

func TestMessageOverrideAndPlaceholder(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"pair-msg-0001"},"messages":{"startMove":"GO NOW {name}"}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c := Load(p)
	if got := c.Msg("startMove", map[string]string{"name": "Ada"}); got != "GO NOW Ada" {
		t.Fatalf("Msg = %q", got)
	}
	if got := c.Msg("inboxTitle", nil); got == "" {
		t.Fatal("untouched messages must keep defaults")
	}
	if got := c.Msg("noSuchKey", nil); got != "noSuchKey" {
		t.Fatalf("unknown key should echo, got %q", got)
	}
}

func TestUIOpenBrowserDefaultAndOverride(t *testing.T) {
	if !Defaults().UI.OpenBrowserOnStart {
		t.Fatal("ui.openBrowserOnStart must default to true")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"pair-ui-000001"},"ui":{"openBrowserOnStart":false}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if Load(p).UI.OpenBrowserOnStart {
		t.Fatal("explicit ui.openBrowserOnStart=false must be honoured")
	}
}

func TestBuildDefaultsRegistered(t *testing.T) {
	SetBuildDefaults("admin", Features{Move: false, Inbox: true, Import: true})
	defer SetBuildDefaults("", Features{})
	cfg := Load(filepath.Join(t.TempDir(), "missing.json"))
	if cfg.Role != "admin" || cfg.Features.Move || !cfg.Features.Inbox || !cfg.Features.Import {
		t.Fatalf("registered build defaults not applied: role=%s features=%+v", cfg.Role, cfg.Features)
	}
	if cfg.Server.URL != "https://relayn-server.onrender.com" {
		t.Fatalf("baked server.url = %q", cfg.Server.URL)
	}
}

func TestInvalidAccountFallsBackToBaked(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"bad id!"}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Load(p).Account.ID; got != bakedAccountID {
		t.Fatalf("invalid sidecar account id must fall back to the baked value")
	}
}

func TestBadSuccessColourRejected(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"account":{"id":"pair-colour-01"},"brand":{"successBackground":"green"}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c := Load(p)
	if c.Brand.SuccessBackground != Defaults().Brand.SuccessBackground {
		t.Fatalf("bad success colour kept: %q", c.Brand.SuccessBackground)
	}
}

func TestValidationRejectsBadValues(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := `{"server":{"url":"ftp://x"},"space":{"policy":"block"},"mode":"clone"}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := Load(p)
	if cfg.Space.Policy != "warn-only" {
		t.Fatalf("space policy must be forced to warn-only, got %q", cfg.Space.Policy)
	}
	if cfg.Mode != "fresh-import" {
		t.Fatalf("mode must be fresh-import, got %q", cfg.Mode)
	}
}

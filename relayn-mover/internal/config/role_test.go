package config

import (
	"os"
	"path/filepath"
	"testing"
)

// The sidecar role guard reads a config file's role before loading
// it; RawRole is the peek it uses. These cases pin the contract:
// only an explicit role guards, and values normalise like validate.
func TestRawRole(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		role string
		ok   bool
	}{
		{"admin declared", `{"role":"admin"}`, "admin", true},
		{"mover declared", `{"role":"mover"}`, "mover", true},
		{"other value normalises to mover", `{"role":"boss"}`, "mover", true},
		{"no role key", `{"account":{"id":"x"}}`, "", false},
		{"empty object", `{}`, "", false},
		{"role not a string", `{"role":3}`, "", false},
		{"corrupt json", `{"role":`, "", false},
		{"empty blob", ``, "", false},
	}
	for _, c := range cases {
		role, ok := RawRole([]byte(c.raw))
		if role != c.role || ok != c.ok {
			t.Errorf("%s: RawRole = (%q, %v), want (%q, %v)", c.name, role, ok, c.role, c.ok)
		}
	}
}

func TestBuildRoleUnsetForPlainBuild(t *testing.T) {
	SetBuildDefaults("", Features{})
	if _, ok := BuildRole(); ok {
		t.Error("plain build (no tags) must report no baked role")
	}
	SetBuildDefaults("admin", Features{Inbox: true, Import: true})
	role, ok := BuildRole()
	if !ok || role != "admin" {
		t.Errorf("BuildRole = (%q, %v), want (admin, true)", role, ok)
	}
	SetBuildDefaults("", Features{})
}

// The Background Admin roles are first-class: the sidecar guard
// peeks them verbatim, and a loaded host or viewer config keeps
// its role with every Mover/Admin feature derived off.
func TestRawRoleHostViewer(t *testing.T) {
	for _, role := range []string{"host", "viewer"} {
		got, ok := RawRole([]byte(`{"role":"` + role + `"}`))
		if !ok || got != role {
			t.Errorf("RawRole(%s) = (%q, %v), want (%q, true)", role, got, ok, role)
		}
	}
}

func TestLoadHostViewerRoles(t *testing.T) {
	for _, role := range []string{"host", "viewer"} {
		p := filepath.Join(t.TempDir(), role+".json")
		payload := `{
			"server": {"url": "http://127.0.0.1:9"},
			"account": {"id": "acct12345"},
			"role": "` + role + `", "features": {"move": true, "import": true, "inbox": true}
		}`
		if err := os.WriteFile(p, []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := Load(p)
		if cfg.Role != role {
			t.Errorf("role %q loaded as %q", role, cfg.Role)
		}
		if cfg.Features.Move || cfg.Features.Import || cfg.Features.Inbox {
			t.Errorf("role %q kept features %+v, want none", role, cfg.Features)
		}
	}
}

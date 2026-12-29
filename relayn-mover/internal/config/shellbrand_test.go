package config

import (
	"strings"
	"testing"
)

// The shell identity is role-aware: the Admin Viewer must not open
// calling itself the Mover (owner complaint, 2026-10-27, with a
// screenshot). These cases pin the contract: each role with the
// shipped default brand block speaks in its own voice, a field the
// owner deliberately changed is respected per field, and the
// role's words themselves are message-overridable.
func TestShellBrandPerRole(t *testing.T) {
	cases := []struct {
		role    string
		name    string
		tagline string
		bioPart string
	}{
		{"mover", "Relayn Mover", "Move this laptop, keep everything", "old laptop to a new one"},
		{"admin", "Relayn Admin", "Receive the move, keep everything", "arrive here on their own"},
		{"viewer", "Relayn Admin Viewer", "Watch and work on your machines from this chair", "Every machine enrolled on this account"},
		{"host", "Relayn Mover", "Move this laptop, keep everything", "old laptop to a new one"},
	}
	for _, c := range cases {
		cfg := Defaults()
		cfg.Role = c.role
		b := cfg.ShellBrand()
		if b.Name != c.name || b.Tagline != c.tagline {
			t.Errorf("role %s: ShellBrand = (%q, %q), want (%q, %q)",
				c.role, b.Name, b.Tagline, c.name, c.tagline)
		}
		if !strings.Contains(b.Bio, c.bioPart) {
			t.Errorf("role %s: ShellBrand bio %q does not contain %q", c.role, b.Bio, c.bioPart)
		}
		if b.PrimaryColor != cfg.Brand.PrimaryColor || b.SuccessColor != cfg.Brand.SuccessColor {
			t.Errorf("role %s: ShellBrand changed the colours", c.role)
		}
	}
}

// A whitelabel name set in the brand block wins in every role,
// while the fields still holding the product defaults keep taking
// the role's voice: the swap is per field, not all or nothing.
func TestShellBrandRespectsDeliberateBrand(t *testing.T) {
	cfg := Defaults()
	cfg.Role = "viewer"
	cfg.Brand.Name = "Acme Desk"
	b := cfg.ShellBrand()
	if b.Name != "Acme Desk" {
		t.Errorf("custom name overridden: got %q", b.Name)
	}
	if b.Tagline != "Watch and work on your machines from this chair" {
		t.Errorf("default tagline should still take the viewer voice, got %q", b.Tagline)
	}
}

// The role words live in the messages, so a whitelabel config can
// restyle them like any other copy.
func TestShellBrandMessageOverride(t *testing.T) {
	cfg := Defaults()
	cfg.Role = "admin"
	cfg.Messages["brandNameAdmin"] = "Acme Receiver"
	if got := cfg.ShellBrand().Name; got != "Acme Receiver" {
		t.Errorf("message override ignored: got %q", got)
	}
}

// The shipped overlays carry the default brand block verbatim and
// a full messages map from an older build: a config loaded from
// such a blob must still resolve the role identity, because the
// merge keeps new default keys the blob never heard of.
func TestShellBrandFromShippedShapedBlob(t *testing.T) {
	raw := `{"role":"viewer","brand":{"name":"Relayn Mover","tagline":"Move this laptop, keep everything","bio":"Moves your files, apps data and setup from an old laptop to a new one, encrypted and verified."},"messages":{"appTitle":"Relayn Mover"}}`
	cfg := loadRaw([]byte(raw), "inbuilt", "defaults (corrupt inbuilt config)")
	if cfg.Role != "viewer" {
		t.Fatalf("role = %q, want viewer", cfg.Role)
	}
	b := cfg.ShellBrand()
	if b.Name != "Relayn Admin Viewer" {
		t.Errorf("loaded viewer shell name = %q, want Relayn Admin Viewer", b.Name)
	}
}

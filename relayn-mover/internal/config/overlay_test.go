package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestOverlayRoundTrip(t *testing.T) {
	exe := []byte("MZ-fake-executable-bytes")
	blob := []byte(`{"account":{"id":"pair-overlay-1"},"role":"admin"}`)
	merged := AppendOverlay(exe, blob)
	got, ok := ExtractOverlay(merged)
	if !ok || !bytes.Equal(got, blob) {
		t.Fatalf("round trip failed: ok=%v got=%q", ok, got)
	}
	if _, ok := ExtractOverlay(exe); ok {
		t.Fatal("plain exe must report no overlay")
	}
	if _, ok := ExtractOverlay([]byte("tiny")); ok {
		t.Fatal("short file must report no overlay")
	}
}

func TestOverlaySurvivesTrailingSignatureBlock(t *testing.T) {
	// Signing (when unparked) happens after merging and appends an
	// Authenticode certificate after the overlay; the reader must
	// still find the config by its magic.
	exe := []byte("MZ-fake")
	blob := []byte(`{"account":{"id":"pair-overlay-2"}}`)
	merged := AppendOverlay(exe, blob)
	signed := append(merged, bytes.Repeat([]byte{0xAB}, 4096)...)
	got, ok := ExtractOverlay(signed)
	if !ok || !bytes.Equal(got, blob) {
		t.Fatalf("overlay lost under trailing block: ok=%v", ok)
	}
}

func TestOverlayGarbageRejected(t *testing.T) {
	// Magic present but length points outside the file.
	bad := append([]byte("MZ"), 0xFF, 0xFF, 0xFF, 0x7F)
	bad = append(bad, OverlayMagic...)
	if _, ok := ExtractOverlay(bad); ok {
		t.Fatal("absurd length must be rejected")
	}
	// Length sane but payload is not a JSON object.
	bad2 := AppendOverlay([]byte("MZ"), []byte("not json"))
	if _, ok := ExtractOverlay(bad2); ok {
		t.Fatal("non-object payload must be rejected")
	}
}

func TestReadOverlayFromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.exe")
	blob := []byte(`{"account":{"id":"pair-overlay-3"}}`)
	if err := os.WriteFile(p, AppendOverlay([]byte("MZ"), blob), 0o755); err != nil {
		t.Fatal(err)
	}
	got, ok := ReadOverlay(p)
	if !ok || !bytes.Equal(got, blob) {
		t.Fatalf("ReadOverlay: ok=%v got=%q", ok, got)
	}
	if _, ok := ReadOverlay(filepath.Join(dir, "missing.exe")); ok {
		t.Fatal("missing file must report no overlay")
	}
}

func TestLoadInbuiltParsesAndValidates(t *testing.T) {
	raw := []byte(`{"account":{"id":"pair-inbuilt-1"},"role":"admin","space":{"policy":"block"}}`)
	cfg := LoadInbuilt(raw)
	if cfg.Source != "inbuilt" {
		t.Fatalf("source = %q", cfg.Source)
	}
	if cfg.Role != "admin" || !cfg.Features.Inbox || !cfg.Features.Import || cfg.Features.Move {
		t.Fatalf("inbuilt role/features wrong: %+v", cfg.Features)
	}
	if cfg.Space.Policy != "warn-only" {
		t.Fatalf("validation must apply to inbuilt configs too: %q", cfg.Space.Policy)
	}
	bad := LoadInbuilt([]byte("{ nope"))
	if bad.Source != "defaults (corrupt inbuilt config)" || bad.Role != "mover" {
		t.Fatalf("corrupt inbuilt must fall back to defaults, got %q role=%s", bad.Source, bad.Role)
	}
}

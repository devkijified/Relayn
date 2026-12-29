package pack

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"relayn-mover/internal/model"
)

func TestChunkRoundTrip(t *testing.T) {
	key := DeriveKey("pair-test-1234")
	plain := []byte("hello relayn mover, this is a chunk of a laptop")
	sealed, err := EncryptChunk(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sealed, plain) {
		t.Fatal("sealed chunk must differ from plaintext")
	}
	back, err := DecryptChunk(key, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back, plain) {
		t.Fatal("round trip mismatch")
	}
	other := DeriveKey("pair-other-9999")
	if _, err := DecryptChunk(other, sealed); err == nil {
		t.Fatal("a different account key must not open the chunk")
	}
}

func TestBuildManifestHashesAndChunks(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.bin")
	data := bytes.Repeat([]byte("abcd"), 100) // 400 bytes
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := BuildManifest("move-1", "test", "machine", []SourceFile{
		{DiskPath: p, PackPath: "files/a.bin", Category: "files", Size: 400},
	}, 128, 64)
	if err != nil {
		t.Fatal(err)
	}
	if m.TotalBytes != 400 || m.TotalFiles != 1 || len(m.Chunks) != 4 {
		t.Fatalf("manifest wrong: %+v chunks=%d", m, len(m.Chunks))
	}
	if m.Files[0].SHA256 != SHA256Hex(data) {
		t.Fatal("file hash mismatch")
	}
	// reassemble from chunk slices and compare
	var out []byte
	for _, ch := range m.Chunks {
		plain, err := ReadSlice(p, ch.Offset, ch.Size)
		if err != nil {
			t.Fatal(err)
		}
		if SHA256Hex(plain) != ch.SHA256 {
			t.Fatal("chunk hash mismatch")
		}
		out = append(out, plain...)
	}
	if !bytes.Equal(out, data) {
		t.Fatal("reassembled data mismatch")
	}
}

func TestBuildManifestRecordsModTime(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(p, []byte("dated file"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 2019-05-04 12:30:45 UTC, a deliberately old age.
	want := time.Date(2019, 5, 4, 12, 30, 45, 0, time.UTC)
	if err := os.Chtimes(p, want, want); err != nil {
		t.Fatal(err)
	}
	m, err := BuildManifest("move-2", "test", "machine", []SourceFile{
		{DiskPath: p, PackPath: "files/old.txt", Category: "files", Size: 10},
	}, 128, 64)
	if err != nil {
		t.Fatal(err)
	}
	if m.Files[0].ModTime != want.Unix() {
		t.Fatalf("manifest modTime = %d, want %d (the source file's age, unix seconds)",
			m.Files[0].ModTime, want.Unix())
	}
	// The field rides in the manifest JSON under its wire name.
	raw, err := json.Marshal(m.Files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"modTime":`)) {
		t.Fatalf("file meta JSON carries no modTime: %s", raw)
	}
}

func TestFileMetaWithoutModTimeParsesAsZero(t *testing.T) {
	// A manifest packed before the modTime field existed: the
	// entry has no modTime key at all and must parse cleanly to
	// zero, the "no recorded time" value the importer reads as
	// "no timestamp restore".
	var fm model.FileMeta
	old := []byte(`{"path":"files/a.txt","category":"files","size":3,"sha256":"abc","chunks":1}`)
	if err := json.Unmarshal(old, &fm); err != nil {
		t.Fatal(err)
	}
	if fm.ModTime != 0 {
		t.Fatalf("old entry modTime = %d, want 0", fm.ModTime)
	}
	// And a zero ModTime stays out of the JSON, so newly written
	// manifests for timeless files match the old shape.
	raw, err := json.Marshal(fm)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("modTime")) {
		t.Fatalf("zero modTime must be omitted from the JSON: %s", raw)
	}
}

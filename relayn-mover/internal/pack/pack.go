// Package pack builds pack manifests and encrypts chunks.
//
// Pack format (Phase 1): a manifest holds every file with its SHA-256
// and its ordered chunks. Each chunk is transferred independently as
// nonce||AES-256-GCM(plaintext). The pack key is derived from the
// account ID: possession of the account ID is the authorization, the
// standing Relayn account trade-off, documented knowingly in the spec.
package pack

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"time"

	"relayn-mover/internal/model"
)

// DeriveKey turns the account ID into the 32-byte pack key.
func DeriveKey(accountID string) []byte {
	h := sha256.Sum256([]byte("relayn-mover-pack-v1:" + accountID))
	return h[:]
}

// EncryptChunk seals one plaintext chunk. Output: nonce||ciphertext.
func EncryptChunk(key, plain []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

// DecryptChunk opens a chunk produced by EncryptChunk.
func DecryptChunk(key, sealed []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, fmt.Errorf("sealed chunk too short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// SHA256Hex hashes bytes.
func SHA256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// FileSHA256 hashes a file on disk.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SourceFile pairs a disk path with its pack identity.
type SourceFile struct {
	DiskPath string
	PackPath string // <category>/<relpath>
	Category string
	Size     int64
}

// BuildManifest hashes every source file and lays out its chunks in
// ONE streaming pass per file: the file is read once, in ioBuffer-sized
// reads grouped into chunks, feeding the file hasher and the current
// chunk hasher together. Whole files are never loaded into memory and
// there is no second hash pass.
func BuildManifest(moveID, name, sourceName string, files []SourceFile, chunkSize int64, ioBuffer int) (model.Manifest, error) {
	return BuildManifestProgress(moveID, name, sourceName, files, chunkSize, ioBuffer, nil)
}

// BuildManifestProgress is BuildManifest with a per-file progress
// callback (files done, files total, the file just finished), so a
// large selection shows the packing phase working instead of
// appearing dead. Every failure names the file that caused it, in
// pack terms and on disk: one locked or vanished file must never
// surface as a bare OS error with no idea which of 20,000 files it
// was. Paths are passed through as-is; nothing here assumes ASCII.
func BuildManifestProgress(moveID, name, sourceName string, files []SourceFile, chunkSize int64, ioBuffer int, progress func(done, total int, packPath string)) (model.Manifest, error) {
	m := model.Manifest{
		MoveID:     moveID,
		Name:       name,
		SourceName: sourceName,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
		Categories: map[string]int64{},
	}
	if ioBuffer <= 0 {
		ioBuffer = 256 * 1024
	}
	next := 0
	for i, sf := range files {
		f, err := os.Open(sf.DiskPath)
		if err != nil {
			return m, fmt.Errorf("%s (on disk: %s): %w", sf.PackPath, sf.DiskPath, err)
		}
		// The file's age travels with it: its modification time
		// is recorded in the manifest (unix seconds) so the
		// destination can stamp the restored file with the real
		// time instead of the moment of import. A stat that
		// fails leaves the field zero (no recorded time), which
		// imports exactly like a manifest packed before the
		// field existed; it never fails the pack.
		var modTime int64
		if info, serr := f.Stat(); serr == nil {
			modTime = info.ModTime().Unix()
		}
		fileHash := sha256.New()
		buf := make([]byte, ioBuffer)
		var off int64
		nChunks := 0
		for off < sf.Size {
			want := chunkSize
			if off+want > sf.Size {
				want = sf.Size - off
			}
			chunkHash := sha256.New()
			var got int64
			for got < want {
				n := int64(len(buf))
				if want-got < n {
					n = want - got
				}
				rn, rerr := f.Read(buf[:n])
				if rn > 0 {
					chunkHash.Write(buf[:rn])
					fileHash.Write(buf[:rn])
					got += int64(rn)
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					f.Close()
					return m, fmt.Errorf("%s (on disk: %s) at offset %d: %w", sf.PackPath, sf.DiskPath, off+got, rerr)
				}
				if rn == 0 {
					break
				}
			}
			m.Chunks = append(m.Chunks, model.ChunkMeta{
				Index: next, Path: sf.PackPath, Offset: off, Size: want,
				SHA256: hex.EncodeToString(chunkHash.Sum(nil)),
			})
			next++
			nChunks++
			off += want
		}
		f.Close()
		m.Files = append(m.Files, model.FileMeta{
			Path: sf.PackPath, Category: sf.Category, Size: sf.Size,
			SHA256: hex.EncodeToString(fileHash.Sum(nil)), Chunks: nChunks,
			ModTime: modTime,
		})
		m.Categories[sf.Category] += sf.Size
		m.TotalBytes += sf.Size
		if progress != nil {
			progress(i+1, len(files), sf.PackPath)
		}
	}
	m.TotalFiles = len(m.Files)
	return m, nil
}

// ReadSlice reads exactly the byte range [off, off+size) of a file.
func ReadSlice(path string, off, size int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, size)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return nil, err
	}
	return buf, nil
}

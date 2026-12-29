package config

import (
	"bytes"
	"encoding/binary"
	"os"
)

// Inbuilt (overlay) config: the owner's final delivery shape is a
// single exe with its config compiled in from the cloud console. The
// config JSON travels as an overlay appended after the executable
// image:
//
//	[ executable bytes ][ config JSON ][ uint32 LE json length ][ magic ]
//
// with magic exactly OverlayMagic (8 bytes). The app locates the
// overlay by scanning for the LAST occurrence of the magic: in an
// unsigned build the footer sits at end of file, and when signing
// is unparked and applied AFTER merging (the only correct order),
// the Authenticode certificate lands after the overlay, so the
// footer is found before that trailing block. Configuration
// precedence is: sidecar config.json beside the exe > inbuilt
// overlay > compile-time defaults.
const OverlayMagic = "RLNMCFG1"

// maxOverlayBytes caps a config blob (real configs are a few KB).
const maxOverlayBytes = 4 << 20

// ReadOverlay extracts the inbuilt config JSON from the executable
// at exePath. ok is false when no well-formed overlay is present
// (plain developer builds carry none and boot on defaults).
func ReadOverlay(exePath string) (raw []byte, ok bool) {
	data, err := os.ReadFile(exePath)
	if err != nil {
		return nil, false
	}
	return ExtractOverlay(data)
}

// ExtractOverlay is ReadOverlay over an in-memory image, kept
// separate so tests and packaging checks can use it directly.
func ExtractOverlay(data []byte) ([]byte, bool) {
	magic := []byte(OverlayMagic)
	idx := bytes.LastIndex(data, magic)
	if idx < 4 {
		return nil, false
	}
	n := int(binary.LittleEndian.Uint32(data[idx-4 : idx]))
	if n <= 0 || n > maxOverlayBytes {
		return nil, false
	}
	start := idx - 4 - n
	if start < 0 {
		return nil, false
	}
	blob := data[start : idx-4]
	trimmed := bytes.TrimSpace(blob)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	out := make([]byte, len(blob))
	copy(out, blob)
	return out, true
}

// AppendOverlay returns exe bytes with blob appended as an inbuilt
// config overlay. Packaging (and the online console) use the same
// layout; this helper exists so the format has exactly one Go
// definition and round-trip tests cover what ships.
func AppendOverlay(exe, blob []byte) []byte {
	out := make([]byte, 0, len(exe)+len(blob)+12)
	out = append(out, exe...)
	out = append(out, blob...)
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(blob)))
	out = append(out, lenBuf[:]...)
	out = append(out, OverlayMagic...)
	return out
}

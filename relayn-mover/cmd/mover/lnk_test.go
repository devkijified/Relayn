package main

// Tests for the MS-SHLLINK parser (lnk.go). Fixtures are built
// byte by byte in code so the expected values are known exactly,
// and malformed inputs must return named errors, never panics.

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

func lnkTestU16(v uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, v)
	return b
}

func lnkTestUTF16Z(s string) []byte {
	var out []byte
	for _, r := range s {
		out = append(out, lnkTestU16(uint16(r))...)
	}
	return append(out, 0, 0)
}

func lnkTestStringData(s string, unicode bool) []byte {
	out := lnkTestU16(uint16(len([]rune(s))))
	if unicode {
		for _, r := range s {
			out = append(out, lnkTestU16(uint16(r))...)
		}
		return out
	}
	return append(out, []byte(s)...)
}

func lnkTestHeader(flags uint32) []byte {
	h := make([]byte, lnkHeaderSize)
	binary.LittleEndian.PutUint32(h[0:4], lnkHeaderSize)
	copy(h[4:20], shellLinkCLSID)
	binary.LittleEndian.PutUint32(h[0x14:0x18], flags)
	return h
}

// lnkTestLinkInfo builds a LinkInfo with the given local base
// path and common path suffix. Unicode selects the >=0x24
// header with Unicode offset variants.
func lnkTestLinkInfo(localBase, suffix string, unicode bool) []byte {
	ansiBase := append([]byte(localBase), 0)
	ansiSuffix := append([]byte(suffix), 0)
	headerSize := uint32(lnkInfoMinSize)
	var uniBase, uniSuffix []byte
	if unicode {
		headerSize = lnkInfoUniSize
		uniBase = lnkTestUTF16Z(localBase)
		uniSuffix = lnkTestUTF16Z(suffix)
	}
	off := int(headerSize)
	lbOff := off
	off += len(ansiBase)
	sufOff := off
	off += len(ansiSuffix)
	lbUOff, sufUOff := 0, 0
	if unicode {
		lbUOff = off
		off += len(uniBase)
		sufUOff = off
		off += len(uniSuffix)
	}
	b := make([]byte, off)
	put := func(at int, v uint32) { binary.LittleEndian.PutUint32(b[at:at+4], v) }
	put(0, uint32(off))
	put(4, headerSize)
	put(8, 1) // VolumeIDAndLocalBasePath
	put(12, 0)
	put(16, uint32(lbOff))
	put(20, 0)
	put(24, uint32(sufOff))
	if unicode {
		put(28, uint32(lbUOff))
		put(32, uint32(sufUOff))
	}
	copy(b[lbOff:], ansiBase)
	copy(b[sufOff:], ansiSuffix)
	if unicode {
		copy(b[lbUOff:], uniBase)
		copy(b[sufUOff:], uniSuffix)
	}
	return b
}

func TestParseLNKUnicodeFull(t *testing.T) {
	flags := uint32(lnkHasLinkInfo | lnkHasName | lnkHasWorkDir | lnkHasArgs | lnkIsUnicode)
	data := lnkTestHeader(flags)
	data = append(data, lnkTestLinkInfo(`C:\Tools\Sorter\sorter.exe`, "", true)...)
	data = append(data, lnkTestStringData("Sorter", true)...)
	data = append(data, lnkTestStringData(`C:\Tools\Sorter`, true)...)
	data = append(data, lnkTestStringData("--mode fast", true)...)

	tgt, err := ParseLNK(data)
	if err != nil {
		t.Fatalf("ParseLNK: %v", err)
	}
	if tgt.TargetPath != `C:\Tools\Sorter\sorter.exe` {
		t.Errorf("TargetPath = %q", tgt.TargetPath)
	}
	if tgt.Arguments != "--mode fast" {
		t.Errorf("Arguments = %q", tgt.Arguments)
	}
	if tgt.WorkingDir != `C:\Tools\Sorter` {
		t.Errorf("WorkingDir = %q", tgt.WorkingDir)
	}
	if tgt.Name != "Sorter" {
		t.Errorf("Name = %q", tgt.Name)
	}
}

func TestParseLNKANSIWithIDList(t *testing.T) {
	flags := uint32(lnkHasIDList | lnkHasLinkInfo | lnkHasRelPath | lnkHasArgs)
	data := lnkTestHeader(flags)
	data = append(data, lnkTestU16(4)...)
	data = append(data, 0x14, 0x00, 0x00, 0x00) // id list payload, skipped by size
	data = append(data, lnkTestLinkInfo(`D:\Apps\Old\old.exe`, "", false)...)
	data = append(data, lnkTestStringData(`..\Apps\Old\old.exe`, false)...)
	data = append(data, lnkTestStringData("/quiet", false)...)

	tgt, err := ParseLNK(data)
	if err != nil {
		t.Fatalf("ParseLNK: %v", err)
	}
	if tgt.TargetPath != `D:\Apps\Old\old.exe` {
		t.Errorf("TargetPath = %q, want the LocalBasePath to win over the relative path", tgt.TargetPath)
	}
	if tgt.RelativePath != `..\Apps\Old\old.exe` {
		t.Errorf("RelativePath = %q", tgt.RelativePath)
	}
	if tgt.Arguments != "/quiet" {
		t.Errorf("Arguments = %q", tgt.Arguments)
	}
}

func TestParseLNKRelativePathFallback(t *testing.T) {
	data := lnkTestHeader(lnkHasRelPath)
	data = append(data, lnkTestStringData(`Tools\sorter.exe`, false)...)
	tgt, err := ParseLNK(data)
	if err != nil {
		t.Fatalf("ParseLNK: %v", err)
	}
	if tgt.TargetPath != `Tools\sorter.exe` {
		t.Errorf("TargetPath = %q, want the relative path fallback", tgt.TargetPath)
	}
}

func TestParseLNKPathSuffixJoin(t *testing.T) {
	data := lnkTestHeader(lnkHasLinkInfo)
	data = append(data, lnkTestLinkInfo(`C:\Tools\Sorter`, "sorter.exe", false)...)
	tgt, err := ParseLNK(data)
	if err != nil {
		t.Fatalf("ParseLNK: %v", err)
	}
	if tgt.TargetPath != `C:\Tools\Sorter\sorter.exe` {
		t.Errorf("TargetPath = %q, want base + suffix joined", tgt.TargetPath)
	}
}

func TestParseLNKErrorsNotPanics(t *testing.T) {
	badSig := lnkTestHeader(0)
	badSig[4] = 0xFF // break the CLSID

	badSize := lnkTestHeader(0)
	binary.LittleEndian.PutUint32(badSize[0:4], 0x30)

	idOverrun := lnkTestHeader(lnkHasIDList)
	idOverrun = append(idOverrun, 0xFF, 0xFF)

	infoOverrun := lnkTestHeader(lnkHasLinkInfo)
	infoOverrun = append(infoOverrun, lnkTestU16(0xFFFF)...)
	infoOverrun = append(infoOverrun, lnkTestU16(0xFFFF)...)

	infoTooSmall := lnkTestHeader(lnkHasLinkInfo)
	small := make([]byte, 8)
	binary.LittleEndian.PutUint32(small[0:4], 8) // size below the minimum header
	infoTooSmall = append(infoTooSmall, small...)

	infoBadHeader := lnkTestHeader(lnkHasLinkInfo)
	badInfo := lnkTestLinkInfo(`C:\x.exe`, "", false)
	binary.LittleEndian.PutUint32(badInfo[4:8], 0) // header size zero
	infoBadHeader = append(infoBadHeader, badInfo...)

	argsOverrun := lnkTestHeader(lnkHasArgs | lnkIsUnicode)
	argsOverrun = append(argsOverrun, 0xFF, 0xFF) // count far past the data

	truncatedInfo := lnkTestHeader(lnkHasLinkInfo)
	full := lnkTestLinkInfo(`C:\Tools\Sorter\sorter.exe`, "", true)
	truncatedInfo = append(truncatedInfo, full[:len(full)-3]...)

	cases := map[string][]byte{
		"empty":              {},
		"one byte":           {0x4C},
		"75 bytes":           make([]byte, 75),
		"zero header":        make([]byte, 76),
		"bad clsid":          badSig,
		"bad header size":    badSize,
		"id list overrun":    idOverrun,
		"link info overrun":  infoOverrun,
		"link info too tiny": infoTooSmall,
		"link info bad hdr":  infoBadHeader,
		"args overrun":       argsOverrun,
		"truncated info":     truncatedInfo,
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("ParseLNK panicked: %v", r)
				}
			}()
			if _, err := ParseLNK(data); err == nil {
				t.Fatalf("ParseLNK(%s) succeeded, want an error", name)
			}
		})
	}

	if _, err := ParseLNK([]byte{0x4C}); !errors.Is(err, ErrLNKTooShort) {
		t.Errorf("short input error = %v, want ErrLNKTooShort", err)
	}
	if _, err := ParseLNK(badSig); !errors.Is(err, ErrLNKBadSignature) {
		t.Errorf("bad clsid error = %v, want ErrLNKBadSignature", err)
	}
	if _, err := ParseLNK(idOverrun); !errors.Is(err, ErrLNKMalformed) {
		t.Errorf("overrun error = %v, want ErrLNKMalformed", err)
	}
}

// TestParseLNKNeverPanics sweeps deterministic pseudo-random
// inputs (with valid and invalid signatures) through the
// parser: any result is fine except a panic.
func TestParseLNKNeverPanics(t *testing.T) {
	seed := uint32(0x5EED)
	next := func() byte {
		seed = seed*1664525 + 1013904223
		return byte(seed >> 24)
	}
	for n := 0; n <= 300; n++ {
		data := make([]byte, n)
		for i := range data {
			data[i] = next()
		}
		if n >= lnkHeaderSize && n%3 == 0 {
			// Give some inputs a valid signature and lively flags
			// so the deeper structures get exercised.
			copy(data, lnkTestHeader(lnkHasIDList|lnkHasLinkInfo|lnkHasName|lnkHasRelPath|lnkHasWorkDir|lnkHasArgs|lnkHasIconLoc|lnkIsUnicode))
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("ParseLNK panicked at length %d: %v", n, r)
				}
			}()
			_, _ = ParseLNK(data)
		}()
	}
}

func TestPartitionWinBaseAndLNKLabel(t *testing.T) {
	if got := partitionWinBase(`C:\Tools\Sorter\sorter.exe`); got != "sorter.exe" {
		t.Errorf("partitionWinBase = %q", got)
	}
	if got := partitionWinBase(`C:/Tools/sorter.exe`); got != "sorter.exe" {
		t.Errorf("partitionWinBase = %q", got)
	}
	if got := partitionTrimLNKSuffix("Email Sorter Ultimate.LNK"); got != "Email Sorter Ultimate" {
		t.Errorf("partitionTrimLNKSuffix = %q", got)
	}
	if !partitionIsLNK("x.lnk") || partitionIsLNK("x.exe") {
		t.Error("partitionIsLNK misclassified")
	}
	if !strings.EqualFold(partitionTrimLNKSuffix("a.lnk"), "a") {
		t.Error("partitionTrimLNKSuffix lowercase failed")
	}
}

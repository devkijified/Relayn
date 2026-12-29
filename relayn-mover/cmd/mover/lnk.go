package main

// MS-SHLLINK (.lnk) parser: pure Go, standard library only.
//
// Access Computer (the Partition) uses this for GENERIC app
// discovery: any shortcut that came over in a machine pull is a
// candidate app, and the shortcut itself says what it points at.
// The parser reads the target path (LinkInfo LocalBasePath, with
// the relative-path string as fallback), the command-line
// arguments and the working directory. It is written
// fuzz-minded: every offset and length is bounds-checked before
// it is read, malformed input returns a named error, and no
// input can make it panic.

import (
	"encoding/binary"
	"errors"
	"fmt"
	stdutf16 "unicode/utf16" // aliased: service_windows.go owns the name utf16 in this package
)

// Named parse failures. Callers report these in place of target
// fields; the values are stable enough for tests to match on.
var (
	ErrLNKTooShort     = errors.New("lnk: data shorter than the 76-byte shell link header")
	ErrLNKBadSignature = errors.New("lnk: bad header size or shell link CLSID")
	ErrLNKMalformed    = errors.New("lnk: malformed structure")
)

// LinkFlags bits used here (MS-SHLLINK 2.1.1).
const (
	lnkHasIDList   = 0x00000001 // HasLinkTargetIDList
	lnkHasLinkInfo = 0x00000002 // HasLinkInfo
	lnkHasName     = 0x00000004 // HasName
	lnkHasRelPath  = 0x00000008 // HasRelativePath
	lnkHasWorkDir  = 0x00000010 // HasWorkingDir
	lnkHasArgs     = 0x00000020 // HasArguments
	lnkHasIconLoc  = 0x00000040 // HasIconLocation
	lnkIsUnicode   = 0x00000080 // IsUnicode
	lnkHeaderSize  = 0x0000004C // 76 bytes, fixed by the format
	lnkInfoMinSize = 0x0000001C // smallest LinkInfo header
	lnkInfoUniSize = 0x00000024 // LinkInfo header with Unicode offsets
)

// shellLinkCLSID is {00021401-0000-0000-C000-000000000046} in
// on-disk (mixed-endian) byte order.
var shellLinkCLSID = []byte{
	0x01, 0x14, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00,
	0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46,
}

// LNKTarget is what a shortcut points at.
type LNKTarget struct {
	TargetPath   string // LocalBasePath (+ path suffix), else RelativePath
	Arguments    string // COMMAND_LINE_ARGUMENTS string data
	WorkingDir   string // WORKING_DIR string data
	RelativePath string // RELATIVE_PATH string data (fallback source)
	Name         string // NAME_STRING string data (display name)
	IconLocation string // ICON_LOCATION string data
}

// ParseLNK parses one .lnk file's bytes. It never panics: any
// truncation or offset disagreement is a named error.
func ParseLNK(data []byte) (LNKTarget, error) {
	var out LNKTarget
	if len(data) < lnkHeaderSize {
		return out, ErrLNKTooShort
	}
	if binary.LittleEndian.Uint32(data[0:4]) != lnkHeaderSize {
		return out, ErrLNKBadSignature
	}
	for i, b := range shellLinkCLSID {
		if data[4+i] != b {
			return out, ErrLNKBadSignature
		}
	}
	flags := binary.LittleEndian.Uint32(data[0x14:0x18])
	unicode := flags&lnkIsUnicode != 0

	off := lnkHeaderSize

	// LinkTargetIDList: a WORD size followed by that many bytes.
	if flags&lnkHasIDList != 0 {
		size, err := lnkU16(data, off)
		if err != nil {
			return out, err
		}
		off += 2
		if off+int(size) > len(data) {
			return out, fmt.Errorf("%w: id list of %d bytes overruns %d bytes of data", ErrLNKMalformed, size, len(data))
		}
		off += int(size)
	}

	// LinkInfo: the target path lives here.
	var localBase string
	if flags&lnkHasLinkInfo != 0 {
		base, next, err := lnkParseLinkInfo(data, off)
		if err != nil {
			return out, err
		}
		localBase = base
		off = next
	}

	// StringData: fixed order, present only when its flag is set.
	//	name, relative path, working dir, arguments, icon location
	stringFields := []struct {
		flag uint32
		dst  *string
	}{
		{lnkHasName, &out.Name},
		{lnkHasRelPath, &out.RelativePath},
		{lnkHasWorkDir, &out.WorkingDir},
		{lnkHasArgs, &out.Arguments},
		{lnkHasIconLoc, &out.IconLocation},
	}
	for _, f := range stringFields {
		if flags&f.flag == 0 {
			continue
		}
		s, next, err := lnkParseStringData(data, off, unicode)
		if err != nil {
			return out, err
		}
		*f.dst = s
		off = next
	}

	out.TargetPath = localBase
	if out.TargetPath == "" {
		out.TargetPath = out.RelativePath
	}
	return out, nil
}

// lnkParseLinkInfo reads the LinkInfo structure at off and
// returns the resolved local target path (LocalBasePath joined
// with CommonPathSuffix) plus the offset just past the
// structure. The path is empty when the structure carries no
// local base path (for example a network-only target).
func lnkParseLinkInfo(data []byte, off int) (string, int, error) {
	size, err := lnkU32(data, off)
	if err != nil {
		return "", off, err
	}
	if size < lnkInfoMinSize || off+int(size) > len(data) {
		return "", off, fmt.Errorf("%w: link info size %d does not fit at offset %d of %d bytes", ErrLNKMalformed, size, off, len(data))
	}
	info := data[off : off+int(size)]
	headerSize := binary.LittleEndian.Uint32(info[4:8])
	if headerSize < lnkInfoMinSize || int(headerSize) > len(info) {
		return "", off, fmt.Errorf("%w: link info header size %d", ErrLNKMalformed, headerSize)
	}
	infoFlags := binary.LittleEndian.Uint32(info[8:12])
	if infoFlags&0x1 == 0 {
		// No VolumeIDAndLocalBasePath: no local target here.
		return "", off + int(size), nil
	}
	baseOff := binary.LittleEndian.Uint32(info[16:20])
	suffixOff := binary.LittleEndian.Uint32(info[24:28])
	base := lnkReadANSI(info, int(baseOff))
	suffix := lnkReadANSI(info, int(suffixOff))
	if headerSize >= lnkInfoUniSize {
		// The >=0x24 header carries Unicode variants of both
		// offsets; when present they win over the ANSI ones.
		if u := lnkReadUTF16(info, int(binary.LittleEndian.Uint32(info[28:32]))); u != "" {
			base = u
		}
		if u := lnkReadUTF16(info, int(binary.LittleEndian.Uint32(info[32:36]))); u != "" {
			suffix = u
		}
	}
	if base == "" {
		return "", off + int(size), nil
	}
	if suffix != "" {
		if last := base[len(base)-1]; last != '\\' && last != '/' {
			base += `\`
		}
		base += suffix
	}
	return base, off + int(size), nil
}

// lnkParseStringData reads one StringData entry at off: a WORD
// character count followed by the characters (UTF-16LE when
// unicode, single bytes otherwise). Returns the string and the
// offset just past it.
func lnkParseStringData(data []byte, off int, unicode bool) (string, int, error) {
	count, err := lnkU16(data, off)
	if err != nil {
		return "", off, err
	}
	off += 2
	if unicode {
		n := int(count) * 2
		if off+n > len(data) {
			return "", off, fmt.Errorf("%w: unicode string data of %d chars overruns %d bytes of data", ErrLNKMalformed, count, len(data))
		}
		return lnkDecodeUTF16(data[off : off+n]), off + n, nil
	}
	n := int(count)
	if off+n > len(data) {
		return "", off, fmt.Errorf("%w: string data of %d chars overruns %d bytes of data", ErrLNKMalformed, count, len(data))
	}
	return lnkDecodeANSI(data[off : off+n]), off + n, nil
}

func lnkU16(data []byte, off int) (uint16, error) {
	if off < 0 || off+2 > len(data) {
		return 0, fmt.Errorf("%w: word at offset %d of %d bytes", ErrLNKMalformed, off, len(data))
	}
	return binary.LittleEndian.Uint16(data[off : off+2]), nil
}

func lnkU32(data []byte, off int) (uint32, error) {
	if off < 0 || off+4 > len(data) {
		return 0, fmt.Errorf("%w: dword at offset %d of %d bytes", ErrLNKMalformed, off, len(data))
	}
	return binary.LittleEndian.Uint32(data[off : off+4]), nil
}

// lnkReadANSI reads a null-terminated single-byte string at off
// inside b. An offset outside b reads as empty.
func lnkReadANSI(b []byte, off int) string {
	if off <= 0 || off >= len(b) {
		return ""
	}
	end := off
	for end < len(b) && b[end] != 0 {
		end++
	}
	return lnkDecodeANSI(b[off:end])
}

// lnkReadUTF16 reads a null-terminated UTF-16LE string at off
// inside b. An offset outside b reads as empty.
func lnkReadUTF16(b []byte, off int) string {
	if off <= 0 || off+2 > len(b) {
		return ""
	}
	end := off
	for end+2 <= len(b) {
		if b[end] == 0 && b[end+1] == 0 {
			break
		}
		end += 2
	}
	return lnkDecodeUTF16(b[off:end])
}

// lnkDecodeANSI maps bytes to runes one to one. Shortcut paths
// are overwhelmingly ASCII; a byte above 0x7F keeps its
// Windows-1252-adjacent code point, which is close enough for
// display and discovery matching.
func lnkDecodeANSI(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

func lnkDecodeUTF16(b []byte) string {
	if len(b)%2 == 1 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2 : i*2+2])
	}
	return string(stdutf16.Decode(u))
}

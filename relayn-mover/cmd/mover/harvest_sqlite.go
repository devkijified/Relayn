package main

// A minimal read-only SQLite reader, just large enough for the
// harvest: the Relayn Go module carries zero external
// dependencies by law, so no SQLite driver exists to borrow.
// This reads a database FILE (the harvest always copies the
// Cookies store first, so the file is stable and unlocked):
// it finds one table's CREATE TABLE SQL in sqlite_master,
// maps its column names, and walks the table b-tree (interior
// and leaf pages, with overflow) yielding every record's
// values in column order.
//
// It is deliberately read-only and total: a page shape it does
// not understand is an error, never a guess, and the harvest
// reports the profile as unreadable rather than inventing rows.

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
)

// sqliteDB is one loaded database file.
type sqliteDB struct {
	data      []byte
	pageSize  int
	usable    int
	pageCount int
}

// openSQLite loads a database file and validates its header.
func openSQLite(path string) (*sqliteDB, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) < 100 || string(data[:16]) != "SQLite format 3\x00" {
		return nil, fmt.Errorf("not a SQLite database")
	}
	pageSize := int(binary.BigEndian.Uint16(data[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	if pageSize < 512 || len(data) < pageSize {
		return nil, fmt.Errorf("SQLite page size %d does not fit the file", pageSize)
	}
	reserved := int(data[20])
	return &sqliteDB{
		data:      data,
		pageSize:  pageSize,
		usable:    pageSize - reserved,
		pageCount: len(data) / pageSize,
	}, nil
}

// page returns the 1-based page's bytes.
func (db *sqliteDB) page(n int) ([]byte, error) {
	if n < 1 || n > db.pageCount {
		return nil, fmt.Errorf("SQLite page %d out of range", n)
	}
	off := (n - 1) * db.pageSize
	return db.data[off : off+db.pageSize], nil
}

// sqliteValue is one decoded record field: string for text,
// []byte for blobs, int64 for integers, float64, or nil.
type sqliteValue any

// readVarint decodes a SQLite varint at b[off:].
func readVarint(b []byte, off int) (int64, int) {
	var v int64
	for i := 0; i < 8; i++ {
		if off+i >= len(b) {
			return 0, 0
		}
		c := b[off+i]
		v = (v << 7) | int64(c&0x7f)
		if c&0x80 == 0 {
			return v, i + 1
		}
	}
	if off+8 < len(b) {
		v = (v << 8) | int64(b[off+8])
		return v, 9
	}
	return 0, 0
}

// parseRecord decodes one record payload into its values.
func parseRecord(payload []byte) ([]sqliteValue, error) {
	hdrLen, n := readVarint(payload, 0)
	if n == 0 || hdrLen < 1 || int(hdrLen) > len(payload) {
		return nil, fmt.Errorf("bad record header")
	}
	var types []int64
	off := n
	for off < int(hdrLen) {
		t, m := readVarint(payload, off)
		if m == 0 {
			return nil, fmt.Errorf("bad record serial type")
		}
		types = append(types, t)
		off += m
	}
	body := payload[hdrLen:]
	out := make([]sqliteValue, len(types))
	pos := 0
	for i, t := range types {
		switch {
		case t == 0:
			out[i] = nil
		case t >= 1 && t <= 6:
			sizes := []int{0, 1, 2, 3, 4, 6, 8}
			sz := sizes[t]
			if pos+sz > len(body) {
				return nil, fmt.Errorf("record body truncated")
			}
			var v int64
			for j := 0; j < sz; j++ {
				v = (v << 8) | int64(body[pos+j])
			}
			if sz > 0 && body[pos]&0x80 != 0 {
				v -= int64(1) << (8 * uint(sz))
			}
			out[i] = v
			pos += sz
		case t == 7:
			if pos+8 > len(body) {
				return nil, fmt.Errorf("record body truncated")
			}
			bits := binary.BigEndian.Uint64(body[pos : pos+8])
			out[i] = math.Float64frombits(bits)
			pos += 8
		case t == 8:
			out[i] = int64(0)
		case t == 9:
			out[i] = int64(1)
		case t >= 12 && t%2 == 0:
			sz := int((t - 12) / 2)
			if pos+sz > len(body) {
				return nil, fmt.Errorf("record body truncated")
			}
			blob := make([]byte, sz)
			copy(blob, body[pos:pos+sz])
			out[i] = blob
			pos += sz
		case t >= 13:
			sz := int((t - 13) / 2)
			if pos+sz > len(body) {
				return nil, fmt.Errorf("record body truncated")
			}
			out[i] = string(body[pos : pos+sz])
			pos += sz
		default:
			return nil, fmt.Errorf("unknown serial type %d", t)
		}
	}
	return out, nil
}

// walkTable visits every row of the table b-tree rooted at
// rootPage, calling fn with each record's decoded values.
func (db *sqliteDB) walkTable(rootPage int, fn func(rowid int64, vals []sqliteValue) error) error {
	page, err := db.page(rootPage)
	if err != nil {
		return err
	}
	base := 0
	if rootPage == 1 {
		base = 100
	}
	if base >= len(page) {
		return fmt.Errorf("SQLite page %d too small", rootPage)
	}
	switch page[base] {
	case 0x05: // interior table page
		nCell := int(binary.BigEndian.Uint16(page[base+3 : base+5]))
		cellPtrOff := base + 12
		for i := 0; i < nCell; i++ {
			ptr := int(binary.BigEndian.Uint16(page[cellPtrOff+2*i : cellPtrOff+2*i+2]))
			if ptr+4 > len(page) {
				return fmt.Errorf("bad interior cell pointer")
			}
			child := int(binary.BigEndian.Uint32(page[ptr : ptr+4]))
			if err := db.walkTable(child, fn); err != nil {
				return err
			}
		}
		rightmost := int(binary.BigEndian.Uint32(page[base+8 : base+12]))
		return db.walkTable(rightmost, fn)
	case 0x0D: // leaf table page
		nCell := int(binary.BigEndian.Uint16(page[base+3 : base+5]))
		cellPtrOff := base + 8
		for i := 0; i < nCell; i++ {
			ptr := int(binary.BigEndian.Uint16(page[cellPtrOff+2*i : cellPtrOff+2*i+2]))
			if err := db.readLeafCell(page, ptr, fn); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("SQLite page %d is not a table b-tree page (type %#x)", rootPage, page[base])
	}
}

// readLeafCell decodes one leaf cell, following overflow.
func (db *sqliteDB) readLeafCell(page []byte, ptr int, fn func(rowid int64, vals []sqliteValue) error) error {
	if ptr >= len(page) {
		return fmt.Errorf("bad leaf cell pointer")
	}
	payloadLen, n1 := readVarint(page, ptr)
	rowid, n2 := readVarint(page, ptr+n1)
	if n1 == 0 || n2 == 0 {
		return fmt.Errorf("bad leaf cell header")
	}
	bodyOff := ptr + n1 + n2
	x := int64(db.usable - 35)
	var payload []byte
	if payloadLen <= x {
		if bodyOff+int(payloadLen) > len(page) {
			return fmt.Errorf("leaf payload overruns its page")
		}
		payload = page[bodyOff : bodyOff+int(payloadLen)]
	} else {
		m := int64(((db.usable - 12) * 32 / 255) - 23)
		k := m + ((payloadLen - m) % int64(db.usable-4))
		local := k
		if local > x {
			local = m
		}
		if bodyOff+int(local)+4 > len(page) {
			return fmt.Errorf("leaf payload overruns its page")
		}
		payload = append(payload, page[bodyOff:bodyOff+int(local)]...)
		next := int(binary.BigEndian.Uint32(page[bodyOff+int(local) : bodyOff+int(local)+4]))
		for next != 0 && int64(len(payload)) < payloadLen {
			op, err := db.page(next)
			if err != nil {
				return err
			}
			following := int(binary.BigEndian.Uint32(op[0:4]))
			chunk := op[4:]
			need := int(payloadLen) - len(payload)
			if len(chunk) > need {
				chunk = chunk[:need]
			}
			payload = append(payload, chunk...)
			next = following
		}
		if int64(len(payload)) != payloadLen {
			return fmt.Errorf("overflow chain ended early")
		}
	}
	vals, err := parseRecord(payload)
	if err != nil {
		return err
	}
	return fn(rowid, vals)
}

// tableInfo finds a table's root page and CREATE TABLE column
// names from sqlite_master.
func (db *sqliteDB) tableInfo(name string) (rootPage int, columns []string, err error) {
	err = db.walkTable(1, func(_ int64, vals []sqliteValue) error {
		if len(vals) < 5 {
			return nil
		}
		typ, _ := vals[0].(string)
		tblName, _ := vals[1].(string)
		if typ != "table" || tblName != name {
			return nil
		}
		if rp, ok := vals[3].(int64); ok {
			rootPage = int(rp)
		}
		if sql, ok := vals[4].(string); ok {
			columns = parseCreateTableColumns(sql)
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	if rootPage == 0 {
		return 0, nil, fmt.Errorf("table %q not found", name)
	}
	return rootPage, columns, nil
}

// parseCreateTableColumns extracts the column names from a
// CREATE TABLE statement: the first token of each top-level
// comma-separated definition inside the parentheses.
func parseCreateTableColumns(sql string) []string {
	open := strings.Index(sql, "(")
	closeIdx := strings.LastIndex(sql, ")")
	if open < 0 || closeIdx <= open {
		return nil
	}
	inner := sql[open+1 : closeIdx]
	var defs []string
	depth := 0
	start := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				defs = append(defs, inner[start:i])
				start = i + 1
			}
		}
	}
	defs = append(defs, inner[start:])
	var cols []string
	for _, def := range defs {
		fields := strings.Fields(strings.TrimSpace(def))
		if len(fields) == 0 {
			continue
		}
		head := strings.Trim(fields[0], "\"`[]")
		switch strings.ToUpper(head) {
		case "CONSTRAINT", "PRIMARY", "UNIQUE", "CHECK", "FOREIGN":
			continue
		}
		cols = append(cols, head)
	}
	return cols
}

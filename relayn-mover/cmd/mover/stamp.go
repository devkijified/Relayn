package main

// Build stamp and newer-wins takeover.
//
// Every shipped binary carries a build stamp: the build time in
// YYYYMMDDHHMM form, injected at build time through the linker:
//
//	go build -ldflags "-X main.buildStamp=202610262345"
//
// The stamp is monotonic across builds made in time order, which
// is the only property the takeover rule needs. It is displayed in
// the app header next to the brand ("Build 202610262345") and
// exchanged in the local handshake (/api/state and /peer/health),
// so a launching instance can compare its own stamp against the
// instance already serving the ports.
//
// Takeover rule (see resolveInstance in main.go): a launcher that
// finds a live peer of the SAME role with an OLDER stamp asks it to
// shut down via POST /api/shutdown (the peer honours it only with
// the pair's account header, the existing local API trust), waits a
// bounded time for the ports to free, and takes over. An equal or
// newer peer is left alone and the launcher defers, exactly as
// single-instance always worked. A peer that predates stamps
// answers with an empty stamp, which parses as 0: older than any
// stamped build. Such a peer also predates /api/shutdown, so it
// cannot be asked; the launcher defers and logs why.

import (
	"strconv"
	"strings"
)

// buildStamp is the linker-injected build stamp (YYYYMMDDHHMM).
// Developer builds made without the -X flag carry "" and parse
// as 0: the oldest possible stamp, so a stamped shipped build
// always wins over a local dev build, and two unstamped builds
// compare equal and defer to each other as before.
var buildStamp string

// currentBuildStamp returns this binary's stamp ("" when none was
// injected).
func currentBuildStamp() string { return buildStamp }

// parseStamp reads a stamp as the number it spells. Anything that
// is not a plain run of digits (empty, garbage) parses as 0.
func parseStamp(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// compareStamps orders two stamps: -1 when a is older than b, 0
// when they are the same build moment, +1 when a is newer.
func compareStamps(a, b string) int {
	pa, pb := parseStamp(a), parseStamp(b)
	switch {
	case pa < pb:
		return -1
	case pa > pb:
		return 1
	}
	return 0
}

// peerIsOlder reports whether a live peer answering the handshake
// with stamp peer should yield to a launcher stamped mine.
func peerIsOlder(peer, mine string) bool {
	return compareStamps(peer, mine) < 0
}

// stampLabel renders a stamp for logs and the header: the stamp
// itself, or "none" for a pre-stamp or developer build.
func stampLabel(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return s
}

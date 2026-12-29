package main

// The session table and the interactive-session selection,
// shared by every platform backend. The Windows backend fills
// the table from WTS (view_windows.go); the synthetic backend
// fills it from the simulation config (view_fake.go). One
// selection rule serves the enroll/heartbeat identity, the
// View Screen launcher, and the session diagnostics, so the
// three can never disagree about who is signed in.
//
// The first Windows build answered "who is interactive" with
// the ACTIVE CONSOLE session only. That is wrong on exactly
// the machines Relayn serves most: a server or desktop reached
// only through Remote Desktop has its signed-in person in an
// RDP session while the physical console seat sits empty, so
// the machine reported "no one is signed in" with the owner
// actively using it (found live, 2026-10-27: the owner's RDP
// server listed ONLINE in the Viewer with "No one is signed in
// on this machine" while he was on its desktop over RDP).
//
// The rule, widened the same evening so a user whose session
// is merely away still counts as signed in:
//
//  1. the console session, if it has a user (any state);
//  2. the lowest-id session with a user in a LIVE state
//     (Active 0 or Connected 1);
//  3. the lowest-id session with a user in any other state,
//     picked anyway and marked Away, so View Screen can
//     attempt it and fail honestly by name if capture is
//     impossible, instead of the machine claiming nobody is
//     signed in while a user plainly is.
//
// A pick in a state other than Active or Connected is Away
// whichever rule found it (a console user whose session has
// disconnected sits under rule 1 and is Away).

import (
	"fmt"
	"sort"
	"strings"
)

// WTS session states (WTS_CONNECTSTATE_CLASS) the selection
// reasons about. The full name table lives in wtsStateName.
const (
	wtsStateActive       = 0
	wtsStateConnected    = 1
	wtsStateDisconnected = 4
)

// wtsStateName renders a WTS connection state the way an
// operator reads it in host.log and the diagnostics.
func wtsStateName(state int) string {
	switch state {
	case 0:
		return "Active"
	case 1:
		return "Connected"
	case 2:
		return "ConnectQuery"
	case 3:
		return "Shadow"
	case 4:
		return "Disconnected"
	case 5:
		return "Idle"
	case 6:
		return "Listen"
	case 7:
		return "Reset"
	case 8:
		return "Down"
	case 9:
		return "Init"
	}
	return fmt.Sprintf("state %d", state)
}

// wtsSession is one row of the machine's session table as the
// platform reports it: the WTS session id, the user name on
// it ("" when nobody is signed in there), its connection
// state, whether it is the console session, and the window
// station name WTS reports ("Console", "RDP-Tcp#0", ...).
type wtsSession struct {
	ID      uint32
	User    string
	State   int
	Console bool
	Station string
}

// sessionSelection is the outcome of the selection rule over
// a session table: the picked session when Found, whether the
// pick is Away (its state is not a live one), and which rule
// found it ("console", "live", or "away") for honest logging.
type sessionSelection struct {
	Session wtsSession
	Found   bool
	Away    bool
	Rule    string
}

// liveSessionState reports whether a WTS state counts as a
// live seat: the user is there now (Active), or connected to
// the session even if it is not the foreground one
// (Connected).
func liveSessionState(state int) bool {
	return state == wtsStateActive || state == wtsStateConnected
}

func pickSession(s wtsSession, rule string) sessionSelection {
	return sessionSelection{
		Session: s,
		Found:   true,
		Away:    !liveSessionState(s.State),
		Rule:    rule,
	}
}

// selectInteractiveSession runs the selection rule over a
// session table. Sessions are considered by ascending id, so
// the pick is deterministic for a given table.
func selectInteractiveSession(sessions []wtsSession) sessionSelection {
	sorted := append([]wtsSession(nil), sessions...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, s := range sorted {
		if s.Console && s.User != "" {
			return pickSession(s, "console")
		}
	}
	for _, s := range sorted {
		if s.User != "" && liveSessionState(s.State) {
			return pickSession(s, "live")
		}
	}
	for _, s := range sorted {
		if s.User != "" {
			return pickSession(s, "away")
		}
	}
	return sessionSelection{}
}

// describe renders the selection for host.log: which session
// was picked, by which rule, or why none qualified.
func (p sessionSelection) describe() string {
	if !p.Found {
		return "none (no session has a user signed in)"
	}
	s := p.Session
	switch p.Rule {
	case "console":
		if p.Away {
			return fmt.Sprintf("session %d, user %q (console session, away: state %s)",
				s.ID, s.User, wtsStateName(s.State))
		}
		return fmt.Sprintf("session %d, user %q (console session)", s.ID, s.User)
	case "live":
		return fmt.Sprintf("session %d, user %q (live session, state %s)",
			s.ID, s.User, wtsStateName(s.State))
	default:
		return fmt.Sprintf("session %d, user %q (only away sessions have users; state %s)",
			s.ID, s.User, wtsStateName(s.State))
	}
}

// sessionsDiag is the compact session evidence folded into
// enrollments and heartbeats: how many sessions carry a user,
// split by state class, which session the selection picked
// (0 when none), and whether that pick is away. The console
// and the Viewer render it so a "no one is signed in" claim
// never again stands without the table behind it.
type sessionsDiag struct {
	Users        int  `json:"users"`
	Active       int  `json:"active"`
	Connected    int  `json:"connected"`
	Disconnected int  `json:"disconnected"`
	Other        int  `json:"other"`
	Picked       int  `json:"picked"`
	Away         bool `json:"away"`
}

// diagnoseSessions counts the sessions WITH a user on the
// table, by state class, and stamps the pick onto the result.
func diagnoseSessions(table []wtsSession, pick sessionSelection) sessionsDiag {
	d := sessionsDiag{}
	for _, s := range table {
		if s.User == "" {
			continue
		}
		d.Users++
		switch s.State {
		case wtsStateActive:
			d.Active++
		case wtsStateConnected:
			d.Connected++
		case wtsStateDisconnected:
			d.Disconnected++
		default:
			d.Other++
		}
	}
	if pick.Found {
		d.Picked = int(pick.Session.ID)
		d.Away = pick.Away
	}
	return d
}

// tableHasUser reports whether any row of the table carries
// a signed-in user.
func tableHasUser(table []wtsSession) bool {
	for _, s := range table {
		if s.User != "" {
			return true
		}
	}
	return false
}

// sessionWitness is one independent sighting of the machine's
// session truth, gathered by the platform backend ONLY when
// the primary session table carries no user at all (see
// correctSessionTable). A witness with a User names the
// session it saw that user on; a witness with only a Note
// records a raw answer (an id, a failure, a count) that found
// nobody but must still stand in the log, so a "no one is
// signed in" verdict never rests on one read path again.
//
// The need is a proven failure, not a theory: the first
// hardened table shipped with the per-session user query
// malformed (the server handle argument missing), so EVERY
// session read as userless and the machine reported zero
// signed-in users while the owner worked on its desktop. One
// read path lying must never again be indistinguishable from
// an empty machine.
type sessionWitness struct {
	Source  string // "console" | "enum-ex"
	Session uint32 // the session the sighting belongs to (0 when none)
	User    string // the user seen there ("" when the witness found nobody)
	State   int    // the session's state, when the witness reports one
	Station string // the session's station name, when reported
	Note    string // a raw answer rendered verbatim when set
}

// correctSessionTable applies witness sightings to a primary
// table that carries no user: a sighting patches the row for
// its session (or appends one when the primary enumeration
// never listed it, marked as the console session when its id
// is the console id), and every witness is rendered as a note
// line for the log. The selection rule then runs over the
// corrected table, so a user any honest witness saw is a user
// the machine reports. It is a pure function: the platform
// backends gather, this decides, and the tests pin the
// deciding off-Windows where the gathering cannot run.
func correctSessionTable(table []wtsSession, consoleID uint32, witnesses []sessionWitness) ([]wtsSession, []string) {
	out := append([]wtsSession(nil), table...)
	notes := []string{}
	byID := map[uint32]int{}
	for i, s := range out {
		byID[s.ID] = i
	}
	for _, w := range witnesses {
		if w.Note != "" {
			notes = append(notes, fmt.Sprintf("witness %s: %s", w.Source, w.Note))
		}
		if w.User == "" {
			continue
		}
		if w.Note == "" {
			notes = append(notes, fmt.Sprintf("witness %s: session %d carries user %q (state %s)",
				w.Source, w.Session, w.User, wtsStateName(w.State)))
		}
		if i, ok := byID[w.Session]; ok {
			if out[i].User == "" {
				out[i].User = w.User
				notes = append(notes, fmt.Sprintf(
					"session table corrected by witness %s: session %d user is %q (the primary read missed it)",
					w.Source, w.Session, w.User))
			}
			continue
		}
		out = append(out, wtsSession{
			ID:      w.Session,
			User:    w.User,
			State:   w.State,
			Console: consoleID != 0xFFFFFFFF && w.Session == consoleID,
			Station: w.Station,
		})
		byID[w.Session] = len(out) - 1
		notes = append(notes, fmt.Sprintf(
			"session table corrected by witness %s: session %d user is %q (the primary read never listed this session)",
			w.Source, w.Session, w.User))
	}
	return out, notes
}

// sessionTableLog renders the full session table plus the
// pick as log text, one session per line, with any witness
// notes (see correctSessionTable) ahead of the pick. The
// headless runner writes this to host.log at loop start and
// whenever the rendered text changes, so the evidence on a
// real machine is the table itself, not a bare claim.
func sessionTableLog(table []wtsSession, pick sessionSelection, notes []string, enumErr error) string {
	var b strings.Builder
	if enumErr != nil {
		fmt.Fprintf(&b, "session enumeration failed: %v\n", enumErr)
	}
	if len(table) == 0 && enumErr == nil {
		b.WriteString("session table: (no sessions)\n")
	}
	for _, s := range table {
		fmt.Fprintf(&b, "session %d: state %s (%d), station %q, user %q, console %v\n",
			s.ID, wtsStateName(s.State), s.State, s.Station, s.User, s.Console)
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "session %s\n", n)
	}
	fmt.Fprintf(&b, "session pick: %s", pick.describe())
	return b.String()
}

// platformSessionTable is defined per platform
// (view_windows.go, view_fake.go): on Windows it enumerates
// the real WTS session table; off Windows it builds the
// table from the simulation config. Both run the one
// selection rule above over the result.

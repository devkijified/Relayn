package main

// Unit tests for the interactive session selection rule
// (sessions.go): the pure function the Windows backend feeds
// with WTSEnumerateSessions output and the synthetic backend
// feeds with the simulated list. Fake-fed, so they run anywhere.
//
// The shapes are the ones real machines present. The RDP-only
// shape is the live bug the widened rule fixes (2026-10-27): a
// server whose only signed-in person sits in a Remote Desktop
// session while the console seat is empty must report that
// person, not "no one is signed in". The away shapes are the
// same evening's second widening: a user whose session exists
// but is disconnected is still signed in, picked and marked
// Away, so View Screen attempts the session instead of the
// machine claiming the seat is empty.

import (
	"strings"
	"testing"
)

func TestSelectInteractiveSession(t *testing.T) {
	cases := []struct {
		name     string
		sessions []wtsSession
		wantUser string
		wantOK   bool
		wantAway bool
		wantRule string
	}{
		{
			name:     "no sessions at all",
			sessions: nil,
			wantOK:   false,
		},
		{
			name: "console seat empty, nobody anywhere",
			sessions: []wtsSession{
				{ID: 0, State: 6},
				{ID: 1, State: wtsStateActive, Console: true},
			},
			wantOK: false,
		},
		{
			name: "console user only",
			sessions: []wtsSession{
				{ID: 1, User: "Adaeze", State: wtsStateActive, Console: true},
			},
			wantUser: "Adaeze", wantOK: true, wantRule: "console",
		},
		{
			name: "rdp user only, console seat empty: the owner's server shape",
			sessions: []wtsSession{
				{ID: 1, State: wtsStateActive, Console: true},
				{ID: 2, User: "Administrator", State: wtsStateActive, Station: "RDP-Tcp#0"},
			},
			wantUser: "Administrator", wantOK: true, wantRule: "live",
		},
		{
			name: "rdp user in Connected state counts as live",
			sessions: []wtsSession{
				{ID: 1, State: wtsStateActive, Console: true},
				{ID: 3, User: "Administrator", State: wtsStateConnected, Station: "RDP-Tcp#1"},
			},
			wantUser: "Administrator", wantOK: true, wantRule: "live",
		},
		{
			name: "console user beats an rdp user",
			sessions: []wtsSession{
				{ID: 2, User: "RemoteUser", State: wtsStateActive, Station: "RDP-Tcp#0"},
				{ID: 1, User: "ConsoleUser", State: wtsStateActive, Console: true},
			},
			wantUser: "ConsoleUser", wantOK: true, wantRule: "console",
		},
		{
			name: "console user beats a lower-id rdp user",
			sessions: []wtsSession{
				{ID: 1, User: "RemoteUser", State: wtsStateActive, Station: "RDP-Tcp#0"},
				{ID: 5, User: "ConsoleUser", State: wtsStateActive, Console: true},
			},
			wantUser: "ConsoleUser", wantOK: true, wantRule: "console",
		},
		{
			name: "lowest active rdp id wins",
			sessions: []wtsSession{
				{ID: 7, User: "Second", State: wtsStateActive},
				{ID: 3, User: "First", State: wtsStateActive},
			},
			wantUser: "First", wantOK: true, wantRule: "live",
		},
		{
			name: "a live session beats an away one with a lower id",
			sessions: []wtsSession{
				{ID: 2, User: "AwayUser", State: wtsStateDisconnected},
				{ID: 9, User: "LiveUser", State: wtsStateConnected},
			},
			wantUser: "LiveUser", wantOK: true, wantRule: "live",
		},
		{
			name: "rdp user who disconnected is picked anyway, marked away",
			sessions: []wtsSession{
				{ID: 1, State: wtsStateActive, Console: true},
				{ID: 2, User: "Administrator", State: wtsStateDisconnected, Station: "RDP-Tcp#0"},
			},
			wantUser: "Administrator", wantOK: true, wantAway: true, wantRule: "away",
		},
		{
			name: "lowest away id wins when only away users exist",
			sessions: []wtsSession{
				{ID: 8, User: "Second", State: wtsStateDisconnected},
				{ID: 4, User: "First", State: 5}, // Idle: also not live
			},
			wantUser: "First", wantOK: true, wantAway: true, wantRule: "away",
		},
		{
			name: "console user present but not active still wins, and is away",
			sessions: []wtsSession{
				{ID: 2, User: "RemoteUser", State: wtsStateActive, Station: "RDP-Tcp#0"},
				{ID: 1, User: "ConsoleUser", State: wtsStateDisconnected, Console: true},
			},
			wantUser: "ConsoleUser", wantOK: true, wantAway: true, wantRule: "console",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := selectInteractiveSession(tc.sessions)
			if got.Found != tc.wantOK {
				t.Fatalf("found = %v, want %v (pick %+v)", got.Found, tc.wantOK, got)
			}
			if !tc.wantOK {
				return
			}
			if got.Session.User != tc.wantUser {
				t.Fatalf("user = %q, want %q", got.Session.User, tc.wantUser)
			}
			if got.Away != tc.wantAway {
				t.Fatalf("away = %v, want %v", got.Away, tc.wantAway)
			}
			if got.Rule != tc.wantRule {
				t.Fatalf("rule = %q, want %q", got.Rule, tc.wantRule)
			}
		})
	}
}

// The diagnostic counts sessions WITH a user by state class
// and stamps the pick, so the console can show the evidence
// behind a signed-in claim (or its absence).
func TestDiagnoseSessions(t *testing.T) {
	table := []wtsSession{
		{ID: 0, State: 6}, // listener, no user: not counted
		{ID: 1, State: wtsStateActive, Console: true},
		{ID: 2, User: "Administrator", State: wtsStateActive, Station: "RDP-Tcp#0"},
		{ID: 3, User: "Second", State: wtsStateConnected},
		{ID: 4, User: "Third", State: wtsStateDisconnected},
		{ID: 5, User: "Fourth", State: 5},
	}
	pick := selectInteractiveSession(table)
	d := diagnoseSessions(table, pick)
	if d.Users != 4 || d.Active != 1 || d.Connected != 1 || d.Disconnected != 1 || d.Other != 1 {
		t.Fatalf("diag = %+v, want 4 users (1 active, 1 connected, 1 disconnected, 1 other)", d)
	}
	if d.Picked != 2 || d.Away {
		t.Fatalf("diag pick = %d away %v, want session 2, not away", d.Picked, d.Away)
	}

	awayTable := []wtsSession{
		{ID: 1, State: wtsStateActive, Console: true},
		{ID: 2, User: "Administrator", State: wtsStateDisconnected},
	}
	d = diagnoseSessions(awayTable, selectInteractiveSession(awayTable))
	if d.Users != 1 || d.Disconnected != 1 || d.Picked != 2 || !d.Away {
		t.Fatalf("away diag = %+v, want 1 disconnected user, pick 2, away", d)
	}

	d = diagnoseSessions(nil, sessionSelection{})
	if d.Users != 0 || d.Picked != 0 || d.Away {
		t.Fatalf("empty diag = %+v, want all zero", d)
	}
}

// The host.log rendering carries every field the owner would
// need to see the truth on a real machine: id, state name and
// number, station, user, console flag, and the pick line.
func TestSessionTableLog(t *testing.T) {
	table := []wtsSession{
		{ID: 1, State: wtsStateActive, Console: true, Station: "Console"},
		{ID: 2, User: "Administrator", State: wtsStateDisconnected, Station: "RDP-Tcp#0"},
	}
	out := sessionTableLog(table, selectInteractiveSession(table), nil, nil)
	for _, want := range []string{
		`session 2: state Disconnected (4), station "RDP-Tcp#0", user "Administrator", console false`,
		`session pick: session 2, user "Administrator" (only away sessions have users; state Disconnected)`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("log missing %q in:\n%s", want, out)
		}
	}
	none := sessionTableLog(nil, sessionSelection{}, nil, nil)
	if !strings.Contains(none, "session pick: none (no session has a user signed in)") {
		t.Fatalf("empty log = %q", none)
	}
}

// The witness correction (sessions.go): a primary table that
// read every user as "" is repaired by any witness that saw a
// user, in place when the session exists and by appending
// when it does not, and the correction is narrated in the
// notes. This is the pure half of the hardening against the
// 2026-10-27 failure, where one malformed read path made a
// machine with the owner on its desktop report zero users.
func TestCorrectSessionTable(t *testing.T) {
	primary := []wtsSession{
		{ID: 0, State: 5, Station: "Console"},
		{ID: 1, State: wtsStateActive, Station: "RDP-Tcp#0"},
		{ID: 2, State: 6, Station: "RDP-Tcp#1"},
	}
	witnesses := []sessionWitness{
		{Source: "console", Session: 1, User: "Administrator",
			Note: `WTSGetActiveConsoleSessionId answered session 1; a direct user query on it answered "Administrator"`},
		{Source: "enum-ex", Session: 7, User: "tech", State: wtsStateConnected, Station: "RDP-Tcp#9"},
	}
	out, notes := correctSessionTable(primary, 1, witnesses)
	if len(out) != 4 {
		t.Fatalf("corrected table has %d rows, want 4: %+v", len(out), out)
	}
	if out[1].User != "Administrator" {
		t.Fatalf("session 1 user = %q, want the witness's Administrator", out[1].User)
	}
	if out[3].ID != 7 || out[3].User != "tech" || !out[3].Console == false {
		t.Fatalf("appended row = %+v, want session 7 user tech, not console", out[3])
	}
	joined := strings.Join(notes, "\n")
	for _, want := range []string{
		"witness console:",
		"session table corrected by witness console: session 1",
		"witness enum-ex: session 7 carries user \"tech\"",
		"session table corrected by witness enum-ex: session 7",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("notes missing %q in:\n%s", want, joined)
		}
	}
	// The corrected table feeds the one selection rule: the
	// witnessed user is now pickable, so the machine stops
	// claiming it is empty.
	pick := selectInteractiveSession(out)
	if !pick.Found || pick.Session.User != "Administrator" {
		t.Fatalf("pick after correction = %+v, want Administrator", pick)
	}
	// The input table is never mutated.
	if primary[1].User != "" {
		t.Fatal("correctSessionTable mutated its input")
	}
	// A witness that found nobody corrects nothing but still
	// stands in the notes by name.
	out2, notes2 := correctSessionTable(primary, 0xFFFFFFFF, []sessionWitness{
		{Source: "console", Note: "WTSGetActiveConsoleSessionId answered no active console session (0xFFFFFFFF)"},
		{Source: "enum-ex", Note: "WTSEnumerateSessionsEx saw 3 session(s), none carrying a user name"},
	})
	if tableHasUser(out2) {
		t.Fatalf("empty witnesses produced a user: %+v", out2)
	}
	if len(notes2) != 2 {
		t.Fatalf("notes = %v, want both raw answers preserved", notes2)
	}
	// The log rendering carries the witness lines ahead of the
	// pick, so host.log shows WHY a zero verdict stands.
	rendered := sessionTableLog(out2, selectInteractiveSession(out2), notes2, nil)
	if !strings.Contains(rendered, "session witness console:") ||
		!strings.Contains(rendered, "session pick: none") {
		t.Fatalf("rendered log missing witness lines:\n%s", rendered)
	}
}

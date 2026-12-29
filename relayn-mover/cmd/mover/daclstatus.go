package main

// The service DACL's heartbeat-visible status.
//
// The restrictive service DACL is the Background Admin's "the
// signed-in user cannot stop this service" clause, pinned at
// plant time (pinServiceDACL, service_windows.go). For the
// whole first day of real machines it silently was NOT
// pinned: the descriptor build failed on every plant with
// ERROR_INVALID_PARAMETER (a hand-marshalled call passed NULL
// where the API requires the descriptor's out-pointer) and
// the only trace was one line in a log file nobody could find.
// The law this file serves: the DACL's state is a fact the
// guard REPORTS, on every heartbeat, derived from the actual
// descriptor the SCM holds, never from what a plant hoped
// happened. The service re-derives it at every start
// (platformServiceSelfCheck) and self-pins when it can.
//
// States:
//
//	"pinned"  the SCM's descriptor for the service is the
//	          restrictive one (query-only for interactive and
//	          service users, full control for SYSTEM and
//	          administrators).
//	"default" the service is running with the platform default
//	          descriptor. The detail says why, in the words of
//	          the failure that left it so, and the fact is on
//	          the record: a signed-in standard user CAN stop
//	          this service.
//	"unknown" not derived in this run (a foreground run, a
//	          non-Windows platform, or a self-check that could
//	          not run). The detail says which.

import (
	"strings"
	"sync"
)

type serviceDACLStatus struct {
	State  string
	Detail string
}

var daclStatusMu sync.RWMutex
var daclStatus = serviceDACLStatus{
	State:  "unknown",
	Detail: "not checked in this run",
}

// setServiceDACLStatus records the derived state (plant and
// self-check write; the heartbeat reads).
func setServiceDACLStatus(state, detail string) {
	daclStatusMu.Lock()
	defer daclStatusMu.Unlock()
	daclStatus = serviceDACLStatus{State: state, Detail: detail}
}

// currentServiceDACLStatus is the heartbeat's snapshot.
func currentServiceDACLStatus() serviceDACLStatus {
	daclStatusMu.RLock()
	defer daclStatusMu.RUnlock()
	return daclStatus
}

// serviceDACLPinnedShape reports whether an SDDL DACL string
// carries the restrictive shape: the interactive (IU) and
// service (SU) logon users hold rights that exclude every
// right that could alter or end the service (stop, start,
// pause, change config, delete, write DAC, write owner,
// generic write, generic all). The check is structural, not
// a substring match on the pinned constant: the SCM's SDDL
// rendering may order an ACE's rights differently from the
// string that was pinned, and a matcher demanding the
// constant byte-for-byte could report "default" forever on
// a machine whose descriptor is in fact restrictive. The
// record must tell the truth about the descriptor, not
// grade its rendering.
func serviceDACLPinnedShape(sddl string) bool {
	forbidden := map[string]bool{
		"WP": true, // SERVICE_STOP
		"RP": true, // SERVICE_START
		"DT": true, // SERVICE_PAUSE_CONTINUE
		"DC": true, // SERVICE_CHANGE_CONFIG
		"SD": true, // DELETE
		"WD": true, // WRITE_DAC
		"WO": true, // WRITE_OWNER
		"GW": true, // GENERIC_WRITE
		"GA": true, // GENERIC_ALL
	}
	seen := map[string]bool{}
	for _, ace := range strings.Split(sddl, "(") {
		fields := strings.Split(ace, ";")
		if len(fields) < 6 || fields[0] != "A" {
			continue
		}
		sid := strings.TrimSuffix(fields[len(fields)-1], ")")
		if sid != "IU" && sid != "SU" {
			continue
		}
		rights := fields[2]
		clean := true
		for i := 0; i+2 <= len(rights); i += 2 {
			if forbidden[rights[i:i+2]] {
				clean = false
				break
			}
		}
		if clean {
			seen[sid] = true
		}
	}
	return seen["IU"] && seen["SU"]
}

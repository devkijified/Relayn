package main

// The planted-build reader and the one build comparison rule
// every plant rung uses (the bare-run ladder in selfplant.go,
// the plant protocol in plantops.go, the per-user rung in
// userplant.go).
//
// The defect this closes: a plant was forever. Once a Host was
// planted, running a newer delivered exe changed nothing: the
// bare-run ladder saw a running service and exited politely,
// a stopped plant was started on its old binary, the plant
// protocol copied over a locked running image and aborted,
// and the per-user rung could not tell a newer plant from an
// older one. The owner ran the new Host on his server on
// 2026-10-31 and the service kept heartbeating the old stamp
// under the same identity, because no rung ever compared the
// launcher's build against the planted binary's build.
//
// The comparison needs the planted binary's build, and the
// only record a planted exe carries of it is the stamp the
// linker embedded in its own bytes (stamp.go). So the reader
// below scans a planted file for that stamp, and the rule
// falls back to size when either side's stamp is unreadable:
// a pre-stamp plant and a developer build both parse as no
// stamp, and for them a different size is the only honest
// sign of a different build.

import (
	"fmt"
	"os"
	"path/filepath"
)

// extractPlantedStamp reads the build stamp out of a planted
// executable's bytes. The stamp is a plain ASCII string, 12
// digits in YYYYMMDDHHMM form, so it opens with "20". A
// shipped binary carries it several times over (the variable
// itself and the header and handshake strings built from it),
// so the most frequent 12-digit candidate wins. No candidate,
// a tie for most frequent, or an unreadable file answers "":
// the stamp is unreadable and the comparison falls back to
// size.
func extractPlantedStamp(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return stampOfBytes(raw)
}

// stampOfBytes is extractPlantedStamp over a byte slice, so
// the scan itself is testable without a real binary.
func stampOfBytes(raw []byte) string {
	counts := map[string]int{}
	for i := 0; i+12 <= len(raw); i++ {
		if raw[i] != '2' || raw[i+1] != '0' {
			continue
		}
		ok := true
		for j := i + 2; j < i+12; j++ {
			if raw[j] < '0' || raw[j] > '9' {
				ok = false
				break
			}
		}
		if ok {
			counts[string(raw[i:i+12])]++
		}
	}
	best := ""
	bestN := 0
	tied := false
	for cand, n := range counts {
		switch {
		case n > bestN:
			best, bestN, tied = cand, n, false
		case n == bestN:
			tied = true
		}
	}
	if tied {
		return ""
	}
	return best
}

// buildIsNewer is the comparison rule: the launcher replaces
// the plant when it is newer, where newer means the stamp is
// greater when both builds carry a readable stamp (stamps are
// build moments, so the greater stamp is the newer build).
// When either stamp is unreadable, size stands in: a
// different size is a different build and the launcher
// replaces it; the same size is the same build.
func buildIsNewer(selfStamp string, selfSize int64, plantedStamp string, plantedSize int64) bool {
	if selfStamp != "" && plantedStamp != "" {
		return parseStamp(selfStamp) > parseStamp(plantedStamp)
	}
	return selfSize != plantedSize
}

// selfNewerThanPlantedFile compares this process's own build
// (the linker stamp and the executable's size) with the
// binary planted at path, by buildIsNewer's rule. An error
// means the comparison could not be made at all: one of the
// two files could not even be measured. A planted file that
// measures fine but carries no readable stamp still compares,
// by size.
func selfNewerThanPlantedFile(path string) (bool, error) {
	if path == "" {
		return false, fmt.Errorf("no planted path to compare against")
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	selfInfo, err := os.Stat(exe)
	if err != nil {
		return false, err
	}
	plantedInfo, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	return buildIsNewer(buildStamp, selfInfo.Size(), extractPlantedStamp(path), plantedInfo.Size()), nil
}

// asidePathFor names the sibling a planted exe is renamed
// aside to while its replacement lands: the planted build's
// stamp rides in the name when it can be read
// (RelaynHost.exe.202610310806.old), so a leftover says which
// build it was. A pre-stamp binary gets the plain ".old".
func asidePathFor(path string) string {
	if stamp := extractPlantedStamp(path); stamp != "" {
		return path + "." + stamp + ".old"
	}
	return path + ".old"
}

// cleanupOldSiblings removes the aside siblings earlier
// plants and updates left behind, best effort and never
// fatal: one still locked by a running process simply stays
// for the next run to try again.
func cleanupOldSiblings(path string) {
	_ = os.Remove(path + ".old")
	matches, err := filepath.Glob(path + ".*.old")
	if err != nil {
		return
	}
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

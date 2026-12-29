// Build stamp extraction from a compiled binary's bytes.
//
// A shipped base exe carries its build stamp exactly once: the
// linker writes -X main.buildStamp=YYYYMMDDHHMM as a 12 digit
// string into the binary. The anchor (cmd/mover/anchor.go), the
// Go cloud and the TS console all answer the same question,
// "which build is this file?", and they answer it the same way:
// scan the bytes for ASCII runs shaped 20 + 10 digits, bounded
// by non-digits, that parse as a plausible date and time
// (month 01-12, day 01-31, hour 00-23, minute 00-59), and take
// the numerically largest. Taking the largest makes the check
// robust against incidental digit runs that merely look dated
// (timestamps baked into resources, version tables): the real
// stamp is the current build, which is never the oldest date in
// its own binary. The TS server mirrors this algorithm in
// extractBuildStamp (mover-console.ts); the two must stay in
// step, and the e2e suite pins the agreement end to end.
package config

// stampCandidateLen is the exact length of a build stamp:
// YYYYMMDDHHMM.
const stampCandidateLen = 12

// ExtractBuildStamp returns the build stamp embedded in data,
// or "" when the bytes carry no plausible stamp. The scan is a
// single pass; digit runs longer than 12 simply fail the
// boundary checks at every offset inside them except where a
// 12 digit window is bounded by non-digits, which is exactly
// the shape the linker string has.
func ExtractBuildStamp(data []byte) string {
	best := ""
	for i := 0; i+stampCandidateLen <= len(data); i++ {
		if data[i] != '2' || data[i+1] != '0' {
			continue
		}
		// Every byte of the candidate must be a digit.
		ok := true
		for j := 2; j < stampCandidateLen; j++ {
			if data[i+j] < '0' || data[i+j] > '9' {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		// Boundaries: the bytes either side must be non-digits
		// (or the edge of the buffer), so a 12 digit window
		// inside a longer number never counts.
		if i > 0 && data[i-1] >= '0' && data[i-1] <= '9' {
			continue
		}
		if i+stampCandidateLen < len(data) {
			if b := data[i+stampCandidateLen]; b >= '0' && b <= '9' {
				continue
			}
		}
		cand := string(data[i : i+stampCandidateLen])
		if !plausibleStamp(cand) {
			continue
		}
		if cand > best {
			best = cand
		}
	}
	return best
}

// plausibleStamp checks the calendar shape of a YYYYMMDDHHMM
// candidate: month 01-12, day 01-31, hour 00-23, minute 00-59.
func plausibleStamp(s string) bool {
	if len(s) != stampCandidateLen {
		return false
	}
	num := func(a, b int) int {
		return int(s[a]-'0')*10 + int(s[b]-'0')
	}
	month, day := num(4, 5), num(6, 7)
	hour, minute := num(8, 9), num(10, 11)
	return month >= 1 && month <= 12 && day >= 1 && day <= 31 &&
		hour <= 23 && minute <= 59
}

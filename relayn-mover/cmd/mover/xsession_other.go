//go:build !windows

package main

import "fmt"

// Off-Windows stub for path X. Child Sessions are a Windows
// Terminal Services feature; CI pins the types and refusal text
// here without loading wtsapi32.

func probeXSession() xSessionProbe {
	return xSessionProbe{
		Path:    xSessionPathNone,
		Refusal: refuseXSession("unsupported-platform"),
		Notes: []string{
			"path X (Microsoft Child Sessions) requires Windows 8+ / Server 2012+ with the Remote Desktop server stack",
		},
	}
}

func enableXChildSessions() (xSessionProbe, error) {
	p := probeXSession()
	return p, fmt.Errorf("%s", p.Refusal)
}

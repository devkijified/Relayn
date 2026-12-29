//go:build !windows

package main

import "fmt"

func findDeskChildHelper() (string, error) {
	return "", fmt.Errorf("%s", refuseXSession("unsupported-platform"))
}

func birthXChildSession() (xChildBirth, error) {
	b := xChildBirth{Refusal: refuseXSession("unsupported-platform")}
	return b, fmt.Errorf("%s", b.Refusal)
}

func stopXChildBirth() {}

func probeXChildBirth() (xSessionProbe, xChildBirth, error) {
	p := probeXSession()
	b := xChildBirth{Refusal: p.Refusal}
	return p, b, fmt.Errorf("%s", p.Refusal)
}

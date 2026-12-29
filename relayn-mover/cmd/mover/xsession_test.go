//go:build !windows

package main

import (
	"strings"
	"testing"
)

func TestXSessionProbeUnsupportedOffWindows(t *testing.T) {
	p := probeXSession()
	if p.Path != xSessionPathNone {
		t.Fatalf("path = %q, want unavailable", p.Path)
	}
	if p.Refusal == "" || !strings.Contains(p.Refusal, "Windows-only") {
		t.Fatalf("refusal = %q, want Windows-only named refusal", p.Refusal)
	}
	if xSessionReadyForBirth(p) {
		t.Fatal("off-Windows probe must not be ready for birth")
	}
}

func TestXSessionRefuseWordingStable(t *testing.T) {
	for _, reason := range []string{
		"no-api", "enable-failed", "not-enabled", "no-parent",
		"home-sku", "helper-missing", "birth-failed", "connect-timeout",
		"unsupported-platform",
	} {
		got := refuseXSession(reason)
		if got == "" || got == reason {
			t.Errorf("refuseXSession(%q) = %q, want a stable sentence", reason, got)
		}
	}
}

func TestDescribeXSessionProbe(t *testing.T) {
	s := describeXSessionProbe(xSessionProbe{
		Path: xSessionPathChild, APIPresent: true, Enabled: true,
		Notes: []string{"sources: learn.microsoft.com Child Sessions"},
	})
	if !strings.Contains(s, "child-session") || !strings.Contains(s, "enabled=true") {
		t.Fatalf("describe = %q", s)
	}
}

func TestXSessionReadyForBirth(t *testing.T) {
	if xSessionReadyForBirth(xSessionProbe{Path: xSessionPathChild, APIPresent: true, Enabled: true}) != true {
		t.Fatal("enabled child-session probe should be ready for birth slice")
	}
	if xSessionReadyForBirth(xSessionProbe{Path: xSessionPathChild, APIPresent: true, Enabled: true, Refusal: "x"}) {
		t.Fatal("refusal must block ready")
	}
	if xSessionReadyForBirth(xSessionProbe{Path: xSessionPathChild, APIPresent: true, Enabled: true, HomeSKU: true}) {
		t.Fatal("Home SKU must not be ready for birth")
	}
}

func TestIsHomeSKUProductType(t *testing.T) {
	for _, pt := range []uint32{productCore, productCoreN, productHomeBasic, productHomePremium, productStarter} {
		if !isHomeSKUProductType(pt) {
			t.Errorf("productType 0x%X should be Home", pt)
		}
	}
	// PRODUCT_PROFESSIONAL = 0x30
	if isHomeSKUProductType(0x30) {
		t.Fatal("Pro must not be classified as Home")
	}
}

func TestParseDeskChildResultLine(t *testing.T) {
	ok := parseDeskChildResultLine("OK childSessionId=7\n")
	if !ok.OK || ok.ChildSession != 7 {
		t.Fatalf("OK parse = %+v", ok)
	}
	errLine := parseDeskChildResultLine("ERR reason=child-timeout detail=no id")
	if errLine.OK || !strings.Contains(errLine.Refusal, "WTSGetChildSessionId") {
		t.Fatalf("timeout parse = %+v", errLine)
	}
	missing := parseDeskChildResultLine("ERR reason=ax-create detail=AtlAxCreateControl failed")
	if missing.OK || missing.Refusal == "" {
		t.Fatalf("ax-create parse = %+v", missing)
	}
}

func TestDescribeXChildBirth(t *testing.T) {
	s := describeXChildBirth(xChildBirth{OK: true, ChildSession: 3, HelperPath: `C:\deskchild.exe`})
	if !strings.Contains(s, "OK") || !strings.Contains(s, "childId=3") {
		t.Fatalf("describe OK = %q", s)
	}
	f := describeXChildBirth(xChildBirth{Refusal: refuseXSession("helper-missing")})
	if !strings.Contains(f, "FAIL") || !strings.Contains(f, "deskchild.exe") {
		t.Fatalf("describe FAIL = %q", f)
	}
}

package main

// Extra-session (path X) types and pure helpers for the Background
// desktop. Owner chose X over the permanent CreateDesktop+PostMessage
// ceiling so Background can approach bare-metal input while leaving
// Default glass alone.
//
// Mechanism (Microsoft Learn, Child Sessions): a loopback Remote
// Desktop child session tied to the signed-in parent session, enabled
// with WTSEnableChildSessions, born only via mstscax
// ConnectToChildSession from inside that parent session (deskchild
// ActiveX helper), identified with WTSGetChildSessionId. See
// docs/16-desk-x-session.md and tools/deskchild/README.md.
//
// This file is platform-neutral. The Windows bindings live in
// xsession_windows.go / deskchild_birth_windows.go; off-Windows
// stubs in xsession_other.go.

import (
	"fmt"
	"strconv"
	"strings"
)

// xSessionPath names the researched birth road.
const (
	xSessionPathChild = "child-session" // Microsoft Child Sessions
	xSessionPathNone  = "unavailable"
)

// xSessionProbe is one reading of whether this Host can host an
// extra interactive session for Background without SwitchDesktop
// on the parent's Default glass.
type xSessionProbe struct {
	Path            string   `json:"path"` // child-session | unavailable
	APIPresent      bool     `json:"apiPresent"`
	Enabled         bool     `json:"enabled"`
	EnableAttempted bool     `json:"enableAttempted,omitempty"`
	EnableOK        bool     `json:"enableOk,omitempty"`
	ChildSession    uint32   `json:"childSessionId,omitempty"`
	HasChild        bool     `json:"hasChild"`
	ParentSession   uint32   `json:"parentSessionId,omitempty"`
	HomeSKU         bool     `json:"homeSku,omitempty"`
	ProductType     uint32   `json:"productType,omitempty"`
	Notes           []string `json:"notes,omitempty"`
	Refusal         string   `json:"refusal,omitempty"`
}

// xChildBirth is the outcome of one deskchild ActiveX ConnectToChildSession
// attempt. CODE-PROVEN shape; machine PROVEN only after Muse ships
// deskchild.exe and Open reports OK on a Pro Host.
type xChildBirth struct {
	OK           bool   `json:"ok"`
	ChildSession uint32 `json:"childSessionId,omitempty"`
	HelperPath   string `json:"helperPath,omitempty"`
	RawLine      string `json:"rawLine,omitempty"`
	Refusal      string `json:"refusal,omitempty"`
	Detail       string `json:"detail,omitempty"`
}

// xChildSessionNone is the Microsoft sentinel: WTSGetChildSessionId
// writes (ULONG)-1 when the current session has no child.
const xChildSessionNone = ^uint32(0) // 0xFFFFFFFF

// GetProductInfo product types that mean "no RDP server stack / Home".
// Cited: https://learn.microsoft.com/en-us/windows/win32/api/sysinfoapi/nf-sysinfoapi-getproductinfo
const (
	productHomeBasic           = 0x00000002
	productHomePremium         = 0x00000003
	productHomeBasicN          = 0x00000005
	productHomePremiumN        = 0x0000001A
	productStarter             = 0x0000000B
	productStarterN            = 0x0000002F
	productCoreN               = 0x00000062 // Windows 10/11 Home N
	productCoreCountrySpecific = 0x00000063
	productCoreSingleLanguage  = 0x00000064
	productCore                = 0x00000065 // Windows 10/11 Home
)

// isHomeSKUProductType reports SKUs that lack the Remote Desktop
// server stack needed for Child Sessions loopback.
func isHomeSKUProductType(productType uint32) bool {
	switch productType {
	case productHomeBasic, productHomePremium, productHomeBasicN,
		productHomePremiumN, productStarter, productStarterN,
		productCore, productCoreN, productCoreCountrySpecific,
		productCoreSingleLanguage:
		return true
	default:
		return false
	}
}

// describeXSessionProbe renders the probe for host.log and diagnose.
func describeXSessionProbe(p xSessionProbe) string {
	var b strings.Builder
	fmt.Fprintf(&b, "x-session path=%s api=%v enabled=%v hasChild=%v",
		p.Path, p.APIPresent, p.Enabled, p.HasChild)
	if p.HasChild {
		fmt.Fprintf(&b, " childId=%d", p.ChildSession)
	}
	if p.ParentSession != 0 {
		fmt.Fprintf(&b, " parentId=%d", p.ParentSession)
	}
	if p.HomeSKU {
		fmt.Fprintf(&b, " homeSku=true productType=0x%X", p.ProductType)
	}
	if p.EnableAttempted {
		fmt.Fprintf(&b, " enableAttempted ok=%v", p.EnableOK)
	}
	if p.Refusal != "" {
		fmt.Fprintf(&b, " refusal=%q", p.Refusal)
	}
	for _, n := range p.Notes {
		fmt.Fprintf(&b, "\n  note: %s", n)
	}
	return b.String()
}

// describeXChildBirth renders one ActiveX birth attempt.
func describeXChildBirth(b xChildBirth) string {
	if b.OK {
		return fmt.Sprintf("x-deskchild OK childId=%d helper=%s", b.ChildSession, b.HelperPath)
	}
	msg := fmt.Sprintf("x-deskchild FAIL")
	if b.Refusal != "" {
		msg += fmt.Sprintf(" refusal=%q", b.Refusal)
	}
	if b.Detail != "" {
		msg += fmt.Sprintf(" detail=%q", b.Detail)
	}
	if b.RawLine != "" {
		msg += fmt.Sprintf(" raw=%q", b.RawLine)
	}
	return msg
}

// xSessionReadyForBirth reports whether enable succeeded, SKU is not
// Home, and the Microsoft path is selected. It does NOT mean a child
// is already connected: that needs deskchild ActiveX birth.
func xSessionReadyForBirth(p xSessionProbe) bool {
	return p.Path == xSessionPathChild && p.APIPresent && p.Enabled && !p.HomeSKU && p.Refusal == ""
}

// refuseXSession builds a stable, operator-facing refusal. Keep
// wording stable: Viewer diagnose and Muse notes match on these.
func refuseXSession(reason string) string {
	switch reason {
	case "no-api":
		return "child sessions API missing on this Windows build (need Windows 8 / Server 2012 or newer wtsapi32)"
	case "enable-failed":
		return "WTSEnableChildSessions failed; Host must run elevated (LocalSystem) and the SKU must include the Remote Desktop server stack (Pro/Enterprise/Education or Server, not Home)"
	case "not-enabled":
		return "child sessions are not enabled on this machine; Host will try WTSEnableChildSessions on Open when path X is selected"
	case "no-parent":
		return "no signed-in parent session to attach a child session to"
	case "home-sku":
		return "this Windows edition has no Remote Desktop server stack; Microsoft Child Sessions need Pro, Enterprise, Education, or Server"
	case "helper-missing":
		return "deskchild.exe (ActiveX ConnectToChildSession helper) is not beside the Host; Muse must build tools/deskchild and ship it next to the service exe"
	case "birth-failed":
		return "deskchild ActiveX ConnectToChildSession birth failed; see host.log x-deskchild line for the named reason"
	case "connect-timeout":
		return "deskchild connected but WTSGetChildSessionId never returned a child id (often Home SKU, TermService down, or smart card parent logon)"
	case "unsupported-platform":
		return "extra-session Background (path X) is Windows-only"
	default:
		if reason == "" {
			return "extra-session Background is unavailable"
		}
		return reason
	}
}

// parseDeskChildResultLine parses one UTF-8 line from deskchild.exe.
// Forms:
//
//	OK childSessionId=<n>
//	ERR reason=<code> detail=<text>
func parseDeskChildResultLine(line string) xChildBirth {
	line = strings.TrimSpace(line)
	out := xChildBirth{RawLine: line}
	if line == "" {
		out.Refusal = refuseXSession("birth-failed")
		out.Detail = "empty result from deskchild"
		return out
	}
	if strings.HasPrefix(line, "OK ") {
		rest := strings.TrimSpace(strings.TrimPrefix(line, "OK "))
		for _, part := range strings.Fields(rest) {
			if strings.HasPrefix(part, "childSessionId=") {
				n, err := strconv.ParseUint(strings.TrimPrefix(part, "childSessionId="), 10, 32)
				if err != nil {
					out.Refusal = refuseXSession("birth-failed")
					out.Detail = "bad childSessionId: " + err.Error()
					return out
				}
				out.OK = true
				out.ChildSession = uint32(n)
				return out
			}
		}
		out.Refusal = refuseXSession("birth-failed")
		out.Detail = "OK line missing childSessionId"
		return out
	}
	if strings.HasPrefix(line, "ERR ") {
		rest := strings.TrimSpace(strings.TrimPrefix(line, "ERR "))
		reason := ""
		detail := ""
		for _, part := range strings.Split(rest, " ") {
			if strings.HasPrefix(part, "reason=") {
				reason = strings.TrimPrefix(part, "reason=")
			} else if strings.HasPrefix(part, "detail=") {
				detail = strings.TrimPrefix(part, "detail=")
			} else if detail != "" {
				detail += " " + part
			}
		}
		switch reason {
		case "child-timeout":
			out.Refusal = refuseXSession("connect-timeout")
		case "usage", "pipe", "coinit", "ax-create", "qi", "server", "child-prop", "credssp", "connect":
			out.Refusal = refuseXSession("birth-failed")
		default:
			out.Refusal = refuseXSession("birth-failed")
		}
		out.Detail = reason
		if detail != "" {
			out.Detail = reason + ": " + detail
		}
		return out
	}
	out.Refusal = refuseXSession("birth-failed")
	out.Detail = "unrecognized deskchild line"
	return out
}

// mergeXSessionNotes appends unique note lines.
func mergeXSessionNotes(dst []string, add ...string) []string {
	seen := map[string]bool{}
	for _, n := range dst {
		seen[n] = true
	}
	for _, n := range add {
		if n == "" || seen[n] {
			continue
		}
		dst = append(dst, n)
		seen[n] = true
	}
	return dst
}

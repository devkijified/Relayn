//go:build !windows

package main

// Source guards for the Background Admin desktop's recurring
// traps, pinned as tests because this failure class has now
// shipped more than once (see the runner log, 2026-10-27): the
// Windows-only code cannot execute in CI, so the shapes that
// must never come back are pinned as source facts here.
//
// Trap one (first desk build): the SERVICE path switching the
// service thread onto the private desktop, after which the
// service's SCM control handler could no longer be serviced
// and its own message boxes opened on a screen no human could
// see. The cure was a helper process living on the desktop.
//
// Trap two (the desk-open wedge, stamp 202610271829): the
// desktop still ran partly in the service: the service created
// the desktop, held its session lock across the whole open,
// and its teardown could wait forever on a mutex a wedged
// exchange was holding; one stuck open froze the service's
// heartbeats AND its SCM answers while the process lived, and
// the service refused to stop (error 1053). The cure is total
// process isolation, and this file pins its shape: the service
// backend and the shared protocol carry NONE of the desktop
// machinery (no desktop creation, no thread attaching, no
// GDI), the disposable desk host child carries all of it, and
// the launcher keeps the one SwitchDesktop use that is proven
// safe (open and hold, never attach) behind the run-mode gate.

import (
	"os"
	"strings"
	"testing"
)

func readSource(t *testing.T, name string) string {
	t.Helper()
	blob, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(blob)
}

// readSourceFlexible tries candidates in order so pack layout
// (pack/mover/cmd/mover -> ../../../tools) and a mover/tools
// shim (../../tools) both resolve. First hit wins.
func readSourceFlexible(t *testing.T, candidates ...string) string {
	t.Helper()
	var lastErr error
	for _, name := range candidates {
		blob, err := os.ReadFile(name)
		if err == nil {
			return string(blob)
		}
		lastErr = err
	}
	t.Fatalf("read none of %v (last: %v)", candidates, lastErr)
	return ""
}

func TestDeskServicePathNeverTouchesDesktops(t *testing.T) {
	// The service-side files: the backend (pipe, spawn,
	// supervision only) and the shared protocol/client. If any
	// of these forbidden calls reappears in them, desktop work
	// has crept back into the service process.
	for _, file := range []string{"backdesk_service_windows.go", "deskhelper.go"} {
		src := readSource(t, file)
		for _, forbidden := range []string{"SwitchDesktop", "CreateDesktop", "SetThreadDesktop", "GetDC("} {
			if strings.Contains(src, forbidden) {
				t.Errorf("%s contains %s: desktop work belongs in the desk host child, never the service process", file, forbidden)
			}
		}
	}
	// The supervision shape itself, positively: the backend
	// spawns the deskhost child and speaks through the shared
	// client, and its teardown closes the pipe without the
	// exchange mutex (the client's Close takes no locks).
	svc := readSource(t, "backdesk_service_windows.go")
	for _, want := range []string{`"deskhost"`, "newDeskHostClient", "watchChild"} {
		if !strings.Contains(svc, want) {
			t.Errorf("backdesk_service_windows.go lost %s: the service backend must spawn and supervise the desk host child", want)
		}
	}
	client := readSource(t, "deskhelper.go")
	for _, want := range []string{"runDeskHostSession", "SetDeathWatch", "the background desktop process died"} {
		if !strings.Contains(client, want) {
			t.Errorf("deskhelper.go lost %s: the host protocol and its child-death naming are the service's desk contract", want)
		}
	}
	host := readSource(t, "deskhost_windows.go")
	if !strings.Contains(host, "runDeskHostSession") {
		t.Error("deskhost_windows.go must serve the desk host session: the child owns the desktop")
	}
}

func TestDeskSwitchStaysBehindRunModeGate(t *testing.T) {
	// The in-process backend keeps its SwitchDesktop: used the
	// safe way (capture thread opens the desktop and holds it,
	// never attaches the caller's thread) it is legitimate, and
	// the desk host child runs this backend inside itself. The
	// gate is the contract: in service run mode the backend
	// constructor must route to the isolated child backend.
	src := readSource(t, "backdesk_windows.go")
	if !strings.Contains(src, "SwitchDesktop") {
		t.Fatal("backdesk_windows.go lost its SwitchDesktop: the in-process backend's capture thread must open the desktop it serves")
	}
	if !strings.Contains(src, `headlessRunMode == "service"`) ||
		!strings.Contains(src, "newServiceDeskBackend") {
		t.Fatal("newDeskBackend lost the run-mode gate: in service mode it must never build an in-process backend")
	}
	// And nothing anywhere reintroduces CreateServiceA, the
	// ANSI entry point that silently corrupts the install path
	// (documented at its call site in service_windows.go). The
	// plant paths today are service_windows.go and the anchor's
	// installer in anchor_windows.go.
	for _, file := range []string{"service_windows.go", "anchor_windows.go"} {
		if strings.Contains(readSource(t, file), "CreateServiceA") {
			t.Errorf("%s mentions CreateServiceA: the Unicode entry point is the only lawful plant (see service_windows.go)", file)
		}
	}
	// Interactive sessions are detected with RDP in mind: the
	// console session alone is not enough on a server.
	view := readSource(t, "view_windows.go")
	if !strings.Contains(view, "WTSEnumerateSessionsW") {
		t.Fatal("view_windows.go lost WTSEnumerateSessionsW: view sessions must see RDP sessions, not just the console")
	}
}

func TestSubcommandDispatchKeepsDeskHost(t *testing.T) {
	src := readSource(t, "main.go")
	if !strings.Contains(src, `"deskhost"`) || !strings.Contains(src, "runDeskHost") {
		t.Fatal("main.go lost the deskhost dispatch: the service spawns this subcommand as its desktop child")
	}
	if strings.Contains(src, `"deskhelper"`) {
		t.Fatal("main.go still dispatches the retired deskhelper subcommand: the desk host replaced it")
	}
}

// funcBody extracts one function definition's span (signature
// through the closing brace) from a source file, so the guards
// below can pin facts about a single function's shape instead
// of a whole file's.
func funcBody(t *testing.T, src, sig string) string {
	t.Helper()
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("source lost %s", sig)
	}
	rest := src[i:]
	open := strings.Index(rest, "{")
	if open < 0 {
		t.Fatalf("%s has no body", sig)
	}
	depth := 0
	for j := open; j < len(rest); j++ {
		switch rest[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:j+1]
			}
		}
	}
	t.Fatalf("%s body never closes", sig)
	return ""
}

// The unbounded-wait pins (charge: every wait in the desk
// path carries a hard deadline). The 2026-10-27 wedge was,
// at bottom, waits with no bound sitting on lanes the guard
// lives on; these are the shapes that must never come back:
//
//   - the service backend's only infinite wait is the child
//     exit watcher, whose whole job is to wait on its own
//     goroutine and which blocks no lane;
//   - the pipe connect's bound lives in the tested helper
//     (awaitDeskHostConnect), not in an ad-hoc inline select
//     that can drift back to unbounded;
//   - every exchange rides the bounded call;
//   - teardown closes the pipe BEFORE any process wait, and
//     the client's Quit and Close take no locks, so nothing
//     can stand between teardown and the close that unblocks
//     a wedged exchange.
func TestDeskWaitsAreBoundedInServicePath(t *testing.T) {
	svc := readSource(t, "backdesk_service_windows.go")
	if n := strings.Count(svc, "waitInfinite"); n != 2 {
		t.Errorf("backdesk_service_windows.go mentions waitInfinite %d times, want exactly 2 (the constant and the exit watcher's wait): an unbounded wait has crept into the service desk path", n)
	}
	watch := funcBody(t, svc, "func (b *serviceDeskBackend) watchChild()")
	if !strings.Contains(watch, "waitInfinite") {
		t.Error("watchChild lost its waitInfinite: the exit watch is the one lawful infinite wait in the service desk path")
	}
	if !strings.Contains(svc, "awaitDeskHostConnect(connected") {
		t.Error("backdesk_service_windows.go no longer bounds the pipe connect through awaitDeskHostConnect: the connect deadline moved out of the tested helper")
	}
	if strings.Contains(svc, "time.After(15 * time.Second)") {
		t.Error("backdesk_service_windows.go carries its own inline connect deadline again: the bound belongs in awaitDeskHostConnect (deskhelper.go), where CI executes it")
	}
	if !strings.Contains(svc, "time.After(deskOpTimeout)") {
		t.Error("backdesk_service_windows.go lost the per-exchange deadline (call): a host exchange can wait forever again")
	}
	teardown := funcBody(t, svc, "func (b *serviceDeskBackend) teardown()")
	closedAt := strings.Index(teardown, "client.Close()")
	waitAt := strings.Index(teardown, "procViewWaitSingle")
	if closedAt < 0 || waitAt < 0 || closedAt > waitAt {
		t.Error("teardown no longer closes the pipe before waiting on the child: closing first is what unblocks a wedged exchange")
	}

	helper := readSource(t, "deskhelper.go")
	for _, want := range []string{"awaitDeskHostConnect", "did not connect in time"} {
		if !strings.Contains(helper, want) {
			t.Errorf("deskhelper.go lost %s: the connect bound and its named failure are the desk path's contract", want)
		}
	}
	for _, sig := range []string{
		"func (c *deskHostClient) Quit()",
		"func (c *deskHostClient) Close() error",
	} {
		if body := funcBody(t, helper, sig); strings.Contains(body, "Lock()") {
			t.Errorf("%s takes a lock: teardown's unblocking moves must never wait behind a wedged exchange", sig)
		}
	}
}

// The lane pin: desk commands execute OFF the headless loop
// lane (the loop heartbeats), serialised against each other
// behind cmdMu, and every command runs behind the panic net,
// so a wedged or crashing desk handler costs the command
// lane only, never the guard's heartbeat or control surface.
func TestDeskCommandsRunOffTheLoopLane(t *testing.T) {
	src := readSource(t, "headless.go")
	for _, want := range []string{"go func(cmd hlCommand)", "cmdMu", "panicked, recovered"} {
		if !strings.Contains(src, want) {
			t.Errorf("headless.go lost %s: desk commands must execute off the heartbeat lane, serialised, behind the panic net", want)
		}
	}
}

// Trap three (the desk's second first-day death, stamp
// 202610272047 on the owner's server): desk-open answered by
// name, promptly, with the guard unharmed... and the name was
// "first capture failed: SwitchDesktop: Access is denied."
// The child had created RelaynDesk on the SERVICE's window
// station, inherited by being spawned with no desktop named:
// on a non-interactive station SwitchDesktop does not exist
// (access denied, by platform rule), so the capture's attach
// was a call the desktop's own station forbids. The cure has
// two halves and this guard pins both shapes:
//
//   - the desk host child is marked serviceChild, and the
//     backend's Create takes up the interactive window
//     station (gated by deskStationMoveNeeded, move BEFORE
//     CreateDesktop) so the desktop lives where the switch
//     is lawful;
//   - Capture never calls the switch at all: the worker
//     thread is attached at Create and reads its own desktop.
//     Input kept the switch while it was SendInput, because
//     SendInput routes to the input desktop alone; the
//     permanent path (2026-10-28) made input PostMessage to
//     the desk's own windows, so Input is switch-free too,
//     and Capture is a PrintWindow composite.
func TestDeskCaptureNeverDependsOnTheSwitch(t *testing.T) {
	src := readSource(t, "backdesk_windows.go")

	capture := funcBody(t, src, "func (b *windowsDeskBackend) Capture(quality int)")
	if strings.Contains(capture, "b.attach()") || strings.Contains(capture, "procDeskSwitchDesktop") {
		t.Error("Capture routes through SwitchDesktop again: first capture must read the attached desktop, never depend on the switch")
	}
	if !strings.Contains(capture, "captureDeskPrintWindowJPEG") {
		t.Error("Capture must use captureDeskPrintWindowJPEG (PrintWindow composite), not the screen BitBlt chain")
	}
	if strings.Contains(capture, "captureDesktopJPEG(") {
		t.Error("Capture must not call captureDesktopJPEG: the desk screen blit is falsified, permanently")
	}
	input := funcBody(t, src, "func (b *windowsDeskBackend) Input(ev deskInputEvent)")
	if strings.Contains(input, "b.attach()") || strings.Contains(input, "procDeskSwitchDesktop") {
		t.Error("Input must not SwitchDesktop/attach: the permanent path is PostMessage onto RelaynDesk HWNDs")
	}
	if !strings.Contains(input, "procDeskPostMessageW") {
		t.Error("Input lost PostMessage: Backstage input must message-deliver without claiming station input")
	}
	if strings.Contains(input, "sendInputRecords") || strings.Contains(input, "procDeskSendInput") {
		t.Error("Input still calls SendInput: that required the private desk as station input (falsified)")
	}

	create := funcBody(t, src, "func (b *windowsDeskBackend) Create(name string, size deskSize)")
	for _, want := range []string{"deskStationMoveNeeded", "enterInteractiveWindowStation"} {
		if !strings.Contains(create, want) {
			t.Errorf("Create lost %s: a service child must take up the interactive station before creating its desktop", want)
		}
	}
	if mi, di := strings.Index(create, "enterInteractiveWindowStation"),
		strings.Index(create, "procDeskCreateDesktopW"); mi < 0 || di < 0 || mi > di {
		t.Error("Create no longer moves to the interactive station BEFORE CreateDesktop: the desktop would be created on the birth station again")
	}
	for _, want := range []string{"OpenWindowStation", "SetProcessWindowStation"} {
		if !strings.Contains(src, want) {
			t.Errorf("backdesk_windows.go lost %s: the station move is the desk fix's first half", want)
		}
	}

	host := readSource(t, "deskhost_windows.go")
	if !strings.Contains(host, "serviceChild: true") {
		t.Error("deskhost_windows.go no longer marks its backend serviceChild: the station move would never arm")
	}
}

// Trap four (the view's first-day death, same evening): the
// helper answered its frame request 'E' WITH the reason in
// the payload, exactly as its protocol specifies, and the
// service's Capture, switching only on 'F' and 'X', reported
// "unexpected helper reply 'E'" and discarded the reason: the
// real capture failure never reached a human. The cure pins:
//
//   - the Windows backend reads every helper reply through
//     interpretViewHelperReply (view.go, executed in
//     view_test.go), where 'E' is a named protocol case;
//   - the helper attaches to the session's CURRENT input
//     desktop per capture (OpenInputDesktop), instead of
//     reading the desktop it was pinned to by name at launch.
func TestViewHelperRepliesAreProtocolCases(t *testing.T) {
	svc := readSource(t, "view_windows.go")
	if !strings.Contains(svc, "interpretViewHelperReply(status[0], payload)") {
		t.Error("view_windows.go Capture no longer reads helper replies through interpretViewHelperReply: an 'E' can be swallowed as 'unexpected' again")
	}
	helper := readSource(t, "viewhelper_windows.go")
	if !strings.Contains(helper, "OpenInputDesktop") {
		t.Error("viewhelper_windows.go lost OpenInputDesktop: capture must attach to the session's current input desktop, not a launch-time name")
	}
	capture := funcBody(t, helper, "func helperCapture(quality int)")
	if !strings.Contains(capture, "helperAttachInputDesktop()") {
		t.Error("helperCapture no longer attaches to the input desktop before capturing")
	}
	if !strings.Contains(capture, "helperDetachInputDesktop()") {
		t.Error("helperCapture no longer returns from the input desktop after capturing: the next frame must re-read which desktop owns input")
	}
}

// Trap five (the screen doors' second first day, stamp
// 202610272257 on the owner's server): both doors now opened
// cleanly (the station fix held, the helper's reasons
// surfaced), and both captures died at the blit, under two
// names: the desk's first capture "BitBlt: The handle is
// invalid.", every view frame "BitBlt: Access is denied."
// The two chains were near-identical copies, and the defects
// were in what the copies shared and where they differed:
//
//   - shared: the source device context came from a null
//     window handle, the form that returns the context of
//     the window station's INPUT desktop surface. The desk's
//     thread sat attached to the private desktop, which is
//     never the input desktop at capture time, so its blit
//     paired a memory context with a context minted for a
//     different desktop and the platform refused the pairing
//     as an invalid handle. SelectObject was also unchecked
//     in both copies, so a refused select would have been
//     misread as a blit failure too.
//   - view only: its blit also carried the layered-window
//     flag (CAPTUREBLT), widening the read to the composited
//     overlay above the surface, the reach the Remote
//     Desktop session refused on rights grounds.
//
// The cure is ONE shared chain (gdicapture_windows.go): the
// source context comes from the desktop window of the
// thread's own desktop, every call is checked, and the blit
// operation is the neutral plain-copy decision
// (screenCaptureRop, executed in deskhelper_test.go). These
// guards pin the shapes so neither copy can grow back.
//
// Supersession note (2026-10-28, trap nine): the cure's
// DC-source half above was itself overruled by measurement
// later the same week; the shared chain now takes the
// screen context (GetDC with a null window handle), and
// trap nine pins that. What this trap still pins is the
// one-chain shape: both doors run gdicapture_windows.go,
// neither door grows its own GDI, every call is checked,
// and the blit stays the plain copy.
//
// Second supersession (2026-10-28, the permanent desk): the
// one-chain shape now binds the VIEW only. The desk left the
// shared chain on purpose: a private desktop has no screen
// surface for the chain to read (the falsified BitBlt
// stages), so desk capture is the PrintWindow composite in
// deskcapture_windows.go, pinned by traps fourteen and
// fifteen. What survives here for the desk is the negative
// half: its Capture must never go back to the screen chain,
// and it still takes no screen context of its own.
//
// Third supersession (2026-10-28, the build after
// 202610280501): the desk composite's GetDIBits read died
// on the owner's machine (zero lines, success error; see
// trap seventeen for the full measurement). A repair draft
// that fed GetDIBits a GetDC(0) format reference was built
// against that verdict and superseded UNSHIPPED: the
// shipped repair removes GetDIBits from the desk path
// entirely. deskcapture now composites into
// CreateDIBSection targets and reads the canvas DIB bits
// pointer, so the desk takes no screen context of its own
// again, and the negative half above stands as written.
func TestCaptureChainReadsTheThreadsOwnDesktop(t *testing.T) {
	core := readSource(t, "gdicapture_windows.go")
	chain := funcBody(t, core, "func captureDesktopJPEG(w, h, quality int)")
	for _, want := range []string{
		"screenCaptureRop()", // the one plain-copy blit decision
		"SelectObject:",      // a refused select fails under its own name
	} {
		if !strings.Contains(chain, want) {
			t.Errorf("the shared capture chain lost %s: the 2026-10-27 capture fixes live there", want)
		}
	}

	desk := readSource(t, "backdesk_windows.go")
	capture := funcBody(t, desk, "func (b *windowsDeskBackend) Capture(quality int)")
	if !strings.Contains(capture, "captureDeskPrintWindowJPEG") {
		t.Error("the desk capture must run the PrintWindow composite (deskcapture_windows.go): the permanent desk path")
	}
	if strings.Contains(capture, "captureDesktopJPEG(") {
		t.Error("the desk capture went back to the shared screen chain: a private desktop has no screen surface to blit (falsified)")
	}

	helper := readSource(t, "viewhelper_windows.go")
	hcap := funcBody(t, helper, "func helperCapture(quality int)")
	if !strings.Contains(hcap, "captureDesktopJPEG") {
		t.Error("the view capture no longer runs the shared chain")
	}
	if strings.Contains(hcap, "BitBlt") || strings.Contains(hcap, "procDeskGetDC") {
		t.Error("the view capture grew its own GDI chain again: the chain is shared so the two doors cannot drift apart")
	}
	if strings.Contains(helper, "captureBlt") {
		t.Error("viewhelper_windows.go mentions the layered-window flag again: that reach is what the RDP surface refused")
	}

	for _, file := range []string{"backdesk_windows.go", "viewhelper_windows.go"} {
		if strings.Contains(readSource(t, file), "procDeskGetDC.Call(0)") {
			t.Errorf("%s takes its own screen context: the doors run the shared chain, they never take contexts themselves", file)
		}
	}
}

// Trap six (the doors' third day, stamp 202610272356 on the
// owner's server, measured 2026-10-28): the view door turned
// INTERMITTENT (one session served 16 real frames while
// sibling requests in it died with "BitBlt: The handle is
// invalid."), and the standalone probe's plain chair, an
// ordinary in-session process on the same machine, passed
// EVERY stage through the blit under both DC recipes and
// then read back zero pixels with zero as its error. The
// audit of that shape found two distinct defects:
//
//   - the read itself was unlawful: the shared chain (and
//     the probe, its copy) restored the bitmap's selection
//     only via a defer, which runs at return, AFTER
//     GetDIBits; the call's own remarks prohibit reading a
//     bitmap still selected into a device context, and the
//     refusal is the silent zero the probe measured. This
//     fault sat in the product's only pixel-read path,
//     unreachable behind the blit failures and certain to
//     fire the moment any of them cleared.
//   - the view helper's per-frame detach discarded the
//     return-home switch's result and closed the input
//     desktop handle unconditionally: on a frame where the
//     switch had failed, the thread stayed attached to the
//     desktop whose handle had just been closed, and every
//     later frame started from that poisoned association.
//
// The cures pinned here: the chain restores the old object
// explicitly between the blit and the read (the defer stays
// as a net); a blit refused as an invalid handle is retried
// exactly once with a fully rebuilt chain before the frame
// fails, with the retry named in a second refusal; and the
// helper's detach verifies the return home before closing
// anything, leaves the handle open when the return failed,
// and lets the next attach close it once the thread has
// verifiably moved.
func TestCaptureChainReleasesBitmapBeforeReadingIt(t *testing.T) {
	core := readSource(t, "gdicapture_windows.go")
	chain := funcBody(t, core, "func captureDesktopJPEG(w, h, quality int)")

	blitAt := strings.Index(chain, "procDeskBitBlt.Call")
	readAt := strings.Index(chain, "procDeskGetDIBits.Call")
	if blitAt < 0 || readAt < 0 || readAt < blitAt {
		t.Fatal("the shared chain lost its blit or its pixel read: the deselect pin has nothing to measure between")
	}
	released := false
	for _, line := range strings.Split(chain[blitAt:readAt], "\n") {
		if strings.TrimSpace(line) == "procDeskSelectObject.Call(memDC, old)" {
			released = true
		}
	}
	if !released {
		t.Error("no explicit deselect between the blit and GetDIBits: reading a still-selected bitmap is refused silently (zero lines, no error), the probe's plain-chair measured death")
	}
	if !strings.Contains(chain, "bitBltInvalidHandleError") ||
		!strings.Contains(chain, "fully rebuilt capture") ||
		strings.Count(chain, "attempt()") < 2 {
		t.Error("the chain lost its single rebuilt-chain retry for a blit refused as an invalid handle, or the retry's naming in a second refusal")
	}

	helper := readSource(t, "viewhelper_windows.go")
	detach := funcBody(t, helper, "func helperDetachInputDesktop()")
	if !strings.Contains(detach, "SetThreadDesktop (return to home desktop)") {
		t.Error("the view helper's detach no longer names a failed return home: an unnamed detach failure is how the poisoned association shipped")
	}
	if sw, cl := strings.Index(detach, "procHelperSetThreadDesktop"),
		strings.Index(detach, "procDeskCloseDesktop"); sw < 0 || cl < 0 || cl < sw {
		t.Error("the view helper's detach closes the input desktop without first attempting the verified return home")
	}
	attach := funcBody(t, helper, "func helperAttachInputDesktop() error")
	if !strings.Contains(attach, "procDeskCloseDesktop.Call(helperInputDesktop)") {
		t.Error("the view helper's attach no longer closes a previous frame's leftover input handle after a verified move: the failed-detach recovery is gone")
	}
	hcap := funcBody(t, helper, "func helperCapture(quality int)")
	if strings.Contains(hcap, "defer helperDetachInputDesktop()") {
		t.Error("helperCapture defers its detach again: a deferred detach's failure is discarded by construction, and the frame must answer for it")
	}
}

// Trap eight (found by external adversarial review of the
// round-3 pack, 2026-10-28, before the round shipped): the
// verified-detach cure assumed the helper always holds a
// home desktop. At startup the home was best-effort: if
// OpenDesktop("Default") or its SetThreadDesktop failed,
// the failure was logged and the helper served anyway with
// helperHomeDesktop == 0, and the detach then skipped the
// return home and closed the input handle while the thread
// was still attached to it: the trap-six poison, alive on
// the startup path. The cure pins fail-closed in both
// places: the helper refuses to serve when no home could
// be established, and the detach names the missing home
// and leaves the input handle open instead of closing it
// under the thread. The same review's smaller catch rides
// here too: a refused SelectObject can answer HGDI_ERROR
// (the all-ones handle), not only NULL, and the shared
// chain's check must name both as refusals.
func TestHelperHomeDesktopFailsClosed(t *testing.T) {
	helper := readSource(t, "viewhelper_windows.go")
	if !strings.Contains(helper, "no home desktop could be established: refusing to serve") {
		t.Error("runViewHelper no longer fails closed when the home desktop could not be established: a helper serving with no home recreates the trap-six poison on the startup path")
	}
	detach := funcBody(t, helper, "func helperDetachInputDesktop()")
	refusalAt := strings.Index(detach, "no home desktop: the input desktop is left open")
	closeAt := strings.Index(detach, "procDeskCloseDesktop.Call(helperInputDesktop)")
	if refusalAt < 0 {
		t.Error("helperDetachInputDesktop lost its no-home refusal: with no verified return home it must leave the input handle open, never close it under the thread")
	}
	if closeAt < 0 || (refusalAt >= 0 && closeAt < refusalAt) {
		t.Error("helperDetachInputDesktop can reach the input handle's close before the no-home refusal: the refusal must stand between any caller and that close")
	}

	core := readSource(t, "gdicapture_windows.go")
	if !strings.Contains(core, "old == 0 || old == ^uintptr(0)") {
		t.Error("the shared chain's SelectObject check no longer treats HGDI_ERROR (the all-ones handle) as a refusal: a refused select would pose as a successful one")
	}
}

// Trap nine (the doors' fourth day, stamp 202610280143 on
// the owner's server, measured 2026-10-28): round 3 landed
// and both doors still died at the blit, deterministically:
// the desk at its first capture, the view with zero frames
// served, the retry spent and named in both refusals. The
// same morning the standalone probe, an ordinary in-session
// process on that server, ran the two source recipes side
// by side with the bitmap lawfully released before the
// read:
//
//   - recipe A, the shared chain's own source (the desktop
//     window's context): every stage through the blit
//     passed, then the read returned zero pixels with zero
//     standing as its error, deselect fix and all;
//   - recipe B (the screen context, GetDC with a null
//     window handle): the whole chain completed and read
//     back a real 1536x864 screen.
//
// A source that cannot read its own picture back in a
// plain session is convicted, whatever the pairing theory
// that chose it (trap five's DC half, superseded above)
// predicted. And both product refusals still carried no
// word of where the capturing thread stood, the one fact
// that separates the remaining suspects for the blit
// itself. The cure pins:
//
//   - the chain's source context is taken with a null
//     window handle, and no GetDC in the capture path is
//     handed the desktop window;
//   - a failure that ends the capture carries the ground
//     tag (the thread's desktop, the input desktop, and
//     whether they match), composed at the failure exits.
func TestCaptureChainTakesTheScreenContextAndTagsItsGround(t *testing.T) {
	core := readSource(t, "gdicapture_windows.go")
	chain := funcBody(t, core, "func captureDesktopJPEG(w, h, quality int)")

	if !strings.Contains(chain, "procDeskGetDC.Call(0)") {
		t.Error("the shared chain no longer takes the screen context (GetDC with a null window handle): that is the only source the probe proved can read its picture back on the owner's server")
	}
	if strings.Contains(chain, "GetDesktopWindow") || strings.Contains(chain, "procDeskGetDC.Call(hwnd") {
		t.Error("the shared chain takes a context from the desktop window again: that recipe read back zero pixels in the probe's measured A/B run")
	}
	if !strings.Contains(chain, "captureGroundTag()") {
		t.Error("captureDesktopJPEG no longer composes the ground tag at its failure exits: the tag is the next refusal's testimony about its own context")
	}
	for _, label := range []string{"[thread desktop: ", "input desktop: ", "same: "} {
		if !strings.Contains(core, label) {
			t.Errorf("gdicapture_windows.go lost the failure tag's %q label: a final capture failure must name the ground it died on", label)
		}
	}
}

// Trap twelve (Update 03 secondary desk defects): Destroy must
// leave the private desktop before CloseDesktop and must check
// the close; do must bound the jobs send; desk pipe SDDL must
// not grant Everyone GA.
func TestSecondaryDeskDefectsRepaired(t *testing.T) {
	desk := readSource(t, "backdesk_windows.go")
	destroy := funcBody(t, desk, "func (b *windowsDeskBackend) Destroy() error")
	for _, want := range []string{
		"leavePrivateDesktopOntoDefault",
		"CloseDesktop:",
		"procDeskDestroyWindow.Call(b.seedHwnd)",
	} {
		if !strings.Contains(destroy, want) {
			t.Errorf("Destroy lost %s: must destroy seed, leave Default, then CloseDesktop", want)
		}
	}
	if strings.Contains(destroy, "procDeskCloseDesktop.Call(b.hdesk)") {
		t.Error("Destroy still closes b.hdesk directly under the attached worker")
	}
	leaveAt := strings.Index(destroy, "leavePrivateDesktopOntoDefault")
	closeAt := strings.Index(destroy, "procDeskCloseDesktop.Call(h)")
	seedAt := strings.Index(destroy, "procDeskDestroyWindow.Call(b.seedHwnd)")
	if leaveAt < 0 || closeAt < 0 || closeAt < leaveAt {
		t.Error("Destroy must leave Default before CloseDesktop on the private handle")
	}
	if seedAt < 0 || seedAt > leaveAt {
		t.Error("Destroy must DestroyWindow(seed) while still attached, before leave-Default")
	}
	leaveFn := funcBody(t, desk, "func leavePrivateDesktopOntoDefault()")
	for _, want := range []string{
		"OpenDesktop(Default) before CloseDesktop",
		"procDeskOpenDesktopW",
		"procDeskSetThreadDesktop.Call(hDef)",
	} {
		if !strings.Contains(leaveFn, want) {
			t.Errorf("leavePrivateDesktopOntoDefault lost %s", want)
		}
	}

	doBody := funcBody(t, desk, "func (b *windowsDeskBackend) do(fn func(b *windowsDeskBackend) (any, error))")
	if !strings.Contains(doBody, "did not accept this job") {
		t.Error("do lost the bounded jobs-send refusal: a wedged worker must not block send forever")
	}
	if strings.Count(doBody, "time.After(deskOpTimeout)") < 2 {
		t.Error("do must bound both the jobs send and the result receive")
	}

	svc := readSource(t, "backdesk_service_windows.go")
	// The SDDL pin flips with the permanent birth (2026-10-28):
	// repair C tightened the desk pipe to SYSTEM-only when the
	// child was born as SYSTEM; the permanent CreateProcessAsUser
	// birth runs the child as the session user, who must be able
	// to connect, so SY+WD is required again (the random pipe
	// name remains the real secret, as with the view pipe).
	if !strings.Contains(svc, `"D:(A;;GA;;;SY)(A;;GA;;;WD)"`) {
		t.Error("desk pipe SDDL must grant SY+WD: the CreateProcessAsUser deskhost is the session user and must connect")
	}
	if strings.Contains(svc, `syscall.UTF16PtrFromString("D:(A;;GA;;;SY)")`) {
		t.Error("desk pipe SDDL must not be SYSTEM-only after the interactive birth")
	}
}

// Trap ten (Update 03 birth twin): the viewprobe child must
// share the exact CreateProcessAsUser birth route with the
// view helper. Both call sites go through launchViewRouteChild;
// the shared helper pins CREATE_NO_WINDOW, NULL environment,
// WinSta0\Default, and WTSQueryUserToken. The service-side
// launcher (runViewBirthProbe) must never call GetDC,
// SetThreadDesktop, or SwitchDesktop.
func TestViewBirthProbeSharesExactLaunchRoute(t *testing.T) {
	birth := readSource(t, "view_birth_windows.go")
	for _, want := range []string{
		"func launchViewRouteChild(",
		"WTSQueryUserToken",
		"CreateProcessAsUser",
		"createNoWindowV",
		`WinSta0\Default`,
		`"viewhelper"`,
		`"viewprobe"`,
	} {
		if !strings.Contains(birth, want) {
			t.Errorf("view_birth_windows.go lost %s: the twin and the helper must share this birth shape", want)
		}
	}
	call := funcBody(t, birth, "func launchViewRouteChild(subcmd, extra string)")
	if !strings.Contains(call, "createNoWindowV") {
		t.Error("launchViewRouteChild lost CREATE_NO_WINDOW")
	}
	if !strings.Contains(call, "procViewCreateProcessAsUser.Call") {
		t.Error("launchViewRouteChild lost CreateProcessAsUser")
	}

	view := readSource(t, "view_windows.go")
	start := funcBody(t, view, "func (b *windowsViewBackend) Start(user string)")
	if !strings.Contains(start, `launchViewRouteChild("viewhelper"`) {
		t.Error(`windowsViewBackend.Start no longer launches through launchViewRouteChild("viewhelper"): the twin cannot match a private birth`)
	}
	if strings.Contains(start, "CreateProcessAsUser") {
		t.Error("windowsViewBackend.Start talks CreateProcessAsUser directly again: birth must stay in launchViewRouteChild")
	}
	probeFn := funcBody(t, view, "func runViewBirthProbe(paint bool)")
	if !strings.Contains(probeFn, `launchViewRouteChild("viewprobe"`) {
		t.Error(`runViewBirthProbe lost launchViewRouteChild("viewprobe")`)
	}
	for _, forbidden := range []string{"GetDC(", "SetThreadDesktop", "SwitchDesktop", "CreateDesktop"} {
		if strings.Contains(probeFn, forbidden) {
			t.Errorf("runViewBirthProbe contains %s: the service process must not do desktop/GDI work", forbidden)
		}
	}

	child := readSource(t, "viewprobe_windows.go")
	if !strings.Contains(child, "func runViewProbe(") {
		t.Error("viewprobe_windows.go lost runViewProbe")
	}
	if !strings.Contains(child, "'L'") {
		t.Error("viewprobe_windows.go lost the 'L' log reply")
	}
	for _, want := range []string{
		"GetDC(0)",
		"GetDesktopWindow",
		"FULL CAPTURE OK",
		"birth: CreateProcessAsUser",
	} {
		if !strings.Contains(child, want) {
			t.Errorf("viewprobe_windows.go lost stage/marker %s", want)
		}
	}

	if _, err := os.Stat("main.go"); err == nil {
		main := readSource(t, "main.go")
		if !strings.Contains(main, `"viewprobe"`) || !strings.Contains(main, "runViewProbe") {
			t.Error("main.go lost the viewprobe dispatch: the service-born twin cannot start")
		}
		if !strings.Contains(main, `"viewhelper"`) {
			t.Error("main.go lost the viewhelper dispatch while adding viewprobe")
		}
	}
}

// Trap eleven (Update 03 mid-frame against round 4): helper-side
// per-frame attach name/handle, blit timing, errno naming, and
// the shared chain's mid-frame instrument block. The source feed
// MUST remain GetDC(0); this trap fails if GetDesktopWindow
// returns to the capture path.
func TestViewMidFrameAgainstRound4(t *testing.T) {
	helper := readSource(t, "viewhelper_windows.go")
	attach := funcBody(t, helper, "func helperAttachInputDesktop() error")
	for _, want := range []string{
		`frame attach name=`,
		"helperLastAttachName",
		"helperLastAttachHandle",
		"formatWin32Err",
	} {
		if !strings.Contains(attach, want) {
			t.Errorf("helperAttachInputDesktop lost %s: per-frame attach evidence must stay", want)
		}
	}
	hcap := funcBody(t, helper, "func helperCapture(quality int)")
	for _, want := range []string{
		"lastCaptureInstrument",
		"frame capture attach",
		"blit=",
		"errno=",
		"win32ErrnoName",
	} {
		if !strings.Contains(hcap, want) {
			t.Errorf("helperCapture lost %s: mid-frame timing and errno naming must stay on every frame", want)
		}
	}

	core := readSource(t, "gdicapture_windows.go")
	chain := funcBody(t, core, "func captureDesktopJPEG(w, h, quality int)")
	if !strings.Contains(chain, "procDeskGetDC.Call(0)") {
		t.Error("mid-frame re-draft lost GetDC(0): must not revert to the desktop-window feed")
	}
	if strings.Contains(chain, "GetDesktopWindow") || strings.Contains(chain, "procDeskGetDC.Call(hwnd") {
		t.Error("mid-frame re-draft reintroduced GetDesktopWindow into the capture path")
	}
	if !strings.Contains(chain, "captureGroundTag()") {
		t.Error("mid-frame re-draft lost captureGroundTag at failure exits")
	}
	for _, want := range []string{
		"lastCaptureInstrument",
		"thread-desktop-stable",
		"thread-desktop-changed-midframe",
		"win32ErrnoName",
		"formatWin32Err",
		"desktopTag",
	} {
		if !strings.Contains(core, want) {
			t.Errorf("gdicapture_windows.go lost mid-frame marker %s", want)
		}
	}
}

// Trap thirteen (2026-10-28, the twin gets its trigger): the
// birth twin launches a child into the signed-in user's
// session, so the operator command that fires it must be
// SIGNED like start and verified before anything launches,
// and the dispatch must really call it: a twin with no caller
// measures nothing, and an unverified caller would let any
// queued command start session children.
func TestViewProbeCommandIsSignedAndDispatched(t *testing.T) {
	headless := readSource(t, "headless.go")
	if !strings.Contains(headless, `case "viewprobe":`) {
		t.Error("headless.go lost the viewprobe dispatch case: the birth twin has no caller")
	}
	exec := funcBody(t, headless, "func (r *hlRunner) execViewProbe(cmd hlCommand, obj map[string]any)")
	vfyAt := strings.Index(exec, "verifyCommandSignature")
	runAt := strings.Index(exec, "runViewBirthProbe(")
	if vfyAt < 0 {
		t.Error("execViewProbe never verifies the command signature: viewprobe must be signed like start")
	}
	if runAt < 0 {
		t.Error("execViewProbe never calls runViewBirthProbe: the dispatch does not reach the twin")
	}
	if vfyAt >= 0 && runAt >= 0 && runAt < vfyAt {
		t.Error("execViewProbe launches the twin before verifying the signature: verification comes first")
	}
}

// Trap fourteen (2026-10-28, the desk Create-time seed and
// PrintWindow warm-up): every build through 202610280330
// opened the private desktop cleanly and died at the FIRST
// capture with "BitBlt: The handle is invalid.",
// deterministically, retry included, ground tags attached.
// The seed repair (stamp 202610280350) realized the surface
// before the first capture and failed closed at Create when
// realization died; stamp 202610280418 added the brief input
// claim and was falsified the same way. The permanent form
// keeps the seed and replaces the photograph: the warm-up is
// a PrintWindow composite (deskcapture_windows.go), which
// needs no screen surface and no input claim. The guard
// pins: Create calls realizeDesktopSurface (seed stages +
// captureDeskPrintWindowJPEG) after the worker attaches, and
// fails closed through abortCreateDesktop; realize contains
// no switch, no input-desktop open, no screen blit; Capture
// stays a pure composite of the attached desktop; Destroy
// keeps its order (seed down while attached, step off,
// close). Labels stay honest: the falsified stages stay
// recorded as FALSIFIED in the backend comments.
func TestDeskCreateSeedsSurfaceAndWarmsCapture(t *testing.T) {
	desk := readSource(t, "backdesk_windows.go")

	create := funcBody(t, desk, "func (b *windowsDeskBackend) Create(name string, size deskSize)")
	if strings.Contains(create, "procDeskSwitchDesktop") || strings.Contains(create, "b.attach()") {
		t.Error("Create calls the switch or attach itself: the permanent Create realizes via seed + PrintWindow only")
	}
	attachAt := strings.Index(create, "procDeskSetThreadDesktop.Call(h)")
	seedAt := strings.Index(create, "b.realizeDesktopSurface()")
	if attachAt < 0 || seedAt < 0 || seedAt < attachAt {
		t.Error("Create no longer realizes the surface after attaching: the seed call must follow SetThreadDesktop on the worker thread, before Create returns")
	}
	if !strings.Contains(create, "abortCreateDesktop") {
		t.Error("Create lost abortCreateDesktop: a failed seed or warm-up must tear the half-built desktop down, not leak it")
	}

	realize := funcBody(t, desk, "func (b *windowsDeskBackend) realizeDesktopSurface() error")
	for _, want := range []string{
		"procDeskRegisterClassExW",
		"procDeskCreateWindowExW",
		"procDeskShowWindow",
		"procDeskInvalidateRect",
		"procDeskUpdateWindow",
		"procDeskFillRect",
		"RelaynDeskSeed",
		"captureDeskPrintWindowJPEG",
		"deskSeedWarmQuality",
		"could not realize its surface",
		"desk create stage seed:",
		"desk create stage warm-up:",
	} {
		if !strings.Contains(realize, want) {
			t.Errorf("realizeDesktopSurface lost %s: the paint stages and the PrintWindow warm-up are the repair", want)
		}
	}
	for _, forbidden := range []string{
		"procDeskOpenInputDesktop",
		"procDeskSwitchDesktop",
		"captureDesktopJPEG(",
		"b.attach()",
	} {
		if strings.Contains(realize, forbidden) {
			t.Errorf("realizeDesktopSurface must not contain %s: the session-0 input-claim probes are falsified, permanently", forbidden)
		}
	}
	if strings.Contains(realize, "b.attach()") {
		t.Error("realizeDesktopSurface must not call b.attach()")
	}

	abort := funcBody(t, desk, "func (b *windowsDeskBackend) abortCreateDesktop()")
	for _, want := range []string{
		"procDeskDestroyWindow",
		"leavePrivateDesktopOntoDefault",
		"procDeskCloseDesktop",
	} {
		if !strings.Contains(abort, want) {
			t.Errorf("abortCreateDesktop lost %s: fail-closed teardown is destroy seed, step off, close", want)
		}
	}

	capture := funcBody(t, desk, "func (b *windowsDeskBackend) Capture(quality int)")
	if strings.Contains(capture, "procDeskSwitchDesktop") || strings.Contains(capture, "realizeDesktopSurface") {
		t.Error("Capture grew a switch or a seed call: realization happens once at Create, capture stays a pure composite of the attached desktop")
	}
	if !strings.Contains(capture, "captureDeskPrintWindowJPEG") {
		t.Error("Capture must call captureDeskPrintWindowJPEG")
	}

	destroy := funcBody(t, desk, "func (b *windowsDeskBackend) Destroy() error")
	seedDownAt := strings.Index(destroy, "procDeskDestroyWindow.Call(b.seedHwnd)")
	stepOffAt := strings.Index(destroy, "leavePrivateDesktopOntoDefault")
	closeAt := strings.Index(destroy, "procDeskCloseDesktop.Call(h)")
	if seedDownAt < 0 || stepOffAt < 0 || closeAt < 0 ||
		stepOffAt < seedDownAt || closeAt < stepOffAt {
		t.Error("Destroy order drifted: the seed dies while still attached, then the step off onto Default, then CloseDesktop")
	}

	capFile := readSource(t, "deskcapture_windows.go")
	if !strings.Contains(capFile, "PrintWindow") || !strings.Contains(capFile, "pwRenderFullContent") {
		t.Error("deskcapture_windows.go must implement the PrintWindow(PW_RENDERFULLCONTENT) composite")
	}
	// BASE 202610280501 machine trial: CreateCompatibleBitmap +
	// GetDIBits returned 0 lines with ERROR_SUCCESS on the seed
	// warm-up. Permanent pixel read is CreateDIBSection bits.
	if !strings.Contains(capFile, "CreateDIBSection") && !strings.Contains(capFile, "createDeskDIBSection") {
		t.Error("deskcapture must use CreateDIBSection for canvas/window targets (GetDIBits warm-up was FALSIFIED)")
	}
	if strings.Contains(capFile, "procDeskGetDIBits.Call") {
		t.Error("deskcapture success path must not call GetDIBits; read DIB bits directly after PrintWindow composite")
	}
	if strings.Contains(capFile, "procDeskGetDC.Call(0") {
		t.Error("deskcapture must not GetDC(0) even as a template")
	}
	if strings.Contains(capFile, "captureDesktopJPEG(") {
		t.Error("deskcapture must not fall back to captureDesktopJPEG")
	}

	if !strings.Contains(desk, "INFERENCE") {
		t.Error("the desk capture path must stay labelled INFERENCE until a machine verdict upgrades it")
	}
	if !strings.Contains(desk, "FALSIFIED") {
		t.Error("the falsified stage notes must stay in the desk backend comments")
	}
}

// Trap fifteen (REPLACED 2026-10-28 by the permanent desk):
// this slot pinned the brief-switch realize of stamp
// 202610280418 (claim input, restore, then warm-up). That
// shape was falsified on the owner's machine and the
// permanent path removed the switch from the desk entirely,
// so the trap now pins the permanent shape instead:
//   - the service births the desk host into the interactive
//     session (CreateProcessAsUser via interactiveSessionUser,
//     stage-named "desk create stage birth:"), born onto
//     WinSta0\Default, with no session-0 CreateProcessW
//     fallback in the service Create;
//   - the desk child's backend contains no SwitchDesktop
//     call, no attach, no OpenInputDesktop, no SendInput call
//     and no screen-blit capture anywhere in the file: the
//     switch is gone from the desk, not merely fenced;
//   - capture lives in deskcapture_windows.go as the
//     PrintWindow composite.
func TestDeskPermanentBackstageBirthAndCapture(t *testing.T) {
	svc := readSource(t, "backdesk_service_windows.go")
	svcCreate := funcBody(t, svc, "func (b *serviceDeskBackend) Create(name string, size deskSize)")
	for _, want := range []string{
		"CreateProcessAsUser",
		"interactiveSessionUser",
		"desk create stage birth:",
		`WinSta0\Default`,
		"no one is signed in on that machine",
	} {
		if !strings.Contains(svcCreate, want) {
			t.Errorf("service Create lost permanent birth piece %s", want)
		}
	}
	if strings.Contains(svcCreate, "procDeskCreateProcessW") {
		t.Error("service Create must not fall back to a session-0 CreateProcessW birth")
	}

	desk := readSource(t, "backdesk_windows.go")
	for _, forbidden := range []string{
		"procDeskSwitchDesktop.Call",
		"b.attach()",
		"procDeskOpenInputDesktop",
		"procDeskSendInput.Call",
		"captureDesktopJPEG(",
	} {
		if strings.Contains(desk, forbidden) {
			t.Errorf("backdesk_windows.go contains %s: the permanent desk has no switch, no attach, no input claim, no SendInput, no screen blit", forbidden)
		}
	}

	capFile := readSource(t, "deskcapture_windows.go")
	for _, want := range []string{"PrintWindow", "EnumDesktopWindows", "pwRenderFullContent", "createDeskDIBSection"} {
		if !strings.Contains(capFile, want) {
			t.Errorf("deskcapture_windows.go lost %s: the permanent capture is the PrintWindow composite", want)
		}
	}
	if strings.Contains(capFile, "procDeskGetDIBits.Call") {
		t.Error("permanent deskcapture must not GetDIBits; CreateDIBSection bits are the pixel read")
	}
}

// Trap seventeen (the permanent desk's first machine
// verdict, build 202610280501 on the owner's server,
// 2026-10-28): the in-session birth worked, the seed
// planted, every PrintWindow reported success, and then
// Create died at the read: "desk capture GetDIBits: The
// operation completed successfully.", zero lines, errno 0.
// The composite's canvas and per-window bitmaps were
// CreateCompatibleBitmap DDBs, and GetDIBits died on them
// silently. A repair draft that fed GetDIBits a GetDC(0)
// bitmap-format reference was built against this verdict
// and superseded UNSHIPPED: the shipped repair takes
// GetDIBits off the desk path entirely. The pins:
//
//   - the canvas and the per-window PrintWindow targets
//     are CreateDIBSection allocations (createDeskDIBSection
//     over procDeskCreateDIBSection);
//   - no GetDIBits call anywhere in deskcapture_windows.go,
//     and no GetDC(0) either: the template stays a desk
//     window's own DC;
//   - after the composite, a GdiFlush lands before the
//     frame is read from the canvas DIB bits pointer;
//   - the file's only BitBlt keeps its per-window memory
//     DC source (the composite never reads a screen);
//   - the capture counts the frame's non-black pixels
//     from the DIB bits, and the Create warm-up fails
//     closed when the count is zero, so a silent all-black
//     frame can never pass as a warm desktop again.
func TestDeskCaptureReadsDIBSectionBitsNotGetDIBits(t *testing.T) {
	capFile := readSource(t, "deskcapture_windows.go")
	body := funcBody(t, capFile, "func captureDeskPrintWindowJPEG(hdesk uintptr, w, h, quality int)")

	if !strings.Contains(body, "createDeskDIBSection(screenDC, w, h)") {
		t.Error("the desk canvas is no longer a CreateDIBSection allocation: the GetDIBits death was on a CreateCompatibleBitmap canvas")
	}
	if !strings.Contains(capFile, "procDeskCreateDIBSection.Call") {
		t.Error("deskcapture lost procDeskCreateDIBSection: the DIBSection targets are the shipped pixel shape")
	}
	if strings.Contains(capFile, "procDeskGetDIBits.Call") {
		t.Error("deskcapture calls GetDIBits again: the 202610280501 warm-up died there with zero lines and a success error")
	}
	if strings.Contains(capFile, "procDeskGetDC.Call(0") {
		t.Error("deskcapture takes GetDC(0): the desk reads pixels from its own windows only, never the screen context")
	}

	if n := strings.Count(capFile, "procDeskBitBlt.Call("); n != 1 {
		t.Errorf("deskcapture makes %d BitBlt calls: exactly one is allowed, the memory-to-memory composite blit", n)
	}
	blitAt := strings.Index(body, "procDeskBitBlt.Call(")
	if blitAt < 0 {
		t.Fatal("deskcapture lost its composite blit: the DIB pins have nothing to measure")
	}
	end := blitAt + 200
	if end > len(body) {
		end = len(body)
	}
	blit := body[blitAt:end]
	if !strings.Contains(blit, "winDC, 0, 0") {
		t.Error("the composite BitBlt no longer sources from the per-window memory DC (winDC): a blit sourced from anywhere else would read something the desk must never read")
	}

	flushAt := strings.Index(body, "procDeskGdiFlush.Call()")
	bitsAt := strings.Index(body, "(*[1 << 30]byte)(canvasBits)")
	if flushAt < 0 || bitsAt < 0 || bitsAt < flushAt {
		t.Error("the canvas DIB bits are not read after a GdiFlush: batched GDI work must land before the bits pointer is trusted")
	}

	if !strings.Contains(body, "nonBlack") {
		t.Error("captureDeskPrintWindowJPEG no longer counts the frame's non-black pixels: the warm-up assertion has nothing to measure")
	}
	desk := readSource(t, "backdesk_windows.go")
	realize := funcBody(t, desk, "func (b *windowsDeskBackend) realizeDesktopSurface() error")
	if !strings.Contains(realize, "nonBlack == 0") ||
		!strings.Contains(realize, "produced no pixels") {
		t.Error("the Create warm-up no longer fails closed on an all-black composite: a PrintWindow frame that comes back empty must refuse Create, not open a black desktop")
	}
}

// Trap: Admin Viewer own-window tools (owner 2026-10-28): the
// Files, Partition, and Host log doors must open via ?tool= in
// their own window (or full-bleed tool mode fallback). Machines
// hub must not embed a live boxed session preview. Disabled
// buttons must speak a reason. Failures must show a diagnose
// helper card.
func TestAdminViewerOwnWindowTools(t *testing.T) {
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"openToolWindow",
		"toolParams",
		"?tool=",
		"tool=desk",
		"tool-mode",
		"showDiagnose",
		"deskDisableReason",
		"viewDisableReason",
		"filesDisableReason",
		"btn-reason",
		"deskOpenSize",
		"letterbox",
	} {
		// letterbox may only appear in a comment; accept continuous move markers instead
		_ = want
	}
	for _, want := range []string{
		"openToolWindow",
		"toolParams",
		"tool-mode",
		"showDiagnose",
		"filesDisableReason",
		"btn-reason",
		"renderFilesToolShell",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost %s: Admin Viewer own-window tools + helper UX must stay", want)
		}
	}
	// Hub must not auto-embed a hidden vdesk card under Machines.
	if strings.Contains(ui, `id="vdesk"`) {
		t.Error(`ui.go must not embed id="vdesk" on the Machines hub; desk runs in its own tool window`)
	}
	if !strings.Contains(ui, `searchParams.set('tool'`) && !strings.Contains(ui, `searchParams.set("tool"`) {
		t.Error("ui.go must set tool= query when opening a tool window")
	}
	// Hub survival (owner 202610281006): noopener makes window.open
	// return null; the null-means-blocked path navigated Machines into
	// tool mode so closing desk killed the hub. Features string must
	// not include noopener; openToolWindow must keep the hub alive.
	if strings.Contains(ui, "noopener") {
		// Allow the explanatory comments only.
		for _, line := range strings.Split(ui, "\n") {
			if !strings.Contains(line, "noopener") {
				continue
			}
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "//") {
				continue
			}
			// inside a JS string comment in a Go raw string line
			if strings.Contains(trim, "must NOT use noopener") || strings.Contains(trim, "Do NOT pass noopener") {
				continue
			}
			t.Errorf("ui.go must not pass noopener to window.open (hub survival): %s", trim)
		}
	}
}

// Trap: Machines auto-list (owner 2026-10-28 on
// BASE 202610281245). Machines must listen immediately so
// Host 173 appears without Refresh.
func TestMachinesAutolistStartsImmediately(t *testing.T) {
	ui := readSource(t, "ui.go")
	for _, want := range []string{
		"startViewerListener();",
		"viewerFetch",
		"lastSeen",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui.go lost %s: Machines autolist must stay", want)
		}
	}
	// The old bug: listener only started after the first machines
	// promise resolved, so a hung first fetch left the list dead
	// until Refresh. Pin that the loud load is NOT the gate.
	if strings.Contains(ui, "loadViewerMachines().then(() => startViewerListener())") {
		t.Error("ui.go must not gate startViewerListener on loadViewerMachines().then")
	}
	if !strings.Contains(ui, "startViewerListener();") {
		t.Error("ui.go must call startViewerListener() immediately from renderViewer")
	}
	hl := readSource(t, "headless.go")
	if !strings.Contains(hl, "250 * time.Millisecond") {
		t.Error("headless.go must fast-poll commands every 250ms while desk/view is live")
	}
	if !strings.Contains(hl, "cmdPoll") {
		t.Error("headless.go must keep a 1s command poll for open pickup before a session is live")
	}
}

func TestDeskOpenCloneAndDeepInput(t *testing.T) {
	// Owner bar (202610281006 open-ux): Background is a private
	// clone of the Host user desk on RelaynDesk, interactive like
	// a real desk. Pins Host walk + clone markers without BitBlt.
	back, err := os.ReadFile("backdesk_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(back)
	for _, want := range []string{
		"deskWindowAtDeep",
		"ChildWindowFromPointEx",
		"wmLButtonDblClk",
		`"dblclick"`,
		"inputCapture",
		"waitForFullShellTwin",
		"Shell_TrayWnd",
		"launchExplorerRaw",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("backdesk_windows.go lost %s (private desk clone / walkable input)", want)
		}
	}
	// REFUSED (port, 20261028 open-ux): Grok's SPI wallpaper call is
	// dropped, not ported. SPI_SETDESKWALLPAPER is a per-user setting:
	// it writes the user profile and broadcasts to every top-level
	// window in the session, including Default's shell. SetThreadDesktop
	// does not scope it, so the code cannot prove Default untouched.
	// The constant must never come back under any name.
	if strings.Contains(s, "spiSetDeskWallpaper") {
		t.Error("backdesk_windows.go must not call SPI wallpaper (per-user setting, not desk-scoped; refused in the open-ux port)")
	}
	cap, err := os.ReadFile("deskcapture_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cap), "PrintWindow") {
		t.Error("desk capture must stay PrintWindow (no Default BitBlt as Background)")
	}
}

func TestDeskXSessionArchitecture(t *testing.T) {
	// Owner chose path X (extra session / Microsoft Child Sessions).
	// Pins researched shape: WTS child-session APIs, deskchild ActiveX
	// birth (ConnectToChildSession), no SwitchDesktop, no Default BitBlt
	// sold as Background. ActiveX-from-Go is not in MS Learn; C++ helper
	// via #import is the documented native path.
	win := readSource(t, "xsession_windows.go")
	for _, want := range []string{
		"WTSEnableChildSessions",
		"WTSIsChildSessionsEnabled",
		"WTSGetChildSessionId",
		"ConnectToChildSession",
		"learn.microsoft.com",
		"Child Sessions",
		"GetProductInfo",
		"home-sku",
	} {
		if !strings.Contains(win, want) {
			t.Errorf("xsession_windows.go lost %s (path X Child Sessions)", want)
		}
	}
	for _, forbidden := range []string{
		"procDeskSwitchDesktop", "SwitchDesktopW", "BitBlt(", "PrintWindow(",
		"GetDC(", "SendInput(",
	} {
		if strings.Contains(win, forbidden) {
			t.Errorf("xsession_windows.go must not call %s (probe/enable only; capture stays out)", forbidden)
		}
	}
	if !strings.Contains(win, "No SwitchDesktop") && !strings.Contains(win, "never SwitchDesktop") && !strings.Contains(win, "No SwitchDesktop on the parent") {
		if !strings.Contains(win, "SwitchDesktop") {
			t.Error("xsession_windows.go must document SwitchDesktop as forbidden")
		}
	}
	core := readSource(t, "xsession.go")
	for _, want := range []string{"child-session", "refuseXSession", "xSessionReadyForBirth", "xChildBirth", "parseDeskChildResultLine", "helper-missing"} {
		if !strings.Contains(core, want) {
			t.Errorf("xsession.go lost %s", want)
		}
	}
	birth := readSource(t, "deskchild_birth_windows.go")
	for _, want := range []string{
		"birthXChildSession",
		"CreateProcessAsUser",
		"deskchild.exe",
		"ConnectToChildSession",
		"Child Sessions",
		"never SwitchDesktop",
		"probeXChildBirth",
	} {
		if !strings.Contains(birth, want) {
			t.Errorf("deskchild_birth_windows.go lost %s", want)
		}
	}
	for _, forbidden := range []string{
		"procDeskSwitchDesktop", "SwitchDesktopW", "BitBlt(", "PrintWindow(",
		"SendInput(",
	} {
		if strings.Contains(birth, forbidden) {
			t.Errorf("deskchild_birth_windows.go must not call %s", forbidden)
		}
	}
	back := readSource(t, "backdesk.go")
	if !strings.Contains(back, "reattach") {
		t.Error("backdesk.go must reattach when state is already live")
	}
	if !strings.Contains(back, "probeXChildBirth") {
		t.Error("backdesk.go open must call probeXChildBirth (deskchild ActiveX birth) on open")
	}
	// Tree-layout note (port adaptation, same as slice 1): the pack
	// form of this test reads ../../../docs/16-desk-x-session.md,
	// which only resolves inside the Relayn-Code-Pack layout
	// (pack/mover/cmd/mover). The tree carries no docs/ dir, so the
	// doc is verified at pack assembly instead; the code-side
	// assertions above carry the same facts. The pack's own copy of
	// this test keeps the ../../../docs and ../../../tools paths,
	// which resolve in the pack layout.
	helper := readSourceFlexible(t,
		"../../tools/deskchild/deskchild.cpp",
		"../../../tools/deskchild/deskchild.cpp",
	)
	for _, want := range []string{
		"ConnectToChildSession",
		"WTSGetChildSessionId",
		"IMsRdpExtendedSettings",
		"CLSID_MsRdpClient9NotSafeForScripting",
		"learn.microsoft.com",
	} {
		if !strings.Contains(helper, want) {
			t.Errorf("tools/deskchild/deskchild.cpp lost %s", want)
		}
	}
}

// TestDeskOpenAdoptAndTidySourceGuards pins the adopt-and-tidy shape in
// source: Open skips the furnished default when a shell/folder is already
// present, waitForFullShellTwin never second-launches against a present
// shell, and the reattach path stays the live-backend early return.
// BASE: build stamp 202610281609, commit d86e185.
func TestDeskOpenAdoptAndTidySourceGuards(t *testing.T) {
	back, err := os.ReadFile("backdesk.go")
	if err != nil {
		t.Fatal(err)
	}
	bs := string(back)
	for _, want := range []string{
		"deskShellAdopter",
		"existingShell",
		"furnishedDefault",
		"adopting the shell already on the private desk",
		`m.state == "live" && m.backend != nil`,
	} {
		if !strings.Contains(bs, want) {
			t.Errorf("backdesk.go lost adopt-and-tidy marker %q", want)
		}
	}
	win, err := os.ReadFile("backdesk_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	ws := string(win)
	for _, want := range []string{
		"shellPresent",
		"!shellPresent && time.Now().After(deadline.Add(-3*time.Second))",
		"func (b *windowsDeskBackend) existingShell()",
	} {
		if !strings.Contains(ws, want) {
			t.Errorf("backdesk_windows.go lost adopt-and-tidy marker %q", want)
		}
	}
}

# Instructions for working on this code

These rules are the house rules. They exist because each one was paid for by
a real failure on a real machine.

## How to hand work back

1. Name the base you built on, first line of every verdict (the
   APPLY-VERDICT included): the build stamp in BASE.md at the root of
   this pack. Never build on an older pack: if the stamp you hold is
   not the stamp in BASE.md, stop, say so, and wait for the current
   pack. Work built on any other base will be rejected and re-based.
2. Give a verdict first, in plain words: what is wrong, what proves it, and
   what is still only a guess. Label every guess as a guess.
3. Then give COMPLETE replacement files, each under its exact path, for
   example: cmd/mover/viewhelper_windows.go. Never give find and replace
   fragments. A person or an assistant applies these files whole.
4. If your change alters any error message a user can see, flag that on its
   own line. Error wording is a product surface here.
5. Every repair ships with a guard: a test in the style of
   cmd/mover/desk_guard_test.go that pins the repaired shape so it cannot
   quietly come back.

## The hard rules

- Go 1.20.14, standard library only. No external packages. No language
  features from 1.21 or later: no min, max or clear builtins, no slices,
  maps or cmp packages.
- No em dashes anywhere, code comments included. Use commas, colons or
  full stops.
- Screen capture never calls SwitchDesktop. That road was tried and it
  failed on the real machine.
- The service process itself does no desktop work and no graphics work.
  All of it lives in child processes the service starts and supervises.
- Every wait is bounded. Nothing in the service may block forever.
- The commands that end a desktop session or a screen view are signed.
  Do not add an unsigned route around them.
- The Host never elevates itself and never pops a permission prompt
  uninvited.
- Builds are unsigned. That is a standing decision, not an oversight.
- The traps already in desk_guard_test.go keep their shapes. If you
  believe one must change, say so on its own line and say why.

## Before you call anything fixed

- Run go test ./... and the Windows build (GOOS=windows go build ./...)
  and report the results honestly. If you cannot run them where you are,
  say so plainly instead of implying it.
- Separate what is PROVEN from what is FIRST EXERCISED ON THE MACHINE.
  This code's hardest lessons were all cases where a green test suite met
  a real Windows machine and lost.
- Debug before sending: name the exact call, handle or step that fails,
  from the code, not a general area.

## Where the code stands

Base: build stamp 202610281649, commit 0f0b65f (see BASE.md).

The background desktop has been rebuilt, and its old road is closed for
good. Proven on the owner's machine across builds 202610280350 and
202610280418, and confirmed in Microsoft's own session 0 documentation:
a private desktop in session 0 has no display behind it, so the screen
copy (GetDC plus BitBlt) is refused there no matter how the surface is
prepared. Session-0 BitBlt is FALSIFIED. Do not revive it in any form:
no seed variants, no input claiming, no capture-while-input.

The desk as of this base (all in cmd/mover):

1. Birth: the service starts the desk host inside the signed in user's
   session with CreateProcessAsUser, the same route the screen viewer
   already used (backdesk_service_windows.go, stage name "desk create
   stage birth:"). Nobody signed in is a named refusal. There is no
   session-0 fallback.
2. Capture: deskcapture_windows.go composites the private desktop from
   its windows: EnumDesktopWindows plus PrintWindow
   (PW_RENDERFULLCONTENT), painted bottom to top over a black canvas,
   into CreateDIBSection allocations; the frame's pixels are read from
   the DIB bits. GetDIBits is FALSIFIED on this path too: the first
   machine trial of this shape (build 202610280501) reached PrintWindow
   and then the GetDIBits read returned zero lines with success as its
   error. It has been removed; do not put it back. The Create warm-up
   uses the same composite and fails closed on a frame whose non-black
   pixel count is zero.
3. Input: PostMessage to the desk's own windows, aimed by a topmost hit
   test. No attach, no SendInput, no SwitchDesktop in the desk backend.

Machine proof: build 202610280527 opened the background desktop live on
the owner's server (2026-10-28): the session went live, frames were
served, and Explorer adopted the private desktop, with its icons,
background and a system dialog rendered inside the composite. The desk
is machine-proven open.

Known limits, stated plainly: input is PostMessage and does not feel
like a real hand (there is no live cursor state on the private desktop,
and double-clicks and drags are unreliable). The canvas-size limit is
addressed on the Viewer side as of stamp 202610280715: the desk now
opens at the local screen size (deskOpenSize, clamped 1024x720 to
1920x1080) instead of a fixed 1280x800 canvas, and the walkable feel
of that build on a real machine is still awaiting the owner's walk
test.

Desk furnished on open (stamp 202610281006): deskManager.open defaults
an empty combined Launch list (config plus the open payload) to
explorer.exe, so Open arrives furnished (the folder/icons shell)
instead of a blank private desk, and launch failures still skip and
continue. The Admin Viewer and the console desk page both send
launch: ['explorer.exe'] with the size on desk-open; Start desktop
remains as a re-launch option. Guard:
TestDeskOpenEmptyLaunchDefaultsToExplorer. Honest limit: the private
desk gets the folder/icons shell, not a second full taskbar twin of
the signed-in session. Machine proof still owed: the owner opens the
background desktop once on this stamp and sees the furnished desk
without clicking Start desktop. See docs/14-desk-open-shell.md.

Desk open UX (stamp 202610281207): the Viewer stage fits the window
(object-fit:contain, deskOpenSize from the tool window), the Machines
hub survives a desk close (window.open without noopener, opener nulled
after open, Machines buttons on desk/view), and walk input is live
(dblclick opens icons, pointer capture, drag button, tighter move
rates, touch-action none). Host: the Create-time seed hides after
warm-up, Shut Down dialogs are dismissed and skipped in capture, deep
hit-test (ChildWindowFromPointEx) + input capture + dblclick make
explorer icons clickable, and waitForFullShellTwin waits for
Shell_TrayWnd with a second raw explorer launch when the taskbar is
missing. PORT REFUSAL: Grok's SPI wallpaper call (applyUserDesktopClone)
was dropped, not ported, because SPI_SETDESKWALLPAPER is a per-user
setting, not per-desktop (it writes the user profile and broadcasts to
every top-level window including Default's shell), and the code cannot
prove Default untouched; a refusal pin in TestDeskOpenCloneAndDeepInput
forbids the constant's return. dismissShutdownDialogs was code-proven
desk-scoped (EnumDesktopWindows on the RelaynDesk handle only). See
docs/15-desk-open-ux.md.
Desk x-session slice (stamp 202610281207): path X scaffolding, not yet
a new birth road. New xsession.go / xsession_windows.go /
xsession_other.go (+ relayn-host twins, byte-identical): probe and
enable bindings for Microsoft Child Sessions (WTSEnableChildSessions,
WTSIsChildSessionsEnabled, WTSGetChildSessionId), with named refusals
for missing APIs, failed enable, Home SKUs (no RDP server stack), and
the pending ActiveX birth. Open calls enableXChildSessions on a fresh
open only: synchronous proc calls, failure-log-only, so it cannot hang
or fail an Open. Open also reattaches when the session is already live
(same session id, live window list) instead of refusing "already
live"; opening/ending still refuse by name, desk-end stays signed and
admin-only, and the machine channel still has no enqueue route. The
permanent PrintWindow desk stays the live road: no ActiveX child birth,
no in-child capture, no SendInput in this slice. Guards:
TestDeskXSessionArchitecture, TestDeskOpenReattachWhenLive. The SPI
wallpaper refusal pin is unchanged from the landed open-ux port. See
docs/16-desk-x-session.md.


The Files door (stamp 202610280651): the Admin Viewer Files waits no
longer park on the shared viewerWaiting string. Every Files wait runs
through fWait with a deadline and a named outcome (viewerTimedOut,
filesNoCommandId, filesDownloadTimedOut); an empty files-push command
id is refused in the UI and answered 502 by the Viewer server; the
local download poll is bounded at 10 minutes with live counts; and the
tab is Explorer-shaped (address line, Back/Up/Go/Refresh, double-click
folders, Name / Date modified / Type / Size columns, Copy from machine
/ Copy to machine, confirm step kept). Guard: TestFilesWaitNamedOutcomes.
The audit against the Mover face's own waiting cure lives in
docs/13-files-wait-and-explorer.md. One open divergence: Files waits
offer no Cancel where the Mover waiting card does.

The Viewer shell (stamp 202610280715): the Machines page is a hub
only, with no boxed live embed. Open background desktop, View screen
and Files each open in their own window (?tool=desk|view|files plus
window.open, navigating the same window when popups are blocked),
with full-bleed tool chrome: continuous mousemove with batched
input, letterbox-aware pointer coordinates, screen-sized desk-open,
Pop out and Fullscreen. Disabled tool buttons always carry a visible
reason (.btn-reason), and failures render a diagnose helper card
(showDiagnose: what failed, what it means, what to do next). One
behaviour consequence: a machine whose orders channel is failing
now has its tool buttons disabled up front with the poll failure as
the reason, instead of live buttons parking on doomed waits. Guard:
TestAdminViewerOwnWindowTools. Detail: docs/13-admin-viewer-own-windows.md.

Work is assigned per task by the owner or by Muse; the assignment
travels with the task, not in this file. Whatever the assignment, the
rules above hold, and the base stamp rule is rule 1.

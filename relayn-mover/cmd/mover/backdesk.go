package main

// Background Admin mode: the headless service hosts a PRIVATE
// desktop that the account's admin can open, watch and drive from
// the Viewer app or the cloud console, while the person at the
// machine sees nothing of it.
//
// The owner's spec, verbatim intent: the admin works in the
// background on a supported machine, fully invisible to the person
// at it, nothing on their taskbar, the person cannot alter or end
// it, and ONLY the admin can end the admin session.
//
// How the architecture delivers each clause:
//
//   - Invisible / no taskbar: on Windows the desktop is created by
//     the service (session 0, its own window station) with
//     CreateDesktop. It is not the interactive desktop of any
//     session, no window on it ever renders on a user's screen,
//     and no taskbar anywhere lists its windows (taskbars belong
//     to interactive desktops). The local surface of the service
//     offers NO way to see, reach or end it: no local endpoint, no
//     tray, no window. The only eyes are the authenticated cloud
//     channel.
//   - Cannot be altered or ended locally: the service runs as
//     SYSTEM and its install pins a restrictive service DACL (see
//     service_windows.go): standard users get query rights only,
//     no stop. A session ends ONLY via a desk-end command that is
//     (a) issued on an operator channel (the console key routes or
//     the account's Viewer app routes; the machine-facing API has
//     no command-enqueue route at all) and (b) SIGNED with the
//     machine secret by the server, exactly like "start", and
//     verified by the engine before it acts. An unsigned or badly
//     signed desk-end is refused and logged. The one exception is
//     the configured idle TTL: a session silent past it ends on
//     its own so a forgotten session cannot live forever, and the
//     record says so (endedBy "idle").
//   - Lifecycle: closed -> opening -> live -> ending -> closed.
//     The desktop exists only while a session is live; ending
//     closes the launched programs gracefully, then destroys the
//     desktop.
//
// Transport (v1): frames ride the existing headless command
// channel as request/response. The admin's viewer queues a
// desk-frame command; the machine answers with one JPEG (base64
// in the result). The achieved rate is therefore bounded by the
// command poll cycle (the loop polls at most once a second while
// a session is live) plus the capture floor in config: expect
// roughly one frame per second, NOT video. Input (desk-input)
// and program launches (desk-launch) ride the same channel.
//
// The desktop itself sits behind deskBackend so the full
// protocol, lifecycle and auth run in CI against a synthetic
// backend (backdesk_fake.go, every non-Windows build): generated
// frames with a moving element and a launchable window model.
// On Windows there are two real backends, gated by run mode:
// the service path (backdesk_service_windows.go), where the
// service only spawns and supervises a disposable child (the
// desk host, deskhost_windows.go) that owns the desktop end
// to end over the pipe protocol in deskhelper.go, so no
// desktop work ever runs in the service's own process; and
// the foreground path (backdesk_windows.go), where one
// attached thread does the same work in-process (the desk
// host child runs that same in-process backend inside
// itself). What they cannot do is stated where they live:
// GDI capture misses hardware-accelerated surfaces (they read
// as blank), and nothing here is proven until it runs on a
// real Windows machine.

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"strings"
	"sync"
	"time"

	"relayn-mover/internal/config"
)

// ---------- wire shapes ----------

// deskSize is a desktop resolution in pixels.
type deskSize struct {
	W int `json:"width"`
	H int `json:"height"`
}

// deskWindowInfo is one window living on the private desktop.
type deskWindowInfo struct {
	ID      string `json:"id"`
	Program string `json:"program"`
	Title   string `json:"title"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	W       int    `json:"width"`
	H       int    `json:"height"`
	Focused bool   `json:"focused"`
	// Text is the synthetic backend's window content (what was
	// typed into it). The Windows backend leaves it empty: a real
	// window's content is in the frame, not in a text model.
	Text string `json:"text,omitempty"`
}

// deskInputEvent is one input event aimed at the private desktop.
// Kind: move | down | up | dblclick | wheel | keydown | keyup | text.
type deskInputEvent struct {
	Kind   string `json:"kind"`
	X      int    `json:"x,omitempty"`
	Y      int    `json:"y,omitempty"`
	Button string `json:"button,omitempty"` // left | middle | right
	Delta  int    `json:"delta,omitempty"`  // wheel notches (120 per notch)
	Key    string `json:"key,omitempty"`    // key name: Enter, Escape, a, F5, ...
	Text   string `json:"text,omitempty"`   // for Kind == "text"
}

// deskFrame is one captured frame, pre-encoding.
type deskFrame struct {
	Seq     uint64
	W, H    int
	JPEG    []byte
	Windows []deskWindowInfo
}

// deskSessionInfo is the session record shape shared by command
// results, the heartbeat and the server's session ledger.
type deskSessionInfo struct {
	SessionID    string `json:"sessionId"`
	State        string `json:"state"` // live | ended
	OpenedAt     string `json:"openedAt,omitempty"`
	EndedAt      string `json:"endedAt,omitempty"`
	EndedBy      string `json:"endedBy,omitempty"` // admin | idle
	FramesServed int    `json:"framesServed"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
}

// ---------- the backend interface ----------

// deskBackend is one private desktop on the host. Implementations:
// fakeBackend (tests/CI), windowsDeskBackend (the real machine).
type deskBackend interface {
	// Create makes the desktop at the given size.
	Create(name string, size deskSize) error
	// Destroy closes every window on it and removes the desktop.
	Destroy() error
	// Capture returns the desktop's current surface as a JPEG.
	Capture(quality int) (deskFrame, error)
	// Launch starts a program on the desktop.
	Launch(program string, args []string) (deskWindowInfo, error)
	// Input injects one event, in call order.
	Input(ev deskInputEvent) error
	// Windows lists the desktop's windows, topmost last.
	Windows() []deskWindowInfo
	// CloseApps asks every launched program to close gracefully.
	CloseApps() error
}

// deskShellAdopter is the optional capability a backend implements when it
// can report a shell or folder windows already present on the persistent
// private desk. Open uses it for the adopt-and-tidy fix: the furnished
// default explorer.exe launch fires only when existingShell reports that
// no shell and no folder window is already up there, so Open adopts an
// existing shell instead of furnishing a second one.
type deskShellAdopter interface {
	// existingShell reports whether a shell (taskbar/Progman) is already
	// up on the desk, and how many folder windows are already open.
	existingShell() (shell bool, folders int)
}

// isExplorerProgram reports whether a launch target names the Windows
// shell, explorer or explorer.exe, by base name. Shared by the desk
// backends (the synthetic one and the Windows one) so the adopt-and-tidy
// decision reads the same on every build.
func isExplorerProgram(program string) bool {
	base := strings.ToLower(program)
	if i := strings.LastIndexAny(base, `\/`); i >= 0 {
		base = base[i+1:]
	}
	return base == "explorer.exe" || base == "explorer"
}

// newDeskBackend is defined per platform: the synthetic backend
// off Windows, the real CreateDesktop backend on Windows. It
// takes the desk config like newViewBackend takes the view
// config, because the synthetic backend reads its simulation
// knobs from it.

// platformDeskCapable reports whether this platform can host a
// private desktop at all (defined per platform).
//
// deskCapable is the engine's capability answer: the config flag
// is on AND the platform can host.
func deskCapable(cfg config.Config) bool {
	return cfg.Desk.Enabled && platformDeskCapable()
}

// deskStationMoveNeeded reports whether a desk backend must
// take up the interactive window station (WinSta0) before it
// creates its desktop. Only the desk host child (serviceChild)
// ever moves, and only when it was born somewhere else.
//
// The platform rule behind it (live find, 2026-10-27): the
// SCM starts the headless service on its own non-interactive
// window station, and the desk host child the service spawns
// is born on that same station. A desktop created there can
// be created and attached to, but SwitchDesktop, which makes
// a desktop the station's INPUT desktop (what SendInput
// routes to), exists only on the interactive window station;
// on any other station it is refused with access denied, so
// the child could create RelaynDesk and then never drive it,
// and its first capture died on exactly that call. The child
// therefore takes up its session's interactive station first
// (session 0's WinSta0: an interactive station no user ever
// sees, because session 0 is isolated from every console and
// RDP session), and creates the desktop there. The foreground
// backend never moves: a process in a person's session is
// already on that session's interactive station.
func deskStationMoveNeeded(serviceChild bool, station string) bool {
	return serviceChild && station != "WinSta0"
}

// ---------- frame scaling ----------

// scaleFrameJPEG decodes a backend frame, scales it down so its
// longest edge fits maxDim (never up), and re-encodes it as JPEG
// at the given quality. Backends may hand back an already-encoded
// frame at the right size (the synthetic one does); the manager
// passes those through untouched when they fit.
func scaleFrameJPEG(raw []byte, maxDim, quality int) ([]byte, int, int, error) {
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("frame is not a JPEG: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if maxDim <= 0 || (w <= maxDim && h <= maxDim) {
		return raw, w, h, nil
	}
	scale := float64(maxDim) / float64(deskMax(w, h))
	nw, nh := int(float64(w)*scale), int(float64(h)*scale)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	out := image.NewRGBA(image.Rect(0, 0, nw, nh))
	// Nearest-neighbour: frames are evidence for the admin's eyes,
	// not artwork; the smaller byte size is what matters here.
	for y := 0; y < nh; y++ {
		sy := b.Min.Y + y*h/nh
		for x := 0; x < nw; x++ {
			sx := b.Min.X + x*w/nw
			out.Set(x, y, img.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), nw, nh, nil
}

// ---------- the session manager ----------

// deskManager owns the one private-desktop session a machine can
// host at a time, and its lifecycle state machine:
//
//	closed --open--> opening --(desktop up)--> live
//	live   --end(admin|idle)--> ending --(apps closed, desktop
//	destroyed)--> closed
//
// A failed open falls back to closed. All methods are safe for
// concurrent use; the runner serialises commands anyway.
type deskManager struct {
	cfg config.Desk

	// backendFactory makes the backend open() drives. It is
	// newDeskBackend in production; tests substitute it to put
	// a wedged or dying backend behind the manager.
	backendFactory func(config.Desk) deskBackend

	mu           sync.Mutex
	state        string // closed | opening | live | ending
	backend      deskBackend
	info         deskSessionInfo
	size         deskSize
	lastActivity time.Time
	lastCapture  time.Time
	endedReport  *deskSessionInfo // an auto-end waiting to be reported once

	// The last served frame, re-served when requests arrive inside
	// the capture floor (see frame()).
	cachedJPEG []byte
	cachedW    int
	cachedH    int
	cachedSeq  uint64
}

func newDeskManager(cfg config.Desk) *deskManager {
	return &deskManager{cfg: cfg, state: "closed", backendFactory: newDeskBackend}
}

// Live reports whether a session is currently live.
func (m *deskManager) Live() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state == "live"
}

// open creates the desktop and launches the session's programs:
// the config launch list first, then anything the open command
// itself names. When that combined list is empty, explorer.exe
// (the platform default shell) is launched so Open arrives
// furnished. Launch failures are logged and skipped; a create
// or first-capture failure tears the half-open desktop down and
// leaves the manager closed.
//
// The manager lock is held ONLY to reserve the opening state
// and, at the end, to publish the live session: the backend
// work between (create, launches, the probe capture) runs
// WITHOUT it. The first version held the lock across the whole
// open, and the heartbeat's snapshot() needs the same lock, so
// one slow or stuck open starved the heartbeat exactly when
// the machine most needed to look alive, and coupled the desk
// lane to the control lane (the 2026-10-27 wedge: the service
// lived, its heartbeats and its SCM answers died together).
// frame() was split for this reason earlier; open now follows
// the same law. While the state is "opening", snapshot and
// the idle tick answer promptly (no live session yet), frame
// and input refuse by name, and a second open is refused.
func (m *deskManager) open(size deskSize, launch []string) (deskSessionInfo, []deskWindowInfo, error) {
	if size.W <= 0 {
		size.W = m.cfg.Width
	}
	if size.H <= 0 {
		size.H = m.cfg.Height
	}
	m.mu.Lock()
	// Reattach: owner closed the Viewer tool without desk-end, then
	// Open again and hit "already live". A live backend is still the
	// session; return it instead of refusing. opening/ending still
	// refuse by name. Path X keeps the same rule once a child session
	// is live behind this manager.
	if m.state == "live" && m.backend != nil {
		info := m.info
		be := m.backend
		m.lastActivity = time.Now()
		m.mu.Unlock()
		windows := be.Windows()
		log.Printf("desk: session %s reattach (%dx%d, %d window(s))", info.SessionID, info.Width, info.Height, len(windows))
		return info, windows, nil
	}
	if m.state != "closed" {
		state := m.state
		m.mu.Unlock()
		return deskSessionInfo{}, nil, fmt.Errorf("a background desktop session is already %s on this machine", state)
	}
	m.state = "opening"
	m.mu.Unlock()
	// Path X (Microsoft Child Sessions): enable + deskchild ActiveX
	// ConnectToChildSession birth into the parent session. Never
	// SwitchDesktop. Never BitBlt parent Default. Capture for Open
	// still uses the permanent CreateDesktop path in this stamp until
	// in-child capture is machine PROVEN; the child id is logged so
	// the next slice can attach deskhost inside it.
	// PORT DEVIATION (named): the pack calls probeXChildBirth inline,
	// which can wait up to ~130s on a slow birth (70s pipe bound +
	// 60s helper child-id poll) before the desk appears. This slice's
	// birth result is log-only, so the probe runs detached: Open never
	// waits on birth, and the result still lands in host.log. A born
	// child outlives desk-end by design in this slice (stopXChildBirth
	// exists for the next slice's End wiring).
	go func() {
		if p, b, err := probeXChildBirth(); err != nil {
			log.Printf("desk: x-session birth: %v (%s) (%s)", err, describeXSessionProbe(p), describeXChildBirth(b))
		} else {
			log.Printf("desk: x-session child born: %s | %s", describeXSessionProbe(p), describeXChildBirth(b))
		}
	}()
	fail := func(err error) (deskSessionInfo, []deskWindowInfo, error) {
		m.mu.Lock()
		m.state = "closed"
		m.mu.Unlock()
		return deskSessionInfo{}, nil, err
	}
	be := m.backendFactory(m.cfg)
	if err := be.Create(m.cfg.DesktopName, size); err != nil {
		return fail(fmt.Errorf("create background desktop: %w", err))
	}
	programs := append([]string{}, m.cfg.Launch...)
	programs = append(programs, launch...)
	// Empty Launch (config + open payload) means the platform default
	// shell — explorer.exe on Windows — so Open arrives furnished
	// (icons/folder shell), not a blank private desk. Honor the
	// config.Desk.Launch comment; keep continue-on-launch-failure.
	named := make([]string, 0, len(programs))
	for _, prog := range programs {
		if prog != "" {
			named = append(named, prog)
		}
	}
	furnishedDefault := false
	if len(named) == 0 {
		named = []string{"explorer.exe"}
		furnishedDefault = true
	}
	// Adopt-and-tidy: the private desk persists between sessions, so a
	// shell (taskbar/Progman) and its folder windows can already be
	// present when Open arrives. The furnished default fires ONLY when no
	// Explorer/shell exists there: if a shell or any folder window is
	// already up, Open adopts it and adds none. This gates only the
	// furnished default; operator-named Launch programs always run, and
	// the reattach path above is unchanged.
	if furnishedDefault {
		if ad, ok := be.(deskShellAdopter); ok {
			if shell, folders := ad.existingShell(); shell || folders > 0 {
				log.Printf("desk: adopting the shell already on the private desk (shell=%v, folder window(s)=%d); furnished launch skipped", shell, folders)
				named = named[:0]
			}
		}
	}
	for _, prog := range named {
		if _, err := be.Launch(prog, nil); err != nil {
			log.Printf("desk: session launch of %q failed (continuing without it): %v", prog, err)
		}
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		_ = be.Destroy()
		return fail(err)
	}
	// Prove the desktop can serve a frame before the session is
	// reported live. A desktop that was created but cannot be
	// captured is not a session: the admin must get the specific
	// reason in the open result, not a viewer that waits for the
	// machine to answer forever. The probe frame is discarded;
	// the manager's counters count frames served to viewers,
	// and frame() captures fresh.
	if _, err := be.Capture(m.cfg.JPEGQuality); err != nil {
		_ = be.Destroy()
		return fail(fmt.Errorf(
			"the background desktop could not start on this machine: first capture failed: %w", err))
	}
	windows := be.Windows()
	info := deskSessionInfo{
		SessionID: "desk-" + hex.EncodeToString(idBytes[:]),
		State:     "live",
		OpenedAt:  time.Now().UTC().Format(time.RFC3339),
		Width:     size.W,
		Height:    size.H,
	}
	m.mu.Lock()
	m.backend = be
	m.size = size
	m.info = info
	m.state = "live"
	m.lastActivity = time.Now()
	m.lastCapture = time.Time{}
	m.mu.Unlock()
	log.Printf("desk: session %s open (%dx%d, %d program(s) launched)", info.SessionID, size.W, size.H, len(windows))
	return info, windows, nil
}

// frame captures one frame, honouring the capture floor: requests
// arriving faster than the floor are answered with the previous
// frame's bytes re-served (the sequence does not advance), so a
// viewer polling hard cannot spin the host's CPU.
func (m *deskManager) frame() (map[string]any, error) {
	m.mu.Lock()
	if m.state != "live" || m.backend == nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("no live background desktop session on this machine")
	}
	now := time.Now()
	if floor := time.Duration(m.cfg.FrameFloorMs) * time.Millisecond; floor > 0 &&
		!m.lastCapture.IsZero() && now.Sub(m.lastCapture) < floor && m.cachedJPEG != nil {
		// Even this cheap path fetches the window list WITHOUT
		// the manager lock: a backend call is a backend call,
		// and none of them may sit between the heartbeat and
		// its snapshot (see the capture below).
		be := m.backend
		jpegB, w, h, seq := m.cachedJPEG, m.cachedW, m.cachedH, m.cachedSeq
		m.mu.Unlock()
		windows := be.Windows()
		m.mu.Lock()
		res := m.frameResult(jpegB, w, h, seq, windows)
		m.mu.Unlock()
		return res, nil
	}
	be := m.backend
	quality := m.cfg.JPEGQuality
	maxDim := m.cfg.MaxDimension
	m.mu.Unlock()
	// The capture runs WITHOUT the manager lock: it is the one
	// backend call that can take real time (a GDI grab, bounded
	// by the Windows backend's op timeout), and while it runs
	// the manager must stay answerable, above all to the
	// heartbeat's snapshot and the idle tick, which share this
	// mutex. Holding the lock across the capture let one slow
	// frame stall the machine's whole control surface.
	fr, err := be.Capture(quality)
	if err != nil {
		return nil, fmt.Errorf("capture background desktop: %w", err)
	}
	enc, w, h, err := scaleFrameJPEG(fr.JPEG, maxDim, quality)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "live" || m.backend != be {
		// The session ended (or was replaced) while the
		// capture was in flight: this frame belongs to a
		// desktop that no longer exists.
		return nil, fmt.Errorf("no live background desktop session on this machine")
	}
	m.lastCapture = now
	m.lastActivity = time.Now()
	m.info.FramesServed++
	m.cachedJPEG, m.cachedW, m.cachedH, m.cachedSeq = enc, w, h, fr.Seq
	return m.frameResult(enc, w, h, fr.Seq, fr.Windows), nil
}

func (m *deskManager) frameResult(jpegBytes []byte, w, h int, seq uint64, windows []deskWindowInfo) map[string]any {
	if windows == nil {
		windows = []deskWindowInfo{}
	}
	return map[string]any{
		"sessionId":    m.info.SessionID,
		"state":        "live",
		"seq":          seq,
		"width":        w,
		"height":       h,
		"format":       "jpeg",
		"data":         base64.StdEncoding.EncodeToString(jpegBytes),
		"framesServed": m.info.FramesServed,
		"windows":      windows,
	}
}

// input applies events to the desktop strictly in order.
// The events are applied WITHOUT the manager lock, like the
// capture in frame(): each backend call is bounded by the
// backend itself, and while one runs the heartbeat's
// snapshot and the idle tick must stay answerable. The first
// version applied input under the lock, which let one slow
// event stall the machine's whole control surface behind it.
func (m *deskManager) input(events []deskInputEvent) (int, []deskWindowInfo, error) {
	m.mu.Lock()
	if m.state != "live" || m.backend == nil {
		m.mu.Unlock()
		return 0, nil, fmt.Errorf("no live background desktop session on this machine")
	}
	be := m.backend
	m.mu.Unlock()
	applied := 0
	for _, ev := range events {
		if err := be.Input(ev); err != nil {
			return applied, nil, fmt.Errorf("input event %d (%s): %w", applied, ev.Kind, err)
		}
		applied++
	}
	windows := be.Windows()
	m.mu.Lock()
	if m.state == "live" && m.backend == be {
		m.lastActivity = time.Now()
	}
	m.mu.Unlock()
	return applied, windows, nil
}

// launch starts one more program on the live desktop. The
// launch itself runs WITHOUT the manager lock, for the same
// reason input does: a program that is slow to start must
// not stall the control lanes behind it.
func (m *deskManager) launch(program string, args []string) (deskWindowInfo, []deskWindowInfo, error) {
	m.mu.Lock()
	if m.state != "live" || m.backend == nil {
		m.mu.Unlock()
		return deskWindowInfo{}, nil, fmt.Errorf("no live background desktop session on this machine")
	}
	be := m.backend
	m.mu.Unlock()
	if program == "" {
		return deskWindowInfo{}, nil, fmt.Errorf("no program named")
	}
	win, err := be.Launch(program, args)
	if err != nil {
		return deskWindowInfo{}, nil, err
	}
	windows := be.Windows()
	m.mu.Lock()
	if m.state == "live" && m.backend == be {
		m.lastActivity = time.Now()
	}
	m.mu.Unlock()
	return win, windows, nil
}

// end tears the session down: launched programs close gracefully,
// then the desktop is destroyed. by is "admin" or "idle" and is
// recorded verbatim in the session record.
//
// The teardown work (close the apps, destroy the desktop)
// runs WITHOUT the manager lock, like every other backend
// call in this manager: the lock only marks the session
// "ending" and detaches the backend, then publishes the
// closed state once the work is done. The first version
// held the lock across the whole teardown, so a destroy
// that hung (a wedged exchange behind it, in the old
// in-service shape) froze the heartbeat and the SCM's view
// of the machine behind the very act of ending a session.
func (m *deskManager) end(by string) (deskSessionInfo, bool) {
	m.mu.Lock()
	if m.state != "live" || m.backend == nil {
		m.mu.Unlock()
		return deskSessionInfo{}, false
	}
	m.state = "ending"
	be := m.backend
	m.backend = nil
	done := m.info
	m.mu.Unlock()
	if err := be.CloseApps(); err != nil {
		log.Printf("desk: graceful close of session programs failed (destroying anyway): %v", err)
	}
	if err := be.Destroy(); err != nil {
		log.Printf("desk: desktop destroy failed: %v", err)
	}
	done.State = "ended"
	done.EndedBy = by
	done.EndedAt = time.Now().UTC().Format(time.RFC3339)
	m.mu.Lock()
	m.info = done
	m.cachedJPEG = nil
	m.state = "closed"
	m.mu.Unlock()
	log.Printf("desk: session %s ended by %s after %d frame(s)", done.SessionID, by, done.FramesServed)
	return done, true
}

// tickIdle ends a live session that has been silent past the
// configured idle TTL, and reports whether it did. Silence means
// no frame served and no input received.
func (m *deskManager) tickIdle(now time.Time) bool {
	if m.cfg.IdleTTLSec <= 0 {
		return false
	}
	m.mu.Lock()
	live := m.state == "live"
	silent := now.Sub(m.lastActivity)
	m.mu.Unlock()
	if !live || silent < time.Duration(m.cfg.IdleTTLSec)*time.Second {
		return false
	}
	done, ok := m.end("idle")
	if ok {
		m.mu.Lock()
		cp := done
		m.endedReport = &cp
		m.mu.Unlock()
	}
	return ok
}

// snapshot is the heartbeat's view of the desktop: the live
// session's info, or nil when no session is live.
func (m *deskManager) snapshot() *deskSessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "live" {
		return nil
	}
	cp := m.info
	return &cp
}

// takeEndedReport returns the record of a session that ended on
// its own (idle TTL) exactly once, so the runner can report it on
// the next heartbeat.
func (m *deskManager) takeEndedReport() *deskSessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.endedReport
	m.endedReport = nil
	return out
}

// deskMax is the larger of two ints (Go 1.20 has no builtin max).
func deskMax(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// parseDeskEvents decodes a desk-input command's events array.
func parseDeskEvents(obj map[string]any) ([]deskInputEvent, error) {
	raw, ok := obj["events"]
	if !ok {
		return nil, fmt.Errorf("desk-input command carries no events")
	}
	blob, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var events []deskInputEvent
	if err := json.Unmarshal(blob, &events); err != nil {
		return nil, fmt.Errorf("desk-input events unreadable: %w", err)
	}
	return events, nil
}

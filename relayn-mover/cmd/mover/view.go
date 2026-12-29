package main

// View Screen mode: a VIEW-ONLY stream of the interactive
// desktop of whoever is signed in on the host machine, watched
// from the RelaynAdminViewer app or the cloud console. It is the
// second door beside the Background Admin's private desktop, and
// the two are deliberately different tools:
//
//   - The DESK (backdesk.go) is a private desktop in session 0
//     that the admin works IN: invisible to the person at the
//     machine, fully drivable (input, launches).
//   - The VIEW is the person's REAL screen, exactly as it is,
//     and the admin can only watch it. View-only is a hard
//     product rule for v1: the view protocol (view-open,
//     view-frame, view-end) exposes NO input route at all. There
//     is no view-input command, the view backend has no Input
//     method, and neither viewer surface wires a single input
//     event to the viewed screen. Tests pin that invariant.
//
// Why a helper process: the headless service sits in session 0
// and cannot capture another session's desktop from there. On
// Windows, opening a view launches a per-session HELPER (this
// same exe, re-invoked with the internal "viewhelper"
// subcommand) into the machine's interactive session, the one
// the selection rule in sessions.go picks from the real session
// list: the console session when it has a user, otherwise an
// ACTIVE session, which is where a person reached only over
// Remote Desktop actually sits (asking only for the console
// session reported "no one is signed in" on exactly those
// machines); the helper
// attaches to that session's interactive desktop, captures frames
// (GDI BitBlt, with the same documented limits as the desk's
// capture: hardware-accelerated and overlay surfaces can read
// back blank), and passes them to the service over a local named
// pipe. The service forwards them over the cloud channel exactly
// like desk frames (request/response, roughly a frame a second;
// it is not a video stream). See view_windows.go and
// viewhelper_windows.go.
//
// The helper has no UI and no way to end itself from the
// machine's side: it exits when the admin ends the view (a
// view-end command, operator-issued and SIGNED with the machine
// secret, verified by the engine exactly like desk-end), when
// the signed-in session goes away (logoff or a session switch),
// or when the service stops. If nobody is signed in, view-open
// answers the honest error "no one is signed in on that machine"
// rather than streaming a black screen.
//
// A view session and a background-desktop session are fully
// independent: separate managers, separate state, separate ends.
// Either can be live without the other, and ending one never
// touches the other.
//
// Off Windows the backend is synthetic (view_fake.go): a
// generated "live screen" scene, visibly distinct from the
// private desktop's scene, for a simulated signed-in user named
// in config (view.simulateUser). The full protocol, lifecycle
// and fencing run against it in CI.

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"relayn-mover/internal/config"
)

// errViewSessionGone is how a view backend reports that the
// signed-in session it was capturing has ended (logoff, session
// switch): the view is over, and the record must say so.
var errViewSessionGone = errors.New("the signed-in session ended")

// interpretViewHelperReply reads one view helper reply (status
// byte + payload, the framing in view_windows.go) as the frame
// it carries or the failure it names:
//
//   - 'F': the payload is the frame's JPEG bytes.
//   - 'X': the session is gone: errViewSessionGone, with the
//     helper's own words as the detail.
//   - 'E': the helper could not capture, and the payload IS
//     the reason, carried verbatim (the same contract the desk
//     protocol's 'E' replies have always had).
//
// The first Windows build switched only on 'F' and 'X', so
// every 'E' landed in the default case and the operator read
// "capture screen: unexpected helper reply 'E'" while the
// actual failure (which GDI call, on which desktop, denied
// how) sat unread in the payload: the live find of 2026-10-27,
// where a real RDP session's first frame hid behind that line.
// A helper failure is a protocol case with a name, never an
// "unexpected" byte. Only a status outside the protocol earns
// that word.
func interpretViewHelperReply(status byte, payload []byte) ([]byte, error) {
	switch status {
	case 'F':
		return payload, nil
	case 'X':
		return nil, fmt.Errorf("%w: %s", errViewSessionGone, string(payload))
	case 'E':
		if len(payload) == 0 {
			// The bare-'E' shape: a helper that named no
			// reason (the old wire behaviour the first build
			// misread as a protocol surprise). Still a
			// capture failure with a name, never an
			// "unexpected reply" and never an empty error.
			return nil, fmt.Errorf("the view helper reported a capture failure without a reason")
		}
		return nil, fmt.Errorf("%s", string(payload))
	default:
		return nil, fmt.Errorf("unexpected helper reply %q", status)
	}
}

// viewSessionInfo is the view session record shared by command
// results, the heartbeat and the servers' session ledgers.
type viewSessionInfo struct {
	SessionID    string `json:"sessionId"`
	State        string `json:"state"` // live | ended
	OpenedAt     string `json:"openedAt,omitempty"`
	EndedAt      string `json:"endedAt,omitempty"`
	EndedBy      string `json:"endedBy,omitempty"` // admin | idle | session-gone
	FramesServed int    `json:"framesServed"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	User         string `json:"user,omitempty"` // who is signed in and being viewed
}

// viewFrame is one captured frame of the interactive screen,
// pre-encoding.
type viewFrame struct {
	Seq  uint64
	W, H int
	JPEG []byte
}

// ---------- the backend interface ----------

// viewBackend is one live capture of the interactive screen.
// Implementations: fakeViewBackend (tests/CI) and
// windowsViewBackend (the helper-pipe path). Note what is NOT
// here, by the product rule: no Input, no Launch, nothing that
// can change the screen being viewed.
type viewBackend interface {
	// Start begins capturing the interactive session of the
	// named signed-in user.
	Start(user string) error
	// User is the signed-in person this backend is capturing.
	User() string
	// Capture returns the screen's current surface as a JPEG.
	// It returns errViewSessionGone when the session has ended.
	Capture(quality int) (viewFrame, error)
	// Stop ends the capture (on Windows: the helper exits).
	Stop() error
}

// newViewBackend is defined per platform: the synthetic backend
// off Windows, the helper-pipe backend on Windows.

// platformViewCapable reports whether this platform can capture
// an interactive screen at all (defined per platform).
//
// viewCapable is the engine's capability answer: the config flag
// is on AND the platform can capture.
func viewCapable(cfg config.Config) bool {
	return cfg.View.Enabled && platformViewCapable()
}

// interactiveUser is the neutral wrapper over the platform
// session table and the shared selection rule (sessions.go):
// the picked session's user, away picks included, and whether
// anyone is signed in at all. Callers that need the full
// evidence (the heartbeat diagnostic, the session log) use
// platformSessionTable directly.
func interactiveUser(cfg config.Config) (string, bool) {
	_, pick, _, err := platformSessionTable(cfg)
	if err != nil || !pick.Found {
		return "", false
	}
	return pick.Session.User, true
}

// ---------- the session manager ----------

// viewManager owns the one screen-view session a machine can
// host at a time, with the same lifecycle shape as the desk:
//
//	closed --open--> opening --(capture up)--> live
//	live   --end(admin|idle|session-gone)--> closed
//
// A failed open falls back to closed. All methods are safe for
// concurrent use; the runner serialises commands anyway.
type viewManager struct {
	cfg    config.View
	userFn func() (string, bool)

	mu           sync.Mutex
	state        string // closed | opening | live | ending
	backend      viewBackend
	info         viewSessionInfo
	lastActivity time.Time
	lastCapture  time.Time
	endedReport  *viewSessionInfo

	cachedJPEG []byte
	cachedW    int
	cachedH    int
	cachedSeq  uint64
}

func newViewManager(cfg config.View, userFn func() (string, bool)) *viewManager {
	return &viewManager{cfg: cfg, userFn: userFn, state: "closed"}
}

// Live reports whether a view session is currently live.
func (m *viewManager) Live() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state == "live"
}

// open starts capturing the interactive screen of whoever is
// signed in. With nobody signed in it fails with the honest
// error the viewers show verbatim.
func (m *viewManager) open() (viewSessionInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "closed" {
		return viewSessionInfo{}, fmt.Errorf("a screen view is already %s on this machine", m.state)
	}
	user, present := m.userFn()
	if !present || user == "" {
		return viewSessionInfo{}, fmt.Errorf("no one is signed in on that machine")
	}
	m.state = "opening"
	be := newViewBackend(m.cfg)
	if err := be.Start(user); err != nil {
		m.state = "closed"
		return viewSessionInfo{}, err
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		_ = be.Stop()
		m.state = "closed"
		return viewSessionInfo{}, err
	}
	m.backend = be
	m.info = viewSessionInfo{
		SessionID: "view-" + hex.EncodeToString(idBytes[:]),
		State:     "live",
		OpenedAt:  time.Now().UTC().Format(time.RFC3339),
		User:      user,
	}
	m.state = "live"
	m.lastActivity = time.Now()
	m.lastCapture = time.Time{}
	log.Printf("view: session %s open (watching %s)", m.info.SessionID, user)
	return m.info, nil
}

// frame serves one frame of the interactive screen, honouring
// the capture floor exactly like the desk manager: requests
// inside the floor re-serve the previous frame's bytes. A
// capture that reports the session gone ends the view on the
// spot, with the record kept for the next heartbeat.
func (m *viewManager) frame() (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "live" || m.backend == nil {
		return nil, fmt.Errorf("no live screen view on this machine")
	}
	now := time.Now()
	if floor := time.Duration(m.cfg.FrameFloorMs) * time.Millisecond; floor > 0 &&
		!m.lastCapture.IsZero() && now.Sub(m.lastCapture) < floor && m.cachedJPEG != nil {
		return m.frameResult(m.cachedJPEG, m.cachedW, m.cachedH, m.cachedSeq), nil
	}
	fr, err := m.backend.Capture(m.cfg.JPEGQuality)
	if err != nil {
		if errors.Is(err, errViewSessionGone) {
			done := m.teardownLocked("session-gone")
			cp := done
			m.endedReport = &cp
			return nil, fmt.Errorf("the signed-in session on that machine has ended, so the view is over")
		}
		return nil, fmt.Errorf("capture screen: %w", err)
	}
	enc, w, h, err := scaleFrameJPEG(fr.JPEG, m.cfg.MaxDimension, m.cfg.JPEGQuality)
	if err != nil {
		return nil, err
	}
	m.lastCapture = now
	m.lastActivity = now
	m.info.FramesServed++
	if m.info.Width == 0 {
		m.info.Width, m.info.Height = w, h
	}
	m.cachedJPEG, m.cachedW, m.cachedH, m.cachedSeq = enc, w, h, fr.Seq
	return m.frameResult(enc, w, h, fr.Seq), nil
}

func (m *viewManager) frameResult(jpegBytes []byte, w, h int, seq uint64) map[string]any {
	return map[string]any{
		"sessionId":    m.info.SessionID,
		"state":        "live",
		"live":         true,
		"user":         m.info.User,
		"seq":          seq,
		"width":        w,
		"height":       h,
		"format":       "jpeg",
		"data":         base64.StdEncoding.EncodeToString(jpegBytes),
		"framesServed": m.info.FramesServed,
	}
}

// end tears the view down. by is "admin", "idle" or
// "session-gone" and is recorded verbatim.
func (m *viewManager) end(by string) (viewSessionInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "live" || m.backend == nil {
		return viewSessionInfo{}, false
	}
	m.state = "ending"
	return m.teardownLocked(by), true
}

// teardownLocked stops the backend and closes the record. The
// caller holds m.mu and has already settled the state machine.
func (m *viewManager) teardownLocked(by string) viewSessionInfo {
	if m.backend != nil {
		if err := m.backend.Stop(); err != nil {
			log.Printf("view: capture stop failed (session ending anyway): %v", err)
		}
	}
	m.info.State = "ended"
	m.info.EndedBy = by
	m.info.EndedAt = time.Now().UTC().Format(time.RFC3339)
	done := m.info
	m.backend = nil
	m.cachedJPEG = nil
	m.state = "closed"
	log.Printf("view: session %s ended by %s after %d frame(s)", done.SessionID, by, done.FramesServed)
	return done
}

// tickIdle ends a live view that has been silent past the
// configured idle TTL, and reports whether it did.
func (m *viewManager) tickIdle(now time.Time) bool {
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

// snapshot is the heartbeat's view of the session: the live
// session's info, or nil when no view is live.
func (m *viewManager) snapshot() *viewSessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state != "live" {
		return nil
	}
	cp := m.info
	return &cp
}

// takeEndedReport returns the record of a view that ended on its
// own (idle TTL, session gone) exactly once, so the runner can
// report it on the next heartbeat.
func (m *viewManager) takeEndedReport() *viewSessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.endedReport
	m.endedReport = nil
	return out
}

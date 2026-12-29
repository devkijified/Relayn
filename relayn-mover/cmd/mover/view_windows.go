//go:build windows

package main

// The real view backend: session-0 service to per-session
// helper over a named pipe.
//
// The headless service runs in session 0, whose desktop is not
// the interactive one and which cannot capture another session's
// desktop directly. So Capture works like this:
//
//   - Start discovers the machine's interactive session and
//     its user (the selection rule in sessions.go: the console
//     session when it has a user, otherwise an ACTIVE session,
//     which is where a person reached only over Remote Desktop
//     actually lives; the first build asked only for the
//     console session and so reported "no one is signed in" on
//     RDP-only machines), creates a named pipe only this
//     service instance knows
//     (random name, SYSTEM-and-everyone pipe DACL, alive only
//     for the session), takes the session's user token
//     (WTSQueryUserToken) and launches the HELPER (this same
//     exe, subcommand "viewhelper", see viewhelper_windows.go)
//     into that session on WinSta0\Default with
//     CreateProcessAsUser.
//   - The helper connects to the pipe and answers requests:
//     'F' + one quality byte asks for a frame and gets back
//     'F' + uint32 length + JPEG bytes, or 'X' + reason when the
//     session it lives in is no longer the machine's selected
//     interactive session. 'Q' tells it to exit. The pipe
//     closing (service stopped, backend Stop) also ends it.
//   - The helper has no UI and no other commands. It cannot be
//     reached from the machine's side at all: the pipe name is
//     random per session and the protocol carries no input.
//
// Real limits, stated plainly: the capture is GDI BitBlt inside
// the helper, so (as with the background desktop) surfaces
// rendered purely on the GPU or as overlays can read back blank;
// the frame rate is the cloud channel's request/response pace
// (about one frame a second), not a video stream. The token and
// process calls need the service's privileges (LocalSystem has
// them; a lesser account gets a clear error from Start).

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"sync"
	"syscall"
	"unsafe"

	"relayn-mover/internal/config"
)

func platformViewCapable() bool { return true }

var (
	kernel32View = syscall.NewLazyDLL("kernel32.dll")
	advapi32View = syscall.NewLazyDLL("advapi32.dll")
	wtsapi32View = syscall.NewLazyDLL("wtsapi32.dll")

	procViewConsoleSessionID = kernel32View.NewProc("WTSGetActiveConsoleSessionId")
	procViewCreateNamedPipe  = kernel32View.NewProc("CreateNamedPipeW")
	procViewConnectNamedPipe = kernel32View.NewProc("ConnectNamedPipe")
	procViewWaitSingle       = kernel32View.NewProc("WaitForSingleObject")
	procViewTerminateProc    = kernel32View.NewProc("TerminateProcess")
	procViewLocalFree        = kernel32View.NewProc("LocalFree")
	procViewProcToSession    = kernel32View.NewProc("ProcessIdToSessionId")

	procViewCreateProcessAsUser = advapi32View.NewProc("CreateProcessAsUserW")
	procViewConvertSDDL         = advapi32View.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")

	procViewQueryUserToken = wtsapi32View.NewProc("WTSQueryUserToken")
	procViewQuerySession   = wtsapi32View.NewProc("WTSQuerySessionInformationW")
	procViewEnumSessions   = wtsapi32View.NewProc("WTSEnumerateSessionsW")
	procViewEnumSessionsEx = wtsapi32View.NewProc("WTSEnumerateSessionsExW")
	procViewFreeMemory     = wtsapi32View.NewProc("WTSFreeMemory")
)

const (
	wtsUserName      = 5 // WTSUserName
	noActiveSession  = 0xFFFFFFFF
	pipeAccessDuplex = 0x00000003
	pipeWaitByte     = 0x00000000 // PIPE_TYPE_BYTE | PIPE_READMODE_BYTE | PIPE_WAIT
	createNoWindowV  = 0x08000000
	waitTimeoutV     = 0x00000102
	genericReadWrite = 0xC0000000
	openExisting     = 3
)

// securityAttributes mirrors SECURITY_ATTRIBUTES (amd64 layout).
type securityAttributes struct {
	Length             uint32
	_                  uint32
	SecurityDescriptor uintptr
	InheritHandle      int32
	_                  uint32
}

// Compile-time layout pin (SECURITY_ATTRIBUTES is 24 bytes on
// amd64); see backdesk_windows.go for the pattern's rationale.
var (
	_ [int(unsafe.Sizeof(securityAttributes{})) - 24]byte
	_ [24 - int(unsafe.Sizeof(securityAttributes{}))]byte
)

// wtsSessionInfo mirrors WTS_SESSION_INFOW (amd64 layout).
type wtsSessionInfo struct {
	SessionID      uint32
	_              uint32
	WinStationName *uint16
	State          uint32
	_              uint32
}

// wtsSessionInfo1 mirrors WTS_SESSION_INFO_1W (amd64 layout),
// the level-1 enumeration record: unlike the level-0 record it
// carries the user name IN the struct. Note the field order,
// which differs from WTS_SESSION_INFOW and is the classic
// marshalling trap of this API family: ExecEnvId first, then
// State, then the session id, then the strings.
type wtsSessionInfo1 struct {
	ExecEnvID   uint32
	State       uint32
	SessionID   uint32
	_           uint32
	SessionName *uint16
	HostName    *uint16
	UserName    *uint16
	DomainName  *uint16
	WorkingDir  *uint16
	ClientName  *uint16
}

// Compile-time layout pins for the WTS records: if a future
// edit drifts either struct from the documented Win32 layout,
// one of these array bounds goes negative and the Windows
// build stops instead of shipping a stride that reads the
// table as garbage. The readable assertions (sizes AND field
// offsets) live in win32_layout_windows_test.go.
var (
	_ [int(unsafe.Sizeof(wtsSessionInfo{})) - 24]byte
	_ [24 - int(unsafe.Sizeof(wtsSessionInfo{}))]byte
	_ [int(unsafe.Sizeof(wtsSessionInfo1{})) - 64]byte
	_ [64 - int(unsafe.Sizeof(wtsSessionInfo1{}))]byte
)

// sessionUserName reads one session's signed-in user name (""
// when the session has none: listener sessions, the logon
// screen, session 0).
//
// The call takes FIVE arguments: the server handle FIRST
// (0 = WTS_CURRENT_SERVER_HANDLE, this machine), then the
// session id, the info class, and the two out-parameters.
// The first shipped build passed FOUR, omitting the handle:
// the session id landed in the handle slot, the info class
// landed in the session slot, and a buffer pointer became the
// "class", so the call failed for every session on every
// machine and every session read as userless. The machine
// then reported zero signed-in users with the owner actively
// working on its desktop (live, 2026-10-27), and the failure
// was invisible because a failed read is also the honest
// answer for a genuinely empty session. The witness
// cross-check in readSessionTable exists so a systematically
// broken read can never again pose as an empty machine.
func sessionUserName(sessionID uint32) (string, error) {
	var buf *uint16
	var bytes uint32
	r, _, callErr := procViewQuerySession.Call(0, uintptr(sessionID),
		wtsUserName, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&bytes)))
	if r == 0 {
		return "", fmt.Errorf("WTSQuerySessionInformation(UserName): %v", callErr)
	}
	defer procViewFreeMemory.Call(uintptr(unsafe.Pointer(buf)))
	return syscall.UTF16ToString(unsafe.Slice(buf, int(bytes)/2)), nil
}

// enumerateWTSSessions lists the machine's terminal-services
// sessions in the shape the selection rule (sessions.go) eats.
// A session whose user name cannot be read counts as nobody
// signed in on it, never as a failure of the whole list.
func enumerateWTSSessions() ([]wtsSession, error) {
	consoleRaw, _, _ := procViewConsoleSessionID.Call()
	consoleID := uint32(consoleRaw)
	var ptr unsafe.Pointer
	var count uint32
	r, _, callErr := procViewEnumSessions.Call(0, 0, 1,
		uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if r == 0 {
		return nil, fmt.Errorf("WTSEnumerateSessions: %v", callErr)
	}
	defer procViewFreeMemory.Call(uintptr(ptr))
	entries := unsafe.Slice((*wtsSessionInfo)(ptr), int(count))
	out := make([]wtsSession, 0, count)
	for _, e := range entries {
		user, err := sessionUserName(e.SessionID)
		if err != nil {
			user = ""
		}
		station := ""
		if e.WinStationName != nil {
			station = utf16PtrString(e.WinStationName)
		}
		out = append(out, wtsSession{
			ID:      e.SessionID,
			User:    user,
			State:   int(e.State),
			Console: consoleID != noActiveSession && e.SessionID == consoleID,
			Station: station,
		})
	}
	return out, nil
}

// enumerateWTSSessionsEx lists the sessions through
// WTSEnumerateSessionsExW at level 1, whose records carry the
// user name in the struct itself. It is the primary table's
// independent witness (see readSessionTable): a different
// call, a different record shape, no per-session query, so a
// defect in one read path cannot silently agree with itself.
func enumerateWTSSessionsEx() ([]wtsSession, error) {
	consoleRaw, _, _ := procViewConsoleSessionID.Call()
	consoleID := uint32(consoleRaw)
	level := uint32(1)
	var ptr unsafe.Pointer
	var count uint32
	r, _, callErr := procViewEnumSessionsEx.Call(0,
		uintptr(unsafe.Pointer(&level)), 0,
		uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if r == 0 {
		return nil, fmt.Errorf("WTSEnumerateSessionsEx: %v", callErr)
	}
	defer procViewFreeMemory.Call(uintptr(ptr))
	entries := unsafe.Slice((*wtsSessionInfo1)(ptr), int(count))
	out := make([]wtsSession, 0, count)
	for _, e := range entries {
		station := ""
		if e.SessionName != nil {
			station = utf16PtrString(e.SessionName)
		}
		user := ""
		if e.UserName != nil {
			user = utf16PtrString(e.UserName)
		}
		out = append(out, wtsSession{
			ID:      e.SessionID,
			User:    user,
			State:   int(e.State),
			Console: consoleID != noActiveSession && e.SessionID == consoleID,
			Station: station,
		})
	}
	return out, nil
}

// readSessionTable reads the machine's session table through
// the primary enumeration, and, when that table carries NO
// user at all, cross-checks it against independent witnesses
// before anyone is allowed to conclude the machine is empty:
//
//   - the console witness: WTSGetActiveConsoleSessionId's raw
//     answer plus a direct user query on that session;
//   - the enum-ex witness: WTSEnumerateSessionsExW level 1,
//     whose records carry user names in the struct.
//
// A user any witness saw corrects the table (see
// correctSessionTable in sessions.go), and every witness's
// raw answer becomes a note line for host.log. When the
// witnesses also find nobody, the zero stands, but it stands
// with three read paths' testimony behind it instead of one.
func readSessionTable() ([]wtsSession, []string, error) {
	table, err := enumerateWTSSessions()
	if err != nil {
		return nil, nil, err
	}
	if tableHasUser(table) {
		return table, nil, nil
	}
	consoleRaw, _, _ := procViewConsoleSessionID.Call()
	consoleID := uint32(consoleRaw)
	witnesses := []sessionWitness{}
	if consoleID != noActiveSession {
		user, uerr := sessionUserName(consoleID)
		note := fmt.Sprintf("WTSGetActiveConsoleSessionId answered session %d; a direct user query on it answered %q",
			consoleID, user)
		if uerr != nil {
			note += fmt.Sprintf(" (query failed: %v)", uerr)
		}
		witnesses = append(witnesses, sessionWitness{
			Source: "console", Session: consoleID, User: user, Note: note,
		})
	} else {
		witnesses = append(witnesses, sessionWitness{
			Source: "console",
			Note:   "WTSGetActiveConsoleSessionId answered no active console session (0xFFFFFFFF)",
		})
	}
	exRows, exErr := enumerateWTSSessionsEx()
	if exErr != nil {
		witnesses = append(witnesses, sessionWitness{
			Source: "enum-ex",
			Note:   fmt.Sprintf("WTSEnumerateSessionsEx failed: %v", exErr),
		})
	} else {
		sawUser := false
		for _, r := range exRows {
			if r.User == "" {
				continue
			}
			sawUser = true
			witnesses = append(witnesses, sessionWitness{
				Source: "enum-ex", Session: r.ID, User: r.User,
				State: r.State, Station: r.Station,
			})
		}
		if !sawUser {
			witnesses = append(witnesses, sessionWitness{
				Source: "enum-ex",
				Note:   fmt.Sprintf("WTSEnumerateSessionsEx saw %d session(s), none carrying a user name", len(exRows)),
			})
		}
	}
	corrected, notes := correctSessionTable(table, consoleID, witnesses)
	return corrected, notes, nil
}

// utf16PtrString converts a NUL-terminated UTF-16 string out
// of a WTS buffer. The enumeration struct carries no length
// for the station name, so the scan is bounded (station names
// are a handful of characters; 128 units is far beyond any
// real one) rather than trusting the buffer to terminate.
func utf16PtrString(p *uint16) string {
	units := make([]uint16, 0, 16)
	for i := 0; i < 128; i++ {
		u := *(*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(p)) + uintptr(i)*2))
		if u == 0 {
			break
		}
		units = append(units, u)
	}
	return syscall.UTF16ToString(units)
}

// interactiveSessionUser runs the selection rule over the
// machine's real session list and returns the picked session's
// ID and signed-in user. present is false when no session has
// a user at all (the logon screen counts as nobody: its
// sessions carry no person whose screen may be viewed). An
// away pick IS present: View Screen attempts the session and
// fails honestly by name if capture is impossible there.
func interactiveSessionUser() (sessionID uint32, user string, present bool, err error) {
	sessions, _, err := readSessionTable()
	if err != nil {
		return 0, "", false, err
	}
	picked := selectInteractiveSession(sessions)
	if !picked.Found {
		return 0, "", false, nil
	}
	if !picked.Session.Console {
		log.Printf("view: interactive user %s is in session %d, not the console session; targeting that session", picked.Session.User, picked.Session.ID)
	}
	if picked.Away {
		log.Printf("view: session %d for user %s is away (state %s); attempting it anyway, capture may fail honestly", picked.Session.ID, picked.Session.User, wtsStateName(picked.Session.State))
	}
	return picked.Session.ID, picked.Session.User, true, nil
}

// interactiveSessionAlive reports whether the given session is
// still the machine's selected interactive session. The view
// helper runs it per frame request: its session ending (logoff)
// or another session taking the selection (a console sign-in
// outranks the RDP session being viewed) ends the view, the
// same rule that picked the session in the first place. If
// enumeration itself fails, fall back to the session's own user
// name: still named means still there.
func interactiveSessionAlive(sessionID uint32) bool {
	sessions, _, err := readSessionTable()
	if err != nil {
		user, uerr := sessionUserName(sessionID)
		return uerr == nil && user != ""
	}
	picked := selectInteractiveSession(sessions)
	return picked.Found && picked.Session.ID == sessionID
}

// platformSessionTable reads the machine's real session
// table (witness-corrected when the primary read finds no
// user; see readSessionTable) and runs the shared selection
// rule over it. The witness notes ride along so the runner
// can put them in host.log beside the table they corrected
// or confirmed.
func platformSessionTable(cfg config.Config) ([]wtsSession, sessionSelection, []string, error) {
	sessions, notes, err := readSessionTable()
	if err != nil {
		return nil, sessionSelection{}, nil, err
	}
	return sessions, selectInteractiveSession(sessions), notes, nil
}

func newViewBackend(cfg config.View) viewBackend {
	return &windowsViewBackend{cfg: cfg}
}

type windowsViewBackend struct {
	cfg  config.View
	user string

	mu        sync.Mutex
	pipe      syscall.Handle
	proc      processInfo
	seq       uint64
	closed    bool
	connected bool
}

func (b *windowsViewBackend) User() string { return b.user }

func (b *windowsViewBackend) Start(user string) error {
	// Birth is shared with the viewprobe twin
	// (launchViewRouteChild in view_birth_windows.go): same
	// session selection, token, pipe SDDL shape, CREATE_NO_WINDOW,
	// NULL environment, WinSta0\Default. Only the subcommand
	// name differs.
	child, err := launchViewRouteChild("viewhelper", "")
	if err != nil {
		return err
	}
	b.user = child.User
	b.pipe = child.Pipe
	b.proc = child.Proc
	if err := awaitChildPipeConnect(b.pipe); err != nil {
		b.Stop()
		if err.Error() == "the session child did not connect in time" {
			return fmt.Errorf("the view helper did not connect in time")
		}
		return err
	}
	b.connected = true
	return nil
}

// runViewBirthProbe launches the viewprobe twin through the
// exact view-helper birth route, reads the 'L' log reply, and
// surfaces it on the service's host.log via log.Printf. The
// service process itself performs no GDI or desktop calls.
// paint requests the optional Default-desktop paint seed inside
// the child. Call from a workshop/debug trigger; not on the
// ordinary view-open path.
func runViewBirthProbe(paint bool) (string, error) {
	extra := ""
	if paint {
		extra = "paint"
	}
	child, err := launchViewRouteChild("viewprobe", extra)
	if err != nil {
		return "", err
	}
	defer stopSessionChild(child)
	if err := awaitChildPipeConnect(child.Pipe); err != nil {
		return "", err
	}
	status := make([]byte, 1)
	if _, err := io.ReadFull(pipeReader{child.Pipe}, status); err != nil {
		return "", fmt.Errorf("read viewprobe status: %w", err)
	}
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(pipeReader{child.Pipe}, lenBuf); err != nil {
		return "", fmt.Errorf("read viewprobe size: %w", err)
	}
	n := binary.LittleEndian.Uint32(lenBuf)
	if n > 16<<20 {
		return "", fmt.Errorf("viewprobe log too large: %d bytes", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(pipeReader{child.Pipe}, payload); err != nil {
		return "", fmt.Errorf("read viewprobe log: %w", err)
	}
	if status[0] != 'L' {
		return "", fmt.Errorf("viewprobe returned status %q, want L", status[0])
	}
	text := string(payload)
	log.Printf("viewprobe: birth twin log (%d bytes) follows\n%s", len(payload), text)
	return text, nil
}

func (b *windowsViewBackend) closePipe() {
	if b.pipe != 0 {
		procDeskCloseHandle.Call(uintptr(b.pipe))
		b.pipe = 0
	}
}

// Capture asks the helper for one frame. The reply is a status
// byte, a uint32 length, then the payload: 'F' with JPEG
// bytes, 'X' with the session-gone reason, or 'E' with the
// capture failure's own name (see interpretViewHelperReply:
// the 'E' payload is the error, never noise around it).
func (b *windowsViewBackend) Capture(quality int) (viewFrame, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.pipe == 0 {
		return viewFrame{}, fmt.Errorf("view helper is not running")
	}
	if quality < 1 || quality > 100 {
		quality = 80
	}
	if err := writeFull(b.pipe, []byte{'F', byte(quality)}); err != nil {
		return viewFrame{}, fmt.Errorf("ask helper for a frame: %w", err)
	}
	status := make([]byte, 1)
	if _, err := io.ReadFull(pipeReader{b.pipe}, status); err != nil {
		return viewFrame{}, fmt.Errorf("read helper reply: %w", err)
	}
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(pipeReader{b.pipe}, lenBuf); err != nil {
		return viewFrame{}, fmt.Errorf("read helper reply size: %w", err)
	}
	n := binary.LittleEndian.Uint32(lenBuf)
	if n > 64<<20 {
		return viewFrame{}, fmt.Errorf("helper reply too large: %d bytes", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(pipeReader{b.pipe}, payload); err != nil {
		return viewFrame{}, fmt.Errorf("read helper frame: %w", err)
	}
	jpeg, err := interpretViewHelperReply(status[0], payload)
	if err != nil {
		return viewFrame{}, err
	}
	b.seq++
	return viewFrame{Seq: b.seq, JPEG: jpeg}, nil
}

// Stop tells the helper to exit and makes sure it does. The pipe
// closing alone would already end it; the 'Q' plus the bounded
// wait keep shutdown prompt and certain.
func (b *windowsViewBackend) Stop() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	if b.pipe != 0 && b.connected {
		_ = writeFull(b.pipe, []byte{'Q'})
	}
	if b.proc.hProcess != 0 {
		r, _, _ := procViewWaitSingle.Call(b.proc.hProcess, 2000)
		if r == waitTimeoutV {
			procViewTerminateProc.Call(b.proc.hProcess, 0)
		}
		procDeskCloseHandle.Call(b.proc.hProcess)
		if b.proc.hThread != 0 {
			procDeskCloseHandle.Call(b.proc.hThread)
		}
		b.proc = processInfo{}
	}
	b.closePipe()
	return nil
}

// pipeReader adapts a pipe handle to io.Reader for io.ReadFull.
type pipeReader struct{ h syscall.Handle }

func (r pipeReader) Read(p []byte) (int, error) {
	var done uint32
	err := syscall.ReadFile(r.h, p, &done, nil)
	if err != nil {
		return 0, err
	}
	if done == 0 {
		return 0, io.EOF
	}
	return int(done), nil
}

func writeFull(h syscall.Handle, data []byte) error {
	for len(data) > 0 {
		var done uint32
		if err := syscall.WriteFile(h, data, &done, nil); err != nil {
			return err
		}
		data = data[done:]
	}
	return nil
}

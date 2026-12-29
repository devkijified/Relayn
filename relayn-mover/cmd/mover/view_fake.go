//go:build !windows

package main

// The synthetic view backend: the non-Windows stand-in for the
// Windows helper-pipe capture (view_windows.go). It renders a
// generated image of a plausible INTERACTIVE screen, deliberately
// DISTINCT from the private desktop's synthetic scene
// (backdesk_fake.go): a deep-teal wallpaper with a big analogue
// clock whose hands move every frame, an open document window,
// and a taskbar along the bottom, against the desk scene's
// burgundy wallpaper and gold block. Tests tell the two doors
// apart by palette, by size defaults (1280x720 here, 1280x800
// there) and by the session record, never by guessing.
//
// The "signed-in user" is simulated: config view.simulateUser
// names them (empty means nobody is signed in and view-open
// fails honestly). view.simulateSessionFrames ends the session
// on its own after that many served frames, simulating a logoff,
// so the session-gone lifecycle is testable headlessly.

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"strconv"
	"sync"

	"relayn-mover/internal/config"
)

func platformViewCapable() bool { return true }

// platformSessionTable answers from the simulation config
// off Windows. When view.simulateSessions is set it is the
// session table the shared selection rule (sessions.go) runs
// over, the same rule the Windows backend applies to the real
// WTSEnumerateSessions output. A simulated session's state is
// its explicit view.simulateSessions[].state when non-zero,
// else Active (0) when its active flag is set, else
// Disconnected (4). Without a session list, simulateUser names
// the signed-in person directly and reads as one active
// console session (empty means nobody is signed in).
func platformSessionTable(cfg config.Config) ([]wtsSession, sessionSelection, []string, error) {
	if len(cfg.View.SimulateSessions) > 0 {
		sessions := make([]wtsSession, 0, len(cfg.View.SimulateSessions))
		for i, s := range cfg.View.SimulateSessions {
			state := s.State
			if state == 0 {
				state = wtsStateDisconnected // present but not live
				if s.Active {
					state = wtsStateActive
				}
			}
			station := "RDP-Tcp#" + strconv.Itoa(i)
			if s.Console {
				station = "Console"
			}
			sessions = append(sessions, wtsSession{
				ID: uint32(i + 1), User: s.User, State: state, Console: s.Console,
				Station: station,
			})
		}
		return sessions, selectInteractiveSession(sessions), nil, nil
	}
	if cfg.View.SimulateUser == "" {
		return nil, sessionSelection{}, nil, nil
	}
	sessions := []wtsSession{
		{ID: 1, User: cfg.View.SimulateUser, State: wtsStateActive, Console: true, Station: "Console"},
	}
	return sessions, selectInteractiveSession(sessions), nil, nil
}

func newViewBackend(cfg config.View) viewBackend {
	return &fakeViewBackend{cfg: cfg}
}

type fakeViewBackend struct {
	cfg  config.View
	user string

	mu       sync.Mutex
	seq      uint64
	served   int
	stopped  bool
}

func (b *fakeViewBackend) Start(user string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if user == "" {
		return fmt.Errorf("no one is signed in on that machine")
	}
	b.user = user
	b.stopped = false
	return nil
}

func (b *fakeViewBackend) User() string { return b.user }

func (b *fakeViewBackend) Capture(quality int) (viewFrame, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return viewFrame{}, fmt.Errorf("view capture stopped")
	}
	if b.cfg.SimulateSessionFrames > 0 && b.served >= b.cfg.SimulateSessionFrames {
		// The simulated person signed out: the session is gone.
		return viewFrame{}, errViewSessionGone
	}
	b.seq++
	b.served++
	img := drawLiveScreen(b.cfg.Width, b.cfg.Height, b.seq, b.user)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return viewFrame{}, err
	}
	return viewFrame{Seq: b.seq, W: b.cfg.Width, H: b.cfg.Height, JPEG: buf.Bytes()}, nil
}

func (b *fakeViewBackend) Stop() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopped = true
	return nil
}

// drawLiveScreen renders the synthetic interactive screen. The
// moving parts (clock hands, a highlight sweeping the document,
// the taskbar clock digits) make consecutive frames differ.
func drawLiveScreen(w, h int, seq uint64, user string) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	// Wallpaper: vertical wash, deep slate at the top into teal.
	top := color.RGBA{0x0A, 0x2A, 0x33, 0xFF}
	bot := color.RGBA{0x0E, 0x4A, 0x5A, 0xFF}
	for y := 0; y < h; y++ {
		t := float64(y) / float64(maxInt(h-1, 1))
		fillRect(img, 0, y, w, 1, color.RGBA{
			R: uint8(float64(top.R)*(1-t) + float64(bot.R)*t),
			G: uint8(float64(top.G)*(1-t) + float64(bot.G)*t),
			B: uint8(float64(top.B)*(1-t) + float64(bot.B)*t),
			A: 0xFF,
		})
	}
	// The analogue clock, left of centre: pale face, cyan rim.
	cx, cy, r := w*3/10, h*9/20, h/4
	for y := -r; y <= r; y++ {
		for x := -r; x <= r; x++ {
			if x*x+y*y <= r*r {
				c := color.RGBA{0xE8, 0xF6, 0xF9, 0xFF}
				if x*x+y*y > (r-10)*(r-10) {
					c = color.RGBA{0x22, 0xD3, 0xEE, 0xFF}
				}
				img.SetRGBA(cx+x, cy+y, c)
			}
		}
	}
	// Hands: the second hand steps with every frame, the minute
	// hand creeps, the hour hand sits still-ish, so a static
	// screen and a live one never look alike twice.
	hand := func(angle float64, length, thick int, c color.RGBA) {
		for i := 0; i < length; i++ {
			x := cx + int(float64(i)*math.Sin(angle))
			y := cy - int(float64(i)*math.Cos(angle))
			fillRect(img, x-thick/2, y-thick/2, thick, thick, c)
		}
	}
	dark := color.RGBA{0x0B, 0x3C, 0x49, 0xFF}
	hand(float64(seq%12)*math.Pi/6+0.4, r/2, 10, dark)                    // hour
	hand(float64(seq%60)*math.Pi/30, r*3/4, 7, dark)                      // minute
	hand(float64(seq%60)*math.Pi/30*6, r*9/10, 3, color.RGBA{0xE1, 0x1F, 0x4D, 0xFF}) // second, red
	fillRect(img, cx-8, cy-8, 16, 16, dark)

	// An open document window, right side: pale page, cyan title
	// bar, grey text lines, one line highlighted where the
	// person is "working"; the highlight steps down a line per
	// frame.
	dx, dy, dw, dh := w*11/20, h/6, w*2/5, h*3/5
	fillRect(img, dx, dy, dw, dh, color.RGBA{0xF2, 0xFB, 0xFD, 0xFF})
	fillRect(img, dx, dy, dw, 34, color.RGBA{0x0E, 0x7C, 0x99, 0xFF})
	fillRect(img, dx+dw-26, dy+7, 18, 18, color.RGBA{0xE1, 0x1F, 0x4D, 0xFF})
	lines := (dh - 80) / 26
	hot := int(seq % uint64(maxInt(lines, 1)))
	for i := 0; i < lines; i++ {
		lw := dw - 60 - (i*37)%90
		c := color.RGBA{0x9A, 0xB8, 0xC2, 0xFF}
		if i == hot {
			c = color.RGBA{0xF5, 0xC8, 0x4B, 0xFF}
			fillRect(img, dx+18, dy+52+i*26, dw-36, 20, color.RGBA{0xFE, 0xF3, 0xC7, 0xFF})
		}
		fillRect(img, dx+30, dy+58+i*26, lw, 9, c)
	}

	// The taskbar along the bottom: near-black teal, a cyan
	// start block, the person's initial block beside it, and a
	// clock block at the right whose bright segment walks with
	// the sequence.
	tbY := h - 44
	fillRect(img, 0, tbY, w, 44, color.RGBA{0x06, 0x22, 0x2B, 0xFF})
	fillRect(img, 10, tbY+8, 28, 28, color.RGBA{0x22, 0xD3, 0xEE, 0xFF})
	fillRect(img, 48, tbY+8, 28, 28, color.RGBA{0x2D, 0xD4, 0xBF, 0xFF})
	clockW := 110
	fillRect(img, w-clockW-10, tbY+8, clockW, 28, color.RGBA{0x0B, 0x3C, 0x49, 0xFF})
	seg := int(seq % 6)
	fillRect(img, w-clockW+2+seg*17, tbY+14, 12, 16, color.RGBA{0xE8, 0xF6, 0xF9, 0xFF})
	return img
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

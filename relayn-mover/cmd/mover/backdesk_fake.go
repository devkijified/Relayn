//go:build !windows

package main

// The synthetic background-desktop backend: the CI stand-in for
// the real Windows desktop, implementing the same deskBackend
// contract so the cloud protocol, the lifecycle and the auth
// fencing are exercised end to end on machines with no desktop at
// all (including this build sandbox).
//
// The scene is generated: a gradient backdrop, a bright block
// that moves on every capture (a frame sequence therefore never
// repeats bytes), and one rectangle per launched "window" with a
// title bar, a deterministic colour and its typed content drawn
// as text-line bars. Input is real within the model: a press
// focuses the topmost window under the point, text lands in the
// focused window, Backspace trims it. Every input event is also
// recorded verbatim, in order, for tests to assert on.

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"sync"

	"relayn-mover/internal/config"
)

// platformDeskCapable: off Windows the synthetic backend is the
// desktop, so the capability is real within the model.
func platformDeskCapable() bool { return true }

func newDeskBackend(cfg config.Desk) deskBackend { return &fakeDeskBackend{cfg: cfg} }

// fakeWindow is one launched program in the synthetic scene.
type fakeWindow struct {
	info  deskWindowInfo
	color color.RGBA
	text  strings.Builder
}

// fakeDeskBackend is the synthetic deskBackend.
type fakeDeskBackend struct {
	cfg config.Desk

	// seedExplorer pre-places this many explorer.exe windows on Create,
	// modelling a persistent desk that already carries a shell when Open
	// arrives (the adopt-and-tidy path). Zero by default: a fresh desk.
	seedExplorer int

	mu      sync.Mutex
	created bool
	name    string
	size    deskSize
	seq     uint64
	windows []*fakeWindow
	inputs  []deskInputEvent
	nextID  int
	ptrX    int
	ptrY    int
}

func (b *fakeDeskBackend) Create(name string, size deskSize) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.created {
		return fmt.Errorf("synthetic desktop already created")
	}
	b.created = true
	b.name = name
	b.size = size
	b.seq = 0
	b.windows = nil
	b.inputs = nil
	for i := 0; i < b.seedExplorer; i++ {
		b.launchLocked("explorer.exe")
	}
	return nil
}

func (b *fakeDeskBackend) Destroy() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.created = false
	b.windows = nil
	return nil
}

func (b *fakeDeskBackend) CloseApps() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.windows = nil
	return nil
}

func (b *fakeDeskBackend) Launch(program string, args []string) (deskWindowInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.created {
		return deskWindowInfo{}, fmt.Errorf("no synthetic desktop")
	}
	return b.launchLocked(program), nil
}

// launchLocked places one synthetic window for program, caller holds b.mu.
func (b *fakeDeskBackend) launchLocked(program string) deskWindowInfo {
	b.nextID++
	h := fnv.New32a()
	_, _ = h.Write([]byte(program))
	sum := h.Sum32()
	win := &fakeWindow{
		color: color.RGBA{
			R: uint8(90 + sum%120), G: uint8(70 + (sum>>8)%110),
			B: uint8(110 + (sum>>16)%120), A: 255,
		},
	}
	off := (b.nextID - 1) * 36
	win.info = deskWindowInfo{
		ID:      fmt.Sprintf("win-%d", b.nextID),
		Program: program,
		Title:   program,
		X:       60 + off%(deskMax(1, b.size.W-420)),
		Y:       50 + off%(deskMax(1, b.size.H-320)),
		W:       380,
		H:       260,
	}
	b.focusLocked(win)
	b.windows = append(b.windows, win)
	return win.info
}

// existingShell lets Open adopt a shell already on the persistent desk.
// In the synthetic model an explorer.exe window is the shell, and each
// such window is also counted as a folder window already up.
func (b *fakeDeskBackend) existingShell() (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	shell := false
	folders := 0
	for _, w := range b.windows {
		if isExplorerProgram(w.info.Program) {
			shell = true
			folders++
		}
	}
	return shell, folders
}

// focusLocked raises win to the top and marks it focused.
func (b *fakeDeskBackend) focusLocked(win *fakeWindow) {
	for _, w := range b.windows {
		w.info.Focused = false
	}
	win.info.Focused = true
}

func (b *fakeDeskBackend) focusedLocked() *fakeWindow {
	for _, w := range b.windows {
		if w.info.Focused {
			return w
		}
	}
	if len(b.windows) > 0 {
		return b.windows[len(b.windows)-1]
	}
	return nil
}

func (b *fakeDeskBackend) Windows() []deskWindowInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.windowsLocked()
}

// windowsLocked is Windows for callers already holding b.mu
// (Capture above all: it renders and reports in one lock).
func (b *fakeDeskBackend) windowsLocked() []deskWindowInfo {
	out := []deskWindowInfo{}
	for _, w := range b.windows {
		info := w.info
		info.Text = w.text.String()
		out = append(out, info)
	}
	return out
}

// recordedInputs is the test window into the model: every event
// the backend received, in order.
func (b *fakeDeskBackend) recordedInputs() []deskInputEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]deskInputEvent{}, b.inputs...)
}

func (b *fakeDeskBackend) Input(ev deskInputEvent) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.created {
		return fmt.Errorf("no synthetic desktop")
	}
	b.inputs = append(b.inputs, ev)
	switch ev.Kind {
	case "move":
		b.ptrX, b.ptrY = ev.X, ev.Y
	case "down":
		b.ptrX, b.ptrY = ev.X, ev.Y
		// Focus the topmost window under the point.
		for i := len(b.windows) - 1; i >= 0; i-- {
			w := b.windows[i]
			if ev.X >= w.info.X && ev.X < w.info.X+w.info.W &&
				ev.Y >= w.info.Y && ev.Y < w.info.Y+w.info.H {
				b.focusLocked(w)
				// Raise it: move to the end (topmost last).
				b.windows = append(append([]*fakeWindow{}, b.windows[:i]...), b.windows[i+1:]...)
				b.windows = append(b.windows, w)
				break
			}
		}
	case "text":
		if w := b.focusedLocked(); w != nil {
			w.text.WriteString(ev.Text)
		}
	case "keydown":
		if ev.Key == "Backspace" {
			if w := b.focusedLocked(); w != nil {
				s := w.text.String()
				if s != "" {
					w.text.Reset()
					w.text.WriteString(s[:len(s)-1])
				}
			}
		}
	}
	return nil
}

// Capture renders the synthetic scene to a JPEG. The moving block
// advances on every capture, so consecutive frames always differ.
func (b *fakeDeskBackend) Capture(quality int) (deskFrame, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.created {
		return deskFrame{}, fmt.Errorf("no synthetic desktop")
	}
	if b.cfg.SimulateCaptureFailure {
		return deskFrame{}, fmt.Errorf("capture failed (simulated by config)")
	}
	b.seq++
	w, h := b.size.W, b.size.H
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	// Backdrop: a vertical burgundy-to-charcoal gradient (brand
	// colours, deliberately unlike any real desktop).
	for y := 0; y < h; y++ {
		t := float64(y) / float64(deskMax(1, h))
		c := color.RGBA{
			R: uint8(172 - 140*t), G: uint8(36 + 10*t), B: uint8(77 + 40*t), A: 255,
		}
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	// The moving element: a gold block travelling the top band.
	bx := int(b.seq*53) % deskMax(1, w-140)
	fillRect(img, bx, 18, 120, 54, color.RGBA{R: 201, G: 168, B: 76, A: 255})
	// Windows, bottom to top.
	for _, win := range b.windows {
		fillRect(img, win.info.X, win.info.Y, win.info.W, win.info.H, win.color)
		bar := win.color
		if win.info.Focused {
			bar = color.RGBA{R: 253, G: 249, B: 246, A: 255}
		}
		fillRect(img, win.info.X, win.info.Y, win.info.W, 22, bar)
		// Typed content as dark line bars on the window body: one
		// bar row per 24 characters, the width tracking the text
		// length, so a typed frame visibly changes.
		text := win.text.String()
		for i := 0; i < len(text); i += 24 {
			row := i / 24
			n := len(text) - i
			if n > 24 {
				n = 24
			}
			fillRect(img, win.info.X+12, win.info.Y+40+row*16, n*7, 8,
				color.RGBA{R: 26, G: 26, B: 26, A: 255})
		}
	}
	// The pointer: a small white cross at the last known point.
	fillRect(img, b.ptrX-1, b.ptrY-6, 3, 13, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	fillRect(img, b.ptrX-6, b.ptrY-1, 13, 3, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return deskFrame{}, err
	}
	return deskFrame{
		Seq: b.seq, W: w, H: h, JPEG: buf.Bytes(), Windows: b.windowsLocked(),
	}, nil
}

func fillRect(img *image.RGBA, x, y, w, h int, c color.RGBA) {
	b := img.Bounds()
	for yy := y; yy < y+h; yy++ {
		if yy < 0 || yy >= b.Dy() {
			continue
		}
		for xx := x; xx < x+w; xx++ {
			if xx < 0 || xx >= b.Dx() {
				continue
			}
			img.SetRGBA(xx, yy, c)
		}
	}
}

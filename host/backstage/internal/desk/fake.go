//go:build !windows

package desk

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
)

// Fake is the Linux/CI stand-in: a painted private desktop with
// a cursor that lives only inside this session. DefaultCursor
// reports a frozen OS cursor so tests can prove the product path
// never claims to move it.

type Fake struct {
	mu      sync.Mutex
	open    bool
	w, h    int
	seq     int
	cx, cy  int
	osX     int
	osY     int
	windows []string
}

func New() Session {
	return &Fake{osX: 40, osY: 50}
}

func (f *Fake) Open(width, height int, launch []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 800
	}
	f.open = true
	f.w, f.h = width, height
	f.cx, f.cy = width/2, height/2
	f.windows = append([]string{}, launch...)
	return nil
}

func (f *Fake) Capture() (Frame, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.open {
		return Frame{}, fmt.Errorf("no live backstage session")
	}
	img := image.NewRGBA(image.Rect(0, 0, f.w, f.h))
	for y := 0; y < f.h; y++ {
		for x := 0; x < f.w; x++ {
			img.Set(x, y, color.RGBA{R: 30, G: 24, B: 20, A: 255})
		}
	}
	for y := f.cy - 2; y <= f.cy+2; y++ {
		for x := f.cx - 2; x <= f.cx+2; x++ {
			if x >= 0 && y >= 0 && x < f.w && y < f.h {
				img.Set(x, y, color.RGBA{R: 240, G: 220, B: 80, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 60}); err != nil {
		return Frame{}, err
	}
	f.seq++
	return Frame{Seq: f.seq, Width: f.w, Height: f.h, JPEG: buf.Bytes()}, nil
}

func (f *Fake) Input(events []Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.open {
		return fmt.Errorf("no live backstage session")
	}
	for _, ev := range events {
		if ev.Kind == "move" || ev.Kind == "down" || ev.Kind == "up" {
			f.cx, f.cy = ev.X, ev.Y
		}
	}
	return nil
}

func (f *Fake) Launch(program string, args []string, elevated bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.open {
		return fmt.Errorf("no live backstage session")
	}
	name := program
	if elevated {
		name += " (elevated)"
	}
	f.windows = append(f.windows, name)
	return nil
}

func (f *Fake) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open = false
	return nil
}

func (f *Fake) DefaultCursor() (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.osX, f.osY, nil
}

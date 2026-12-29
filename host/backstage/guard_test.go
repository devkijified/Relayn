package backstage_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsDeskNeverTouchesDefaultGlass(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("internal", "desk", "desk_windows.go"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	for _, banned := range []string{
		"SwitchDesktop",
		"SendInput",
		"SetCursorPos",
		"OpenInputDesktop",
		"mouse_event",
	} {
		// Comments may name the banned APIs. The call form is Proc.Call
		// or a direct syscall wrapper. Refuse a NewProc bind, which is
		// how this codebase would actually invoke them.
		if strings.Contains(text, `NewProc("`+banned+`")`) {
			t.Errorf("desk_windows.go binds %s; backstage must not touch Default glass", banned)
		}
	}
	if !strings.Contains(text, `NewProc("PrintWindow")`) {
		t.Error("capture must use PrintWindow on the private desktop")
	}
	if !strings.Contains(text, `NewProc("PostMessageW")`) {
		t.Error("input must use PostMessage on the private desktop")
	}
	if !strings.Contains(text, `NewProc("SetThreadDesktop")`) {
		t.Error("the helper thread must attach to the private desktop")
	}
}

func TestViewLaneUntouchedByThisModule(t *testing.T) {
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if path == "guard_test.go" {
			return nil
		}
		if strings.Contains(string(raw), "view-input") {
			t.Errorf("%s mentions view-input; the watch lane has no input", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

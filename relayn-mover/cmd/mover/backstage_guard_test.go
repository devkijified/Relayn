package main

import (
	"os"
	"strings"
	"testing"
)

func TestBackstageHostSignsEveryControlCommand(t *testing.T) {
	src, err := os.ReadFile("backstage_host.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	if !strings.Contains(text, "verifyCommandSignature") {
		t.Fatal("backstage Host must verify the machine-secret signature")
	}
	if strings.Contains(text, "/api/headless/commands") {
		t.Fatal("backstage loop must not poll the live headless command queue")
	}
	if strings.Contains(text, "view-input") {
		t.Fatal("view lane must stay watch-only")
	}
}

func TestBackstagePlantDoesNotNameLiveHostPath(t *testing.T) {
	src, err := os.ReadFile("backstage_plant_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	if !strings.Contains(text, "HostBeta") {
		t.Fatal("beta plant must use the side-by-side HostBeta home")
	}
	if strings.Contains(text, `Relayn\\Host\\RelaynHost.exe`) {
		t.Fatal("beta plant must not write the live Host exe path")
	}
}

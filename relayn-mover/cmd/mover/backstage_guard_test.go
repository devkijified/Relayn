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

func TestBetaHostBuildBakesHostRole(t *testing.T) {
	src, err := os.ReadFile("baked_hostbeta.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	if !strings.Contains(text, `SetBuildDefaults("host"`) {
		t.Fatal("hostbuild must bake role=host so the binary is not the Mover")
	}
	if !strings.Contains(text, "betaHostBuild = true") {
		t.Fatal("hostbuild must mark the side-by-side BETA Host")
	}
	mainSrc, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mainSrc), "runBetaHostBare") {
		t.Fatal("BETA Host bare run must take the silent Host path, not the Mover UI")
	}
	hostSrc, err := os.ReadFile("backstage_host.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hostSrc), "https://relayn-beta.evanceo.online") {
		t.Fatal("BETA Host must bake the remote beta cloud URL")
	}
	if strings.Contains(string(hostSrc), "http://127.0.0.1:8788") {
		t.Fatal("BETA Host must not default to a same-laptop cloud")
	}
	if betaRefusesLive("https://relayn-beta.evanceo.online") {
		t.Fatal("remote beta cloud must be allowed")
	}
	if !betaRefusesLive("https://relayn.evanceo.online") {
		t.Fatal("live cloud must stay refused")
	}
}

func TestBetaDoubleClickPlantsHostBeta(t *testing.T) {
	bare, err := os.ReadFile("backstage_bare.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bare), "platformBetaSelfPlant") {
		t.Fatal("double-click must plant the BETA Host service")
	}
	elev, err := os.ReadFile("backstage_elevate_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(elev), "runas") {
		t.Fatal("unelevated double-click must use the one Windows Allow prompt")
	}
	plant, err := os.ReadFile("backstage_selfplant_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plant), "platformSelfPlant") {
		t.Fatal("BETA double-click must not call the live Host self-plant")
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

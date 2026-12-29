package main

// backstage_host.go: the signed backstage-* lane on the real Host
// desk machinery. This loop polls only the backstage command door,
// so a side-by-side beta plant cannot steal the live Host's Files,
// view, harvest, or desk commands.
//
// Every backstage command is signature-checked with the machine
// secret, including open, frame, input, launch, and end. The
// private desktop is the existing Background desk: PrintWindow
// capture and PostMessage input. view-* stays watch-only and is
// not handled here.

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"relayn-mover/internal/config"
)

const betaHostStampLabel = "BETA"

func runBackstageCommand(args []string) int {
	cfg := loadHeadlessConfig(args)
	cfg = applyBackstageBetaConfig(cfg)
	log.Printf("%s Host backstage loop starting (stamp %s, server %s)", betaHostStampLabel, buildStamp, cfg.Server.URL)
	return runBackstageLoop(cfg, nil)
}

const betaCloudURL = "https://relayn-beta.evanceo.online"

func applyBackstageBetaConfig(cfg config.Config) config.Config {
	// The planted BETA Host talks to the remote beta cloud.
	// A leftover localhost sidecar from an earlier plant must
	// not keep the laptop on 127.0.0.1.
	cfg.Server.URL = betaCloudURL
	if v := strings.TrimSpace(os.Getenv("RELAYN_SERVER_URL")); v != "" {
		cfg.Server.URL = v
	}
	if betaRefusesLive(cfg.Server.URL) {
		log.Printf("BETA Host refuses the live cloud %s", cfg.Server.URL)
		os.Exit(1)
	}
	return cfg
}

func betaRefusesLive(server string) bool {
	raw := strings.ToLower(strings.TrimSpace(server))
	raw = strings.TrimPrefix(raw, "https://")
	raw = strings.TrimPrefix(raw, "http://")
	host := raw
	if i := strings.IndexAny(host, "/:"); i >= 0 {
		host = host[:i]
	}
	// Exact live host only. relayn-beta.evanceo.online is the
	// allowed beta cloud and must not be treated as live.
	return host == "relayn.evanceo.online" || host == "www.relayn.evanceo.online"
}

func runBackstageLoop(cfg config.Config, stop <-chan struct{}) int {
	a := &app{cfg: cfg}
	r := newHLRunner(a)
	if err := loadBackstageIdentity(r); err != nil {
		log.Printf("backstage: %v", err)
		return 1
	}
	desk := r.desk
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	heart := time.NewTicker(5 * time.Second)
	defer heart.Stop()
	_ = backstageHeartbeat(r)
	for {
		select {
		case <-stop:
			if desk.Live() {
				desk.end("admin")
			}
			return 0
		case <-heart.C:
			if err := backstageHeartbeat(r); err != nil {
				log.Printf("backstage: heartbeat: %v", err)
			}
		case <-tick.C:
			cmds, err := pollBackstageCommands(r)
			if err != nil {
				log.Printf("backstage: poll: %v", err)
				continue
			}
			for _, cmd := range cmds {
				handleBackstageCommand(r, desk, cmd)
			}
			if desk.Live() {
				pushBackstageFrame(r, desk)
			}
		}
	}
}

func loadBackstageIdentity(r *hlRunner) error {
	for _, path := range backstageIdentityCandidates(r.a.cfg) {
		var st hlMachineState
		if err := loadJSON(path, &st); err == nil && st.MachineID != "" && st.Secret != "" {
			r.client.setCreds(st.MachineID, st.Secret)
			log.Printf("backstage: reused Host identity from %s (no re-enroll)", path)
			return nil
		}
	}
	return fmt.Errorf("no Host machine.json found; the beta Host reuses the live Host enrollment and will not mint a new secret")
}

func backstageIdentityCandidates(cfg config.Config) []string {
	var out []string
	if v := os.Getenv("RELAYN_DATA_DIR"); v != "" {
		out = append(out, filepath.Join(v, "machine.json"))
		out = append(out, filepath.Join(v, "headless", "machine.json"))
	}
	if cfg.App.DataDir != "" {
		out = append(out, filepath.Join(cfg.App.DataDir, "machine.json"))
	}
	if pd := os.Getenv("ProgramData"); pd != "" {
		out = append(out, filepath.Join(pd, "Relayn", "Host", "machine.json"))
		out = append(out, filepath.Join(pd, "Relayn", "Host", "headless", "machine.json"))
	}
	return out
}

func backstageHeartbeat(r *hlRunner) error {
	host, _ := os.Hostname()
	_, err := r.client.do("POST", "/api/backstage/heartbeat", map[string]any{
		"hostname": host,
		"runMode":  headlessRunMode,
		"build":    buildStamp,
		"label":    betaHostStampLabel,
	}, nil)
	return err
}

func pollBackstageCommands(r *hlRunner) ([]hlCommand, error) {
	var raw json.RawMessage
	_, err := r.client.do("GET", "/api/backstage/commands", nil, &raw)
	if err != nil {
		return nil, err
	}
	return parseCommandPoll(raw)
}

func postBackstageResult(r *hlRunner, id string, result any) {
	_, err := r.client.do("POST", "/api/backstage/commands/"+id+"/result", map[string]any{"result": result}, nil)
	if err != nil {
		log.Printf("backstage: result post for %s failed: %v", id, err)
	}
}

func handleBackstageCommand(r *hlRunner, desk *deskManager, cmd hlCommand) {
	if !verifyCommandSignature(r.client.secretValue(), cmd) {
		log.Printf("backstage: REFUSED %s %s: signature verification failed", cmd.Type, cmd.ID)
		postBackstageResult(r, cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: " + cmd.Type + " refused",
		})
		return
	}
	obj, err := cmd.payloadObj()
	if err != nil {
		postBackstageResult(r, cmd.ID, map[string]any{"error": err.Error()})
		return
	}
	switch cmd.Type {
	case "backstage-open":
		if !deskCapable(r.a.cfg) {
			postBackstageResult(r, cmd.ID, map[string]any{"error": "background desktop is not available on this machine"})
			return
		}
		size := deskSize{W: payloadInt(obj, "width"), H: payloadInt(obj, "height")}
		info, windows, err := desk.open(size, payloadStrings(obj, "launch"))
		if err != nil {
			postBackstageResult(r, cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		postBackstageResult(r, cmd.ID, map[string]any{
			"sessionId": info.SessionID, "state": "live", "openedAt": info.OpenedAt,
			"width": info.Width, "height": info.Height, "windows": windows,
			"label": betaHostStampLabel, "stamp": buildStamp,
		})
		log.Printf("backstage: session %s live", info.SessionID)
	case "backstage-frame":
		res, err := desk.frame()
		if err != nil {
			postBackstageResult(r, cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		postBackstageResult(r, cmd.ID, res)
	case "backstage-input":
		events, err := parseDeskEvents(obj)
		if err != nil {
			postBackstageResult(r, cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		applied, windows, err := desk.input(events)
		if err != nil {
			postBackstageResult(r, cmd.ID, map[string]any{"error": err.Error(), "applied": applied})
			return
		}
		postBackstageResult(r, cmd.ID, map[string]any{"applied": applied, "windows": windows})
	case "backstage-launch":
		win, windows, err := desk.launch(payloadString(obj, "program"), payloadStrings(obj, "args"))
		if err != nil {
			postBackstageResult(r, cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		postBackstageResult(r, cmd.ID, map[string]any{"window": win, "windows": windows})
	case "backstage-end":
		done, ok := desk.end("admin")
		if !ok {
			postBackstageResult(r, cmd.ID, map[string]any{"error": "no live backstage session on this machine"})
			return
		}
		postBackstageResult(r, cmd.ID, map[string]any{
			"sessionId": done.SessionID, "state": "ended", "endedBy": "admin",
			"endedAt": done.EndedAt, "framesServed": done.FramesServed,
		})
	case "backstage-signal":
		postBackstageResult(r, cmd.ID, map[string]any{"ok": true})
	default:
		postBackstageResult(r, cmd.ID, map[string]any{"error": "unknown backstage command type: " + cmd.Type})
	}
}

func pushBackstageFrame(r *hlRunner, desk *deskManager) {
	res, err := desk.frame()
	if err != nil {
		return
	}
	_, err = r.client.do("POST", "/api/backstage/frame", res, nil)
	if err != nil {
		log.Printf("backstage: frame push: %v", err)
	}
}

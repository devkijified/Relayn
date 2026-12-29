package main

// RelaynBackstage: SYSTEM helper for the private control lane.
//
//   relayn-backstage                 foreground loop (testing)
//   relayn-backstage plant-silent    one-shot SYSTEM plant
//   relayn-backstage service run     SCM entry
//   relayn-backstage service install|uninstall
//
// The helper connects OUT to the cloud, opens a private desktop,
// and never touches the Host Default glass. View-* remains
// watch-only and is not implemented here.

import (
	"encoding/base64"
	"log"
	"os"
	"time"

	"relayn-backstage/internal/cloud"
	"relayn-backstage/internal/desk"
	"relayn-backstage/internal/identity"
	"relayn-backstage/internal/rtc"
	"relayn-backstage/internal/service"
	"relayn-backstage/internal/sign"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "plant-silent", "--plant-silent", "--service-install":
			if err := service.Install(); err != nil {
				log.Printf("plant-silent failed: %v", err)
				os.Exit(1)
			}
			log.Printf("plant-silent: RelaynBackstage service is planted")
			return
		case "service":
			if len(os.Args) < 3 {
				log.Printf("usage: service install|uninstall|run")
				os.Exit(2)
			}
			switch os.Args[2] {
			case "install":
				if err := service.Install(); err != nil {
					log.Printf("service install: %v", err)
					os.Exit(1)
				}
			case "uninstall":
				if err := service.Uninstall(); err != nil {
					log.Printf("service uninstall: %v", err)
					os.Exit(1)
				}
			case "run":
				os.Exit(service.Run(runLoop))
			default:
				os.Exit(2)
			}
			return
		}
	}
	os.Exit(service.Run(runLoop))
}

func runLoop(stop <-chan struct{}) {
	id, err := identity.Load()
	if err != nil {
		log.Printf("backstage: %v", err)
		return
	}
	cli := cloud.New(id)
	session := desk.New()
	var live bool
	var peer *rtc.Session
	host, _ := os.Hostname()
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	heart := time.NewTicker(5 * time.Second)
	defer heart.Stop()
	_ = cli.Heartbeat(host, runMode())

	for {
		select {
		case <-stop:
			if live {
				_ = session.Close()
			}
			if peer != nil {
				_ = peer.Close()
			}
			return
		case <-heart.C:
			if err := cli.Heartbeat(host, runMode()); err != nil {
				log.Printf("backstage: heartbeat: %v", err)
			}
		case <-tick.C:
			cmds, err := cli.Poll()
			if err != nil {
				log.Printf("backstage: poll: %v", err)
				continue
			}
			for _, cmd := range cmds {
				handle(cli, session, &live, &peer, id.Secret, cmd)
			}
			if live {
				pushFrame(cli, session, peer)
			}
			pullSignals(cli, peer)
		}
	}
}

func handle(cli *cloud.Client, session desk.Session, live *bool, peer **rtc.Session, secret string, cmd cloud.Command) {
	if !sign.Verify(secret, cmd.ID, cmd.Type, cmd.Signature, cmd.Payload) {
		log.Printf("backstage: REFUSED %s %s: signature verification failed", cmd.Type, cmd.ID)
		_ = cli.PostResult(cmd.ID, map[string]any{
			"status": "refused",
			"error":  "signature verification failed: " + cmd.Type + " refused",
		})
		return
	}
	switch cmd.Type {
	case "backstage-open":
		beforeX, beforeY, _ := session.DefaultCursor()
		w, h := intNum(cmd.Payload["width"], 1280), intNum(cmd.Payload["height"], 800)
		launch := stringList(cmd.Payload["launch"])
		if err := session.Open(w, h, launch); err != nil {
			_ = cli.PostResult(cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		*live = true
		if p, err := rtc.New(func(kind string, payload any) {
			_ = cli.PostSignal(kind, payload)
		}); err == nil {
			*peer = p
			_ = p.Offer()
		} else {
			log.Printf("backstage: webrtc unavailable, cloud relay only: %v", err)
		}
		afterX, afterY, _ := session.DefaultCursor()
		_ = cli.PostResult(cmd.ID, map[string]any{
			"sessionId": cmd.ID,
			"state":     "live",
			"openedAt":  time.Now().UTC().Format(time.RFC3339),
			"width":     w,
			"height":    h,
			"defaultCursorBefore": map[string]int{"x": beforeX, "y": beforeY},
			"defaultCursorAfter":  map[string]int{"x": afterX, "y": afterY},
		})
		log.Printf("backstage: session live; Default cursor before=(%d,%d) after=(%d,%d)", beforeX, beforeY, afterX, afterY)
	case "backstage-frame":
		fr, err := session.Capture()
		if err != nil {
			_ = cli.PostResult(cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		_ = cli.PostResult(cmd.ID, frameMap(fr, session))
	case "backstage-input":
		beforeX, beforeY, _ := session.DefaultCursor()
		events := desk.ParseEvents(cmd.Payload)
		if err := session.Input(events); err != nil {
			_ = cli.PostResult(cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		afterX, afterY, _ := session.DefaultCursor()
		_ = cli.PostResult(cmd.ID, map[string]any{
			"applied": len(events),
			"defaultCursorBefore": map[string]int{"x": beforeX, "y": beforeY},
			"defaultCursorAfter":  map[string]int{"x": afterX, "y": afterY},
		})
	case "backstage-launch":
		prog, _ := cmd.Payload["program"].(string)
		elev, _ := cmd.Payload["elevated"].(bool)
		if err := session.Launch(prog, stringList(cmd.Payload["args"]), elev); err != nil {
			_ = cli.PostResult(cmd.ID, map[string]any{"error": err.Error()})
			return
		}
		_ = cli.PostResult(cmd.ID, map[string]any{"ok": true, "program": prog, "elevated": elev})
	case "backstage-end":
		if *peer != nil {
			_ = (*peer).Close()
			*peer = nil
		}
		_ = session.Close()
		*live = false
		_ = cli.PostResult(cmd.ID, map[string]any{"state": "ended", "endedBy": "admin"})
	case "backstage-signal":
		kind, _ := cmd.Payload["kind"].(string)
		if *peer != nil {
			if err := (*peer).HandleSignal(kind, cmd.Payload["payload"]); err != nil {
				log.Printf("backstage: signal %s: %v", kind, err)
			}
		}
		_ = cli.PostResult(cmd.ID, map[string]any{"ok": true})
	default:
		_ = cli.PostResult(cmd.ID, map[string]any{"error": "unknown backstage command"})
	}
}

func pushFrame(cli *cloud.Client, session desk.Session, peer *rtc.Session) {
	fr, err := session.Capture()
	if err != nil {
		return
	}
	body := frameMap(fr, session)
	_ = cli.PostFrame(body)
	if peer != nil {
		peer.SendFrame(body)
	}
}

func pullSignals(cli *cloud.Client, peer *rtc.Session) {
	if peer == nil {
		return
	}
	list, err := cli.TakeSignals()
	if err != nil {
		return
	}
	for _, s := range list {
		kind, _ := s["kind"].(string)
		_ = peer.HandleSignal(kind, s["payload"])
	}
}

func frameMap(fr desk.Frame, session desk.Session) map[string]any {
	x, y, _ := session.DefaultCursor()
	return map[string]any{
		"seq":     fr.Seq,
		"width":   fr.Width,
		"height":  fr.Height,
		"data":    base64.StdEncoding.EncodeToString(fr.JPEG),
		"cursorX": x,
		"cursorY": y,
	}
}

func intNum(v any, fallback int) int {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			return int(n)
		}
	}
	return fallback
}

func stringList(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func runMode() string {
	if len(os.Args) > 1 && os.Args[1] == "service" {
		return "service"
	}
	return "foreground"
}

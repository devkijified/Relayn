package rtc

// WebRTC data-channel session. Frames travel Host -> Viewer on
// "frames"; the Viewer may hint input on "input", but the Host
// applies input only from signed cloud commands. ICE uses public
// STUN; when hotspot NAT blocks ICE, the HTTPS frame mailbox
// remains the working path. Both sides connect outbound to the
// cloud for signaling, so the Host needs no inbound port.

import (
	"encoding/json"
	"log"
	"sync"

	"github.com/pion/webrtc/v3"
)

type Session struct {
	mu     sync.Mutex
	pc     *webrtc.PeerConnection
	frames *webrtc.DataChannel
	send   func(kind string, payload any)
}

func New(sendSignal func(kind string, payload any)) (*Session, error) {
	cfg := webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{{URLs: []string{"stun:stun.l.google.com:19302"}}},
	}
	pc, err := webrtc.NewPeerConnection(cfg)
	if err != nil {
		return nil, err
	}
	s := &Session{pc: pc, send: sendSignal}
	frames, err := pc.CreateDataChannel("frames", nil)
	if err != nil {
		pc.Close()
		return nil, err
	}
	s.frames = frames
	_, _ = pc.CreateDataChannel("input", nil)
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		sendSignal("ice", c.ToJSON())
	})
	return s, nil
}

func (s *Session) Offer() error {
	offer, err := s.pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	if err := s.pc.SetLocalDescription(offer); err != nil {
		return err
	}
	s.send("offer", s.pc.LocalDescription())
	return nil
}

func (s *Session) HandleSignal(kind string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	switch kind {
	case "answer":
		var desc webrtc.SessionDescription
		if err := json.Unmarshal(raw, &desc); err != nil {
			return err
		}
		return s.pc.SetRemoteDescription(desc)
	case "ice":
		var cand webrtc.ICECandidateInit
		if err := json.Unmarshal(raw, &cand); err != nil {
			return err
		}
		return s.pc.AddICECandidate(cand)
	case "bye":
		return s.Close()
	default:
		return nil
	}
}

func (s *Session) SendFrame(v any) {
	s.mu.Lock()
	ch := s.frames
	s.mu.Unlock()
	if ch == nil || ch.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	if err := ch.SendText(string(raw)); err != nil {
		log.Printf("backstage: webrtc frame send: %v", err)
	}
}

func (s *Session) Close() error {
	if s.pc != nil {
		return s.pc.Close()
	}
	return nil
}

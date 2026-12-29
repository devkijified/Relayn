package desk

// Private backstage desktop. Capture and input stay on this
// desktop only. The implementation never calls SwitchDesktop,
// SendInput, SetCursorPos or OpenInputDesktop: those APIs move
// the real OS cursor or the visible input desktop.

type Frame struct {
	Seq    int
	Width  int
	Height int
	JPEG   []byte
}

type Event struct {
	Kind   string  `json:"kind"`
	X      int     `json:"x"`
	Y      int     `json:"y"`
	Button string  `json:"button"`
	Delta  int     `json:"delta"`
	Key    string  `json:"key"`
	Text   string  `json:"text"`
}

type Session interface {
	Open(width, height int, launch []string) error
	Capture() (Frame, error)
	Input(events []Event) error
	Launch(program string, args []string, elevated bool) error
	Close() error
	DefaultCursor() (x, y int, err error)
}

func ParseEvents(payload map[string]any) []Event {
	raw, _ := payload["events"].([]any)
	out := make([]Event, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ev := Event{
			Kind:   str(m["kind"]),
			Button: str(m["button"]),
			Key:    str(m["key"]),
			Text:   str(m["text"]),
			X:      asInt(m["x"]),
			Y:      asInt(m["y"]),
			Delta:  asInt(m["delta"]),
		}
		if ev.Kind != "" {
			out = append(out, ev)
		}
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func asInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case jsonNumber:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}

type jsonNumber interface {
	Int64() (int64, error)
}

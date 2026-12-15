package video

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type Input struct {
	ClipboardID string `json:"clipboard_id,omitempty"`
	Kind        string `json:"kind"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	X           int    `json:"x,omitempty"`
	Y           int    `json:"y,omitempty"`
	X2          int    `json:"x2,omitempty"`
	Y2          int    `json:"y2,omitempty"`
	Text        string `json:"text,omitempty"`
}

func (i Input) Shortcut() bool {
	switch i.Kind {
	case "long_press", "recents", "volume_up", "volume_down", "rotate":
		return true
	}
	return false
}

func (i Input) Valid() bool {
	switch i.Kind {
	case "back", "home", "recents", "volume_up", "volume_down", "rotate":
		return true
	case "text":
		return len(i.Text) <= 200 && utf8.ValidString(i.Text) && strings.TrimSpace(i.Text) != "" &&
			strings.IndexFunc(i.Text, unicode.IsControl) == -1
	case "tap", "swipe", "long_press":
		if i.Width < 1 || i.Width > 8192 || i.Height < 1 || i.Height > 8192 ||
			i.X < 0 || i.X >= i.Width || i.Y < 0 || i.Y >= i.Height {
			return false
		}
		return i.Kind != "swipe" || (i.X2 >= 0 && i.X2 < i.Width && i.Y2 >= 0 && i.Y2 < i.Height)
	default:
		return false
	}
}

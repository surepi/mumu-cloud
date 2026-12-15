package video

import (
	"strings"
	"unicode/utf8"
)

// The JSON envelope may escape every byte as a six-character escape.
const ClipboardLimit = 16 * 1024
const ClipboardEnvelope = 6*ClipboardLimit + 1024

type ClipboardReply struct {
	ID    string `json:"clipboard_id"`
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

func ClipboardText(s string) bool {
	return len(s) > 0 && len(s) <= ClipboardLimit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func (i Input) ClipboardRequest() bool {
	return len(i.ClipboardID) == 32 && (i.Kind == "clipboard_get" && i.Text == "" || i.Kind == "clipboard_set" && ClipboardText(i.Text))
}

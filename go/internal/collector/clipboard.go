package collector

import (
	"encoding/binary"
	"io"
	"net"
	"time"

	"mumu-cloud/internal/video"
)

// scrcpy 3.3.4 has no request ID on GET_CLIPBOARD. Only one worker owns
// the socket. After a missing reply, wait for a SET acknowledgement barrier
// before accepting another untagged reply on this connection.
type clipboardControl struct {
	seq      uint64
	unsynced bool
	broken   bool
}

func (c *clipboardControl) exchange(conn net.Conn, event video.Input) video.ClipboardReply {
	result := video.ClipboardReply{ID: event.ClipboardID, Error: "unavailable"}
	if c.broken || !event.ClipboardRequest() {
		return result
	}
	if c.unsynced && event.Kind == "clipboard_get" {
		result.Error = "unsynced"
		return result
	}
	c.broken = true
	conn.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	defer conn.SetDeadline(time.Time{})
	if event.Kind == "clipboard_set" {
		c.seq++
		// Never inject a paste key. The user chooses where to paste.
		msg := make([]byte, 14+len(event.Text))
		msg[0] = 9
		binary.BigEndian.PutUint64(msg[1:], c.seq)
		binary.BigEndian.PutUint32(msg[10:], uint32(len(event.Text)))
		copy(msg[14:], event.Text)
		if _, err := conn.Write(msg); err != nil {
			return result
		}
		var typ [1]byte
		if _, err := io.ReadFull(conn, typ[:]); err != nil {
			return result
		}
		if typ[0] == 0 && c.unsynced {
			if _, ok := readClipboardText(conn); !ok {
				return result
			}
			if _, err := io.ReadFull(conn, typ[:]); err != nil {
				return result
			}
		}
		var ack [8]byte
		if typ[0] != 1 {
			return result
		}
		if _, err := io.ReadFull(conn, ack[:]); err != nil || binary.BigEndian.Uint64(ack[:]) != c.seq {
			return result
		}
		c.unsynced = false
		// An ACK means processed, not necessarily written. Read back for verification.
	}
	if _, err := conn.Write([]byte{8, 0}); err != nil {
		return result
	}
	var typ [1]byte
	if _, err := io.ReadFull(conn, typ[:]); err != nil {
		if e, ok := err.(net.Error); ok && e.Timeout() {
			c.broken = false
			c.unsynced = true
			result.Error = "empty"
		}
		return result
	}
	if typ[0] != 0 {
		return result
	}
	text, ok := readClipboardText(conn)
	if !ok {
		return result
	}
	c.broken = false
	if len(text) > video.ClipboardLimit {
		result.Error = "large"
		return result
	}
	if !video.ClipboardText(text) {
		result.Error = "empty"
		return result
	}
	if event.Kind == "clipboard_set" {
		if text != event.Text {
			return result
		}
	} else {
		result.Text = text
	}
	result.Error = ""
	return result
}

func readClipboardText(r io.Reader) (string, bool) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return "", false
	}
	n := binary.BigEndian.Uint32(size[:])
	if n > 1<<18-5 {
		return "", false
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return string(buf), err == nil
}

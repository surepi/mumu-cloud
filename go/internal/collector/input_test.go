package collector

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"mumu-cloud/internal/video"
)

func TestScrcpyInputsMatchPinnedLayout(t *testing.T) {
	event := video.Input{Kind: "tap", Width: 640, Height: 360, X: 498, Y: 267}
	if !event.Valid() {
		t.Fatal("valid coordinates rejected")
	}
	event.X2 = 641
	if (video.Input{Kind: "swipe", Width: 640, Height: 360, X: 498, Y: 267, X2: 641, Y2: 8}).Valid() {
		t.Fatal("out-of-bounds swipe accepted")
	}
	packet := scrcpyTouch(0, event, event.X, event.Y)
	if len(packet) != 32 || packet[0] != 2 || binary.BigEndian.Uint32(packet[10:]) != 498 ||
		binary.BigEndian.Uint16(packet[18:]) != 640 || binary.BigEndian.Uint16(packet[22:]) != 65535 {
		t.Fatalf("invalid scrcpy touch packet: % x", packet)
	}
	key := scrcpyKey(1, 4)
	if len(key) != 14 || key[1] != 1 || binary.BigEndian.Uint32(key[2:]) != 4 {
		t.Fatalf("invalid scrcpy key packet: % x", key)
	}
	text := scrcpyText("abc")
	if text[0] != 1 || binary.BigEndian.Uint32(text[1:]) != 3 || string(text[5:]) != "abc" {
		t.Fatalf("invalid scrcpy text packet: % x", text)
	}
}

func TestShortcutWire(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	b.SetDeadline(time.Now().Add(4 * time.Second))
	queue := make(chan video.Input, 1)
	defer close(queue)
	go writeScrcpyInputs(context.Background(), a, queue, nil)
	read := func(n int) []byte {
		t.Helper()
		data := make([]byte, n)
		if _, err := io.ReadFull(b, data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	for kind, key := range map[string]uint32{"recents": 187, "volume_up": 24, "volume_down": 25, "home": 3, "back": 4} {
		queue <- video.Input{Kind: kind}
		for action := range 2 {
			data := read(14)
			if data[0] != 0 || data[1] != byte(action) || binary.BigEndian.Uint32(data[2:]) != key {
				t.Fatal(kind, data)
			}
		}
	}
	queue <- video.Input{Kind: "rotate"}
	if read(1)[0] != 11 {
		t.Fatal("rotate")
	}
	queue <- video.Input{Kind: "long_press", Width: 720, Height: 400, X: 510, Y: 100}
	down := read(32)
	start := time.Now()
	up := read(32)
	if down[1] != 0 || up[1] != 1 || binary.BigEndian.Uint32(up[10:]) != 510 || binary.BigEndian.Uint16(up[22:]) != 0 || time.Since(start) < 600*time.Millisecond {
		t.Fatal("long press", down, up)
	}
}

func TestClipboardWire(t *testing.T) {
	const text = "测试\nSecond line\t🌙"
	const id = "0123456789abcdef0123456789abcdef"
	for _, mode := range []string{"get", "set", "mismatch", "late", "large", "wrong_ack"} {
		t.Run(mode, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			b.SetDeadline(time.Now().Add(3 * time.Second))
			c := clipboardControl{unsynced: mode == "late"}
			event := video.Input{Kind: "clipboard_get", ClipboardID: id}
			if mode != "get" && mode != "large" {
				event.Kind = "clipboard_set"
				event.Text = text
			}
			result := make(chan video.ClipboardReply, 1)
			go func() { result <- c.exchange(a, event) }()
			read := func(n int) []byte {
				buf := make([]byte, n)
				if _, err := io.ReadFull(b, buf); err != nil {
					t.Fatal(err)
				}
				return buf
			}
			respond := func(value string) {
				buf := make([]byte, 5+len(value))
				binary.BigEndian.PutUint32(buf[1:], uint32(len(value)))
				copy(buf[5:], value)
				if _, err := b.Write(buf); err != nil {
					t.Fatal(err)
				}
			}
			if event.Kind == "clipboard_set" {
				msg := read(14 + len(text))
				if msg[0] != 9 || msg[9] != 0 || binary.BigEndian.Uint32(msg[10:]) != uint32(len(text)) || string(msg[14:]) != text {
					t.Fatal("invalid set packet")
				}
				if mode == "late" {
					respond("stale")
				}
				ack := append([]byte{1}, msg[1:9]...)
				if mode == "wrong_ack" {
					ack[8]++
				}
				if _, err := b.Write(ack); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "wrong_ack" {
				if get := read(2); get[0] != 8 || get[1] != 0 {
					t.Fatal("invalid get packet")
				}
				switch mode {
				case "mismatch":
					respond("old")
				case "large":
					respond(strings.Repeat("a", video.ClipboardLimit+1))
				default:
					respond(text)
				}
			}
			got := <-result
			if got.ID != id {
				t.Fatal("wrong reply ID")
			}
			switch mode {
			case "get":
				if got.Error != "" || got.Text != text {
					t.Fatal("get failed")
				}
			case "set", "late":
				if got.Error != "" || got.Text != "" {
					t.Fatal("set failed")
				}
			default:
				if got.Error == "" || got.Text != "" {
					t.Fatal("invalid clipboard accepted")
				}
			}
		})
	}
}

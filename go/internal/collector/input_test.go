package collector

import (
	"encoding/binary"
	"testing"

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

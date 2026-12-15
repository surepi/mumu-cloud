package collector

import (
	"context"
	"encoding/binary"
	"net"
	"time"

	"mumu-cloud/internal/video"
)

func scrcpyTouch(action byte, event video.Input, x, y int) []byte {
	// scrcpy 3.3.4 inject-touch message. Pointer ID 0 represents a single finger.
	data := make([]byte, 32)
	data[0], data[1] = 2, action
	binary.BigEndian.PutUint32(data[10:], uint32(x))
	binary.BigEndian.PutUint32(data[14:], uint32(y))
	binary.BigEndian.PutUint16(data[18:], uint16(event.Width))
	binary.BigEndian.PutUint16(data[20:], uint16(event.Height))
	if action != 1 {
		binary.BigEndian.PutUint16(data[22:], 65535)
	}
	return data
}

func scrcpyKey(action byte, key uint32) []byte {
	data := make([]byte, 14)
	data[1] = action
	binary.BigEndian.PutUint32(data[2:], key)
	return data
}

func scrcpyText(text string) []byte {
	data := make([]byte, 5+len(text))
	data[0] = 1
	binary.BigEndian.PutUint32(data[1:], uint32(len(text)))
	copy(data[5:], text)
	return data
}

var androidKeys = map[string]uint32{"back": 4, "home": 3, "recents": 187, "volume_up": 24, "volume_down": 25}

func writeScrcpyInputs(ctx context.Context, conn net.Conn, queue <-chan video.Input, reply func(video.ClipboardReply)) {
	var clipboard clipboardControl
	defer conn.Close()
	write := func(data []byte) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
		written, err := conn.Write(data)
		return err == nil && written == len(data)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case event, open := <-queue:
			if !open || ctx.Err() != nil {
				return
			}
			if event.ClipboardRequest() && reply != nil {
				result := clipboard.exchange(conn, event)
				if ctx.Err() == nil {
					reply(result)
				}
				continue
			}
			if key, ok := androidKeys[event.Kind]; ok {
				if !write(scrcpyKey(0, key)) || !write(scrcpyKey(1, key)) {
					return
				}
				continue
			}
			switch event.Kind {
			case "rotate":
				// scrcpy 3.3.4 TYPE_ROTATE_DEVICE has no payload.
				if !write([]byte{11}) {
					return
				}
			case "long_press":
				if !write(scrcpyTouch(0, event, event.X, event.Y)) {
					return
				}
				select {
				case <-ctx.Done():
					_ = write(scrcpyTouch(1, event, event.X, event.Y))
					return
				case <-time.After(750 * time.Millisecond):
				}
				if !write(scrcpyTouch(1, event, event.X, event.Y)) {
					return
				}
			case "text":
				if !write(scrcpyText(event.Text)) {
					return
				}
			case "tap":
				if !write(scrcpyTouch(0, event, event.X, event.Y)) || !write(scrcpyTouch(1, event, event.X, event.Y)) {
					return
				}
			case "swipe":
				if !scrcpySwipe(ctx, write, event) {
					return
				}
			}
		}
	}
}

func scrcpySwipe(ctx context.Context, write func([]byte) bool, event video.Input) bool {
	if !write(scrcpyTouch(0, event, event.X, event.Y)) {
		return false
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	x, y := event.X, event.Y
	for step := 1; step <= 6; step++ {
		select {
		case <-ctx.Done():
			_ = write(scrcpyTouch(1, event, x, y))
			return false
		case <-ticker.C:
		}
		x = event.X + (event.X2-event.X)*step/6
		y = event.Y + (event.Y2-event.Y)*step/6
		if !write(scrcpyTouch(2, event, x, y)) {
			return false
		}
	}
	return write(scrcpyTouch(1, event, x, y))
}

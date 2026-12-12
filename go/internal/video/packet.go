package video

import (
	"encoding/binary"
	"fmt"
	"io"
)

const HeaderSize = 12
const MaxPayload = 1024 * 1024
const ConfigFlag byte = 0x80
const KeyFlag byte = 0x40

func payloadSize(header []byte) int {
	return int(binary.BigEndian.Uint32(header[8:12]))
}

func Valid(packet []byte) bool {
	return len(packet) > HeaderSize && len(packet) <= HeaderSize+MaxPayload &&
		payloadSize(packet) == len(packet)-HeaderSize
}

func Read(reader io.Reader) ([]byte, error) {
	var header [HeaderSize]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	size := payloadSize(header[:])
	if size < 1 || size > MaxPayload {
		return nil, fmt.Errorf("无效的视频包体积")
	}
	packet := make([]byte, HeaderSize+size)
	copy(packet, header[:])
	_, err := io.ReadFull(reader, packet[HeaderSize:])
	return packet, err
}

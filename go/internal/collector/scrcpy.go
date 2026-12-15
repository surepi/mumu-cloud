package collector

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mumu-cloud/internal/video"
)

const scrcpyVersion = "3.3.4"
const scrcpyDevicePath = "/data/local/tmp/mumu-cloud-scrcpy-3.3.4.jar"

func (m *MuMu) Start(ctx context.Context) error {
	if !filepath.IsAbs(m.cfg.ScrcpyServer) {
		return fmt.Errorf("请配置 scrcpy-server v%s 文件的绝对路径", scrcpyVersion)
	}
	if file, err := os.Stat(m.cfg.ScrcpyServer); err != nil || !file.Mode().IsRegular() {
		return fmt.Errorf("找不到 scrcpy-server v%s 文件", scrcpyVersion)
	}
	if err := m.ADB.Start(ctx); err != nil {
		return err
	}
	if err := m.loadManagedBindings(); err != nil {
		m.ADB.Close()
		return err
	}
	return nil
}

func (m *MuMu) CheckVideo(ctx context.Context, device Device) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	done := errors.New("已收到配置和关键帧")
	var configured bool
	err := m.StreamVideo(ctx, device, func(packet []byte) error {
		configured = configured || packet[0]&video.ConfigFlag != 0
		if configured && packet[0]&video.KeyFlag != 0 {
			return done
		}
		return nil
	})
	if err == done {
		return nil
	}
	return err
}

func (m *MuMu) StreamVideo(ctx context.Context, device Device, send func([]byte) error) error {
	return m.streamVideo(ctx, device, send, nil, nil)
}

func (m *MuMu) StreamInteractive(ctx context.Context, device Device, send func([]byte) error, inputs <-chan video.Input, reply func(video.ClipboardReply)) error {
	return m.streamVideo(ctx, device, send, inputs, reply)
}

func (m *MuMu) streamVideo(ctx context.Context, device Device, send func([]byte) error, inputs <-chan video.Input, reply func(video.ClipboardReply)) error {
	if err := m.verifyCaptureTarget(ctx, device); err != nil {
		return err
	}
	if _, err := m.command(ctx, 10*time.Second, "-s", device.Serial, "push", m.cfg.ScrcpyServer, scrcpyDevicePath); err != nil {
		return err
	}
	var seed [4]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return err
	}
	socketID := fmt.Sprintf("%08x", binary.BigEndian.Uint32(seed[:])&0x7fffffff)
	answer, err := m.command(ctx, 3*time.Second, "-s", device.Serial, "forward", "tcp:0", "localabstract:scrcpy_"+socketID)
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(strings.TrimSpace(string(answer)), 10, 16)
	if err != nil || port == 0 {
		return fmt.Errorf("ADB 返回了无效的视频转发端口")
	}
	portText := strconv.FormatUint(port, 10)
	defer func() {
		_, _ = m.command(context.Background(), 2*time.Second, "-s", device.Serial, "forward", "--remove", "tcp:"+portText)
	}()
	if err := m.verifyCaptureTarget(ctx, device); err != nil {
		return err
	}
	settings := m.ops.settings.Load()
	child, cancel := context.WithCancel(ctx)
	cmd := localCommand(child, m.cfg.ADBPath, "-s", device.Serial, "shell",
		"CLASSPATH="+scrcpyDevicePath, "app_process", "/", "com.genymobile.scrcpy.Server", scrcpyVersion,
		"scid="+socketID, "tunnel_forward=true", "audio=false", "control="+strconv.FormatBool(inputs != nil), "cleanup=false",
		"clipboard_autosync=false",
		"send_device_meta=false", "video_codec=h264", "max_size="+strconv.Itoa(settings.Size), "max_fps="+strconv.Itoa(settings.FPS), "video_bit_rate="+strconv.Itoa(settings.Bitrate*1000),
		"video_codec_options=i-frame-interval:int=1")
	cmd.Env, cmd.Stdout, cmd.Stderr = m.env, os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}
	finished := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(finished)
	}()
	defer func() {
		cancel()
		<-finished
	}()
	connection, err := dialScrcpy(ctx, portText, finished)
	if err != nil {
		return err
	}
	defer connection.Close()
	if inputs != nil {
		dialer := net.Dialer{Timeout: 3 * time.Second}
		control, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", portText))
		if err != nil {
			return fmt.Errorf("建立 scrcpy 控制通道: %w", err)
		}
		defer control.Close()
		inputCtx, endInput := context.WithCancel(ctx)
		defer endInput()
		go writeScrcpyInputs(inputCtx, control, inputs, reply)
	}
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	reader := bufio.NewReader(connection)
	_ = connection.SetReadDeadline(time.Now().Add(8 * time.Second))
	var codec [4]byte
	if _, err := io.ReadFull(reader, codec[:]); err != nil || string(codec[:]) != "h264" {
		return fmt.Errorf("scrcpy 未提供 H.264 视频，请核对服务端版本和 MuMu 编码器")
	}
	if _, err := io.CopyN(io.Discard, reader, 8); err != nil {
		return err
	}
	_ = connection.SetReadDeadline(time.Time{})
	for ctx.Err() == nil {
		packet, err := video.Read(reader)
		if err != nil {
			return err
		}
		if err := send(packet); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func dialScrcpy(ctx context.Context, port string, finished <-chan struct{}) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	retry := time.NewTicker(80 * time.Millisecond)
	defer retry.Stop()
	dialer := net.Dialer{Timeout: 350 * time.Millisecond}
	for {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
		if err == nil {
			_ = conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
			var ready [1]byte
			if _, err := io.ReadFull(conn, ready[:]); err == nil && ready[0] == 0 {
				return conn, nil
			}
			_ = conn.Close()
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("等待 scrcpy 视频连接: %w", ctx.Err())
		case <-finished:
			return nil, fmt.Errorf("scrcpy 编码进程已退出，请核对 MuMu 主机日志")
		case <-retry.C:
		}
	}
}

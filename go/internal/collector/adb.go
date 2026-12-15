package collector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/image/draw"
)

type Config struct {
	Mode            string            `json:"mode"`
	ServerURL       string            `json:"server_url"`
	AllowLocalHTTP  bool              `json:"allow_local_http"`
	Token           string            `json:"token"`
	ADBPath         string            `json:"adb_path"`
	ADBStateDir     string            `json:"adb_state_dir"`
	RemoteHost      string            `json:"remote_host"`
	RemoteInstances []RemoteInstance  `json:"remote_instances"`
	ManagerPath     string            `json:"manager_path"`
	ScrcpyServer    string            `json:"scrcpy_server"`
	LocalInstances  []LocalInstance   `json:"local_instances"`
	AutoDiscover    bool              `json:"auto_discover"`
	PowerControl    bool              `json:"power_control"`
	SyncRentalNames bool              `json:"sync_rental_names"`
	TenantPower     bool              `json:"tenant_power"`
	AutoShutdown    bool              `json:"auto_shutdown_on_expiry"`
	InputControl    bool              `json:"input_control"`
	MonitorHost     bool              `json:"monitor_host"`
	HostPower       bool              `json:"host_power_control"`
	Templates       map[string]string `json:"templates"`
	MaxParallel     int               `json:"max_parallel"`
	MaxWidth        int               `json:"max_width"`
	JPEGQuality     int               `json:"jpeg_quality"`
}

type RemoteInstance struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Index string `json:"index"`
	Port  int    `json:"port"`
}

type Device struct {
	ID              string `json:"id"`
	Index           string `json:"index"`
	Name            string `json:"name"`
	State           string `json:"state"`
	Serial          string `json:"serial"`
	localTitle      string
	bindingIdentity string
	autoDiscovered  bool
	fault           string
}

type ADB struct {
	ops             *operations
	cfg             Config
	env             []string
	devicesByConfig []Device
	finished        chan struct{}
	cancel          context.CancelFunc
	temp            string
	lock            *os.File
	nextConnect     map[string]time.Time
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
var decimal = regexp.MustCompile(`^[0-9]{1,32}$`)
var ErrADBExited = errors.New("独立 ADB 服务已退出")

func NewADB(cfg Config) (*ADB, error) {
	if cfg.Mode != "remote_adb" {
		return nil, fmt.Errorf("采集模式无效，请使用 remote_adb 或 local_mumu")
	}
	address, err := netip.ParseAddr(cfg.RemoteHost)
	if err != nil || !address.Is4() || address.IsMulticast() || address.IsUnspecified() {
		return nil, fmt.Errorf("remote_host 必须是核对过的 IPv4 地址")
	}
	if len(cfg.RemoteInstances) == 0 {
		return nil, fmt.Errorf("请配置已确认的 remote_instances")
	}
	adb, err := newADB(cfg)
	if err != nil {
		return nil, err
	}
	ids, indices, ports := map[string]bool{}, map[string]bool{}, map[int]bool{}
	for _, row := range cfg.RemoteInstances {
		name := strings.TrimSpace(row.Name)
		if !safeID.MatchString(row.ID) || !decimal.MatchString(row.Index) || name == "" || utf8.RuneCountInString(name) > 160 ||
			row.Port < 1 || row.Port > 65535 || ids[row.ID] || indices[row.Index] || ports[row.Port] {
			return nil, fmt.Errorf("远程清单有无效或重复的 ID、名称、编号或端口")
		}
		serial := netip.AddrPortFrom(address, uint16(row.Port)).String()
		adb.devicesByConfig = append(adb.devicesByConfig, Device{ID: row.ID, Index: row.Index, Name: name, State: "unknown", Serial: serial})
		ids[row.ID], indices[row.Index], ports[row.Port] = true, true, true
	}
	return adb, nil
}

func newADB(cfg Config) (*ADB, error) {
	if cfg.ADBPath == "" || !filepath.IsAbs(cfg.ADBStateDir) {
		return nil, fmt.Errorf("请配置 adb_path 和绝对 adb_state_dir")
	}
	if cfg.MaxWidth == 0 {
		cfg.MaxWidth = 720
	}
	if cfg.JPEGQuality == 0 {
		cfg.JPEGQuality = 78
	}
	if cfg.MaxWidth < 160 || cfg.MaxWidth > 1920 || cfg.JPEGQuality < 30 || cfg.JPEGQuality > 95 {
		return nil, fmt.Errorf("截图宽度或 JPEG 质量无效")
	}
	adb := &ADB{cfg: cfg, nextConnect: make(map[string]time.Time)}
	for _, setting := range os.Environ() {
		name, _, _ := strings.Cut(setting, "=")
		switch strings.ToUpper(name) {
		case "ADB_SERVER_SOCKET", "ANDROID_ADB_SERVER_ADDRESS", "ANDROID_ADB_SERVER_PORT",
			"ADB_VENDOR_KEYS", "ANDROID_SERIAL", "ADB_TRACE", "ADB_LOCAL_TRANSPORT_MAX_PORT", "ADB_MDNS_AUTO_CONNECT":
			continue
		}
		adb.env = append(adb.env, setting)
	}
	if cfg.Mode == "local_mumu" {
		adb.ops = newOperations(cfg.MaxParallel)
	}
	return adb, nil
}

func (adb *ADB) Start(ctx context.Context) error {
	if err := os.MkdirAll(adb.cfg.ADBStateDir, 0700); err != nil {
		return err
	}
	lockPath := filepath.Join(adb.cfg.ADBStateDir, "collector.lock")
	lock, err := lockFile(lockPath)
	if err != nil {
		return fmt.Errorf("打开采集锁 %s: %w", lockPath, err)
	}
	adb.lock = lock
	if adb.cfg.Mode == "local_mumu" {
		// Use ADB's default local 5037 socket. Some MuMu clients treat an
		// explicit 127.0.0.1 socket as remote and refuse to start the daemon.
		return nil
	}
	dir, err := os.MkdirTemp("", "mumu-go-adb-")
	if err != nil {
		adb.Close()
		return err
	}
	adb.temp = dir
	socket := filepath.Join(dir, "adb.sock")
	adb.env = append(adb.env, "ADB_SERVER_SOCKET=localfilesystem:"+socket, "ADB_LOCAL_TRANSPORT_MAX_PORT=5553", "ADB_MDNS_AUTO_CONNECT=0")
	child, cancel := context.WithCancel(ctx)
	adb.cancel = cancel
	adb.finished = make(chan struct{})
	cmd := exec.CommandContext(child, adb.cfg.ADBPath, "nodaemon", "server")
	cmd.Env, cmd.Stderr = adb.env, os.Stderr
	if err := cmd.Start(); err != nil {
		close(adb.finished)
		adb.Close()
		return err
	}
	go func() { _ = cmd.Wait(); close(adb.finished) }()
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(70 * time.Millisecond)
	defer ticker.Stop()
	for {
		connection, err := net.DialTimeout("unix", socket, 100*time.Millisecond)
		if err == nil {
			connection.Close()
			return nil
		}
		select {
		case <-adb.finished:
			adb.Close()
			return ErrADBExited
		case <-deadline.C:
			adb.Close()
			return fmt.Errorf("独立 ADB 服务未就绪")
		case <-ctx.Done():
			adb.Close()
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (adb *ADB) Close() {
	if adb.cancel != nil {
		adb.cancel()
		<-adb.finished
	}
	if adb.temp != "" {
		_ = os.RemoveAll(adb.temp)
	}
	if adb.lock != nil {
		_ = adb.lock.Close()
		adb.lock = nil
	}
}

func (adb *ADB) command(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	if adb.lock == nil {
		return nil, ErrADBExited
	}
	select {
	case <-adb.finished:
		return nil, ErrADBExited
	default:
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := localCommand(ctx, adb.cfg.ADBPath, args...)
	cmd.Env = adb.env
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		var failure *exec.ExitError
		if errors.As(err, &failure) {
			detail := []rune(strings.Join(strings.Fields(string(failure.Stderr)), " "))
			if len(detail) > 0 {
				return nil, fmt.Errorf("ADB %s 失败: %w (%s)", args[0], err, string(detail[:min(len(detail), 300)]))
			}
		}
		return nil, fmt.Errorf("ADB 命令执行失败: %w", err)
	}
	return data, nil
}

func (adb *ADB) devices(ctx context.Context) (map[string]string, error) {
	data, err := adb.command(ctx, 3*time.Second, "devices")
	if err != nil {
		return nil, err
	}
	devices := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			devices[fields[0]] = fields[1]
		}
	}
	return devices, nil
}

func (adb *ADB) Discover(ctx context.Context) ([]Device, error) {
	return adb.discover(ctx, adb.devicesByConfig)
}

func (adb *ADB) discover(ctx context.Context, configured []Device) ([]Device, error) {
	if adb.ops != nil {
		for _, d := range configured {
			if d.Serial == "" {
				delete(adb.ops.attempts, d.ID)
				delete(adb.nextConnect, d.ID)
			}
		}
	}
	connectable := false
	for _, device := range configured {
		if device.Serial != "" {
			connectable = true
			break
		}
	}
	if !connectable {
		return configured, nil
	}
	states, err := adb.devices(ctx)
	if err != nil && adb.cfg.Mode == "local_mumu" && ctx.Err() == nil && !errors.Is(err, ErrADBExited) && adb.ops.serverRetry(configured, time.Now()) {
		if _, startErr := adb.command(ctx, 3*time.Second, "start-server"); startErr != nil {
			if adb.ops != nil && adb.ops.serverAttempts == retryLimit {
				adb.ops.log("adb_limit", "")
			}
			return nil, errors.Join(err, startErr)
		}
		clear(adb.nextConnect)
		states, err = adb.devices(ctx)
		if err != nil && adb.ops != nil && adb.ops.serverAttempts == retryLimit {
			adb.ops.log("adb_limit", "")
		}
	}
	if err != nil {
		return nil, err
	}
	if adb.ops != nil && adb.ops.serverAttempts > 0 {
		adb.ops.serverAttempts = 0
		adb.ops.serverNext = time.Time{}
		adb.ops.log("adb_restored", "")
	}
	now := time.Now()
	toConnect := []Device{}
	for _, device := range configured {
		if device.Serial == "" {
			delete(adb.nextConnect, device.ID)
			continue
		}
		allowed := adb.ops.checkDevice(device, states[device.Serial])
		if states[device.Serial] == "device" {
			delete(adb.nextConnect, device.ID)
		} else if allowed && !adb.nextConnect[device.ID].After(now) {
			toConnect = append(toConnect, device)
		}
	}
	if len(toConnect) > 0 {
		sort.SliceStable(toConnect, func(i, j int) bool {
			return adb.nextConnect[toConnect[i].ID].Before(adb.nextConnect[toConnect[j].ID])
		})
		var workers sync.WaitGroup
		for _, device := range toConnect[:min(4, len(toConnect))] {
			delay := 10 * time.Second
			if adb.ops != nil {
				delay = interval << adb.ops.attempts[device.ID]
				adb.ops.attempts[device.ID]++
				adb.ops.log("device_retry", device.Index)
			}
			adb.nextConnect[device.ID] = now.Add(delay)
			workers.Add(1)
			go func() {
				defer workers.Done()
				if adb.cfg.Mode == "local_mumu" && states[device.Serial] == "offline" {
					_, _ = adb.command(ctx, time.Second, "disconnect", device.Serial)
				}
				_, _ = adb.command(ctx, 2500*time.Millisecond, "connect", device.Serial)
			}()
		}
		workers.Wait()
		states, err = adb.devices(ctx)
		if adb.ops != nil && err == nil {
			for _, d := range toConnect[:min(4, len(toConnect))] {
				if states[d.Serial] == "device" {
					adb.ops.checkDevice(d, "device")
				} else if adb.ops.attempts[d.ID] == retryLimit {
					adb.ops.log("device_limit", d.Index)
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}
	result := make([]Device, len(configured))
	for i, device := range configured {
		if device.Serial != "" {
			device.State = "unknown"
			if states[device.Serial] == "device" {
				device.State = "ready"
			}
		}
		result[i] = device
	}
	return result, nil
}

func (adb *ADB) Screenshot(ctx context.Context, device Device) ([]byte, error) {
	state, err := adb.command(ctx, 2*time.Second, "-s", device.Serial, "get-state")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(state)) != "device" {
		return nil, fmt.Errorf("ADB 实例当前不可用")
	}
	data, err := adb.command(ctx, 9*time.Second, "-s", device.Serial, "exec-out", "screencap", "-p")
	if err != nil {
		return nil, err
	}
	conf, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || conf.Width < 1 || conf.Height < 1 || int64(conf.Width)*int64(conf.Height) > 16_000_000 {
		return nil, fmt.Errorf("ADB 截图返回了无效的 PNG")
	}
	source, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("解码 ADB 截图: %w", err)
	}
	if conf.Width > adb.cfg.MaxWidth {
		height := max(1, (conf.Height*adb.cfg.MaxWidth+conf.Width/2)/conf.Width)
		target := image.NewRGBA(image.Rect(0, 0, adb.cfg.MaxWidth, height))
		draw.CatmullRom.Scale(target, target.Bounds(), source, source.Bounds(), draw.Over, nil)
		source = target
	}
	bounds := source.Bounds()
	if int64(bounds.Dx())*int64(bounds.Dy()) > 4_000_000 {
		return nil, fmt.Errorf("请减小截图最大宽度")
	}
	var buffer bytes.Buffer
	for quality := adb.cfg.JPEGQuality; quality >= 25; quality -= 10 {
		buffer.Reset()
		if err := jpeg.Encode(&buffer, source, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		if buffer.Len() <= 512*1024 {
			return buffer.Bytes(), nil
		}
	}
	return nil, fmt.Errorf("截图超过单帧体积限制")
}

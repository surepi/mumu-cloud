package collector

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"mumu-cloud/internal/hostops"
	"mumu-cloud/internal/rentalname"
	"mumu-cloud/internal/video"
)

const interval = 5 * time.Second
const Version = "go-0.8.3"

var credential = regexp.MustCompile(`^[A-Za-z0-9_-]{32,100}$`)
var ErrRevoked = errors.New("主机凭据已撤销或无效")
var errTaskEnded = errors.New("采集任务已结束")

type Source interface {
	Discover(context.Context) ([]Device, error)
	Screenshot(context.Context, Device) ([]byte, error)
}

type videoSource interface {
	StreamVideo(context.Context, Device, func([]byte) error) error
}

type interactiveVideoSource interface {
	StreamInteractive(context.Context, Device, func([]byte) error, <-chan video.Input, func(video.ClipboardReply)) error
}

type activeCapture struct {
	task, serial string
	cancel       context.CancelFunc
}

type transport struct {
	url    string
	token  string
	client *http.Client
}

type deviceReport struct {
	Fault          string `json:"fault,omitempty"`
	ID             string `json:"local_id"`
	Name           string `json:"name"`
	Index          string `json:"vm_index"`
	State          string `json:"state"`
	Capture        string `json:"capture_state"`
	AutoDiscovered bool   `json:"auto_discovered,omitempty"`
}

type assignment struct {
	Local        string `json:"local_id"`
	ID           string `json:"id"`
	Milliseconds int64  `json:"ttl_ms"`
}

type photoTask struct {
	id       string
	status   string
	detail   string
	sequence int64
	failures int
	deadline time.Time
	due      time.Time
}

type Runner struct {
	ops                    *operations
	paused                 map[string]bool
	lastCheck, checkFailed string
	source                 Source
	video                  videoSource
	interactive            interactiveVideoSource
	hostOps                hostOperator
	runHostOperations      bool
	power                  powerSource
	tenantPower            bool
	autoShutdown           bool
	mumuNames              rentalNameSource
	nameUpdates            chan rentalNameBatch
	transport              transport
	parallel               int
	runID                  string
	mu                     sync.Mutex
	devices                map[string]Device
	tasks                  map[string]*photoTask
	active                 map[string]activeCapture
	workers                sync.WaitGroup
}

func NewRunner(cfg Config, source Source) (*Runner, error) {
	base, err := url.Parse(strings.TrimRight(cfg.ServerURL, "/"))
	if err != nil || base.Hostname() == "" || base.Path != "" || base.RawQuery != "" || base.Fragment != "" || base.User != nil {
		return nil, fmt.Errorf("server_url 应为服务根地址")
	}
	local := base.Hostname() == "127.0.0.1" || base.Hostname() == "::1" || base.Hostname() == "localhost"
	if base.Scheme != "https" && !(base.Scheme == "http" && local && cfg.AllowLocalHTTP) {
		return nil, fmt.Errorf("采集端需要 HTTPS，本机 HTTP 需显式放行")
	}
	if !credential.MatchString(cfg.Token) {
		return nil, fmt.Errorf("请配置有效的主机令牌")
	}
	video, _ := source.(videoSource)
	var ops hostOperator
	if cfg.MonitorHost || cfg.HostPower || len(cfg.Templates) > 0 || cfg.AutoDiscover {
		var supported bool
		ops, supported = source.(hostOperator)
		if !supported {
			return nil, fmt.Errorf("主机采样、整机电源和模板需要 Windows 本机 MuMu 模式")
		}
	}
	var interactive interactiveVideoSource
	if cfg.InputControl {
		var supported bool
		interactive, supported = source.(interactiveVideoSource)
		if !supported {
			return nil, fmt.Errorf("input_control 需要 Windows 本机 MuMu 视频模式")
		}
	}
	var power powerSource
	if cfg.PowerControl {
		var supported bool
		power, supported = source.(powerSource)
		if !supported {
			return nil, fmt.Errorf("power_control 需要 Windows 本机 MuMu 模式")
		}
	}
	if (cfg.TenantPower || cfg.AutoShutdown) && power == nil {
		return nil, fmt.Errorf("tenant_power 和 auto_shutdown_on_expiry 需要启用 power_control")
	}
	var names rentalNameSource
	var nameUpdates chan rentalNameBatch
	if cfg.SyncRentalNames {
		var supported bool
		names, supported = source.(rentalNameSource)
		if !supported {
			return nil, fmt.Errorf("sync_rental_names 需要 Windows 本机 MuMu 模式")
		}
		nameUpdates = make(chan rentalNameBatch, 1)
	}
	if cfg.MaxParallel == 0 {
		cfg.MaxParallel = 2
		if video != nil {
			cfg.MaxParallel = 8
		}
	}
	if cfg.MaxParallel < 1 || cfg.MaxParallel > 32 {
		return nil, fmt.Errorf("max_parallel 应为 1 到 32")
	}
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var opsState *operations
	if m, ok := source.(*MuMu); ok {
		opsState = m.ops
		opsState.awaitingSync = true
	}
	return &Runner{ops: opsState,
		source: source, video: video, interactive: interactive, hostOps: ops, runHostOperations: cfg.HostPower || len(cfg.Templates) > 0 || cfg.AutoDiscover,
		power: power, mumuNames: names, nameUpdates: nameUpdates,
		tenantPower: cfg.TenantPower, autoShutdown: cfg.AutoShutdown,
		transport: transport{base.String(), cfg.Token, client},
		parallel:  cfg.MaxParallel, runID: hex.EncodeToString(value[:]),
		devices: map[string]Device{}, tasks: map[string]*photoTask{}, active: map[string]activeCapture{},
	}, nil
}

func (t transport) request(ctx context.Context, method, path string, data []byte, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, t.url+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.token)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	response, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case 401:
		return nil, ErrRevoked
	case 409:
		return nil, errTaskEnded
	case 200, 204:
		return io.ReadAll(io.LimitReader(response.Body, 1024*1024))
	default:
		return nil, fmt.Errorf("服务端返回 HTTP %d", response.StatusCode)
	}
}

func faultText(raw string) string {
	detail := []rune(strings.Join(strings.Fields(strings.ReplaceAll(raw, "\x00", " ")), " "))
	return string(detail[:min(240, len(detail))])
}

func (r *Runner) sync(ctx context.Context) error {
	found, err := r.source.Discover(ctx)
	if errors.Is(err, ErrADBExited) {
		return err
	}
	if err != nil {
		slog.Warn("实例发现失败", "error", err)
	}

	r.mu.Lock()
	r.devices = make(map[string]Device, len(found))
	var reports []deviceReport
	bindings := make(map[string]string, len(found))
	if err == nil {
		reports = make([]deviceReport, 0, len(found))
		for _, device := range found {
			r.devices[device.ID] = device
			if device.bindingIdentity != "" {
				bindings[device.ID] = device.bindingIdentity
			}
			capture := "idle"
			detail := device.fault
			if task := r.tasks[device.ID]; task != nil {
				capture = task.status
				if device.State == "ready" && capture == "error" {
					detail = task.detail
				}
			}
			reports = append(reports, deviceReport{
				ID: device.ID, Name: device.Name, Index: device.Index, State: device.State,
				Capture: capture, Fault: detail, AutoDiscovered: device.autoDiscovered,
			})
		}
	}
	r.mu.Unlock()

	var hostInfo hostops.Info
	if r.hostOps != nil {
		hostInfo = r.hostOps.hostInfo()
	}
	var events []hostops.Event
	if r.ops != nil {
		if (err != nil) != r.ops.scanFailed {
			r.ops.scanFailed = err != nil
			if err != nil {
				r.ops.log("scan_failed", "")
			} else {
				r.ops.log("scan_restored", "")
			}
		}
		if name, err := os.Hostname(); err == nil {
			hostInfo.DeviceName = hostops.DeviceName(name)
		}
		hostInfo.Clipboard = r.interactive != nil
		hostInfo.Shortcuts = r.interactive != nil
		hostInfo.Settings = r.ops.settings.Load()
		hostInfo.Rejected = r.ops.rejected
		events = r.ops.snapshot()
	}
	payload, err := json.Marshal(map[string]any{
		"events":        events,
		"manual_update": supportsUpdateTask, "check_failed": r.checkFailed, "run_id": r.runID, "version": Version, "instances": reports, "video": r.video != nil, "power_control": r.power != nil,
		"sync_rental_names": r.mumuNames != nil,
		"tenant_power":      r.tenantPower, "auto_shutdown": r.autoShutdown, "bindings": bindings,
		"input_control": r.interactive != nil,
		"host_ops":      hostInfo,
	})
	if err != nil {
		return err
	}
	start := time.Now()
	raw, err := r.transport.request(ctx, "POST", "/agent/v1/sync", payload, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}
	var result struct {
		Settings         *hostops.Settings  `json:"settings"`
		Paused           []string           `json:"paused"`
		Check            string             `json:"check_update"`
		Tasks            []assignment       `json:"tasks"`
		RentalNameEvents bool               `json:"rental_name_events"`
		RentalNames      []rentalname.Label `json:"rental_names"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return err
	}
	if supportsUpdateTask && result.Check != "" && result.Check != r.lastCheck {
		r.lastCheck, r.checkFailed = result.Check, ""
		if err := startUpdateTask(ctx); err != nil {
			r.checkFailed = result.Check
			slog.Warn("启动更新计划任务失败", "error", err)
		}
	}
	if r.mumuNames != nil {
		r.queueRentalNames(found, result.RentalNames, result.RentalNameEvents, start.Add(12*time.Second))
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ops != nil {
		r.ops.ack(events)
		r.ops.configure(result.Settings, result.Paused)
		r.parallel = r.ops.settings.Load().Parallel
		r.paused = r.ops.paused
	}
	now := time.Now()
	next := make(map[string]*photoTask, len(result.Tasks))
	for _, item := range result.Tasks {
		deadline := start.Add(time.Duration(min(item.Milliseconds, 10000)) * time.Millisecond)
		device, ok := r.devices[item.Local]
		if !ok || device.State != "ready" || !deadline.After(now) || len(item.ID) != 32 {
			continue
		}
		task := r.tasks[item.Local]
		if task == nil || task.id != item.ID {
			task = &photoTask{id: item.ID, status: "waiting", due: now}
		}
		task.deadline = deadline
		next[item.Local] = task
	}
	for key, task := range r.tasks {
		if next[key] != task {
			r.ops.log("stream_ended", r.devices[key].Index)
		}
	}
	r.tasks = next
	return nil
}

type outcome struct {
	device, task string
	err          error
}

func (r *Runner) schedule(ctx context.Context, results chan<- outcome, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, work := range r.active {
		task, device := r.tasks[key], r.devices[key]
		if task == nil || task.id != work.task || !task.deadline.After(now) ||
			device.State != "ready" || device.Serial != work.serial {
			work.cancel()
		}
	}
	slots := r.parallel - len(r.active)
	if slots <= 0 {
		return
	}
	ready := make([]string, 0, len(r.tasks))
	for key, task := range r.tasks {
		device := r.devices[key]
		if r.ops != nil && task.failures > 0 && (r.paused[key] || !r.ops.settings.Load().Recovery || task.failures > retryLimit) {
			continue
		}
		if _, busy := r.active[key]; !busy && device.State == "ready" && !task.due.After(now) && task.deadline.After(now) {
			ready = append(ready, key)
		}
	}
	sort.Slice(ready, func(i, j int) bool {
		a, b := r.tasks[ready[i]].due, r.tasks[ready[j]].due
		if a.Equal(b) {
			return ready[i] < ready[j]
		}
		return a.Before(b)
	})
	for _, key := range ready[:min(slots, len(ready))] {
		task := r.tasks[key]
		r.ops.log("stream_start", r.devices[key].Index)
		task.sequence++
		task.due = now.Add(interval)
		device, taskID, sequence := r.devices[key], task.id, task.sequence
		work, cancel := context.WithCancel(ctx)
		r.active[key] = activeCapture{taskID, device.Serial, cancel}
		r.workers.Add(1)
		go func() {
			defer r.workers.Done()
			defer cancel()
			var err error
			if r.video != nil {
				err = r.stream(work, device, taskID)
			} else {
				err = r.capture(work, device, taskID, sequence)
			}
			if work.Err() != nil {
				err = errTaskEnded
			}
			select {
			case results <- outcome{device.ID, taskID, err}:
			case <-ctx.Done():
			}
		}()
	}
}

func (r *Runner) stream(ctx context.Context, device Device, taskID string) error {
	path := "/agent/v1/instances/" + url.PathEscape(device.ID) + "/video"
	header := http.Header{
		"Authorization":  {"Bearer " + r.transport.token},
		"X-Capture-Task": {taskID},
	}
	conn, response, err := websocket.Dial(ctx, r.transport.url+path, &websocket.DialOptions{
		HTTPClient: r.transport.client, HTTPHeader: header,
	})
	if err != nil {
		if response != nil {
			switch response.StatusCode {
			case http.StatusUnauthorized:
				return ErrRevoked
			case http.StatusConflict:
				return errTaskEnded
			}
		}
		return err
	}
	defer conn.CloseNow()
	first := true
	send := func(packet []byte) error {
		write, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := conn.Write(write, websocket.MessageBinary, packet); err != nil {
			return err
		}
		if first && packet[0]&video.KeyFlag != 0 {
			first = false
			r.mu.Lock()
			if task := r.tasks[device.ID]; task != nil && task.id == taskID {
				if task.failures > 0 {
					r.ops.log("stream_restored", device.Index)
				} else {
					r.ops.log("stream_ready", device.Index)
				}
				task.status, task.failures = "capturing", 0
			}
			r.mu.Unlock()
		}
		return nil
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	inputs := make(chan video.Input, 1)
	conn.SetReadLimit(video.ClipboardEnvelope)
	reply := func(result video.ClipboardReply) {
		if ctx.Err() != nil {
			return
		}
		raw, _ := json.Marshal(result)
		write, done := context.WithTimeout(ctx, 2*time.Second)
		defer done()
		if err := conn.Write(write, websocket.MessageText, raw); err != nil {
			stop(err)
		}
	}
	go func() {
		for {
			kind, raw, err := conn.Read(ctx)
			if err != nil {
				if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
					stop(errTaskEnded)
				} else {
					stop(err)
				}
				return
			}
			var event video.Input
			if kind == websocket.MessageText && json.Unmarshal(raw, &event) == nil && (event.Valid() || event.ClipboardRequest()) {
				select {
				case inputs <- event:
				default:
					if event.ClipboardRequest() {
						reply(video.ClipboardReply{ID: event.ClipboardID, Error: "busy"})
					}
				}
			}
		}
	}()
	if r.interactive == nil {
		err = r.video.StreamVideo(ctx, device, send)
	} else {
		err = r.interactive.StreamInteractive(ctx, device, send, inputs, reply)
	}
	// Closing the scrcpy socket on cancellation may return net.ErrClosed.
	// Only an explicit normal close from the center ends the assignment.
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

func (r *Runner) capture(ctx context.Context, device Device, taskID string, sequence int64) error {
	frame, err := r.source.Screenshot(ctx, device)
	if err != nil {
		return err
	}
	r.mu.Lock()
	task, current := r.tasks[device.ID], r.devices[device.ID]
	active := task != nil && task.id == taskID && task.deadline.After(time.Now()) && current.State == "ready" && current.Serial == device.Serial
	r.mu.Unlock()
	if !active {
		return errTaskEnded
	}
	_, err = r.transport.request(ctx, "PUT", "/agent/v1/instances/"+url.PathEscape(device.ID)+"/frame", frame, map[string]string{
		"Content-Type": "image/jpeg", "X-Capture-Task": taskID, "X-Frame-Sequence": strconv.FormatInt(sequence, 10),
	})
	return err
}

func (r *Runner) finish(result outcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.active, result.device)
	task := r.tasks[result.device]
	if task == nil || task.id != result.task {
		return
	}
	switch {
	case result.err == nil:
		task.status, task.failures = "capturing", 0
	case errors.Is(result.err, errTaskEnded):
		task.status, task.failures = "waiting", 0
	default:
		slog.Warn("实例采集失败", "instance", result.device, "error", result.err)
		task.status = "error"
		task.detail = faultText(result.err.Error())
		task.failures++
		r.ops.log("stream_error", r.devices[result.device].Index)
		if task.failures > retryLimit || r.ops != nil && (!r.ops.settings.Load().Recovery || r.paused[result.device]) {
			r.ops.log("stream_limit", r.devices[result.device].Index)
		}
		delay := interval * (1 << min(task.failures-1, 3))
		task.due = time.Now().Add(min(delay, 30*time.Second))
	}
}

func (r *Runner) Run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer func() { cancel(); r.workers.Wait() }()
	if r.power != nil {
		r.workers.Add(1)
		go func() {
			defer r.workers.Done()
			r.runPower(ctx)
		}()
	}
	if r.runHostOperations {
		r.workers.Add(1)
		go func() {
			defer r.workers.Done()
			r.runHostJobs(ctx)
		}()
	}
	if r.mumuNames != nil {
		r.workers.Add(1)
		go func() {
			defer r.workers.Done()
			r.runRentalNames(ctx)
		}()
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	heartbeat := make(chan error, 1)
	results := make(chan outcome, r.parallel)
	var syncing bool
	var next time.Time
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			if !syncing && !now.Before(next) {
				syncing = true
				next = now.Add(interval)
				r.workers.Add(1)
				go func() { defer r.workers.Done(); heartbeat <- r.sync(ctx) }()
			}
			r.schedule(ctx, results, now)
		case err := <-heartbeat:
			syncing = false
			if errors.Is(err, ErrRevoked) || errors.Is(err, ErrADBExited) {
				return err
			}
			if err == nil {
				if failures > 0 {
					r.ops.log("sync_restored", "")
				}
				failures = 0
			} else {
				if failures == 0 {
					r.ops.log("sync_failed", "")
				}
				failures++
				next = time.Now().Add(min(interval*(1<<min(failures-1, 3)), 30*time.Second))
				slog.Warn("同步失败", "error", err)
			}
		case result := <-results:
			if errors.Is(result.err, ErrRevoked) || errors.Is(result.err, ErrADBExited) {
				return result.err
			}
			r.finish(result)
		}
	}
}

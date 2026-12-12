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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const interval = 5 * time.Second
const version = "go-0.1.0"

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
	ID      string `json:"local_id"`
	Name    string `json:"name"`
	Index   string `json:"vm_index"`
	State   string `json:"state"`
	Capture string `json:"capture_state"`
}

type assignment struct {
	Local        string `json:"local_id"`
	ID           string `json:"id"`
	Milliseconds int64  `json:"ttl_ms"`
}

type photoTask struct {
	id       string
	status   string
	sequence int64
	failures int
	deadline time.Time
	due      time.Time
}

type Runner struct {
	source    Source
	video     videoSource
	transport transport
	parallel  int
	runID     string
	mu        sync.Mutex
	devices   map[string]Device
	tasks     map[string]*photoTask
	active    map[string]activeCapture
	workers   sync.WaitGroup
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
	return &Runner{
		source: source, video: video, transport: transport{base.String(), cfg.Token, client},
		parallel: cfg.MaxParallel, runID: hex.EncodeToString(value[:]),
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
	if err == nil {
		reports = make([]deviceReport, 0, len(found))
		for _, device := range found {
			r.devices[device.ID] = device
			capture := "idle"
			if task := r.tasks[device.ID]; task != nil {
				capture = task.status
			}
			reports = append(reports, deviceReport{device.ID, device.Name, device.Index, device.State, capture})
		}
	}
	r.mu.Unlock()

	payload, err := json.Marshal(map[string]any{"run_id": r.runID, "version": version, "instances": reports, "video": r.video != nil})
	if err != nil {
		return err
	}
	start := time.Now()
	raw, err := r.transport.request(ctx, "POST", "/agent/v1/sync", payload, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}
	var result struct {
		Tasks []assignment `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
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
	ctx = conn.CloseRead(ctx)
	first := true
	return r.video.StreamVideo(ctx, device, func(packet []byte) error {
		write, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := conn.Write(write, websocket.MessageBinary, packet); err != nil {
			return err
		}
		if first {
			first = false
			r.mu.Lock()
			if task := r.tasks[device.ID]; task != nil && task.id == taskID {
				task.status, task.failures = "capturing", 0
			}
			r.mu.Unlock()
		}
		return nil
	})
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
		task.failures++
		delay := interval * (1 << min(task.failures-1, 3))
		task.due = time.Now().Add(min(delay, 30*time.Second))
	}
}

func (r *Runner) Run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer func() { cancel(); r.workers.Wait() }()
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
				failures = 0
			} else {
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

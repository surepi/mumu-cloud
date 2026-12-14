package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

var errMuMuIdentity = errors.New("MuMu 实例索引或创建时间已变化")

type powerSource interface {
	Power(context.Context, string, string) (status, detail string)
	powerBinding(string) string
}

func (m *MuMu) powerBinding(local string) string {
	binding, _ := m.lookupBinding(local)
	return binding.CreatedTimestamp
}

func (m *MuMu) Power(ctx context.Context, localID, action string) (string, string) {
	switch action {
	case "launch", "shutdown", "restart":
	default:
		return "failed", "不支持的实例操作"
	}
	binding, ok := m.lookupBinding(localID)
	if !ok {
		return "failed", "实例尚未在本机绑定"
	}
	before, err := m.boundInstance(ctx, binding)
	if err != nil {
		return "failed", err.Error()
	}
	if before.processStarted == nil {
		return "failed", "MuMuManager 未返回实例进程状态"
	}
	running := *before.processStarted
	if action == "shutdown" && !running {
		return "succeeded", "实例已关机"
	}
	if action == "launch" && running && before.androidStarted {
		return "succeeded", "Android 已启动"
	}
	if action == "restart" && !running {
		return "failed", "实例已关机，请启动实例"
	}

	var commandErr error
	if action != "launch" || !running {
		var raw []byte
		raw, commandErr = m.managerCommand(ctx, 20*time.Second, "control", "-v", binding.Index, action)
		if err := controlError(raw, binding.Index); err != nil {
			return "failed", err.Error()
		}
	}
	if commandErr != nil {
		// The launcher can lose its output after dispatching the operation.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var stopped bool
	for {
		current, err := m.boundInstance(ctx, binding)
		if errors.Is(err, errMuMuIdentity) {
			return "uncertain", err.Error()
		}
		if err == nil && current.processStarted != nil {
			stopped = stopped || !*current.processStarted
			switch {
			case action == "shutdown" && !*current.processStarted:
				return "succeeded", "MuMu 进程已停止"
			case action == "launch" && *current.processStarted && current.androidStarted:
				return "succeeded", "Android 已启动"
			case action == "restart" && *current.processStarted && current.androidStarted:
				if stopped || (before.headlessPID > 0 && current.headlessPID > 0 && current.headlessPID != before.headlessPID) {
					return "succeeded", "实例已重新启动"
				}
			}
		}
		select {
		case <-ctx.Done():
			if commandErr != nil {
				return "uncertain", commandErr.Error()
			}
			return "uncertain", "未能在时限内确认实例最终状态"
		case <-ticker.C:
		}
	}
}

func controlError(raw []byte, index string) error {
	var root map[string]json.RawMessage
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if json.Unmarshal(raw, &root) != nil {
		// Some MuMu builds return text. Completion still requires confirmed instance state.
		return nil
	}
	var top, instance struct {
		Code int `json:"error_code"`
	}
	_ = json.Unmarshal(raw, &top)
	_ = json.Unmarshal(root[index], &instance)
	code := top.Code
	if code == 0 {
		code = instance.Code
	}
	if code != 0 {
		return fmt.Errorf("MuMuManager 返回错误码 %d", code)
	}
	return nil
}

func (r *Runner) runPower(ctx context.Context) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	payload, _ := json.Marshal(map[string]string{"run_id": r.runID})
	headers := map[string]string{"Content-Type": "application/json"}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			start := time.Now()
			raw, err := r.transport.request(ctx, "POST", "/agent/v1/power/claim", payload, headers)
			switch {
			case errors.Is(err, ErrRevoked):
				return
			case errors.Is(err, errTaskEnded):
				continue
			case err != nil:
				if ctx.Err() == nil {
					slog.Warn("领取电源任务失败", "error", err)
				}
			case len(raw) > 0:
				r.executePower(ctx, start, raw, headers)
			}
		}
	}
}

func (r *Runner) executePower(ctx context.Context, claimed time.Time, raw []byte, headers map[string]string) {
	var task struct {
		ID      string `json:"id"`
		Local   string `json:"local_id"`
		Action  string `json:"action"`
		TTL     int64  `json:"ttl_ms"`
		Binding string `json:"binding_identity"`
	}
	if err := json.Unmarshal(raw, &task); err != nil || len(task.ID) != 32 || !safeID.MatchString(task.ID) ||
		!safeID.MatchString(task.Local) || task.TTL <= 9000 || task.TTL > 95000 {
		slog.Warn("服务端返回了无效的电源任务")
		return
	}
	deadline := claimed.Add(time.Duration(task.TTL) * time.Millisecond)
	work, cancel := context.WithDeadline(ctx, deadline.Add(-9*time.Second))
	status, detail := "failed", "任务领取超时"
	if task.Binding != "" && r.power.powerBinding(task.Local) != task.Binding {
		detail = "本机实例绑定已变化"
	} else if work.Err() == nil {
		status, detail = r.power.Power(work, task.Local, task.Action)
	}
	cancel()
	if value := []rune(detail); len(value) > 320 {
		detail = string(value[:320])
	}
	reply, _ := json.Marshal(map[string]string{"run_id": r.runID, "status": status, "detail": detail})
	upload, finish := context.WithDeadline(ctx, deadline)
	defer finish()
	for {
		_, err := r.transport.request(upload, "PUT", "/agent/v1/power/"+task.ID, reply, headers)
		if err == nil || errors.Is(err, ErrRevoked) || errors.Is(err, errTaskEnded) {
			return
		}
		select {
		case <-upload.Done():
			slog.Warn("电源任务回报未确认", "task", task.ID)
			return
		case <-time.After(time.Second):
		}
	}
}

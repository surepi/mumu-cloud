package collector

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"time"

	"mumu-cloud/internal/hostops"
)

type cpuTimes struct{ idle, total uint64 }

type hostOperator interface {
	hostInfo() hostops.Info
	hostJob(context.Context, hostops.Task) hostops.Result
}

func (m *MuMu) hostInfo() hostops.Info {
	info := hostops.Info{Power: m.cfg.HostPower, AutoDiscover: m.cfg.AutoDiscover}
	if zero, ok := m.lookupBinding("win-0"); ok && zero.Index == "0" {
		info.Templates = append(info.Templates, "clone-0-"+zero.CreatedTimestamp)
	}
	for alias := range m.cfg.Templates {
		info.Templates = append(info.Templates, alias)
	}
	sort.Strings(info.Templates)
	if m.cfg.MonitorHost {
		info.Metrics = m.readHostMetrics()
	}
	return info
}

func (m *MuMu) hostJob(ctx context.Context, task hostops.Task) hostops.Result {
	switch task.Kind {
	case "provision":
		return m.provision(ctx, task)
	case "shutdown", "restart":
		if !m.cfg.HostPower {
			return hostops.Result{Status: "failed", Detail: "本机未启用整机电源管理"}
		}
		if err := systemPower(ctx, task.Kind); err != nil {
			return hostops.Result{Status: "failed", Detail: err.Error()}
		}
		return hostops.Result{Status: "succeeded", Detail: "Windows 已接受电源操作，等待主机状态变化"}
	default:
		return hostops.Result{Status: "failed", Detail: "未知的主机操作"}
	}
}

func (r *Runner) runHostJobs(ctx context.Context) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	body, _ := json.Marshal(map[string]string{"run_id": r.runID})
	headers := map[string]string{"Content-Type": "application/json"}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			begin := time.Now()
			raw, err := r.transport.request(ctx, "POST", "/agent/v1/host-jobs/claim", body, headers)
			switch {
			case errors.Is(err, ErrRevoked):
				return
			case errors.Is(err, errTaskEnded):
				continue
			case err != nil && ctx.Err() == nil:
				slog.Warn("领取主机任务失败", "error", err)
			case len(raw) > 0:
				r.finishHostJob(ctx, begin, raw, headers)
			}
		}
	}
}

func (r *Runner) finishHostJob(ctx context.Context, claimed time.Time, raw []byte, headers map[string]string) {
	var task hostops.Task
	if json.Unmarshal(raw, &task) != nil || !isHostJobID(task.ID) || task.TTL <= 30000 || task.TTL > 240000 {
		slog.Warn("无效的主机任务")
		return
	}
	deadline := claimed.Add(time.Duration(task.TTL) * time.Millisecond)
	executeUntil := deadline.Add(-25 * time.Second)
	if task.Kind == "shutdown" || task.Kind == "restart" {
		executeUntil = claimed.Add(20 * time.Second)
	}
	work, cancel := context.WithDeadline(ctx, executeUntil)
	result := r.hostOps.hostJob(work, task)
	cancel()
	result.RunID = r.runID
	data, _ := json.Marshal(result)
	report, end := context.WithDeadline(ctx, deadline)
	defer end()
	for {
		_, err := r.transport.request(report, "PUT", "/agent/v1/host-jobs/"+task.ID, data, headers)
		if err == nil || errors.Is(err, ErrRevoked) {
			return
		}
		select {
		case <-report.Done():
			slog.Warn("主机任务回报未确认", "task", task.ID)
			return
		case <-time.After(time.Second):
		}
	}
}

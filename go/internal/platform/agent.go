package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"mumu-cloud/internal/hostops"
)

type reportedInstance struct {
	Fault          string `json:"fault,omitempty"`
	Local          string `json:"local_id"`
	Name           string `json:"name"`
	Index          string `json:"vm_index"`
	State          string `json:"state"`
	Capture        string `json:"capture_state"`
	AutoDiscovered bool   `json:"auto_discovered,omitempty"`
}
type report struct {
	Events       []hostops.Event    `json:"events"`
	ManualUpdate bool               `json:"manual_update"`
	CheckFailed  string             `json:"check_failed"`
	RunID        string             `json:"run_id"`
	Version      string             `json:"version"`
	Instances    []reportedInstance `json:"instances"`
	Video        bool               `json:"video"`
	Power        bool               `json:"power_control"`
	RentalNames  bool               `json:"sync_rental_names"`
	TenantPower  bool               `json:"tenant_power"`
	AutoShutdown bool               `json:"auto_shutdown"`
	Bindings     map[string]string  `json:"bindings"`
	Input        bool               `json:"input_control"`
	Ops          hostops.Info       `json:"host_ops"`
}
type hostIdentity struct {
	ID          string
	Seen        *time.Time
	DiscoveryOK bool
	RunID       *string
	Version     *string
	Power       bool
}

func (s *Server) authenticateHost(ctx context.Context, authorization string) (hostIdentity, error) {
	var host hostIdentity
	value, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok || !tokenPattern.MatchString(value) {
		return host, fail(401, "主机凭据无效")
	}
	err := s.db.QueryRow(ctx, `SELECT id,last_seen,discovery_ok,run_id,power_control,version FROM hosts WHERE token_hash=$1`, digest(value)).
		Scan(&host.ID, &host.Seen, &host.DiscoveryOK, &host.RunID, &host.Power, &host.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return host, fail(401, "主机凭据无效")
	}
	return host, err
}

func (s *Server) syncAgent(w http.ResponseWriter, r *http.Request) error {
	ctx, auth := r.Context(), r.Header.Get("Authorization")
	if _, err := s.authenticateHost(ctx, auth); err != nil {
		return err
	}
	var body report
	if err := readJSON(w, r, maxSyncBytes, &body); err != nil {
		return err
	}
	if !runIDPattern.MatchString(body.RunID) || !short(body.Version, 64) {
		return fail(422, "主机上报参数无效")
	}
	info, err := encodeHostInfo(body.Ops)
	if err != nil {
		return err
	}
	keys := make(map[string]bool, len(body.Instances))
	for index, item := range body.Instances {
		if !short(item.Local, 128) || !localID.MatchString(item.Local) || !short(item.Name, 160) || !short(item.Index, 32) || keys[item.Local] {
			return fail(422, "实例信息无效或重复")
		}
		if item.AutoDiscovered {
			stamp := body.Bindings[item.Local]
			if stamp == "" || strings.Trim(item.Index, "0123456789") != "" ||
				(len(item.Index) > 1 && item.Index[0] == '0') || item.Local != hostops.DiscoveredID(item.Index, stamp) {
				return fail(422, "自动发现实例标识无效")
			}
		}
		if len([]rune(item.Fault)) > 320 || strings.ContainsRune(item.Fault, 0) {
			return fail(422, "故障描述过长或无效")
		}
		switch item.State {
		case "ready", "starting", "stopped", "unknown":
		default:
			return fail(422, "实例状态无效")
		}
		switch item.Capture {
		case "":
			body.Instances[index].Capture = "idle"
		case "idle", "waiting", "capturing", "error":
		default:
			return fail(422, "采集状态无效")
		}
		keys[item.Local] = true
	}
	for local, identity := range body.Bindings {
		stamp, err := strconv.ParseInt(identity, 10, 64)
		if !keys[local] || err != nil || stamp <= 0 || strconv.FormatInt(stamp, 10) != identity {
			return fail(422, "实例创建时间无效")
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	host, err := s.authenticateHost(ctx, auth)
	if err != nil {
		return err
	}
	now := time.Now()
	online := host.Seen != nil && host.Seen.After(now.Add(-hostTTL))
	reset := !online || host.RunID == nil || *host.RunID != body.RunID
	type existing struct{ local, key string }
	var old []existing
	var enrolled []string
	var check string
	var desired *hostops.Settings
	var paused []string
	ready := make(map[string]bool)
	ids := make(map[string]string)
	if err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT local_id,id FROM instances WHERE host_id=$1`, host.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var record existing
			if err := rows.Scan(&record.local, &record.key); err != nil {
				return err
			}
			old = append(old, record)
			ids[record.local] = record.key
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `UPDATE hosts SET last_seen=$1,discovery_ok=$2,version=$3,run_id=$4,power_control=$5,
 version_changed_at=CASE WHEN version IS NOT NULL AND version<>$3 THEN $1 ELSE version_changed_at END,
 manual_update=$11,
 update_error=CASE WHEN update_request<>'' AND update_request=$12 THEN '启动 Windows 更新计划任务失败'
 WHEN version IS DISTINCT FROM $3 AND update_target=$3 THEN ''
 WHEN update_request<>'' AND update_requested_at<clock_timestamp()-interval '1 minute' THEN '未收到检查请求，请核对 Windows 更新任务'
 ELSE update_error END,
 update_request=CASE WHEN update_request=$12 OR update_requested_at<clock_timestamp()-interval '1 minute' THEN '' ELSE update_request END,
			tenant_power=$6,auto_shutdown=$7,input_control=$8,agent_info=$9::jsonb WHERE id=$10 RETURNING update_request,desired_settings`,
			now, body.Instances != nil, body.Version, body.RunID, body.Power, false, body.Power && body.AutoShutdown,
			body.Video && body.Input, info, host.ID, body.ManualUpdate, body.CheckFailed).Scan(&check, &desired); err != nil {
			return err
		}
		if err := recordEvents(ctx, tx, host.ID, body); err != nil {
			return err
		}
		if body.Ops.Settings != nil {
			err := tx.QueryRow(ctx, `SELECT ARRAY(SELECT i.local_id FROM instances i LEFT JOIN rental_pool p ON p.instance_id=i.id
 WHERE i.host_id=$1 AND (p.state='retired' OR EXISTS(SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL)))`, host.ID).Scan(&paused)
			if err != nil {
				return err
			}
		}
		if body.Instances == nil {
			return nil
		}
		var readyDiscovered []string
		for _, item := range body.Instances {
			key := ids[item.Local]
			if key == "" {
				key = id()
				ids[item.Local] = key
			}
			// Older Agents can report the local socket teardown after the last viewer left.
			if body.Video && item.State == "ready" && item.Capture == "error" &&
				strings.HasPrefix(item.Fault, "read tcp 127.0.0.1:") && strings.HasSuffix(item.Fault, ": use of closed network connection") {
				if task := s.run.captures[key]; task == nil || !task.issuedUntil.After(now) {
					item.Capture, item.Fault = "idle", ""
				}
			}
			kind, detail := instanceFault(item)
			if item.State == "unknown" && item.Fault == "" && strings.HasPrefix(body.Version, "go-0.6.") {
				kind, detail = "unknown", "旧版 Agent 未上报异常原因"
			}
			result, err := tx.Exec(ctx, `
                INSERT INTO instances(id,host_id,local_id,name,vm_index,state,capture_state,last_seen,binding_identity,auto_discovered,fault_kind,last_fault,fault_at)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8,NULLIF($9,''),$10,$11,$12,CASE WHEN $11<>'' THEN $8::timestamptz END)
				ON CONFLICT(host_id,local_id) DO UPDATE SET name=excluded.name,vm_index=excluded.vm_index,
				state=excluded.state,capture_state=excluded.capture_state,last_seen=excluded.last_seen,
				fault_kind=CASE WHEN excluded.fault_kind<>'' THEN excluded.fault_kind ELSE instances.fault_kind END,
 last_fault=CASE WHEN excluded.fault_kind<>'' THEN excluded.last_fault ELSE instances.last_fault END,
 fault_at=COALESCE(excluded.fault_at,instances.fault_at),
 recovered_at=CASE WHEN excluded.fault_kind<>'' THEN NULL
 WHEN instances.fault_at IS NOT NULL AND instances.recovered_at IS NULL AND excluded.state='ready'
 AND (instances.fault_kind<>'capture' OR excluded.capture_state='capturing') THEN excluded.last_seen
 ELSE instances.recovered_at END,
 binding_identity=excluded.binding_identity,auto_discovered=instances.auto_discovered OR excluded.auto_discovered
				WHERE NOT (instances.auto_discovered OR excluded.auto_discovered)
				OR (instances.vm_index=excluded.vm_index AND instances.binding_identity=excluded.binding_identity)`,
				key, host.ID, item.Local, item.Name, item.Index, item.State, item.Capture, now, body.Bindings[item.Local], item.AutoDiscovered, kind, detail)
			if err != nil {
				return err
			}
			if result.RowsAffected() != 1 {
				return fail(409, "自动发现实例与已有绑定冲突")
			}
			ready[item.Local] = item.State == "ready"
			if item.AutoDiscovered && ready[item.Local] {
				readyDiscovered = append(readyDiscovered, key)
			}
		}
		for _, item := range old {
			if !keys[item.local] {
				if _, err := tx.Exec(ctx, `UPDATE instances SET state='missing',capture_state='idle' WHERE id=$1 AND state<>'missing'`, item.key); err != nil {
					return err
				}
			}
		}
		if len(readyDiscovered) == 0 {
			return nil
		}
		rows, err = tx.Query(ctx, `
			WITH added AS (
				INSERT INTO rental_pool(instance_id,state)
				SELECT i.id,'available' FROM instances i JOIN hosts h ON h.id=i.host_id
				WHERE h.id=$1 AND h.auto_pool AND i.id=ANY($2::text[]) AND `+readySQL("$3")+`
				ON CONFLICT DO NOTHING RETURNING instance_id
			)
			INSERT INTO audit(occurred,actor,action,target)
			SELECT clock_timestamp(),'host:' || $1,'pool.auto_enrolled',instance_id FROM added
			RETURNING target`, host.ID, readyDiscovered, now.Add(-hostTTL))
		if err != nil {
			return err
		}
		enrolled, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		return err
	}

	s.run.prune(now)
	for _, device := range enrolled {
		s.endInstancePreviews(device)
	}
	modeChanged := s.run.videoHosts[host.ID] != body.Video
	if body.Video {
		s.run.videoHosts[host.ID] = true
	} else {
		delete(s.run.videoHosts, host.ID)
	}
	for _, item := range old {
		capture := s.run.captures[item.key]
		inputChanged := capture != nil && capture.video != nil && ((capture.video.inputs != nil) != body.Input || capture.video.shortcuts != (body.Input && body.Ops.Shortcuts) || capture.video.clipboard != (body.Input && body.Ops.Clipboard))
		if reset || modeChanged || inputChanged || !ready[item.local] {
			delete(s.run.captures, item.key)
		}
	}
	tasks := []assignment{}
	for _, item := range body.Instances {
		if !ready[item.Local] {
			continue
		}
		if result, ok := s.run.assign(ids[item.Local], item.Local, now); ok {
			capture := s.run.captures[ids[item.Local]]
			if body.Video && capture.video == nil {
				capture.video = &videoRelay{subscribers: make(map[string]chan []byte)}
				if body.Input {
					capture.video.shortcuts = body.Ops.Shortcuts
					capture.video.clipboard = body.Ops.Clipboard
					capture.video.inputs = make(chan previewInput, 8)
				}
			}
			tasks = append(tasks, result)
		}
	}
	response := map[string]any{"tasks": tasks}
	if body.Ops.Settings != nil {
		response["paused"] = paused
		if desired != nil && *desired != *body.Ops.Settings {
			response["settings"] = desired
		}
	}
	if body.ManualUpdate && check != "" {
		response["check_update"] = check
	}
	if body.RentalNames && body.Instances != nil {
		labels, err := s.rentalNames(ctx, host.ID, now)
		if err != nil {
			slog.Warn("读取实例租约名称失败", "error", err)
		} else {
			response["rental_names"] = labels
			response["rental_name_events"] = true
		}
	}
	writeJSON(w, 200, response)
	return nil
}

func encodeHostInfo(info hostops.Info) ([]byte, error) {
	info.DeviceName = hostops.DeviceName(info.DeviceName)
	if info.Settings != nil && !info.Settings.Valid() {
		return nil, fail(422, "采集参数错误")
	}
	if len(info.Templates) > 32 {
		return nil, fail(422, "模板数量超限")
	}
	seen := make(map[string]bool, len(info.Templates))
	for _, template := range info.Templates {
		if !short(template, 128) || !localID.MatchString(template) || seen[template] {
			return nil, fail(422, "模板别名无效")
		}
		seen[template] = true
	}
	if metric := info.Metrics; metric != nil {
		if (metric.CPU != nil && (*metric.CPU < 0 || *metric.CPU > 100)) ||
			metric.MemoryUsed > metric.MemoryTotal || metric.DiskUsed > metric.DiskTotal {
			return nil, fail(422, "主机资源数据无效")
		}
	}
	return json.Marshal(info)
}

func (s *Server) uploadCapture(ctx context.Context, auth, local, task string, now time.Time) (*capture, error) {
	host, err := s.authenticateHost(ctx, auth)
	if err != nil {
		return nil, err
	}
	if host.Seen == nil || !host.Seen.After(now.Add(-hostTTL)) || !host.DiscoveryOK {
		return nil, fail(409, "主机尚未同步")
	}
	var key, state string
	err = s.db.QueryRow(ctx, `SELECT id,state FROM instances WHERE host_id=$1 AND local_id=$2`, host.ID, local).Scan(&key, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail(404, "")
	}
	if err != nil {
		return nil, err
	}
	s.run.prune(now)
	capture := s.run.captures[key]
	if state != "ready" || capture == nil || capture.id != task || !capture.issuedUntil.After(now) {
		return nil, fail(409, "采集任务已结束")
	}
	return capture, nil
}

func checkJPEG(data []byte) bool {
	conf, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || conf.Width <= 0 || conf.Height <= 0 || int64(conf.Width)*int64(conf.Height) > 4_000_000 {
		return false
	}
	_, err = jpeg.Decode(bytes.NewReader(data))
	return err == nil
}

func (s *Server) uploadFrame(w http.ResponseWriter, r *http.Request) error {
	if contentType(r) != "image/jpeg" {
		return fail(415, "需要 JPEG 图片")
	}
	local, auth, task := r.PathValue("instance"), r.Header.Get("Authorization"), r.Header.Get("X-Capture-Task")
	sequence, err := strconv.ParseInt(r.Header.Get("X-Frame-Sequence"), 10, 64)
	if err != nil || sequence < 1 || sequence > 1<<53-1 || !runIDPattern.MatchString(task) {
		return fail(422, "任务或帧序号无效")
	}
	s.mu.Lock()
	capture, err := s.uploadCapture(r.Context(), auth, local, task, time.Now())
	var current int64
	if err == nil {
		if capture.video != nil {
			err = fail(409, "采集任务使用视频")
		} else {
			current = capture.sequence
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if sequence < current {
		return fail(409, "已有更新的帧")
	}
	if sequence == current {
		w.WriteHeader(204)
		return nil
	}
	data, err := body(w, r, maxFrameBytes)
	if err != nil {
		return err
	}
	if !checkJPEG(data) {
		return fail(415, "需要有效的 JPEG 图片")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	capture, err = s.uploadCapture(r.Context(), auth, local, task, now)
	if err != nil {
		return err
	}
	if sequence < capture.sequence {
		return fail(409, "已有更新的帧")
	}
	if sequence > capture.sequence {
		capture.sequence, capture.received, capture.frame = sequence, now, data
	}
	w.WriteHeader(204)
	return nil
}

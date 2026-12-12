package platform

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type reportedInstance struct {
	Local   string `json:"local_id"`
	Name    string `json:"name"`
	Index   string `json:"vm_index"`
	State   string `json:"state"`
	Capture string `json:"capture_state"`
}
type report struct {
	RunID     string             `json:"run_id"`
	Version   string             `json:"version"`
	Instances []reportedInstance `json:"instances"`
	Video     bool               `json:"video"`
}
type hostIdentity struct {
	ID          string
	Seen        *time.Time
	DiscoveryOK bool
	RunID       *string
}

func (s *Server) authenticateHost(ctx context.Context, authorization string) (hostIdentity, error) {
	var host hostIdentity
	value, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok || !tokenPattern.MatchString(value) {
		return host, fail(401, "主机凭据无效")
	}
	err := s.db.QueryRow(ctx, `SELECT id,last_seen,discovery_ok,run_id FROM hosts WHERE token_hash=$1`, digest(value)).
		Scan(&host.ID, &host.Seen, &host.DiscoveryOK, &host.RunID)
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
	keys := make(map[string]bool, len(body.Instances))
	for index, item := range body.Instances {
		if !short(item.Local, 128) || !localID.MatchString(item.Local) || !short(item.Name, 160) || !short(item.Index, 32) || keys[item.Local] {
			return fail(422, "实例信息无效或重复")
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
		if _, err := tx.Exec(ctx, `UPDATE hosts SET last_seen=$1,discovery_ok=$2,version=$3,run_id=$4 WHERE id=$5`,
			now, body.Instances != nil, body.Version, body.RunID, host.ID); err != nil {
			return err
		}
		if body.Instances == nil {
			return nil
		}
		for _, item := range body.Instances {
			key := ids[item.Local]
			if key == "" {
				key = id()
				ids[item.Local] = key
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO instances(id,host_id,local_id,name,vm_index,state,capture_state,last_seen) VALUES($1,$2,$3,$4,$5,$6,$7,$8)
				ON CONFLICT(host_id,local_id) DO UPDATE SET name=excluded.name,vm_index=excluded.vm_index,
				state=excluded.state,capture_state=excluded.capture_state,last_seen=excluded.last_seen`,
				key, host.ID, item.Local, item.Name, item.Index, item.State, item.Capture, now); err != nil {
				return err
			}
			ready[item.Local] = item.State == "ready"
		}
		for _, item := range old {
			if !keys[item.local] {
				if _, err := tx.Exec(ctx, `UPDATE instances SET state='missing',capture_state='idle' WHERE id=$1 AND state<>'missing'`, item.key); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}

	s.run.prune(now)
	modeChanged := s.run.videoHosts[host.ID] != body.Video
	if body.Video {
		s.run.videoHosts[host.ID] = true
	} else {
		delete(s.run.videoHosts, host.ID)
	}
	for _, item := range old {
		if reset || modeChanged || !ready[item.local] {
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
			}
			tasks = append(tasks, result)
		}
	}
	writeJSON(w, 200, map[string]any{"tasks": tasks})
	return nil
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

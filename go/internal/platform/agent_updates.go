package platform

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const maxAgentBinary = 64 * 1024 * 1024
const agentUpdateTTL = 90 * time.Second

var agentVersion = regexp.MustCompile(`^go-(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)

type agentUpdate struct {
	id      string
	expires time.Time
}

func (s *Server) ConfigureAgentReleases(dir string) error {
	if dir != "" && !filepath.IsAbs(dir) {
		return fmt.Errorf("MUMU_AGENT_RELEASE_DIR 需要绝对路径")
	}
	s.agentReleases = dir
	return nil
}

func (s *Server) agentUpdating(host string, now time.Time) bool {
	return s.agentUpdates[host].expires.After(now)
}

func (s *Server) agentRelease(w http.ResponseWriter, r *http.Request) error {
	host, err := s.authenticateHost(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		return err
	}
	if s.agentReleases == "" {
		w.WriteHeader(204)
		return nil
	}
	path := filepath.Join(s.agentReleases, "release.json")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		w.WriteHeader(204)
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 8192 {
		return fmt.Errorf("Windows Agent 更新清单文件无效")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec(r.Context(), `UPDATE hosts SET update_checked_at=clock_timestamp(),update_request='',
 update_error=CASE WHEN update_error IN ('启动 Windows 更新计划任务失败','未收到检查请求，请核对 Windows 更新任务') THEN '' ELSE update_error END WHERE id=$1`, host.ID); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_, err = w.Write(data)
	return err
}

func (s *Server) agentReleaseBinary(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.authenticateHost(r.Context(), r.Header.Get("Authorization")); err != nil {
		return err
	}
	version := r.PathValue("version")
	if s.agentReleases == "" || !agentVersion.MatchString(version) {
		return fail(404, "")
	}
	file, err := os.Open(filepath.Join(s.agentReleases, version+".exe"))
	if errors.Is(err, os.ErrNotExist) {
		return fail(404, "")
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxAgentBinary {
		return fail(404, "")
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
	return nil
}

func (s *Server) agentUpdateStatus(w http.ResponseWriter, r *http.Request) error {
	host, err := s.authenticateHost(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{
		"version": host.Version, "run_id": host.RunID, "discovery_ok": host.DiscoveryOK,
		"online": host.Seen != nil && host.Seen.After(time.Now().Add(-hostTTL)),
	})
	return nil
}

func (s *Server) claimAgentUpdate(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Current string `json:"current"`
		Target  string `json:"target"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !agentVersion.MatchString(body.Current) || !agentVersion.MatchString(body.Target) || body.Current == body.Target {
		return fail(422, "Agent 更新版本无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := r.Context()
	host, err := s.authenticateHost(ctx, r.Header.Get("Authorization"))
	if err != nil {
		return err
	}
	if s.agentReleases == "" {
		return fail(404, "")
	}
	now := time.Now()
	if host.Version == nil || *host.Version != body.Current || host.RunID == nil ||
		host.Seen == nil || !host.Seen.After(now.Add(-hostTTL)) || s.agentUpdating(host.ID, now) {
		return fail(409, "当前 Agent 不可更新")
	}
	s.run.prune(now)
	rows, err := s.db.Query(ctx, `SELECT id FROM instances WHERE host_id=$1`, host.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var instance string
		if err := rows.Scan(&instance); err != nil {
			return err
		}
		if len(s.run.viewers[instance]) > 0 {
			return fail(409, "仍有用户在观看")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var busy bool
	err = s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM host_jobs WHERE host_id=$1 AND status IN ('queued','running'))
		OR EXISTS (SELECT 1 FROM instance_power_tasks p JOIN instances i ON i.id=p.instance_id
			WHERE i.host_id=$1 AND p.status IN ('queued','running'))`, host.ID).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return fail(409, "仍有主机或实例任务")
	}
	for other, update := range s.agentUpdates {
		if !update.expires.After(now) {
			delete(s.agentUpdates, other)
		}
	}
	claim := agentUpdate{id: id(), expires: now.Add(agentUpdateTTL)}
	if _, err = s.db.Exec(ctx, `UPDATE hosts SET update_target=$2,update_started_at=clock_timestamp(),update_error='',update_request='' WHERE id=$1`, host.ID, body.Target); err != nil {
		return err
	}
	s.agentUpdates[host.ID] = claim
	writeJSON(w, 200, map[string]any{"id": claim.id, "run_id": host.RunID, "discovery_ok": host.DiscoveryOK})
	return nil
}

func (s *Server) finishAgentUpdate(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	host, err := s.authenticateHost(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		return err
	}
	if claim := s.agentUpdates[host.ID]; claim.id == r.PathValue("claim") {
		if _, err = s.db.Exec(r.Context(), `UPDATE hosts SET update_started_at=NULL,update_error=CASE WHEN version=update_target THEN '' ELSE '更新结束后未确认新版心跳，请检查是否回退' END WHERE id=$1`, host.ID); err != nil {
			return err
		}
		delete(s.agentUpdates, host.ID)
	}
	w.WriteHeader(204)
	return nil
}

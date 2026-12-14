package platform

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type updateDashboard struct {
	Latest             string     `json:"latest_version"`
	Manual             bool       `json:"manual_update"`
	Changed            *time.Time `json:"version_changed_at"`
	Checked            *time.Time `json:"update_checked_at"`
	State              string     `json:"update_state"`
	Detail             string     `json:"update_detail"`
	requested, started *time.Time
	request, target    string
}

// The Windows updater independently verifies the signature before installing.
func (s *Server) latestAgent() string {
	if s.agentReleases == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(s.agentReleases, "release.json"))
	var envelope struct{ Payload []byte }
	var release struct{ Version string }
	if err != nil || len(data) > 8192 || json.Unmarshal(data, &envelope) != nil || json.Unmarshal(envelope.Payload, &release) != nil || !agentVersion.MatchString(release.Version) {
		return ""
	}
	return release.Version
}

func newerAgent(target, current string) bool {
	if !agentVersion.MatchString(target) || !agentVersion.MatchString(current) {
		return false
	}
	a, b := strings.Split(target[3:], "."), strings.Split(current[3:], ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

func (u *updateDashboard) classify(version *string, now time.Time) {
	switch {
	case u.started != nil && now.Before(u.started.Add(agentUpdateTTL)):
		u.State = "updating"
	case u.request != "" && u.requested != nil:
		u.State = "checking"
		if now.Sub(*u.requested) > time.Minute {
			u.State = "failed"
			u.Detail = "未收到更新检查，请核对 Windows 更新任务"
		}
	case u.Latest == "" || version == nil || !agentVersion.MatchString(*version):
		u.State = "unknown"
	case u.Detail != "" && u.target == u.Latest:
		u.State = "failed"
	case *version == u.Latest:
		u.State = "current"
	case u.started != nil && u.target == u.Latest:
		u.State = "failed"
		u.Detail = "更新窗口已结束，未收到目标版本心跳"
	case newerAgent(u.Latest, *version):
		u.State = "pending"
	default:
		u.State = "ahead"
	}
	if u.State != "failed" {
		u.Detail = ""
	}
}

func (s *Server) requestAgentCheck(w http.ResponseWriter, r *http.Request) error {
	ctx, key := r.Context(), r.PathValue("host")
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		latest := s.latestAgent()
		if latest == "" {
			return fail(409, "没有可用的更新清单")
		}
		if s.agentUpdating(key, time.Now()) {
			return fail(409, "正在更新")
		}
		result, err := tx.Exec(ctx, `UPDATE hosts SET update_request=$2,update_requested_at=clock_timestamp(),update_target=$3,update_started_at=NULL,update_error=''
 WHERE id=$1 AND token_hash IS NOT NULL AND manual_update AND last_seen>$4
 AND (update_requested_at IS NULL OR update_requested_at<clock_timestamp()-interval '1 minute')
 AND (update_started_at IS NULL OR update_started_at<clock_timestamp()-interval '90 seconds')`, key, id(), latest, time.Now().Add(-hostTTL))
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "请检查主机在线状态和版本，每分钟只能请求一次")
		}
		return audit(ctx, tx, actor, "agent.check_requested", key)
	}, nil); err != nil {
		return err
	}
	w.WriteHeader(202)
	return nil
}

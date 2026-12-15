package platform

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"
)

// A missing sample cannot confirm recovery. Break pending streaks and retain
// already published alerts until a healthy observation arrives.
func (s *Server) checkAlerts(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `
 WITH sample AS MATERIALIZED (
 SELECT h.id host_id,h.token_hash IS NOT NULL enabled,
 h.last_seen IS NOT NULL AND h.last_seen>statement_timestamp()-$1::interval AS online,
 h.discovery_ok, h.maintenance_until>statement_timestamp() AS maintenance,
 (h.agent_info#>>'{metrics,disk_used}')::numeric used,
 (h.agent_info#>>'{metrics,disk_total}')::numeric total,
 d.server_errors,d.device_errors
 FROM hosts h
 LEFT JOIN LATERAL (
   SELECT string_agg(i.vm_index,', ' ORDER BY i.vm_index) FILTER(WHERE i.fault_kind='adb_server') server_errors,
          string_agg(i.vm_index,', ' ORDER BY i.vm_index) FILTER(WHERE i.fault_kind='adb_device') device_errors
   FROM instances i WHERE i.host_id=h.id AND i.state='unknown' AND i.recovered_at IS NULL
   AND NOT EXISTS(SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL)
   AND NOT EXISTS(SELECT 1 FROM rental_pool p WHERE p.instance_id=i.id AND p.state='retired')
 ) d ON true
 WHERE h.last_seen IS NOT NULL OR h.token_hash IS NULL
 ), observations AS MATERIALIZED (
 SELECT host_id,v.kind,v.affected,CASE WHEN NOT enabled THEN false WHEN maintenance THEN NULL ELSE v.bad END AS bad
 FROM sample CROSS JOIN LATERAL (VALUES
 ('offline', NOT online, ''),
 ('disk', CASE WHEN online AND total>0 THEN used>=total*0.90 END, round(used*100/nullif(total,0),1)::text||'%'),
 ('adb_server', CASE WHEN online AND discovery_ok THEN server_errors IS NOT NULL END,server_errors),
 ('adb_device', CASE WHEN online AND discovery_ok THEN device_errors IS NOT NULL END,device_errors)
 ) v(kind,bad,affected)
 ), dropped AS (
 DELETE FROM host_alerts a USING observations o WHERE a.host_id=o.host_id AND a.kind=o.kind
 AND a.notified_at IS NULL AND o.bad IS NOT TRUE
 ), recovered AS (
 UPDATE host_alerts a SET recovered_at=statement_timestamp() FROM observations o
 WHERE a.host_id=o.host_id AND a.kind=o.kind AND a.notified_at IS NOT NULL AND a.recovered_at IS NULL AND NOT o.bad
 )
 INSERT INTO host_alerts(host_id,kind,affected,started_at)
 SELECT host_id,kind,affected,statement_timestamp() FROM observations WHERE bad
 ON CONFLICT(host_id,kind) WHERE recovered_at IS NULL DO UPDATE SET
 affected=excluded.affected,
 started_at=CASE WHEN host_alerts.notified_at IS NULL AND host_alerts.sampled_at<statement_timestamp()-interval '25 seconds'
 THEN statement_timestamp() ELSE host_alerts.started_at END,
 sampled_at=statement_timestamp(),
 notified_at=COALESCE(host_alerts.notified_at,CASE WHEN host_alerts.sampled_at>=statement_timestamp()-interval '25 seconds' AND host_alerts.started_at<=statement_timestamp()-interval '60 seconds' THEN statement_timestamp() END)
 WHERE host_alerts.notified_at IS NULL OR host_alerts.affected<>excluded.affected`, hostTTL)
	return err
}

func (s *Server) monitorAlerts(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		check, cancel := context.WithTimeout(ctx, 4*time.Second)
		err := s.checkAlerts(check)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("检查主机告警失败", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type backupHealth struct {
	State   string    `json:"state"`
	Checked time.Time `json:"checked_at"`
}

func readBackupHealth(path string, now time.Time) *backupHealth {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	result := &backupHealth{State: "unknown"}
	if err != nil {
		return result
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return result
	}
	result.Checked = info.ModTime()
	var buf [64]byte
	n, _ := f.Read(buf[:])
	switch string(buf[:n]) {
	case "ok\n":
		result.State = "ok"
		if now.Sub(result.Checked) > 36*time.Hour {
			result.State = "overdue"
		}
	case "failed\n":
		result.State = "failed"
	}
	return result
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	var items json.RawMessage
	err := s.db.QueryRow(r.Context(), `
 WITH events AS NOT MATERIALIZED (
 SELECT a.id,`+displayHost+` AS host_name,a.kind,a.affected,a.started_at,a.notified_at,a.recovered_at
 FROM host_alerts a JOIN hosts h ON h.id=a.host_id WHERE a.notified_at IS NOT NULL AND h.token_hash IS NOT NULL AND h.last_seen IS NOT NULL
 ), recent AS (
 SELECT * FROM events WHERE recovered_at IS NOT NULL ORDER BY recovered_at DESC,id DESC LIMIT 20
 )
 SELECT COALESCE(json_agg(e ORDER BY e.recovered_at DESC NULLS FIRST,e.notified_at DESC,e.id DESC),'[]')
 FROM (SELECT * FROM events WHERE recovered_at IS NULL UNION ALL SELECT * FROM recent) e`).Scan(&items)
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"items": items, "backup": readBackupHealth("/var/lib/mumu-cloud-backup/status", time.Now())})
	return nil
}

package platform

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const powerQueueTTL = 30 * time.Second
const powerExecutionTTL = 95 * time.Second

func (s *Server) queuePower(w http.ResponseWriter, r *http.Request) error {
	return s.queuePowerFor(w, r, false)
}

func (s *Server) queueTenantPower(w http.ResponseWriter, r *http.Request) error {
	return s.queuePowerFor(w, r, true)
}

func (s *Server) queuePowerFor(w http.ResponseWriter, r *http.Request, tenant bool) error {
	var body struct {
		Action string `json:"action"`
		Batch  *struct {
			Rental  string `json:"rental_id"`
			Binding string `json:"binding_identity"`
		} `json:"batch"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	switch body.Action {
	case "launch", "shutdown", "restart":
	default:
		return fail(422, "实例电源操作无效")
	}
	if tenant && body.Action == "shutdown" {
		return fail(422, "租户可以启动或重启租用中的实例")
	}
	device, task := r.PathValue("instance"), id()
	ctx := r.Context()
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, err := s.identify(r, true, !tenant)
	if err != nil {
		return err
	}
	if tenant && actor.Role != "tenant" {
		return fail(403, "需要租户账号")
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var run, binding, rentalID *string
		source := "admin"
		if tenant {
			source = "tenant"
			err := tx.QueryRow(ctx, `SELECT id FROM rentals WHERE instance_id=$1 AND tenant_id=$2
				AND status='active' AND ends_at>clock_timestamp()`, device, actor.ID).Scan(&rentalID)
			if errors.Is(err, pgx.ErrNoRows) {
				return fail(404, "实例不可用")
			}
			if err != nil {
				return err
			}
		}
		var available bool
		var hostID string
		err := tx.QueryRow(ctx, `
			SELECT h.id,h.run_id,i.binding_identity,COALESCE(h.power_control AND h.discovery_ok AND h.token_hash IS NOT NULL
				AND h.last_seen>$2 AND i.state<>'missing' AND (NOT $3 OR (h.tenant_power AND i.binding_identity IS NOT NULL))
				AND NOT EXISTS(SELECT 1 FROM host_jobs j WHERE j.replacing_id=i.id AND j.status IN ('queued','running')), false)
			FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=$1 FOR UPDATE OF h`,
			device, time.Now().Add(-hostTTL), tenant).Scan(&hostID, &run, &binding, &available)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "实例不可用")
		}
		if err != nil {
			return err
		}
		if !available || run == nil {
			return fail(409, "实例未启用电源管理或 Agent 离线")
		}
		if s.agentUpdating(hostID, time.Now()) {
			return fail(409, "Agent 正在更新，请稍后重试")
		}
		var batchRental *string
		if body.Batch != nil {
			batchRental = &body.Batch.Rental
			if tenant || binding == nil || *binding != body.Batch.Binding {
				return fail(409, "实例绑定已改变")
			}
			var eligible bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM instances i JOIN hosts h ON h.id=i.host_id
 LEFT JOIN rental_pool p ON p.instance_id=i.id LEFT JOIN rentals r ON r.instance_id=i.id AND r.status='active'
 WHERE i.id=$1 AND (h.template_identity IS NULL OR i.vm_index<>'0')
 AND COALESCE(r.id,'')=$2 AND COALESCE(p.state,'')<>'retired'
 AND NOT EXISTS(SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL)
 AND NOT EXISTS(SELECT 1 FROM host_jobs j WHERE j.host_id=h.id AND j.status IN ('queued','running'))
 AND (($3='launch' AND i.state='stopped') OR ($3<>'launch' AND i.state IN ('ready','unknown'))))`, device, body.Batch.Rental, body.Action).Scan(&eligible)
			if err != nil {
				return err
			}
			if !eligible {
				return fail(409, "设备、租约或维护状态已改变，请重新核对")
			}
		}
		inserted, err := tx.Exec(ctx, `
			INSERT INTO instance_power_tasks(id,instance_id,run_id,action,status,source,rental_id,binding_identity,batch_rental)
			VALUES($1,$2,$3,$4,'queued',$5,$6,$7,$8) ON CONFLICT DO NOTHING`,
			task, device, *run, body.Action, source, rentalID, binding, batchRental)
		if err != nil {
			return err
		}
		if inserted.RowsAffected() != 1 {
			return fail(409, "该实例已有电源操作在处理")
		}
		return audit(ctx, tx, actor, "power."+body.Action+".queued", device+"/"+task)
	})
	if err != nil {
		return err
	}
	writeJSON(w, 202, map[string]string{"id": task, "status": "queued"})
	return nil
}

func (s *Server) powerHost(r *http.Request, run string) (hostIdentity, error) {
	if !runIDPattern.MatchString(run) {
		return hostIdentity{}, fail(422, "Agent 进程标识无效")
	}
	host, err := s.authenticateHost(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		return host, err
	}
	if !host.Power || host.RunID == nil || *host.RunID != run {
		return host, fail(409, "当前 Agent 进程未启用电源管理")
	}
	return host, nil
}

func (s *Server) claimPower(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		RunID string `json:"run_id"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	host, err := s.powerHost(r, body.RunID)
	if err != nil {
		return err
	}
	now := time.Now()
	if s.agentUpdating(host.ID, now) {
		w.WriteHeader(204)
		return nil
	}
	if host.Seen == nil || !host.Seen.After(now.Add(-hostTTL)) || !host.DiscoveryOK {
		return fail(409, "请先同步当前实例状态")
	}
	var task, local, action string
	var binding *string
	err = s.db.QueryRow(r.Context(), `
		WITH candidate AS (
			SELECT t.id,i.local_id FROM instance_power_tasks t JOIN instances i ON i.id=t.instance_id
			JOIN hosts h ON h.id=i.host_id LEFT JOIN rentals r ON r.id=t.rental_id
			WHERE i.host_id=$1 AND i.state<>'missing' AND t.status='queued'
			AND (t.binding_identity IS NULL OR t.binding_identity=i.binding_identity)
 AND (t.batch_rental IS NULL OR (
  t.batch_rental=COALESCE((SELECT id FROM rentals WHERE instance_id=i.id AND status='active' AND ends_at>clock_timestamp()),'')
  AND NOT EXISTS(SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL)
  AND NOT EXISTS(SELECT 1 FROM rental_pool p WHERE p.instance_id=i.id AND p.state='retired')
  AND (h.template_identity IS NULL OR i.vm_index<>'0')
  AND ((t.action='launch' AND i.state='stopped') OR (t.action<>'launch' AND i.state IN ('ready','unknown')))))
			AND ((t.source='admin' AND t.run_id=$2 AND t.requested_at>$3)
			  OR (t.source='tenant' AND t.run_id=$2 AND t.requested_at>$3 AND h.tenant_power
			    AND r.status='active' AND r.ends_at>clock_timestamp())
			  OR (t.source='expiry' AND h.auto_shutdown AND r.status='expired'
			    AND EXISTS(SELECT 1 FROM rental_pool p WHERE p.instance_id=i.id AND p.state='cleaning')
			    AND NOT EXISTS(SELECT 1 FROM rentals n WHERE n.instance_id=i.id AND (n.starts_at,n.id)>(r.starts_at,r.id))))
			ORDER BY t.requested_at,t.id FOR UPDATE OF t SKIP LOCKED LIMIT 1
		)
		UPDATE instance_power_tasks t SET status='running',claimed_at=clock_timestamp(),run_id=$2
		FROM candidate c WHERE t.id=c.id RETURNING t.id,c.local_id,t.action,t.binding_identity`,
		host.ID, body.RunID, now.Add(-powerQueueTTL)).Scan(&task, &local, &action, &binding)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(204)
		return nil
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"id": task, "local_id": local, "action": action, "binding_identity": binding,
		"ttl_ms": powerExecutionTTL.Milliseconds()})
	return nil
}

func (s *Server) finishPower(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		RunID  string `json:"run_id"`
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	body.Detail = strings.TrimSpace(body.Detail)
	switch body.Status {
	case "succeeded", "failed", "uncertain":
	default:
		return fail(422, "电源操作结果无效")
	}
	task := r.PathValue("task")
	if !runIDPattern.MatchString(task) || len([]rune(body.Detail)) > 320 {
		return fail(422, "电源操作结果无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	host, err := s.powerHost(r, body.RunID)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var status, detail, action, device string
		var claimed *time.Time
		err := tx.QueryRow(ctx, `
			SELECT t.status,t.detail,t.action,t.instance_id,t.claimed_at
			FROM instance_power_tasks t JOIN instances i ON i.id=t.instance_id
			WHERE t.id=$1 AND i.host_id=$2 AND t.run_id=$3 FOR UPDATE OF t`,
			task, host.ID, body.RunID).Scan(&status, &detail, &action, &device, &claimed)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "电源任务不存在")
		}
		if err != nil {
			return err
		}
		if status == body.Status && detail == body.Detail {
			return nil
		}
		if status != "running" || claimed == nil || time.Since(*claimed) >= powerExecutionTTL {
			return fail(409, "电源任务已结束")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE instance_power_tasks SET status=$2,detail=$3,finished_at=clock_timestamp() WHERE id=$1`,
			task, body.Status, body.Detail); err != nil {
			return err
		}
		return audit(ctx, tx, user{Username: "host:" + host.ID}, "power."+action+"."+body.Status, device+"/"+task)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) expirePowerTasks(ctx context.Context) error {
	now := time.Now()
	_, err := s.db.Exec(ctx, `
		WITH expired AS (
			UPDATE instance_power_tasks t
			SET status=CASE WHEN t.status='queued' THEN 'failed' ELSE 'uncertain' END,
			    detail=CASE WHEN t.status='queued' THEN 'Agent 未领取任务' ELSE '未收到执行结果，请核对实例状态' END,
			    finished_at=$1
			FROM instances i JOIN hosts h ON h.id=i.host_id
			WHERE i.id=t.instance_id AND (
				(t.status='queued' AND (
				   (t.source<>'expiry' AND (t.requested_at<=$2 OR h.run_id IS DISTINCT FROM t.run_id OR h.token_hash IS NULL))
				   OR (i.binding_identity IS NOT NULL AND t.binding_identity IS NOT NULL AND t.binding_identity<>i.binding_identity)
				   OR (t.source='tenant' AND NOT EXISTS (SELECT 1 FROM rentals r WHERE r.id=t.rental_id AND r.status='active' AND r.ends_at>clock_timestamp()))
				   OR (t.source='expiry' AND NOT EXISTS (SELECT 1 FROM rental_pool p WHERE p.instance_id=i.id AND p.state='cleaning'))
				))
				OR (t.status='running' AND t.claimed_at<=$3))
			RETURNING t.id,t.instance_id,t.action,t.status
		)
		INSERT INTO audit(occurred,actor,action,target)
		SELECT $1,'system','power.'||action||'.'||status,instance_id||'/'||id FROM expired`,
		now, now.Add(-powerQueueTTL), now.Add(-powerExecutionTTL))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `
		WITH queued AS (
			INSERT INTO instance_power_tasks(id,instance_id,run_id,action,status,source,rental_id,binding_identity)
			SELECT r.id,r.instance_id,'','shutdown','queued','expiry',r.id,r.shutdown_identity
			FROM rentals r JOIN rental_pool p ON p.instance_id=r.instance_id JOIN instances i ON i.id=r.instance_id
			JOIN hosts h ON h.id=i.host_id
			WHERE r.shutdown_identity IS NOT NULL AND r.status='expired' AND p.state='cleaning'
			AND i.binding_identity=r.shutdown_identity AND h.auto_shutdown
			AND NOT EXISTS (SELECT 1 FROM host_jobs j WHERE j.replacing_id=i.id AND j.status IN ('queued','running'))
			AND NOT EXISTS (SELECT 1 FROM rentals n WHERE n.instance_id=r.instance_id AND (n.starts_at,n.id)>(r.starts_at,r.id))
			ON CONFLICT DO NOTHING RETURNING instance_id,id
		)
		INSERT INTO audit(occurred,actor,action,target)
		SELECT clock_timestamp(),'system','power.shutdown.queued',instance_id||'/'||id FROM queued`)
	return err
}

func (s *Server) getPowerTask(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	var status, detail string
	err := s.db.QueryRow(r.Context(), `SELECT status,detail FROM instance_power_tasks WHERE id=$1 AND instance_id=$2`, r.PathValue("task"), r.PathValue("instance")).Scan(&status, &detail)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(404, "电源任务不存在")
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]string{"status": status, "detail": detail})
	return nil
}

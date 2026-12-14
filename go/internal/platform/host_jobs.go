package platform

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"mumu-cloud/internal/hostops"
)

const hostJobQueueTTL = 40 * time.Second
const hostJobTTL = 240 * time.Second

type hostJobRequest struct {
	Kind     string `json:"kind"`
	Template string `json:"template"`
	Replace  string `json:"replace_instance_id"`
}

func (s *Server) queueHostJob(w http.ResponseWriter, r *http.Request) error {
	var body hostJobRequest
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	switch body.Kind {
	case "provision":
		if !short(body.Template, 128) || !localID.MatchString(body.Template) {
			return fail(422, "模板别名无效")
		}
	case "shutdown", "restart":
		if body.Template != "" || body.Replace != "" {
			return fail(422, "整机电源操作参数无效")
		}
	default:
		return fail(422, "主机操作无效")
	}
	ctx, host, job := r.Context(), r.PathValue("host"), id()
	if err := s.adminWrite(r, func(tx pgx.Tx, admin user) error {
		if s.agentUpdating(host, time.Now()) {
			return fail(409, "Agent 正在更新，请稍后重试")
		}
		var run *string
		var online bool
		var info hostops.Info
		err := tx.QueryRow(ctx, `
			SELECT run_id,COALESCE(token_hash IS NOT NULL AND last_seen>$2 AND discovery_ok,false),agent_info
			FROM hosts WHERE id=$1 FOR UPDATE`, host, time.Now().Add(-hostTTL)).Scan(&run, &online, &info)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "主机不存在")
		}
		if err != nil {
			return err
		}
		if !online || run == nil {
			return fail(409, "主机暂不可用")
		}
		var identity *string
		if body.Kind == "provision" {
			if !slices.Contains(info.Templates, body.Template) {
				return fail(409, "此主机尚未登记该模板")
			}
			if strings.HasPrefix(body.Template, "clone-0-") {
				var ok bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM hosts h JOIN instances i ON i.host_id=h.id
 WHERE h.id=$1 AND i.local_id='win-0' AND i.vm_index='0' AND h.template_identity=i.binding_identity
 AND 'clone-0-'||h.template_identity=$2 AND i.state='stopped'
 AND NOT EXISTS(SELECT 1 FROM rentals r WHERE r.instance_id=i.id AND r.status='active'))`, host, body.Template).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return fail(409, "需等待 0 号原租约结束且模板停机")
				}
			}
			if body.Replace != "" {
				err := tx.QueryRow(ctx, `SELECT i.binding_identity FROM rental_pool p JOIN instances i ON i.id=p.instance_id
					WHERE i.id=$1 AND i.host_id=$2 AND p.state='cleaning' AND NOT EXISTS(SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL) AND NOT (i.vm_index='0' AND EXISTS(SELECT 1 FROM hosts WHERE id=$2 AND template_identity IS NOT NULL)) FOR UPDATE OF p`, body.Replace, host).Scan(&identity)
				if errors.Is(err, pgx.ErrNoRows) || (err == nil && identity == nil) {
					return fail(409, "需要同一主机上已绑定的待清理实例")
				}
				if err != nil {
					return err
				}
				var busy bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM instance_power_tasks
					WHERE instance_id=$1 AND status IN ('queued','running'))`, body.Replace).Scan(&busy); err != nil {
					return err
				}
				if busy {
					return fail(409, "等待旧实例的电源任务结束")
				}
			}
		} else {
			if !info.Power {
				return fail(409, "主机未启用整机电源")
			}
			if err := requireNoHostRentals(ctx, tx, host); err != nil {
				return err
			}
		}
		changed, err := tx.Exec(ctx, `INSERT INTO host_jobs(id,host_id,run_id,kind,template,replacing_id,replacing_identity,status)
			VALUES($1,$2,$3,$4,$5,NULLIF($6,''),$7,'queued') ON CONFLICT DO NOTHING`,
			job, host, *run, body.Kind, body.Template, body.Replace, identity)
		if err != nil {
			return err
		}
		if changed.RowsAffected() == 0 {
			return fail(409, "该主机已有任务在处理")
		}
		return audit(ctx, tx, admin, "host_job."+body.Kind+".queued", host+"/"+job)
	}, nil); err != nil {
		return err
	}
	writeJSON(w, 202, map[string]string{"id": job, "status": "queued"})
	return nil
}

func requireNoHostRentals(ctx context.Context, tx pgx.Tx, host string) error {
	var serving bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM rentals r JOIN instances i ON i.id=r.instance_id
		WHERE i.host_id=$1 AND r.status='active' AND r.ends_at>clock_timestamp())`, host).Scan(&serving); err != nil {
		return err
	}
	if serving {
		return fail(409, "主机仍有生效租约")
	}
	return nil
}

func (s *Server) hostJobAgent(r *http.Request, run string) (hostIdentity, error) {
	if !runIDPattern.MatchString(run) {
		return hostIdentity{}, fail(422, "Agent 进程标识无效")
	}
	host, err := s.authenticateHost(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		return host, err
	}
	if host.RunID == nil || *host.RunID != run {
		return host, fail(409, "当前 Agent 进程已变化")
	}
	return host, nil
}

func (s *Server) claimHostJob(w http.ResponseWriter, r *http.Request) error {
	var data struct {
		RunID string `json:"run_id"`
	}
	if err := readJSON(w, r, 4096, &data); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	host, err := s.hostJobAgent(r, data.RunID)
	if err != nil {
		return err
	}
	if s.agentUpdating(host.ID, time.Now()) {
		w.WriteHeader(204)
		return nil
	}
	if host.Seen == nil || !host.Seen.After(time.Now().Add(-hostTTL)) || !host.DiscoveryOK {
		return fail(409, "请先同步当前主机状态")
	}
	var job hostops.Task
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT j.id,j.kind,j.template,COALESCE(i.local_id,''),COALESCE(j.replacing_identity,'')
			FROM host_jobs j JOIN hosts h ON h.id=j.host_id LEFT JOIN instances i ON i.id=j.replacing_id
			WHERE j.host_id=$1 AND j.run_id=$2 AND j.status='queued' AND j.requested_at>$3
			AND (j.template NOT LIKE 'clone-0-%' OR EXISTS(SELECT 1 FROM instances z WHERE z.host_id=h.id
 AND z.local_id='win-0' AND z.vm_index='0' AND z.binding_identity=h.template_identity AND z.state='stopped'
 AND 'clone-0-'||z.binding_identity=j.template AND NOT EXISTS(SELECT 1 FROM rentals r WHERE r.instance_id=z.id AND r.status='active')))
 AND (j.expiry_rental IS NULL OR (i.state='stopped' AND h.recycle_template=j.template AND h.auto_shutdown))
 AND ((j.kind='provision' AND h.agent_info->'templates' ? j.template AND
			    (j.replacing_id IS NULL OR (i.binding_identity=j.replacing_identity AND EXISTS (
					SELECT 1 FROM rental_pool p WHERE p.instance_id=i.id AND p.state='cleaning' AND NOT EXISTS(SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL)))))
			    OR (j.kind IN ('shutdown','restart') AND h.agent_info->>'power'='true'))
			ORDER BY j.requested_at,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED`,
			host.ID, data.RunID, time.Now().Add(-hostJobQueueTTL)).
			Scan(&job.ID, &job.Kind, &job.Template, &job.ReplaceLocal, &job.ReplaceIdentity)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if job.Kind != "provision" {
			if err := requireNoHostRentals(ctx, tx, host.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE hosts SET maintenance_until=clock_timestamp()+interval '60 seconds' WHERE id=$1`, host.ID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE host_jobs SET status='running',claimed_at=clock_timestamp() WHERE id=$1`, job.ID)
		return err
	})
	if err != nil {
		return err
	}
	if job.ID == "" {
		w.WriteHeader(204)
		return nil
	}
	job.TTL = hostJobTTL.Milliseconds()
	writeJSON(w, 200, job)
	return nil
}

func (s *Server) finishHostJob(w http.ResponseWriter, r *http.Request) error {
	var result hostops.Result
	if err := readJSON(w, r, 4096, &result); err != nil {
		return err
	}
	job := r.PathValue("job")
	result.Detail = strings.TrimSpace(result.Detail)
	if !runIDPattern.MatchString(job) || len([]rune(result.Detail)) > 320 {
		return fail(422, "主机任务回执无效")
	}
	switch result.Status {
	case "succeeded", "failed", "uncertain":
	default:
		return fail(422, "主机任务结果无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	host, err := s.hostJobAgent(r, result.RunID)
	if err != nil {
		return err
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var kind, status, detail string
		var replacing, identity *string
		var claimed *time.Time
		err := tx.QueryRow(ctx, `SELECT kind,status,detail,replacing_id,replacing_identity,claimed_at FROM host_jobs
			WHERE id=$1 AND host_id=$2 AND run_id=$3 FOR UPDATE`, job, host.ID, result.RunID).
			Scan(&kind, &status, &detail, &replacing, &identity, &claimed)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "主机任务不存在")
		}
		if err != nil {
			return err
		}
		if status == result.Status && detail == result.Detail {
			return nil
		}
		if status != "running" || claimed == nil || time.Since(*claimed) >= hostJobTTL {
			return fail(409, "主机任务已结束")
		}
		if kind == "provision" && result.Status == "succeeded" {
			if err := completeProvision(ctx, tx, host.ID, job, result.Identity, replacing, identity); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE host_jobs SET status=$2,detail=$3 WHERE id=$1`, job, result.Status, result.Detail); err != nil {
			return err
		}
		return audit(ctx, tx, user{Username: "host:" + host.ID}, "host_job."+kind+"."+result.Status, host.ID+"/"+job)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func completeProvision(ctx context.Context, tx pgx.Tx, host, job, binding string, replacing, previousBinding *string) error {
	if stamp, err := strconv.ParseInt(binding, 10, 64); err != nil || stamp <= 0 {
		return fail(422, "新实例绑定无效")
	}
	var device string
	err := tx.QueryRow(ctx, `SELECT i.id FROM instances i JOIN hosts h ON h.id=i.host_id
		WHERE i.host_id=$1 AND i.local_id=$2 AND i.binding_identity=$3 AND `+readySQL("$4"),
		host, hostops.LocalID(job), binding, time.Now().Add(-hostTTL)).Scan(&device)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(409, "等待新实例完成心跳和 ADB 就绪")
	}
	if err != nil {
		return err
	}
	if replacing != nil {
		changed, err := tx.Exec(ctx, `UPDATE rental_pool p SET state='retired',updated_at=clock_timestamp()
			FROM instances i WHERE i.id=p.instance_id AND p.instance_id=$1 AND p.state='cleaning'
			AND i.host_id=$2 AND i.binding_identity=$3`, *replacing, host, previousBinding)
		if err != nil {
			return err
		}
		if changed.RowsAffected() != 1 {
			return fail(409, "旧实例状态已变化，请人工核对")
		}
	}
	changed, err := tx.Exec(ctx, `INSERT INTO rental_pool(instance_id,state) VALUES($1,'available') ON CONFLICT DO NOTHING`, device)
	if err != nil {
		return err
	}
	if changed.RowsAffected() != 1 {
		return fail(409, "新实例已有实例池记录，请人工核对")
	}
	return nil
}

func (s *Server) expireHostJobs(ctx context.Context) error {
	now := time.Now()
	_, err := s.db.Exec(ctx, `WITH expired AS (
		UPDATE host_jobs j SET status=CASE WHEN j.status='queued' THEN 'failed' ELSE 'uncertain' END,
		detail=CASE WHEN j.status='queued' THEN 'Agent 未领取任务' ELSE '未收到结果，请检查 Windows 和 MuMu' END
		FROM hosts h WHERE h.id=j.host_id AND ((j.status='queued' AND
		(j.requested_at<=$2 OR h.run_id IS DISTINCT FROM j.run_id OR h.token_hash IS NULL)) OR
		(j.status='running' AND j.claimed_at<=$3)) RETURNING j.host_id,j.id,j.kind,j.status
	) INSERT INTO audit(occurred,actor,action,target)
	SELECT $1,'system','host_job.'||kind||'.'||status,host_id||'/'||id FROM expired`,
		now, now.Add(-hostJobQueueTTL), now.Add(-hostJobTTL))
	return err
}

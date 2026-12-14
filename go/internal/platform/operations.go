package platform

import (
	"context"
	"github.com/jackc/pgx/v5"
	"net/http"
	"time"
)

func instanceFault(item reportedInstance) (string, string) {
	switch item.State {
	case "stopped", "starting":
		return "", ""
	case "unknown":
		if item.Fault != "" {
			return "adb_server", item.Fault
		}
		return "adb_device", "MuMu 实例运行状态或本机 ADB 连接未就绪"
	case "ready":
		if item.Capture == "error" {
			if item.Fault == "" {
				return "capture", "画面采集失败，等待重试"
			}
			return "capture", item.Fault
		}
	}
	return "", ""
}

func (s *Server) setRecycleTemplate(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Template *string `json:"template"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if body.Template == nil {
		return fail(422, "请选择回收模板")
	}
	ctx, host := r.Context(), r.PathValue("host")
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		result, err := tx.Exec(ctx, `UPDATE hosts h SET recycle_template=$2,recycle_since=clock_timestamp()
   WHERE h.id=$1 AND ($2='' OR (h.auto_shutdown AND h.agent_info->'templates' ? $2
   AND EXISTS (SELECT 1 FROM host_jobs j WHERE j.host_id=h.id AND j.kind='provision'
   AND j.replacing_id IS NOT NULL AND j.template=$2 AND j.status='succeeded')))`, host, *body.Template)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "请先启用到期停机，并在此主机用专用实例完成一次模板重建")
		}
		if *body.Template == "" {
			if _, err = tx.Exec(ctx, `UPDATE host_jobs SET status='failed',detail='管理员关闭自动回收'
    WHERE host_id=$1 AND expiry_rental IS NOT NULL AND status='queued'`, host); err != nil {
				return err
			}
		}
		return audit(ctx, tx, actor, "host.recycle_template", host+"/"+*body.Template)
	}, nil); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

// Only a confirmed shutdown and a subsequent stopped heartbeat permit a rebuild.
// The rental ID prevents replaying an import if its receipt is lost.
func (s *Server) queueRebuilds(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var updating []string
	for host, window := range s.agentUpdates {
		if window.expires.After(time.Now()) {
			updating = append(updating, host)
		}
	}
	_, err := s.db.Exec(ctx, `WITH candidates AS (
 SELECT DISTINCT ON(h.id) h.id AS host,h.run_id,h.recycle_template,i.id AS device,i.binding_identity,r.id AS rental
 FROM hosts h JOIN instances i ON i.host_id=h.id JOIN rental_pool p ON p.instance_id=i.id
 JOIN rentals r ON r.instance_id=i.id JOIN instance_power_tasks t ON t.rental_id=r.id
 WHERE h.recycle_template<>'' AND h.agent_info->'templates' ? h.recycle_template
 AND h.auto_shutdown AND h.token_hash IS NOT NULL AND h.discovery_ok AND h.last_seen>$1
 AND NOT(h.id=ANY(COALESCE($2::text[],'{}'))) AND h.run_id IS NOT NULL
 AND (h.maintenance_until IS NULL OR h.maintenance_until<=clock_timestamp())
 AND (h.recycle_template NOT LIKE 'clone-0-%' OR EXISTS(SELECT 1 FROM instances z WHERE z.host_id=h.id
 AND z.local_id='win-0' AND z.vm_index='0' AND z.binding_identity=h.template_identity AND z.state='stopped'
 AND 'clone-0-'||z.binding_identity=h.recycle_template AND NOT EXISTS(SELECT 1 FROM rentals a WHERE a.instance_id=z.id AND a.status='active')))
 AND NOT EXISTS(SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL)
 AND r.status='expired' AND r.closed_at>=h.recycle_since AND r.shutdown_identity=i.binding_identity
 AND (h.template_identity IS NULL OR i.vm_index<>'0') AND p.state='cleaning' AND i.state='stopped' AND i.last_seen>=t.finished_at
 AND t.source='expiry' AND t.status='succeeded' AND t.action='shutdown'
 AND NOT EXISTS(SELECT 1 FROM instance_power_tasks a WHERE a.instance_id=i.id AND a.status IN ('queued','running'))
 AND NOT EXISTS(SELECT 1 FROM rentals n WHERE n.instance_id=i.id AND (n.starts_at,n.id)>(r.starts_at,r.id))
 AND NOT EXISTS(SELECT 1 FROM host_jobs j WHERE j.expiry_rental=r.id OR (j.replacing_id=i.id AND j.requested_at>=r.closed_at))
 ORDER BY h.id,r.closed_at,r.id
 ), queued AS (
 INSERT INTO host_jobs(id,host_id,run_id,kind,template,replacing_id,replacing_identity,status,expiry_rental)
 SELECT replace(gen_random_uuid()::text,'-',''),host,run_id,'provision',recycle_template,device,binding_identity,'queued',rental
 FROM candidates ON CONFLICT DO NOTHING RETURNING id,host_id
 ) INSERT INTO audit(occurred,actor,action,target)
 SELECT clock_timestamp(),'system','host_job.recycle.queued',host_id||'/'||id FROM queued`, time.Now().Add(-hostTTL), updating)
	return err
}

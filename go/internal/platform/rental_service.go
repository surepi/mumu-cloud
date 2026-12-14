package platform

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A broken source may be offline. Only the destination needs a healthy Agent.
func lockActiveRental(ctx context.Context, tx pgx.Tx, key string) (device, tenant string, end time.Time, err error) {
	err = tx.QueryRow(ctx, `SELECT r.instance_id,r.tenant_id,r.ends_at
 FROM rentals r JOIN rental_pool p ON p.instance_id=r.instance_id
 JOIN instances i ON i.id=p.instance_id JOIN hosts h ON h.id=i.host_id
 WHERE r.id=$1 AND p.state='leased' AND r.status='active' AND r.ends_at>clock_timestamp()
 AND (h.template_identity IS NULL OR i.vm_index<>'0') FOR UPDATE OF p,r`, key).Scan(&device, &tenant, &end)
	if errors.Is(err, pgx.ErrNoRows) {
		err = fail(409, "租约已结束、已换机或为保留实例")
	}
	return
}

func (s *Server) transferRental(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Target string `json:"instance_id"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !short(body.Target, 128) || body.Target == "auto" {
		return fail(422, "请选择指定的空闲实例")
	}
	ctx, key, next := r.Context(), r.PathValue("rental"), id()
	var source string
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		device, tenant, end, err := lockActiveRental(ctx, tx, key)
		if err != nil {
			return err
		}
		source = device
		var busy bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM instance_power_tasks WHERE instance_id=$1 AND status IN ('queued','running'))`, source).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return fail(409, "原实例有电源任务，请稍后换机")
		}
		if _, err = s.allocateDevice(ctx, tx, body.Target); err != nil {
			return err
		}
		var at time.Time
		err = tx.QueryRow(ctx, `UPDATE rentals SET status='terminated',closed_at=statement_timestamp()
 WHERE id=$1 AND ends_at>statement_timestamp() RETURNING closed_at`, key).Scan(&at)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(409, "租约已到期")
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO rentals(id,instance_id,tenant_id,starts_at,ends_at,previous_rental_id)
 VALUES($1,$2,$3,$4,$5,$6)`, next, body.Target, tenant, at, end, key); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE rental_pool SET state=CASE WHEN instance_id=$1 THEN 'cleaning' ELSE 'leased' END,
 updated_at=statement_timestamp() WHERE instance_id IN ($1,$2)`, source, body.Target); err != nil {
			return err
		}
		// Paid orders retain the old assignment. Only pending renewals follow the customer.
		if _, err = tx.Exec(ctx, `UPDATE orders SET renew_id=$2 WHERE renew_id=$1 AND confirmed_at IS NULL AND cancelled_at IS NULL`, key, next); err != nil {
			return err
		}
		return audit(ctx, tx, actor, "rental.transferred", key+"/"+next+"/"+source+"/"+body.Target)
	}, func() { s.endInstancePreviews(source); s.endInstancePreviews(body.Target) }); err != nil {
		return err
	}
	writeJSON(w, 201, map[string]string{"id": next, "instance_id": body.Target})
	return nil
}

func (s *Server) compensateRental(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Request string `json:"request_id"`
		Reason  string `json:"reason"`
		Hours   int    `json:"hours"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	body.Reason = strings.TrimSpace(body.Reason)
	if !runIDPattern.MatchString(body.Request) || !short(body.Reason, 300) || body.Hours <= 0 || body.Hours > 9999*366*24 {
		return fail(422, "请提供有效请求编号、补偿原因和正整数小时数")
	}
	ctx, key := r.Context(), r.PathValue("rental")
	var until time.Time
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var same bool
		err := tx.QueryRow(ctx, `SELECT new_end,rental_id=$2 AND actor_id=$3 AND hours=$4 AND reason=$5
 FROM rental_compensations WHERE request_id=$1`, body.Request, key, actor.ID, body.Hours, body.Reason).Scan(&until, &same)
		if err == nil {
			if !same {
				return fail(409, "请求编号已用于其他补偿")
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		_, _, old, err := lockActiveRental(ctx, tx, key)
		if err != nil {
			return err
		}
		until = old.UTC().AddDate(0, 0, body.Hours/24).Add(time.Duration(body.Hours%24) * time.Hour)
		if until.Year() > 9999 {
			return fail(422, "补偿后到期时间超出范围")
		}
		result, err := tx.Exec(ctx, `INSERT INTO rental_compensations(request_id,rental_id,actor_id,reason,hours,previous_end,new_end)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`, body.Request, key, actor.ID, body.Reason, body.Hours, old, until)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "该请求已处理，请刷新核对")
		}
		result, err = tx.Exec(ctx, `UPDATE rentals SET ends_at=$2 WHERE id=$1 AND ends_at>clock_timestamp()`, key, until)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "租约已到期")
		}
		return audit(ctx, tx, actor, "rental.compensated", key+"/"+body.Request)
	}, nil); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]time.Time{"ends_at": until})
	return nil
}

func (s *Server) setMaintenance(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Enabled *bool  `json:"enabled"`
		Reason  string `json:"reason"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	body.Reason = strings.TrimSpace(body.Reason)
	if body.Enabled == nil || (*body.Enabled && !short(body.Reason, 300)) {
		return fail(422, "开始维护时请填写原因（最多 300 字）")
	}
	ctx, key := r.Context(), r.PathValue("instance")
	enrolled := false
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var allowed bool
		err := tx.QueryRow(ctx, `SELECT (h.template_identity IS NULL OR i.vm_index<>'0')
 AND NOT EXISTS(SELECT 1 FROM host_jobs j WHERE j.host_id=h.id AND j.status IN ('queued','running'))
 FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=$1 FOR UPDATE OF h,i`, key).Scan(&allowed)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "实例不存在")
		}
		if err != nil {
			return err
		}
		if !allowed {
			return fail(409, "保留实例或主机任务执行中，无法切换维护状态")
		}
		if !*body.Enabled {
			result, err := tx.Exec(ctx, `UPDATE instance_maintenance SET ended_at=clock_timestamp(),ended_by=$2
 WHERE instance_id=$1 AND ended_at IS NULL`, key, actor.ID)
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				return fail(409, "实例未在维护中")
			}
			return audit(ctx, tx, actor, "maintenance.ended", key)
		}
		result, err := tx.Exec(ctx, `INSERT INTO rental_pool(instance_id,state) VALUES($1,'cleaning') ON CONFLICT DO NOTHING`, key)
		if err != nil {
			return err
		}
		enrolled = result.RowsAffected() == 1
		result, err = tx.Exec(ctx, `UPDATE rental_pool SET state=CASE WHEN state='available' THEN 'cleaning' ELSE state END,updated_at=clock_timestamp()
 WHERE instance_id=$1 AND state<>'retired'`, key)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return fail(409, "已退役实例不能维护")
		}
		result, err = tx.Exec(ctx, `INSERT INTO instance_maintenance(id,instance_id,started_by,reason) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, id(), key, actor.ID, body.Reason)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return fail(409, "实例已在维护中")
		}
		return audit(ctx, tx, actor, "maintenance.started", key)
	}, func() {
		if enrolled {
			s.endInstancePreviews(key)
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

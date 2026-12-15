package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Caller holds s.mu. The row lock also protects against another server allocating the same device.
func (s *Server) allocateDevice(ctx context.Context, tx pgx.Tx, requested string) (string, error) {
	updating := []string{}
	for host, window := range s.agentUpdates {
		if window.expires.After(time.Now()) {
			updating = append(updating, host)
		}
	}
	var key string
	err := tx.QueryRow(ctx, `SELECT i.id FROM rental_pool p JOIN instances i ON i.id=p.instance_id JOIN hosts h ON h.id=i.host_id
 WHERE ($3='auto' OR i.id=$3) AND p.state='available' AND NOT(h.id=ANY($2::text[])) AND `+readySQL("$1")+`
 AND NOT EXISTS(SELECT 1 FROM instance_power_tasks t WHERE t.instance_id=i.id AND t.status IN ('queued','running'))
 AND NOT EXISTS(SELECT 1 FROM host_jobs j WHERE j.host_id=h.id AND j.status IN ('queued','running'))
 ORDER BY (SELECT count(*) FROM rental_pool pool JOIN instances d ON d.id=pool.instance_id
 WHERE d.host_id=h.id AND pool.state='leased'),p.updated_at,i.id LIMIT 1 FOR UPDATE OF p SKIP LOCKED`,
		time.Now().Add(-hostTTL), updating, requested).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		if requested != "auto" {
			return "", fail(409, "指定实例已被占用或暂不可用，请重新选择")
		}
		return "", fail(409, "暂时没有可分配的云手机，请稍后重试")
	}
	return key, err
}

func (s *Server) shop(w http.ResponseWriter, r *http.Request) error {
	actor, err := s.identify(r, false, false)
	if err != nil {
		return err
	}
	if actor.Role != "admin" && actor.Role != "tenant" {
		return fail(403, "需要租户或管理员账号")
	}
	var data json.RawMessage
	err = s.db.QueryRow(r.Context(), `SELECT json_build_object(
 'plans',COALESCE((SELECT json_agg(p ORDER BY p.cents,p.id) FROM plans p WHERE $1 OR p.enabled),'[]'),
 'orders',COALESCE((SELECT json_agg(o ORDER BY o.created_at DESC) FROM (
 SELECT a.id,a.created_at,a.confirmed_at,a.cancelled_at,a.renew_id,a.rental_id,p.name,p.days,p.cents,
 p.instructions,u.username,i.vm_index,r.ends_at,CASE WHEN $1 THEN a.receipt END AS receipt
 FROM orders a JOIN plans p ON p.id=a.plan_id JOIN users u ON u.id=a.tenant_id
 LEFT JOIN rentals r ON r.id=COALESCE(a.rental_id,a.renew_id)
 LEFT JOIN instances i ON i.id=r.instance_id
 WHERE ($1 OR a.tenant_id=$2) AND ((a.confirmed_at IS NULL AND a.cancelled_at IS NULL) OR a.id IN
 (SELECT id FROM orders WHERE ($1 OR tenant_id=$2) AND (confirmed_at IS NOT NULL OR cancelled_at IS NOT NULL)
 ORDER BY created_at DESC LIMIT 200))
 ) o),'[]'))`, actor.Role == "admin", actor.ID).Scan(&data)
	if err != nil {
		return err
	}
	writeJSON(w, 200, data)
	return nil
}

func (s *Server) createPlan(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Cents        int    `json:"cents"`
		Instructions string `json:"instructions"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	body.Instructions = strings.TrimSpace(body.Instructions)
	if !short(body.Instructions, 500) || body.Cents < 1 || body.Cents > 100000000 {
		return fail(422, "请填写月卡金额及付款说明")
	}
	ctx, key := r.Context(), id()
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		if _, err := tx.Exec(ctx, `UPDATE plans SET enabled=false WHERE enabled`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plans(id,name,days,cents,instructions) VALUES($1,$2,$3,$4,$5)`, key, "月卡", 30, body.Cents, body.Instructions); err != nil {
			return err
		}
		return audit(ctx, tx, actor, "plan.created", key)
	}, nil); err != nil {
		return err
	}
	writeJSON(w, 201, map[string]string{"id": key})
	return nil
}

func (s *Server) enablePlan(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if body.Enabled == nil {
		return fail(422, "请指定上架状态")
	}
	ctx, key := r.Context(), r.PathValue("plan")
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		if *body.Enabled {
			if _, err := tx.Exec(ctx, `UPDATE plans SET enabled=false WHERE enabled`); err != nil {
				return err
			}
		}
		result, err := tx.Exec(ctx, `UPDATE plans SET enabled=$2 WHERE id=$1`, key, *body.Enabled)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return fail(404, "套餐不存在")
		}
		action := "plan.disabled"
		if *body.Enabled {
			action = "plan.enabled"
		}
		return audit(ctx, tx, actor, action, key)
	}, nil); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) placeOrder(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Plan    string `json:"plan_id"`
		Renew   string `json:"renew_id"`
		Request string `json:"request_id"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !runIDPattern.MatchString(body.Request) || !short(body.Plan, 128) {
		return fail(422, "请选择套餐并提供请求编号")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	if actor.Role != "tenant" {
		return fail(403, "需要租户账号")
	}
	ctx, key := r.Context(), id()
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var active bool
		if err := tx.QueryRow(ctx, `SELECT enabled FROM users WHERE id=$1 FOR SHARE`, actor.ID).Scan(&active); err != nil {
			return err
		}
		if !active {
			return fail(409, "租户已停用")
		}
		var previous, plan, renew string
		err := tx.QueryRow(ctx, `SELECT id,plan_id,COALESCE(renew_id,'') FROM orders WHERE tenant_id=$1 AND request_id=$2`, actor.ID, body.Request).Scan(&previous, &plan, &renew)
		if err == nil {
			if plan != body.Plan || renew != body.Renew {
				return fail(409, "该请求编号已用于其他订单")
			}
			key = previous
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if body.Renew == "" {
			if _, err := s.allocateDevice(ctx, tx, "auto"); err != nil {
				return err
			}
		}
		result, err := tx.Exec(ctx, `INSERT INTO orders(id,tenant_id,plan_id,request_id,renew_id)
 SELECT $1,$2,p.id,$4,NULLIF($5,'') FROM plans p WHERE p.id=$3 AND p.enabled
 AND ($5='' OR EXISTS(SELECT 1 FROM rentals WHERE id=$5 AND tenant_id=$2 AND status='active' AND ends_at>clock_timestamp()
 AND NOT EXISTS(SELECT 1 FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=rentals.instance_id AND h.template_identity IS NOT NULL AND i.vm_index='0')))
 ON CONFLICT DO NOTHING`, key, actor.ID, body.Plan, body.Request, body.Renew)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "套餐或租约不可用，或已有待确认的续费订单")
		}
		return audit(ctx, tx, actor, "order.created", key)
	})
	if err != nil {
		return err
	}
	writeJSON(w, 201, map[string]string{"id": key})
	return nil
}

func (s *Server) cancelOrder(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	ctx, key := r.Context(), r.PathValue("order")
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE orders SET cancelled_at=COALESCE(cancelled_at,clock_timestamp())
 WHERE id=$1 AND ($2 OR tenant_id=$3) AND confirmed_at IS NULL`, key, actor.Role == "admin", actor.ID)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "订单已完成或不可访问")
		}
		return audit(ctx, tx, actor, "order.cancelled", key)
	})
	if err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) confirmOrder(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Receipt    string `json:"receipt"`
		InstanceID string `json:"instance_id"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if body.InstanceID == "" {
		body.InstanceID = "auto"
	}
	if !short(body.InstanceID, 128) || !localID.MatchString(body.InstanceID) {
		return fail(422, "实例编号无效")
	}
	body.Receipt = strings.TrimSpace(body.Receipt)
	if !short(body.Receipt, 128) {
		return fail(422, "请填写核实到账的交易流水号")
	}
	ctx, key := r.Context(), r.PathValue("order")
	var allocated string
	err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var tenant, renew, receipt, assigned string
		var days int
		err := tx.QueryRow(ctx, `SELECT a.tenant_id,COALESCE(a.renew_id,''),COALESCE(a.receipt,''),p.days,COALESCE(r.instance_id,'')
 FROM orders a JOIN plans p ON p.id=a.plan_id JOIN users u ON u.id=a.tenant_id
 LEFT JOIN rentals r ON r.id=a.rental_id
 WHERE a.id=$1 AND a.cancelled_at IS NULL AND u.enabled AND u.role='tenant' FOR UPDATE OF a,u`, key).Scan(&tenant, &renew, &receipt, &days, &assigned)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(409, "订单已取消或租户不可用")
		}
		if err != nil {
			return err
		}
		if renew != "" && body.InstanceID != "auto" {
			return fail(409, "续费只能延长原实例租约")
		}
		if receipt != "" {
			if body.InstanceID != "auto" && body.InstanceID != assigned {
				return fail(409, "该订单已绑定其他实例")
			}
			if receipt == body.Receipt {
				return nil
			}
			return fail(409, "该订单已使用其他流水确认")
		}
		rentalID := renew
		if renew != "" {
			result, err := tx.Exec(ctx, `UPDATE rentals SET ends_at=ends_at+$3::int*interval '24 hours'
 WHERE id=$1 AND tenant_id=$2 AND status='active' AND ends_at>clock_timestamp()
 AND NOT EXISTS(SELECT 1 FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=rentals.instance_id AND h.template_identity IS NOT NULL AND i.vm_index='0')`, renew, tenant, days)
			if err != nil {
				return err
			}
			if result.RowsAffected() != 1 {
				return fail(409, "原租约已结束，请核实退款或重新下单")
			}
		} else {
			allocated, err = s.allocateDevice(ctx, tx, body.InstanceID)
			if err != nil {
				return err
			}
			rentalID = id()
			if _, err = tx.Exec(ctx, `INSERT INTO rentals(id,tenant_id,instance_id,starts_at,ends_at)
 VALUES ($1,$2,$3,statement_timestamp(),statement_timestamp()+$4::int*interval '24 hours')`, rentalID, tenant, allocated, days); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE rental_pool SET state='leased',updated_at=clock_timestamp() WHERE instance_id=$1`, allocated); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE orders SET confirmed_at=clock_timestamp(),receipt=$2,rental_id=$3,
 granted_until=(SELECT ends_at FROM rentals WHERE id=$3) WHERE id=$1`, key, body.Receipt, rentalID)
		var conflict *pgconn.PgError
		if errors.As(err, &conflict) && conflict.Code == "23505" {
			return fail(409, "交易流水号已用于其他订单")
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, actor, "order.confirmed", key+"/"+rentalID)
	}, func() {
		if allocated != "" {
			s.endInstancePreviews(allocated)
		}
	})
	if err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

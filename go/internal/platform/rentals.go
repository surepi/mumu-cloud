package platform

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Reminder windows use the database clock, identical for tenants and admins.
const reminderSQL = `CASE WHEN r.ends_at<=statement_timestamp() THEN 0
 WHEN r.ends_at<=statement_timestamp()+interval '24 hours' THEN 1
 WHEN r.ends_at<=statement_timestamp()+interval '72 hours' THEN 3 ELSE 0 END`

type rental struct {
	ReminderDays  int       `json:"reminder_days"`
	Reserved      bool      `json:"reserved"`
	ID            string    `json:"id"`
	InstanceID    string    `json:"instance_id"`
	TenantID      string    `json:"tenant_id"`
	TenantName    string    `json:"tenant_name"`
	InstanceName  string    `json:"instance_name"`
	InstanceIndex string    `json:"vm_index"`
	StartsAt      time.Time `json:"starts_at"`
	EndsAt        time.Time `json:"ends_at"`
}

type poolDevice struct {
	PowerAvailable bool       `json:"power_available"`
	Binding        string     `json:"binding_identity"`
	ReminderDays   int        `json:"reminder_days"`
	Maintenance    string     `json:"maintenance_reason"`
	MaintenanceBy  *string    `json:"maintenance_by"`
	MaintenanceAt  *time.Time `json:"maintenance_at"`
	Reserved       bool       `json:"reserved"`
	DeviceState    string     `json:"device_state"`
	FaultKind      string     `json:"fault_kind"`
	LastFault      string     `json:"last_fault"`
	FaultAt        *time.Time `json:"fault_at"`
	RecoveredAt    *time.Time `json:"recovered_at"`

	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Index          string     `json:"vm_index"`
	Host           string     `json:"host_name"`
	HostID         string     `json:"host_id"`
	State          string     `json:"state"`
	Ready          bool       `json:"ready"`
	AutoDiscovered bool       `json:"auto_discovered,omitempty"`
	RentalID       *string    `json:"rental_id"`
	Tenant         *string    `json:"tenant"`
	EndsAt         *time.Time `json:"ends_at"`
}

func readySQL(cutoff string) string {
	return `COALESCE(i.state='ready' AND NOT EXISTS (SELECT 1 FROM instance_maintenance m WHERE m.instance_id=i.id AND m.ended_at IS NULL) AND (h.template_identity IS NULL OR i.vm_index<>'0') AND (i.fault_at IS NULL OR i.recovered_at IS NOT NULL) AND h.discovery_ok AND h.token_hash IS NOT NULL AND h.last_seen>` + cutoff + `
		AND (h.maintenance_until IS NULL OR h.maintenance_until<=clock_timestamp()),false)`
}

func (s *Server) listPool(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	result, err := s.poolDevices(r.Context(), time.Now().Add(-hostTTL), nil)
	if err != nil {
		return err
	}
	writeJSON(w, 200, result)
	return nil
}

// A nil id list selects the inventory. Instance cards only need the current page.
func (s *Server) poolDevices(ctx context.Context, cutoff time.Time, ids []string) ([]poolDevice, error) {
	rows, err := s.db.Query(ctx, `
		SELECT i.id,i.name,i.vm_index,`+displayHost+`,h.id,COALESCE(p.state,'unlisted'),`+readySQL("$1")+`
 AND NOT EXISTS(SELECT 1 FROM instance_power_tasks t WHERE t.instance_id=i.id AND t.status IN ('queued','running'))
 AND NOT EXISTS(SELECT 1 FROM host_jobs j WHERE j.host_id=i.host_id AND j.status IN ('queued','running')),i.auto_discovered,r.id,u.username,
 -- On admin cards, keep the last expiry visible until cleanup. Never reuse a previous tenant's identity.
 COALESCE(r.ends_at,CASE WHEN $2::text[] IS NOT NULL AND p.state='cleaning'
 AND NOT (h.template_identity IS NOT NULL AND i.vm_index='0') THEN
 (SELECT CASE WHEN prev.status='expired' THEN prev.ends_at END FROM rentals prev
 WHERE prev.instance_id=i.id ORDER BY prev.starts_at DESC,prev.id DESC LIMIT 1) END),i.state,i.fault_kind,i.last_fault,i.fault_at,i.recovered_at,(h.template_identity IS NOT NULL AND i.vm_index='0'),COALESCE(m.reason,''),operator.username,m.started_at,
 COALESCE(h.power_control AND h.token_hash IS NOT NULL AND h.discovery_ok AND h.last_seen>$1 AND i.state<>'missing'
 AND i.binding_identity IS NOT NULL AND NOT EXISTS(SELECT 1 FROM instance_power_tasks t WHERE t.instance_id=i.id AND t.status IN ('queued','running'))
 AND NOT EXISTS(SELECT 1 FROM host_jobs j WHERE j.host_id=h.id AND j.status IN ('queued','running')),false),
 COALESCE(i.binding_identity,''),`+reminderSQL+`
 FROM instances i JOIN hosts h ON h.id=i.host_id
 LEFT JOIN instance_maintenance m ON m.instance_id=i.id AND m.ended_at IS NULL
 LEFT JOIN users operator ON operator.id=m.started_by
		LEFT JOIN rental_pool p ON p.instance_id=i.id
		LEFT JOIN rentals r ON r.instance_id=p.instance_id AND r.status='active'
		LEFT JOIN users u ON u.id=r.tenant_id
		WHERE ($2::text[] IS NULL AND (p.instance_id IS NOT NULL OR NOT i.auto_discovered OR i.state<>'missing')) OR i.id=ANY($2)
		ORDER BY `+displayHost+`,h.id,CASE WHEN i.vm_index ~ '^[0-9]+$' THEN i.vm_index::numeric END,i.vm_index,i.id`,
		cutoff, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []poolDevice{}
	for rows.Next() {
		var device poolDevice
		if err := rows.Scan(&device.ID, &device.Name, &device.Index, &device.Host, &device.HostID, &device.State, &device.Ready,
			&device.AutoDiscovered, &device.RentalID, &device.Tenant, &device.EndsAt, &device.DeviceState, &device.FaultKind, &device.LastFault, &device.FaultAt, &device.RecoveredAt, &device.Reserved, &device.Maintenance, &device.MaintenanceBy, &device.MaintenanceAt, &device.PowerAvailable, &device.Binding, &device.ReminderDays); err != nil {
			return nil, err
		}
		result = append(result, device)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Server) enrollDevice(w http.ResponseWriter, r *http.Request) error {
	ctx, key := r.Context(), r.PathValue("instance")
	changed := false
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		if _, err := accessEnd(ctx, tx, actor, key); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `INSERT INTO rental_pool(instance_id,state) VALUES($1,'cleaning') ON CONFLICT DO NOTHING`, key)
		if err != nil {
			return err
		}
		changed = result.RowsAffected() == 1
		if changed {
			return audit(ctx, tx, actor, "pool.enrolled", key)
		}
		return nil
	}, func() {
		if changed {
			s.endInstancePreviews(key)
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func lockPoolDevice(ctx context.Context, tx pgx.Tx, key string) (state string, ready bool, err error) {
	err = tx.QueryRow(ctx, `SELECT p.state,`+readySQL("$2")+` FROM rental_pool p
		JOIN instances i ON i.id=p.instance_id JOIN hosts h ON h.id=i.host_id
		WHERE p.instance_id=$1 FOR UPDATE OF p`, key, time.Now().Add(-hostTTL)).Scan(&state, &ready)
	if errors.Is(err, pgx.ErrNoRows) {
		err = fail(404, "实例尚未入池")
	}
	return state, ready, err
}

func (s *Server) confirmCleanup(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Cleaned bool `json:"cleaned"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !body.Cleaned {
		return fail(422, "请先确认实例已完成清理")
	}
	ctx, key := r.Context(), r.PathValue("instance")
	changed := false
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		state, ready, err := lockPoolDevice(ctx, tx, key)
		if err != nil {
			return err
		}
		if state == "available" {
			return nil
		}
		if state != "cleaning" {
			return fail(409, "当前实例不处于待清理状态")
		}
		if !ready {
			return fail(409, "主机或 ADB 实例暂不可用")
		}
		var running bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM instance_power_tasks
			WHERE instance_id=$1 AND status='running') OR EXISTS (SELECT 1 FROM host_jobs
			WHERE replacing_id=$1 AND status IN ('queued','running'))`, key).Scan(&running); err != nil {
			return err
		}
		if running {
			return fail(409, "等待实例电源或重建操作结束后再回池")
		}
		if _, err := tx.Exec(ctx, `UPDATE rental_pool SET state='available',updated_at=statement_timestamp() WHERE instance_id=$1`, key); err != nil {
			return err
		}
		changed = true
		return audit(ctx, tx, actor, "pool.cleaned", key)
	}, func() {
		if changed {
			s.endInstancePreviews(key)
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) issueRental(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		InstanceID string    `json:"instance_id"`
		TenantID   string    `json:"tenant_id"`
		EndsAt     time.Time `json:"ends_at"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !short(body.InstanceID, 128) || !short(body.TenantID, 128) || body.EndsAt.IsZero() {
		return fail(422, "请选择实例、租户和到期时间")
	}
	ctx := r.Context()
	created := rental{ID: id(), InstanceID: body.InstanceID, TenantID: body.TenantID}
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		device, err := s.allocateDevice(ctx, tx, body.InstanceID)
		if err != nil {
			return err
		}
		created.InstanceID = device
		if err := tx.QueryRow(ctx, `SELECT username FROM users WHERE id=$1 AND role='tenant' AND enabled FOR SHARE`, body.TenantID).
			Scan(&created.TenantName); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return fail(422, "请选择启用的租户账号")
			}
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT statement_timestamp()`).Scan(&created.StartsAt); err != nil {
			return err
		}
		created.EndsAt = body.EndsAt.UTC().Truncate(time.Microsecond)
		if !created.EndsAt.After(created.StartsAt) || created.EndsAt.Year() > 9999 {
			return fail(422, "到期时间必须在将来")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rentals(id,instance_id,tenant_id,starts_at,ends_at) VALUES($1,$2,$3,$4,$5)`,
			created.ID, created.InstanceID, body.TenantID, created.StartsAt, created.EndsAt); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return fail(409, "该实例已有生效租约")
			}
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rental_pool SET state='leased',updated_at=statement_timestamp() WHERE instance_id=$1`, created.InstanceID); err != nil {
			return err
		}
		return audit(ctx, tx, actor, "rental.issued", created.ID)
	}, func() { s.endInstancePreviews(created.InstanceID) }); err != nil {
		return err
	}
	writeJSON(w, 201, map[string]any{"id": created.ID, "instance_id": created.InstanceID,
		"tenant_id": created.TenantID, "starts_at": created.StartsAt, "ends_at": created.EndsAt})
	return nil
}

func (s *Server) updateRentalDeadline(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Expected *time.Time `json:"expected_ends_at"`
		EndsAt   time.Time  `json:"ends_at"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	end := body.EndsAt.UTC().Truncate(time.Microsecond)
	if end.IsZero() || end.Year() > 9999 {
		return fail(422, "请填写有效的到期时间")
	}
	ctx, key := r.Context(), r.PathValue("rental")
	var instance, tenant string
	var shorten bool
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var status, poolState string
		var oldEnd, now time.Time
		err := tx.QueryRow(ctx, `SELECT r.instance_id,r.tenant_id,r.status,p.state,r.ends_at,clock_timestamp()
			FROM rentals r JOIN rental_pool p ON p.instance_id=r.instance_id
			WHERE r.id=$1 AND NOT EXISTS(SELECT 1 FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=r.instance_id AND h.template_identity IS NOT NULL AND i.vm_index='0') FOR UPDATE OF p,r`, key).Scan(&instance, &tenant, &status, &poolState, &oldEnd, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "租约不可用")
		}
		if err != nil {
			return err
		}
		if status != "active" || poolState != "leased" || !oldEnd.After(now) {
			return fail(409, "只有生效中的租约可以修改期限")
		}
		if !end.After(now) {
			return fail(422, "到期时间必须在将来")
		}
		if body.Expected != nil && !body.Expected.Equal(oldEnd) && !end.Equal(oldEnd) {
			return fail(409, "租约期限已变更，请刷新核对")
		}
		if end.Equal(oldEnd) {
			return nil
		}
		result, err := tx.Exec(ctx, `UPDATE rentals SET ends_at=$1
			WHERE id=$2 AND status='active' AND ends_at>clock_timestamp() AND $1>clock_timestamp()`, end, key)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "到期状态已变化，请刷新后再试")
		}
		shorten = end.Before(oldEnd)
		return audit(ctx, tx, actor, "rental.expiry_changed", key)
	}, func() {
		if shorten {
			s.run.limitRental(instance, tenant, end)
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) listRentals(w http.ResponseWriter, r *http.Request) error {
	account, err := s.identify(r, false, false)
	if err != nil {
		return err
	}
	if account.Role != "tenant" {
		return fail(403, "需要租户账号")
	}
	rows, err := s.db.Query(r.Context(), `SELECT r.id,r.instance_id,i.name,i.vm_index,r.starts_at,r.ends_at,(h.template_identity IS NOT NULL AND i.vm_index='0'),`+reminderSQL+`
		FROM rentals r JOIN instances i ON i.id=r.instance_id JOIN hosts h ON h.id=i.host_id
		WHERE r.tenant_id=$1 AND r.status='active' AND r.ends_at>statement_timestamp() ORDER BY r.ends_at`, account.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	result := []rental{}
	for rows.Next() {
		var entry rental
		entry.TenantID, entry.TenantName = account.ID, account.Username
		if err := rows.Scan(&entry.ID, &entry.InstanceID, &entry.InstanceName, &entry.InstanceIndex, &entry.StartsAt, &entry.EndsAt, &entry.Reserved, &entry.ReminderDays); err != nil {
			return err
		}
		result = append(result, entry)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, 200, result)
	return nil
}

func (s *Server) returnRental(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	if actor.Role != "tenant" && actor.Role != "admin" {
		return fail(403, "需要租户或管理员账号")
	}
	ctx, key := r.Context(), r.PathValue("rental")
	var device string
	changed := false
	if err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var state string
		err := tx.QueryRow(ctx, `SELECT instance_id,status FROM rentals
			WHERE id=$1 AND ($2='admin' OR tenant_id=$3)
 AND NOT EXISTS(SELECT 1 FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=rentals.instance_id AND h.template_identity IS NOT NULL AND i.vm_index='0')`, key, actor.Role, actor.ID).Scan(&device, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "租约不可用")
		}
		if err != nil || state != "active" {
			return err
		}
		if _, _, err := lockPoolDevice(ctx, tx, device); err != nil {
			return err
		}
		status := "returned"
		if actor.Role == "admin" {
			status = "terminated"
		}
		err = tx.QueryRow(ctx, `UPDATE rentals r SET status=CASE WHEN ends_at<=statement_timestamp() THEN 'expired' ELSE $2 END,
			shutdown_identity=CASE WHEN ends_at<=statement_timestamp() THEN (
				SELECT i.binding_identity FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=r.instance_id AND h.auto_shutdown
			) END,closed_at=statement_timestamp() WHERE id=$1 AND status='active' RETURNING status`, key, status).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE rental_pool SET state='cleaning',updated_at=statement_timestamp() WHERE instance_id=$1`, device); err != nil {
			return err
		}
		changed = true
		return audit(ctx, tx, actor, "rental."+status, key)
	}); err != nil {
		return err
	}
	if changed {
		s.endInstancePreviews(device)
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) expireRentals(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Keep the state transition and the expiry audit in the same transaction.
	rows, err := s.db.Query(ctx, `
		WITH due AS MATERIALIZED (
			SELECT r.id FROM rental_pool p JOIN rentals r ON r.instance_id=p.instance_id
			WHERE r.status='active' AND r.ends_at<=statement_timestamp()
			ORDER BY p.instance_id FOR UPDATE OF p SKIP LOCKED
		), ended AS (
			UPDATE rentals r SET status='expired',closed_at=statement_timestamp(),shutdown_identity=(
				SELECT i.binding_identity FROM instances i JOIN hosts h ON h.id=i.host_id WHERE i.id=r.instance_id AND h.auto_shutdown
			)
			FROM due WHERE r.id=due.id AND r.status='active' RETURNING r.id,r.instance_id
		), reclaim AS (
			UPDATE rental_pool p SET state='cleaning',updated_at=statement_timestamp()
			FROM ended WHERE ended.instance_id=p.instance_id
		), recorded AS (
			INSERT INTO audit(occurred,actor,action,target)
			SELECT statement_timestamp(),'system','rental.expired',id FROM ended
		) SELECT instance_id FROM ended`)
	if err != nil {
		return err
	}
	instances, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, device := range instances {
		s.endInstancePreviews(device)
	}
	return nil
}

func (s *Server) endInstancePreviews(device string) {
	s.run.stop(func(current preview) bool { return current.instance == device })
	delete(s.run.captures, device)
}

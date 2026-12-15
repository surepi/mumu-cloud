package platform

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"mumu-cloud/internal/hostops"
)

func audit(ctx context.Context, tx pgx.Tx, actor user, action, target string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit (occurred,actor,action,target) VALUES($1,$2,$3,$4)`, time.Now(), actor.Username, action, target)
	return err
}

func (s *Server) adminWrite(r *http.Request, change func(pgx.Tx, user) error, committed func()) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	admin, err := s.identify(r, true, true)
	if err != nil {
		return err
	}
	if err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error { return change(tx, admin) }); err != nil {
		return err
	}
	if committed != nil {
		committed()
	}
	return nil
}

type host struct {
	Alias string `json:"alias"`
	updateDashboard
	TemplateReady   bool         `json:"template_ready"`
	RecycleTemplate string       `json:"recycle_template"`
	TestedTemplates []string     `json:"tested_templates"`
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	LastSeen        *float64     `json:"last_seen"`
	DiscoveryOK     bool         `json:"discovery_ok"`
	Version         *string      `json:"version"`
	Enabled         bool         `json:"enabled"`
	Online          bool         `json:"online"`
	AutoPool        bool         `json:"auto_pool"`
	Ops             hostops.Info `json:"ops"`
	JobKind         string       `json:"job_kind,omitempty"`
	JobStatus       string       `json:"job_status,omitempty"`
	JobDetail       string       `json:"job_detail,omitempty"`
	Wake            bool         `json:"wake,omitempty"`
}

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT h.id,h.name,h.last_seen,h.discovery_ok,h.version,h.token_hash IS NOT NULL,
		h.token_hash IS NOT NULL AND h.last_seen IS NOT NULL AND h.last_seen>$1,h.auto_pool,h.agent_info,h.recycle_template,h.manual_update,h.version_changed_at,h.update_checked_at,h.update_request,h.update_requested_at,h.update_target,h.update_started_at,h.update_error,
 EXISTS(SELECT 1 FROM instances z WHERE z.host_id=h.id AND z.local_id='win-0'
 AND z.vm_index='0' AND z.binding_identity=h.template_identity AND z.state='stopped'
 AND NOT EXISTS(SELECT 1 FROM rentals r WHERE r.instance_id=z.id AND r.status='active')),
 ARRAY(SELECT DISTINCT t.template FROM host_jobs t WHERE t.host_id=h.id AND t.kind='provision'
 AND t.replacing_id IS NOT NULL AND t.status='succeeded' ORDER BY t.template),
		COALESCE(j.kind,''),COALESCE(j.status,''),COALESCE(j.detail,'')
		FROM hosts h LEFT JOIN LATERAL (SELECT kind,status,detail FROM host_jobs WHERE host_id=h.id
		ORDER BY requested_at DESC,id DESC LIMIT 1) j ON true ORDER BY h.name,h.id`, time.Now().Add(-hostTTL))
	if err != nil {
		return err
	}
	defer rows.Close()
	latest := s.latestAgent()
	result := []host{}
	for rows.Next() {
		var h host
		var last *time.Time
		if err := rows.Scan(&h.ID, &h.Name, &last, &h.DiscoveryOK, &h.Version, &h.Enabled, &h.Online, &h.AutoPool,
			&h.Ops, &h.RecycleTemplate, &h.Manual, &h.Changed, &h.Checked, &h.request, &h.requested, &h.target, &h.started, &h.Detail, &h.TemplateReady, &h.TestedTemplates, &h.JobKind, &h.JobStatus, &h.JobDetail); err != nil {
			return err
		}
		h.Alias = h.Name
		if h.Ops.DeviceName != "" {
			h.Name = h.Ops.DeviceName
		}
		h.Latest = latest
		h.classify(h.Version, time.Now())
		h.LastSeen = epoch(last)
		_, h.Wake = s.wakeTargets[h.ID]
		result = append(result, h)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, 200, result)
	return nil
}

func (s *Server) setHostAutoPool(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if body.Enabled == nil {
		return fail(422, "请选择是否开启自动入池")
	}
	ctx, key := r.Context(), r.PathValue("host")
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		result, err := tx.Exec(ctx, `UPDATE hosts SET auto_pool=$2 WHERE id=$1`, key, *body.Enabled)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(404, "")
		}
		action := "host.auto_pool.disabled"
		if *body.Enabled {
			action = "host.auto_pool.enabled"
		}
		return audit(ctx, tx, actor, action, key)
	}, nil); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) createHost(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name string `json:"name"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	body.Name = strings.TrimSpace(body.Name)
	key, value := id(), token()
	if body.Name == "" {
		body.Name = "Windows-" + key[:8]
	}
	if !short(body.Name, 120) {
		return fail(422, "请输入主机名称")
	}
	ctx := r.Context()
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		if _, err := tx.Exec(ctx, `INSERT INTO hosts (id,name,token_hash) VALUES($1,$2,$3)`, key, body.Name, digest(value)); err != nil {
			return err
		}
		return audit(ctx, tx, actor, "host.created", key)
	}, nil); err != nil {
		return err
	}
	writeJSON(w, 201, map[string]string{"id": key, "name": body.Name, "token": value})
	return nil
}

func (s *Server) changeToken(r *http.Request, value string) error {
	key, action := r.PathValue("host"), "host.revoked"
	var hashed *string
	if value != "" {
		hash := digest(value)
		hashed, action = &hash, "host.rotated"
	}
	ctx := r.Context()
	var instances []string
	return s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		result, err := tx.Exec(ctx, `UPDATE hosts SET token_hash=$1,last_seen=NULL,discovery_ok=false WHERE id=$2`, hashed, key)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(404, "")
		}
		rows, err := tx.Query(ctx, `SELECT id FROM instances WHERE host_id=$1`, key)
		if err != nil {
			return err
		}
		instances, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		return audit(ctx, tx, actor, action, key)
	}, func() {
		for _, device := range instances {
			delete(s.run.captures, device)
		}
	})
}

func (s *Server) rotateHost(w http.ResponseWriter, r *http.Request) error {
	value := token()
	if err := s.changeToken(r, value); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]string{"id": r.PathValue("host"), "token": value})
	return nil
}

func (s *Server) revokeHost(w http.ResponseWriter, r *http.Request) error {
	if err := s.changeToken(r, ""); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT id,username,role,enabled,tenant_control FROM users ORDER BY username`)
	if err != nil {
		return err
	}
	defer rows.Close()
	result := []user{}
	for rows.Next() {
		var u user
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.Enabled, &u.TenantControl); err != nil {
			return err
		}
		result = append(result, u)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, 200, result)
	return nil
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, true, true); err != nil {
		return err
	}
	var body struct {
		credentials
		Role string `json:"role"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !validUsername(body.Username) || !validNewPassword(body.Password) {
		return fail(422, "账号或密码格式无效")
	}
	if body.Role == "" {
		body.Role = "viewer"
	}
	if body.Role != "viewer" && body.Role != "tenant" {
		return fail(422, "账号类型无效")
	}
	select {
	case s.hashSlots <- struct{}{}:
	default:
		return fail(429, "账号服务繁忙，请稍后重试")
	}
	hash := HashPassword(body.Password)
	<-s.hashSlots
	key := id()
	ctx := r.Context()
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		if _, err := tx.Exec(ctx, `INSERT INTO users(id,username,password_hash,role) VALUES($1,$2,$3,$4)`, key, body.Username, hash, body.Role); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return fail(409, "账号已存在")
			}
			return err
		}
		return audit(ctx, tx, actor, body.Role+".created", key)
	}, nil); err != nil {
		return err
	}
	writeJSON(w, 201, map[string]string{"id": key, "username": body.Username, "role": body.Role})
	return nil
}

func (s *Server) setTenantControl(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if body.Enabled == nil {
		return fail(422, "缺少操控权限状态")
	}
	ctx, key, enabled := r.Context(), r.PathValue("user"), *body.Enabled
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		result, err := tx.Exec(ctx, `UPDATE users SET tenant_control=$2 WHERE id=$1 AND role='tenant' AND (enabled OR NOT $2)`, key, enabled)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "请选择有效租户，停用账号不能开启操控")
		}
		action := "tenant.control_disabled"
		if enabled {
			action = "tenant.control_enabled"
		}
		return audit(ctx, tx, actor, action, key)
	}, func() {
		if !enabled {
			// Invalidate pending inputs across all sessions without interrupting playback.
			for id, v := range s.run.previews {
				if v.user == key {
					s.revokeClipboard(id, v.instance)
					v.inputEpoch++
					s.run.previews[id] = v
				}
			}
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) enableUser(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if body.Enabled == nil {
		return fail(422, "缺少启用状态")
	}
	ctx, key, enabled := r.Context(), r.PathValue("user"), *body.Enabled
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var role string
		err := tx.QueryRow(ctx, `UPDATE users SET enabled=$1 WHERE id=$2 AND role IN ('viewer','tenant') RETURNING role`, enabled, key).Scan(&role)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "")
		}
		if err != nil {
			return err
		}
		action := role + ".enabled"
		if !enabled {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, key); err != nil {
				return err
			}
			action = role + ".disabled"
		}
		return audit(ctx, tx, actor, action, key)
	}, func() {
		if !enabled {
			s.run.stop(func(view preview) bool { return view.user == key })
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) listGrants(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	ctx, key := r.Context(), r.PathValue("user")
	var viewer bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='viewer')`, key).Scan(&viewer); err != nil {
		return err
	}
	if !viewer {
		return fail(404, "")
	}
	rows, err := s.db.Query(ctx, `SELECT instance_id FROM grants WHERE user_id=$1 ORDER BY instance_id`, key)
	if err != nil {
		return err
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if values == nil {
		values = []string{}
	}
	writeJSON(w, 200, values)
	return nil
}

func (s *Server) grantInstance(w http.ResponseWriter, r *http.Request) error {
	ctx, viewer, instance := r.Context(), r.PathValue("user"), r.PathValue("instance")
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='viewer')`, viewer).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fail(404, "")
		}
		if _, err := accessEnd(ctx, tx, actor, instance); err != nil {
			return err
		}
		var pooled bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM rental_pool WHERE instance_id=$1)`, instance).Scan(&pooled); err != nil {
			return err
		}
		if pooled {
			return fail(409, "入池实例由租约授权")
		}
		result, err := tx.Exec(ctx, `INSERT INTO grants(user_id,instance_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, viewer, instance)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return audit(ctx, tx, actor, "grant.added", viewer+"/"+instance)
	}, nil); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) revokeInstance(w http.ResponseWriter, r *http.Request) error {
	ctx, viewer, instance := r.Context(), r.PathValue("user"), r.PathValue("instance")
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		result, err := tx.Exec(ctx, `DELETE FROM grants WHERE user_id=$1 AND instance_id=$2`, viewer, instance)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return audit(ctx, tx, actor, "grant.revoked", viewer+"/"+instance)
	}, func() {
		s.run.stop(func(view preview) bool { return view.user == viewer && view.instance == instance })
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

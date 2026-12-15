package platform

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// These fields are only exposed by the administrator directory.
type tenantProfile struct {
	Nickname string `json:"nickname"`
	Contact  string `json:"contact"`
	Note     string `json:"note"`
}

func (p *tenantProfile) validate() error {
	p.Nickname, p.Contact, p.Note = strings.TrimSpace(p.Nickname), strings.TrimSpace(p.Contact), strings.TrimSpace(p.Note)
	if utf8.RuneCountInString(p.Nickname) > 80 || utf8.RuneCountInString(p.Contact) > 160 || utf8.RuneCountInString(p.Note) > 500 || strings.ContainsAny(p.Nickname+p.Contact, "\r\n") || strings.ContainsRune(p.Nickname+p.Contact+p.Note, 0) {
		return fail(422, "请检查昵称、联系方式和备注的长度与格式")
	}
	return nil
}

func (s *Server) tenantDirectory(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	q := r.URL.Query()
	page, err := pagination(q.Get("page"), 1, 1000000)
	if err != nil {
		return err
	}
	size, err := pagination(q.Get("size"), 20, 100)
	if err != nil {
		return err
	}
	state, search := q.Get("state"), strings.TrimSpace(q.Get("q"))
	switch state {
	case "", "leased", "idle", "disabled", "deleted":
	default:
		return fail(422, "租户状态无效")
	}
	if len(search) > 512 || strings.ContainsRune(search, 0) {
		return fail(422, "搜索内容无效")
	}
	var data json.RawMessage
	err = s.db.QueryRow(r.Context(), `
 WITH leases AS (
   SELECT r.tenant_id, r.ends_at, i.vm_index,i.name,`+displayHost+` AS host_name
   FROM rentals r JOIN instances i ON i.id=r.instance_id JOIN hosts h ON h.id=i.host_id
   WHERE r.status='active' AND r.ends_at>statement_timestamp()
 ), directory AS (
   SELECT u.id,u.username,u.enabled,u.role,u.tenant_control,u.nickname,u.contact,u.internal_note AS note,u.profile_version,u.deleted_at,
    COALESCE(l.items,'[]') AS leases,
    EXISTS(SELECT 1 FROM orders o WHERE o.tenant_id=u.id AND o.confirmed_at IS NULL AND o.cancelled_at IS NULL) AS pending_order
   FROM users u LEFT JOIN (
    SELECT tenant_id,json_agg(json_build_object('vm_index',vm_index,'name',name,'host_name',host_name,'ends_at',ends_at) ORDER BY ends_at,host_name,vm_index) items,
     bool_or(strpos(lower(concat_ws(' ',host_name,'#'||vm_index,name)),lower($2))>0) matches
    FROM leases GROUP BY tenant_id
   ) l ON l.tenant_id=u.id
   WHERE u.role='tenant' AND (u.deleted_at IS NOT NULL)=($1='deleted')
   AND CASE $1 WHEN 'leased' THEN l.items IS NOT NULL WHEN 'idle' THEN l.items IS NULL AND u.enabled WHEN 'disabled' THEN NOT u.enabled ELSE true END
   AND ($2='' OR l.matches OR strpos(lower(concat_ws(' ',u.username,u.nickname,u.contact,u.internal_note)),lower($2))>0)
 )
 SELECT json_build_object('total',(SELECT count(*) FROM directory),'items',COALESCE((SELECT json_agg(d) FROM
 (SELECT * FROM directory ORDER BY deleted_at DESC,username,id LIMIT $3 OFFSET $4) d),'[]'))`, state, search, size, (page-1)*size).Scan(&data)
	if err != nil {
		return err
	}
	writeJSON(w, 200, data)
	return nil
}

func (s *Server) editTenant(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		tenantProfile
		Username string `json:"username"`
		Version  int64  `json:"profile_version"`
	}
	if err := readJSON(w, r, 8192, &body); err != nil {
		return err
	}
	if !validUsername(body.Username) || body.Version < 1 {
		return fail(422, "请填写有效的用户名并刷新租户资料")
	}
	if err := body.validate(); err != nil {
		return err
	}
	ctx, key := r.Context(), r.PathValue("tenant")
	renamed := false
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var old string
		err := tx.QueryRow(ctx, `SELECT username FROM users WHERE id=$1 AND role='tenant' AND deleted_at IS NULL AND profile_version=$2 FOR UPDATE`, key, body.Version).Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(409, "租户资料已变化，请关闭后重新编辑")
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET username=$2,nickname=$3,contact=$4,internal_note=$5,profile_version=profile_version+1 WHERE id=$1`, key, body.Username, body.Nickname, body.Contact, body.Note)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return fail(409, "用户名已被使用，请检查租户和回收站")
		}
		if err != nil {
			return err
		}
		renamed = old != body.Username
		if renamed {
			if _, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, key); err != nil {
				return err
			}
			return audit(ctx, tx, actor, "tenant.renamed", key)
		}
		return audit(ctx, tx, actor, "tenant.edited", key)
	}, func() {
		if renamed {
			s.run.stop(func(v preview) bool { return v.user == key })
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) archiveTenant(w http.ResponseWriter, r *http.Request) error {
	ctx, key := r.Context(), r.PathValue("tenant")
	restore := r.Method == http.MethodPost
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		var archived bool
		err := tx.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM users WHERE id=$1 AND role='tenant' FOR UPDATE`, key).Scan(&archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail(404, "租户不存在")
		}
		if err != nil {
			return err
		}
		if archived != restore {
			return fail(409, "租户状态已变化，请刷新")
		}
		if restore {
			if _, err = tx.Exec(ctx, `UPDATE users SET deleted_at=NULL,profile_version=profile_version+1 WHERE id=$1`, key); err != nil {
				return err
			}
			return audit(ctx, tx, actor, "tenant.restored", key)
		}
		var leased, pending bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM rentals WHERE tenant_id=$1 AND status='active'),EXISTS(SELECT 1 FROM orders WHERE tenant_id=$1 AND confirmed_at IS NULL AND cancelled_at IS NULL)`, key).Scan(&leased, &pending)
		if err != nil {
			return err
		}
		if leased {
			return fail(409, "请先结束该租户的租约")
		}
		if pending {
			return fail(409, "请先处理该租户的待确认订单")
		}
		if _, err = tx.Exec(ctx, `UPDATE users SET deleted_at=clock_timestamp(),enabled=false,tenant_control=false,profile_version=profile_version+1 WHERE id=$1`, key); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, key); err != nil {
			return err
		}
		return audit(ctx, tx, actor, "tenant.archived", key)
	}, func() {
		if !restore {
			s.run.stop(func(v preview) bool { return v.user == key })
		}
	}); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

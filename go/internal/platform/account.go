package platform

import (
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Store only coarse device information, never the full user-agent or proxy headers.
func deviceLabel(ua string) string {
	label := func(pairs ...string) string {
		for i := 0; i < len(pairs); i += 2 {
			if strings.Contains(ua, pairs[i]) {
				return pairs[i+1]
			}
		}
		return "未知"
	}
	os := label("Android", "Android", "iPhone", "iPhone", "iPad", "iPad", "Windows", "Windows", "Macintosh", "macOS", "Linux", "Linux")
	browser := label("Edg", "Edge", "Firefox", "Firefox", "FxiOS", "Firefox", "Chrome", "Chrome", "CriOS", "Chrome", "Safari", "Safari")
	return os + " / " + browser
}

// The admin route only manages non-admin users. Self-service never accepts a target ID.
func (s *Server) accountTarget(r *http.Request, write bool) (user, string, error) {
	key := r.PathValue("user")
	actor, err := s.identify(r, write, key != "")
	if err != nil {
		return actor, "", err
	}
	if key == "" {
		return actor, actor.ID, nil
	}
	var ok bool
	err = s.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='tenant' AND deleted_at IS NULL)`, key).Scan(&ok)
	if err == nil && !ok {
		err = fail(404, "账号不存在或不允许管理")
	}
	return actor, key, err
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) error {
	actor, target, err := s.accountTarget(r, true)
	if err != nil {
		return err
	}
	var body struct {
		Old string `json:"current_password"`
		New string `json:"new_password"`
	}
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !validNewPassword(body.New) {
		return fail(422, "新密码需要 12 至 256 个字符")
	}
	self := actor.ID == target
	if self && !s.allowAttempt("password:"+target) {
		return fail(429, "验证次数过多，请稍后重试")
	}
	ctx := r.Context()
	var stored string
	if err = s.db.QueryRow(ctx, "SELECT password_hash FROM users WHERE id=$1", target).Scan(&stored); err != nil {
		return err
	}
	select {
	case s.hashSlots <- struct{}{}:
	default:
		return fail(429, "账号服务繁忙，请稍后重试")
	}
	defer func() { <-s.hashSlots }()
	if self && (!short(body.Old, 256) || !checkPassword(stored, body.Old)) {
		return fail(403, "当前密码不正确")
	}
	if self && body.Old == body.New {
		return fail(422, "新密码不能与原密码相同")
	}
	hash := HashPassword(body.New)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Recheck after hashing: a concurrent reset or forced logout may have revoked us.
	verified, err := s.identify(r, true, !self)
	if err != nil {
		return err
	}
	if verified.ID != actor.ID {
		return fail(403, "会话已变化")
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE users SET password_hash=$1 WHERE id=$2 AND password_hash=$3 AND deleted_at IS NULL`, hash, target, stored)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "密码已变更，请刷新")
		}
		if _, err = tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", target); err != nil {
			return err
		}
		action := "password.reset"
		if self {
			action = "password.changed"
		}
		return audit(ctx, tx, actor, action, target)
	})
	if err != nil {
		return err
	}
	s.run.stop(func(v preview) bool { return v.user == target })
	if self {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.secureCookies, SameSite: http.SameSiteStrictMode})
	}
	w.WriteHeader(204)
	return nil
}

type sessionInfo struct {
	ID      string     `json:"id"`
	Device  string     `json:"device"`
	Current bool       `json:"current"`
	Created *time.Time `json:"created_at"`
	Expires time.Time  `json:"expires"`
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) error {
	actor, key, err := s.accountTarget(r, false)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT public_id::text,device,token_hash=$2 AS current_session,created_at,expires
 FROM sessions WHERE user_id=$1 AND expires>statement_timestamp()
 ORDER BY current_session DESC,expires DESC,public_id`, key, actor.session)
	if err != nil {
		return err
	}
	result, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sessionInfo])
	if err != nil {
		return err
	}
	writeJSON(w, 200, result)
	return nil
}

func (s *Server) revokeSessions(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	actor, key, err := s.accountTarget(r, true)
	if err != nil {
		return err
	}
	ctx, selected := r.Context(), r.PathValue("session")
	all := selected == "others" && key == actor.ID || selected == "all" && key != actor.ID
	revoked := map[string]bool{}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM sessions WHERE user_id=$1 AND token_hash<>$2
 AND ($3 OR public_id::text=$4) RETURNING token_hash`, key, actor.session, all, selected)
		if err != nil {
			return err
		}
		hashes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(hashes) == 0 && !all {
			return fail(404, "会话不存在或为当前会话")
		}
		for _, hash := range hashes {
			revoked[hash] = true
		}
		if len(hashes) == 0 {
			return nil
		}
		return audit(ctx, tx, actor, "session.revoked", key+"/"+selected)
	})
	if err != nil {
		return err
	}
	s.run.stop(func(v preview) bool { return revoked[v.session] })
	w.WriteHeader(204)
	return nil
}

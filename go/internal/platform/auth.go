package platform

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/argon2"
)

type user struct {
	TenantControl bool   `json:"tenant_control"`
	ID            string `json:"id"`
	Username      string `json:"username"`
	Role          string `json:"role"`
	Enabled       bool   `json:"enabled"`
	session       string
	csrf          string
	expires       time.Time
}

func (u user) canControl() bool {
	return u.Role == "admin" || u.Role == "tenant" && u.TenantControl
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func HashPassword(password string) string {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	hash := argon2.IDKey([]byte(password), salt, 3, 65536, 4, 32)
	return fmt.Sprintf("$argon2id$v=19$m=65536,t=3,p=4$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(hash))
}

func checkPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" {
		return false
	}
	params := make(map[string]int)
	for _, entry := range strings.Split(parts[3], ",") {
		key, value, ok := strings.Cut(entry, "=")
		number, err := strconv.Atoi(value)
		if !ok || err != nil {
			return false
		}
		params[key] = number
	}
	m, t, p := params["m"], params["t"], params["p"]
	if m < 8 || m > 262144 || t < 1 || t > 10 || p < 1 || p > 16 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) < 16 || len(expected) > 64 {
		return false
	}
	actual := argon2.IDKey([]byte(password), salt, uint32(t), uint32(m), uint8(p), uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

func CreateAdmin(ctx context.Context, db *pgxpool.Pool, username, password string) error {
	if !validUsername(username) || !validNewPassword(password) {
		return fmt.Errorf("账号需使用 1 到 80 个英文字母、数字或 . _ -，密码需为 12 到 256 个字符")
	}
	_, err := db.Exec(ctx, `INSERT INTO users(id, username, password_hash, role) VALUES ($1,$2,$3,'admin')`,
		id(), username, HashPassword(password))
	return err
}

func validUsername(value string) bool { return short(value, 80) && localID.MatchString(value) }
func validNewPassword(value string) bool {
	return short(value, 256) && utf8.RuneCountInString(value) >= 12
}

func (s *Server) identify(r *http.Request, mutation, admin bool) (user, error) {
	var result user
	cookie, err := r.Cookie(cookieName)
	if err != nil || !tokenPattern.MatchString(cookie.Value) {
		return result, fail(401, "请登录")
	}
	result.session = digest(cookie.Value)
	err = s.db.QueryRow(r.Context(), `SELECT u.id,u.username,u.role,u.enabled,u.tenant_control,s.csrf,s.expires
		FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.token_hash=$1 AND s.expires>$2 AND u.enabled`, result.session, time.Now()).
		Scan(&result.ID, &result.Username, &result.Role, &result.Enabled, &result.TenantControl, &result.csrf, &result.expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, fail(401, "请登录")
	}
	if err != nil {
		return result, err
	}
	if mutation && subtle.ConstantTimeCompare([]byte(result.csrf), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
		return result, fail(403, "请求校验失败")
	}
	if admin && result.Role != "admin" {
		return result, fail(403, "需要管理员权限")
	}
	return result, nil
}

func identityResponse(u user) map[string]string {
	return map[string]string{"username": u.Username, "role": u.Role, "csrf": u.csrf}
}

func (s *Server) allowAttempt(address string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := time.Now()
	for key, values := range s.attempts {
		if len(values) == 0 || now.Sub(values[len(values)-1]) >= time.Minute {
			delete(s.attempts, key)
		}
	}
	recent := s.attempts[address]
	for len(recent) > 0 && now.Sub(recent[0]) >= time.Minute {
		recent = recent[1:]
	}
	if len(recent) >= 10 {
		return false
	}
	s.attempts[address] = append(recent, now)
	return true
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var body credentials
	if err := readJSON(w, r, 4096, &body); err != nil {
		return err
	}
	if !short(body.Username, 80) || !short(body.Password, 256) {
		return fail(422, "请输入账号和密码")
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	if !s.allowAttempt(ip) {
		return fail(429, "登录尝试过多，请稍后重试")
	}
	select {
	case s.hashSlots <- struct{}{}:
	default:
		return fail(429, "登录繁忙，请稍后重试")
	}
	var result user
	var stored string
	err = s.db.QueryRow(r.Context(), `SELECT id,username,password_hash,role,enabled FROM users WHERE username=$1`, body.Username).
		Scan(&result.ID, &result.Username, &stored, &result.Role, &result.Enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		stored = s.dummyHash
	}
	ok := (err == nil || errors.Is(err, pgx.ErrNoRows)) && checkPassword(stored, body.Password)
	<-s.hashSlots
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if !ok || !result.Enabled {
		return fail(401, "用户名或密码错误")
	}

	clear := ""
	if cookie, err := r.Cookie(cookieName); err == nil && tokenPattern.MatchString(cookie.Value) {
		clear = digest(cookie.Value)
	}
	value := token()
	result.csrf = token()
	result.session = digest(value)
	now := time.Now()
	result.expires = now.Add(sessionTTL)

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		var enabled bool
		var current string
		if err := tx.QueryRow(r.Context(), `SELECT enabled AND username=$2,password_hash FROM users WHERE id=$1 FOR UPDATE`, result.ID, body.Username).Scan(&enabled, &current); err != nil {
			return err
		}
		if !enabled || current != stored {
			return fail(401, "用户名或密码错误")
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE expires<=$1 OR token_hash=$2`, now, clear); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO sessions(token_hash,user_id,csrf,expires,created_at,device) VALUES($1,$2,$3,$4,$5,$6)`, result.session, result.ID, result.csrf, result.expires, now, deviceLabel(r.UserAgent()))
		return err
	}); err != nil {
		return err
	}
	if clear != "" {
		s.run.stop(func(view preview) bool { return view.session == clear })
	}
	s.loginMu.Lock()
	delete(s.attempts, ip)
	s.loginMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: int(sessionTTL.Seconds()), HttpOnly: true, Secure: s.secureCookies, SameSite: http.SameSiteStrictMode})
	writeJSON(w, 200, identityResponse(result))
	return nil
}

func (s *Server) session(w http.ResponseWriter, r *http.Request) error {
	result, err := s.identify(r, false, false)
	if err != nil {
		return err
	}
	writeJSON(w, 200, identityResponse(result))
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `DELETE FROM sessions WHERE token_hash=$1`, result.session); err != nil {
		return err
	}
	s.run.stop(func(view preview) bool { return view.session == result.session })
	http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.secureCookies, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(204)
	return nil
}

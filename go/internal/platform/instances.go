package platform

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

const displayHost = `COALESCE(NULLIF(h.agent_info->>'device_name',''),h.name)`

const instanceSelect = `
	SELECT i.id,i.host_id,i.name,i.vm_index,i.last_seen,
	    CASE WHEN $2='admin' THEN ` + displayHost + ` WHEN $2='tenant' THEN '' ELSE h.name END AS host_name,h.last_seen,h.discovery_ok,
	    h.token_hash IS NOT NULL AND h.last_seen IS NOT NULL AND h.last_seen>$1 AS online,
	    CASE WHEN h.token_hash IS NULL OR h.last_seen IS NULL OR h.last_seen<=$1 OR NOT h.discovery_ok
	         THEN 'unknown' ELSE i.state END AS state,
	    i.capture_state, EXISTS(SELECT 1 FROM rental_pool p WHERE p.instance_id=i.id) AS pooled,
	    COALESCE($2='admin'
	        AND h.power_control AND h.discovery_ok AND h.token_hash IS NOT NULL
	        AND h.last_seen>$1 AND i.state<>'missing', false),
	    COALESCE(power.action,''), COALESCE(power.status,''), COALESCE(power.detail,''),
	    h.input_control,
     h.input_control AND COALESCE(h.agent_info->>'shortcuts'='true',false),
     h.input_control AND COALESCE(h.agent_info->>'clipboard'='true',false)
	FROM instances i JOIN hosts h ON h.id=i.host_id
	LEFT JOIN LATERAL (
	    SELECT action,status,detail FROM instance_power_tasks
	    WHERE instance_id=i.id AND $2='admin' ORDER BY requested_at DESC,id DESC LIMIT 1
	) power ON true`

var scope = instanceScope("$2", "$3")

func instanceScope(role, account string) string {
	return `(` + role + `='admin' OR (
		` + role + `='viewer' AND NOT EXISTS(SELECT 1 FROM rental_pool p WHERE p.instance_id=i.id)
		AND EXISTS(SELECT 1 FROM grants g WHERE g.user_id=` + account + ` AND g.instance_id=i.id)
	) OR (
		` + role + `='tenant' AND EXISTS(SELECT 1 FROM rentals rent WHERE rent.instance_id=i.id
			AND rent.tenant_id=` + account + ` AND rent.status='active' AND rent.ends_at>statement_timestamp())
	))`
}

type namedID struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type cardRental struct {
	State        string     `json:"state"`
	Ready        bool       `json:"ready"`
	Reserved     bool       `json:"reserved"`
	Tenant       *string    `json:"tenant,omitempty"`
	EndsAt       *time.Time `json:"ends_at,omitempty"`
	ReminderDays int        `json:"reminder_days"`
	Expired      bool       `json:"expired"`
}

type instance struct {
	Rental       *cardRental `json:"rental,omitempty"`
	Clipboard    bool        `json:"clipboard,omitempty"`
	ID           string      `json:"id"`
	HostID       string      `json:"host_id"`
	Name         string      `json:"name"`
	Index        string      `json:"vm_index"`
	Seen         *float64    `json:"instance_seen"`
	HostName     string      `json:"host_name"`
	HostSeen     *float64    `json:"host_seen"`
	DiscoveryOK  bool        `json:"discovery_ok"`
	Online       bool        `json:"host_online"`
	State        string      `json:"state"`
	CaptureState string      `json:"capture_state"`
	FrameAt      *float64    `json:"frame_at"`
	FrameFresh   bool        `json:"frame_fresh"`
	Pooled       bool        `json:"pooled"`
	PowerControl bool        `json:"power_control,omitempty"`
	PowerAction  string      `json:"power_action,omitempty"`
	PowerStatus  string      `json:"power_status,omitempty"`
	PowerDetail  string      `json:"power_detail,omitempty"`
	Shortcuts    bool        `json:"shortcuts,omitempty"`
	InputControl bool        `json:"input_control,omitempty"`
}

func (s *Server) scanInstance(actor user, row pgx.Row) (instance, error) {
	var value instance
	var seen, hostSeen *time.Time
	if err := row.Scan(&value.ID, &value.HostID, &value.Name, &value.Index, &seen, &value.HostName, &hostSeen,
		&value.DiscoveryOK, &value.Online, &value.State, &value.CaptureState, &value.Pooled,
		&value.PowerControl, &value.PowerAction, &value.PowerStatus, &value.PowerDetail, &value.InputControl, &value.Shortcuts, &value.Clipboard); err != nil {
		return value, err
	}
	if !actor.canControl() {
		value.Clipboard = false
		value.InputControl = false
		value.Shortcuts = false
	}
	value.Seen, value.HostSeen = epoch(seen), epoch(hostSeen)
	if value.State == "ready" {
		if capture := s.run.captures[value.ID]; capture != nil && !capture.received.IsZero() {
			value.FrameAt = epoch(&capture.received)
			value.FrameFresh = len(capture.frame) > 0 || capture.video != nil &&
				capture.video.publishing && !capture.received.IsZero()
		}
	} else {
		value.CaptureState = "idle"
	}
	return value, nil
}

func pagination(value string, fallback, maximum int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 1 || number > maximum {
		return 0, fail(422, "分页参数无效")
	}
	return number, nil
}

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request) error {
	query := r.URL.Query()
	page, err := pagination(query.Get("page"), 1, 1_000_000)
	if err != nil {
		return err
	}
	size, err := pagination(query.Get("size"), 50, 100)
	if err != nil {
		return err
	}
	state := query.Get("state")
	switch state {
	case "", "ready", "starting", "stopped", "missing", "unknown":
	default:
		return fail(422, "实例状态无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r, false, false)
	if err != nil {
		return err
	}
	now := time.Now()
	s.run.prune(now)
	ctx := r.Context()
	selection := `WITH filtered AS (` + instanceSelect + ` WHERE ` + scope + ` AND ($4='' OR h.id=$4))
		SELECT `
	args := []any{now.Add(-hostTTL), user.Role, user.ID, query.Get("host"), state}
	var total int
	if err := s.db.QueryRow(ctx, selection+`count(*) FROM filtered WHERE ($5='' OR state=$5)`, args...).Scan(&total); err != nil {
		return err
	}
	rows, err := s.db.Query(ctx, selection+`* FROM filtered WHERE ($5='' OR state=$5)
		ORDER BY 6, 2, CASE WHEN vm_index ~ '^[0-9]+$' THEN vm_index::numeric END, vm_index, 1 LIMIT $6 OFFSET $7`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []instance{}
	for rows.Next() {
		value, err := s.scanInstance(user, rows)
		if err != nil {
			return err
		}
		items = append(items, value)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	hosts := []namedID{}
	if user.Role == "tenant" {
		writeJSON(w, 200, map[string]any{"items": items, "total": total, "hosts": hosts})
		return nil
	}
	hostName := "h.name"
	if user.Role == "admin" {
		hostName = displayHost
		if len(items) > 0 {
			ids := make([]string, len(items))
			byID := make(map[string]*instance, len(items))
			for i := range items {
				ids[i] = items[i].ID
				byID[items[i].ID] = &items[i]
			}
			pool, err := s.poolDevices(ctx, now.Add(-hostTTL), ids)
			if err != nil {
				return err
			}
			for _, d := range pool {
				byID[d.ID].Rental = &cardRental{State: d.State, Ready: d.Ready, Reserved: d.Reserved,
					Tenant: d.Tenant, EndsAt: d.EndsAt, ReminderDays: d.ReminderDays, Expired: d.EndsAt != nil && !d.EndsAt.After(now)}
			}
		}
	}
	hostRows, err := s.db.Query(ctx, `SELECT DISTINCT h.id,`+hostName+` FROM instances i JOIN hosts h ON h.id=i.host_id
		WHERE `+instanceScope("$1", "$2")+` ORDER BY 2,h.id`, user.Role, user.ID)
	if err != nil {
		return err
	}
	defer hostRows.Close()
	for hostRows.Next() {
		var host namedID
		if err := hostRows.Scan(&host.ID, &host.Name); err != nil {
			return err
		}
		hosts = append(hosts, host)
	}
	if err := hostRows.Err(); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "hosts": hosts})
	return nil
}

func (s *Server) findInstance(ctx context.Context, user user, key string, now time.Time) (instance, error) {
	result, err := s.scanInstance(user, s.db.QueryRow(ctx, instanceSelect+` WHERE `+scope+` AND i.id=$4`,
		now.Add(-hostTTL), user.Role, user.ID, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return result, fail(404, "实例不可用")
	}
	return result, err
}

func accessEnd(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, user user, instance string) (*time.Time, error) {
	var expires *time.Time
	err := db.QueryRow(ctx, `SELECT (SELECT r.ends_at FROM rentals r
		WHERE $2='tenant' AND r.instance_id=i.id AND r.tenant_id=$3 AND r.status='active'
		AND r.ends_at>statement_timestamp()) FROM instances i WHERE i.id=$1 AND `+scope,
		instance, user.Role, user.ID).Scan(&expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fail(404, "实例不可用")
	}
	return expires, err
}

func previewLimit(account user, lease *time.Time) user {
	if lease != nil {
		account.expires = minTime(account.expires, *lease)
	}
	return account
}

func (s *Server) getInstance(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r, false, false)
	if err != nil {
		return err
	}
	now := time.Now()
	s.run.prune(now)
	value, err := s.findInstance(r.Context(), user, r.PathValue("instance"), now)
	if err != nil {
		return err
	}
	writeJSON(w, 200, value)
	return nil
}

func (s *Server) openPreview(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	instance := r.PathValue("instance")
	lease, err := accessEnd(r.Context(), s.db, user, instance)
	if err != nil {
		return err
	}
	now := time.Now()
	s.run.prune(now)
	open := 0
	for _, current := range s.run.previews {
		if current.session == user.session {
			open++
		}
	}
	if open >= 128 {
		return fail(429, "同时打开的预览过多")
	}
	device, err := s.findInstance(r.Context(), user, instance, now)
	if err != nil {
		return err
	}
	if s.agentUpdating(device.HostID, now) {
		return fail(409, "Agent 正在更新，请稍后重试")
	}
	mode := "frame"
	if s.run.videoHosts[device.HostID] {
		mode = "video"
	}
	writeJSON(w, 201, map[string]string{"id": s.run.open(instance, previewLimit(user, lease), now), "mode": mode})
	return nil
}

func (s *Server) ownerPreview(ctx context.Context, user user, key string, now time.Time) (preview, *time.Time, error) {
	s.run.prune(now)
	value, ok := s.run.previews[key]
	if !ok || value.session != user.session {
		return value, nil, fail(404, "预览已结束")
	}
	expires, err := accessEnd(ctx, s.db, user, value.instance)
	if err != nil {
		if e, ok := err.(apiError); ok && e.code == 404 {
			s.run.close(key)
		}
		return value, nil, err
	}
	return value, expires, nil
}

func (s *Server) renewPreview(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	now, key := time.Now(), r.PathValue("preview")
	view, lease, err := s.ownerPreview(r.Context(), user, key, now)
	if err != nil {
		return err
	}
	view.expires = minTime(now.Add(previewTTL), previewLimit(user, lease).expires)
	s.run.previews[key] = view
	w.WriteHeader(204)
	return nil
}

func (s *Server) closePreview(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, err := s.identify(r, true, false)
	if err != nil {
		return err
	}
	key := r.PathValue("preview")
	if view, ok := s.run.previews[key]; ok && view.session == user.session {
		s.run.close(key)
	}
	w.WriteHeader(204)
	return nil
}

func (s *Server) getFrame(w http.ResponseWriter, r *http.Request) error {
	s.mu.Lock()
	user, err := s.identify(r, false, false)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	now := time.Now()
	view, lease, err := s.ownerPreview(r.Context(), user, r.PathValue("preview"), now)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	device, err := s.findInstance(r.Context(), user, view.instance, now)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	var data []byte
	var ttl int64
	if s.run.videoHosts[device.HostID] {
		w.Header().Set("X-Preview-Mode", "video")
	}
	if capture := s.run.captures[view.instance]; capture != nil && device.State == "ready" && len(capture.frame) > 0 {
		data = capture.frame
		until := minTime(capture.received.Add(frameTTL), view.expires)
		if lease != nil {
			until = minTime(until, *lease)
		}
		ttl = time.Until(until).Milliseconds()
	}
	s.mu.Unlock()
	if len(data) == 0 || ttl <= 0 {
		w.WriteHeader(204)
		return nil
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Frame-TTL-Ms", strconv.FormatInt(ttl, 10))
	_, _ = w.Write(data)
	return nil
}

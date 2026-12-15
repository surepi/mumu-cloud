package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"mumu-cloud/internal/hostops"
)

func recordEvents(ctx context.Context, tx pgx.Tx, host string, body report) error {
	if len(body.Events) == 0 {
		return nil
	}
	if len(body.Events) > 32 {
		return fail(422, "运维日志数量超限")
	}
	for _, e := range body.Events {
		if !e.Valid() {
			return fail(422, "运维事件无效")
		}
	}
	raw, err := json.Marshal(body.Events)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO agent_events(host_id,run_id,seq,occurred,vm_index,code)
 SELECT $1,$2,e.seq,to_timestamp(e.at),coalesce(e.index,''),e.code
 FROM jsonb_to_recordset($3::jsonb) AS e(seq bigint,at bigint,index text,code text)
 ORDER BY e.seq ON CONFLICT DO NOTHING`, host, body.RunID, raw)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM agent_events WHERE host_id=$1 AND id <= (
 SELECT id FROM agent_events WHERE host_id=$1 ORDER BY id DESC OFFSET 500 LIMIT 1)`, host)
	return err
}

func (s *Server) agentOperations(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	q := r.URL.Query()
	hours, err := pagination(q.Get("hours"), 24, 720)
	if err != nil {
		return err
	}
	index := q.Get("index")
	if len(index) > 32 {
		return fail(422, "实例编号无效")
	}
	var result json.RawMessage
	err = s.db.QueryRow(r.Context(), `SELECT json_build_object('desired',h.desired_settings,
 'effective',h.agent_info->'settings','rejected',h.agent_info->'rejected','last_seen',h.last_seen,
 'streams',COALESCE((SELECT json_agg(x ORDER BY x.vm_index) FROM (
 SELECT i.vm_index,i.state,i.capture_state FROM instances i WHERE i.host_id=h.id AND i.state<>'missing'
 AND ($2='' OR i.vm_index=$2) ORDER BY (i.capture_state<>'idle') DESC,i.vm_index LIMIT 100) x),'[]'),
 'events',COALESCE((SELECT json_agg(e ORDER BY e.id DESC) FROM (
 SELECT id,occurred,vm_index,code FROM agent_events WHERE host_id=h.id AND ($2='' OR vm_index=$2)
 AND occurred>=statement_timestamp()-$3::int*interval '1 hour' ORDER BY id DESC LIMIT 100
 ) e),'[]')) FROM hosts h WHERE h.id=$1`, r.PathValue("host"), index, hours).Scan(&result)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(404, "主机不存在")
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, result)
	return nil
}

func (s *Server) setAgentSettings(w http.ResponseWriter, r *http.Request) error {
	var p hostops.Settings
	if err := readJSON(w, r, 4096, &p); err != nil {
		return err
	}
	if !p.Valid() {
		return fail(422, "并发数 1–32，长边 320–1920，帧率 5–60，码率 256–12000 kbps")
	}
	ctx, key := r.Context(), r.PathValue("host")
	if err := s.adminWrite(r, func(tx pgx.Tx, actor user) error {
		previous := p.Revision
		p.Revision++
		result, err := tx.Exec(ctx, `UPDATE hosts SET desired_settings=$2 WHERE id=$1 AND token_hash IS NOT NULL
 AND agent_info ? 'settings' AND COALESCE((desired_settings->>'revision')::bigint,0)=$3
 AND last_seen>$4`, key, p, previous, time.Now().Add(-hostTTL))
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return fail(409, "主机离线、版本不支持或配置已变更，请刷新")
		}
		return audit(ctx, tx, actor, "agent.settings_requested", key+"/"+strconv.FormatInt(p.Revision, 10))
	}, nil); err != nil {
		return err
	}
	writeJSON(w, 202, p)
	return nil
}

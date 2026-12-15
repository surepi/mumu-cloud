package platform

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// Read leases and history in one snapshot, including for disabled accounts.
func (s *Server) tenantDetail(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	q := r.URL.Query()
	page, err := pagination(q.Get("page"), 1, 1_000_000)
	if err != nil {
		return err
	}
	size, err := pagination(q.Get("size"), 10, 100)
	if err != nil {
		return err
	}
	history := q.Get("history")
	if history != "" && history != "renewals" {
		return fail(422, "订单筛选条件无效")
	}
	var detail json.RawMessage
	err = s.db.QueryRow(r.Context(), `
 WITH history AS NOT MATERIALIZED (
   SELECT * FROM orders WHERE tenant_id=$1
     AND (NOT $2::boolean OR (renew_id IS NOT NULL AND confirmed_at IS NOT NULL))
 )
 SELECT json_build_object(
   'id',u.id,'username',u.username,'enabled',u.enabled,
   'rentals',COALESCE((SELECT json_agg(d ORDER BY d.ends_at,d.id) FROM (
     SELECT r.id,r.instance_id,r.starts_at,r.ends_at,i.name,i.vm_index,`+displayHost+` AS host_name,
       ceil(extract(epoch FROM r.ends_at-statement_timestamp())) AS remaining_seconds,
       (h.template_identity IS NOT NULL AND i.vm_index='0') AS reserved,
       CASE WHEN h.token_hash IS NULL OR h.last_seen IS NULL OR h.last_seen<=$5 OR NOT h.discovery_ok
         THEN 'unknown' ELSE i.state END AS state
     FROM rentals r JOIN instances i ON i.id=r.instance_id JOIN hosts h ON h.id=i.host_id
     WHERE r.tenant_id=u.id AND r.status='active' AND r.ends_at>statement_timestamp()
   ) d),'[]'),
   'compensations',COALESCE((SELECT json_agg(c ORDER BY c.created_at DESC) FROM (
     SELECT x.created_at,x.hours,x.reason,x.previous_end,x.new_end,i.vm_index,`+displayHost+` AS host_name,a.username AS actor
     FROM rental_compensations x JOIN rentals r ON r.id=x.rental_id JOIN users a ON a.id=x.actor_id
     JOIN instances i ON i.id=r.instance_id JOIN hosts h ON h.id=i.host_id
     WHERE r.tenant_id=u.id ORDER BY x.created_at DESC,x.request_id DESC LIMIT 20
   ) c),'[]'),
   'total',(SELECT count(*) FROM history),
   'orders',COALESCE((SELECT json_agg(o ORDER BY o.created_at DESC,o.id DESC) FROM (
     SELECT a.id,a.created_at,a.confirmed_at,a.cancelled_at,a.renew_id,a.rental_id,a.receipt,
       a.granted_until,p.name,p.days,p.cents,i.vm_index,`+displayHost+` AS host_name
     FROM history a JOIN plans p ON p.id=a.plan_id
     LEFT JOIN rentals r ON r.id=COALESCE(a.rental_id,a.renew_id) AND r.tenant_id=a.tenant_id
     LEFT JOIN instances i ON i.id=r.instance_id LEFT JOIN hosts h ON h.id=i.host_id
     ORDER BY a.created_at DESC,a.id DESC LIMIT $3 OFFSET $4
   ) o),'[]'))
 FROM users u WHERE u.id=$1 AND u.role='tenant'`, r.PathValue("tenant"), history == "renewals", size, (page-1)*size, time.Now().Add(-hostTTL)).Scan(&detail)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(404, "租户不存在")
	}
	if err != nil {
		return err
	}
	writeJSON(w, 200, detail)
	return nil
}

package platform

import (
	"encoding/json"
	"net/http"
	"time"
)

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.identify(r, false, true); err != nil {
		return err
	}
	q := r.URL.Query()
	page, err := pagination(q.Get("page"), 1, 1_000_000)
	if err != nil {
		return err
	}
	size, err := pagination(q.Get("size"), 25, 100)
	if err != nil {
		return err
	}
	var from, to *time.Time
	for name, dst := range map[string]**time.Time{"from": &from, "to": &to} {
		if v := q.Get(name); v != "" {
			at, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return fail(422, "时间格式无效")
			}
			*dst = &at
		}
	}
	if from != nil && to != nil && !from.Before(*to) {
		return fail(422, "开始时间必须早于结束时间")
	}
	for _, k := range []string{"actor", "action", "tenant", "host", "instance", "target"} {
		if len(q.Get(k)) > 512 {
			return fail(422, "筛选条件过长")
		}
	}
	// Targets are slash-separated IDs. Keep both sides of a transfer in the same
	// event and resolve historical devices via rentals, never current occupancy.
	var data json.RawMessage
	err = s.db.QueryRow(r.Context(), `
 WITH filtered AS (
 SELECT a.id,a.occurred,a.actor,a.action,a.target,refs.accounts,refs.hosts,refs.devices
 FROM audit a
 CROSS JOIN LATERAL (
   SELECT string_agg(DISTINCT u.username,', ' ORDER BY u.username) accounts,
          string_agg(DISTINCT `+displayHost+`,', ' ORDER BY `+displayHost+`) hosts,
          string_agg(DISTINCT `+displayHost+`||' / #'||i.vm_index||' '||i.name,', ') devices,
          bool_or($5='' OR (u.role='tenant' AND (u.id=$5 OR u.username=$5))) has_tenant,
          bool_or($6='' OR h.id=$6 OR h.name=$6 OR `+displayHost+`=$6) has_host,
          bool_or($7='' OR i.id=$7 OR i.vm_index=$7 OR i.name=$7) has_instance
   FROM unnest(string_to_array(a.target,'/') || ARRAY[CASE WHEN a.actor LIKE 'host:%' THEN substr(a.actor,6) END]) part(k)
   LEFT JOIN orders o ON o.id=part.k
   LEFT JOIN instance_power_tasks t ON t.id=part.k
   LEFT JOIN host_jobs j ON j.id=part.k
   LEFT JOIN rentals r ON r.id=COALESCE(o.rental_id,o.renew_id,t.rental_id,j.expiry_rental,part.k)
   LEFT JOIN users u ON u.id=COALESCE(r.tenant_id,o.tenant_id,part.k)
   LEFT JOIN instances i ON i.id=COALESCE(r.instance_id,t.instance_id,j.replacing_id,part.k)
   LEFT JOIN hosts h ON h.id=COALESCE(i.host_id,j.host_id,part.k)
 ) refs
 WHERE ($1::timestamptz IS NULL OR a.occurred>=$1) AND ($2::timestamptz IS NULL OR a.occurred<$2)
 AND ($3='' OR a.actor=$3) AND ($4='' OR a.action=$4 OR starts_with(a.action,$4||'.'))
 AND ($8='' OR strpos(a.target,$8)>0)
 AND refs.has_tenant AND refs.has_host AND refs.has_instance
 )
 SELECT json_build_object('total',(SELECT count(*) FROM filtered),'items',
 COALESCE((SELECT json_agg(x ORDER BY x.occurred DESC,x.id DESC) FROM
 (SELECT * FROM filtered ORDER BY occurred DESC,id DESC LIMIT $9 OFFSET $10) x),'[]'))`,
		from, to, q.Get("actor"), q.Get("action"), q.Get("tenant"), q.Get("host"), q.Get("instance"), q.Get("target"), size, (page-1)*size).Scan(&data)
	if err != nil {
		return err
	}
	writeJSON(w, 200, data)
	return nil
}

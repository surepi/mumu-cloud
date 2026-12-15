package platform

import (
	"context"
	"time"

	"mumu-cloud/internal/rentalname"
)

func (s *Server) rentalNames(ctx context.Context, hostID string, now time.Time) ([]rentalname.Label, error) {
	rows, err := s.db.Query(ctx, `
		SELECT i.local_id,CASE WHEN h.template_identity IS NOT NULL AND i.vm_index='0' AND p.state<>'leased' THEN 'template' ELSE COALESCE(p.state,'') END,COALESCE(r.status,''),r.ends_at,COALESCE(u.username,'')
		FROM instances i JOIN hosts h ON h.id=i.host_id LEFT JOIN rental_pool p ON p.instance_id=i.id
		LEFT JOIN LATERAL (
			SELECT tenant_id,status,ends_at FROM rentals
			WHERE instance_id=i.id AND (
				(p.state='leased' AND status='active') OR (p.state='cleaning' AND status<>'active')
			)
			ORDER BY starts_at DESC,id DESC LIMIT 1
		) r ON true
		LEFT JOIN users u ON u.id=r.tenant_id
		WHERE i.host_id=$1 AND i.state<>'missing'
		ORDER BY i.local_id`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := []rentalname.Label{}
	for rows.Next() {
		var label rentalname.Label
		var pool, status string
		if err := rows.Scan(&label.LocalID, &pool, &status, &label.EndsAt, &label.Tenant); err != nil {
			return nil, err
		}
		switch {
		case pool == "template" || pool == "available":
			label.State = pool
			label.Tenant, label.EndsAt = "", nil
		case (pool == "leased" || status == "expired") && label.EndsAt != nil:
			label.State = "leased"
			if !label.EndsAt.After(now) {
				label.State = "expired"
			}
		case pool == "cleaning":
			label.State = "cleaning"
			label.EndsAt = nil
		default:
			label.State = "clear"
			label.Tenant, label.EndsAt = "", nil
		}
		labels = append(labels, label)
	}
	return labels, rows.Err()
}

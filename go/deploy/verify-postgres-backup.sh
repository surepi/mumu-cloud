#!/bin/bash
# Restore only into a fresh, network-isolated container with ephemeral storage.
set -Eeuo pipefail
[[ $# == 1 && -s "$1" ]] || { echo 'Usage: verify-postgres-backup.sh FILE.dump' >&2; exit 2; }
image=${MUMU_VERIFY_IMAGE:-postgres:16-bookworm}
testdb=$(docker run --rm -d --network none --tmpfs /var/lib/postgresql/data -e POSTGRES_HOST_AUTH_METHOD=trust "$image")
trap 'docker stop -t 3 "$testdb" >/dev/null' EXIT
for attempt in {1..60}; do
  if docker exec "$testdb" pg_isready -h 127.0.0.1 -U postgres -q; then break; fi
  sleep 1
done
docker exec -i "$testdb" pg_restore -U postgres -d postgres --exit-on-error --single-transaction --no-owner --no-privileges <"$1"
docker exec -i "$testdb" psql -X -v ON_ERROR_STOP=1 -U postgres -d postgres <<'SQL'
SELECT (SELECT max(version) FROM schema_migrations) AS schema_version,
       (SELECT count(*) FROM users) AS accounts,
       (SELECT count(*) FROM rentals) AS rentals,
       (SELECT count(*) FROM orders) AS orders,
       (SELECT count(*) FROM instances) AS instances,
       (SELECT count(*) FROM instances WHERE binding_identity IS NOT NULL) AS bound;
DO $$
BEGIN
  IF EXISTS(SELECT FROM sessions) THEN RAISE EXCEPTION 'Backup contains active session data'; END IF;
  IF EXISTS(SELECT FROM rental_pool p WHERE (p.state='leased') <> EXISTS(
    SELECT FROM rentals r WHERE r.instance_id=p.instance_id AND r.status='active'))
  THEN RAISE EXCEPTION 'Lease and pool mismatch'; END IF;
  IF EXISTS(SELECT FROM orders o JOIN rentals r ON r.id=o.rental_id WHERE r.tenant_id<>o.tenant_id)
  THEN RAISE EXCEPTION 'Order and tenant mismatch'; END IF;
END $$;
SQL

ALTER TABLE hosts ADD COLUMN agent_info jsonb NOT NULL DEFAULT '{}';
ALTER TABLE hosts ADD COLUMN maintenance_until timestamptz;
ALTER TABLE rental_pool DROP CONSTRAINT rental_pool_state_check;
ALTER TABLE rental_pool ADD CONSTRAINT rental_pool_state_check
    CHECK (state IN ('cleaning','available','leased','retired'));

CREATE TABLE host_jobs (
    id text PRIMARY KEY,
    host_id text NOT NULL REFERENCES hosts(id),
    run_id text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('provision','shutdown','restart')),
    template text NOT NULL DEFAULT '',
    replacing_id text REFERENCES instances(id),
    replacing_identity text,
    status text NOT NULL CHECK (status IN ('queued','running','succeeded','failed','uncertain')),
    requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    claimed_at timestamptz,
    detail text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX host_jobs_one_active ON host_jobs(host_id) WHERE status IN ('queued','running');
CREATE INDEX host_jobs_latest ON host_jobs(host_id,requested_at DESC,id DESC);

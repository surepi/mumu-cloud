ALTER TABLE hosts ADD COLUMN power_control boolean NOT NULL DEFAULT false;

CREATE TABLE instance_power_tasks (
    id text PRIMARY KEY,
    instance_id text NOT NULL REFERENCES instances(id),
    run_id text NOT NULL,
    action text NOT NULL CHECK (action IN ('launch', 'shutdown', 'restart')),
    status text NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'uncertain')),
    requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    claimed_at timestamptz,
    finished_at timestamptz,
    detail text NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX instance_power_one_active ON instance_power_tasks(instance_id)
WHERE status IN ('queued', 'running');

CREATE INDEX instance_power_latest ON instance_power_tasks(instance_id, requested_at DESC, id DESC);

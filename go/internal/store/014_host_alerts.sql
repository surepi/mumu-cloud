CREATE TABLE host_alerts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    host_id text NOT NULL REFERENCES hosts(id),
    kind text NOT NULL CHECK (kind IN ('offline','disk','adb_server','adb_device')),
    affected text NOT NULL,
    started_at timestamptz NOT NULL,
    sampled_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    notified_at timestamptz,
    recovered_at timestamptz
);
CREATE UNIQUE INDEX host_alert_open ON host_alerts(host_id,kind) WHERE recovered_at IS NULL;
CREATE INDEX host_alert_recovery ON host_alerts(recovered_at DESC) WHERE recovered_at IS NOT NULL;

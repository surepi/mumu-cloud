ALTER TABLE hosts ADD COLUMN desired_settings jsonb;
CREATE TABLE agent_events (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 host_id text NOT NULL REFERENCES hosts(id),
 run_id text NOT NULL,
 seq bigint NOT NULL,
 occurred timestamptz NOT NULL,
 vm_index text NOT NULL,
 code text NOT NULL,
 UNIQUE(host_id,run_id,seq)
);
CREATE INDEX agent_events_recent ON agent_events(host_id,id DESC);
-- NULL for individual commands, empty string for a batch expecting no active rental.
ALTER TABLE instance_power_tasks ADD COLUMN batch_rental text;

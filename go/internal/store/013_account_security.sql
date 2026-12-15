ALTER TABLE sessions
    ADD COLUMN public_id uuid NOT NULL DEFAULT gen_random_uuid(),
    ADD COLUMN created_at timestamptz,
    ADD COLUMN device text NOT NULL DEFAULT '未知设备';
CREATE UNIQUE INDEX sessions_public_id ON sessions(public_id);
CREATE INDEX audit_by_time ON audit(occurred DESC,id DESC);
CREATE INDEX audit_by_actor ON audit(actor,occurred DESC);
CREATE INDEX audit_by_action ON audit(action,occurred DESC);

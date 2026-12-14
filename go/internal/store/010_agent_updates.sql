ALTER TABLE hosts
    ADD COLUMN manual_update boolean NOT NULL DEFAULT false,
    ADD COLUMN update_request text NOT NULL DEFAULT '',
    ADD COLUMN update_requested_at timestamptz,
    ADD COLUMN update_checked_at timestamptz,
    ADD COLUMN version_changed_at timestamptz,
    ADD COLUMN update_target text NOT NULL DEFAULT '',
    ADD COLUMN update_started_at timestamptz,
    ADD COLUMN update_error text NOT NULL DEFAULT '';

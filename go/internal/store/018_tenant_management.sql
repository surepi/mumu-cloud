ALTER TABLE users
    ADD COLUMN nickname text NOT NULL DEFAULT '' CHECK (char_length(nickname)<=80),
    ADD COLUMN contact text NOT NULL DEFAULT '' CHECK (char_length(contact)<=160),
    ADD COLUMN internal_note text NOT NULL DEFAULT '' CHECK (char_length(internal_note)<=500),
    ADD COLUMN profile_version bigint NOT NULL DEFAULT 1,
    ADD COLUMN deleted_at timestamptz,
    ADD CONSTRAINT archived_tenant_inactive CHECK (deleted_at IS NULL OR (role='tenant' AND NOT enabled AND NOT tenant_control));
CREATE INDEX rentals_tenant_active_end ON rentals(tenant_id,ends_at) WHERE status='active';
CREATE INDEX orders_tenant_pending ON orders(tenant_id) WHERE confirmed_at IS NULL AND cancelled_at IS NULL;

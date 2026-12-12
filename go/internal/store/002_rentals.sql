ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('admin', 'viewer', 'tenant'));

CREATE TABLE rental_pool (
    instance_id text PRIMARY KEY REFERENCES instances(id),
    state text NOT NULL CHECK (state IN ('cleaning', 'available', 'leased')),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp()
);

CREATE TABLE rentals (
    id text PRIMARY KEY,
    instance_id text NOT NULL REFERENCES rental_pool(instance_id),
    tenant_id text NOT NULL REFERENCES users(id),
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL CHECK (ends_at > starts_at),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'returned', 'terminated', 'expired')),
    closed_at timestamptz,
    CHECK ((status = 'active') = (closed_at IS NULL))
);

CREATE UNIQUE INDEX rentals_one_active_per_instance
    ON rentals(instance_id) WHERE status = 'active';
CREATE INDEX rentals_active_expiry ON rentals(ends_at) WHERE status = 'active';
CREATE INDEX rentals_active_tenant ON rentals(tenant_id) WHERE status = 'active';

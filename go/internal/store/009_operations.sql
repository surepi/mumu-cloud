ALTER TABLE instances ADD COLUMN fault_kind text NOT NULL DEFAULT '', ADD COLUMN last_fault text NOT NULL DEFAULT '',
    ADD COLUMN fault_at timestamptz, ADD COLUMN recovered_at timestamptz;
ALTER TABLE hosts ADD COLUMN recycle_template text NOT NULL DEFAULT '',
    ADD COLUMN recycle_since timestamptz, ADD COLUMN template_identity text;
ALTER TABLE host_jobs ADD COLUMN expiry_rental text UNIQUE REFERENCES rentals(id);

CREATE TABLE plans (
    id text PRIMARY KEY,
    name text NOT NULL,
    days integer NOT NULL CHECK(days=30),
    cents integer NOT NULL CHECK(cents BETWEEN 1 AND 100000000),
    instructions text NOT NULL,
    enabled boolean NOT NULL DEFAULT true
);
CREATE UNIQUE INDEX one_active_monthly_plan ON plans(enabled) WHERE enabled;
CREATE TABLE orders (
    id text PRIMARY KEY,
    tenant_id text NOT NULL REFERENCES users(id),
    plan_id text NOT NULL REFERENCES plans(id),
    request_id text NOT NULL,
    renew_id text REFERENCES rentals(id),
    rental_id text REFERENCES rentals(id),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    confirmed_at timestamptz,
    cancelled_at timestamptz,
    receipt text UNIQUE,
    UNIQUE (tenant_id,request_id),
    CHECK ((receipt IS NULL) = (confirmed_at IS NULL)),
    CHECK ((rental_id IS NULL) = (confirmed_at IS NULL)),
    CHECK (confirmed_at IS NULL OR cancelled_at IS NULL)
);
CREATE INDEX orders_by_tenant ON orders(tenant_id,created_at DESC);
CREATE UNIQUE INDEX one_pending_renewal ON orders(renew_id) WHERE confirmed_at IS NULL AND cancelled_at IS NULL;

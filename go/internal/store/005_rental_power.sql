ALTER TABLE hosts ADD COLUMN tenant_power boolean NOT NULL DEFAULT false;
ALTER TABLE hosts ADD COLUMN auto_shutdown boolean NOT NULL DEFAULT false;
ALTER TABLE instances ADD COLUMN binding_identity text;
ALTER TABLE rentals ADD COLUMN shutdown_identity text;

ALTER TABLE instance_power_tasks ADD COLUMN source text NOT NULL DEFAULT 'admin'
    CHECK (source IN ('admin','tenant','expiry'));
ALTER TABLE instance_power_tasks ADD COLUMN rental_id text REFERENCES rentals(id);
ALTER TABLE instance_power_tasks ADD COLUMN binding_identity text;

CREATE INDEX rental_shutdown_pending ON rentals(instance_id, starts_at DESC)
    WHERE shutdown_identity IS NOT NULL;

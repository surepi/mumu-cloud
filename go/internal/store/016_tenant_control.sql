ALTER TABLE users ADD COLUMN tenant_control boolean NOT NULL DEFAULT false
    CHECK (NOT tenant_control OR role = 'tenant');

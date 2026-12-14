-- Earlier orders have no reliable snapshot after renewals or manual edits.
ALTER TABLE orders ADD COLUMN granted_until timestamptz;
CREATE INDEX orders_tenant_history ON orders(tenant_id, created_at DESC, id DESC);

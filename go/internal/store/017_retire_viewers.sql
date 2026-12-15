-- Preserve account IDs and historical audit references on older installations.
-- No direct grants become leases or grant access after the upgrade.
DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE role='viewer');
UPDATE users SET role='tenant', enabled=false, tenant_control=false WHERE role='viewer';
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('admin','tenant'));
DROP TABLE grants;

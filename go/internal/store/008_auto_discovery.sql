ALTER TABLE hosts ADD COLUMN auto_pool boolean NOT NULL DEFAULT false;
ALTER TABLE instances ADD COLUMN auto_discovered boolean NOT NULL DEFAULT false;

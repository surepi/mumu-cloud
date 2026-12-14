CREATE INDEX rentals_by_instance_latest ON rentals(instance_id, starts_at DESC, id DESC);

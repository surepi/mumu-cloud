-- A transfer starts a new assignment. Old orders and power tasks keep their original device.
ALTER TABLE rentals ADD COLUMN previous_rental_id text UNIQUE REFERENCES rentals(id);

CREATE TABLE instance_maintenance (
    id text PRIMARY KEY,
    instance_id text NOT NULL REFERENCES rental_pool(instance_id),
    reason text NOT NULL,
    started_by text NOT NULL REFERENCES users(id),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    ended_by text REFERENCES users(id),
    ended_at timestamptz,
    CHECK ((ended_by IS NULL) = (ended_at IS NULL))
);
CREATE UNIQUE INDEX instance_one_maintenance ON instance_maintenance(instance_id) WHERE ended_at IS NULL;

CREATE TABLE rental_compensations (
    request_id text PRIMARY KEY,
    rental_id text NOT NULL REFERENCES rentals(id),
    actor_id text NOT NULL REFERENCES users(id),
    reason text NOT NULL,
    hours integer NOT NULL CHECK(hours > 0),
    previous_end timestamptz NOT NULL,
    new_end timestamptz NOT NULL CHECK(new_end > previous_end),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX compensation_history ON rental_compensations(rental_id,created_at DESC);

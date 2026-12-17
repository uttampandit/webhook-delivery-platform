-- Avoid scanning another destination's backlog when a reserved slot is idle.
CREATE INDEX deliveries_destination_due_idx
    ON deliveries (destination_id, next_attempt_at, id)
    WHERE status = 'pending';

ALTER TABLE monitor_sources
    ADD COLUMN last_attempt_at timestamptz,
    ADD COLUMN retry_at timestamptz,
    ADD COLUMN poll_error text;

-- Non-unique: an operation can have several requests and even several effects.
CREATE INDEX demo_requests_operation_idx
    ON demo_requests (operation_id, receiver_code, scenario_id);
CREATE INDEX demo_effects_operation_idx
    ON demo_effects (operation_id, receiver_code, scenario_id);

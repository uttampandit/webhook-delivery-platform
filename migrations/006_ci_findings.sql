CREATE TABLE ci_findings (
    tenant_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    workflow_id bigint NOT NULL,
    branch text NOT NULL,
    run_id bigint NOT NULL,
    attempt integer NOT NULL,
    revision integer NOT NULL CHECK (revision > 0),
    report jsonb NOT NULL,
    first_evaluated_at timestamptz NOT NULL DEFAULT now(),
    last_evaluated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, repository_id, workflow_id, branch, run_id, attempt, revision),
    FOREIGN KEY (tenant_id, repository_id, workflow_id, branch, run_id, attempt)
        REFERENCES ci_attempts
);

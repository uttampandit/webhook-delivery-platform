CREATE TABLE ci_sources (
    tenant_id uuid NOT NULL REFERENCES tenants(id),
    repository_id bigint NOT NULL,
    workflow_id bigint NOT NULL,
    branch text NOT NULL,
    repository text NOT NULL,
    workflow_file text NOT NULL,
    observed_at timestamptz NOT NULL,
    last_complete_at timestamptz,
    checkpoint bigint,
    gap text,
    PRIMARY KEY (tenant_id,repository_id,workflow_id,branch)
);

CREATE TABLE ci_attempts (
    tenant_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    workflow_id bigint NOT NULL,
    branch text NOT NULL,
    run_id bigint NOT NULL,
    attempt integer NOT NULL CHECK (attempt > 0),
    outcome text NOT NULL CHECK (outcome IN ('success','failure','timed_out','cancelled','skipped','other','incomplete')),
    started_at timestamptz,
    updated_at timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    complete boolean NOT NULL,
    link text NOT NULL,
    jobs jsonb NOT NULL CHECK (jsonb_typeof(jobs)='array'),
    PRIMARY KEY (tenant_id,repository_id,workflow_id,branch,run_id,attempt),
    FOREIGN KEY (tenant_id,repository_id,workflow_id,branch) REFERENCES ci_sources
);

-- One shared anonymous API allowance per installation, across tenants and restarts.
CREATE TABLE ci_requests (
    requested_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retry_at timestamptz
);

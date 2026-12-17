CREATE TABLE monitor_sources (
    tenant_id uuid NOT NULL REFERENCES tenants(id),
    provider text NOT NULL,
    last_feed_at timestamptz,
    observed_at timestamptz,
    last_complete_at timestamptz,
    checkpoint_ids text[] NOT NULL DEFAULT '{}',
    first_gap_at timestamptz,
    gap_reason text CHECK (gap_reason IN ('missing_incidents', 'missing_updates', 'unresolved_missing')),
    PRIMARY KEY (tenant_id, provider)
);

CREATE TABLE monitor_incidents (
    tenant_id uuid NOT NULL,
    provider text NOT NULL,
    incident_id text NOT NULL,
    title text NOT NULL,
    state text NOT NULL CHECK (state IN ('investigating','identified','monitoring','resolved','postmortem','unknown')),
    source_state text NOT NULL,
    components text[] NOT NULL,
    published_at timestamptz NOT NULL,
    started_at timestamptz,
    resolved_at timestamptz,
    modified_at timestamptz NOT NULL,
    first_seen_at timestamptz NOT NULL,
    origin text NOT NULL CHECK (origin IN ('history','catchup')),
    PRIMARY KEY (tenant_id, provider, incident_id),
    FOREIGN KEY (tenant_id, provider) REFERENCES monitor_sources
);

CREATE TABLE monitor_updates (
    tenant_id uuid NOT NULL,
    provider text NOT NULL,
    incident_id text NOT NULL,
    update_id text NOT NULL,
    published_at timestamptz NOT NULL,
    first_seen_at timestamptz NOT NULL,
    origin text NOT NULL CHECK (origin IN ('history','catchup')),
    PRIMARY KEY (tenant_id, provider, incident_id, update_id),
    FOREIGN KEY (tenant_id, provider, incident_id) REFERENCES monitor_incidents
);

CREATE TABLE monitor_update_revisions (
    tenant_id uuid NOT NULL,
    provider text NOT NULL,
    incident_id text NOT NULL,
    update_id text NOT NULL,
    modified_at timestamptz NOT NULL,
    digest bytea NOT NULL CHECK (octet_length(digest) = 32),
    observed_at timestamptz NOT NULL,
    state text NOT NULL CHECK (state IN ('investigating','identified','monitoring','resolved','postmortem','unknown')),
    source_state text NOT NULL,
    summary text NOT NULL,
    PRIMARY KEY (tenant_id, provider, incident_id, update_id, modified_at, digest),
    FOREIGN KEY (tenant_id, provider, incident_id, update_id) REFERENCES monitor_updates
);

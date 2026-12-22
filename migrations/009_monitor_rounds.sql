CREATE TABLE monitor_rounds (
 tenant_id uuid NOT NULL REFERENCES tenants(id),
 slot timestamptz NOT NULL,
 started_at timestamptz NOT NULL DEFAULT now(),
 completed_at timestamptz,
 partial boolean NOT NULL DEFAULT true,
 PRIMARY KEY (tenant_id,slot)
);
CREATE TABLE monitor_local (
 tenant_id uuid PRIMARY KEY REFERENCES tenants(id),
 enabled boolean NOT NULL
);

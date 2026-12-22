ALTER TABLE ci_attempts ADD COLUMN alert_candidate boolean NOT NULL DEFAULT false;

CREATE TABLE monitor_intents (
    tenant_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    workflow_id bigint NOT NULL,
    branch text NOT NULL,
    run_id bigint NOT NULL,
    attempt integer NOT NULL,
    revision integer NOT NULL,
    request_key text NOT NULL,
    body bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, request_key),
    UNIQUE (tenant_id,repository_id,workflow_id,branch,run_id,attempt),
    FOREIGN KEY (tenant_id,repository_id,workflow_id,branch,run_id,attempt,revision) REFERENCES ci_findings
);

CREATE TABLE monitor_inbox (
    tenant_id uuid NOT NULL,
    operation_id uuid NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, operation_id),
    FOREIGN KEY (tenant_id,operation_id) REFERENCES deliveries (tenant_id,id)
);

-- Recheck the latest known state at dispatch, acceptance and first receipt.
CREATE VIEW monitor_alerts AS
SELECT i.*,e.id AS event_id,d.id AS operation_id,d.status,d.lifetime_attempt_count,b.received_at,
  (a.complete AND a.outcome IN ('failure','timed_out')
   AND a.updated_at BETWEEN now()-interval '45 minutes' AND now()
   AND c.gap IS NULL AND c.last_complete_at >= now()-interval '45 minutes'
   AND m.poll_error IS NULL AND m.gap_reason IS NULL AND m.last_complete_at >= now()-interval '45 minutes'
   AND f.report->>'Assessment'='relevant'
   AND NOT EXISTS (SELECT FROM ci_findings n WHERE
     (n.tenant_id,n.repository_id,n.workflow_id,n.branch,n.run_id,n.attempt)=
     (i.tenant_id,i.repository_id,i.workflow_id,i.branch,i.run_id,i.attempt) AND n.revision>i.revision)
   AND NOT EXISTS (SELECT FROM ci_attempts n WHERE
     (n.tenant_id,n.repository_id,n.workflow_id,n.branch)=
     (i.tenant_id,i.repository_id,i.workflow_id,i.branch) AND
     ((n.run_id=i.run_id AND n.attempt>i.attempt) OR (n.updated_at>a.updated_at AND n.outcome='success')))
  ) AS eligible
FROM monitor_intents i
JOIN ci_findings f USING(tenant_id,repository_id,workflow_id,branch,run_id,attempt,revision)
JOIN ci_attempts a USING(tenant_id,repository_id,workflow_id,branch,run_id,attempt)
JOIN ci_sources c USING(tenant_id,repository_id,workflow_id,branch)
JOIN monitor_sources m ON m.tenant_id=i.tenant_id AND m.provider='github'
LEFT JOIN events e ON e.tenant_id=i.tenant_id AND e.idempotency_key=i.request_key AND e.request_body=i.body
LEFT JOIN deliveries d ON d.tenant_id=e.tenant_id AND d.event_id=e.id
LEFT JOIN monitor_inbox b ON b.tenant_id=d.tenant_id AND b.operation_id=d.id;

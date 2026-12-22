"""Run against an isolated verification container and its matching demo report."""
import json
import subprocess
import sys
import uuid

container, report = sys.argv[1:]
scenarios = json.load(open(report))["scenarios"]
recording = {}
for slug, name in [("outage", "outage_isolation_recovery"),
                   ("timeout", "lost_response_dedupe_on"),
                   ("replay", "dead_delivery_replay")]:
    event = uuid.UUID(next(s["event_id"] for s in scenarios if s["name"] == name and s["status"] == "passed"))
    # Only allow listed fields. Anchor the times to a synthetic day.
    query = f"""
    WITH rows AS (
        SELECT code, a.attempt_no, a.cycle_no, a.cycle_attempt_no,
               a.outcome, a.http_status, a.duration_ms, a.retry_delay_ms,
               a.started_at, a.finished_at, min(a.started_at) over () AS origin,
               (SELECT count(*) FROM demo_effects WHERE operation_id=d.id) AS effects
        FROM attempts a JOIN deliveries d ON a.delivery_id=d.id
        JOIN destinations t ON t.id=d.destination_id AND t.tenant_id=d.tenant_id
        WHERE d.event_id='{event}'
    )
    SELECT json_agg(r ORDER BY finished_at) FROM (
        SELECT code, attempt_no, cycle_no, cycle_attempt_no, outcome, http_status,
               duration_ms, retry_delay_ms, effects,
               timestamptz '2000-01-01 UTC' + (started_at-origin) AS started_at,
               timestamptz '2000-01-01 UTC' + (finished_at-origin) AS finished_at
        FROM rows
    ) r"""
    rows = json.loads(subprocess.check_output(["docker", "exec", container, "psql",
        "-U", "webhook", "webhook_compose_dev", "-Atc", query]))
    if not rows or any(r["code"] not in ("fulfillment", "notification") or
                       r["outcome"] not in ("http_failure", "unconfirmed", "acknowledged")
                       or not r["finished_at"] for r in rows):
        raise ValueError("unexpected or incomplete recording")
    recording[slug] = rows
print(json.dumps(recording, indent=2))

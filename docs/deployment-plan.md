# Portfolio deployment plan

**Selected, awaiting deployment.** Render Free, Neon Free and Upstash QStash Free. Target ₹0 per month with no card or paid upgrades. The full webhook demo stays local. No cloud account or schedule is required by normal startup or CI.

## One collection every 30 minutes

1. Schedule one [signed QStash POST](https://upstash.com/docs/qstash/features/security) at minutes 7 and 37 UTC each hour. Use a fixed endpoint, a five-minute response timeout, and at most two retries. Verify signature, audience or destination, expiry and body before work. Reject arbitrary targets and deduplicate retries by scheduled slot in PostgreSQL. Return success only after recording progress.
2. Wake one [Render Free web service](https://render.com/docs/free) for bounded Go collection. Check status feeds and the five fixed Actions workflows once per slot. Isolate providers, enforce timeouts and backoff, and record incomplete coverage. Allow for cold starts, delays and missed slots. Reconcile from stored checkpoints. No keep-alive requests or continuously polling worker.
3. Use a separate [Neon Free](https://neon.com/pricing) project with TLS and a direct connection for the session advisory lock. [Transaction pooling](https://neon.com/docs/connect/connection-pooling) does not support that lock. Close collector connections after each round. Keep liveness independent of database reads.
4. Recompute findings from committed observations. Suppress historical, duplicate and obsolete notifications. Keep the existing worker, receivers, private metrics, replay, write APIs and operator credentials off the public service. A public read-only view should serve sanitized cached results on demand, show collection time and flag missing data. No public operator token.
5. Check free availability in the nearest mutually supported region before provisioning. Validate secret rotation, bounded concurrency, abuse limits, storage retention, backups and restore, plus a tested rollback before activation. No card entry, paid fallback or implicit upgrade. Pause if limits are threatened.

## Capacity assumptions

For 31 days, 48 rounds/day gives 1,488 scheduled deliveries. Even two retries per round would mean 144 deliveries/day against [QStash's free allowance](https://upstash.com/pricing/qstash) of 1,000/day. Five workflow lists per round use ten calls/hour before details. Keep the existing 40/hour local cap and obey lower upstream limits. An outage or a shared IP can still delay a scan.

At 16 minutes of Render activity per round, estimate 397 hours/month of 750 shared workspace hours. At 0.25 CU for six minutes per round, estimate 37.2 of 100 Neon CU-hours per project. Visitors, cold starts, retries, other services, builds, database growth and bandwidth can change these estimates. Measure actual use before increasing frequency. No uptime guarantee.

## Delivery order

- 49 adds opt-in source adapters and evidence quality checks.
- 50 adds private alert delivery. Keep the local order path independent.
- 51 implements the signed half-hour trigger and bounded recovery. Local mode stays opt-in.
- 53–55 cover the read-only public view, deployment, health, restore and budget checks before the measured Task 52 pilot. Activation and pilot evidence remain separate decisions.

## Isolated service

Build the repository root with `docker build -f Dockerfile.monitor -t ci-watch .`. The final image runs a single non-root process with migrations and CA roots. Use this Dockerfile for a Render Free web service, health path /health, manual deploys from verified main revisions and a separate Neon Free Postgres 17 project in Singapore. Only the monitor needs database access. Use a direct connection with sslmode=verify-full. Do not copy the order demo environment.

Set DATABASE_URL and the two QStash signing keys as Render secrets. Use the same QStash region for keys and schedule. Render supplies the hostname and port. The QStash publish token stays out of the application. Verify GET /, GET /health, unsigned POST /collect (401), and absence of /metrics, /v1/events and /control routes before adding the schedule. The operator dashboard remains local.

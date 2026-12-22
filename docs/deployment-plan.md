# Portfolio deployment plan

[**CI Watch is deployed**](https://ci-watch-uttampandit.onrender.com/) on Render Free, Neon Free and Upstash QStash Free. Target ₹0 per month with no card or paid upgrades. The hosted [delivery playground](unified-app.md) uses simulated responses. A bounded hosted worker handles private alerts and owner drills. No cloud account or schedule is required by normal startup or CI.

## One collection every 30 minutes

1. Schedule one [signed QStash POST](https://upstash.com/docs/qstash/features/security) at minutes 7 and 37 UTC each hour. Use a fixed endpoint, a five-minute response timeout, and at most two retries. Verify signature, audience or destination, expiry and body before work. Reject arbitrary targets and deduplicate retries by scheduled slot in PostgreSQL. Return success only after recording progress.
2. Wake one [Render Free web service](https://render.com/docs/free) for bounded Go collection. Check status feeds and the five fixed Actions workflows once per slot. Isolate providers, enforce timeouts and backoff, and record incomplete coverage. Allow for cold starts, delays and missed slots. Reconcile from stored checkpoints. No keep-alive requests or continuously polling worker.
3. Use a separate [Neon Free](https://neon.com/pricing) project with TLS and a direct connection for the session advisory lock. [Transaction pooling](https://neon.com/docs/connect/connection-pooling) does not support that lock. Close collector connections after each round. Keep liveness independent of database reads.
4. Recompute findings from committed observations. Suppress historical, duplicate and obsolete notifications. Keep receivers on loopback and metrics off the public listener. Gate drill execution and replay behind the owner session. The public read-only view serves a sanitized cached snapshot, shows collection time and flags missing data. No public operator token.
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

Set DATABASE_URL and the two QStash signing keys as Render secrets. Use the same QStash region for keys and schedule. Render supplies the hostname and port. The QStash publish token stays out of the application. Verify GET /, GET /health, unsigned POST /collect (401), and absence of /metrics, /v1/events and /control routes before adding the schedule. Configure the [owner verifier](unified-app.md#owner-access-and-rotation) separately. The original local dashboard still uses its own credentials.

## Activation and recovery

The first signed QStash test on 22 December 2026 populated all three status feeds. GitHub returned 403 on the first workflow request with a future quota reset. The remaining workflows were deferred. A completed round can be partial. Source coverage and the last collection timestamp are separate signals. A baseline import does not establish a live incident or adoption.

- The EU QStash schedule posts `{}` to the Render service at `/collect` with cron `7,37 * * * *` UTC, two retries and a five-minute timeout. Pause the existing schedule before changing credentials or recovering data. Check pending deliveries before resuming. Avoid creating a second schedule.
- If anonymous GitHub quota is repeatedly exhausted, the hosted collector accepts an optional MONITOR_GITHUB_PUBLIC_TOKEN in Render secrets. Use a dedicated expiring [fine-grained token](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens) with public repositories read-only and no additional permissions. Never reuse a development token. Rotate before expiry and revoke the old token after verification. No token is sent to status providers or redirects. The 40/hour cap and saved backoff still apply.
- Run `sh scripts/monitor-smoke.sh` to check the public boundary. Inspect source ages, Render usage, Neon storage and compute, and QStash delivery history. Pause collection if usage projects beyond free allowances or storage approaches 80%. Suspend the service as well if visitor traffic could exhaust the shared workspace budget. Quotas are monitored manually. There is no automatic archive or deletion.
- Run `sh scripts/monitor-restore.sh` to test a synthetic dump and restore in an isolated Postgres 17 container. It checks the checkpoint and completed round after restoring to a second database. This does not test a managed-service disaster. The Neon project has a short history window. For an incident, stop writes, branch from a known good point within the available window and compare migrations, latest source checkpoints and slots before switching the direct URL. Keep the original branch until validation. Data outside the window may be lost.
- To roll back the service, select a previous verified Render deployment compatible with the current schema. Never roll back a migration in place. For signing-key rotation, stage the current and next keys together, redeploy, verify a signed delivery, then retire the old key. Run the smoke checks and confirm that a new slot completes before declaring recovery.

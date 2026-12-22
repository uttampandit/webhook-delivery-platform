# One hosted webhook application

## What a visitor should understand in two minutes

A store has accepted an order. Fulfillment acknowledges it, but the notification service is down. Follow the two independent deliveries. See why one retries, why the same operation ID matters if an acknowledgment disappears, and what an operator can safely replay. Then open a real CI failure, inspect the infrastructure evidence and follow an eligible alert through the same delivery engine.

Keep [one bookmarked URL](https://ci-watch-uttampandit.onrender.com/) and one navigation bar. Label each screen **Live snapshot**, **Recorded drill** or **Simulation**. Start at the [public tour](https://ci-watch-uttampandit.onrender.com/tour). Owner access, hosted delivery and investigation details have separate acceptance checks below. The [existing local dashboard](monitoring.md) stays usable throughout.

## Hosting and cost envelope

Use the existing Render Free web service in Singapore, dedicated Neon project and one signed EU QStash schedule. No new account, payment method, laptop dependency, keep-alive, paid inference or external destination. Recheck the account dashboards before enabling write traffic. Prices and quotas can change.

| Resource | Working estimate and limit | Operating decision |
|---|---|---|
| [Render Free](https://render.com/docs/free) | 750 hours per workspace per month. 48 wakes/day × 16 minutes × 31 days ≈ 397 hours before visits and retries. Idle services sleep after 15 minutes. | One process. Serve static assets and cached snapshots from memory. Cold starts and occasional routing errors are possible. Check other services, build minutes and bandwidth too. |
| [Neon Free](https://neon.com/pricing) | 100 CU-hours per project per month. At 0.25 CU for six minutes per wake, the baseline is 37.2 CU-hours. | No database polling between rounds. Lazy owner queries. Measure storage growth, connection count and real compute before expanding access. |
| [QStash Free](https://upstash.com/pricing/qstash) | 48 scheduled deliveries daily or 144 with two retries each, out of 1,000 daily. | Keep the existing 07/37 UTC signed POST, 5-minute timeout and slot lock. No second schedule. |
| GitHub | Five workflow lists each round plus capped details, 40 requests/hour in total. | Keep the public-read token server-side. Honor backoff. Show incomplete sources and last successful scan. |

Review actual usage weekly and after any public demo. At 70% projected monthly compute or bandwidth, disable new private drills first. At 80% projected consumption or storage, pause collection and investigate. Suspend the service if visitor traffic threatens shared limits. These are manual safeguards until automated checks are verified. A free service cannot promise uninterrupted availability. See the [recovery runbook](deployment-plan.md#activation-and-recovery).

## Delivery sequence

Every card gets focused tests, full local verification for application changes, a fast-forward push and GitHub Actions verification on that commit. Manually deploy only a green revision. Check small and large screens, keyboard access, direct links, cold starts and route isolation before advancing. Roll back to the last compatible image if a gate fails. Keep migrations additive.

### 56 · Shared shell and failure playground

Keep the live snapshot at / and link /playground in both directions. Use a fixed order, two independent receivers and the existing Go retry policy. Let visitors compare transient 503s, a lost response after commit and an exhausted operation followed by replay. Explain what the sender knows and what is assumed in the example. No user payloads, credentials, background work, external requests or persistent data. Verify exact counts, retry delays, operation identity, safe navigation and the old monitor smoke checks.

### 57 · Bring delivery activity and history online

Extract the original delivery cards, time window, attempt list and detail panel from the React dashboard behind a data interface. Bundle the built assets in the same image and use a same-origin, read-only data adapter. Generate a versioned fixture from an isolated real worker outage drill. Preserve relative time, attempts, operation IDs and recorded effects. Replace private IDs and strip raw payloads, URLs, headers and secrets. Link the playground to the matching recorded example and label its source. Verify that chart totals reconcile with attempt rows, filters work on mobile, and sample browsing makes no API writes or database calls.

### 58 · Live investigations and Explain incident

Extend the cached snapshot with bounded, sanitized evidence for recent failed runs. Reuse the investigation components. Show failed step, timing, component, later rerun, missing coverage and original public links. Include a clearly labeled example when no real finding exists. Use the existing deterministic rules for delivery explanations with numbered evidence links. A missing acknowledgment leaves the outcome uncertain. Distinguish correlation from proof. Test stale feeds, equal IDs across providers, missing components, unsafe text and zero failures. Keep Ollama local and do not send private records to a model.

### 59 · Join monitoring and delivery

Process eligible first-party intents after collection. Keep external repositories comparison-only. Use separate cloud signing keys and fixed loopback-only receivers with no public control routes. Seed a dedicated hosted registry without copying local credentials. Preserve atomic acceptance, stable request bytes, tenant scoping, leases, fencing and receiver-side deduplication. Run a bounded worker during active rounds, stop before the HTTP deadline and resume durable work on the next wake. Keep the alert, event, operation, attempts and inbox receipt linked. Delayed retries may wait 30 minutes. Test response loss, process death, duplicated schedules, superseded findings and one receipt after replay. No real email or chat delivery.

### 60 · Private owner dashboard

Serve the original dashboard under /operator with a separate server-side authentication boundary. Use an owner-only sign-in, server-side expiring sessions, Secure HttpOnly SameSite cookies, CSRF checks, logout, login throttling and no shared browser API token. Scope queries to the configured tenant. Cache no private responses. Initially enable reads only. Test unauthenticated access, expired sessions, cross-tenant identifiers, cross-origin requests and accidental secret exposure in bundles, logs and links. Keep metrics and receiver controls private.

### 61 · Private execution and replay

Enable authenticated predefined order scenarios and dead-delivery replay only after the read boundary passes. Require a fresh idempotency key per intentional action and reuse it after an uncertain response. Check expected cycle, quotas and audit history. Start with one active drill, ten drills per day and fixed synthetic destinations. Reject arbitrary URLs, templates and unbounded payloads. Preserve delivery history and deduplication keys. Use a kill switch for new work. Test five-attempt exhaustion, concurrent replay, receiver timeout, independent progress, sleep and restart. Verify anonymous visitors cannot trigger a real operation.

### 62 · Architecture and launch review

Make the journey visible from source to finding, outbox, event, delivery, attempt and receipt. Highlight the selected step with a plain-language explanation and a link to its evidence. Include a two-minute guided tour, a mobile path and a no-login public link. Verify the actual schedule across idle wake-ups, a backup restore into an isolated target, compatible rollback, credential rotation, resource usage and security boundaries. Update the README with what is operational and what remains simulated. Keep Task 52's measured pilot separate until there are 14 days of reviewed observations. Never count simulated traffic or monitored repositories as adoption.

## Reproducing the recorded history

The [history page](https://ci-watch-uttampandit.onrender.com/history) uses the worker drill from the isolated verification run on 22 December 2026. For a new recording run make verify, start only its retained verification database in an isolated container and run `python3 scripts/export-drill.py CONTAINER MATCHING_REPORT_JSON > web/src/hosted/drill.v1.json`. Review the allowlisted fields and test all windows. The fixture uses one operation per destination per scenario. Counts of effects are final per operation. The original worker used fulfillment for these failures, while the introductory simulation uses notifications. The bundle runs without network access after loading.

## Inspecting an incident

Open CI Watch and expand a recent investigation. Evidence comes from the cached evaluation, with up to five intervals and five reports. Provider names and incident IDs identify the original report. Only normalized step categories and reviewed component names appear. Check the freshness badges and the original run before acting. With no findings the example is explicitly synthetic.

On Delivery history, expand Explain incident and select a numbered citation. This restores the full drill and focuses the corresponding attempt. The server computes the explanation once with the same rules used locally. No hosted language model, browser token or database query is needed.

## Hosted alert path

After collection a signed wake can accept up to ten eligible first-party intents and claim up to ten deliveries per destination. A shared 212-second deadline covers collection, snapshot refresh and at most 25 seconds of worker time. A retry may wait until the next wake. A superseded finding may cease to qualify for a first receipt. External repositories cannot create an alert. No chat, email or third-party webhook is configured.

Two process-local HTTP listeners bind only to IPv4 loopback. Each gets a distinct random signing key on startup. A delivery must match the fixed registry address and key reference before the worker selects the corresponding listener. Retries sign the persisted body with the current process key, retaining the operation ID. PostgreSQL fences stale workers and the inbox stores at most one receipt per operation. A crash after the receiver commits can still cause another request. Roll back to the preceding image to suspend hosted dispatch without discarding pending deliveries.

## Owner access and rotation

The [owner dashboard](https://ci-watch-uttampandit.onrender.com/operator) needs an independent key. Generate 32 random bytes encoded as 64 lowercase hex characters. Store the key privately. Configure only the SHA-256 digest of that exact text without a newline as MONITOR_OWNER_SHA256 in Render. Never use a human password here. A missing or malformed verifier disables owner routes. Replace the verifier and redeploy to rotate. Remove it and restart to suspend owner access. Check that old cookies are rejected.

Login replaces the one in-memory session. It expires after 15 minutes or on restart. Cookies are HTTPS only, HttpOnly and SameSite Strict. POST requests check the canonical origin and authenticated actions also check the session CSRF token. Six failed attempts block login for the rest of the minute across this process. The single-instance design trades availability during restarts or login abuse for simplicity. Only a fixed set of tenant-scoped reads and rule explanations can reach the API adapter. The owner dashboard checks active views at most every 15 seconds per poller. Log out after use to let the service sleep.

## Running a private drill

Sign in, choose Run drill and start a healthy order, lose one acknowledgment, or exhaust retries. The last case can take about 20 seconds. Inspect both operations and their effect counts. Choose Recover and replay on the stopped row. The second cycle retains the operation ID. Delivery history on the public site remains a recording.

A tab retains a pending command and its idempotency key in session storage across ambiguous responses. Retry that same command. The server serializes scheduling with a dedicated PostgreSQL advisory lock, checks active deliveries, and allows ten new orders and ten replays per UTC day. An interruption after acceptance can leave pending work for the next wake. The owner can recover only predefined drill deliveries. Alert receipts are separate. Set MONITOR_DISABLE_DRILLS to any nonempty value and redeploy to block new owner commands. Pending accepted deliveries can still complete.

## Launch and rollback checks

Follow the [tour](https://ci-watch-uttampandit.onrender.com/tour) on desktop and mobile without signing in. Test the direct Receipt link, a numbered explanation and the public source list. Run `sh scripts/monitor-smoke.sh` after each release. Confirm login, rejection of anonymous reads, session expiry or logout, and a single receipt after retry. Check the QStash delivery log against the timestamp in CI Watch. A successful scheduler response can still include incomplete provider coverage.

Build both revisions as separate monitor images. Run `bash scripts/monitor-rollback.sh CURRENT_IMAGE PREVIOUS_IMAGE` with Docker, curl and OpenSSL. This script uses synthetic checkpoints in an isolated PostgreSQL 17 container with TLS, restores a dump to a second database, starts the previous image and then the current image against the restored state, and checks the health, history and checkpoint results. It does not touch Neon, test a managed backup or roll back the deployed service. Use the [recovery runbook](deployment-plan.md#activation-and-recovery) for a real incident. Retain the verified previous image and never reverse a migration on the live database.

The launch review is separate from the 14-day pilot. Record sample sizes, gaps and reviewed false matches before publishing reliability measurements. Neither public repository coverage nor synthetic orders measure customer adoption.

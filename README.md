# Webhook Delivery & Replay Platform

[![Verify](https://github.com/uttampandit/webhook-delivery-platform/actions/workflows/verify.yml/badge.svg?branch=main)](https://github.com/uttampandit/webhook-delivery-platform/actions/workflows/verify.yml)

[**Take the two-minute tour ↗**](https://ci-watch-uttampandit.onrender.com/tour) · [Live CI Watch](https://ci-watch-uttampandit.onrender.com/) · [Recorded delivery history](https://ci-watch-uttampandit.onrender.com/history) · [Interactive playground](https://ci-watch-uttampandit.onrender.com/playground)

A build fails during a GitHub incident. Which step failed, was the affected component involved, and did a rerun succeed? CI Watch checks five public workflows against three status feeds every 30 minutes. Only a qualifying failure in this repository can trigger delivery to the private inbox. The free service can sleep. Check the last collection time and missing sources.

What happens if a receiver commits an order and the worker crashes before recording the response? The Go and PostgreSQL worker retries with the same operation ID. Open [Lost response](https://ci-watch-uttampandit.onrender.com/history?case=timeout), expand **Explain incident** and follow the numbered attempts. The recorded receiver processed two requests and committed one effect.

**What is live?** Workflow and provider observations are live snapshots. Delivery history comes from a real worker handling synthetic orders in an isolated database. The playground simulates responses. The private owner console runs bounded order drills and audited replay against signed loopback receivers. No customer traffic, external notifications or hosted model is required.

[Hosted application roadmap](docs/unified-app.md) · [Run locally](#run-locally) · [Design decisions](docs/interview.md) · [Crash tests](tests/crash/crash_test.go) · [Benchmark results](docs/benchmark.md#batch-claim-profile) · [Limitations](docs/limitations.md)

The [CI investigation view](docs/monitoring.md#investigate-in-the-dashboard) compares saved GitHub Actions attempts with GitHub, Docker and Cloudflare status reports. It shows the failed step, overlapping interval, evidence quality and any later rerun. [Walk through a synthetic checkout failure](docs/interview.md#investigate-a-failed-checkout).

## Watch the outage demo

Fulfillment returns HTTP 503 while notification keeps delivering. Watch both queues recover, then follow the 503 count into the affected events and open a real attempt timeline.

[![Delivery activity dashboard during the outage walkthrough](artifacts/demo/webhook-outage-walkthrough/outage-poster.jpg)](artifacts/demo/webhook-outage-walkthrough/outage-walkthrough.mp4)

[Download the captioned MP4](artifacts/demo/webhook-outage-walkthrough/outage-walkthrough.mp4) · [Run the same drill locally](docs/demo.md#destination-outage-under-traffic)

### Compare two receivers during recovery

![One minute of delivery history showing fulfillment failures and uninterrupted notification acknowledgments](artifacts/demo/delivery-history/outage.png)

Both queues are clear in this snapshot after repeated local outage drills. The selected five seconds show **seven failed fulfillment attempts** and **zero failed notification attempts**. A retry can later succeed, so the failed attempt count can remain positive after the backlog drains. Green bars count acknowledged deliveries and orange bars count failed attempts.

## What it does

Imagine a shop confirms an order. Fulfillment needs a packing record, while notification needs a notification record. The API accepts one event, stores a delivery for each requested destination, and lets workers deliver them independently. Demo receivers write synthetic database effects; no real messages, shipments, or payments occur.

```text
Publisher → Go API → PostgreSQL ← Go worker → Fulfillment receiver
                                           ↘ Notification receiver
```

The central question is: **what if a receiver commits its work, but the sender never receives its response?** Retrying may repeat an effect. Stable operation IDs and receiver-side transactional deduplication address that risk; sender retries alone cannot guarantee exactly-once effects.

## Implemented behavior

- **Atomic acceptance:** event and requested delivery rows commit together before HTTP 202.
- **Ingest idempotency:** the same tenant/key and exact request bytes return the original event. Changed bytes—including whitespace—conflict. Keys are retained indefinitely.
- **Independent delivery:** PostgreSQL row locks, leases, generations, and tokens coordinate workers. A running attempt is persisted before HTTP, which runs outside the claim transaction.
- **Batched claims** use five database calls for a nonempty batch of up to 32 deliveries. The [local comparison](docs/benchmark.md#batch-claim-profile) covers database calls, timings and delivery outcomes.
- **Slow receiver isolation:** With at least two worker slots, each destination has reserved capacity. [Configurable limits](docs/architecture.md#destination-limits-and-fair-scheduling) cap concurrent work per receiver. Busy queues take turns on shared slots. In a [local saturation drill](docs/architecture.md#slow-receiver-isolation), all 12 healthy deliveries finished before the first slow timeout with reservations, compared with 0 of 12 using shared slots alone.
- **Signed requests:** HMAC-SHA256 binds timestamp, stable operation UUID, and exact persisted wire bytes. Receivers enforce a ±300-second timestamp window.
- **Bounded retries:** uncertainty, HTTP 429 and 5xx retry within five claims per cycle. Other non-2xx statuses are permanent. Jitter and bounded `Retry-After` schedule future work without transaction-held sleeps.
- **Lease recovery:** a worker-side reaper preserves abandoned attempts as unconfirmed and schedules a retry or exhaustion. Fencing rejects stale database writes; it cannot prevent an already-issued external request.
- **Audited replay:** authenticated, idempotent replay starts a fresh cycle for a dead delivery while preserving its operation ID, body, destination snapshots, and lifetime attempt history.
- **Synthetic receivers:** signed normal-mode requests support persisted deduplication on or off. Controls use a separate token-protected listener. Scenarios support `normal`, `http_503`, `http_429` and `commit_drop_once`; the latter consumes a persisted flag and closes the connection after commit.
- **Read API:** authenticated event list/detail expose delivery, attempt and replay history. List pagination uses timestamp/UUID cursors. The dashboard refreshes older rows using compact summaries via `GET /v1/events?ids=<uuid>,<uuid>` with up to 100 distinct event IDs per request. Unknown IDs are omitted and missing rows retain a stale warning.
- **Bounded observability:** JSON logs retain allowlisted fields and fixed error codes; private Prometheus endpoints expose bounded ingest/attempt counters, declared histograms, and tenant-scoped queue gauges. Runtime counters are not the durable audit record; see [observability details](docs/observability.md).

Defaults: worker concurrency 4, HTTP deadline 5 seconds, lease 30 seconds, lease recovery tick 1 second. Destinations are fixed. API and control tokens come from local configuration.

## Current limits

Real PostgreSQL and HTTP/process tests cover concurrency, rollback, signing, independent fan-out, graceful SIGTERM, lease recovery, replay races, response loss, and actual worker SIGKILL recovery. `make test-crash` kills child workers after claim and after receiver commit, then verifies lease recovery, attempt history, receiver deduplication, and stale-worker fencing. Release binaries ignore hook environment variables. Real HTTP/1.1 tests verify that a socket close after committed receiver effects remains uncertain to the sender; transport read errors and timeouts do not prove that a receiver applied no effect.

Recover an outage scenario using authenticated `PATCH /control/scenarios/{id}` with `{"mode":"normal"}`. Dedupe cannot change; a consumed drop cannot be rearmed. HTTP 503/429 modes record rejection before effects and return `Retry-After: 2`.

In event detail, **Demo receiver records** shows requests, committed business effects, duplicate protection and suppressed duplicates for the exact destination, scenario and operation. Rejected attempts count separately. Two effects mean the demo receiver repeated the work. Missing records leave the outcome unknown. This read-only comparison uses the local receivers’ PostgreSQL records and cannot confirm third-party effects. Migration `002_receiver_evidence.sql` adds two non-unique indexes for these reads.

Under **Events**, paste a full event or operation UUID into **Find by event or operation ID**. Search replaces the current filter and checks all retained history. An operation match identifies the destination and opens its parent event when selected. Use **Clear filter** to return to the latest events. The authenticated API accepts `GET /v1/events?lookup=<uuid>`.

The local dashboard provides token entry/logout, a local API connection status, configured destination codes, cursor-paginated events, event detail, synthetic `order.confirmed` creation, and replay for dead deliveries. Create retries preserve the serialized request bytes and idempotency key after an uncertain response; editing a field starts a new request identity. Replay status says when work is scheduled, not delivered, and a 409 reloads current delivery state. Payloads render as escaped text and uncertainty remains visible. The token exists only in page memory, so a refresh requires re-entry. Creating a scenario still uses `democtl`; the browser does not change receiver controls or accept arbitrary destination URLs. The full local Compose runtime serves the built UI and keeps receiver/control/metrics listeners on the internal network. `make demo` runs five fresh failure stories and saves sanitized reports; see [the recorded demo](docs/demo.md). The [benchmark report](docs/benchmark.md) includes reconciled delivery outcomes and a [PostgreSQL claim profile](docs/benchmark.md#batch-claim-profile). The project guides cover [architecture](docs/architecture.md), [operations](docs/operations.md), [limitations](docs/limitations.md), [failure analysis](docs/failure-postmortem.md), [implementation overview](docs/interview.md), and a sourced [competitor capability map](docs/competitors.md). The repeatable local release gate verifies the Compose runtime. The hosted application combines a read-only monitor and simulated delivery playground. Private operator controls stay local. Measurements describe only the recorded finite local workload; there are no sustainable-capacity, adoption, or production-readiness claims.

## Stack and prerequisites

Go standard-library HTTP and pgx, PostgreSQL 17, React/TypeScript with Vite, and Docker Compose. The core delivery workflow runs locally. The optional incident explainer supports OpenAI and local Ollama models.

Use the repository's pinned tools: Go **1.27.3** (module language 1.27), Node **26.13.0**, npm **11.20.0**, and PostgreSQL **17.11** via Compose. Node/npm are needed for frontend scaffold checks. `make doctor` checks the local toolchain.

## Run locally

Start Docker, then initialize private configuration once and start the full Compose runtime. Run the failure walkthrough against the local API, worker, and synthetic receivers:

```sh
make init-env
make up
make demo
```

If `.env` already exists, keep it and skip `make init-env`; the helper refuses to overwrite it. Compose builds the application image, waits for PostgreSQL health, applies migrations, seeds fixed destinations, and then waits for the API, worker, and both synthetic receivers. `make demo` prints five real event IDs and saves a sanitized report under `artifacts/demo/<run-id>/report.json`. Open [http://127.0.0.1:8080](http://127.0.0.1:8080), enter the `API_TOKEN` from `.env` privately, and inspect an event ID from the report. The dashboard keeps the token in page memory only. Never commit `.env`, paste credentials into commands or URLs, or include them in a recording or report.

### Explain a delivery incident

In **Delivery activity**, open the clock button, choose a preset or use **Custom range** and apply 1–1,440 whole minutes. The rolling window defaults to five minutes and resets on reload. Hover over an interval to preview it, or select it with a click, tap or the arrow keys. Both cards use the same scale and interval. Backlog and stopped deliveries reflect current state across all time ranges. Open the stopped count for all unresolved deliveries or select exhausted retries, permanent HTTP errors, or configuration failures. Open an event to inspect the attempt history and replay a dead delivery after checking receiver records. A scheduled replay leaves the stopped list and returns to the backlog until it finishes. Click **Explain incident** after running an outage or failure scenario. Follow the numbered links in the explanation to open the matching attempt in event history. **View delivery attempts** lists the full evidence. The report covers up to five failures and five acknowledgments per destination from the selected time range.

Set the provider in the private `.env` file, then apply it to a running stack with `docker compose up -d --build api`.

| Setting | What to configure |
| --- | --- |
| `INCIDENT_AI_PROVIDER=ollama` | Start Ollama on your Mac and pull `qwen3:4b-instruct`. Override it with `OLLAMA_MODEL`. Compose defaults to `http://host.docker.internal:11434`, and host mode defaults to `http://127.0.0.1:11434`. Use `OLLAMA_URL` to change the local origin. |
| `INCIDENT_AI_PROVIDER=openai` | Provide `OPENAI_API_KEY` for GPT-6.1 Terra. Only the API container receives the key. |
| `INCIDENT_AI_PROVIDER=rules` | Use the rules-based summary. This is the fallback if the chosen model is unavailable. |

For existing installations, an unset provider with an OpenAI key still selects OpenAI. With neither configured, the dashboard uses rules. Both providers receive destination labels, classified outcomes, and temporary sample numbers. Ollama receives their chronological order. OpenAI also receives timestamps. Event IDs, payloads, URLs, and credentials stay in the app. Ollama writes the explanation and cites relevant attempts. The API checks the references and rejects unsupported status codes and known overclaims before showing the model’s wording. The OpenAI provider also requests `store: false`.

For the local option, run these commands in two terminals:

```sh
# Keep this running or use your existing local Ollama service.
OLLAMA_NO_CLOUD=1 ollama serve
```

```sh
ollama pull qwen3:4b-instruct
docker compose up -d --build api
```

Compare model and rules explanations on synthetic HTTP 429, HTTP 503, worker interruption, and response loss. Look for accurate citations, useful comparisons across destinations, and uncertainty about receiver effects.

```sh
RUN_OLLAMA_INCIDENT_EVAL=1 go test -count=1 -v ./internal/api -run '^TestIncidentOllamaLiveEvaluation$'
# With OPENAI_API_KEY exported, this requests four billable explanations.
RUN_OPENAI_INCIDENT_EVAL=1 go test -count=1 -v ./internal/api -run '^TestIncidentOpenAILiveEvaluation$'
```

The optional finite benchmark requires those Compose services to already be healthy. It uses local fixed endpoints, a small bounded default load, and writes sanitized environment, database reconciliation, and raw samples under `artifacts/bench/<run-id>/`:

```sh
make benchmark BENCHMARK_RUN_ID=local-check BENCHMARK_EVENTS=200 BENCHMARK_PRODUCER_CONCURRENCY=4 BENCHMARK_PAYLOAD_BYTES=1024 BENCHMARK_TIMEOUT=180s
```

See [benchmark definitions, limits, and measured evidence](docs/benchmark.md). It does not measure maximum sustainable throughput.

## Project guides

- [Architecture and delivery guarantees](docs/architecture.md)
- [Local operations](docs/operations.md)
- [Current limitations](docs/limitations.md)
- [Reproduced worker-death postmortem](docs/failure-postmortem.md)
- [Implementation overview and design decisions](docs/interview.md)
- [Competitor capability map with sources](docs/competitors.md)
- [Local release checklist](docs/release-checklist.md)
- [Deployment plan and hosting status](docs/deployment-plan.md)

Compose seeds a separate `webhook_compose_dev` database so it does not overwrite destination URLs already stored in the older `webhook_dev` host-mode database. Both databases live in the same named PostgreSQL volume. To stop the normal local runtime while keeping data, run:

```sh
make down
```

`make down` removes containers and the network but retains the named volume. `docker compose down -v` deletes that volume and its databases; use it only when you intend to discard local data.

## Demo and internal commands

`democtl` is included in the API image and receives credentials through the container environment. `make demo` creates new scenario IDs on every run, executes healthy fan-out, outage recovery, response-loss retries with dedupe enabled and disabled, and dead-delivery replay. It checks API status and attempt history plus receiver-persisted request/effect counts. It never deletes prior events or scenarios, and it exits nonzero if an expectation fails. A failed run also saves its partial sanitized report.

To create a scenario for the dashboard form, run this from the project directory and paste the full `scenario_id` from the command output into **Existing scenario ID**.

```sh
docker compose exec -T api /app/democtl scenario create --id example --receiver both --mode normal --dedupe on
```

```sh
make demo
bash scripts/demo-recording.sh
```

The recording helper writes the unedited command and output transcript beneath `artifacts/demo/recording-*/`. For a shortened walkthrough, use prepared report IDs and label any cuts around real retry/backoff waits. Keep the browser recording paused while entering the API token. For individual control, publish, wait, and replay operations, see [the demo walkthrough](docs/demo.md); replay requires an explicit nonsecret request key, and wait checks every selected delivery before reporting the requested state.

## Check public CI sources

Run `go run ./cmd/monitor check` to read GitHub Status and recent public runs for Verify, Prometheus, Moby, Cilium and Helm. This optional host command prints a one-time summary without credentials or a database. [Source selection, sample results and limits](docs/monitoring.md).

With a migrated and seeded PostgreSQL database, [save GitHub Status history](docs/monitoring.md#save-github-status-history) using `go run ./cmd/monitor sync`. Inspect a saved incident offline with `go run ./cmd/monitor timeline INCIDENT_ID`. Use [status-sync](docs/monitoring.md#import-all-three-status-feeds) for all three providers. Imports run on demand and retain corrections without sending alerts. The separate [cloud monitor](docs/deployment-plan.md) is scheduled every half hour.

Use [CI history](docs/monitoring.md#save-github-actions-history) to inspect failures across all five workflows. Run `go run ./cmd/monitor ci-sync` to collect attempts, then `go run ./cmd/monitor ci-history` to inspect saved results and failed steps offline.

## Verification

The [Verify workflow](.github/workflows/verify.yml) runs the same release checks on pull requests and pushes to `main`. You can also select **Actions → Verify → Run workflow**. Each run creates fresh credentials and a separate PostgreSQL database. See the [CI guide](docs/release-checklist.md#github-actions) for the checks and how to reproduce a failure.

For the complete clean-room release gate, create a private `.env` if needed, then run:

```sh
make init-env # only if .env does not already exist
make verify
```

`make verify` requires Docker and Compose. It creates a uniquely named project with a new PostgreSQL volume and loopback ports, runs real integration and crash suites against isolated `webhook_test_<hex>` databases, exercises all five demo stories, and checks the Compose stack again after `make down` / `make up`. It removes that project's containers at the end but keeps its volume, consistent with the normal data-preserving `make down` behavior. It does not change the regular local Compose project or publish/deploy anything. See the [recorded release gates](docs/release-checklist.md).

For individual checks while developing:

```sh
make doctor
cd web && npm ci && cd ..
make build
make up
make compose-smoke
make down
make up
make compose-smoke
make web-check
make test
make test-race
make vet

# With Docker/PostgreSQL running and .env loaded:
make test-integration
```

Integration tests require `TEST_DATABASE_ADMIN_URL` pointing to the PostgreSQL `postgres` maintenance database with database creation/drop privileges. The guarded harness creates and removes isolated `webhook_test_<hex>` databases; it does not run application tests against the development database. No SQLite substitute is used for PostgreSQL locking behavior.

An independent public HMAC fixture is reproducible with:

```sh
python3 internal/signing/testdata/vector.py
```

## Design walkthroughs

- [Project explained in everyday language](learning/PROJECT_EXPLAINED.md)
- [Request and recovery walkthrough](learning/WALKTHROUGH.md)
- [Failure scenarios and experiments](learning/EXERCISES.md)

These guides trace event acceptance, signed delivery, recovery, and replay through the implementation. The experiments use isolated databases or fresh synthetic scenarios to reproduce failure boundaries.

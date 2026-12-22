# Public CI source check

Run this one-shot diagnostic from the repository root with Go installed and internet access.

```sh
go run ./cmd/monitor check
```

No Docker, database, GitHub token or `.env` is required. The command checks [GitHub Status](https://www.githubstatus.com/api) and five public [Actions workflow run lists](https://docs.github.com/en/rest/actions/workflow-runs). It makes one request per source on a normal run, using a ten-second timeout per request and a two MiB decoded body limit. It accepts no URLs, follows no redirects and sends no credentials. Only the fixed links, UTC timestamps, counts and error codes appear in the report. The command does not start a monitor, store events, read build logs, send notifications or infer a cause for any failure.

## Reading the result

- `checked_at` is when this local check finished or was deferred. `latest_update` is the status page update time or the newest run update in that sample. An empty workflow sample has no latest update.
- `sampled` counts up to 20 completed runs on the selected branch. Each contributes to exactly one outcome. `reruns` counts the subset whose current attempt exceeds one. Earlier attempts are outside this sample.
- A failed build is a valid observation. An unavailable, malformed, oversized or mismatched source gives a nonzero command exit and a per-source error. Missing counts mean unknown. Other sources continue unless the GitHub API needs a pause.
- On HTTP 403, 429, a zero remaining quota or a Retry-After header, subsequent requests to that origin are deferred. Check `retry_at` if present. Avoid repeated manual runs. GitHub's [anonymous allowance](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api) is shared by IP. A successful check consumes five Actions requests.

## Why these workflows

On December 17, 2026, we screened the most recent 100 default-branch workflow runs per candidate in nine public repositories. We looked for regular runs, identifiable dependencies, readable failed steps and a useful range of successes and failures. Then we compared individual workflows using up to 20 completed runs each and inspected selected [attempt-specific job summaries](https://docs.github.com/en/rest/actions/workflow-jobs). These windows span different periods. They do not measure comparative reliability.

| Public workflow | Branch | Success / failure / cancelled | What it adds |
| --- | --- | --- | --- |
| [This project's Verify](https://github.com/uttampandit/webhook-delivery-platform/actions/workflows/verify.yml) | main | 2 / 0 / 0 | First-party baseline. Most release checks share one step, so the exact failed dependency may be unknown. |
| [Prometheus CI](https://github.com/prometheus/prometheus/actions/workflows/ci.yml) | main | 12 / 8 / 0 | [Go test failures](https://github.com/prometheus/prometheus/actions/runs/50024325839) help test whether a correlator avoids blaming the network for an unrelated failure. |
| [Moby BuildKit](https://github.com/moby/moby/actions/workflows/buildkit.yml) | master | 13 / 6 / 1 | Separate [checkout](https://github.com/moby/moby/actions/runs/49825633012) and [test](https://github.com/moby/moby/actions/runs/49352544272) stages across container builds. A BuildKit failure by itself says nothing about Docker Hub availability. |
| [Cilium integration tests](https://github.com/cilium/cilium/actions/workflows/integration-test.yaml) | main | 19 / 1 / 0 | [Linux integration jobs](https://github.com/cilium/cilium/actions/runs/49884183122) spanning multiple architectures. Several failed jobs can belong to the same run. |
| [Helm registry tests](https://github.com/helm/helm/actions/workflows/e2e-registries.yml) | main | 20 / 0 / 0 | [Separate Docker Hub, GHCR, GitLab and Quay jobs](https://github.com/helm/helm/actions/runs/49988560270) let us distinguish affected and unaffected registries. |

The credential-free check at 10:49 UTC returned 50 incidents and 342 updates from [GitHub Status](https://www.githubstatus.com/api/v2/incidents.json), plus 82 completed workflow runs. Those samples are independent. The counts establish source availability only. These projects have no affiliation with this monitor.

Kubernetes, Grafana and Gitea samples were dominated by automation or administrative workflows. Traefik's sample offered less completed integration-test evidence. Containerd's nightly workflow overlapped the container coverage and had 19 successes and one cancellation in the detailed sample. The selected set prioritizes interpretable job boundaries over repository popularity.

## Offline tests

```sh
go test -race ./internal/monitor
```

The [fixtures](../internal/monitor/testdata) are synthetic. Tests use loopback HTTP servers only. Real source availability is independent of the application release checks.

## Save GitHub Status history

Use a migrated, seeded PostgreSQL database. With the project's generated local `.env` and default Compose setup, run the following from the repository root. The host development URL in that file points to a different database, so the subshell selects Compose explicitly.

```sh
make up
(
  . ./.env
  export DATABASE_URL="postgres://${POSTGRES_USER:-webhook}:${POSTGRES_PASSWORD:?}@127.0.0.1:${PG_HOST_PORT:-5432}/webhook_compose_dev?sslmode=disable"
  go run ./cmd/monitor sync
  # Replace this sample ID with one from incident_ids.
  go run ./cmd/monitor timeline d3qyz0m9fr1n
)
```

Each `sync` imports one recent page (up to 50 incidents) and checks up to five missing open incidents individually. The first import is labeled `history`. Later runs use `catchup`. No background process starts and no CI runs, webhook events or alerts are created. The read-only `timeline` works offline with local PostgreSQL.

Try syncing twice. On an unchanged feed both `new_updates` and `new_revisions` should drop to zero. An edit can add a revision under an existing update ID. Revisions include each update's first version. PostgreSQL saves the rows and the checkpoint (the last complete scan) in one transaction, so rerunning after an interruption is safe. Timelines retain component IDs, source states, UTC times and summaries limited to 240 characters. There is no automatic pruning.

A nonzero exit with a JSON `gap` means the scan saved available data but held the checkpoint back. Look for missing incidents, omitted updates or an unresolved incident that could not be verified. Retry later. Disappearance alone never resolves an incident. A later complete scan clears the current gap and retains `first_gap_at`. The feed can roll over during downtime, so even a complete scan cannot establish an exhaustive history. A failed page fetch or older snapshot leaves storage unchanged.

## Save GitHub Actions history

Use the same migrated, seeded Compose database as above. Run these commands inside the subshell after exporting `DATABASE_URL`.

```sh
go run ./cmd/monitor ci-sync
go run ./cmd/monitor ci-history
```

The first command makes one anonymous scan of the five workflows listed above. The second reads up to 20 stored attempts per workflow offline. Compare `run_id` and `attempt`. A failure on attempt 1 and success on attempt 2 remain separate records. Only failures and timeouts trigger [attempt-specific job requests](https://docs.github.com/en/rest/actions/workflow-jobs). Job and failed-step times use UTC. Labels outside a fixed vocabulary become `other`. Links come from fixed repository names and numeric IDs. The command never requests logs or saves actor details, arbitrary names or commit messages.

- A CI failure alone is a valid observation. A nonzero exit with a JSON `gap` means coverage is incomplete. Check `last_complete_at` for the last complete scan, and wait until `retry_at` if present. Each workflow maintains its own checkpoint. A gap can leave useful partial observations with `complete: false`.
- The first scan samples five latest runs per workflow. Later scans look back up to three pages of five for the prior checkpoint. The collector also revisits pending runs and rotates through older saved runs, with up to five additional run lookups per source. It backfills up to three previous attempts per run and checks up to three pages of 30 jobs per attempt. An old rerun may take several scans to appear. A missing checkpoint can require manual investigation. This is a bounded sample.
- One CI sync at a time shares a PostgreSQL budget of 40 requests per rolling hour across restarts. The separate database-free `check` command and other clients on the same network can also consume GitHub quota. Run manually. No scheduler, correlation or notifications are enabled.

## Explain a saved CI attempt

After both syncs, take the repository, run ID and attempt from `ci-history`. With the same database environment, substitute a saved run in this example.

```sh
go run ./cmd/monitor explain uttampandit/webhook-delivery-platform 50045198649 1
```

Each invocation recomputes the report under a consistent PostgreSQL snapshot. A changed assessment, incident revision or later rerun creates a new finding revision. An identical evaluation refreshes its last evaluation time. No network call, rerun or alert is triggered.

Rule `ci-overlap-v2` maps checkout to GitHub Git Operations and the registry test step in a Helm GHCR job to GitHub Packages. A Moby test failure alone is unrelated to a Git outage. The Helm Docker Hub registry test maps to Docker Hub Registry. Setup and checkout do not inherit the job’s registry mapping. Older attempts stored with generic labels remain ambiguous. An opaque step or missing component allows at most a possible overlap. Other failing repositories are counted once per repository as context.

Compare the failed step start and end with the reported impact. A step ending at the instant an outage begins has zero overlap. Job and run fallbacks are marked. Missing impact starts use publication time. An unresolved interval ends at the last complete observation. Reports published after a failure are retrospective. The report shows at most 40 windows and 40 overlaps from up to 20 incidents per provider with three recent updates each. Truncation, gaps, incomplete failures or old observations (over 45 minutes for CI or the mapped provider) limit the assessment to insufficient data. A no-match result covers the imported sample only. Timing cannot prove causation.

## Investigate in the dashboard

1. Follow [the database setup](#save-github-status-history). Run both `sync` and `ci-sync` inside the same subshell.
2. Connect to the local dashboard with the operator token. Choose **CI investigations**. Verify is selected first. Choose another workflow to compare coverage.
3. Read each source’s last complete scan time. A recent workflow scan can coexist with stale incident data. Select a run and attempt, inspect the step interval and compare any relevant reports with their original links. Use **Deliveries** to return to the webhook console.

The view refreshes saved data every 15 seconds while visible. It never calls GitHub or starts collection. Both GET endpoints require the operator token. The authenticated tenant determines which records are visible.

- `/v1/ci/attempts?repo=moby%2Fmoby` returns workflow and Status health plus ten attempts in descending run ID and attempt order. Pass the returned `Next` value as `cursor` for older rows. New attempts on older runs stay grouped with that run.
- `/v1/ci/investigation?repo=moby%2Fmoby&id=RUN_ID.ATTEMPT` recomputes a single report without writing to the database. Substitute numeric IDs from the list. The CLI records revisions explicitly.

The view separates successful runs, absent data, partial or stale sources and failures without a matching incident. See the [synthetic example](interview.md#investigate-a-failed-checkout).


## Import all three status feeds

From the same database subshell, run `go run ./cmd/monitor status-sync`. It checks the following fixed public JSON feeds concurrently. The original `sync` command still imports only GitHub. For an offline timeline use `go run ./cmd/monitor timeline docker INCIDENT_ID`, replacing the ID with one from the Docker result. Provider names are `github`, `docker` and `cloudflare`.

| Source | Recent incident window | Evidence policy |
| --- | ---: | --- |
| [GitHub](https://www.githubstatus.com/api) | 50 | Recheck up to five missing open IDs. |
| [Docker](https://www.dockerstatus.com/api/v2/incidents.json) | 25 observed | A resolution update can supply an omitted end time. Missing starts use publication as an approximation. The [component list](https://www.dockerstatus.com/api/v2/components.json) identifies the registry, but an incident without component IDs cannot prove it was affected. |
| [Cloudflare](https://www.cloudflarestatus.com/api) | 50 | Retain component IDs when supplied. Missing region information stays unknown. Show overlapping incidents as context only. |

Each provider has its own last complete scan, retry time and gap. A failed fetch leaves that checkpoint untouched and delays its next request for at least 30 minutes or longer if throttled. An interrupted fetch reservation expires after 90 seconds. A nonzero exit can include successful results from other providers. A missing open incident remains open and can leave a gap until it is observable again. Links use the known provider domain and validated ID. Response URLs are ignored.

The client uses an identifying User-Agent and the JSON APIs only. Cloudflare explicitly documents automated API access. No specific numeric polling allowance was confirmed for Docker. Use the [deployment plan](deployment-plan.md) as a proposed cadence, review provider rules before unattended activation and stop on access restrictions. There is no automatic schedule in this release.

## Local incident inbox

After migration 008, a saved investigation of a relevant first-party failure can create a notification intent in the same commit. Only failures first imported after a complete baseline, updated since that baseline and within 45 minutes qualify. The initial import and external projects stay silent. This is evidence of overlap, never proof of cause.

With the local stack running and the same database environment as above, run `go run ./cmd/monitor dispatch` with the local API_TOKEN and API_HOST_PORT (default 8080). It submits at most ten pending requests to authenticated loopback ingest. Retry the command after interruption. The monitor: key prefix and monitor.finding type are reserved. An accepted event linked by tenant, key and exact bytes takes the request out of the queue even if its response is lost.

Run `go run ./cmd/monitor inbox` to see the latest 50 intents with finding revision, event, operation, attempt count and receipt time. Use the event ID in the delivery console for attempts and replay. A receipt records a local database write. It cannot establish human acknowledgment. Notification checks the signed operation and exact persisted body. A single inbox row survives retries and replay. A newer revision, successful recovery or stale data blocks a new receipt. A delayed warning can therefore be skipped. No external message is sent.

## Collector operations

Run the monitor on a migrated, seeded local database with DATABASE_URL. Use `go run ./cmd/monitor collect` for the current slot or `go run ./cmd/monitor start` for foreground polling with jitter. Stop with Ctrl-C or `go run ./cmd/monitor stop` from a second shell. The second command disables future local rounds after current work finishes. The local flag records the request, not a process heartbeat. No workstation scheduler is installed.

Use `go run ./cmd/monitor status` to inspect source ages, gaps, pending eligible alerts, oldest undelivered timestamp and last slot. Check `inbox` and explicitly `dispatch` eligible alerts locally. Cloud collection has no webhook worker or dispatch endpoint. After interruption run collect again. An unfinished slot can resume, while completed slots (including partial coverage) wait until the next round. A missing checkpoint needs investigation against provider history. Never clear a gap by assuming no incidents occurred.

On Render only, run `monitor serve` with PORT, RENDER_EXTERNAL_HOSTNAME, a direct TLS DATABASE_URL on an empty dedicated project and QSTASH_CURRENT_SIGNING_KEY and QSTASH_NEXT_SIGNING_KEY. Startup applies migrations from migrations/. Only a [signed QStash request](https://upstash.com/docs/qstash/features/security) to POST /collect may start collection. GET /health is database independent. Invalid signatures, subjects, time windows or body hashes fail before database work. Trigger at 07 and 37 minutes UTC. Slots use arrival time, so a very late delivery can fill the current slot. Retry infrastructure failures and inspect partial slots separately.

Each round has 210 seconds. Per workflow, allow one list request and up to three more requests for pages, retries of incomplete attempts or job details. The shared rolling quota still applies. A busy workflow can require several rounds. A database session lock prevents overlapping rounds and releases on disconnect. Source commits survive interruptions, so requests may repeat. The next round evaluates up to 20 recent failures without generating alerts for older imports.

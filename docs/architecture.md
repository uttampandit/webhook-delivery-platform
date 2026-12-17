# Architecture and delivery guarantees

This is a local implementation of a webhook sender, operator dashboard, and two synthetic receivers. The configured destinations are fixed; the project is not a customer-facing multi-tenant service.

## Components

```text
publisher
   │ authenticated POST /v1/events
   ▼
Go API ── atomic PostgreSQL transaction ──► events + one delivery per destination
                                                │
                                      PostgreSQL due-work queue
                                                │
                                                ▼
                                         Go worker/reaper
                                      claim + attempt commit
                                                │ signed HTTP outside transaction
                               ┌────────────────┴────────────────┐
                               ▼                                 ▼
                       fulfillment receiver             notification receiver
                       request/dedupe/effect              request/dedupe/effect
                               └────────────────┬────────────────┘
                                                ▼
                                  worker finalizes in PostgreSQL

operator ──► local dashboard/API ──► inspect attempts and replay dead deliveries
```

The PostgreSQL tables hold accepted events, delivery state, attempt history, and replay audit records. PostgreSQL is the scheduler; the implementation does not publish work to a separate broker. Docker Compose is the local runtime and exposes the dashboard/API on loopback. Receiver controls, metrics, and PostgreSQL are not host-published; see [compose.yaml](../compose.yaml).

## One event, two independent deliveries

1. `POST /v1/events` is authenticated, size-limited, validates the idempotency key and request, then calls `EventRepository.AcceptEvent` ([API handler](../internal/api/events_create.go#L20), [transaction](../internal/store/events.go#L158)). In one PostgreSQL transaction, the repository inserts the event and all requested delivery rows. It returns only after commit. The same tenant/key and byte-identical request returns the original event; different bytes conflict.
2. The worker claims due delivery rows using short transactions and `FOR UPDATE SKIP LOCKED`. For each claim it increments the generation and lifetime/cycle counters, stores a lease token, and inserts a `running` attempt before committing ([claims](../internal/store/claims.go)). It loads immutable body and destination snapshots only after row locks are released.
3. `HTTPSender.Send` signs the persisted wire body and sends one bounded HTTP request outside the database transaction ([sender](../internal/delivery/http.go#L33)). Fulfillment and notification have separate delivery rows, so one can fail while the other succeeds.
4. The worker finalizes the attempt and delivery in a separate transaction. The finalizer accepts a write only when delivery status, generation, claim token, and unexpired lease still match ([worker](../internal/delivery/worker.go#L75), [finalizer](../internal/store/finalize.go#L33)).

## Lease recovery, fencing, and the response-loss window

A **lease** is a time-bounded claim. If a process stops after claiming, the reaper marks the still-running attempt `unconfirmed` with `lease_expired`, advances the generation, clears the old token, and schedules retry or marks the delivery dead according to policy ([recovery](../internal/store/recovery.go#L38), [reaper loop](../internal/delivery/reaper.go#L21)). **Fencing** means an old worker cannot update database state after a replacement claim changes the generation/token or the lease expires. It cannot revoke an HTTP request already issued.

The receiver can commit an effect and the worker can then die before finalizing success. After lease recovery, the sender may issue the same stable delivery operation again. The synthetic receiver's own transaction records the request, checks the operation ID in its dedupe ledger, and inserts an effect only once ([receiver transaction](../internal/store/demo.go#L122)). This demonstrates duplicate-request suppression by the receiver. It does not promise exactly-once external effects for arbitrary destinations.

The real child-process test `TestCrashAfterReceiverEffectRepeatsRequestButKeepsOneEffect` kills a worker after its HTTP call and before finalization, then verifies two receiver requests and one effect after recovery ([crash test](../tests/crash/crash_test.go#L347)). The adjacent stale-worker test verifies the old process cannot overwrite the replacement's successful state ([test](../tests/crash/crash_test.go#L371)).

## Identities and replay

- An **ingest idempotency key** identifies one API request for a tenant. Its exact raw request bytes must match on reuse.
- A **delivery operation ID** identifies one destination delivery and remains stable across retries and replay.
- An **attempt ID** identifies one send attempt. Several attempts can belong to one delivery.
- A **replay request key** makes the operator's replay command idempotent. Replay is allowed only for a dead delivery, opens the next delivery cycle, and keeps its operation ID ([replay transaction](../internal/store/replay.go#L27)).

An accepted event with two destinations normally creates two deliveries. A five-attempt cycle can create more than two attempts, and a receiver may see repeated requests. The demo's business-effect count stays at one per operation only when receiver deduplication is enabled.

## Evidence and limits

The project uses PostgreSQL and real HTTP/process tests for locking, crash recovery, response loss, replay races, and signing. See the [verification matrix](verification-matrix.md), [demo evidence](demo.md), [measured benchmark](benchmark.md), and [limitations](limitations.md). These prove behavior in the tested local configuration; they do not prove production availability, arbitrary receiver behavior, or a capacity target.

## Slow receiver isolation

A slow response occupies a worker slot until the HTTP deadline, even when the receiver has already committed its effect. A fast 503 frees that slot much sooner. A healthy destination can therefore wait behind a slow one even though the two deliveries have independent retry budgets.

The [worker process](../cmd/worker/main.go) divides its existing concurrency budget before it claims work. With the default four slots and default limits, one is reserved for fulfillment, one for notification and two are shared. An idle reservation stays available for its own destination. A single busy destination can use at most three of those four slots. Two slots give one to each destination. A single slot remains shared and offers no simultaneous progress. With two slots, a paused sender can delay its own destination’s retry until it resumes or another worker process takes over. The stale-writer test uses three slots so that two remain eligible for the same destination.

The [claim loops](../internal/delivery/isolation.go) run independently in one process. Each [worker claim](../internal/store/claims.go) restricts the pending rows by destination, with the same due-time and ID order, row locks, attempt creation and lease as the unrestricted comparison worker. Migration 003 indexes pending rows by destination and due time. The loops can compete for eligible rows without claiming the same live generation. They share a database pool, sender, metrics and shutdown signal. Reservations protect HTTP capacity per process. They do not protect against a database outage or impose a global rate limit. They also add polling work when idle.

### Destination limits and fair scheduling

Set these optional values in the worker environment or Compose `.env` and recreate the worker to apply them.

```dotenv
WORKER_CONCURRENCY=4
FULFILLMENT_CONCURRENCY=2
NOTIFICATION_CONCURRENCY=3
```

This gives fulfillment one dedicated slot and notification two. Both can use the fourth. The [scheduler](../internal/delivery/isolation.go) shares only the amount by which the two limits together exceed the process budget. If the limits add up to less than the budget, spare slots stay unused. Each blank or omitted limit defaults to the larger of 1 and `WORKER_CONCURRENCY - 1`. The worker rejects values outside 1 through that default. Each worker process enforces its own limits, so adding replicas increases potential concurrency.

When several shared slots open together, the first queue gets up to half, rounded up. The other can use the remainder. The first can fill any leftover capacity. A single available slot goes to the queue that lost the previous turn if it has due work. One busy queue can therefore use all shared slots while the other is idle. An already running request keeps its slot until completion or cleanup. This policy gives both queues opportunities to start work, with no guarantee of equal response times. Checking both queues costs extra database queries.

The [single-slot test](../internal/store/claims_integration_test.go) places five newer notifications behind eight older fulfillment deliveries. It checks ten alternating sends followed by the three remaining fulfillment sends. The [signed HTTP drill](../internal/receiver/slow_receiver_integration_test.go) caps a stalled fulfillment receiver at one slot or a stalled notification receiver at two. Across two local runs in each direction, all 12 healthy deliveries finished before the first timeout. The drill also checks running attempts, retries and persisted effects. These are local failure tests.

```sh
go test -race -tags integration -count=2 -run '^Test(SingleSlotFairness|ConfiguredReceiverLimits)PostgreSQL$' -v ./internal/store ./internal/receiver
```

### Reproduce the comparison

With the project's test PostgreSQL maintenance connection configured as described in the [verification matrix](verification-matrix.md), run the following from the repository root.

```sh
go test -race -tags integration -count=2 -run '^TestSlowReceiverIsolationPostgreSQL$' -v ./internal/receiver
```

The [integration test](../internal/receiver/slow_receiver_integration_test.go) creates a fresh PostgreSQL test database per case. Four deliveries target one receiver. A test HTTP handler lets the signed receiver commit each initial request and withholds the response until its client deadline. Once all eligible slots are blocked, three new orders target both receivers. The test checks the number of leases and running attempts, compares database confirmation times with the first finalized timeout, then reconciles retry histories, receiver requests and effects per operation. The receiver resumes accepting new requests on the first timeout. There is no new runtime fault mode or public control.

Two local runs on December 16, 2026 used four slots, a 10 ms poll interval and a 1.5 s HTTP deadline. The normal runtime defaults are 250 ms and 5 s. Each row combines two runs of three healthy deliveries each.

| Slow receiver | Worker | Healthy acknowledgments before first timeout | Longest healthy acknowledgment in each run |
| --- | --- | ---: | --- |
| Fulfillment | Shared | 0/6 | 1,495.17 ms, 1,453.39 ms |
| Fulfillment | Reserved and shared | 6/6 | 22.86 ms, 22.57 ms |
| Notification | Shared | 0/6 | 1,497.20 ms, 1,478.86 ms |
| Notification | Reserved and shared | 6/6 | 22.58 ms, 18.32 ms |

Acknowledgment latency runs from delivery creation to confirmed success. The timing values describe these local runs only. The test asserts progress before the slow timeout, with no fixed latency target. All ten operations in every case eventually succeeded and had one persisted effect each with receiver deduplication enabled. The first wave used four slots in the shared case and three in the isolated case. The fourth slow delivery waited in PostgreSQL without consuming an attempt.

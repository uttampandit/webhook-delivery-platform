package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/delivery"
)

const MaxClaimSlots = 32 // Same bound as configured worker concurrency.

// A statement-stable DB cutoff lets PostgreSQL bound the due index scan.
// Lease timestamps still come from the clock after candidate rows are locked.
const duePredicate = `
	SELECT id::text
	FROM deliveries
	WHERE status = 'pending'
	  AND next_attempt_at <= statement_timestamp()
	  AND cycle_attempt_count < max_attempts`

const dueOrder = `
	ORDER BY next_attempt_at, id
	LIMIT $1
	FOR UPDATE SKIP LOCKED`

const selectDueDeliveries = duePredicate + dueOrder
const selectDestinationDue = duePredicate + " AND destination_id = $2" + dueOrder

var (
	ErrClaimUnavailable   = errors.New("claim store unavailable")
	ErrClaimCommitUnknown = errors.New("claim commit outcome is unknown")
)

type ClaimRepository struct {
	pool           *pgxpool.Pool
	lease, timeout time.Duration
}

func NewClaimRepository(pool *pgxpool.Pool, lease, timeout time.Duration) (*ClaimRepository, error) {
	if pool == nil || lease < time.Microsecond || timeout <= 0 {
		return nil, ErrInvalidInput
	}
	return &ClaimRepository{pool, lease, timeout}, nil
}

// ForDestination shares the pool and claim protocol, restricting only which
// rows are eligible for a reserved slot.
func (r *ClaimRepository) ForDestination(id string) delivery.Claimer {
	return destinationClaims{r, id}
}

type destinationClaims struct {
	repo *ClaimRepository
	id   string
}

func (c destinationClaims) ClaimDue(ctx context.Context, freeSlots int) ([]delivery.ClaimedDelivery, error) {
	if !isCanonicalUUID(c.id) {
		return nil, ErrInvalidInput
	}
	return c.repo.claimDue(ctx, freeSlots, c.id)
}

// ClaimDue consumes only currently free slots. On any error it returns no send
// data, including commit uncertainty or failure loading data after commitment.
// Such leases, if committed, are left for recovery rather than risking a send
// from an unconfirmed claim. No HTTP work occurs in this repository.
func (r *ClaimRepository) ClaimDue(ctx context.Context, freeSlots int) ([]delivery.ClaimedDelivery, error) {
	return r.claimDue(ctx, freeSlots, "")
}

func (r *ClaimRepository) claimDue(ctx context.Context, freeSlots int, destination string) ([]delivery.ClaimedDelivery, error) {
	if freeSlots < 0 || freeSlots > MaxClaimSlots {
		return nil, ErrInvalidInput
	}
	claims := make([]delivery.ClaimedDelivery, 0, freeSlots)
	if freeSlots == 0 {
		return claims, nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, ErrClaimUnavailable
	}
	defer tx.Rollback(ctx)
	// Lock only deliveries, never the event rows used later for send data.
	query, args := selectDueDeliveries, []any{freeSlots}
	if destination != "" {
		query = selectDestinationDue
		args = append(args, destination)
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, ErrClaimUnavailable
	}
	ids := make([]string, 0, freeSlots)
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, ErrClaimUnavailable
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, ErrClaimUnavailable
	}
	if len(ids) == 0 {
		if err = tx.Commit(ctx); err != nil {
			return nil, ErrClaimCommitUnknown
		}
		return claims, nil
	}
	// The preceding SELECT already holds all row locks. Evaluate the clock
	// once for the whole batch, then derive attempts from the updated rows.
	rows, err = tx.Query(ctx, persistClaims, ids, r.lease.Microseconds())
	if err != nil {
		return nil, ErrClaimUnavailable
	}
	for rows.Next() {
		var c delivery.ClaimedDelivery
		if err = rows.Scan(&c.DeliveryID, &c.EventID, &c.AttemptID, &c.ClaimToken, &c.CycleNo, &c.CycleAttemptNo, &c.AttemptNo, &c.Generation, &c.LeaseUntil, &c.ScheduledAt, &c.StartedAt); err != nil {
			rows.Close()
			return nil, ErrClaimUnavailable
		}
		claims = append(claims, c)
	}
	if rows.Err() != nil || len(claims) != len(ids) {
		return nil, ErrClaimUnavailable
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, ErrClaimCommitUnknown
	}

	// Only fetch immutable data after commit. Match by ID, since the join
	// can return rows in any order. Never expose a partially loaded batch.
	byID := make(map[string]*delivery.ClaimedDelivery, len(claims))
	for i := range claims {
		byID[claims[i].DeliveryID] = &claims[i]
	}
	rows, err = r.pool.Query(ctx, loadClaimBodies, ids)
	if err != nil {
		return nil, ErrClaimUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var id, url, key string
		var body []byte
		var created time.Time
		if err = rows.Scan(&id, &url, &key, &body, &created); err != nil {
			return nil, ErrClaimUnavailable
		}
		c := byID[id]
		if c == nil {
			return nil, ErrClaimUnavailable
		}
		c.URLSnapshot, c.KeyRefSnapshot, c.WireBody, c.EventCreatedAt = url, key, body, created
		delete(byID, id)
	}
	if rows.Err() != nil || len(byID) != 0 {
		return nil, ErrClaimUnavailable
	}
	return claims, nil
}

// WITH ORDINALITY preserves the due-time and ID order from the lock query.
// Only an inserted attempt can produce a claim in the result.
const persistClaims = `
WITH selected AS (
 SELECT id,ord FROM unnest($1::text[]::uuid[]) WITH ORDINALITY AS s(id,ord)
), stamp AS (
 SELECT clock_timestamp() AS t
), claimed AS (
 UPDATE deliveries d SET status='in_flight', generation=d.generation+1,
  claim_token=gen_random_uuid(), lease_until=stamp.t+($2::bigint * interval '1 microsecond'),
  cycle_attempt_count=d.cycle_attempt_count+1, lifetime_attempt_count=d.lifetime_attempt_count+1,
  updated_at=stamp.t
 FROM selected,stamp WHERE d.id=selected.id
 RETURNING d.id,d.event_id,d.cycle_no,d.cycle_attempt_count,d.lifetime_attempt_count,
  d.generation,d.claim_token,d.lease_until,d.next_attempt_at,d.updated_at,selected.ord
), started AS (
 INSERT INTO attempts(id,delivery_id,attempt_no,cycle_no,cycle_attempt_no,generation,claim_token,outcome,started_at)
 SELECT gen_random_uuid(),id,lifetime_attempt_count,cycle_no,cycle_attempt_count,generation,claim_token,'running',updated_at
 FROM claimed ORDER BY ord
 RETURNING id,delivery_id
)
SELECT c.id::text,c.event_id::text,a.id::text,c.claim_token::text,c.cycle_no,
 c.cycle_attempt_count,c.lifetime_attempt_count,c.generation,c.lease_until,c.next_attempt_at,c.updated_at
FROM claimed c JOIN started a ON a.delivery_id=c.id ORDER BY c.ord`

const loadClaimBodies = `
SELECT d.id::text,d.url_snapshot,d.key_ref_snapshot,e.wire_body,e.created_at
FROM deliveries d JOIN events e ON e.tenant_id=d.tenant_id AND e.id=d.event_id
WHERE d.id=ANY($1::text[]::uuid[])`

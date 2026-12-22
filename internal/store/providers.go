package store

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

type Poll struct {
	Provider monitor.Provider `json:"provider"`
	Error    string           `json:"error,omitempty"`
	SyncReport
}
type fetchStatus func(context.Context, monitor.Provider, []string) (monitor.Feed, error)

func SyncStatus(ctx context.Context, pool *pgxpool.Pool, tenant string, providers ...monitor.Provider) []Poll {
	return pollStatus(ctx, pool, tenant, monitor.FetchProvider, providers...)
}

func pollStatus(ctx context.Context, pool *pgxpool.Pool, tenant string, fetch fetchStatus, providers ...monitor.Provider) []Poll {
	results := make([]Poll, len(providers))
	var wg sync.WaitGroup
	for n, p := range providers {
		wg.Go(func() {
			result := &results[n]
			result.Provider = p
			if p.Capacity() == 0 {
				result.Error = "unsupported"
				return
			}
			if err := pollOne(ctx, pool, tenant, p, fetch, result); err != nil {
				result.Error = "storage_unavailable"
			}
		})
	}
	wg.Wait()
	return results
}

// Reserve only this provider. No PostgreSQL connection is held during HTTP.
// If interrupted, the short reservation expires before the next half-hour slot.
func pollOne(ctx context.Context, pool *pgxpool.Pool, tenant string, p monitor.Provider, fetch fetchStatus, result *Poll) error {
	var claimed bool
	err := pool.QueryRow(ctx, `INSERT INTO monitor_sources AS s(tenant_id,provider,last_attempt_at,retry_at)
 VALUES($1,$2,now(),now()+interval '90 seconds')
 ON CONFLICT(tenant_id,provider) DO UPDATE SET
 last_attempt_at=CASE WHEN s.retry_at>now() THEN s.last_attempt_at ELSE now() END,
 retry_at=CASE WHEN s.retry_at>now() THEN s.retry_at ELSE now()+interval '90 seconds' END
 RETURNING last_attempt_at=now(),retry_at,last_complete_at`, tenant, p).Scan(&claimed, &result.RetryAt, &result.LastComplete)
	if err != nil {
		return err
	}
	if !claimed {
		result.Error = "deferred"
		return nil
	}
	var open []string
	if p == monitor.GitHub {
		open, err = OpenGitHubIncidents(ctx, pool, tenant)
		if err != nil {
			return err
		}
	}
	feed, err := fetch(ctx, p, open)
	if err == nil {
		report, e := syncProvider(ctx, pool, tenant, p, feed)
		if e == nil {
			result.SyncReport = report
			return nil
		}
		if !errors.Is(e, ErrOlderFeed) {
			return e
		}
		result.Error = "older_feed"
	} else {
		result.Error = "fetch_failed"
	}
	return pool.QueryRow(ctx, `UPDATE monitor_sources SET poll_error=$3,
 retry_at=greatest(now()+interval '30 minutes',$4::timestamptz)
 WHERE tenant_id=$1 AND provider=$2 RETURNING retry_at`, tenant, p, result.Error, feed.RetryAt).Scan(&result.RetryAt)
}

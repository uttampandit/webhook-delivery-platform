package store

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

var ErrRoundBusy = errors.New("monitor round busy")

// Slot includes a seven-minute offset from UTC half-hours.
func Slot(now time.Time) time.Time {
	return now.UTC().Add(-7 * time.Minute).Truncate(30 * time.Minute).Add(7 * time.Minute)
}

func Collect(ctx context.Context, pool *pgxpool.Pool, tenant string, slot time.Time, token string) error {
	return round(ctx, pool, tenant, slot, func(ctx context.Context) (bool, error) {
		var feeds []Poll
		var wg sync.WaitGroup
		wg.Go(func() { feeds = SyncStatus(ctx, pool, tenant, monitor.GitHub, monitor.Docker, monitor.Cloudflare) })
		ci, err := syncCI(ctx, pool, tenant, token)
		wg.Wait()
		if err != nil {
			return true, err
		}
		partial := false
		for _, p := range feeds {
			if p.Error == "storage_unavailable" {
				return true, ErrStoreUnavailable
			}
			partial = partial || p.Gap != "" || p.Error != ""
		}
		for _, c := range ci {
			partial = partial || c.Gap != ""
		}
		rows, err := pool.Query(ctx, `SELECT s.repository,a.run_id,a.attempt FROM ci_attempts a JOIN ci_sources s USING(tenant_id,repository_id,workflow_id,branch)
 WHERE a.tenant_id=$1 AND a.outcome IN ('failure','timed_out') AND a.updated_at>=now()-interval '45 minutes'
 ORDER BY a.updated_at DESC LIMIT 20`, tenant)
		if err != nil {
			return true, err
		}
		keys, err := pgx.CollectRows(rows, pgx.RowToStructByPos[RunKey])
		if err != nil {
			return true, err
		}
		repo := NewEventRepository(pool)
		for _, key := range keys {
			if _, err = repo.Investigate(ctx, tenant, key, true); err != nil {
				return true, err
			}
		}
		return partial, nil
	})
}

// A session lock dies with the connection. A retry may resume an incomplete
// slot using each source's durable checkpoint, never an open transaction.
func round(ctx context.Context, pool *pgxpool.Pool, tenant string, slot time.Time, run func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 210*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	var ok bool
	if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(510017)").Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrRoundBusy
	}
	tag, err := conn.Exec(ctx, `INSERT INTO monitor_rounds AS r(tenant_id,slot) VALUES($1,$2)
 ON CONFLICT(tenant_id,slot) DO UPDATE SET started_at=now() WHERE r.completed_at IS NULL`, tenant, slot)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	partial, err := run(ctx)
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx, `UPDATE monitor_rounds SET partial=$3,completed_at=now() WHERE tenant_id=$1 AND slot=$2`, tenant, slot, partial)
	return err
}

func MonitorStatus(ctx context.Context, pool *pgxpool.Pool, tenant string) (json.RawMessage, error) {
	var data json.RawMessage
	err := pool.QueryRow(ctx, `SELECT jsonb_build_object(
 'local_enabled',coalesce((SELECT enabled FROM monitor_local WHERE tenant_id=$1),false),
 'latest_slot',(SELECT to_jsonb(r)-'tenant_id' FROM monitor_rounds r WHERE tenant_id=$1 ORDER BY slot DESC LIMIT 1),
 'sources',(SELECT jsonb_agg(t) FROM (
 SELECT provider AS source,last_complete_at,extract(epoch FROM now()-last_complete_at)::integer AS age_seconds,coalesce(poll_error,gap_reason) AS gap,retry_at FROM monitor_sources WHERE tenant_id=$1
 UNION ALL SELECT repository,last_complete_at,extract(epoch FROM now()-last_complete_at)::integer,gap,NULL FROM ci_sources WHERE tenant_id=$1) t),
 'pending_intents',count(*) FILTER(WHERE event_id IS NULL AND eligible),
 'oldest_undelivered',min(created_at) FILTER(WHERE received_at IS NULL AND eligible))
 FROM monitor_alerts WHERE tenant_id=$1`, tenant).Scan(&data)
	return data, err
}

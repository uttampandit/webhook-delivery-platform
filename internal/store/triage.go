package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

type AttemptSummary struct {
	RunID    int64
	Attempt  int
	Outcome  string
	Updated  time.Time
	Complete bool
}
type SourceHealth struct {
	Provider monitor.Provider
	State    string
	monitor.Health
}
type TriagePage struct {
	Providers            []SourceHealth
	Sources              []monitor.Source
	CI, Status           monitor.Health
	CIState, StatusState string
	Items                []AttemptSummary
	Next                 string
}

func (r *APIReadRepository) ReadInvestigation(ctx context.Context, tenant string, k RunKey) (monitor.Report, error) {
	return r.events.Investigate(ctx, tenant, k, false)
}

func (r *APIReadRepository) ReadAttempts(ctx context.Context, tenant string, k RunKey) (TriagePage, error) {
	page := TriagePage{Items: []AttemptSummary{}, Sources: monitor.Sources()}
	w, err := k.Source()
	if err != nil {
		return page, err
	}
	err = pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var now time.Time
		err := tx.QueryRow(ctx, `SELECT now(),c.last_complete_at,coalesce(c.gap,''),m.last_complete_at,coalesce(m.poll_error,m.gap_reason,'')
 FROM (SELECT $1::uuid AS tenant_id) t
 LEFT JOIN ci_sources c ON c.tenant_id=t.tenant_id AND c.repository_id=$2 AND c.workflow_id=$3 AND c.branch=$4
 LEFT JOIN monitor_sources m ON m.tenant_id=t.tenant_id AND m.provider='github'`, tenant, w.RepoID, w.WorkflowID, w.Branch).Scan(&now, &page.CI.LastComplete, &page.CI.Gap, &page.Status.LastComplete, &page.Status.Gap)
		if err != nil {
			return err
		}
		page.CIState = page.CI.State(now, monitor.FreshFor)
		page.StatusState = page.Status.State(now, monitor.FreshFor)
		for _, p := range []monitor.Provider{monitor.Docker, monitor.Cloudflare} {
			item := SourceHealth{Provider: p}
			err = tx.QueryRow(ctx, `SELECT last_complete_at,coalesce(poll_error,gap_reason,'') FROM monitor_sources WHERE tenant_id=$1 AND provider=$2`, tenant, p).Scan(&item.LastComplete, &item.Gap)
			if err != nil && err != pgx.ErrNoRows {
				return err
			}
			item.State = item.Health.State(now, monitor.FreshFor)
			page.Providers = append(page.Providers, item)
		}
		// IDs and attempt numbers are immutable, even when a pending run finishes.
		rows, err := tx.Query(ctx, `SELECT run_id,attempt,outcome,updated_at,complete FROM ci_attempts
 WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4
 AND ($5::bigint=0 OR (run_id,attempt)<($5,$6::integer))
 ORDER BY run_id DESC,attempt DESC LIMIT 11`, tenant, w.RepoID, w.WorkflowID, w.Branch, k.RunID, k.Attempt)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(page.Items) == 10 {
				last := page.Items[9]
				page.Next = fmt.Sprintf("%d.%d", last.RunID, last.Attempt)
				break
			}
			var a AttemptSummary
			if err := rows.Scan(&a.RunID, &a.Attempt, &a.Outcome, &a.Updated, &a.Complete); err != nil {
				return err
			}
			page.Items = append(page.Items, a)
		}
		return rows.Err()
	})
	return page, err
}

package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

// A dedicated session holds a single collector lock, never a transaction
// during HTTP. Closing it releases the lock even after cancellation.
type ciBudget struct{ conn *pgx.Conn }

func (b ciBudget) Reserve(ctx context.Context) (time.Time, error) {
	_, err := b.conn.Exec(ctx, `DELETE FROM ci_requests WHERE requested_at <= now()-interval '1 hour'
 AND coalesce(retry_at,requested_at)<=now()`)
	if err != nil {
		return time.Time{}, err
	}
	var retry *time.Time
	err = b.conn.QueryRow(ctx, `SELECT greatest(max(retry_at) FILTER(WHERE retry_at>now()),
 CASE WHEN count(*)>=40 THEN min(requested_at)+interval '1 hour' END) FROM ci_requests`).Scan(&retry)
	if err != nil {
		return time.Time{}, err
	}
	if retry != nil {
		return retry.UTC(), nil
	}
	_, err = b.conn.Exec(ctx, "INSERT INTO ci_requests DEFAULT VALUES")
	return time.Time{}, err
}

func (b ciBudget) DeferUntil(ctx context.Context, t time.Time) error {
	_, err := b.conn.Exec(ctx, "UPDATE ci_requests SET retry_at=$1 WHERE requested_at=(SELECT max(requested_at) FROM ci_requests)", t)
	return err
}

type CIReport struct {
	Repository string     `json:"repository"`
	Attempts   int        `json:"attempts_observed"`
	Gap        string     `json:"gap,omitempty"`
	Complete   *time.Time `json:"last_complete_at"`
	Retry      *time.Time `json:"retry_at,omitempty"`
}

func SyncCI(ctx context.Context, pool *pgxpool.Pool, tenant string) ([]CIReport, error) {
	return syncCI(ctx, pool, tenant, "")
}
func syncCI(ctx context.Context, pool *pgxpool.Pool, tenant, token string) ([]CIReport, error) {
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	var locked bool
	if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(460017)").Scan(&locked); err != nil {
		return nil, err
	}
	if !locked {
		return nil, errors.New("CI import in progress")
	}
	scanner := monitor.NewScanner(ciBudget{conn})
	defer scanner.Close()
	scanner.UsePublicToken(token)
	var reports []CIReport
	for _, w := range monitor.Sources() {
		cursor, err := ciCursor(ctx, conn, tenant, w)
		if err != nil {
			return nil, err
		}
		scanner.LimitWorkflow(4)
		scan := scanner.ScanWorkflow(ctx, w, cursor)
		if scanner.Err() != nil {
			return nil, scanner.Err()
		}
		report, err := saveCI(ctx, conn, tenant, scan)
		if err != nil {
			return nil, err
		}
		if t := scanner.RetryAt(); !t.IsZero() {
			report.Retry = &t
		}
		reports = append(reports, report)
	}
	return reports, nil
}

func ciCursor(ctx context.Context, conn *pgx.Conn, tenant string, w monitor.Source) (monitor.Cursor, error) {
	var c monitor.Cursor
	args := []any{tenant, w.RepoID, w.WorkflowID, w.Branch}
	err := conn.QueryRow(ctx, `SELECT coalesce(max(checkpoint),0) FROM ci_sources
 WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4`, args...).Scan(&c.Checkpoint)
	if err != nil {
		return c, err
	}
	// An attempt after a hole cannot exempt an earlier missing attempt.
	rows, err := conn.Query(ctx, `WITH numbered AS (
 SELECT run_id,attempt,complete,observed_at,row_number() OVER (PARTITION BY run_id ORDER BY attempt) AS pos
 FROM ci_attempts WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4)
 SELECT run_id,coalesce(min(pos) FILTER(WHERE NOT complete OR attempt<>pos)-1,count(*)),
 bool_or(NOT complete OR attempt<>pos) AS pending
 FROM numbered GROUP BY run_id ORDER BY pending DESC,max(observed_at),run_id`, args...)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	c.Known = map[int64]int{}
	old := false
	for rows.Next() {
		var id int64
		var n int
		var pending bool
		if err = rows.Scan(&id, &n, &pending); err != nil {
			return c, err
		}
		c.Known[id] = n
		if pending {
			c.Pending = append(c.Pending, id)
		} else if !old {
			c.Revisit = append(c.Revisit, id)
			old = true
		}
	}
	return c, rows.Err()
}

func saveCI(ctx context.Context, conn *pgx.Conn, tenant string, scan monitor.Scan) (CIReport, error) {
	w := scan.Source
	out := CIReport{Repository: w.Repository, Attempts: len(scan.Attempts), Gap: scan.Gap}
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var baseline *time.Time
		if err := tx.QueryRow(ctx, `SELECT max(last_complete_at) FROM ci_sources WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4 AND gap IS NULL`, tenant, w.RepoID, w.WorkflowID, w.Branch).Scan(&baseline); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO ci_sources AS s
 (tenant_id,repository_id,workflow_id,branch,repository,workflow_file,observed_at,last_complete_at,checkpoint,gap)
 VALUES($1,$2,$3,$4,$5,$6,now(),CASE WHEN $7::text='' THEN now() END,
 CASE WHEN $7='' THEN nullif($8::bigint,0) END,nullif($7,''))
 ON CONFLICT(tenant_id,repository_id,workflow_id,branch) DO UPDATE SET
 observed_at=now(),last_complete_at=coalesce(excluded.last_complete_at,s.last_complete_at),
 checkpoint=coalesce(excluded.checkpoint,s.checkpoint),gap=excluded.gap
 RETURNING last_complete_at`, tenant, w.RepoID, w.WorkflowID, w.Branch, w.Repository, w.File, scan.Gap, scan.Head).Scan(&out.Complete)
		if err != nil {
			return err
		}
		if len(scan.Checked) > 0 {
			_, err = tx.Exec(ctx, `UPDATE ci_attempts SET observed_at=now() WHERE tenant_id=$1 AND repository_id=$2
 AND workflow_id=$3 AND branch=$4 AND run_id=ANY($5)`, tenant, w.RepoID, w.WorkflowID, w.Branch, scan.Checked)
			if err != nil {
				return err
			}
		}
		for _, a := range scan.Attempts {
			tag, err := tx.Exec(ctx, `INSERT INTO ci_attempts AS a
 (tenant_id,repository_id,workflow_id,branch,run_id,attempt,outcome,started_at,updated_at,observed_at,complete,link,jobs,alert_candidate)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,now(),$10,$11,$12,$13)
 ON CONFLICT(tenant_id,repository_id,workflow_id,branch,run_id,attempt) DO UPDATE SET
 outcome=excluded.outcome,started_at=excluded.started_at,updated_at=excluded.updated_at,
 observed_at=now(),complete=excluded.complete,jobs=excluded.jobs
 WHERE excluded.updated_at>=a.updated_at AND (NOT a.complete OR excluded.complete)`, tenant, w.RepoID, w.WorkflowID, w.Branch, a.RunID, a.Number, a.Outcome, a.Started, a.Updated, a.Complete, a.Link, a.Jobs, baseline != nil && scan.Gap == "" && a.Updated.After(*baseline))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 && scan.Gap == "" {
				return errors.New("stale CI attempt")
			}
		}
		return nil
	})
	if out.Complete != nil {
		utc := out.Complete.UTC()
		out.Complete = &utc
	}
	return out, err
}

// CIHistory reads only saved metadata. Limit displayed attempts per source.
func CIHistory(ctx context.Context, pool *pgxpool.Pool, tenant string) (json.RawMessage, error) {
	var data json.RawMessage
	err := pool.QueryRow(ctx, `SELECT coalesce(jsonb_agg((to_jsonb(s)-'tenant_id') ||
 jsonb_build_object('attempts',coalesce((
 SELECT jsonb_agg(t ORDER BY updated_at DESC,run_id DESC,attempt DESC) FROM (
 SELECT run_id,attempt,outcome,started_at,updated_at,observed_at,complete,link,jobs FROM ci_attempts a
 WHERE (a.tenant_id,a.repository_id,a.workflow_id,a.branch)=(s.tenant_id,s.repository_id,s.workflow_id,s.branch)
 ORDER BY updated_at DESC,run_id DESC,attempt DESC LIMIT 20) t),'[]'::jsonb))
 ORDER BY s.repository),'[]'::jsonb) FROM ci_sources s WHERE tenant_id=$1`, tenant).Scan(&data)
	return data, err
}

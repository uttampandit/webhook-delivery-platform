package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

type RunKey struct {
	Repository string
	RunID      int64
	Attempt    int
}

func (k RunKey) Source() (monitor.Source, error) {
	for _, w := range monitor.Sources() {
		if w.Repository == k.Repository {
			return w, nil
		}
	}
	return monitor.Source{}, pgx.ErrNoRows
}

// Investigate uses one database snapshot. Only an explicit CLI evaluation
// records a revision. Read-only dashboard requests never create findings.
func (repo *EventRepository) Investigate(ctx context.Context, tenant string, k RunKey, save bool) (monitor.Report, error) {
	var r monitor.Report
	w, err := k.Source()
	if err != nil {
		return r, err
	}
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if save {
		options.AccessMode = pgx.ReadWrite
	}
	args := []any{tenant, w.RepoID, w.WorkflowID, w.Branch, k.RunID, k.Attempt}
	err = pgx.BeginTxFunc(ctx, repo.pool, options, func(tx pgx.Tx) error {
		var a monitor.Attempt
		var ci, status monitor.Health
		var now time.Time
		a.RunID, a.Number = k.RunID, k.Attempt
		err := tx.QueryRow(ctx, `SELECT now(),a.outcome,a.started_at,a.updated_at,a.complete,a.jobs,
 s.last_complete_at,coalesce(s.gap,''),m.last_complete_at,coalesce(m.poll_error,m.gap_reason,'')
 FROM ci_attempts a JOIN ci_sources s USING(tenant_id,repository_id,workflow_id,branch)
 LEFT JOIN monitor_sources m ON m.tenant_id=a.tenant_id AND m.provider='github'
 WHERE a.tenant_id=$1 AND a.repository_id=$2 AND a.workflow_id=$3 AND a.branch=$4 AND a.run_id=$5 AND a.attempt=$6`, args...).Scan(&now, &a.Outcome, &a.Started, &a.Updated, &a.Complete, &a.Jobs, &ci.LastComplete, &ci.Gap, &status.LastComplete, &status.Gap)
		if err != nil {
			return err
		}
		start := a.Started
		if start == nil {
			start = &a.Updated
		}
		health := map[monitor.Provider]monitor.Health{monitor.GitHub: status}
		var impacts []monitor.Impact
		for _, p := range []monitor.Provider{monitor.GitHub, monitor.Docker, monitor.Cloudflare} {
			h := health[p]
			if p != monitor.GitHub {
				err = tx.QueryRow(ctx, `SELECT last_complete_at,coalesce(poll_error,gap_reason,'') FROM monitor_sources WHERE tenant_id=$1 AND provider=$2`, tenant, p).Scan(&h.LastComplete, &h.Gap)
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
			}
			items, e := readImpacts(ctx, tx, tenant, p, *start, a.Updated, &h)
			if e != nil {
				return e
			}
			health[p] = h
			impacts = append(impacts, items...)
		}
		r = monitor.ExplainProviders(now, w, a, ci, health, impacts)
		err = tx.QueryRow(ctx, `SELECT attempt,outcome FROM ci_attempts WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3
 AND branch=$4 AND run_id=$5 ORDER BY attempt DESC LIMIT 1`, args[:5]...).Scan(&r.LatestAttempt, &r.LatestOutcome)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT count(DISTINCT repository_id) FROM ci_attempts WHERE tenant_id=$1 AND repository_id<>$2
 AND outcome IN ('failure','timed_out') AND started_at<$4 AND updated_at>$3`, tenant, w.RepoID, *start, a.Updated).Scan(&r.OtherRepositories)
		if err != nil || !save {
			return err
		}
		// Compare semantic evidence, excluding moving freshness timestamps.
		var revision int
		var same bool
		err = tx.QueryRow(ctx, `SELECT revision,report-'CI'-'Status'=$7::jsonb-'CI'-'Status' FROM ci_findings
 WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4 AND run_id=$5 AND attempt=$6
 ORDER BY revision DESC LIMIT 1`, append(args, r)...).Scan(&revision, &same)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if same {
			_, err = tx.Exec(ctx, `UPDATE ci_findings SET last_evaluated_at=now() WHERE tenant_id=$1 AND repository_id=$2
 AND workflow_id=$3 AND branch=$4 AND run_id=$5 AND attempt=$6 AND revision=$7`, append(args, revision)...)
		} else {
			revision++
			_, err = tx.Exec(ctx, `INSERT INTO ci_findings(tenant_id,repository_id,workflow_id,branch,run_id,attempt,revision,report)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, append(args, revision, r)...)
		}
		if err == nil {
			return queueAlert(ctx, tx, tenant, w, r, revision)
		}
		return err
	})
	return r, err
}

func readImpacts(ctx context.Context, tx pgx.Tx, tenant string, p monitor.Provider, start, end time.Time, h *monitor.Health) ([]monitor.Impact, error) {
	rows, err := tx.Query(ctx, `SELECT i.incident_id,i.title,i.state,i.components,i.started_at,i.resolved_at,i.published_at,i.modified_at,
 coalesce((SELECT jsonb_agg(t) FROM (
 SELECT update_id AS "ID",summary AS "Summary",modified_at AS "Modified" FROM monitor_update_revisions
 WHERE tenant_id=i.tenant_id AND provider=i.provider AND incident_id=i.incident_id
 ORDER BY modified_at DESC,observed_at DESC,digest LIMIT 3) t),'[]'::jsonb)
 FROM monitor_incidents i WHERE i.tenant_id=$1 AND i.provider=$4
 AND coalesce(i.started_at,i.published_at)<$3 AND (i.resolved_at IS NULL OR i.resolved_at>$2)
 ORDER BY i.modified_at DESC,i.incident_id LIMIT 21`, tenant, start, end, p)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []monitor.Impact
	for rows.Next() {
		var i monitor.Impact
		if err := rows.Scan(&i.ID, &i.Title, &i.State, &i.Components, &i.Started, &i.Resolved, &i.Published, &i.Modified, &i.Updates); err != nil {
			return nil, err
		}
		if len(list) == 20 {
			h.Gap = "incident_limit"
			break
		}
		if !monitor.ValidID(i.ID) {
			h.Gap = "invalid_id"
			continue
		}
		i.Provider = string(p)
		i.Link = p.Link(i.ID)
		list = append(list, i)
	}
	return list, rows.Err()
}

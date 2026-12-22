package main

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

//go:embed public.html
var layout string

func stamp(t *time.Time) string {
	if t == nil {
		return "Awaiting scan"
	}
	return t.UTC().Format("02 Jan 2006 · 15:04 UTC")
}

var view = template.Must(template.New("monitor").Funcs(template.FuncMap{"stamp": stamp}).Parse(layout))

type sourceRow struct {
	Name, Link, Result, Note, Detail string
	Complete                         *time.Time
	Partial                          bool
}
type snapshot struct {
	Retry                          *time.Time
	At                             *time.Time
	Providers, Workflows, Findings []sourceRow
}
type dashboard struct {
	data  atomic.Pointer[snapshot]
	rules string
}

// Only the collector and startup refresh the cache. Visitors cannot wake Neon.
func (d *dashboard) refresh(ctx context.Context, pool *pgxpool.Pool) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	const tenant = config.TenantID
	var page snapshot
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT max(completed_at) FROM monitor_rounds WHERE tenant_id=$1", tenant).Scan(&page.At); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT max(retry_at) FROM ci_requests WHERE retry_at>now()").Scan(&page.Retry); err != nil {
			return err
		}
		for _, p := range []monitor.Provider{monitor.GitHub, monitor.Docker, monitor.Cloudflare} {
			s := sourceRow{Name: map[monitor.Provider]string{monitor.GitHub: "GitHub", monitor.Docker: "Docker", monitor.Cloudflare: "Cloudflare"}[p], Link: "https://www." + string(p) + "status.com/"}
			var count int
			err := tx.QueryRow(ctx, `SELECT last_complete_at, gap_reason IS NOT NULL OR poll_error IS NOT NULL,
 (SELECT count(*) FROM monitor_incidents WHERE tenant_id=$1 AND provider=$2 AND state NOT IN ('resolved','postmortem'))
 FROM monitor_sources WHERE tenant_id=$1 AND provider=$2`, tenant, p).Scan(&s.Complete, &s.Partial, &count)
			if err != nil && err != pgx.ErrNoRows {
				return err
			}
			if s.Complete != nil {
				s.Result = fmt.Sprintf("%d open", count)
			}
			page.Providers = append(page.Providers, s)
		}
		for _, w := range monitor.Sources() {
			s := sourceRow{Name: w.Repository, Link: "https://github.com/" + w.Repository + "/actions/workflows/" + w.File, Note: w.File + " · " + w.Branch}
			args := []any{tenant, w.RepoID, w.WorkflowID, w.Branch}
			var id int64
			var attempt int
			err := tx.QueryRow(ctx, `SELECT c.last_complete_at,c.gap IS NOT NULL,coalesce(a.run_id,0),coalesce(a.attempt,0),coalesce(a.outcome,'')
 FROM ci_sources c LEFT JOIN LATERAL (SELECT run_id,attempt,outcome FROM ci_attempts WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4 ORDER BY updated_at DESC,run_id DESC,attempt DESC LIMIT 1) a ON true
 WHERE c.tenant_id=$1 AND c.repository_id=$2 AND c.workflow_id=$3 AND c.branch=$4`, args...).Scan(&s.Complete, &s.Partial, &id, &attempt, &s.Result)
			if err != nil && err != pgx.ErrNoRows {
				return err
			}
			if id > 0 {
				s.Link = runURL(w, id, attempt)
			}
			page.Workflows = append(page.Workflows, s)
			var f sourceRow
			var report []byte
			err = tx.QueryRow(ctx, `SELECT run_id,attempt,report->>'Assessment',last_evaluated_at, CASE WHEN pg_column_size(report)<=1048576 THEN report END FROM ci_findings
 WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4 AND last_evaluated_at>now()-interval '24 hours'
 ORDER BY last_evaluated_at DESC,revision DESC LIMIT 1`, args...).Scan(&id, &attempt, &f.Result, &f.Complete, &report)
			if err == pgx.ErrNoRows {
				continue
			}
			if err != nil {
				return err
			}
			switch f.Result {
			case "relevant", "possible", "no match", "insufficient data", "context":
			default:
				continue
			}
			f.Detail = publicEvidence(w, id, attempt, report)
			f.Name = w.Repository
			f.Link = runURL(w, id, attempt)
			f.Note = fmt.Sprintf("Run %d · attempt %d", id, attempt)
			page.Findings = append(page.Findings, f)
		}
		return nil
	})
	if err == nil {
		d.data.Store(&page)
	}
	return err
}
func runURL(w monitor.Source, id int64, attempt int) string {
	return fmt.Sprintf("https://github.com/%s/actions/runs/%d/attempts/%d", w.Repository, id, attempt)
}
func (d *dashboard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := d.data.Load()
	if p == nil {
		w.WriteHeader(503)
		return
	}
	now := time.Now()
	state := func(s sourceRow) string {
		if s.Partial {
			return "Partial"
		}
		if s.Complete == nil {
			return "Waiting"
		}
		if now.Sub(*s.Complete) > monitor.FreshFor {
			return "Stale"
		}
		return "Fresh"
	}
	fresh := 0
	for _, list := range [][]sourceRow{p.Providers, p.Workflows} {
		for _, s := range list {
			if state(s) == "Fresh" {
				fresh++
			}
		}
	}
	renderPublic(w, "monitor", struct {
		*snapshot
		Fresh int
		State func(sourceRow) string
	}{p, fresh, state})
}
func renderPublic(w http.ResponseWriter, name string, data any) {
	var body bytes.Buffer
	if err := view.ExecuteTemplate(&body, name, data); err != nil {
		w.WriteHeader(500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60")
	policy := "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	if name == "history" || name == "monitor" {
		policy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
	}
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(body.Bytes())
}

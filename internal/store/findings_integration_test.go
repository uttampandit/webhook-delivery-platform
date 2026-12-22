//go:build integration

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

func TestFindingRevisions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	tenant := config.TenantID
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	w := monitor.Sources()[0]
	start := time.Now().UTC().Add(-time.Minute)
	end := start.Add(30 * time.Second)
	job := monitor.Job{ID: 11, Outcome: "failure", FailedSteps: []monitor.Step{{Number: 1, Outcome: "failure", Label: "checkout", Started: &start, Finished: &end}}}
	other := job
	other.ID = 12
	a := monitor.Attempt{RunID: 1, Number: 1, Outcome: "failure", Updated: end, Started: &start, Complete: true, Jobs: []monitor.Job{job, other}}
	for _, source := range monitor.Sources()[:2] {
		if _, err := saveCI(ctx, conn.Conn(), tenant, monitor.Scan{Source: source, Head: 1, Attempts: []monitor.Attempt{a}}); err != nil {
			t.Fatal(err)
		}
	}
	r := NewEventRepository(pool)
	key := RunKey{w.Repository, 1, 1}
	evaluate := func(want string) {
		t.Helper()
		result, e := r.Investigate(ctx, tenant, key, true)
		if e != nil || result.Assessment != want || result.OtherRepositories != 1 {
			t.Fatal(result, e)
		}
	}
	evaluate("insufficient data")
	f := incidentFeed()
	i := &f.Incidents[0]
	i.Created = end.Add(time.Second)
	i.Started = &start
	i.Components = []struct{ ID string }{{monitor.GitOperations}}
	if _, err = SyncGitHub(ctx, pool, tenant, f); err != nil {
		t.Fatal(err)
	}
	evaluate("relevant")
	if q, e := PendingAlerts(ctx, pool, tenant); e != nil || len(q) != 0 {
		t.Fatal("history alert", e)
	}
	claimExec(t, ctx, pool, "UPDATE ci_attempts SET alert_candidate=true")
	if _, e := r.Investigate(ctx, tenant, RunKey{monitor.Sources()[1].Repository, 1, 1}, true); e != nil {
		t.Fatal(e)
	}
	evaluate("relevant")
	if q, e := PendingAlerts(ctx, pool, tenant); e != nil || len(q) != 1 {
		t.Fatal("first-party only", len(q), e)
	}
	f.Updated = f.Updated.Add(time.Minute)
	i.Updated = f.Updated
	i.Resolved = &start
	i.Status = "resolved"
	if _, err = SyncGitHub(ctx, pool, tenant, f); err != nil {
		t.Fatal(err)
	}
	evaluate("no match")
	a.Number = 2
	a.Outcome = "success"
	a.Jobs = []monitor.Job{}
	if _, err = saveCI(ctx, conn.Conn(), tenant, monitor.Scan{Source: w, Head: 1, Attempts: []monitor.Attempt{a}}); err != nil {
		t.Fatal(err)
	}
	evaluate("no match")
	if q, e := PendingAlerts(ctx, pool, tenant); e != nil || len(q) != 0 {
		t.Fatal("obsolete alert", e)
	}
	var n int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM ci_findings").Scan(&n); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	if _, err = r.Investigate(ctx, "00000000-0000-4000-8000-000000000099", key, false); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("tenant leak", err)
	}
}

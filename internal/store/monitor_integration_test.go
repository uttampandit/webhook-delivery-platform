//go:build integration

package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
	"github.com/uttampandit/webhook-delivery-platform/internal/testutil"
)

func monitorFixture(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	db, err := testutil.NewDatabase(ctx, t)
	if err != nil {
		t.Fatal(err)
	}
	applyEventSchema(t, ctx, db.Pool)
	claimExec(t, ctx, db.Pool, "INSERT INTO tenants(id,name) VALUES($1,'test')", config.TenantID)
	return db.Pool
}

func incidentFeed() monitor.Feed {
	at := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	return monitor.Feed{Updated: at, PageIDs: []string{"i1"}, Incidents: []monitor.Incident{{
		ID: "i1", Name: "Service disruption", Created: at, Updated: at, Status: "investigating",
		Updates: []monitor.Update{{ID: "u1", IncidentID: "i1", Body: "Earlier", Status: "investigating", Created: at, Updated: at, Digest: sha256.Sum256([]byte("Earlier"))}},
	}}}
}

func TestMonitorConcurrentImportAndCorrections(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	feed := incidentFeed()
	type result struct {
		report SyncReport
		err    error
	}
	start := make(chan struct{})
	done := make(chan result, 4)
	for range 4 {
		go func() { <-start; r, e := SyncGitHub(ctx, pool, config.TenantID, feed); done <- result{r, e} }()
	}
	close(start)
	var updates, revisions int64
	var history int
	for range 4 {
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.report.Origin == "history" {
			history++
		}
		updates += r.report.NewUpdates
		revisions += r.report.NewRevisions
	}
	if updates != 1 || revisions != 1 || history != 1 {
		t.Fatalf("updates %d revisions %d first imports %d", updates, revisions, history)
	}
	open, err := OpenGitHubIncidents(ctx, pool, config.TenantID)
	if err != nil || len(open) != 1 || open[0] != "i1" {
		t.Fatal(open, err)
	}
	syncFeed := func(f monitor.Feed) SyncReport {
		t.Helper()
		r, e := SyncGitHub(ctx, pool, config.TenantID, f)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	first := syncFeed(feed)
	if first.NewUpdates != 0 || first.NewRevisions != 0 || first.LastComplete == nil {
		t.Fatal(first)
	}
	truncated := monitor.Feed{Updated: feed.Updated.Add(time.Minute), PageIDs: []string{}}
	gap := syncFeed(truncated)
	if gap.Gap != "unresolved_missing" || gap.FirstGap == nil || !gap.LastComplete.Equal(*first.LastComplete) {
		t.Fatal(gap)
	}
	changed := incidentFeed()
	changed.Updated = feed.Updated.Add(2 * time.Minute)
	i := &changed.Incidents[0]
	i.Status = "resolved"
	i.Updated = changed.Updated
	i.Resolved = &i.Updated
	u := &i.Updates[0]
	u.Body = "Edited"
	u.Digest = sha256.Sum256([]byte(u.Body))
	i.Updates = append(i.Updates, monitor.Update{ID: "u2", IncidentID: "i1", Created: i.Updated, Updated: i.Updated, Status: i.Status, Body: "Fixed", Digest: sha256.Sum256([]byte("Fixed"))})
	edited := syncFeed(changed)
	if edited.Gap != "" || edited.FirstGap == nil || edited.NewUpdates != 1 || edited.NewRevisions != 2 || edited.Origin != "catchup" {
		t.Fatal(edited)
	}
	if _, err = SyncGitHub(ctx, pool, config.TenantID, feed); !errors.Is(err, ErrOlderFeed) {
		t.Fatal("accepted older page", err)
	}
	feed.Updated = changed.Updated.Add(time.Minute)
	if report := syncFeed(feed); report.Gap != "missing_updates" || report.NewRevisions != 0 {
		t.Fatal(report)
	}
	open, err = OpenGitHubIncidents(ctx, pool, config.TenantID)
	if err != nil || len(open) != 0 {
		t.Fatal("stale update reopened incident")
	}
	raw, err := GitHubTimeline(ctx, pool, config.TenantID, "i1")
	if err != nil {
		t.Fatal(err)
	}
	var timeline struct {
		State   string
		Updates []struct {
			Origin    string
			Revisions []struct{ Summary string }
		}
	}
	if err = json.Unmarshal(raw, &timeline); err != nil || timeline.State != "resolved" || len(timeline.Updates) != 2 ||
		timeline.Updates[0].Origin != "history" || timeline.Updates[1].Origin != "catchup" ||
		len(timeline.Updates[0].Revisions) != 2 || timeline.Updates[0].Revisions[1].Summary != "Edited" {
		t.Fatalf("bad history %s", raw)
	}
	truncated.Updated = feed.Updated.Add(time.Minute)
	if report := syncFeed(truncated); report.Gap != "missing_incidents" {
		t.Fatal(report)
	}
	const other = "00000000-0000-4000-8000-000000000099"
	if _, err = GitHubTimeline(ctx, pool, other, "i1"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("tenant leak")
	}
	claimExec(t, ctx, pool, "INSERT INTO tenants(id,name) VALUES($1,'other')", other)
	if report, e := SyncGitHub(ctx, pool, other, incidentFeed()); e != nil || report.NewUpdates != 1 || report.Origin != "history" {
		t.Fatal(report, e)
	}
	var count int
	if err = pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM events)+(SELECT count(*) FROM deliveries)").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected outbound work", err)
	}
}

func TestMonitorCommitInterruption(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	// A deferred trigger holds the import at commit until the test disconnects it.
	claimExec(t, ctx, pool, `CREATE FUNCTION wait_monitor_commit() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN PERFORM pg_advisory_xact_lock(450017); RETURN NEW; END $$;
 CREATE CONSTRAINT TRIGGER wait_at_commit AFTER INSERT ON monitor_updates
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_monitor_commit()`)
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(ctx)
	if _, err = blocker.Exec(ctx, "SELECT pg_advisory_xact_lock(450017)"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, e := SyncGitHub(ctx, pool, config.TenantID, incidentFeed()); done <- e }()
	awaitClaimState(t, ctx, pool, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND locktype='advisory' AND objid=450017 AND NOT granted)`)
	// Only the waiting writer in this generated test database can match.
	var terminated bool
	if err = pool.QueryRow(ctx, `SELECT pg_terminate_backend(pid) FROM pg_locks
 WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND locktype='advisory' AND objid=450017 AND NOT granted`).Scan(&terminated); err != nil || !terminated {
		t.Fatal(err)
	}
	if err = <-done; err == nil {
		t.Fatal("interrupted commit reported success")
	}
	if err = blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM monitor_sources)+(SELECT count(*) FROM monitor_incidents)
 +(SELECT count(*) FROM monitor_updates)+(SELECT count(*) FROM monitor_update_revisions)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial import survived", count, err)
	}
	// Lose the result of the committed retry, destroy the connections, then
	// retry through a new pool with no in-memory checkpoint.
	if _, err = SyncGitHub(ctx, pool, config.TenantID, incidentFeed()); err != nil {
		t.Fatal(err)
	}
	fresh, err := pgxpool.NewWithConfig(ctx, pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	pool.Reset()
	report, err := SyncGitHub(ctx, fresh, config.TenantID, incidentFeed())
	if err != nil || report.NewUpdates != 0 || report.NewRevisions != 0 || report.Origin != "catchup" || report.LastComplete == nil {
		t.Fatal("restart duplicated history", report, err)
	}
}

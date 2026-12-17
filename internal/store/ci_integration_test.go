//go:build integration

package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

func TestCIHistoryRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	connect := func() *pgx.Conn {
		conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close(context.Background()) })
		return conn
	}
	conn := connect()
	tenant := config.TenantID
	sources := monitor.Sources()
	now := time.Now().UTC()
	save := func(s monitor.Scan) CIReport {
		t.Helper()
		r, err := saveCI(ctx, conn, tenant, s)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	read := func(w monitor.Source) monitor.Cursor {
		t.Helper()
		c, err := ciCursor(ctx, conn, tenant, w)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := monitor.Attempt{RunID: 1, Number: 1, Outcome: "failure", Updated: now, Complete: true, Jobs: []monitor.Job{{ID: 77, FailedSteps: []monitor.Step{{Number: 5, Label: "checkout"}}}}}
	scan := monitor.Scan{Head: 1, Source: sources[0], Attempts: []monitor.Attempt{first}}
	baseline := save(scan)
	if baseline.Complete == nil {
		t.Fatal(baseline)
	}
	scan.Head = 2
	scan.Gap = "partial_jobs"
	scan.Attempts = []monitor.Attempt{{RunID: 2, Number: 2, Outcome: "success", Updated: now, Complete: true, Jobs: []monitor.Job{}}}
	partial := save(scan)
	if partial.Complete == nil || !partial.Complete.Equal(*baseline.Complete) {
		t.Fatal("advanced on partial data")
	}
	conn.Close(ctx)
	conn = connect()
	c := read(sources[0])
	if c.Checkpoint != 1 || c.Known[1] != 1 || c.Known[2] != 0 || len(c.Pending) != 1 || c.Pending[0] != 2 {
		t.Fatal(c)
	}
	if c := read(sources[2]); len(c.Known) != 0 || c.Checkpoint != 0 {
		t.Fatal("repository leak")
	}
	scan.Gap = ""
	first.RunID = 2
	scan.Attempts = append(scan.Attempts, first)
	save(scan)
	save(scan)
	if c := read(scan.Source); c.Checkpoint != 2 || c.Known[2] != 2 || len(c.Pending) != 0 {
		t.Fatal(c)
	}
	scan.Source = sources[2]
	save(scan)
	var records []struct {
		Repository string
		Attempts   []struct {
			Outcome string
			Jobs    []monitor.Job
		}
	}
	raw, err := CIHistory(ctx, pool, tenant)
	if err != nil || json.Unmarshal(raw, &records) != nil || len(records) != 2 {
		t.Fatal(err, string(raw))
	}
	for _, r := range records {
		if len(r.Attempts) < 2 || r.Attempts[0].Outcome != "success" || r.Attempts[1].Outcome != "failure" || r.Attempts[1].Jobs[0].FailedSteps[0].Label != "checkout" {
			t.Fatal(r)
		}
	}
	raw, err = CIHistory(ctx, pool, "00000000-0000-4000-8000-000000000099")
	if err != nil || string(raw) != "[]" {
		t.Fatal("tenant leak", err)
	}
	scan.Head = 9
	scan.Attempts[0].Outcome = "invalid"
	if _, err = saveCI(ctx, conn, tenant, scan); err == nil || read(scan.Source).Checkpoint != 2 {
		t.Fatal("partial checkpoint committed")
	}
}

func TestCIBudgetSurvivesRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	b := ciBudget{conn.Conn()}
	for range 40 {
		if retry, e := b.Reserve(ctx); e != nil || !retry.IsZero() {
			t.Fatal(retry, e)
		}
	}
	if retry, e := b.Reserve(ctx); e != nil || retry.Before(time.Now().Add(59*time.Minute)) {
		t.Fatal(retry, e)
	}
	until := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	if err = b.DeferUntil(ctx, until); err != nil {
		t.Fatal(err)
	}
	conn.Release()
	pool.Reset()
	reports, err := SyncCI(ctx, pool, config.TenantID)
	if err != nil || len(reports) != 5 {
		t.Fatal(reports, err)
	}
	for _, r := range reports {
		if r.Gap != "quota_deferred" || r.Complete != nil || r.Retry == nil || !r.Retry.Equal(until) {
			t.Fatal(r)
		}
	}
}

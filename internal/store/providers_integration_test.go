//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

func TestStatusIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	tenant := config.TenantID
	providers := []monitor.Provider{monitor.GitHub, monitor.Docker, monitor.Cloudflare}
	failed := false
	later := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	fetch := func(_ context.Context, p monitor.Provider, _ []string) (monitor.Feed, error) {
		f := incidentFeed()
		f.Incidents[0].Name = string(p)
		if failed {
			if p == monitor.Docker {
				return monitor.Feed{RetryAt: &later}, errors.New("provider unavailable")
			}
			f.Updated = f.Updated.Add(time.Hour)
		}
		return f, nil
	}
	first := pollStatus(ctx, pool, tenant, fetch, providers...)
	for _, r := range first {
		if r.Error != "" || r.Origin != "history" || r.NewUpdates != 1 || r.LastComplete == nil {
			t.Fatal(r)
		}
		data, err := ProviderTimeline(ctx, pool, tenant, r.Provider, "i1")
		var item struct {
			Provider, Title string
			Updates         []json.RawMessage
		}
		if err != nil || json.Unmarshal(data, &item) != nil || item.Provider != string(r.Provider) || item.Title != item.Provider || len(item.Updates) != 1 {
			t.Fatal("cross-provider leak", err)
		}
	}
	failed = true
	second := pollStatus(ctx, pool, tenant, fetch, providers...)
	if second[1].Error != "fetch_failed" || !second[1].RetryAt.Equal(later) || !second[1].LastComplete.Equal(*first[1].LastComplete) {
		t.Fatal(second)
	}
	for _, n := range []int{0, 2} {
		r := second[n]
		if r.Error != "" || r.Origin != "catchup" || r.NewUpdates != 0 || r.NewRevisions != 0 || !r.FeedAt.After(first[n].FeedAt) {
			t.Fatal(r)
		}
	}
	retry := pollStatus(ctx, pool, tenant, func(context.Context, monitor.Provider, []string) (monitor.Feed, error) {
		t.Error("retried before backoff")
		return monitor.Feed{}, nil
	}, monitor.Docker)
	if retry[0].Error != "deferred" || !retry[0].RetryAt.Equal(later) {
		t.Fatal(retry)
	}
	page, err := NewAPIReadRepository(pool).ReadAttempts(ctx, tenant, RunKey{Repository: monitor.Sources()[0].Repository})
	if err != nil || page.StatusState != "fresh" || page.Providers[0].State != "partial" || page.Providers[1].State != "fresh" {
		t.Fatal(page, err)
	}
}

func TestStatusConcurrentPoll(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan []Poll, 1)
	go func() {
		done <- pollStatus(ctx, pool, config.TenantID, func(context.Context, monitor.Provider, []string) (monitor.Feed, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
			return incidentFeed(), nil
		}, monitor.Docker)
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	result := pollStatus(ctx, pool, config.TenantID, func(context.Context, monitor.Provider, []string) (monitor.Feed, error) {
		t.Error("overlapping fetch")
		return monitor.Feed{}, nil
	}, monitor.Docker)
	close(release)
	if first := <-done; first[0].Error != "" || result[0].Error != "deferred" {
		t.Fatal(first, result)
	}
}

func TestProviderInvestigation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := monitorFixture(t, ctx)
	tenant := config.TenantID
	// Jobs retain JSON nanoseconds while PostgreSQL timestamps store microseconds.
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	end := start.Add(time.Second * 40)
	for _, p := range []monitor.Provider{monitor.GitHub, monitor.Docker, monitor.Cloudflare} {
		f := incidentFeed()
		i := &f.Incidents[0]
		i.Started = &start
		i.Resolved = &end
		i.Status = "resolved"
		i.Components = []struct{ ID string }{{monitor.DockerRegistry}}
		if _, err := syncProvider(ctx, pool, tenant, p, f); err != nil {
			t.Fatal(err)
		}
	}
	w := monitor.Sources()[4]
	job := monitor.Job{ID: 9, Label: "docker hub", Outcome: "failure", FailedSteps: []monitor.Step{{Number: 2, Label: "registry tests", Outcome: "failure", Started: &start, Finished: &end}}}
	a := monitor.Attempt{RunID: 1, Number: 1, Outcome: "failure", Started: &start, Updated: end, Complete: true, Jobs: []monitor.Job{job}}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = saveCI(ctx, conn.Conn(), tenant, monitor.Scan{Source: w, Head: 1, Attempts: []monitor.Attempt{a}})
	conn.Release()
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewAPIReadRepository(pool).ReadInvestigation(ctx, tenant, RunKey{w.Repository, 1, 1})
	if err != nil || r.Assessment != "relevant" || len(r.Evidence) != 3 {
		t.Fatal(r, err)
	}
	for _, e := range r.Evidence {
		p := monitor.Provider(e.Incident.Provider)
		want := map[monitor.Provider]string{monitor.Docker: "relevant", monitor.GitHub: "unrelated", monitor.Cloudflare: "context"}
		if e.Incident.Link != p.Link("i1") || e.Assessment != want[p] || e.Seconds != 40 {
			t.Fatal(e)
		}
	}
}

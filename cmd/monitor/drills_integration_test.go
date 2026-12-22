//go:build integration

package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
	"github.com/uttampandit/webhook-delivery-platform/internal/testutil"
)

func TestHostedOrderDrill(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := testutil.NewDatabase(ctx, t)
	must(err)
	pool := db.Pool
	must(store.Apply(ctx, pool, "../../migrations"))
	must(store.Seed(ctx, pool, config.MonitorRegistry()))
	e, err := newEngine(pool)
	must(err)
	defer e.close()
	key := strings.Repeat("a", 32)
	must(e.execute(ctx, key, action{Mode: "outage"}))
	must(e.execute(ctx, key, action{Mode: "outage"}))
	if !errors.Is(e.execute(ctx, key, action{Mode: "healthy"}), store.ErrIdempotencyConflict) {
		t.Fatal("changed body accepted")
	}
	var op string
	must(pool.QueryRow(ctx, `SELECT id FROM deliveries WHERE status='dead' AND lifetime_attempt_count=5`).Scan(&op))
	replay := action{Mode: "replay", Delivery: op, Cycle: 1}
	done := make(chan error, 2)
	for _, id := range []string{"b", "c"} {
		go func() { done <- e.execute(ctx, strings.Repeat(id, 32), replay) }()
	}
	err1, err2 := <-done, <-done
	if (err1 == nil) == (err2 == nil) {
		t.Fatal(err1, err2)
	}
	var accepted string
	must(pool.QueryRow(ctx, `SELECT substring(request_key from 7) FROM replays WHERE actor='hosted-owner'`).Scan(&accepted))
	must(e.execute(ctx, accepted, replay))
	replay.Cycle = 2
	if !errors.Is(e.execute(ctx, accepted, replay), store.ErrIdempotencyConflict) {
		t.Fatal("changed cycle accepted")
	}
	must(e.execute(ctx, strings.Repeat("d", 32), action{Mode: "lost"}))
	var events, effects, sends, audits int
	must(pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM events),(SELECT count(*) FROM demo_effects),(SELECT count(*) FROM attempts),(SELECT count(*) FROM replays)`).Scan(&events, &effects, &sends, &audits))
	if events != 2 || effects != 4 || sends != 10 || audits != 1 {
		t.Fatal(events, effects, sends, audits)
	}
	for range 8 {
		must(e.execute(ctx, randomText()[:32], action{Mode: "healthy"}))
	}
	if !errors.Is(e.execute(ctx, randomText()[:32], action{Mode: "healthy"}), quota) {
		t.Fatal("quota")
	}
}

//go:build integration

package receiver_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/delivery"
	"github.com/uttampandit/webhook-delivery-platform/internal/receiver"
	"github.com/uttampandit/webhook-delivery-platform/internal/signing"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

// Hold the first wave of signed replies after commit until their client deadlines.
// The original shared worker is a control with exactly the same four slots.
func TestSlowReceiverIsolationPostgreSQL(t *testing.T) {
	for _, slow := range []string{"fulfillment", "notification"} {
		t.Run(slow+"/shared", func(t *testing.T) { runSlowReceiver(t, slow, false, 4, 0) })
		t.Run(slow+"/isolated", func(t *testing.T) { runSlowReceiver(t, slow, true, 4, 0) })
	}
}

func TestTwoSlotReceiverIsolationPostgreSQL(t *testing.T) {
	runSlowReceiver(t, "fulfillment", true, 2, 0)
}

func TestConfiguredReceiverLimitsPostgreSQL(t *testing.T) {
	t.Run("fulfillment", func(t *testing.T) { runSlowReceiver(t, "fulfillment", true, 4, 1) })
	t.Run("notification", func(t *testing.T) { runSlowReceiver(t, "notification", true, 4, 2) })
}

func runSlowReceiver(t *testing.T, slow string, isolated bool, slots, slowLimit int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, _, _ := fixture(t, ctx)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	registry, err := config.RegistryForMode(config.RunModeCompose)
	check(err)
	check(store.Seed(ctx, pool, registry))
	auth := signing.Auth{Keys: keys{}}
	const probes = 3
	const scenario = "slow_receiver"
	blocked := make(chan struct{}, slots)
	recovered := make(chan struct{})
	var release sync.Once
	var slowID, healthyID string
	for _, dest := range registry.Destinations() {
		repo := store.NewDemoRepository(pool, dest.Code)
		_, err := repo.CreateScenario(ctx, scenario, "normal", true)
		check(err)
		webhook := receiver.New(repo, auth, publicToken, 3*time.Second).Webhook()
		var handler http.Handler = webhook
		if dest.Code == slow {
			slowID = dest.ID
			handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := httptest.NewRecorder()
				webhook.ServeHTTP(response, r)
				if response.Code != http.StatusNoContent {
					t.Errorf("slow receiver status %d", response.Code)
					w.WriteHeader(response.Code)
					return
				}
				select {
				case <-recovered:
				default:
					select {
					case blocked <- struct{}{}:
					case <-ctx.Done():
						return
					}
					select {
					case <-r.Context().Done():
						release.Do(func() { close(recovered) })
						return
					case <-ctx.Done():
						return
					}
				}
				w.WriteHeader(response.Code)
			})
		} else {
			healthyID = dest.ID
		}
		server := httptest.NewServer(handler)
		defer server.Close()
		_, err = pool.Exec(ctx, `UPDATE destinations SET url=$1,key_ref='public-test-v1' WHERE id=$2`, server.URL+"/webhook", dest.ID)
		check(err)
	}
	defer cancel() // cancel any held handlers before closing the HTTP servers
	events := store.NewEventRepository(pool)
	accept := func(i int, ids string) {
		t.Helper()
		raw := fmt.Sprintf(`{"type":"order.confirmed","payload":{"scenario_id":%q,"order_id":"order-%d","quantity":1},"destination_ids":[%s]}`, scenario, i, ids)
		req, err := store.ValidateEventRequest([]byte(raw))
		check(err)
		_, err = events.AcceptEvent(ctx, config.TenantID, fmt.Sprintf("slow-%d", i), req)
		check(err)
	}
	for i := 0; i < slots; i++ {
		accept(i, fmt.Sprintf("%q", slowID))
	}
	claims, err := store.NewClaimRepository(pool, 30*time.Second, 2*time.Second)
	check(err)
	finalize, err := store.NewFinalizationRepository(pool, 2*time.Second, delivery.Policy{})
	check(err)
	send, err := delivery.NewHTTPSender(auth, 1500*time.Millisecond)
	check(err)
	defer send.Close()
	options := delivery.WorkerOptions{Concurrency: slots, PollInterval: 10 * time.Millisecond, FinalizeTimeout: 2 * time.Second, ShutdownTimeout: 3 * time.Second}
	var worker interface{ Run(context.Context) error }
	saturated := slots
	if isolated {
		if slow == "fulfillment" {
			options.FulfillmentLimit = slowLimit
		} else {
			options.NotificationLimit = slowLimit
		}
		worker, err = delivery.NewIsolatedWorker(claims.ForDestination(config.FulfillmentDestination), claims.ForDestination(config.NotificationDestination), finalize, send, options)
		saturated--
		if slowLimit > 0 {
			saturated = slowLimit
		}
	} else {
		worker, err = delivery.NewWorker(claims, finalize, send, options)
	}
	check(err)
	running, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- worker.Run(running) }()
	defer func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("worker failed to stop")
		}
	}()
	for i := 0; i < saturated; i++ {
		select {
		case <-blocked:
		case <-recovered:
			t.Fatal("receiver recovered before saturation")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	var inFlight, pending, runningAttempts int
	check(pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='in_flight'),
        count(*) FILTER (WHERE status='pending'), (SELECT count(*) FROM attempts WHERE outcome='running')
        FROM deliveries`).Scan(&inFlight, &pending, &runningAttempts))
	if inFlight != saturated || runningAttempts != saturated || pending != slots-saturated {
		t.Fatalf("unexpected leases before fan-out: in_flight=%d pending=%d running_attempts=%d", inFlight, pending, runningAttempts)
	}
	// Every held request already committed. Queue fresh fan-out while the slow
	// requests are still awaiting headers. Never use a sleep to infer saturation.
	for i := 0; i < probes; i++ {
		accept(slots+i, fmt.Sprintf("%q,%q", slowID, healthyID))
	}
	select {
	case <-recovered:
		t.Fatal("missed the saturation window")
	default:
	}
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for {
		var completed int
		check(pool.QueryRow(ctx, `SELECT count(*) FROM deliveries WHERE status='succeeded'`).Scan(&completed))
		if completed == slots+2*probes {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("incomplete recovery: %d succeeded", completed)
		case <-tick.C:
		}
	}
	var before, healthy, slowTimeouts, invalid int
	var worstMS float64
	check(pool.QueryRow(ctx, `
  WITH cutoff AS (
   SELECT min(a.finished_at) AS first_timeout, count(*) AS timeouts
   FROM attempts a JOIN deliveries d ON d.id=a.delivery_id
   WHERE d.destination_id=$1 AND a.outcome='unconfirmed' AND a.error_code='timeout'
  )
  SELECT count(*) FILTER (WHERE d.confirmed_at < cutoff.first_timeout),
   count(*), max(cutoff.timeouts),count(*) FILTER (WHERE d.lifetime_attempt_count<>1),
   max(extract(epoch FROM d.confirmed_at-d.created_at)*1000)::float8
  FROM deliveries d CROSS JOIN cutoff WHERE d.destination_id=$2`, slowID, healthyID).Scan(&before, &healthy, &slowTimeouts, &invalid, &worstMS))
	t.Logf("slots=%d slow=%s isolated=%t healthy_before_first_timeout=%d/%d max_healthy_ack_ms=%.2f slow_timeouts=%d", slots, slow, isolated, before, healthy, worstMS, slowTimeouts)
	want := 0
	if isolated {
		want = probes
	}
	if healthy != probes || before != want || slowTimeouts != saturated || invalid != 0 {
		t.Fatal("unexpected progress or retry budget")
	}
	// Verify the complete history and persisted effects per operation. A retry
	// can reach the receiver twice even when the sender records only one success.
	var mismatches int
	check(pool.QueryRow(ctx, `
  SELECT count(*) FROM deliveries d WHERE
   (SELECT count(*) FROM demo_effects WHERE operation_id=d.id)<>1 OR
   (SELECT count(*) FROM demo_requests WHERE operation_id=d.id)<>d.lifetime_attempt_count OR
   (SELECT count(*) FROM attempts WHERE delivery_id=d.id AND outcome='acknowledged')<>1 OR
   (SELECT count(*) FROM attempts WHERE delivery_id=d.id AND outcome='unconfirmed' AND error_code='timeout')<>d.lifetime_attempt_count-1`).Scan(&mismatches))
	if mismatches != 0 {
		t.Fatalf("attempts or effects did not reconcile for %d operations", mismatches)
	}
}

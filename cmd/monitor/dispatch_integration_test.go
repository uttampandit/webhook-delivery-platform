//go:build integration

package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/uttampandit/webhook-delivery-platform/internal/api"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/delivery"
	"github.com/uttampandit/webhook-delivery-platform/internal/receiver"
	"github.com/uttampandit/webhook-delivery-platform/internal/signing"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
	"github.com/uttampandit/webhook-delivery-platform/internal/testutil"
)

type testKeys struct{}

func (testKeys) SigningKey(ref string) ([]byte, bool) {
	return make([]byte, 32), ref == config.NotificationKeyRef
}

func TestAlertDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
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
	token := strings.Repeat("a", 64)
	settings, err := config.LoadFrom(config.ServiceAPI, func(k string) (string, bool) {
		v, ok := map[string]string{"API_TOKEN": token, "RUN_MODE": "compose", "DATABASE_URL": "postgres://test:test@127.0.0.1:5432/test?sslmode=disable"}[k]
		return v, ok
	})
	must(err)
	must(store.Seed(ctx, pool, settings.Registry()))
	tenant := config.TenantID
	exec := func(q string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, q, args...); must(err) }
	auth := signing.Auth{Keys: testKeys{}}
	notify := receiver.New(store.NewDemoRepository(pool, "notification"), auth, "", time.Second).Webhook()
	var calls atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		notify.ServeHTTP(rec, r)
		if rec.Code != 204 {
			t.Errorf("receipt %d", rec.Code)
		}
		switch n := calls.Add(1); {
		case n == 1:
			time.Sleep(600 * time.Millisecond)
		case n <= 5:
			w.WriteHeader(503)
		default:
			w.WriteHeader(rec.Code)
		}
	}))
	defer destination.Close()
	exec("UPDATE destinations SET url=$1 WHERE code='notification'", destination.URL+"/webhook")
	createFinding(t, ctx, pool)
	var public dashboard
	must(public.refresh(ctx, pool))
	page := public.data.Load()
	if len(page.Workflows) != 5 || len(page.Providers) != 3 || len(page.Findings) != 1 || page.Findings[0].Result != "relevant" {
		t.Fatal(page)
	}
	// No dispatcher state survives between evaluation and the next invocation.
	pending, err := store.PendingAlerts(ctx, pool, tenant)
	must(err)
	if len(pending) != 1 {
		t.Fatal(len(pending))
	}
	apiHandler := api.NewHandler(settings, store.NewAPIReadRepository(pool))
	var lost atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !lost.Swap(true) {
			rec := httptest.NewRecorder()
			apiHandler.ServeHTTP(rec, r)
			if rec.Code != 202 {
				t.Errorf("accept %d", rec.Code)
			}
			panic(http.ErrAbortHandler)
		}
		apiHandler.ServeHTTP(w, r)
	}))
	defer server.Close()
	t.Setenv("API_HOST_PORT", strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
	t.Setenv("API_TOKEN", token)
	if dispatch(ctx, pending) == nil {
		t.Fatal("expected lost response")
	}
	must(dispatch(ctx, pending))
	bad := pending[0]
	bad.Body = append(bytes.Clone(bad.Body), ' ')
	if dispatch(ctx, []store.PendingAlert{bad}) == nil {
		t.Fatal("conflict")
	}
	bad.Key = "forged"
	if dispatch(ctx, []store.PendingAlert{bad}) == nil {
		t.Fatal("forgery")
	}
	var op string
	var wire []byte
	must(pool.QueryRow(ctx, "SELECT d.id::text,e.wire_body FROM deliveries d JOIN events e ON e.id=d.event_id").Scan(&op, &wire))
	check := func(raw []byte, signed bool, want int) {
		req := httptest.NewRequest("POST", "/webhook", bytes.NewReader(raw))
		if signed {
			req.Header, err = auth.Sign(op, config.NotificationKeyRef, raw)
			must(err)
		}
		rec := httptest.NewRecorder()
		notify.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatal(rec.Code, want)
		}
	}
	check(wire, false, 401)
	check(append(bytes.Clone(wire), ' '), true, 409)
	exec("UPDATE ci_attempts SET outcome='success'")
	check(wire, true, 409)
	exec("UPDATE ci_attempts SET outcome='failure'")
	claims, err := store.NewClaimRepository(pool, 5*time.Second, time.Second)
	must(err)
	fin, err := store.NewFinalizationRepository(pool, time.Second, delivery.Policy{})
	must(err)
	sender, err := delivery.NewHTTPSender(auth, 400*time.Millisecond)
	must(err)
	defer sender.Close()
	worker, err := delivery.NewWorker(claims.ForDestination(config.NotificationDestination), fin, sender, delivery.WorkerOptions{Concurrency: 1, PollInterval: 10 * time.Millisecond, FinalizeTimeout: time.Second, ShutdownTimeout: time.Second})
	must(err)
	work, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- worker.Run(work) }()
	wait := func(want string) {
		for ctx.Err() == nil {
			exec("UPDATE deliveries SET next_attempt_at=now() WHERE status='pending'")
			var status string
			must(pool.QueryRow(ctx, "SELECT status FROM deliveries WHERE id=$1", op).Scan(&status))
			if status == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("timeout", want)
	}
	wait("dead")
	_, err = store.NewReplayRepository(pool).Replay(ctx, tenant, op, "test", "local-operator", 1)
	must(err)
	wait("succeeded")
	stop()
	must(<-done)
	var n int
	must(pool.QueryRow(ctx, "SELECT count(*) FROM monitor_inbox WHERE operation_id=$1", op).Scan(&n))
	if n != 1 || calls.Load() != 6 {
		t.Fatal(n, calls.Load())
	}
}

func createFinding(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	tenant := config.TenantID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, q, args...); must(err) }
	exec(`INSERT INTO monitor_sources(tenant_id,provider,last_complete_at) VALUES($1,'github',now())`, tenant)
	exec(`INSERT INTO ci_sources VALUES($1,1441693348,457711519,'main','uttampandit/webhook-delivery-platform','verify.yml',now(),now(),1,NULL)`, tenant)
	exec(`INSERT INTO monitor_incidents VALUES($1,'github','case1','Test','investigating','investigating',ARRAY['8l4ygp009s5s'],now()-interval '2 minutes',now()-interval '2 minutes',NULL,now(),now(),'catchup')`, tenant)
	exec(`INSERT INTO ci_attempts(tenant_id,repository_id,workflow_id,branch,run_id,attempt,outcome,updated_at,started_at,observed_at,complete,link,jobs,alert_candidate)
 SELECT $1,1441693348,457711519,'main',1,1,'failure',now()-interval '10 seconds',now()-interval '1 minute',now(),true,'',
 jsonb_build_array(jsonb_build_object('ID',1,'Outcome','failure','failed_steps',jsonb_build_array(jsonb_build_object('Number',1,'Outcome','failure','Label','checkout','started_at',now()-interval '1 minute','completed_at',now()-interval '10 seconds')))),true`, tenant)
	for range 2 {
		r, e := store.NewEventRepository(pool).Investigate(ctx, tenant, store.RunKey{Repository: "uttampandit/webhook-delivery-platform", RunID: 1, Attempt: 1}, true)
		must(e)
		if r.Assessment != "relevant" {
			t.Fatal(r)
		}
	}
}

func TestHostedDelivery(t *testing.T) {
	ctx := t.Context()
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
	createFinding(t, ctx, pool)
	first, err := newEngine(pool)
	must(err)
	defer first.close()
	// Lose the sender's completion after the inbox commits.
	pending, err := store.PendingAlerts(ctx, pool, config.TenantID)
	must(err)
	if len(pending) != 1 {
		t.Fatal(len(pending))
	}
	req, err := store.ValidateEventRequest(pending[0].Body)
	must(err)
	_, err = store.NewEventRepository(pool).AcceptEvent(ctx, config.TenantID, pending[0].Key, req)
	must(err)
	l := first.lanes[1]
	claims, err := l.claim.ClaimDue(ctx, 1)
	must(err)
	if len(claims) != 1 {
		t.Fatal(claims)
	}
	if first.lanes[0].send(ctx, claims[0]).Outcome != delivery.LocalFailure {
		t.Fatal("wrong route")
	}
	if l.send(ctx, claims[0]).Outcome != delivery.Acknowledged {
		t.Fatal("missing ack")
	}
	first.close()
	_, err = pool.Exec(ctx, "UPDATE deliveries SET lease_until=now()-interval '1 second'")
	must(err)
	next, err := newEngine(pool)
	must(err)
	defer next.close()
	must(next.round(ctx))
	_, err = pool.Exec(ctx, "UPDATE deliveries SET next_attempt_at=now() WHERE status='pending'")
	must(err)
	must(next.round(ctx))
	must(next.round(ctx))
	var count int
	must(pool.QueryRow(ctx, `SELECT count(*) FROM monitor_alerts WHERE received_at IS NOT NULL AND lifetime_attempt_count=2 AND status='succeeded' AND operation_id=$1`, claims[0].DeliveryID).Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
}

func TestHostedOwnerRead(t *testing.T) {
	ctx := t.Context()
	db, err := testutil.NewDatabase(ctx, t)
	if err != nil {
		t.Fatal(err)
	}
	pool := db.Pool
	if err = store.Apply(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	if err = store.Seed(ctx, pool, config.MonitorRegistry()); err != nil {
		t.Fatal(err)
	}
	o, key := testOwner(t, &engine{pool: pool})
	login := ownerRequest(o, "POST", "/session", o.origin, "key="+key, nil, "")
	cookie := login.Result().Cookies()[0]
	for _, path := range []string{"/v1/destinations", "/v1/destinations/activity", "/v1/events", "/inbox", "/v1/destinations/activity/explanation"} {
		method := "GET"
		if strings.HasSuffix(path, "explanation") {
			method = "POST"
		}
		w := ownerRequest(o, method, path, o.origin, "", cookie, o.csrf)
		if w.Code != 200 || strings.Contains(w.Body.String(), o.token) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(path, w.Code)
		}
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

var actionKey = regexp.MustCompile("^[a-f0-9]{32}$")
var operationID = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
var quota = errors.New("daily limit")

type action struct {
	Mode     string `json:"mode"`
	Delivery string `json:"delivery"`
	Cycle    int    `json:"cycle"`
}

const drillRows = `SELECT coalesce(jsonb_agg(r),'[]'::jsonb) FROM (
 SELECT e.id AS event,d.id AS operation,t.code,d.status,d.cycle_no AS cycle,d.lifetime_attempt_count AS attempts,
 (SELECT count(*) FROM demo_effects b WHERE b.operation_id=d.id) AS effects,e.created_at
 FROM events e JOIN deliveries d ON d.event_id=e.id AND d.tenant_id=e.tenant_id
 JOIN destinations t ON t.id=d.destination_id AND t.tenant_id=d.tenant_id
 WHERE e.tenant_id=$1 AND e.idempotency_key LIKE 'drill:%'
 ORDER BY e.created_at DESC,t.code LIMIT 20) r`

func (o *owner) drills(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	if r.Method == "GET" {
		var data []byte
		if err := o.engine.pool.QueryRow(ctx, drillRows, config.TenantID).Scan(&data); err != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
		return
	}
	if o.disabled {
		w.WriteHeader(403)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	decoder.DisallowUnknownFields()
	var a action
	if r.Header.Get("Content-Type") != "application/json" || !actionKey.MatchString(key) || len(r.Header.Values("Idempotency-Key")) != 1 || decoder.Decode(&a) != nil || decoder.Decode(new(any)) != io.EOF {
		w.WriteHeader(400)
		return
	}
	err := o.engine.execute(ctx, key, a)
	switch {
	case err == nil:
		w.WriteHeader(204)
	case errors.Is(err, quota):
		w.WriteHeader(429)
	case errors.Is(err, store.ErrInvalidInput):
		w.WriteHeader(400)
	case errors.Is(err, store.ErrIdempotencyConflict), errors.Is(err, store.ErrInvalidState), errors.Is(err, store.ErrDemoConflict):
		w.WriteHeader(409)
	default:
		w.WriteHeader(503)
	}
}

// A dedicated advisory lock serializes the owner's quota check and scheduling
// across overlapping deploys. Never hold a transaction during worker I/O.
func (e *engine) execute(ctx context.Context, key string, a action) error {
	if !actionKey.MatchString(key) {
		return store.ErrInvalidInput
	}
	conn, err := pgx.ConnectConfig(ctx, e.pool.Config().ConnConfig)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	var ok bool
	if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(610017)").Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return store.ErrInvalidState
	}
	if err = e.schedule(ctx, conn, key, a); err != nil {
		return err
	}
	for range 12 {
		if err = e.drain(ctx); err != nil {
			return err
		}
		var delay *float64
		if err = conn.QueryRow(ctx, `SELECT extract(epoch FROM min(d.next_attempt_at)-now())::float8
 FROM deliveries d JOIN events e ON e.id=d.event_id AND e.tenant_id=d.tenant_id
 WHERE d.tenant_id=$1 AND e.idempotency_key LIKE 'drill:%' AND d.status='pending'`, config.TenantID).Scan(&delay); err != nil {
			return err
		}
		if delay == nil {
			return nil
		}
		if *delay > 10 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(max(*delay, 0.1)*float64(time.Second)) + 20*time.Millisecond):
		}
	}
	return nil
}

func (e *engine) schedule(ctx context.Context, c *pgx.Conn, key string, a action) error {
	const tenant = config.TenantID
	var active, seen, played bool
	var count, replays int
	if err := c.QueryRow(ctx, `SELECT
 EXISTS(SELECT FROM deliveries d JOIN events e ON e.id=d.event_id AND e.tenant_id=d.tenant_id WHERE d.tenant_id=$1 AND e.idempotency_key LIKE 'drill:%' AND d.status IN ('pending','in_flight')),
 EXISTS(SELECT FROM events WHERE tenant_id=$1 AND idempotency_key=$2),
 EXISTS(SELECT FROM replays WHERE tenant_id=$1 AND request_key=$2),
 (SELECT count(*) FROM events WHERE tenant_id=$1 AND created_at>=date_trunc('day',now()) AND idempotency_key LIKE 'drill:%'),
 (SELECT count(*) FROM replays WHERE tenant_id=$1 AND created_at>=date_trunc('day',now()) AND request_key LIKE 'drill:%')`, tenant, "drill:"+key).Scan(&active, &seen, &played, &count, &replays); err != nil {
		return err
	}
	if active && !seen && !played {
		return store.ErrInvalidState
	}
	if a.Mode == "replay" {
		if !operationID.MatchString(a.Delivery) || a.Cycle < 1 {
			return store.ErrInvalidInput
		}
		if seen {
			return store.ErrIdempotencyConflict
		}
		if !played && replays >= 10 {
			return quota
		}
		var scenario, code, status string
		var cycle int
		err := c.QueryRow(ctx, `SELECT convert_from(e.request_body,'UTF8')::jsonb->'payload'->>'scenario_id',t.code,d.status,d.cycle_no
 FROM deliveries d JOIN events e ON e.id=d.event_id AND e.tenant_id=d.tenant_id
 JOIN destinations t ON t.id=d.destination_id AND t.tenant_id=d.tenant_id
 WHERE d.tenant_id=$1 AND d.id=$2 AND e.idempotency_key LIKE 'drill:%'`, tenant, a.Delivery).Scan(&scenario, &code, &status, &cycle)
		if errors.Is(err, pgx.ErrNoRows) {
			return store.ErrInvalidInput
		}
		if err != nil {
			return err
		}
		if !played {
			if status != "dead" || cycle != a.Cycle {
				return store.ErrInvalidState
			}
			if err = store.NewDemoRepository(e.pool, code).RecoverScenario(ctx, scenario); err != nil {
				return err
			}
		}
		_, err = store.NewReplayRepository(e.pool).Replay(ctx, tenant, a.Delivery, "drill:"+key, "hosted-owner", a.Cycle)
		return err
	}
	mode := map[string]string{"healthy": "normal", "lost": "commit_drop_once", "outage": "http_503"}[a.Mode]
	if mode == "" || a.Delivery != "" || a.Cycle != 0 {
		return store.ErrInvalidInput
	}
	if played {
		return store.ErrIdempotencyConflict
	}
	if !seen && count >= 10 {
		return quota
	}
	scenario := "hosted-" + key
	if !seen {
		for _, d := range config.MonitorRegistry().Destinations() {
			fault := "normal"
			if d.Code == "notification" {
				fault = mode
			}
			if _, err := store.NewDemoRepository(e.pool, d.Code).CreateScenario(ctx, scenario, fault, true); err != nil {
				return err
			}
		}
	}
	raw, err := json.Marshal(map[string]any{"type": "order.confirmed", "payload": map[string]any{"scenario_id": scenario, "order_id": "order-" + a.Mode, "quantity": 1}, "destination_ids": []string{config.FulfillmentDestination, config.NotificationDestination}})
	if err != nil {
		return err
	}
	req, err := store.ValidateEventRequest(raw)
	if err != nil {
		return err
	}
	_, err = store.NewEventRepository(e.pool).AcceptEvent(ctx, tenant, "drill:"+key, req)
	return err
}

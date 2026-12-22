package main

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/delivery"
	"github.com/uttampandit/webhook-delivery-platform/internal/receiver"
	"github.com/uttampandit/webhook-delivery-platform/internal/signing"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

type privateKey struct {
	ref   string
	bytes []byte
}

func (k privateKey) SigningKey(ref string) ([]byte, bool) {
	if ref != k.ref {
		return nil, false
	}
	return k.bytes, true
}

type lane struct {
	dest   config.Destination
	target string
	server *http.Server
	sender *delivery.HTTPSender
	claim  delivery.Claimer
}
type engine struct {
	pool     *pgxpool.Pool
	lanes    []*lane
	final    *store.FinalizationRepository
	recovery *store.RecoveryRepository
}

func newEngine(pool *pgxpool.Pool) (*engine, error) {
	const timeout = 4 * time.Second
	claims, err := store.NewClaimRepository(pool, 30*time.Second, timeout)
	if err != nil {
		return nil, err
	}
	final, err := store.NewFinalizationRepository(pool, timeout, delivery.Policy{})
	if err != nil {
		return nil, err
	}
	recovery, err := store.NewRecoveryRepository(pool, timeout, delivery.Policy{})
	if err != nil {
		return nil, err
	}
	e := &engine{pool: pool, final: final, recovery: recovery}
	for _, dest := range config.MonitorRegistry().Destinations() {
		key := make([]byte, 32)
		rand.Read(key)
		auth := signing.Auth{Keys: privateKey{dest.KeyRef, key}}
		sender, err := delivery.NewHTTPSender(auth, 5*time.Second)
		if err != nil {
			e.close()
			return nil, err
		}
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			sender.Close()
			e.close()
			return nil, err
		}
		h := receiver.New(store.NewDemoRepository(pool, dest.Code), auth, "", timeout).Webhook()
		srv := &http.Server{Handler: h, ReadTimeout: 6 * time.Second, WriteTimeout: 6 * time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 8192}
		e.lanes = append(e.lanes, &lane{dest, "http://" + listener.Addr().String() + "/webhook", srv, sender, claims.ForDestination(dest.ID)})
		go srv.Serve(listener)
	}
	return e, nil
}
func (e *engine) close() {
	for _, l := range e.lanes {
		l.server.Close()
		l.sender.Close()
	}
}

// Destination IDs are globally unique and constrained to their tenant by FK.
// Never dial a URL from the database. Each server accepts only its own key.
func (l *lane) send(ctx context.Context, c delivery.ClaimedDelivery) delivery.SendResult {
	if c.URLSnapshot != l.dest.URL || c.KeyRefSnapshot != l.dest.KeyRef {
		return delivery.SendResult{Outcome: delivery.LocalFailure, ErrorCode: "invalid_destination_configuration"}
	}
	c.URLSnapshot = l.target
	return l.sender.Send(ctx, c)
}

func (e *engine) round(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	const tenant = config.TenantID
	pending, err := store.PendingAlerts(ctx, e.pool, tenant)
	if err != nil {
		return err
	}
	repo := store.NewEventRepository(e.pool)
	for _, a := range pending {
		req, err := store.ValidateEventRequest(a.Body)
		if err != nil {
			return err
		}
		if _, err = repo.AcceptEvent(ctx, tenant, a.Key, req); err != nil && !errors.Is(err, store.ErrIdempotencyConflict) {
			return err
		}
	}
	return e.drain(ctx)
}

func (e *engine) drain(ctx context.Context) error {
	if err := e.recovery.RecoverTenant(ctx, config.TenantID); err != nil {
		return err
	}
	results := make(chan error, len(e.lanes))
	for _, l := range e.lanes {
		go func() { results <- e.runLane(ctx, l) }()
	}
	var err error
	for range e.lanes {
		err = errors.Join(err, <-results)
	}
	return err
}

func (e *engine) runLane(ctx context.Context, l *lane) error {
	for range 10 {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 10*time.Second {
			return ctx.Err()
		}
		rows, err := l.claim.ClaimDue(ctx, 1)
		if err != nil || len(rows) == 0 {
			return err
		}
		result := l.send(ctx, rows[0])
		if _, err = e.final.Finalize(ctx, rows[0], result); err != nil {
			return err
		}
	}
	return nil
}

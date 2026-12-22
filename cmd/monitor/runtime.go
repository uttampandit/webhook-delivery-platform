package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

func runtimeCommand(s string) bool {
	switch s {
	case "start", "stop", "status", "collect", "serve":
		return true
	}
	return false
}

type trigger struct {
	url     string
	keys    [2]string
	now     func() time.Time
	collect func(context.Context, time.Time) error
}
type claims struct {
	jwt.RegisteredClaims
	Body string `json:"body"`
}

func (t trigger) valid(raw string, body []byte) bool {
	digest := sha256.Sum256(body)
	for _, key := range t.keys {
		if key == "" {
			continue
		}
		var c claims
		_, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return []byte(key), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("Upstash"), jwt.WithSubject(t.url), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(t.now))
		if err == nil && c.NotBefore != nil && c.IssuedAt != nil && strings.TrimRight(c.Body, "=") == base64.RawURLEncoding.EncodeToString(digest[:]) {
			return true
		}
	}
	return false
}
func (t trigger) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128))
	signatures := r.Header.Values("Upstash-Signature")
	if err != nil || r.URL.RawQuery != "" || len(signatures) != 1 || !t.valid(signatures[0], body) {
		w.WriteHeader(401)
		return
	}
	if err = t.collect(r.Context(), store.Slot(t.now())); err != nil {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(204)
}

func runtimeMain(ctx context.Context, cmd string) int {
	dsn := os.Getenv("DATABASE_URL")
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || dsn == "" {
		return 2
	}
	cfg.MaxConns = 5
	cfg.ConnConfig.ConnectTimeout = 8 * time.Second
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "10000"
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return 1
	}
	defer pool.Close()
	if cmd == "serve" {
		err = serve(ctx, pool)
	} else {
		err = local(ctx, pool, cmd)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "Monitor unavailable. Check configuration, migrations and source status.")
		return 1
	}
	return 0
}
func local(ctx context.Context, pool *pgxpool.Pool, cmd string) error {
	const tenant = config.TenantID
	switch cmd {
	case "status":
		data, err := store.MonitorStatus(ctx, pool, tenant)
		if err == nil {
			fmt.Println(string(data))
		}
		return err
	case "collect":
		return store.Collect(ctx, pool, tenant, store.Slot(time.Now()), "")
	}
	_, err := pool.Exec(ctx, `INSERT INTO monitor_local VALUES($1,$2) ON CONFLICT(tenant_id) DO UPDATE SET enabled=excluded.enabled`, tenant, cmd == "start")
	if err != nil || cmd == "stop" {
		return err
	}
	var last time.Time
	for {
		var enabled bool
		if err := pool.QueryRow(ctx, "SELECT enabled FROM monitor_local WHERE tenant_id=$1", tenant).Scan(&enabled); err != nil || !enabled {
			return err
		}
		slot := store.Slot(time.Now())
		if slot.After(last) {
			if err := store.Collect(ctx, pool, tenant, slot, ""); err != nil {
				return err
			}
			last = slot
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second*5 + rand.N(5*time.Second)):
		}
	}
}

func serve(ctx context.Context, pool *pgxpool.Pool) error {
	host := os.Getenv("RENDER_EXTERNAL_HOSTNAME")
	token := os.Getenv("MONITOR_GITHUB_PUBLIC_TOKEN")
	if token != "" && !strings.HasPrefix(token, "github_pat_") {
		return errors.New("expected fine-grained token")
	}
	keys := [2]string{os.Getenv("QSTASH_CURRENT_SIGNING_KEY"), os.Getenv("QSTASH_NEXT_SIGNING_KEY")}
	cfg := pool.Config().ConnConfig
	if host == "" || keys[0] == "" || keys[1] == "" || cfg.TLSConfig == nil || strings.Contains(cfg.Host, "-pooler") {
		return errors.New("configuration")
	}
	if err := store.Apply(ctx, pool, "migrations"); err != nil {
		return err
	}
	if err := store.Seed(ctx, pool, config.MonitorRegistry()); err != nil {
		return err
	}
	engine, err := newEngine(pool)
	if err != nil {
		return err
	}
	defer engine.close()
	var dashboard dashboard
	raw, err := os.ReadFile("/hosted/drill.v1.json")
	if err != nil {
		return err
	}
	dashboard.rules, err = drillRules(raw)
	if err != nil {
		return err
	}
	if err := dashboard.refresh(ctx, pool); err != nil {
		return err
	}
	mux := http.NewServeMux()
	dashboard.routes(mux)
	owner := newOwner(host, os.Getenv("MONITOR_OWNER_SHA256"), engine)
	mux.Handle("/operator", owner)
	mux.Handle("/operator/", owner)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	gate := make(chan struct{}, 1)
	mux.Handle("POST /collect", trigger{"https://" + host + "/collect", keys, time.Now, func(c context.Context, slot time.Time) error {
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		default:
			return store.ErrRoundBusy
		}
		c, cancel := context.WithTimeout(c, 212*time.Second)
		defer cancel()
		if err := store.Collect(c, pool, config.TenantID, slot, token); err != nil {
			return err
		}
		refreshErr := dashboard.refresh(c, pool)
		return errors.Join(refreshErr, engine.round(c))
	}})
	srv := http.Server{Addr: ":" + os.Getenv("PORT"), Handler: mux, ReadTimeout: 10 * time.Second, WriteTimeout: 225 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16384}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return srv.Close()
	}
}

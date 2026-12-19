// Command monitor checks public data or imports GitHub Status on demand.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

func main() { os.Exit(run()) }

func run() int {
	args := os.Args[1:]
	var key store.RunKey
	if len(args) == 4 && args[0] == "explain" {
		key.Repository = args[1]
		var idErr, attemptErr error
		key.RunID, idErr = strconv.ParseInt(args[2], 10, 64)
		key.Attempt, attemptErr = strconv.Atoi(args[3])
		if _, err := key.Source(); err != nil || idErr != nil || attemptErr != nil || key.RunID <= 0 || key.Attempt <= 0 || key.Attempt > 2147483647 {
			fmt.Fprintln(os.Stderr, "Expected a configured repository, positive run ID and attempt number.")
			return 2
		}
	} else if !(len(args) == 1 && (args[0] == "check" || args[0] == "sync" || args[0] == "ci-sync" || args[0] == "ci-history") || len(args) == 2 && args[0] == "timeline" && monitor.ValidID(args[1])) {
		fmt.Fprintln(os.Stderr, "Usage: monitor check | sync | timeline INCIDENT_ID | ci-sync | ci-history | explain OWNER/REPO RUN_ID ATTEMPT")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if args[0] == "check" {
		checks := monitor.Check(ctx)
		if err := enc.Encode(checks); err != nil {
			return 1
		}
		for _, check := range checks {
			if check.Error != "" {
				return 1
			}
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	url := os.Getenv("DATABASE_URL")
	cfg, err := pgxpool.ParseConfig(url)
	if url == "" || err != nil {
		fmt.Fprintln(os.Stderr, "A valid DATABASE_URL is required.")
		return 2
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "3000"
	cfg.ConnConfig.ConnectTimeout = 3 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return databaseError(err)
	}
	defer pool.Close()
	if args[0] == "explain" {
		report, err := store.NewEventRepository(pool).Investigate(ctx, config.TenantID, key, true)
		if err != nil {
			return databaseError(err)
		}
		if enc.Encode(report) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "ci-sync" {
		reports, err := store.SyncCI(ctx, pool, config.TenantID)
		if err != nil {
			return databaseError(err)
		}
		if enc.Encode(reports) != nil {
			return 1
		}
		for _, report := range reports {
			if report.Gap != "" {
				return 1
			}
		}
		return 0
	}
	if args[0] == "ci-history" {
		data, err := store.CIHistory(ctx, pool, config.TenantID)
		if err != nil {
			return databaseError(err)
		}
		if enc.Encode(data) != nil {
			return 1
		}
		return 0
	}
	if args[0] == "timeline" {
		data, err := store.GitHubTimeline(ctx, pool, config.TenantID, args[1])
		if err != nil {
			return databaseError(err)
		}
		if enc.Encode(data) != nil {
			return 1
		}
		return 0
	}
	open, err := store.OpenGitHubIncidents(ctx, pool, config.TenantID)
	if err != nil {
		return databaseError(err)
	}
	feed, err := monitor.FetchHistory(ctx, open)
	if err != nil {
		fmt.Fprintln(os.Stderr, "GitHub Status fetch failed. No checkpoint advanced.")
		return 1
	}
	report, err := store.SyncGitHub(ctx, pool, config.TenantID, feed)
	if err != nil {
		return databaseError(err)
	}
	if enc.Encode(report) != nil || report.Gap != "" {
		return 1
	}
	return 0
}

func databaseError(err error) int {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fmt.Fprintln(os.Stderr, "Requested record not found.")
	case errors.Is(err, store.ErrOlderFeed):
		fmt.Fprintln(os.Stderr, "Older GitHub Status snapshot ignored.")
	default:
		fmt.Fprintln(os.Stderr, "Monitor storage unavailable. Check DATABASE_URL, migrations and tenant seed.")
	}
	return 1
}

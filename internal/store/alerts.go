package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

const AlertType = "monitor.finding"

func queueAlert(ctx context.Context, tx pgx.Tx, tenant string, w monitor.Source, r monitor.Report, revision int) error {
	if w.Repository != "uttampandit/webhook-delivery-platform" || r.Assessment != "relevant" || r.LatestAttempt != r.Attempt {
		return nil
	}
	key := fmt.Sprintf("monitor:%d:%d:%d", w.RepoID, r.RunID, r.Attempt)
	body, err := json.Marshal(map[string]any{"type": AlertType, "destination_ids": []string{config.NotificationDestination}, "payload": map[string]any{"repository": w.Repository, "run_id": r.RunID, "attempt": r.Attempt, "revision": revision, "link": r.Link, "assessment": r.Assessment}})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO monitor_intents(tenant_id,repository_id,workflow_id,branch,run_id,attempt,revision,request_key,body)
 SELECT tenant_id,repository_id,workflow_id,branch,run_id,attempt,$7,$8,$9 FROM ci_attempts
 WHERE tenant_id=$1 AND repository_id=$2 AND workflow_id=$3 AND branch=$4 AND run_id=$5 AND attempt=$6
 AND alert_candidate AND updated_at BETWEEN now()-interval '45 minutes' AND now()
 ON CONFLICT DO NOTHING`, tenant, w.RepoID, w.WorkflowID, w.Branch, r.RunID, r.Attempt, revision, key, body)
	return err
}

func authorizeAlert(ctx context.Context, tx pgx.Tx, tenant, key string, body []byte) error {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM monitor_alerts WHERE tenant_id=$1 AND request_key=$2 AND body=$3 AND eligible)`, tenant, key, body).Scan(&ok)
	if err != nil {
		return ErrStoreUnavailable
	}
	if !ok {
		return ErrIdempotencyConflict
	}
	return nil
}

// A receipt is itself the effect. Duplicate sends after recovery can still
// acknowledge an existing receipt, but cannot create a new one.
func (d *DemoRepository) ReceiveAlert(ctx context.Context, operation string, wire []byte) error {
	if d.code != "notification" {
		return ErrDemoUnsupported
	}
	var id string
	err := d.pool.QueryRow(ctx, `INSERT INTO monitor_inbox AS b(tenant_id,operation_id)
 SELECT a.tenant_id,a.operation_id FROM monitor_alerts a JOIN events e ON e.tenant_id=a.tenant_id AND e.id=a.event_id
 WHERE a.tenant_id=$1 AND a.operation_id=$2 AND e.wire_body=$3 AND (a.eligible OR a.received_at IS NOT NULL)
 ON CONFLICT(tenant_id,operation_id) DO UPDATE SET received_at=b.received_at RETURNING operation_id::text`, config.TenantID, operation, wire).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDemoConflict
	}
	return err
}

type PendingAlert struct {
	Key  string
	Body []byte
}

func PendingAlerts(ctx context.Context, pool *pgxpool.Pool, tenant string) ([]PendingAlert, error) {
	rows, err := pool.Query(ctx, `SELECT request_key,body FROM monitor_alerts WHERE tenant_id=$1 AND eligible AND event_id IS NULL ORDER BY created_at LIMIT 10`, tenant)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PendingAlert])
}

func Inbox(ctx context.Context, pool *pgxpool.Pool, tenant string) (json.RawMessage, error) {
	var data json.RawMessage
	err := pool.QueryRow(ctx, `SELECT coalesce(jsonb_agg(t),'[]') FROM (SELECT run_id,attempt,revision,created_at,eligible,event_id,operation_id,status,lifetime_attempt_count,received_at
 FROM monitor_alerts WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT 50) t`, tenant).Scan(&data)
	return data, err
}

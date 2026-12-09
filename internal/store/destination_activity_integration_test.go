//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/testutil"
)

func TestDestinationActivityPostgreSQL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := testutil.NewDatabase(ctx, t)
	if err != nil {
		t.Fatal(err)
	}
	applyEventSchema(t, ctx, db.Pool)
	registry, err := config.RegistryForMode(config.RunModeCompose)
	if err != nil {
		t.Fatal(err)
	}
	if err = Seed(ctx, db.Pool, registry); err != nil {
		t.Fatal(err)
	}
	repo := NewAPIReadRepository(db.Pool)
	tenantID := registry.Tenant().ID
	empty, err := repo.ReadDestinationActivity(ctx, tenantID)
	if err != nil || len(empty.Items) != 2 || empty.SampledAt.IsZero() {
		t.Fatalf("initial snapshot=%+v err=%v", empty, err)
	}
	for _, row := range empty.Items {
		if row.Backlog != 0 || row.OldestBacklogMs != nil || row.Exhausted != 0 ||
			row.Acknowledged != 0 || row.AckLatencyP95Ms != nil || row.LastAcknowledgedAt != nil {
			t.Fatalf("initial destination=%+v", row)
		}
	}
	request, err := ValidateEventRequest(eventRequestBody(registry.Destinations()[0].ID, registry.Destinations()[1].ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"old", "new", "waiting"} {
		accepted, acceptErr := repo.AcceptEvent(ctx, tenantID, "activity-"+key, request)
		if acceptErr != nil {
			t.Fatal(acceptErr)
		}
		// Control the report's input timestamps and terminal states explicitly.
		// Actual delivery behavior is covered by the outage drill.
		_, err = db.Pool.Exec(ctx, `
			UPDATE deliveries d SET
				created_at = statement_timestamp() - CASE WHEN $2 = 'old' THEN interval '8 minutes' ELSE interval '2 minutes' END,
				next_attempt_at = statement_timestamp() + interval '1 minute',
				status = CASE WHEN target.code = 'notification' THEN 'succeeded'
					WHEN $2 = 'old' OR $2 = 'new' THEN 'dead' ELSE 'pending' END,
				terminal_reason = CASE WHEN target.code = 'fulfillment' AND $2 = 'old' THEN 'permanent_http'
					WHEN target.code = 'fulfillment' AND $2 = 'new' THEN 'attempts_exhausted' END,
				confirmed_at = CASE WHEN target.code = 'notification' THEN statement_timestamp() -
					CASE WHEN $2 = 'old' THEN interval '7 minutes' WHEN $2 = 'new' THEN interval '30 seconds' ELSE interval '50 seconds' END
					END
			FROM destinations target WHERE target.id = d.destination_id AND d.event_id = $1`, accepted.EventID, key)
		if err != nil {
			t.Fatal(err)
		}
	}
	current, err := repo.ReadDestinationActivity(ctx, tenantID)
	if err != nil || len(current.Items) != 2 {
		t.Fatalf("current snapshot=%+v err=%v", current, err)
	}
	fulfillment, notification := current.Items[0], current.Items[1]
	if fulfillment.Code != "fulfillment" || fulfillment.Backlog != 1 || fulfillment.Exhausted != 1 ||
		fulfillment.OldestBacklogMs == nil || *fulfillment.OldestBacklogMs < 120_000 || fulfillment.AckLatencyP95Ms != nil {
		t.Fatalf("fulfillment activity=%+v", fulfillment)
	}
	if notification.Code != "notification" || notification.Backlog != 0 || notification.OldestBacklogMs != nil ||
		notification.Exhausted != 0 || notification.Acknowledged != 2 || notification.AckLatencyP95Ms == nil ||
		*notification.AckLatencyP95Ms != 90_000 || notification.LastAcknowledgedAt == nil {
		t.Fatalf("notification activity=%+v", notification)
	}
	if age := current.SampledAt.Sub(*notification.LastAcknowledgedAt); age < 30*time.Second || age > 45*time.Second {
		t.Fatalf("latest acknowledgment age=%s", age)
	}
	other, err := repo.ReadDestinationActivity(ctx, "00000000-0000-4000-8000-000000000099")
	if err != nil || len(other.Items) != 0 || other.SampledAt.IsZero() {
		t.Fatalf("other tenant snapshot=%+v err=%v", other, err)
	}
}

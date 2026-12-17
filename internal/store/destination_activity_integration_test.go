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
	empty, err := repo.ReadDestinationActivity(ctx, tenantID, 300)
	if err != nil || len(empty.Items) != 2 || empty.SampledAt.IsZero() {
		t.Fatalf("initial snapshot=%+v err=%v", empty, err)
	}
	for _, row := range empty.Items {
		if row.History != [12]ActivityInterval{} || row.Backlog != 0 || row.OldestBacklogMs != nil || row.Exhausted != 0 ||
			row.Acknowledged != 0 || row.AckLatencyP95Ms != nil || row.LastAcknowledgedAt != nil {
			t.Fatalf("initial destination=%+v", row)
		}
	}
	request, err := ValidateEventRequest(eventRequestBody(registry.Destinations()[0].ID, registry.Destinations()[1].ID))
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]string)
	for _, key := range []string{"old", "new", "waiting"} {
		accepted, acceptErr := repo.AcceptEvent(ctx, tenantID, "activity-"+key, request)
		if acceptErr != nil {
			t.Fatal(acceptErr)
		}
		ids[key] = accepted.EventID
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
	for _, fixture := range []struct {
		event, destination, outcome, reason string
		attempt, ageSeconds                 int
		httpStatus                          *int
	}{
		{"old", "fulfillment", "http_failure", "", 1, 400, intPointer(503)},
		{"new", "fulfillment", "http_failure", "", 1, 61, intPointer(503)},
		{"new", "fulfillment", "http_failure", "", 2, 59, intPointer(503)},
		{"waiting", "fulfillment", "http_failure", "", 1, 30, intPointer(503)},
		{"new", "fulfillment", "unconfirmed", "timeout", 3, 20, nil},
		{"waiting", "notification", "http_failure", "", 1, 32, intPointer(429)},
	} {
		_, err = db.Pool.Exec(ctx, `
			INSERT INTO attempts (id, delivery_id, attempt_no, cycle_no, cycle_attempt_no, generation,
				claim_token, outcome, started_at, finished_at, http_status, error_code)
			SELECT gen_random_uuid(), d.id, $3::integer, 1, $3::integer, $3::integer, gen_random_uuid(), $4,
				statement_timestamp() - make_interval(secs => $5::double precision) - interval '1 second',
				statement_timestamp() - make_interval(secs => $5::double precision), $6, nullif($7, '')
			FROM deliveries d JOIN destinations target ON target.id = d.destination_id
			WHERE d.event_id = $1 AND target.code = $2`, ids[fixture.event], fixture.destination,
			fixture.attempt, fixture.outcome, float64(fixture.ageSeconds), fixture.httpStatus, fixture.reason)
		if err != nil {
			t.Fatal(err)
		}
	}
	wide, err := repo.ReadDestinationActivity(ctx, tenantID, 600)
	if err != nil || len(wide.Items) != 2 || wide.Items[1].Acknowledged != 3 {
		t.Fatalf("expanded activity: %+v %v", wide, err)
	}
	if wide.Items[0].History[3].FailedAttempts != 1 || wide.Items[1].History[3].Acknowledged != 1 {
		t.Fatalf("older outcomes missing from expanded history: %+v", wide.Items)
	}
	expanded, err := repo.ReadIncidentEvidence(ctx, tenantID, 600)
	if err != nil || len(expanded.Attempts) != 6 {
		t.Fatalf("expanded evidence: %+v %v", expanded, err)
	}
	matched, _, err := repo.ListFilteredEvents(ctx, tenantID, 20, nil, EventFilter{Destination: "fulfillment", Kind: "failure", Cause: "http_503", SampledAt: wide.SampledAt, WindowSeconds: 600})
	if err != nil || len(matched) != 3 {
		t.Fatalf("expanded filter: %d %v", len(matched), err)
	}
	current, err := repo.ReadDestinationActivity(ctx, tenantID, 300)
	if err != nil || len(current.Items) != 2 {
		t.Fatalf("current snapshot=%+v err=%v", current, err)
	}
	fulfillment, notification := current.Items[0], current.Items[1]
	wantFailures := [12]ActivityInterval{9: {FailedAttempts: 2}, 10: {FailedAttempts: 1}, 11: {FailedAttempts: 1}}
	wantNotifications := [12]ActivityInterval{9: {Acknowledged: 1}, 10: {Acknowledged: 1, FailedAttempts: 1}}
	if fulfillment.History != wantFailures || notification.History != wantNotifications {
		t.Fatalf("history fulfillment=%+v notification=%+v", fulfillment.History, notification.History)
	}
	if fulfillment.Code != "fulfillment" || fulfillment.Backlog != 1 || fulfillment.Exhausted != 1 || fulfillment.Stopped != 2 || fulfillment.PermanentHTTP != 1 ||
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
	if len(fulfillment.Failures) != 2 || fulfillment.Failures[0].Cause != "http_503" ||
		fulfillment.Failures[0].Count != 3 || fulfillment.Failures[0].LastAt.IsZero() ||
		fulfillment.Failures[1].Cause != "unconfirmed_timeout" || fulfillment.Failures[1].Count != 1 ||
		len(notification.Failures) != 1 || notification.Failures[0].Cause != "http_429" {
		t.Fatalf("failure causes fulfillment=%+v notification=%+v", fulfillment.Failures, notification.Failures)
	}
	for kind, expected := range map[string]string{"backlog": ids["waiting"], "exhausted": ids["new"]} {
		rows, _, err := repo.ListFilteredEvents(ctx, tenantID, 20, nil, EventFilter{Destination: "fulfillment", Kind: kind})
		if err != nil || len(rows) != 1 || rows[0].ID != expected {
			t.Fatalf("filter %s rows=%+v err=%v", kind, rows, err)
		}
	}
	filter := EventFilter{Destination: "fulfillment", Kind: "failure", Cause: "http_503", SampledAt: current.SampledAt}
	rows, cursor, err := repo.ListFilteredEvents(ctx, tenantID, 1, nil, filter)
	if err != nil || len(rows) != 1 || rows[0].ID != ids["waiting"] || cursor == nil {
		t.Fatalf("first page rows=%+v cursor=%+v err=%v", rows, cursor, err)
	}
	rows, cursor, err = repo.ListFilteredEvents(ctx, tenantID, 1, cursor, filter)
	if err != nil || len(rows) != 1 || rows[0].ID != ids["new"] || cursor != nil {
		t.Fatalf("second page rows=%+v cursor=%+v err=%v", rows, cursor, err)
	}
	filter.SampledAt = current.SampledAt.Add(-90 * time.Second)
	rows, _, err = repo.ListFilteredEvents(ctx, tenantID, 20, nil, filter)
	if err != nil || len(rows) != 0 {
		t.Fatalf("out-of-window filter rows=%+v err=%v", rows, err)
	}
	other, err := repo.ReadDestinationActivity(ctx, "00000000-0000-4000-8000-000000000099", 300)
	if err != nil || len(other.Items) != 0 || other.SampledAt.IsZero() {
		t.Fatalf("other tenant snapshot=%+v err=%v", other, err)
	}
	evidence, err := repo.ReadIncidentEvidence(ctx, tenantID, 300)
	if err != nil || len(evidence.Attempts) != 5 || evidence.SampledAt.IsZero() {
		t.Fatalf("incident evidence=%+v err=%v", evidence, err)
	}
	if latest := evidence.Attempts[0]; latest.EventID != ids["new"] ||
		latest.DeliveryStatus != "dead" || latest.AttemptID == "" || latest.AttemptNo != 3 || latest.Cause != "unconfirmed_timeout" {
		t.Fatalf("latest incident attempt=%+v", latest)
	}
	_, err = db.Pool.Exec(ctx, `
		INSERT INTO attempts (id, delivery_id, attempt_no, cycle_no, cycle_attempt_no, generation,
			claim_token, outcome, started_at, finished_at, http_status, error_code)
		SELECT gen_random_uuid(), d.id, seq, 2, 1, seq, gen_random_uuid(),
			CASE WHEN seq = 20 THEN 'unconfirmed' ELSE 'http_failure' END,
			statement_timestamp() - interval '15 seconds', statement_timestamp() - make_interval(secs => 30 - seq),
			CASE WHEN seq <> 20 THEN 503 END, CASE WHEN seq = 20 THEN 'lease_expired' END
		FROM deliveries d JOIN destinations target ON target.id = d.destination_id
		CROSS JOIN generate_series(10, 20) seq
		WHERE d.event_id = $1 AND target.code = 'fulfillment'`, ids["waiting"])
	if err != nil {
		t.Fatal(err)
	}
	evidence, err = repo.ReadIncidentEvidence(ctx, tenantID, 300)
	if err != nil || len(evidence.Attempts) != 6 {
		t.Fatalf("destination limit suppressed independent evidence: %+v err=%v", evidence, err)
	}
	if evidence.Attempts[0].Cause != "unconfirmed_lease_expired" {
		t.Fatalf("lease expiry classification missing: %+v", evidence.Attempts[0])
	}
	if last := evidence.Attempts[5]; last.DeliveryStatus != "succeeded" || last.Destination != "notification" || last.Cause != "http_429" {
		t.Fatalf("notification evidence missing: %+v", last)
	}
	otherEvidence, err := repo.ReadIncidentEvidence(ctx, "00000000-0000-4000-8000-000000000099", 300)
	if err != nil || len(otherEvidence.Attempts) != 0 || otherEvidence.SampledAt.IsZero() {
		t.Fatalf("other tenant incident evidence=%+v err=%v", otherEvidence, err)
	}
	batch := EventFilter{EventIDs: []string{ids["old"], ids["new"], "00000000-0000-4000-8000-000000000098"}}
	rows, cursor, err = repo.ListFilteredEvents(ctx, tenantID, 3, nil, batch)
	if err != nil || len(rows) != 2 || cursor != nil || rows[0].ID != ids["new"] || rows[1].ID != ids["old"] || len(rows[0].Deliveries) != 2 {
		t.Fatalf("batch: %+v %v", rows, err)
	}
	rows, _, err = repo.ListFilteredEvents(ctx, "00000000-0000-4000-8000-000000000099", 3, nil, batch)
	if err != nil || len(rows) != 0 {
		t.Fatalf("other tenant batch: %+v %v", rows, err)
	}

	var deliveryID string
	err = db.Pool.QueryRow(ctx, `UPDATE deliveries SET status='dead', terminal_reason='local_configuration'
        WHERE event_id=$1 AND status='pending' RETURNING id::text`, ids["waiting"]).Scan(&deliveryID)
	if err != nil {
		t.Fatal(err)
	}
	for kind, expected := range map[string]string{"local_configuration": ids["waiting"], "permanent_http": ids["old"], "exhausted": ids["new"]} {
		rows, _, err := repo.ListFilteredEvents(ctx, tenantID, 20, nil, EventFilter{Destination: "fulfillment", Kind: kind})
		if err != nil || len(rows) != 1 || rows[0].ID != expected {
			t.Fatalf("%s: %+v %v", kind, rows, err)
		}
	}
	stopped := EventFilter{Destination: "fulfillment", Kind: "stopped"}
	rows, cursor, err = repo.ListFilteredEvents(ctx, tenantID, 2, nil, stopped)
	if err != nil || len(rows) != 2 || cursor == nil {
		t.Fatalf("stopped first page: %+v %v", rows, err)
	}
	rows, cursor, err = repo.ListFilteredEvents(ctx, tenantID, 2, cursor, stopped)
	if err != nil || len(rows) != 1 || rows[0].ID != ids["old"] || cursor != nil {
		t.Fatalf("stopped page two: %+v %v", rows, err)
	}
	activity, err := repo.ReadDestinationActivity(ctx, tenantID, 60)
	if err != nil || len(activity.Items) != 2 || activity.Items[0].Stopped != 3 || activity.Items[0].LocalConfiguration != 1 || activity.Items[1].Stopped != 0 {
		t.Fatalf("before replay: %+v %v", activity, err)
	}
	if _, err := NewReplayRepository(db.Pool).Replay(ctx, tenantID, deliveryID, "inbox-replay", "local-operator", 1); err != nil {
		t.Fatal(err)
	}
	activity, err = repo.ReadDestinationActivity(ctx, tenantID, 60)
	if err != nil || len(activity.Items) != 2 || activity.Items[0].Stopped != 2 || activity.Items[0].LocalConfiguration != 0 || activity.Items[0].Backlog != 1 {
		t.Fatalf("after replay: %+v %v", activity, err)
	}
	rows, _, err = repo.ListFilteredEvents(ctx, tenantID, 20, nil, stopped)
	if err != nil || len(rows) != 2 || rows[0].ID != ids["new"] || rows[1].ID != ids["old"] {
		t.Fatalf("after replay: %+v %v", rows, err)
	}

}

func intPointer(value int) *int { return &value }

func TestActivityHistoryIncludesCausesOutsideTopFive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, _, ids := claimFixture(t, ctx, 8)
	for i, id := range ids {
		// Six distinct recent causes, one outside the day and one future timestamp.
		age := []int{10, 11, 12, 13, 14, 15, 86401, -600}[i]
		claimExec(t, ctx, pool, `INSERT INTO attempts
 (id, delivery_id, attempt_no, cycle_no, cycle_attempt_no, generation, claim_token,
 outcome, started_at, finished_at, http_status)
 SELECT gen_random_uuid(), $1, 1, 1, 1, 1, gen_random_uuid(), 'http_failure',
 t - interval '1 second', t, $2 FROM
 (SELECT statement_timestamp() - make_interval(secs => $3::int) AS t) stamp`, id, 500+i, age)
	}
	for _, seconds := range []int{60, 2220, 86400} {
		snapshot, err := NewAPIReadRepository(pool).ReadDestinationActivity(ctx, config.TenantID, seconds)
		if err != nil || len(snapshot.Items) != 2 {
			t.Fatalf("history: %v", err)
		}
		var total int64
		for _, bin := range snapshot.Items[0].History {
			total += bin.FailedAttempts
		}
		if total != 6 || len(snapshot.Items[0].Failures) != 5 || snapshot.Items[1].History != [12]ActivityInterval{} {
			t.Fatalf("window %d, unexpected history: %+v", seconds, snapshot.Items)
		}
	}
}

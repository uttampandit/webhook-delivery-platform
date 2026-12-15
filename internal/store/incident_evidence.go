package store

import (
	"context"
	"time"
)

type IncidentAttempt struct {
	DeliveryStatus string
	EventID        string
	AttemptID      string
	Destination    string
	AttemptNo      int
	Cause          string
	FinishedAt     time.Time
	HTTPStatus     *int
}

type IncidentEvidence struct {
	SampledAt time.Time
	Attempts  []IncidentAttempt
}

// ReadIncidentEvidence samples the five latest failures and acknowledgments
// per destination. Separate limits keep recovery traffic from hiding failures.
func (repository *APIReadRepository) ReadIncidentEvidence(ctx context.Context, tenantID string, seconds int) (IncidentEvidence, error) {
	if repository == nil || repository.pool == nil {
		return IncidentEvidence{}, ErrStoreUnavailable
	}
	rows, err := repository.pool.Query(ctx, `
		WITH clock AS (SELECT statement_timestamp() AS sampled_at)
		SELECT clock.sampled_at, recent.status, recent.event_id, recent.id, target.code,
			recent.attempt_no, recent.cause, recent.finished_at, recent.http_status
		FROM clock
		LEFT JOIN destinations target ON target.tenant_id = $1
		CROSS JOIN (VALUES (true), (false)) AS sample(acknowledged)
		LEFT JOIN LATERAL (
			SELECT d.status, d.event_id, a.id, a.attempt_no, a.finished_at, a.http_status,
				CASE WHEN a.outcome = 'acknowledged' THEN 'acknowledged'
					ELSE `+failureCauseSQL+` END AS cause
			FROM deliveries d JOIN attempts a ON a.delivery_id = d.id
			WHERE d.tenant_id = $1 AND d.destination_id = target.id
				AND (a.outcome = 'acknowledged') = sample.acknowledged
				AND a.finished_at > clock.sampled_at - make_interval(secs => $2::int)
				AND a.finished_at <= clock.sampled_at
			ORDER BY a.finished_at DESC, a.id
			LIMIT 5
		) recent ON true
		ORDER BY recent.finished_at DESC NULLS LAST, recent.id`, tenantID, seconds)
	if err != nil {
		return IncidentEvidence{}, ErrStoreUnavailable
	}
	defer rows.Close()
	var result IncidentEvidence
	for rows.Next() {
		var deliveryStatus, eventID, attemptID, destination, cause *string
		var number, status *int
		var finished *time.Time
		if err := rows.Scan(&result.SampledAt, &deliveryStatus, &eventID, &attemptID, &destination, &number, &cause, &finished, &status); err != nil {
			return IncidentEvidence{}, ErrStoreUnavailable
		}
		if attemptID != nil {
			result.Attempts = append(result.Attempts, IncidentAttempt{
				DeliveryStatus: *deliveryStatus, EventID: *eventID, AttemptID: *attemptID, Destination: *destination,
				AttemptNo: *number, Cause: *cause, FinishedAt: *finished, HTTPStatus: status,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return IncidentEvidence{}, ErrStoreUnavailable
	}
	return result, nil
}

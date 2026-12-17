package store

import (
	"context"
	"time"
)

const DestinationActivityWindowSeconds = 300

type DestinationFailure struct {
	Cause  string    `json:"cause"`
	Count  int64     `json:"count"`
	LastAt time.Time `json:"last_at"`
}

type DestinationActivitySnapshot struct {
	SampledAt time.Time
	Items     []DestinationActivity
}

// ActivityInterval counts one of twelve intervals, oldest first. A delivery may contribute
// multiple failed attempts before a single acknowledgment.
type ActivityInterval struct {
	Acknowledged   int64 `json:"acknowledged"`
	FailedAttempts int64 `json:"failed_attempts"`
}

type DestinationActivity struct {
	History            [12]ActivityInterval `json:"history"`
	Failures           []DestinationFailure `json:"failures"`
	Code               string               `json:"code"`
	Backlog            int64                `json:"backlog"`
	OldestBacklogMs    *int64               `json:"oldest_backlog_ms"`
	Stopped            int64                `json:"stopped"`
	PermanentHTTP      int64                `json:"permanent_http"`
	LocalConfiguration int64                `json:"local_configuration"`
	Exhausted          int64                `json:"exhausted"`
	Acknowledged       int64                `json:"acknowledged"`
	AckLatencyP95Ms    *int64               `json:"ack_latency_p95_ms"`
	LastAcknowledgedAt *time.Time           `json:"last_acknowledged_at"`
}

// ReadDestinationActivity uses one statement snapshot and a common window end
// for every destination. Intervals exclude their start and include their end.
// Delivery creation and event acceptance share a timestamp.
func (repository *APIReadRepository) ReadDestinationActivity(ctx context.Context, tenantID string, seconds int) (DestinationActivitySnapshot, error) {
	if repository == nil || repository.pool == nil {
		return DestinationActivitySnapshot{}, ErrStoreUnavailable
	}
	result := DestinationActivitySnapshot{Items: make([]DestinationActivity, 0, 2)}
	rows, err := repository.pool.Query(ctx, `
		WITH clock AS (SELECT statement_timestamp() AS sampled_at),
		visible_deliveries AS (
			SELECT d.destination_id, d.status, d.terminal_reason, d.created_at, d.confirmed_at
			FROM deliveries d CROSS JOIN clock
			WHERE d.tenant_id = $1 AND (
				d.status IN ('pending', 'in_flight', 'dead') OR
				(d.confirmed_at > clock.sampled_at - make_interval(secs => $2::int) AND d.confirmed_at <= clock.sampled_at)
			)
		),
		failure_counts AS (
			SELECT d.destination_id, `+failureCauseSQL+` AS cause,
				floor(extract(epoch FROM clock.sampled_at - a.finished_at) * 12 / $2::int)::int AS age,
				count(*) AS count, max(a.finished_at) AS last_at
			FROM attempts a JOIN deliveries d ON d.id = a.delivery_id
			CROSS JOIN clock
			WHERE d.tenant_id = $1
				AND a.finished_at > clock.sampled_at - make_interval(secs => $2::int)
				AND a.finished_at <= clock.sampled_at
				AND a.outcome IN ('http_failure', 'unconfirmed', 'local_failure')
			GROUP BY d.destination_id, cause, age
		),
		ack_counts AS (
			SELECT destination_id,
				floor(extract(epoch FROM clock.sampled_at - confirmed_at) * 12 / $2::int)::int AS age,
				count(*) AS acknowledged
			FROM visible_deliveries CROSS JOIN clock
			WHERE confirmed_at IS NOT NULL
			GROUP BY destination_id, age
		)
		SELECT clock.sampled_at, target.code,
			count(*) FILTER (WHERE d.status IN ('pending', 'in_flight')),
			max(GREATEST(0, EXTRACT(epoch FROM clock.sampled_at - d.created_at) * 1000)::bigint)
				FILTER (WHERE d.status IN ('pending', 'in_flight')),
			count(*) FILTER (WHERE d.status = 'dead'),
			count(*) FILTER (WHERE d.terminal_reason = 'permanent_http'),
			count(*) FILTER (WHERE d.terminal_reason = 'local_configuration'),
			count(*) FILTER (WHERE d.status = 'dead' AND d.terminal_reason = 'attempts_exhausted'),
			count(d.confirmed_at),
			percentile_disc(0.95) WITHIN GROUP (
				ORDER BY GREATEST(0, EXTRACT(epoch FROM d.confirmed_at - d.created_at) * 1000)::bigint
			) FILTER (WHERE d.confirmed_at IS NOT NULL),
			max(d.confirmed_at),
			COALESCE((
				SELECT jsonb_agg(to_jsonb(f) ORDER BY f.count DESC, f.last_at DESC, f.cause)
				FROM (
					SELECT cause, sum(count) AS count, max(last_at) AS last_at FROM failure_counts
					WHERE destination_id = target.id GROUP BY cause ORDER BY count DESC, last_at DESC, cause LIMIT 5
				) f
			), '[]'::jsonb),
			(
				SELECT jsonb_agg(jsonb_build_object(
					'acknowledged', COALESCE(a.acknowledged, 0),
					'failed_attempts', COALESCE(f.failed, 0)
				) ORDER BY bin.age DESC)
				FROM generate_series(0, 11) AS bin(age)
				LEFT JOIN ack_counts a ON a.age = bin.age AND a.destination_id = target.id
				LEFT JOIN (
					SELECT age, sum(count) AS failed FROM failure_counts
					WHERE destination_id = target.id GROUP BY age
				) f ON f.age = bin.age
			)
		FROM clock
		LEFT JOIN destinations target ON target.tenant_id = $1
		LEFT JOIN visible_deliveries d ON d.destination_id = target.id
		GROUP BY clock.sampled_at, target.id, target.code
		ORDER BY target.code`, tenantID, seconds)
	if err != nil {
		return DestinationActivitySnapshot{}, ErrStoreUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var code *string
		var item DestinationActivity
		if err = rows.Scan(&result.SampledAt, &code, &item.Backlog, &item.OldestBacklogMs, &item.Stopped, &item.PermanentHTTP, &item.LocalConfiguration, &item.Exhausted,
			&item.Acknowledged, &item.AckLatencyP95Ms, &item.LastAcknowledgedAt, &item.Failures, &item.History); err != nil {
			return DestinationActivitySnapshot{}, ErrStoreUnavailable
		}
		if code != nil {
			item.Code = *code
			result.Items = append(result.Items, item)
		}
	}
	if err = rows.Err(); err != nil {
		return DestinationActivitySnapshot{}, ErrStoreUnavailable
	}
	return result, nil
}

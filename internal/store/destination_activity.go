package store

import (
	"context"
	"time"
)

const DestinationActivityWindowSeconds = 300

type DestinationActivitySnapshot struct {
	SampledAt time.Time
	Items     []DestinationActivity
}

type DestinationActivity struct {
	Code               string     `json:"code"`
	Backlog            int64      `json:"backlog"`
	OldestBacklogMs    *int64     `json:"oldest_backlog_ms"`
	Exhausted          int64      `json:"exhausted"`
	Acknowledged       int64      `json:"acknowledged"`
	AckLatencyP95Ms    *int64     `json:"ack_latency_p95_ms"`
	LastAcknowledgedAt *time.Time `json:"last_acknowledged_at"`
}

// ReadDestinationActivity uses one statement snapshot and a common window end
// for every destination. Delivery creation and event acceptance share a timestamp.
func (repository *APIReadRepository) ReadDestinationActivity(ctx context.Context, tenantID string) (DestinationActivitySnapshot, error) {
	if repository == nil || repository.pool == nil {
		return DestinationActivitySnapshot{}, ErrStoreUnavailable
	}
	result := DestinationActivitySnapshot{Items: make([]DestinationActivity, 0, 2)}
	rows, err := repository.pool.Query(ctx, `
		SELECT clock.sampled_at, target.code,
			count(*) FILTER (WHERE d.status IN ('pending', 'in_flight')),
			max(GREATEST(0, EXTRACT(epoch FROM clock.sampled_at - d.created_at) * 1000)::bigint)
				FILTER (WHERE d.status IN ('pending', 'in_flight')),
			count(*) FILTER (WHERE d.status = 'dead' AND d.terminal_reason = 'attempts_exhausted'),
			count(d.confirmed_at),
			percentile_disc(0.95) WITHIN GROUP (
				ORDER BY GREATEST(0, EXTRACT(epoch FROM d.confirmed_at - d.created_at) * 1000)::bigint
			) FILTER (WHERE d.confirmed_at IS NOT NULL),
			max(d.confirmed_at)
		FROM (SELECT statement_timestamp() AS sampled_at) clock
		LEFT JOIN destinations target ON target.tenant_id = $1
		LEFT JOIN deliveries d ON d.tenant_id = target.tenant_id AND d.destination_id = target.id AND (
			d.status IN ('pending', 'in_flight') OR
			(d.status = 'dead' AND d.terminal_reason = 'attempts_exhausted') OR
			(d.confirmed_at > clock.sampled_at - make_interval(secs => $2::double precision) AND d.confirmed_at <= clock.sampled_at)
		)
		GROUP BY clock.sampled_at, target.code
		ORDER BY target.code`, tenantID, float64(DestinationActivityWindowSeconds))
	if err != nil {
		return DestinationActivitySnapshot{}, ErrStoreUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var code *string
		var item DestinationActivity
		if err = rows.Scan(&result.SampledAt, &code, &item.Backlog, &item.OldestBacklogMs, &item.Exhausted,
			&item.Acknowledged, &item.AckLatencyP95Ms, &item.LastAcknowledgedAt); err != nil {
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

package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

type SyncReport struct {
	RetryAt      *time.Time `json:"retry_at,omitempty"`
	Origin       string     `json:"origin"`
	FeedAt       time.Time  `json:"feed_at"`
	ObservedAt   time.Time  `json:"observed_at"`
	IncidentIDs  []string   `json:"incident_ids"`
	NewUpdates   int64      `json:"new_updates"`
	NewRevisions int64      `json:"new_revisions"`
	Gap          string     `json:"gap,omitempty"`
	LastComplete *time.Time `json:"last_complete_at"`
	FirstGap     *time.Time `json:"first_gap_at"`
}

var ErrOlderFeed = errors.New("older status snapshot")

func OpenGitHubIncidents(ctx context.Context, pool *pgxpool.Pool, tenant string) ([]string, error) {
	rows, err := pool.Query(ctx, `SELECT incident_id FROM monitor_incidents
 WHERE tenant_id=$1 AND provider='github' AND state NOT IN ('resolved','postmortem')
 ORDER BY modified_at,incident_id`, tenant)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

const upsertIncident = `
 INSERT INTO monitor_incidents(tenant_id,provider,incident_id,title,state,source_state,components,
 published_at,started_at,resolved_at,modified_at,first_seen_at,origin)
 VALUES($1,$13,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
 ON CONFLICT (tenant_id,provider,incident_id) DO UPDATE SET
 title=excluded.title,state=excluded.state,source_state=excluded.source_state,
 components=excluded.components,started_at=excluded.started_at,resolved_at=excluded.resolved_at,
 modified_at=excluded.modified_at
 WHERE monitor_incidents.modified_at < excluded.modified_at`

const addUpdate = `
 INSERT INTO monitor_updates(tenant_id,provider,incident_id,update_id,published_at,first_seen_at,origin)
 VALUES($1,$7,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`

const addRevision = `
 INSERT INTO monitor_update_revisions(tenant_id,provider,incident_id,update_id,
 modified_at,digest,observed_at,state,source_state,summary)
 VALUES($1,$10,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT DO NOTHING`

// SyncGitHub serializes only the database phase per tenant and provider.
// Source progress and revision rows commit together, including on first use.
func SyncGitHub(ctx context.Context, pool *pgxpool.Pool, tenant string, feed monitor.Feed) (SyncReport, error) {
	return syncProvider(ctx, pool, tenant, monitor.GitHub, feed)
}

func syncProvider(ctx context.Context, pool *pgxpool.Pool, tenant string, p monitor.Provider, feed monitor.Feed) (SyncReport, error) {
	var out SyncReport
	if p.Capacity() == 0 {
		return out, errors.New("unsupported status provider")
	}
	out.RetryAt = feed.RetryAt
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO monitor_sources(tenant_id,provider) VALUES ($1,$2) ON CONFLICT DO NOTHING`, tenant, p); err != nil {
			return err
		}
		var previous *time.Time
		var anchors []string
		err := tx.QueryRow(ctx, `SELECT last_feed_at,checkpoint_ids FROM monitor_sources
    WHERE tenant_id=$1 AND provider=$2 FOR UPDATE`, tenant, p).Scan(&previous, &anchors)
		if err != nil {
			return err
		}
		if previous != nil && feed.Updated.Before(*previous) {
			return ErrOlderFeed
		}
		out.Origin = "history"
		if previous != nil {
			out.Origin = "catchup"
		}
		out.FeedAt = feed.Updated
		if err = tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&out.ObservedAt); err != nil {
			return err
		}
		out.IncidentIDs = feed.PageIDs
		if lostCoverage(anchors, feed.PageIDs, p.Capacity()) {
			out.Gap = "missing_incidents"
		}

		// Batch writes to avoid a round trip for every update. New revisions
		// include the first version of each new logical update.
		batch := &pgx.Batch{}
		countRows := func(total *int64) func(pgconn.CommandTag) error {
			return func(tag pgconn.CommandTag) error {
				*total += tag.RowsAffected()
				return nil
			}
		}
		included := []string{}
		for _, i := range feed.Incidents {
			included = append(included, i.ID)
			components := make([]string, 0, len(i.Components))
			for _, component := range i.Components {
				components = append(components, component.ID)
			}
			batch.Queue(upsertIncident, tenant, i.ID, i.Name, monitor.State(i.Status), i.Status, components,
				i.Created, i.Started, i.Resolved, i.Updated, out.ObservedAt, out.Origin, p)
			for _, u := range i.Updates {
				batch.Queue(addUpdate, tenant, i.ID, u.ID, u.Created, out.ObservedAt, out.Origin, p).Exec(countRows(&out.NewUpdates))
				batch.Queue(addRevision, tenant, i.ID, u.ID, u.Updated, u.Digest[:], out.ObservedAt, monitor.State(u.Status), u.Status, u.Body, p).Exec(countRows(&out.NewRevisions))
			}
			batch.Queue(`SELECT count(*) FROM monitor_updates WHERE tenant_id=$1 AND provider=$3 AND incident_id=$2`, tenant, i.ID, p).QueryRow(func(row pgx.Row) error {
				var n int
				if err := row.Scan(&n); err != nil {
					return err
				}
				if n > len(i.Updates) {
					out.Gap = "missing_updates"
				}
				return nil
			})
		}
		if len(included) > 0 {
			if err = tx.SendBatch(ctx, batch).Close(); err != nil {
				return err
			}
		}
		var missing bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM monitor_incidents WHERE tenant_id=$1 AND provider=$3
    AND state NOT IN ('resolved','postmortem') AND incident_id <> ALL($2::text[]))`, tenant, included, p).Scan(&missing); err != nil {
			return err
		}
		if missing {
			out.Gap = "unresolved_missing"
		}
		return tx.QueryRow(ctx, `UPDATE monitor_sources SET last_feed_at=$2,observed_at=$3,
    last_complete_at=CASE WHEN $4::text='' THEN clock_timestamp() ELSE last_complete_at END,
    checkpoint_ids=CASE WHEN $4='' THEN $5 ELSE checkpoint_ids END,
    first_gap_at=CASE WHEN $4<>'' THEN coalesce(first_gap_at,$3) ELSE first_gap_at END,
    gap_reason=nullif($4,''),last_attempt_at=$3,poll_error=NULL,retry_at=$7
    WHERE tenant_id=$1 AND provider=$6 RETURNING last_complete_at,first_gap_at`,
			tenant, feed.Updated, out.ObservedAt, out.Gap, feed.PageIDs, p, feed.RetryAt).Scan(&out.LastComplete, &out.FirstGap)
	})
	if err != nil {
		return SyncReport{}, err
	}
	return out, nil
}

// At the provider page limit, normal rollover can displace
// older records. A shorter page losing IDs or a total loss of overlap is a gap.
func lostCoverage(before, after []string, capacity int) bool {
	if len(before) == 0 {
		return false
	}
	current := make(map[string]bool, len(after))
	for _, id := range after {
		current[id] = true
	}
	matches := 0
	for _, id := range before {
		if current[id] {
			matches++
		}
	}
	return matches == 0 || (len(after) < capacity && matches < len(before))
}

// GitHubTimeline reads one statement snapshot, including every retained
// correction. Present provider time first even when a revision arrived late.
func GitHubTimeline(ctx context.Context, pool *pgxpool.Pool, tenant, id string) (json.RawMessage, error) {
	return ProviderTimeline(ctx, pool, tenant, monitor.GitHub, id)
}

func ProviderTimeline(ctx context.Context, pool *pgxpool.Pool, tenant string, p monitor.Provider, id string) (json.RawMessage, error) {
	var data json.RawMessage
	err := pool.QueryRow(ctx, `
 SELECT jsonb_build_object(
 'provider',i.provider,'incident_id',i.incident_id,'title',i.title,'state',i.state,'source_state',i.source_state,
 'components',i.components,'published_at',i.published_at,'started_at',i.started_at,
 'resolved_at',i.resolved_at,'modified_at',i.modified_at,'first_seen_at',i.first_seen_at,'origin',i.origin,
 'last_complete_at',s.last_complete_at,'first_gap_at',s.first_gap_at,'gap',coalesce(s.poll_error,s.gap_reason),
 'updates',COALESCE((
  SELECT jsonb_agg(jsonb_build_object(
   'update_id',u.update_id,'published_at',u.published_at,'first_seen_at',u.first_seen_at,'origin',u.origin,
   'revisions',(SELECT jsonb_agg(jsonb_build_object('state',r.state,'source_state',r.source_state,
    'modified_at',r.modified_at,'observed_at',r.observed_at,'summary',r.summary)
    ORDER BY r.modified_at,r.observed_at,r.digest)
    FROM monitor_update_revisions r
    WHERE (r.tenant_id,r.provider,r.incident_id,r.update_id)=(u.tenant_id,u.provider,u.incident_id,u.update_id))
  ) ORDER BY u.published_at,u.update_id)
  FROM monitor_updates u WHERE (u.tenant_id,u.provider,u.incident_id)=(i.tenant_id,i.provider,i.incident_id)
 ),'[]'::jsonb))
 FROM monitor_incidents i JOIN monitor_sources s USING(tenant_id,provider)
 WHERE i.tenant_id=$1 AND i.provider=$3 AND i.incident_id=$2`, tenant, id, p).Scan(&data)
	return data, err
}

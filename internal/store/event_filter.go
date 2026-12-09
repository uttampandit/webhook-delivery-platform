package store

import "time"

type EventFilter struct {
	Destination string
	Kind        string
	Cause       string
	SampledAt   time.Time
}

// Both the dashboard summary and its drill-down use this classification.
const failureCauseSQL = `CASE
	WHEN a.outcome = 'http_failure' THEN 'http_' || a.http_status::text
	WHEN a.outcome = 'unconfirmed' AND a.error_code = 'timeout' THEN 'unconfirmed_timeout'
	WHEN a.outcome = 'unconfirmed' AND a.error_code = 'lease_expired' THEN 'unconfirmed_lease_expired'
	WHEN a.outcome = 'unconfirmed' THEN 'unconfirmed'
	WHEN a.outcome = 'local_failure' THEN 'local_failure'
END`

const failureWindowSQL = `make_interval(secs => 300)`

package api

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

func parseEventFilter(query url.Values) (store.EventFilter, error) {
	filter := store.EventFilter{
		Destination: query.Get("destination"),
		Kind:        query.Get("filter"),
		Cause:       query.Get("cause"),
	}
	if query.Has("minutes") {
		seconds, ok := windowSeconds(query)
		if !ok || filter.Kind != "failure" {
			return store.EventFilter{}, store.ErrInvalidInput
		}
		filter.WindowSeconds = seconds
	}
	for _, key := range []string{"destination", "filter", "cause", "sampled_at"} {
		if len(query[key]) > 1 || (query.Has(key) && query.Get(key) == "") {
			return store.EventFilter{}, store.ErrInvalidInput
		}
	}
	if filter.Destination == "" && filter.Kind == "" && filter.Cause == "" && !query.Has("sampled_at") {
		return filter, nil
	}
	if filter.Destination != "fulfillment" && filter.Destination != "notification" {
		return store.EventFilter{}, store.ErrInvalidInput
	}
	switch filter.Kind {
	case "backlog", "exhausted", "stopped", "permanent_http", "local_configuration":
		if filter.Cause == "" && !query.Has("sampled_at") {
			return filter, nil
		}
	case "failure":
		sampledAt, err := time.Parse(time.RFC3339Nano, query.Get("sampled_at"))
		if err == nil && !sampledAt.IsZero() && validFailureCause(filter.Cause) {
			filter.SampledAt = sampledAt
			return filter, nil
		}
	}
	return store.EventFilter{}, store.ErrInvalidInput
}

func validFailureCause(cause string) bool {
	switch cause {
	case "unconfirmed_timeout", "unconfirmed_lease_expired", "unconfirmed", "local_failure":
		return true
	}
	code, httpCause := strings.CutPrefix(cause, "http_")
	status, err := strconv.Atoi(code)
	return httpCause && err == nil && strconv.Itoa(status) == code &&
		((status >= 100 && status < 200) || (status >= 300 && status <= 599))
}

func activityWindow(raw string) (int, bool) {
	if raw == "" {
		return store.DestinationActivityWindowSeconds, true
	}
	q, err := url.ParseQuery(raw)
	if err != nil || len(q) != 1 {
		return 0, false
	}
	return windowSeconds(q)
}

func windowSeconds(q url.Values) (int, bool) {
	minutes, err := strconv.Atoi(q.Get("minutes"))
	if err != nil || len(q["minutes"]) != 1 || minutes < 1 || minutes > 1440 || strconv.Itoa(minutes) != q.Get("minutes") {
		return 0, false
	}
	return minutes * 60, true
}

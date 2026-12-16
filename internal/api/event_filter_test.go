package api

import (
	"net/url"
	"testing"
)

func TestParseEventFilter(t *testing.T) {
	for _, test := range []struct {
		query string
		valid bool
	}{
		{"limit=20", true},
		{"destination=fulfillment&filter=stopped", true},
		{"destination=notification&filter=permanent_http", true},
		{"destination=notification&filter=local_configuration", true},
		{"destination=notification&filter=stopped&minutes=1", false},
		{"destination=notification&filter=stopped&cause=http_400", false},
		{"destination=notification&filter=unknown", false},
		{"destination=notification&filter=backlog", true},
		{"destination=fulfillment&filter=exhausted", true},
		{"destination=fulfillment&filter=failure&cause=http_503&sampled_at=2026-12-09T09:00:00.123456Z", true},
		{"destination=fulfillment&filter=failure&cause=unconfirmed_timeout&sampled_at=2026-12-09T09:00:00Z", true},
		{"destination=fulfillment&filter=failure&cause=http_200&sampled_at=2026-12-09T09:00:00Z", false},
		{"destination=fulfillment&filter=failure&cause=http_+503&sampled_at=2026-12-09T09:00:00Z", false},
		{"destination=fulfillment&filter=failure&cause=http_503", false},
		{"destination=fulfillment&filter=backlog&cause=http_503", false},
		{"destination=fulfillment&destination=notification&filter=backlog", false},
		{"destination=external&filter=backlog", false},
		{"destination=fulfillment&filter=", false},
	} {
		query, err := url.ParseQuery(test.query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseEventFilter(query); (err == nil) != test.valid {
			t.Errorf("parseEventFilter(%q) error=%v, want valid=%t", test.query, err, test.valid)
		}
	}
}

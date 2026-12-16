package api

import (
	"fmt"
	"net/url"
	"strings"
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

func TestEventSummaryIDs(t *testing.T) {
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
	}
	for _, query := range []url.Values{
		{"ids": {""}}, {"ids": {"bad"}}, {"ids": {ids[0], ids[1]}}, {"ids": {ids[0] + "," + ids[0]}},
		{"ids": {strings.Join(ids, ",")}}, {"ids": {ids[0]}, "limit": {"1"}}, {"ids": {ids[0]}, "cursor": {"invalid"}},
	} {
		if _, err := parseEventFilter(query); err == nil {
			t.Fatalf("unexpectedly accepted %v", query)
		}
	}
	f, err := parseEventFilter(url.Values{"ids": {strings.Join(ids[:100], ",")}})
	if err != nil || len(f.EventIDs) != 100 || f.EventIDs[99] != ids[99] {
		t.Fatalf("full batch: %+v %v", f, err)
	}
}

func TestLookupFilter(t *testing.T) {
	const id = "a0000000-0000-4000-8000-000000000001"
	f, err := parseEventFilter(url.Values{"lookup": {strings.ToUpper(id)}, "limit": {"20"}})
	if err != nil || f.LookupID != id {
		t.Fatalf("lookup %+v %v", f, err)
	}
	for _, raw := range []string{"lookup=", "lookup=short", "lookup=" + id + "&lookup=" + id, "lookup=" + id + "&destination=fulfillment", "lookup=" + id + "&ids=" + id} {
		q, _ := url.ParseQuery(raw)
		if _, err := parseEventFilter(q); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

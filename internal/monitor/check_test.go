package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSummaries(t *testing.T) {
	var s, r Result
	if !incidents([]byte(fixture(t, "status")), &s) || s.Counts["incidents"] != 1 || s.Counts["updates"] != 2 || s.Latest == nil || s.Latest.Format(time.RFC3339) != "2026-01-02T09:45:00Z" {
		t.Fatal(s)
	}
	w := workflow{repoID: 100, workflowID: 42, branch: "main"}
	if !runs([]byte(fixture(t, "runs")), w, &r) || r.Latest == nil || r.Latest.Format(time.RFC3339) != "2026-01-02T09:17:00Z" {
		t.Fatal(r)
	}
	for k, n := range map[string]int{"sampled": 3, "success": 1, "failure": 1, "cancelled": 1, "reruns": 1} {
		if r.Counts[k] != n {
			t.Fatalf("%s: %v", k, r.Counts)
		}
	}
	raw, err := json.Marshal([]Result{s, r})
	if err != nil || strings.Contains(string(raw), "Synthetic") {
		t.Fatal("untrusted text in summary")
	}
}

func TestInvalidSourceData(t *testing.T) {
	w := workflow{repoID: 100, workflowID: 42, branch: "main"}
	for _, bad := range []string{"", "{}", "not json", `{"workflow_runs":null}`, `{"incidents":[]}`} {
		if incidents([]byte(bad), &Result{}) || runs([]byte(bad), w, &Result{}) {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, v := range [][2]string{{"100", "101"}, {"42", "43"}, {"main", "dev"}, {"completed", "queued"}, {"09:08", "99:99"}} {
		var r Result
		if runs([]byte(strings.Replace(fixture(t, "runs"), v[0], v[1], 1)), w, &r) || r.Counts != nil {
			t.Fatalf("accepted mismatch %v", v)
		}
	}
	if incidents([]byte(strings.Replace(fixture(t, "status"), "first", "", 1)), &Result{}) {
		t.Fatal("accepted missing update id")
	}
}

func TestFixedReadOnlySources(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || !strings.Contains(r.UserAgent(), "webhook-delivery-platform") {
			t.Error("unexpected request")
		}
		if i == 0 {
			if r.URL.Path != "/api/v2/incidents.json" {
				t.Error("wrong incident path")
			}
			fmt.Fprint(w, `{"page":{"updated_at":"2026-01-01T00:00:00Z"},"incidents":[]}`)
			return
		}
		target := targets[i-1]
		q := r.URL.Query()
		if r.URL.Path != "/repos/"+target.repo+"/actions/workflows/"+target.file+"/runs" || q.Get("per_page") != "20" || q.Get("branch") != target.branch || q.Get("status") != "completed" {
			t.Error("wrong workflow filter")
		}
		fmt.Fprint(w, `{"workflow_runs":[]}`)
	}))
	defer server.Close()
	results := check(t.Context(), client(), server.URL, server.URL)
	if len(results) != 6 || calls.Load() != 6 {
		t.Fatal("expected status and five workflows")
	}
	for _, r := range results {
		if r.Error != "" || r.Counts == nil || r.CheckedAt.IsZero() {
			t.Fatal(r)
		}
	}
}

func TestFetchFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
		block  bool
	}{
		{"redirect", 302, "http_302", false}, {"forbidden", 403, "http_403", true},
		{"rate", 429, "http_429", true}, {"unavailable", 503, "http_503", false},
		{"oversized", 200, "oversized", false}, {"slow", 200, "unavailable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				switch tc.name {
				case "redirect":
					w.Header().Set("Location", "/other")
				case "rate":
					w.Header().Set("Retry-After", "60")
				case "slow":
					<-r.Context().Done()
					return
				case "oversized":
					fmt.Fprint(w, strings.Repeat("x", maxBody+1))
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, "not for output")
			}))
			defer server.Close()
			c := client()
			if tc.name == "slow" {
				c.Timeout = 500 * time.Millisecond
			}
			var result Result
			data, block := fetch(t.Context(), c, server.URL, &result)
			if data != nil || block != tc.block || result.Error != tc.want || calls.Load() != 1 {
				t.Fatalf("got %v calls=%d", result, calls.Load())
			}
			if tc.name == "rate" && result.RetryAt == nil {
				t.Error("missing retry guidance")
			}
		})
	}
}

func TestRateLimitAndPartialFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			fmt.Fprint(w, "malformed")
		case 2:
			w.WriteHeader(500)
		case 3:
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "1800000000")
			fmt.Fprint(w, `{"workflow_runs":[]}`)
		default:
			t.Error("continued after quota exhausted")
		}
	}))
	defer server.Close()
	out := check(t.Context(), client(), server.URL, server.URL)
	if out[0].Error != "invalid_response" || out[1].Error != "http_500" || out[2].Error != "" || out[2].RetryAt == nil || out[2].RetryAt.Unix() != 1800000000 {
		t.Fatal(out)
	}
	for _, r := range out[3:] {
		if r.Error != "quota_deferred" || r.Counts != nil {
			t.Fatal(r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var result Result
	fetch(ctx, client(), server.URL, &result)
	if result.Error != "cancelled" || calls.Load() != 3 {
		t.Fatal("ignored cancellation")
	}
}

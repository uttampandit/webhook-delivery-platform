package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type testBudget struct {
	calls int
	until time.Time
}

func (b *testBudget) Reserve(context.Context) (time.Time, error)      { b.calls++; return b.until, nil }
func (b *testBudget) DeferUntil(_ context.Context, t time.Time) error { b.until = t; return nil }

func testScanner(t *testing.T, f http.HandlerFunc) (*Scanner, *testBudget) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	b := &testBudget{}
	s := NewScanner(b)
	s.base = srv.URL
	t.Cleanup(s.Close)
	return s, b
}
func sampleRun(w Source, id int64, attempt int, result string) string {
	return fmt.Sprintf(`{"id":%d,"repository":{"id":%d},"workflow_id":%d,"path":".github/workflows/%s","head_branch":"%s","run_attempt":%d,"status":"completed","conclusion":"%s","updated_at":"2026-11-02T11:10:00Z","run_started_at":"2026-11-02T11:00:00Z","actor":{"login":"sensitive"},"html_url":"https://invalid.example/"}`, id, w.RepoID, w.WorkflowID, w.File, w.Branch, attempt, result)
}
func pageOf(runs ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, len(runs), strings.Join(runs, ","))
}

const interval = `"status":"completed","started_at":"2026-11-02T11:00:00Z","completed_at":"2026-11-02T11:10:00Z"`

func TestOldRerunAndPaginatedJobs(t *testing.T) {
	w := Sources()[2]
	s, b := testScanner(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credential sent")
		}
		switch r.URL.Path {
		case "/repos/moby/moby/actions/workflows/buildkit.yml/runs":
			if r.URL.Query().Get("branch") != "master" {
				t.Error("wrong branch")
			}
			fmt.Fprint(rw, pageOf(sampleRun(w, 100, 1, "cancelled")))
		case "/repos/moby/moby/actions/runs/3":
			fmt.Fprint(rw, sampleRun(w, 3, 2, "success"))
		case "/repos/moby/moby/actions/runs/3/attempts/1":
			fmt.Fprint(rw, sampleRun(w, 3, 1, "failure"))
		case "/repos/moby/moby/actions/runs/3/attempts/1/jobs":
			var jobs []string
			if r.URL.Query().Get("page") == "1" {
				for i := 1; i <= jobPage; i++ {
					jobs = append(jobs, fmt.Sprintf(`{"id":%d,"run_id":3,"run_attempt":1,"name":"sensitive","conclusion":"success",%s}`, i, interval))
				}
			} else {
				jobs = []string{fmt.Sprintf(`{"id":31,"run_id":3,"run_attempt":1,"name":"sensitive","conclusion":"failure",%s,"steps":[{"number":2,"name":"Run actions/checkout@sensitive","conclusion":"failure",%s}]}`, interval, interval)}
			}
			fmt.Fprintf(rw, `{"total_count":31,"jobs":[%s]}`, strings.Join(jobs, ","))
		default:
			t.Error("unexpected path", r.URL.Path)
		}
	})
	scan := s.ScanWorkflow(t.Context(), w, Cursor{Revisit: []int64{3}})
	if b.calls != 5 || scan.Gap != "" || len(scan.Attempts) != 3 {
		t.Fatal(scan.Gap, b.calls)
	}
	a := scan.Attempts
	if a[0].Outcome != "cancelled" || a[1].Outcome != "failure" || a[2].Outcome != "success" || a[2].Number != 2 || len(a[1].Jobs) != 31 || a[1].Jobs[30].FailedSteps[0].Label != "checkout" {
		t.Fatal("attempt history lost")
	}
	raw, _ := json.Marshal(scan)
	if strings.Contains(string(raw), "sensitive") || strings.Contains(string(raw), "invalid.example") {
		t.Fatal("unsafe metadata")
	}
}

func TestCIGaps(t *testing.T) {
	w := Sources()[0]
	run := sampleRun(w, 1, 1, "timed_out")
	for _, tc := range []struct{ body, gap string }{
		{pageOf(strings.Replace(run, "verify.yml", "other.yml", 1)), "source_mismatch"},
		{pageOf(strings.Replace(run, "457711519", "999", 1)), "source_mismatch"},
		{pageOf(strings.Replace(run, "1441693348", "111", 1)), "source_mismatch"},
		{pageOf(strings.Replace(run, "main", "other", 1)), "source_mismatch"},
		{pageOf(strings.Replace(run, "completed", "in_progress", 1)), "incomplete_run"},
		{pageOf(run), "missing_steps"},
		{`{"total_count":1,"workflow_runs":[]}`, "partial_page"},
	} {
		s, _ := testScanner(t, func(rw http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/jobs") {
				fmt.Fprintf(rw, `{"total_count":1,"jobs":[{"id":5,"run_id":1,"run_attempt":1,"conclusion":"timed_out",%s}]}`, interval)
			} else {
				fmt.Fprint(rw, tc.body)
			}
		})
		scan := s.ScanWorkflow(t.Context(), w, Cursor{})
		if scan.Gap != tc.gap || len(scan.Attempts) > 0 && scan.Attempts[0].Complete {
			t.Fatal(tc.gap, scan)
		}
	}
}

func TestCIQuotaAndTransient(t *testing.T) {
	w := Sources()[0]
	until := time.Now().Add(time.Hour).Unix()
	s, b := testScanner(t, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Retry-After", "120")
		rw.Header().Set("X-RateLimit-Remaining", "0")
		rw.Header().Set("X-RateLimit-Reset", fmt.Sprint(until))
		rw.WriteHeader(429)
	})
	if s.ScanWorkflow(t.Context(), w, Cursor{}).Gap != "http_429" || s.ScanWorkflow(t.Context(), Sources()[1], Cursor{}).Gap != "quota_deferred" || b.calls != 1 || b.until.Unix() != until {
		t.Fatal(b)
	}
	s, b = testScanner(t, func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(503) })
	if s.ScanWorkflow(t.Context(), w, Cursor{}).Gap != "http_503" || b.calls != 1 || !b.until.IsZero() {
		t.Fatal("transient error")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.ScanWorkflow(ctx, w, Cursor{}).Gap != "cancelled" || b.calls != 1 {
		t.Fatal("ignored cancellation")
	}
}

func TestCIRunPagination(t *testing.T) {
	w := Sources()[0]
	s, b := testScanner(t, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			var runs []string
			for i := int64(6); i > 1; i-- {
				runs = append(runs, sampleRun(w, i, 1, "success"))
			}
			fmt.Fprint(rw, strings.Replace(pageOf(runs...), `"total_count":5`, `"total_count":6`, 1))
		} else {
			fmt.Fprint(rw, strings.Replace(pageOf(sampleRun(w, 1, 1, "success")), `"total_count":1`, `"total_count":6`, 1))
		}
	})
	scan := s.ScanWorkflow(t.Context(), w, Cursor{Checkpoint: 1})
	if scan.Head != 6 || scan.Gap != "" || len(scan.Attempts) != 6 || b.calls != 2 {
		t.Fatal(scan)
	}
	if s.ScanWorkflow(t.Context(), w, Cursor{Checkpoint: 7}).Gap != "missing_checkpoint" {
		t.Fatal("missed rollover")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPublicActionsCredentialBoundary(t *testing.T) {
	s := NewScanner(&testBudget{})
	defer s.Close()
	s.UsePublicToken("fixture")
	calls := 0
	s.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://example.org/"}}, Body: http.NoBody, Request: r}, nil
	})
	if got := s.get(t.Context(), Sources()[0], "runs", nil); got != "http_302" {
		t.Fatal(got)
	}
	for _, s.base = range []string{"http://api.github.com", "https://example.org", "https://www.githubstatus.com"} {
		if got := s.get(t.Context(), Sources()[0], "runs", nil); got != "request" {
			t.Fatal(got)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

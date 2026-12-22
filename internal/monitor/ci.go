package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Source is a copy of a fixed workflow. Only the scanner constructs request paths.
type Source struct {
	Repository         string
	Branch             string
	File               string
	RepoID, WorkflowID int64
}

type Attempt struct {
	RunID    int64
	Number   int
	Outcome  string
	Started  *time.Time
	Updated  time.Time
	Link     string
	Jobs     []Job
	Complete bool
}

type Job struct {
	ID          int64      `json:"id"`
	Label       string     `json:"label"`
	Outcome     string     `json:"outcome"`
	Link        string     `json:"link"`
	Started     *time.Time `json:"started_at"`
	Finished    *time.Time `json:"completed_at"`
	FailedSteps []Step     `json:"failed_steps"`
}

type Step struct {
	Number   int        `json:"number"`
	Label    string     `json:"label"`
	Outcome  string     `json:"outcome"`
	Started  *time.Time `json:"started_at"`
	Finished *time.Time `json:"completed_at"`
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	normalized := t.UTC()
	return &normalized
}

type Cursor struct {
	Checkpoint int64
	Pending    []int64
	Revisit    []int64
	// Highest contiguous, fully collected attempt per run.
	Known map[int64]int
}
type Scan struct {
	Checked  []int64
	Source   Source
	Head     int64
	Attempts []Attempt
	Gap      string
}

// Rate reservations are durable even when the caller dies during HTTP.
type Budget interface {
	Reserve(context.Context) (time.Time, error)
	DeferUntil(context.Context, time.Time) error
}
type Scanner struct {
	token   string
	limited bool
	left    int
	client  *http.Client
	base    string
	budget  Budget
	retry   time.Time
	err     error
}

func NewScanner(b Budget) *Scanner {
	return &Scanner{client: client(), base: "https://api.github.com", budget: b}
}

// UsePublicToken applies only to fixed Actions endpoints, never to status feeds.
func (s *Scanner) UsePublicToken(token string) { s.token = token }
func (s *Scanner) Close()                      { s.client.CloseIdleConnections() }

func (s *Scanner) Err() error { return s.err }

func (s *Scanner) RetryAt() time.Time { return s.retry }

func Sources() []Source {
	var sources []Source
	for _, w := range targets {
		sources = append(sources, Source{w.repo, w.branch, w.file, w.repoID, w.workflowID})
	}
	return sources
}

// LimitWorkflow reserves capacity for later workflows without setting global backoff.
func (s *Scanner) LimitWorkflow(n int) { s.limited = true; s.left = n }
func (s *Scanner) get(ctx context.Context, w Source, path string, dest any) string {
	if ctx.Err() != nil {
		return "cancelled"
	}
	if s.err != nil {
		return "storage"
	}
	if !s.retry.IsZero() {
		return "quota_deferred"
	}
	if s.limited {
		if s.left <= 0 {
			return "workflow_budget"
		}
		s.left--
	}
	s.retry, s.err = s.budget.Reserve(ctx)
	if s.err != nil {
		return "storage"
	}
	if !s.retry.IsZero() {
		return "quota_deferred"
	}
	var r Result
	data, stop := fetchWithToken(ctx, s.client, s.base+"/repos/"+w.Repository+"/actions/"+path, &r, s.token)
	if stop {
		s.retry = time.Now().UTC().Add(time.Minute)
		if r.RetryAt != nil && r.RetryAt.After(s.retry) {
			s.retry = *r.RetryAt
		}
		s.err = s.budget.DeferUntil(ctx, s.retry)
	}
	if r.Error != "" {
		return r.Error
	}
	if json.Unmarshal(data, dest) != nil {
		return "invalid_response"
	}
	return ""
}

type runData struct {
	ID                 int64
	Repository         struct{ ID int64 }
	Workflow           int64  `json:"workflow_id"`
	Branch             string `json:"head_branch"`
	Path               string
	Attempt            int `json:"run_attempt"`
	Status, Conclusion string
	Started            *time.Time `json:"run_started_at"`
	Updated            time.Time  `json:"updated_at"`
}

func (r runData) valid(w Source) bool {
	return r.ID > 0 && r.Repository.ID == w.RepoID && r.Workflow == w.WorkflowID && r.Branch == w.Branch &&
		r.Path == ".github/workflows/"+w.File && r.Attempt > 0 && r.Attempt <= 2147483647 && !r.Updated.IsZero() && outcome(r.Status, r.Conclusion) != ""
}

func outcome(status, result string) string {
	if status == "" {
		return ""
	}
	if status != "completed" {
		return "incomplete"
	}
	switch result {
	case "", "failure", "success", "timed_out", "cancelled", "skipped":
		return result
	}
	return "other"
}

func (scan *Scan) gap(reason string) {
	if scan.Gap == "" {
		scan.Gap = reason
	}
}

const runPage = 5
const maxPages = 3

// ScanWorkflow starts with a recent sample. Subsequent scans page back to
// the previous complete head. Older saved runs get separate detail requests.
func (s *Scanner) ScanWorkflow(ctx context.Context, w Source, c Cursor) Scan {
	scan := Scan{Source: w}
	if !validSource(w) {
		scan.Gap = "source_mismatch"
		return scan
	}
	seen := map[int64]bool{}
	var runs []runData
	found := c.Checkpoint == 0
	total := -1
	for page := 1; page <= maxPages; page++ {
		var doc struct {
			Total *int      `json:"total_count"`
			Runs  []runData `json:"workflow_runs"`
		}
		path := fmt.Sprintf("workflows/%s/runs?branch=%s&per_page=%d&page=%d", w.File, w.Branch, runPage, page)
		if reason := s.get(ctx, w, path, &doc); reason != "" {
			scan.Gap = reason
			return scan
		}
		if doc.Runs == nil || doc.Total == nil || (total >= 0 && total != *doc.Total) || *doc.Total < 0 || len(doc.Runs) != min(runPage, max(0, *doc.Total-len(runs))) {
			scan.Gap = "partial_page"
			return scan
		}
		total = *doc.Total
		for _, r := range doc.Runs {
			if !r.valid(w) || seen[r.ID] {
				scan.Gap = "source_mismatch"
				return scan
			}
			seen[r.ID] = true
			if r.ID == c.Checkpoint {
				found = true
			}
			runs = append(runs, r)
		}
		if found || len(runs) >= *doc.Total {
			break
		}
	}
	if !found {
		scan.gap("missing_checkpoint")
	}
	if len(runs) > 0 {
		scan.Head = runs[0].ID
	}
	revisited := 0
	for _, id := range append(c.Pending, c.Revisit...) {
		if seen[id] {
			continue
		}
		if revisited >= 5 {
			scan.gap("revisit_limit")
			break
		}
		revisited++
		var r runData
		if reason := s.get(ctx, w, fmt.Sprintf("runs/%d", id), &r); reason != "" {
			scan.gap(reason)
			continue
		}
		if !r.valid(w) || r.ID != id {
			scan.gap("source_mismatch")
			continue
		}
		seen[id] = true
		runs = append(runs, r)
	}
	for _, r := range runs {
		scan.Checked = append(scan.Checked, r.ID)
		s.attempts(ctx, &scan, r, c.Known[r.ID])
	}
	return scan
}

func validSource(w Source) bool {
	for _, v := range Sources() {
		if v == w {
			return true
		}
	}
	return false
}

func (s *Scanner) attempts(ctx context.Context, scan *Scan, r runData, known int) {
	w := scan.Source
	if r.Attempt < known {
		scan.gap("stale_attempt")
		return
	}
	// Always keep the latest observation. Backfill up to three earlier attempts per scan.
	for n := known + 1; n <= r.Attempt; n++ {
		if n-known > 3 && n < r.Attempt {
			scan.gap("attempt_limit")
			n = r.Attempt
		}
		a := r
		if n != r.Attempt {
			path := fmt.Sprintf("runs/%d/attempts/%d", r.ID, n)
			if reason := s.get(ctx, w, path, &a); reason != "" {
				scan.gap(reason)
				continue
			}
			if !a.valid(w) || a.ID != r.ID || a.Attempt != n {
				scan.gap("source_mismatch")
				continue
			}
		}
		out := Attempt{RunID: r.ID, Number: n, Outcome: outcome(a.Status, a.Conclusion), Started: utc(a.Started), Updated: a.Updated.UTC(), Jobs: []Job{},
			Link: fmt.Sprintf("https://github.com/%s/actions/runs/%d/attempts/%d", w.Repository, r.ID, n)}
		out.Complete = out.Outcome != "incomplete"
		if failed(out.Outcome) && (out.Started == nil || out.Started.After(out.Updated)) {
			out.Complete = false
		}
		if !out.Complete {
			scan.gap("incomplete_run")
		}
		if failed(out.Outcome) {
			if reason := s.jobs(ctx, w, &out); reason != "" {
				scan.gap(reason)
				out.Complete = false
			}
		}
		scan.Attempts = append(scan.Attempts, out)
	}
}

func failed(result string) bool { return result == "failure" || result == "timed_out" }

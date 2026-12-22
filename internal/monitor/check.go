// Package monitor reads bounded public source data.
package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxBody = 2 << 20
const sampleSize = 20

type workflow struct {
	repo, branch, file string
	repoID, workflowID int64
}

var targets = []workflow{
	{"uttampandit/webhook-delivery-platform", "main", "verify.yml", 1441693348, 457711519},
	{"prometheus/prometheus", "main", "ci.yml", 6838921, 34174364},
	{"moby/moby", "master", "buildkit.yml", 7691631, 33573227},
	{"cilium/cilium", "main", "integration-test.yaml", 48109239, 44341635},
	{"helm/helm", "main", "e2e-registries.yml", 43723161, 391138467},
}

type Result struct {
	Source    string         `json:"source"`
	Link      string         `json:"link"`
	CheckedAt time.Time      `json:"checked_at"`
	Latest    *time.Time     `json:"latest_update,omitempty"`
	Counts    map[string]int `json:"counts,omitempty"`
	Error     string         `json:"error,omitempty"`
	RetryAt   *time.Time     `json:"retry_at,omitempty"`
}

func client() *http.Client {
	return &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Check has no user-controlled URLs, authentication or automatic retry path.
func Check(ctx context.Context) []Result {
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	c := client()
	defer c.CloseIdleConnections()
	return check(ctx, c, "https://www.githubstatus.com", "https://api.github.com")
}

func check(ctx context.Context, c *http.Client, statusBase, apiBase string) []Result {
	status := Result{Source: "GitHub Status", Link: "https://www.githubstatus.com/"}
	body, _ := fetch(ctx, c, statusBase+"/api/v2/incidents.json", &status)
	if status.Error == "" && !incidents(body, &status) {
		status.Error = "invalid_response"
	}
	results := []Result{status}
	var blocked bool
	for _, w := range targets {
		r := Result{Source: w.repo, Link: "https://github.com/" + w.repo + "/actions/workflows/" + w.file}
		if blocked {
			r.Error = "quota_deferred"
			r.CheckedAt = time.Now().UTC()
		} else {
			url := fmt.Sprintf("%s/repos/%s/actions/workflows/%s/runs?branch=%s&status=completed&per_page=%d", apiBase, w.repo, w.file, w.branch, sampleSize)
			body, blocked = fetch(ctx, c, url, &r)
			if r.Error == "" && !runs(body, w, &r) {
				r.Error = "invalid_response"
			}
		}
		results = append(results, r)
	}
	return results
}

// fetch returns true when further requests to this origin should stop.
// Never expose response text, redirect targets or underlying transport errors.
func fetch(ctx context.Context, c *http.Client, url string, r *Result) ([]byte, bool) {
	return fetchWithToken(ctx, c, url, r, "")
}

func fetchWithToken(ctx context.Context, c *http.Client, url string, r *Result, token string) ([]byte, bool) {
	defer func() { r.CheckedAt = time.Now().UTC() }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		r.Error = "request"
		return nil, false
	}
	req.Header.Set("User-Agent", "webhook-delivery-platform/monitor (+https://github.com/uttampandit/webhook-delivery-platform)")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		if req.URL.Scheme != "https" || req.URL.Host != "api.github.com" || req.URL.User != nil || !strings.HasPrefix(req.URL.Path, "/repos/") {
			r.Error = "request"
			return nil, false
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.Do(req)
	if err != nil {
		r.Error = "unavailable"
		if ctx.Err() != nil {
			r.Error = "cancelled"
		}
		return nil, false
	}
	defer res.Body.Close()
	// A 403 can signal a secondary limit even without Retry-After.
	stop := res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests ||
		res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != ""
	if stop {
		if retry := retryTime(res.Header, time.Now().UTC()); !retry.IsZero() {
			r.RetryAt = &retry
		}
	}
	if res.StatusCode != http.StatusOK {
		r.Error = fmt.Sprintf("http_%d", res.StatusCode)
		return nil, stop
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	switch {
	case err != nil:
		r.Error = "read_failed"
	case len(b) > maxBody:
		r.Error = "oversized"
	case !utf8.Valid(b):
		r.Error = "invalid_response"
	default:
		return b, stop
	}
	return nil, stop
}

func retryTime(h http.Header, now time.Time) time.Time {
	var retry time.Time
	raw := h.Get("Retry-After")
	if seconds, err := strconv.ParseUint(raw, 10, 32); err == nil {
		retry = now.Add(time.Duration(seconds) * time.Second)
	}
	if t, err := http.ParseTime(raw); err == nil {
		retry = t.UTC()
	}
	if sec, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && sec > 0 && sec <= 253402300799 {
		reset := time.Unix(sec, 0).UTC()
		if retry.IsZero() || (h.Get("X-RateLimit-Remaining") == "0" && reset.After(retry)) {
			return reset
		}
	}
	return retry
}

func incidents(body []byte, r *Result) bool {
	var feed struct {
		Page struct {
			Updated time.Time `json:"updated_at"`
		} `json:"page"`
		Incidents []struct {
			ID      string
			Status  string
			Updated time.Time `json:"updated_at"`
			Updates []struct {
				ID      string
				Updated time.Time `json:"updated_at"`
			} `json:"incident_updates"`
		} `json:"incidents"`
	}
	if json.Unmarshal(body, &feed) != nil || feed.Incidents == nil || feed.Page.Updated.IsZero() {
		return false
	}
	counts := map[string]int{"incidents": len(feed.Incidents), "updates": 0}
	for _, i := range feed.Incidents {
		if i.ID == "" || i.Status == "" || i.Updated.IsZero() || i.Updates == nil {
			return false
		}
		for _, u := range i.Updates {
			if u.ID == "" || u.Updated.IsZero() {
				return false
			}
		}
		counts["updates"] += len(i.Updates)
	}
	latest := feed.Page.Updated.UTC()
	r.Latest = &latest
	r.Counts = counts
	return true
}

func runs(body []byte, w workflow, r *Result) bool {
	var page struct {
		Runs []struct {
			ID                 int64
			Repository         struct{ ID int64 }
			WorkflowID         int64     `json:"workflow_id"`
			Branch             string    `json:"head_branch"`
			Attempt            int       `json:"run_attempt"`
			Updated            time.Time `json:"updated_at"`
			Status, Conclusion string
		} `json:"workflow_runs"`
	}
	if json.Unmarshal(body, &page) != nil || page.Runs == nil || len(page.Runs) > sampleSize {
		return false
	}
	counts := map[string]int{"sampled": len(page.Runs), "success": 0, "failure": 0, "timed_out": 0, "cancelled": 0, "other": 0, "reruns": 0}
	var latest time.Time
	for _, run := range page.Runs {
		if run.Repository.ID != w.repoID || run.WorkflowID != w.workflowID || run.Branch != w.branch {
			return false
		}
		if run.ID <= 0 || run.Attempt < 1 || run.Updated.IsZero() || run.Status != "completed" || run.Conclusion == "" {
			return false
		}
		if run.Attempt > 1 {
			counts["reruns"]++
		}
		switch run.Conclusion {
		case "success", "failure", "timed_out", "cancelled":
			counts[run.Conclusion]++
		default:
			counts["other"]++
		}
		if run.Updated.After(latest) {
			latest = run.Updated.UTC()
		}
	}
	if !latest.IsZero() {
		r.Latest = &latest
	}
	r.Counts = counts
	return true
}

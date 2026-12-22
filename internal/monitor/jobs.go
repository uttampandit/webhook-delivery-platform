package monitor

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type timing struct {
	Status, Conclusion string
	Name               string
	Started            *time.Time `json:"started_at"`
	Finished           *time.Time `json:"completed_at"`
}
type jobData struct {
	timing
	ID      int64
	Run     int64 `json:"run_id"`
	Attempt int   `json:"run_attempt"`
	Steps   []struct {
		timing
		Number int
	}
}

// Never persist arbitrary provider text, including expanded matrix values.
func label(name string) string {
	switch strings.ToLower(name) {
	case "release checks":
		return "release checks"
	case "run the release suite with isolated postgresql":
		return "release suite"
	case "set up job":
		return "setup"
	case "test", "run tests", "go test", "run make test":
		return "test"
	case "build", "run make build":
		return "build"
	case "checkout source code", "checkout", "checkout code", "checkout repository":
		return "checkout"
	case "run end-to-end tests":
		return "registry tests"
	case "ghcr", "docker hub", "quay", "gitlab":
		return strings.ToLower(name)
	}
	if strings.HasPrefix(strings.ToLower(name), "run actions/checkout@") {
		return "checkout"
	}
	return "other"
}

const jobPage = 30

func (s *Scanner) jobs(ctx context.Context, w Source, a *Attempt) string {
	seen := map[int64]bool{}
	total := -1
	missing := false
	failure := false
	for page := 1; page <= maxPages; page++ {
		var doc struct {
			Total *int `json:"total_count"`
			Jobs  []jobData
		}
		path := fmt.Sprintf("runs/%d/attempts/%d/jobs?per_page=%d&page=%d", a.RunID, a.Number, jobPage, page)
		if reason := s.get(ctx, w, path, &doc); reason != "" {
			return reason
		}
		if doc.Total == nil || *doc.Total < 0 || doc.Jobs == nil || (total >= 0 && total != *doc.Total) || len(doc.Jobs) != min(jobPage, *doc.Total-len(seen)) {
			return "partial_jobs"
		}
		total = *doc.Total
		for _, j := range doc.Jobs {
			if j.ID <= 0 || seen[j.ID] || j.Run != a.RunID || j.Attempt != a.Number {
				return "job_mismatch"
			}
			seen[j.ID] = true
			result := outcome(j.Status, j.Conclusion)
			if result == "" || result == "incomplete" {
				return "partial_jobs"
			}
			job := Job{ID: j.ID, Outcome: result, Label: label(j.Name), Started: utc(j.Started), Finished: utc(j.Finished), FailedSteps: []Step{},
				Link: fmt.Sprintf("https://github.com/%s/actions/runs/%d/job/%d", w.Repository, a.RunID, j.ID)}
			numbers := map[int]bool{}
			for _, step := range j.Steps {
				if step.Number <= 0 || numbers[step.Number] {
					return "invalid_steps"
				}
				numbers[step.Number] = true
				state := outcome(step.Status, step.Conclusion)
				if state == "" || state == "incomplete" {
					missing = true
				}
				if !failed(state) {
					continue
				}
				if step.Started == nil || step.Finished == nil || step.Finished.Before(*step.Started) {
					missing = true
				}
				job.FailedSteps = append(job.FailedSteps, Step{step.Number, label(step.Name), state, utc(step.Started), utc(step.Finished)})
			}
			if failed(result) {
				failure = true
				if len(job.FailedSteps) == 0 || j.Started == nil || j.Finished == nil || j.Finished.Before(*j.Started) {
					missing = true
				}
			}
			a.Jobs = append(a.Jobs, job)
		}
		if len(seen) == total {
			if missing || !failure {
				return "missing_steps"
			}
			return ""
		}
	}
	return "job_page_limit"
}

package monitor

import (
	"fmt"
	"slices"
	"time"
)

const Rules = "ci-overlap-v2"
const GitOperations = "8l4ygp009s5s"
const Packages = "st3j38cctv9l"

type Health struct {
	LastComplete *time.Time
	Gap          string
}

func (h Health) State(now time.Time, ttl time.Duration) string {
	if h.Gap != "" {
		return "partial"
	}
	if h.LastComplete == nil {
		return "waiting"
	}
	if now.Sub(*h.LastComplete) > ttl || now.Before(*h.LastComplete) {
		return "stale"
	}
	return "fresh"
}

type Impact struct {
	Provider, ID, Title, Link, State string
	Components                       []string
	Started, Resolved                *time.Time
	Published, Modified              time.Time
	Updates                          []Notice
}
type Notice struct {
	ID, Summary string
	Modified    time.Time
}
type Window struct {
	JobID                     int64
	Step                      int
	Label, Timing, Dependency string
	Start, End                time.Time
}
type Evidence struct {
	Window                           Window
	Incident                         Impact
	Start, End                       time.Time
	Seconds                          float64
	Approximate, Retrospective, Open bool
	Assessment, Reason               string
}
type Report struct {
	Providers                                          map[Provider]string
	Rules, Repository, Branch, Workflow, Outcome, Link string
	RunID                                              int64
	Attempt                                            int
	CI, Status                                         Health
	CIState, StatusState                               string
	LatestAttempt                                      int
	LatestOutcome                                      string
	OtherRepositories                                  int
	Assessment, Reason                                 string
	Windows                                            []Window
	Evidence                                           []Evidence
}

func dependency(w Source, job, step string) string {
	if !validSource(w) {
		return ""
	}
	if step == "checkout" {
		return "GitHub Git Operations"
	}
	switch w.File {
	case "e2e-registries.yml":
		if step != "registry tests" {
			return ""
		}
		switch job {
		case "ghcr":
			return "GitHub Packages"
		case "docker hub":
			return "Docker Hub"
		case "quay", "gitlab":
			return job
		}
	case "buildkit.yml", "ci.yml", "integration-test.yaml":
		if step == "test" {
			return "test"
		}
	}
	return ""
}

func windows(w Source, a Attempt) []Window {
	var result []Window
	add := func(j Job, s Step) {
		v := Window{JobID: j.ID, Step: s.Number, Label: s.Label, Dependency: dependency(w, j.Label, s.Label)}
		if v.Label == "" {
			v.Label = j.Label
		}
		for _, t := range []struct {
			name       string
			start, end *time.Time
		}{{"step", s.Started, s.Finished}, {"job", j.Started, j.Finished}, {"run", a.Started, &a.Updated}} {
			if t.start != nil && t.end != nil && t.start.Before(*t.end) {
				v.Timing = t.name
				v.Start = t.start.UTC()
				v.End = t.end.UTC()
				result = append(result, v)
				return
			}
		}
	}
	for _, j := range a.Jobs {
		if !failed(j.Outcome) {
			continue
		}
		if len(j.FailedSteps) == 0 {
			add(j, Step{})
		}
		for _, s := range j.FailedSteps {
			if failed(s.Outcome) {
				add(j, s)
			}
		}
	}
	if len(result) == 0 {
		add(Job{}, Step{})
	}
	return result
}

func overlap(v Window, i Impact, observed time.Time) (Evidence, bool) {
	e := Evidence{Window: v, Incident: i, Start: i.Published, End: observed, Approximate: i.Started == nil, Open: i.Resolved == nil}
	if i.Started != nil {
		e.Start = *i.Started
	}
	if i.Resolved != nil {
		e.End = *i.Resolved
	} else if i.State == "resolved" || i.State == "postmortem" {
		return e, false
	}
	start, end := v.Start, v.End
	if start.Before(e.Start) {
		start = e.Start
	}
	if end.After(e.End) {
		end = e.End
	}
	if !start.Before(end) {
		return e, false
	}
	e.Seconds = end.Sub(start).Seconds()
	e.Retrospective = i.Published.After(v.End)
	e.Assessment = "possible"
	switch {
	case i.Provider == string(Cloudflare):
		e.Assessment = "context"
		e.Reason = "No Cloudflare dependency is configured for this workflow."
	case i.Provider == string(Docker) && v.Dependency != "Docker Hub":
		e.Assessment = "unrelated"
		e.Reason = "This step has no explicit Docker Hub dependency."
	case v.Dependency == "Docker Hub" && i.Provider != string(Docker):
		e.Assessment = "unrelated"
		e.Reason = "This registry step targets Docker Hub."
	case v.Dependency == "":
		e.Reason = "The step does not identify a specific dependency."
	case v.Dependency == "test":
		e.Assessment = "unrelated"
		e.Reason = "A test failure alone does not identify an infrastructure dependency."
	default:
		component := map[string]string{"GitHub Git Operations": "github/" + GitOperations, "GitHub Packages": "github/" + Packages, "Docker Hub": "docker/" + DockerRegistry}[v.Dependency]
		switch {
		case component == "" || !slices.ContainsFunc(i.Components, func(id string) bool { return i.Provider+"/"+id == component }) && len(i.Components) > 0:
			e.Assessment = "unrelated"
			e.Reason = "The affected component differs from the mapped dependency."
		case len(i.Components) == 0:
			e.Reason = "The provider did not identify affected components."
		case v.Timing != "step" || e.Approximate:
			e.Reason = "The impact or step interval is approximate."
		default:
			e.Assessment = "relevant"
			e.Reason = "The failed step used the affected component during the reported impact."
		}
	}
	return e, true
}

// Explain compares half-open intervals. The result describes evidence, never causation.
func Explain(now time.Time, w Source, a Attempt, ci, status Health, incidents []Impact) Report {
	return ExplainProviders(now, w, a, ci, map[Provider]Health{GitHub: status}, incidents)
}

func ExplainProviders(now time.Time, w Source, a Attempt, ci Health, health map[Provider]Health, incidents []Impact) Report {
	status := health[GitHub]
	r := Report{Rules: Rules, Repository: w.Repository, Workflow: w.File, Branch: w.Branch, RunID: a.RunID, Attempt: a.Number,
		Outcome: a.Outcome, Link: fmt.Sprintf("https://github.com/%s/actions/runs/%d/attempts/%d", w.Repository, a.RunID, a.Number),
		CI: ci, Status: status, CIState: ci.State(now, FreshFor), StatusState: status.State(now, FreshFor),
		Windows: windows(w, a), Evidence: []Evidence{}}
	r.Assessment = "no match"
	r.Reason = "No matching report in the observed window. Inspect the failed step."
	r.Providers = map[Provider]string{}
	for _, p := range []Provider{GitHub, Docker, Cloudflare} {
		r.Providers[p] = health[p].State(now, FreshFor)
	}
	uncertain := !a.Complete || r.CIState != "fresh" || len(r.Windows) == 0 || !validSource(w)
	if len(r.Windows) > 40 {
		uncertain = true
		r.Windows = r.Windows[:40]
	}
	for _, v := range r.Windows {
		source := GitHub
		if v.Dependency == "Docker Hub" {
			source = Docker
		}
		if r.Providers[source] != "fresh" || health[source].LastComplete == nil || v.End.After(*health[source].LastComplete) {
			uncertain = true
		}
		for _, i := range incidents {
			h := health[Provider(i.Provider)]
			var observed time.Time
			if h.LastComplete != nil {
				observed = *h.LastComplete
			}
			e, ok := overlap(v, i, observed)
			if !ok {
				continue
			}
			if Provider(i.Provider) != source && e.Assessment == "possible" {
				e.Assessment = "context"
			}
			if !failed(a.Outcome) {
				e.Assessment = "context"
				e.Reason = "This attempt did not fail."
			}
			if len(r.Evidence) >= 40 {
				uncertain = true
				break
			}
			r.Evidence = append(r.Evidence, e)
			if e.Assessment == "relevant" || e.Assessment == "possible" && r.Assessment == "no match" {
				r.Assessment = e.Assessment
				r.Reason = e.Reason
			}
		}
	}
	if !failed(a.Outcome) {
		r.Assessment = "context"
		r.Reason = "No failed or timed-out attempt to investigate."
	} else if uncertain {
		r.Assessment = "insufficient data"
		r.Reason = "Check source freshness, coverage and failed-step timing before drawing conclusions."
		for n := range r.Evidence {
			if r.Evidence[n].Assessment == "relevant" {
				r.Evidence[n].Assessment = "possible"
				r.Evidence[n].Reason = r.Reason
			}
		}
	}
	return r
}

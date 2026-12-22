package monitor

import (
	"testing"
	"time"
)

func TestMatchMatrix(t *testing.T) {
	start := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	now := end.Add(time.Minute)
	offset := start.In(time.FixedZone("IST", 19800))
	h := Health{LastComplete: &now}
	for _, tc := range []struct{ name, step, component, want string }{
		{"exact", "checkout", GitOperations, "relevant"},
		{"touch", "checkout", GitOperations, "no match"},
		{"stale", "checkout", GitOperations, "insufficient data"},
		{"missing component", "checkout", "", "possible"},
		{"different", "checkout", Packages, "no match"},
		{"opaque", "release suite", GitOperations, "possible"},
		{"open", "checkout", GitOperations, "relevant"},
		{"late", "checkout", GitOperations, "relevant"},
		{"passed", "checkout", GitOperations, "context"},
		{"isolated test", "test", GitOperations, "no match"},
		{"fallback", "checkout", GitOperations, "possible"},
		{"two providers", "checkout", GitOperations, "relevant"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := Attempt{RunID: 5, Number: 1, Started: &start, Updated: end, Complete: true, Outcome: "failure", Jobs: []Job{{ID: 1, Outcome: "failure", Started: &start, Finished: &end, FailedSteps: []Step{{Number: 2, Label: tc.step, Outcome: "failure", Started: &offset, Finished: &end}}}}}
			status := h
			i := Impact{Provider: "github", Started: &start, Resolved: &end, Published: start}
			if tc.component != "" {
				i.Components = []string{tc.component}
			}
			var extra []Impact
			switch tc.name {
			case "touch":
				i.Started = &end
				i.Resolved = &now
			case "stale":
				old := now.Add(-time.Hour)
				status.LastComplete = &old
			case "open":
				i.Resolved = nil
			case "late":
				i.Published = now
			case "passed":
				a.Outcome = "success"
				a.Jobs = nil
			case "fallback":
				a.Jobs[0].FailedSteps[0].Started = nil
			case "two providers":
				other := i
				other.Provider = "docker"
				extra = append(extra, other)
			}
			r := Explain(now, Sources()[2], a, h, status, append([]Impact{i}, extra...))
			if r.Assessment != tc.want {
				t.Fatal(r)
			}
			if tc.name == "exact" && r.Evidence[0].Seconds != 60 || tc.name == "late" && !r.Evidence[0].Retrospective || tc.name == "two providers" && r.Evidence[1].Assessment != "unrelated" || tc.name == "fallback" && r.Windows[0].Timing != "job" {
				t.Fatal(r)
			}
		})
	}
}

// This interval and component assignment are hypothetical.
func TestHypotheticalRegistry(t *testing.T) {
	w := Sources()[4]
	for job, want := range map[string]string{"docker hub": "relevant", "ghcr": "unrelated", "gitlab": "unrelated", "quay": "unrelated"} {
		start := time.Now()
		end := start.Add(time.Minute)
		e, ok := overlap(Window{Dependency: dependency(w, job, "registry tests"), Timing: "step", Start: start, End: end}, Impact{Provider: "docker", Components: []string{DockerRegistry}, Started: &start, Resolved: &end}, end)
		if !ok || e.Assessment != want {
			t.Fatal(job, e)
		}
	}
}

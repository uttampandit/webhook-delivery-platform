package main

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/api"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

// Use only normalized public fields. Never serialize the stored report, its
// provider prose, credentials, internal gap reasons or job payloads directly.
func publicEvidence(w monitor.Source, id int64, attempt int, raw []byte) string {
	var r monitor.Report
	if len(raw) > 1<<20 || json.Unmarshal(raw, &r) != nil || r.RunID != id || r.Attempt != attempt || r.Repository != w.Repository {
		return ""
	}
	compact := func(s string) string {
		if len(s) > 160 {
			return "Unavailable"
		}
		return s
	}
	window := func(v monitor.Window) monitor.Window {
		v.Label = compact(v.Label)
		v.Timing = compact(v.Timing)
		v.Dependency = compact(v.Dependency)
		return v
	}
	out := monitor.Report{RunID: id, Attempt: attempt, Link: runURL(w, id, attempt), Rules: compact(r.Rules), Outcome: compact(r.Outcome),
		Assessment: compact(r.Assessment), Reason: compact(r.Reason), LatestAttempt: r.LatestAttempt, LatestOutcome: compact(r.LatestOutcome),
		OtherRepositories: r.OtherRepositories, Windows: []monitor.Window{}, Evidence: []monitor.Evidence{}}
	for _, v := range r.Windows[:min(5, len(r.Windows))] {
		out.Windows = append(out.Windows, window(v))
	}
	for _, e := range r.Evidence[:min(5, len(r.Evidence))] {
		i := e.Incident
		p := monitor.Provider(i.Provider)
		link := p.Link(i.ID)
		if link == "" {
			continue
		}
		component := "Component unspecified"
		for _, c := range i.Components {
			if label := map[string]string{"github/" + monitor.GitOperations: "Git operations", "github/" + monitor.Packages: "GitHub Packages", "docker/" + monitor.DockerRegistry: "Docker registry"}[i.Provider+"/"+c]; label != "" {
				component = label
				break
			}
			component = "Other reported component"
		}
		e.Incident = monitor.Impact{Provider: i.Provider, ID: i.ID, Link: link, Title: component, Updates: []monitor.Notice{}}
		e.Window = window(e.Window)
		e.Assessment = compact(e.Assessment)
		e.Reason = compact(e.Reason)
		out.Evidence = append(out.Evidence, e)
	}
	data, _ := json.Marshal(out)
	return string(data)
}

func drillRules(raw []byte) (string, error) {
	var cases map[string][]struct {
		Code, Outcome string
		No            int       `json:"attempt_no"`
		Status        *int      `json:"http_status"`
		Finished      time.Time `json:"finished_at"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		return "", err
	}
	result := map[string]json.RawMessage{}
	for name, rows := range cases {
		var attempts []store.IncidentAttempt
		for _, r := range rows {
			cause := r.Outcome
			if cause == "http_failure" && r.Status != nil {
				cause = fmt.Sprintf("http_%d", *r.Status)
			}
			attempts = append(attempts, store.IncidentAttempt{EventID: name, AttemptID: fmt.Sprintf("%s-%s-%d", name, r.Code, r.No), Destination: r.Code, AttemptNo: r.No, Cause: cause, FinishedAt: r.Finished, HTTPStatus: r.Status})
		}
		result[name] = api.RecordedFindings(attempts)
	}
	data, err := json.Marshal(result)
	return string(data), err
}

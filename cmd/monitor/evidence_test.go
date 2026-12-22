package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
)

func TestPublicRulesAndEvidence(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/hosted/drill.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := drillRules(raw)
	if err != nil || !strings.Contains(rules, "replay-fulfillment-6") || !strings.Contains(rules, "could not confirm") {
		t.Fatal(err)
	}
	w := monitor.Sources()[0]
	r := monitor.Report{Repository: w.Repository, RunID: 123, Attempt: 1, LatestAttempt: 2, LatestOutcome: "success", CI: monitor.Health{Gap: "private"}, Windows: []monitor.Window{{Label: "<script>"}}}
	for _, p := range []string{"github", "docker", "unknown"} {
		r.Evidence = append(r.Evidence, monitor.Evidence{Incident: monitor.Impact{ID: "example12345", Provider: p, Title: "private", Link: "https://private.invalid"}})
	}
	src, _ := json.Marshal(r)
	result := publicEvidence(w, 123, 1, src)
	if strings.Contains(result, "private") || strings.Contains(result, "<script>") || strings.Count(result, "Component unspecified") != 2 || !strings.Contains(result, "githubstatus.com") || !strings.Contains(result, "dockerstatus.com") || publicEvidence(w, 123, 2, src) != "" {
		t.Fatal(result)
	}
	var d dashboard
	d.data.Store(&snapshot{Findings: []sourceRow{{Name: w.Repository, Detail: result}}})
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(rec.Body.String(), "data-report=") || strings.Contains(rec.Body.String(), "<script>") {
		t.Fatal("unsafe or missing detail")
	}
}

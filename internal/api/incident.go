package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

type incidentModel interface {
	explain(context.Context, []store.IncidentAttempt) ([]incidentFinding, bool)
	source() string
}

type incidentFinding struct {
	Text     string                `json:"text"`
	Evidence []incidentAttemptLink `json:"evidence"`
}

type incidentAttemptLink struct {
	EventID     string    `json:"event_id"`
	AttemptID   string    `json:"attempt_id"`
	Destination string    `json:"destination"`
	AttemptNo   int       `json:"attempt_no"`
	Cause       string    `json:"cause"`
	FinishedAt  time.Time `json:"finished_at"`
}

type incidentExplanation struct {
	Source      string            `json:"source"`
	SampledAt   time.Time         `json:"sampled_at"`
	SampleSize  int               `json:"sample_size"`
	Findings    []incidentFinding `json:"findings"`
	Uncertainty string            `json:"uncertainty"`
}

func (server *Server) explainIncident(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 || r.URL.RawQuery != "" {
		writeError(w, r, codeInvalidRequest)
		return
	}
	if server.repository == nil {
		writeError(w, r, codeDependencyUnavailable)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, r, codeInternalError)
		return
	}
	timeout := 9 * time.Second
	if server.incidentModel != nil && server.incidentModel.source() == "ollama" {
		timeout = 27 * time.Second
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(29 * time.Second))
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	dbTimeout := server.settings.DBStatementTimeout()
	if dbTimeout <= 0 {
		dbTimeout = 3 * time.Second
	}
	dbCtx, cancelDB := context.WithTimeout(ctx, dbTimeout)
	evidence, err := server.repository.ReadIncidentEvidence(dbCtx, principal.TenantID)
	cancelDB()
	if err != nil {
		writeError(w, r, codeDependencyUnavailable)
		return
	}

	result := summarizeIncident(evidence)
	if server.incidentModel != nil && len(evidence.Attempts) > 0 {
		if findings, ok := server.incidentModel.explain(ctx, evidence.Attempts); ok {
			result.Source = server.incidentModel.source()
			result.Findings = findings
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(result)
}

func summarizeIncident(evidence store.IncidentEvidence) incidentExplanation {
	return incidentExplanation{
		Source: "rules", SampledAt: evidence.SampledAt, SampleSize: len(evidence.Attempts),
		Findings:    summarizeIncidentAttempts(evidence.Attempts, "sampled"),
		Uncertainty: "Sender evidence alone cannot establish whether a receiver applied an operation. For an unconfirmed attempt, the receiver outcome is unknown.",
	}
}

func summarizeIncidentAttempts(attempts []store.IncidentAttempt, countLabel string) []incidentFinding {
	findings := make([]incidentFinding, 0)
	groups := make(map[[2]string]int)
	for _, attempt := range attempts {
		key := [2]string{attempt.Destination, attempt.Cause}
		index, present := groups[key]
		if !present {
			index = len(findings)
			groups[key] = index
			findings = append(findings, incidentFinding{})
		}
		finding := &findings[index]
		finding.Evidence = append(finding.Evidence, linkToAttempt(attempt))
		finding.Text = describeIncidentOutcome(attempt.Destination, attempt.Cause, len(finding.Evidence), countLabel)
	}
	sort.SliceStable(findings, func(i, j int) bool {
		return findings[i].Evidence[0].Cause != "acknowledged" && findings[j].Evidence[0].Cause == "acknowledged"
	})
	return findings
}

func linkToAttempt(attempt store.IncidentAttempt) incidentAttemptLink {
	return incidentAttemptLink{
		EventID: attempt.EventID, AttemptID: attempt.AttemptID, Destination: attempt.Destination,
		AttemptNo: attempt.AttemptNo, Cause: attempt.Cause, FinishedAt: attempt.FinishedAt,
	}
}

func describeIncidentOutcome(destination, cause string, count int, scope string) string {
	if destination == "fulfillment" {
		destination = "Fulfillment"
	} else if destination == "notification" {
		destination = "Notification"
	}
	attempts := fmt.Sprintf("%d %s attempt", count, scope)
	if count != 1 {
		attempts += "s"
	}
	switch cause {
	case "http_429":
		return fmt.Sprintf("%s returned HTTP 429 (rate limiting) on %s.", destination, attempts)
	case "http_503":
		return fmt.Sprintf("%s returned HTTP 503 (service unavailability) on %s.", destination, attempts)
	case "unconfirmed_lease_expired":
		return fmt.Sprintf("The worker lease expired for %s to %s. A worker interruption is possible.", attempts, destination)
	case "unconfirmed_timeout":
		return fmt.Sprintf("The sender timed out on %s to %s. A delayed or lost response is possible.", attempts, destination)
	case "unconfirmed":
		return fmt.Sprintf("The sender could not confirm %s to %s.", attempts, destination)
	case "local_failure":
		return fmt.Sprintf("The sender recorded a local failure on %s to %s.", attempts, destination)
	case "acknowledged":
		return fmt.Sprintf("%s acknowledged %s.", destination, attempts)
	default:
		return fmt.Sprintf("%s returned HTTP %s on %s.", destination, strings.TrimPrefix(cause, "http_"), attempts)
	}
}

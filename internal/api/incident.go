package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
		Findings:    summarizeIncidentAttempts(evidence.Attempts, "in sample"),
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
		finding.Text = fmt.Sprintf("%s · %d %s. %s", attempt.Destination, len(finding.Evidence), countLabel, describeCause(attempt.Cause))
	}
	return findings
}

func linkToAttempt(attempt store.IncidentAttempt) incidentAttemptLink {
	return incidentAttemptLink{
		EventID: attempt.EventID, AttemptID: attempt.AttemptID, Destination: attempt.Destination,
		AttemptNo: attempt.AttemptNo, Cause: attempt.Cause, FinishedAt: attempt.FinishedAt,
	}
}

func describeCause(cause string) string {
	switch cause {
	case "http_429":
		return "The receiver returned HTTP 429, indicating rate limiting."
	case "http_503":
		return "The receiver returned HTTP 503, indicating service unavailability."
	case "unconfirmed_lease_expired":
		return "A worker lease expired before the sender recorded a result. A worker interruption is possible."
	case "unconfirmed_timeout":
		return "The sender timed out before confirming delivery. A delayed or lost response is possible."
	case "unconfirmed":
		return "The sender could not confirm this attempt."
	case "local_failure":
		return "The sender recorded a local failure."
	case "acknowledged":
		return "The sender received a successful HTTP acknowledgment."
	default:
		return "The receiver returned HTTP " + strings.TrimPrefix(cause, "http_") + "."
	}
}

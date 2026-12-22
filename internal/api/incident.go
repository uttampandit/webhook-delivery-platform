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
	DeliveryStatus string    `json:"delivery_status,omitempty"`
	EventID        string    `json:"event_id"`
	AttemptID      string    `json:"attempt_id"`
	Destination    string    `json:"destination"`
	AttemptNo      int       `json:"attempt_no"`
	Cause          string    `json:"cause"`
	FinishedAt     time.Time `json:"finished_at"`
	HTTPStatus     *int      `json:"-"`
}

type incidentExplanation struct {
	Source      string            `json:"source"`
	SampledAt   time.Time         `json:"sampled_at"`
	SampleSize  int               `json:"sample_size"`
	Findings    []incidentFinding `json:"findings"`
	Uncertainty string            `json:"uncertainty"`
}

func (server *Server) explainIncident(w http.ResponseWriter, r *http.Request) {
	seconds, valid := activityWindow(r.URL.RawQuery)
	if r.ContentLength != 0 || !valid {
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
		timeout = ollamaIncidentTimeout + 3*time.Second
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + 2*time.Second))
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	dbTimeout := server.settings.DBStatementTimeout()
	if dbTimeout <= 0 {
		dbTimeout = 3 * time.Second
	}
	dbCtx, cancelDB := context.WithTimeout(ctx, dbTimeout)
	evidence, err := server.repository.ReadIncidentEvidence(dbCtx, principal.TenantID, seconds)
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
		Findings:    summarizeIncidentAttempts(evidence.Attempts),
		Uncertainty: "The sender’s records show which requests received a response. For unconfirmed attempts, the outcome at the receiver is unknown.",
	}
}

func summarizeIncidentAttempts(attempts []store.IncidentAttempt) []incidentFinding {
	type outcomeGroup struct {
		destination string
		cause       string
		attempts    []store.IncidentAttempt
	}
	groups := make([]outcomeGroup, 0)
	positions := make(map[[2]string]int)
	affected := make(map[string]bool)
	lastFailure := make(map[[2]string]store.IncidentAttempt)
	for _, attempt := range attempts {
		key := [2]string{attempt.Destination, attempt.Cause}
		index, found := positions[key]
		if !found {
			index = len(groups)
			positions[key] = index
			groups = append(groups, outcomeGroup{destination: attempt.Destination, cause: attempt.Cause})
		}
		groups[index].attempts = append(groups[index].attempts, attempt)
		if attempt.Cause != "acknowledged" {
			affected[attempt.Destination] = true
			delivery := [2]string{attempt.Destination, attempt.EventID}
			if previous := lastFailure[delivery]; previous.AttemptNo < attempt.AttemptNo {
				lastFailure[delivery] = attempt
			}
		}
	}
	// Tell the story in order: failure, independent destination, then recovery.
	rank := func(group outcomeGroup) int {
		if group.cause != "acknowledged" {
			return 0
		}
		if !affected[group.destination] {
			return 1
		}
		return 2
	}
	sort.SliceStable(groups, func(i, j int) bool { return rank(groups[i]) < rank(groups[j]) })
	findings := make([]incidentFinding, 0, len(groups))
	for _, group := range groups {
		finding := incidentFinding{Text: describeIncidentOutcome(group.destination, group.cause, len(group.attempts))}
		if group.cause == "acknowledged" && affected[group.destination] {
			finding = describeIncidentRecovery(finding, group.destination, group.attempts, lastFailure)
		}
		seen := make(map[string]bool)
		for _, link := range finding.Evidence {
			seen[link.AttemptID] = true
		}
		for _, attempt := range group.attempts {
			if !seen[attempt.AttemptID] {
				finding.Evidence = append(finding.Evidence, linkToAttempt(attempt))
			}
		}
		findings = append(findings, finding)
	}
	return findings
}

func describeIncidentRecovery(finding incidentFinding, destination string, acknowledgments []store.IncidentAttempt, failures map[[2]string]store.IncidentAttempt) incidentFinding {
	recovered := make(map[string]bool)
	for _, acknowledgment := range acknowledgments {
		failure, found := failures[[2]string{destination, acknowledgment.EventID}]
		if !found || recovered[acknowledgment.EventID] || !isLaterAcknowledgment(failure, acknowledgment) {
			continue
		}
		recovered[acknowledgment.EventID] = true
		finding.Evidence = append(finding.Evidence, linkToAttempt(failure), linkToAttempt(acknowledgment))
	}
	if len(recovered) == 1 {
		finding.Text = fmt.Sprintf("%s acknowledged a later attempt for one of the affected deliveries.", incidentDestinationName(destination))
	} else if len(recovered) > 1 {
		finding.Text = fmt.Sprintf("%s acknowledged later attempts for %d of the affected deliveries.", incidentDestinationName(destination), len(recovered))
	}
	return finding
}

func isLaterAcknowledgment(failure, acknowledgment store.IncidentAttempt) bool {
	return acknowledgment.Cause == "acknowledged" &&
		acknowledgment.AttemptNo > failure.AttemptNo && acknowledgment.FinishedAt.After(failure.FinishedAt)
}

func linkToAttempt(attempt store.IncidentAttempt) incidentAttemptLink {
	return incidentAttemptLink{
		DeliveryStatus: attempt.DeliveryStatus, EventID: attempt.EventID, AttemptID: attempt.AttemptID, Destination: attempt.Destination,
		AttemptNo: attempt.AttemptNo, Cause: attempt.Cause, FinishedAt: attempt.FinishedAt, HTTPStatus: attempt.HTTPStatus,
	}
}

func incidentDestinationName(destination string) string {
	switch destination {
	case "fulfillment":
		return "Fulfillment"
	case "notification":
		return "Notification"
	default:
		return destination
	}
}

func describeIncidentOutcome(destination, cause string, count int) string {
	destination = incidentDestinationName(destination)
	attempts := fmt.Sprintf("%d attempts", count)
	if count == 1 {
		attempts = "one attempt"
	}
	switch cause {
	case "http_429":
		return fmt.Sprintf("%s returned HTTP 429 on %s, which points to rate limiting.", destination, attempts)
	case "http_503":
		return fmt.Sprintf("%s reported being temporarily unavailable on %s (HTTP 503).", destination, attempts)
	case "unconfirmed_lease_expired":
		return fmt.Sprintf("The worker’s lease expired before it could record the outcome of %s to %s. A worker interruption is possible.", attempts, destination)
	case "unconfirmed_timeout":
		return fmt.Sprintf("The sender waited for a response from %s and timed out on %s. A delayed or lost response is possible.", destination, attempts)
	case "unconfirmed":
		return fmt.Sprintf("The sender could not confirm what happened on %s to %s.", attempts, destination)
	case "local_failure":
		return fmt.Sprintf("The sender hit a local error on %s to %s.", attempts, destination)
	case "acknowledged":
		return fmt.Sprintf("%s responded successfully on %s in the same window.", destination, attempts)
	default:
		return fmt.Sprintf("%s responded with HTTP %s on %s.", destination, strings.TrimPrefix(cause, "http_"), attempts)
	}
}

// RecordedFindings runs the same deterministic rules without consulting a model.
func RecordedFindings(attempts []store.IncidentAttempt) json.RawMessage {
	data, _ := json.Marshal(summarizeIncidentAttempts(attempts))
	return data
}

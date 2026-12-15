package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

const incidentResponseLimit = 32 << 10

const incidentInstructions = `Explain the likely incident patterns in this bounded sample of a webhook sender's completed attempts.
Use only the supplied evidence. Give one to three short findings. Cite up to six distinct sample numbers for each finding.
Samples with the same event_sample refer to the same event. Compare destinations or attempts over time when supported.
Treat counts as sample counts. Failures and acknowledgments have separate sample limits per destination.
HTTP 429 is consistent with rate limiting. HTTP 503 indicates reported service unavailability, with an unknown underlying cause.
Lease expiry is consistent with a worker interruption but does not establish worker death.
A timeout or other unconfirmed result does not establish what the receiver did. An acknowledgment establishes only a successful HTTP response.
Do not state whether the receiver applied an operation. Do not suggest replay or any other change.`

var incidentOutputSchema = json.RawMessage(`{
	"type": "object", "additionalProperties": false, "required": ["findings"],
	"properties": {"findings": {"type": "array", "items": {
		"type": "object", "additionalProperties": false, "required": ["text", "samples"],
		"properties": {"text": {"type": "string"}, "samples": {"type": "array", "items": {"type": "integer"}}}
	}}}
}`)

func marshalIncidentObservations(attempts []store.IncidentAttempt, forOllama bool) ([]byte, bool) {
	// Explicitly allowlist provider input. Sample numbers remain local aliases;
	// event IDs, attempt IDs, payloads, URLs and raw errors stay in the app.
	type observation struct {
		Sample      int    `json:"sample"`
		EventSample int    `json:"event_sample"`
		Destination string `json:"destination"`
		Cause       string `json:"cause"`
		FinishedAt  string `json:"finished_at,omitempty"`
	}
	samples := make([]observation, 0, len(attempts))
	events := make(map[string]int)
	for index, attempt := range attempts {
		if attempt.Destination != "fulfillment" && attempt.Destination != "notification" {
			return nil, false
		}
		eventSample, exists := events[attempt.EventID]
		if !exists {
			eventSample = len(events) + 1
			events[attempt.EventID] = eventSample
		}
		sample := observation{Sample: index + 1, EventSample: eventSample, Destination: attempt.Destination, Cause: attempt.Cause}
		if forOllama {
			sample.Cause = describeOllamaObservation(attempt)
		} else {
			sample.FinishedAt = attempt.FinishedAt.UTC().Format(time.RFC3339)
		}
		samples = append(samples, sample)
	}
	evidence, err := json.Marshal(samples)
	return evidence, err == nil

}

func requestIncidentModel(ctx context.Context, client *http.Client, endpoint, key string, body []byte) ([]byte, bool) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false
	}
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, incidentResponseLimit+1))
	if err != nil || len(raw) > incidentResponseLimit {
		return nil, false
	}
	return raw, true
}

func validateIncidentFindings(text string, attempts []store.IncidentAttempt) ([]incidentFinding, bool) {
	var output struct {
		Findings []struct {
			Text    string `json:"text"`
			Samples []int  `json:"samples"`
		} `json:"findings"`
	}
	if json.Unmarshal([]byte(text), &output) != nil || len(output.Findings) == 0 || len(output.Findings) > 3 {
		return nil, false
	}
	findings := make([]incidentFinding, 0, len(output.Findings))
	seenText := make(map[string]bool)
	for _, item := range output.Findings {
		item.Text = strings.TrimSpace(item.Text)
		if item.Text == "" || len(item.Text) > 450 || seenText[item.Text] {
			return nil, false
		}
		seenText[item.Text] = true
		selected, ok := selectIncidentAttempts(item.Samples, attempts)
		if !ok {
			return nil, false
		}
		finding := incidentFinding{Text: item.Text}
		for _, attempt := range selected {
			finding.Evidence = append(finding.Evidence, linkToAttempt(attempt))
		}
		findings = append(findings, finding)
	}
	return findings, true
}

func selectIncidentAttempts(samples []int, attempts []store.IncidentAttempt) ([]store.IncidentAttempt, bool) {
	if len(samples) == 0 || len(samples) > 6 {
		return nil, false
	}
	selected := make([]store.IncidentAttempt, 0, len(samples))
	seen := make(map[int]bool)
	for _, sample := range samples {
		if sample < 1 || sample > len(attempts) || seen[sample] {
			return nil, false
		}
		seen[sample] = true
		selected = append(selected, attempts[sample-1])
	}
	return selected, true
}

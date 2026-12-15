package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

const ollamaIncidentTimeout = 38 * time.Second

const ollamaNarrative = `Write a short incident briefing for the person on call. Use up to three findings, each with one or two plain sentences and its own samples array. Keep references out of the prose.
Lead with the affected service and the consequence for its webhook requests. Explain the signal: a rate limit means requests are arriving faster than allowed, temporary unavailability leaves the cause open, a timeout leaves the receiver outcome unknown, and an expired lease means the worker ran out of time to report. Use only signals in the evidence. For unknown outcomes, explicitly say the result is unknown and suggest checking receiver records for duplicate work. Otherwise give one specific check tied to the problem, such as comparing sending rate with the limit or checking service availability. Never instruct a replay.
Contrast an independent service's successful replies only if shown. Close with what changed for the same delivery on a later attempt, citing both attempts. A successful reply proves only that the service replied. If all replies were successful, simply say which services replied.
Avoid severity ratings, guesses about customer impact, root causes, elapsed time, crashes, or claims the entire incident ended. Avoid the words processed, delivered, applied and committed. Use HTTP numbers only when cited. Skip boilerplate and repeated facts.`

const ollamaIncidentInstructions = ollamaNarrative + `
Observations are newest first. A later reply must match both event_sample and destination of the earlier problem. Cite sample numbers, never event_sample numbers.`

const ollamaExtendedIncidentInstructions = ollamaNarrative + `
Use each note's samples as references. When distinct_deliveries is present, give that scope alongside the attempt count in the opening. Repeated attempts can belong to one delivery. Counts apply only to that outcome in this sample. Never sum overlapping groups or infer totals from the number of citations. Only describe a retry success when a note explicitly pairs the outcomes.`

const ollamaExtendedIncidentQuestion = "\n\nWhich requests were affected, what should I check, and what do the replies confirm?"

var ollamaUnsupportedClaims = regexp.MustCompile(`(?i)\b(delivered|processed|committed|applied|worker (died|crashed|was killed))\b`)
var ollamaRecoveryClaim = regexp.MustCompile(`(?i)\b(recovered|recovery|later (acknowledged|responded|replied)|(?:replied|responded)(?: successfully)? (?:later|on (?:a |the )?(?:retry|later attempt))|retry succeeded|acknowledged later|subsequently (acknowledged|responded)|responded (on|after) (a|the) retry|got a response on a retry)\b`)
var ollamaHTTPStatus = regexp.MustCompile(`(?i)\b(?:HTTP[ -]?)?([2-5][0-9]{2})s?\b`)

var ollamaSampleMarker = regexp.MustCompile(`(?i) +\(samples? #?[0-9]+(?:[, ]+[0-9]+)*\)`)
var ollamaInlineSampleMarker = regexp.MustCompile(`(?i) +(?:for|on|in|with) +(?:event[ _]+)?samples? +#?[0-9]+(?: *(?:, *(?:and +)?|and +)#?[0-9]+)*`)
var ollamaMeasuredDelay = regexp.MustCompile(`(?i)\b(delayed by|took) [0-9]|\b[0-9]+(?:\.[0-9]+)?\s*(milliseconds?|seconds?|minutes?|hours?)\b`)
var ollamaUncertainty = regexp.MustCompile(`(?i)\b(unclear|unknown|uncertain|unconfirmed|not known|do not know|cannot (tell|confirm|know)|could not (tell|confirm|know)|can.t (tell|confirm|know)|couldn.t (tell|confirm|know)|don.t know|no way to (tell|confirm|know))\b`)

func describeOllamaObservation(attempt store.IncidentAttempt) string {
	switch attempt.Cause {
	case "http_429":
		return "HTTP 429 response, suggesting rate limiting"
	case "http_503":
		return "HTTP 503 response, service temporarily unavailable"
	case "acknowledged":
		if attempt.HTTPStatus != nil {
			return "the destination returned a successful HTTP " + strconv.Itoa(*attempt.HTTPStatus) + " response to the webhook sender"
		}
		return "the destination returned a successful response to the webhook sender"
	case "unconfirmed_lease_expired":
		return "the worker lease expired before a final result was recorded; receiver outcome unknown"
	case "unconfirmed_timeout":
		return "the webhook sender timed out waiting for this destination to respond; receiver outcome unknown"
	case "unconfirmed":
		return "the sender could not confirm the result; receiver outcome unknown"
	case "local_failure":
		return "a local error occurred at the sender"
	default:
		return "HTTP " + strings.TrimPrefix(attempt.Cause, "http_") + " error response"
	}
}

type ollamaIncidentModel struct {
	endpoint string
	model    string
	client   *http.Client
	active   chan struct{}
}

func newOllamaIncidentModel(origin, model string) *ollamaIncidentModel {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &ollamaIncidentModel{
		endpoint: origin + "/api/chat",
		model:    model,
		client: &http.Client{
			Transport: transport,
			Timeout:   ollamaIncidentTimeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		active: make(chan struct{}, 1),
	}
}

func (model *ollamaIncidentModel) source() string { return "ollama" }

func (model *ollamaIncidentModel) explain(ctx context.Context, attempts []store.IncidentAttempt) ([]incidentFinding, bool) {
	select {
	case model.active <- struct{}{}:
		defer func() { <-model.active }()
	default:
		return nil, false
	}

	attempts = slices.Clone(attempts)
	sort.SliceStable(attempts, func(i, j int) bool { return attempts[i].FinishedAt.After(attempts[j].FinishedAt) })
	instructions := ollamaIncidentInstructions
	tokenLimit := 220
	var evidence []byte
	var ok bool
	if len(attempts) > 2 {
		instructions = ollamaExtendedIncidentInstructions
		tokenLimit = 320
		evidence, ok = marshalOllamaIncidentNotes(attempts)
	} else {
		if slices.ContainsFunc(attempts, func(a store.IncidentAttempt) bool { return a.Cause == "unconfirmed_lease_expired" }) {
			instructions += ` For an expired lease use one finding like "The worker ran out of time to report back for fulfillment. The receiver outcome is unknown. Check receiver records before assuming the request failed." Substitute the actual service name. Every finding citing an uncertain attempt must include the word unknown.`
		}
		if slices.ContainsFunc(attempts, func(a store.IncidentAttempt) bool { return a.Cause == "unconfirmed_timeout" }) {
			instructions += " A timeout means only that the sender stopped waiting. Say the receiver outcome is unknown. Do not infer unavailability."
		}
		evidence, ok = marshalIncidentObservations(attempts, true)
	}
	if !ok {
		return nil, false
	}
	userMessage := string(evidence)
	if len(attempts) > 2 {
		userMessage += ollamaExtendedIncidentQuestion
	}
	body, err := json.Marshal(map[string]any{
		"model": model.model, "stream": false, "think": false, "format": incidentOutputSchema,
		"options": map[string]any{"temperature": 0, "num_predict": tokenLimit},
		"messages": []map[string]string{
			{"role": "system", "content": instructions},
			{"role": "user", "content": userMessage},
		},
	})
	if err != nil {
		return nil, false
	}
	raw, ok := requestIncidentModel(ctx, model.client, model.endpoint, "", body)
	if !ok {
		return nil, false
	}
	var response struct {
		Done       bool   `json:"done"`
		DoneReason string `json:"done_reason"`
		Message    struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &response) != nil || !response.Done ||
		response.DoneReason != "stop" || response.Message.Role != "assistant" {
		return nil, false
	}
	return renderOllamaFindings(response.Message.Content, attempts)
}

func marshalOllamaIncidentNotes(attempts []store.IncidentAttempt) ([]byte, bool) {
	type note struct {
		Observation        string `json:"observation"`
		DistinctDeliveries int    `json:"distinct_deliveries,omitempty"`
		Samples            []int  `json:"samples"`
	}
	sampleByAttempt := make(map[string]int, len(attempts))
	for index, attempt := range attempts {
		if attempt.Destination != "fulfillment" && attempt.Destination != "notification" {
			return nil, false
		}
		sampleByAttempt[attempt.AttemptID] = index + 1
	}
	findings := summarizeIncidentAttempts(attempts)
	notes := make([]note, 0, len(findings))
	for _, finding := range findings {
		entry := note{Observation: finding.Text}
		// Failure groups already share a destination and outcome. Count before
		// limiting citations, without sending event identifiers to the model.
		if len(finding.Evidence) > 0 && !slices.ContainsFunc(finding.Evidence, func(link incidentAttemptLink) bool { return link.Cause == "acknowledged" }) {
			events := make(map[string]bool)
			for _, link := range finding.Evidence {
				events[link.EventID] = true
			}
			entry.DistinctDeliveries = len(events)
		}
		for _, attempt := range finding.Evidence[:min(len(finding.Evidence), 6)] {
			entry.Samples = append(entry.Samples, sampleByAttempt[attempt.AttemptID])
		}
		notes = append(notes, entry)
	}
	body, err := json.Marshal(notes)
	return body, err == nil
}

// Validate the references and reject a few known overclaims. The model's
// original wording is preserved when its response passes these checks.
func renderOllamaFindings(text string, attempts []store.IncidentAttempt) ([]incidentFinding, bool) {
	findings, ok := validateIncidentFindings(text, attempts)
	if !ok {
		return nil, false
	}
	citedFailure, citedUnconfirmed := false, false
	for index := range findings {
		finding := &findings[index]
		finding.Text = strings.TrimSpace(ollamaInlineSampleMarker.ReplaceAllString(ollamaSampleMarker.ReplaceAllString(finding.Text, ""), ""))
		if finding.Text == "" || ollamaUnsupportedClaims.MatchString(finding.Text) || ollamaMeasuredDelay.MatchString(finding.Text) ||
			(ollamaRecoveryClaim.MatchString(finding.Text) && !supportsIncidentRecovery(finding.Evidence)) {
			return nil, false
		}
		for _, destination := range []string{"fulfillment", "notification"} {
			if strings.Contains(strings.ToLower(finding.Text), destination) &&
				!slices.ContainsFunc(finding.Evidence, func(attempt incidentAttemptLink) bool {
					return attempt.Destination == destination
				}) {
				return nil, false
			}
		}
		for _, status := range ollamaHTTPStatus.FindAllStringSubmatch(finding.Text, -1) {
			observed := false
			for _, attempt := range finding.Evidence {
				observed = observed || attempt.Cause == "http_"+status[1] ||
					(attempt.HTTPStatus != nil && strconv.Itoa(*attempt.HTTPStatus) == status[1])
			}
			if !observed {
				return nil, false
			}
		}
		if strings.Contains(strings.ToLower(finding.Text), "unavailab") &&
			!slices.ContainsFunc(finding.Evidence, func(link incidentAttemptLink) bool { return link.Cause == "http_503" }) {
			return nil, false
		}
		for _, attempt := range finding.Evidence {
			citedFailure = citedFailure || attempt.Cause != "acknowledged"
			if strings.HasPrefix(attempt.Cause, "unconfirmed") {
				if !ollamaUncertainty.MatchString(finding.Text) {
					return nil, false
				}
				citedUnconfirmed = true
			}
		}
	}
	for _, attempt := range attempts {
		if (attempt.Cause != "acknowledged" && !citedFailure) ||
			(strings.HasPrefix(attempt.Cause, "unconfirmed") && !citedUnconfirmed) {
			return nil, false
		}
	}
	return findings, true
}

func supportsIncidentRecovery(evidence []incidentAttemptLink) bool {
	for _, failure := range evidence {
		if failure.Cause == "acknowledged" {
			continue
		}
		for _, acknowledgment := range evidence {
			if acknowledgment.Destination == failure.Destination && acknowledgment.EventID == failure.EventID &&
				isLaterAcknowledgment(store.IncidentAttempt(failure), store.IncidentAttempt(acknowledgment)) {
				return true
			}
		}
	}
	return false
}

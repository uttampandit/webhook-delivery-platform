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

const ollamaIncidentInstructions = `Write a brief, conversational explanation for someone new to this app. Explain what a response means in everyday words before giving any technical detail. Refer to the two services as order fulfillment and notifications. Start with what went wrong and mention another destination if it responded successfully. Use up to three findings with complete sentences that read together as one short report. Each finding has text and a separate list of source sample numbers. The dashboard adds the links, so leave sample numbers out of the wording.

The input lists observed outcomes in order from newest to oldest. The webhook sender sends requests; the named destinations send the responses. Use only the outcomes actually present. Include a numeric HTTP status only if the cited observation contains that exact number. Avoid mentioning missing fields or metadata. When an observation says the receiver outcome is unknown, say that clearly. An acknowledgment only confirms a response. Avoid the words delivered, processed, applied, and committed. Avoid asserting a worker died or crashed. No timing measurements are supplied.

Only describe recovery if a later acknowledgment and an earlier failure have the same event_sample and destination. Cite both observations for a recovery claim.`

var ollamaUnsupportedClaims = regexp.MustCompile(`(?i)\b(delivered|processed|committed|applied|worker (died|crashed|was killed))\b`)
var ollamaRecoveryClaim = regexp.MustCompile(`(?i)\b(recovered|recovery|later (acknowledged|responded)|subsequently (acknowledged|responded)|responded (on|after) (a|the) retry)\b`)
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
	evidence, ok := marshalIncidentObservations(attempts, true)
	if !ok {
		return nil, false
	}
	body, err := json.Marshal(map[string]any{
		"model": model.model, "stream": false, "think": false, "format": incidentOutputSchema,
		"options": map[string]any{"temperature": 0, "num_predict": 220},
		"messages": []map[string]string{
			{"role": "system", "content": ollamaIncidentInstructions},
			{"role": "user", "content": string(evidence)},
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

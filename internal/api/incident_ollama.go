package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

const ollamaIncidentInstructions = `Group the supplied webhook attempts into one to three incident findings.
Return only sample numbers from the input. Prioritize failures. Group a failure with acknowledgment evidence if both concern the same event or destination.
Samples with the same event_sample refer to the same event. Keep the groups distinct. Include one to six unique samples per group.`

var ollamaIncidentSchema = json.RawMessage(`{
	"type": "object", "additionalProperties": false, "required": ["findings"],
	"properties": {"findings": {"type": "array", "minItems": 1, "maxItems": 3, "items": {
		"type": "object", "additionalProperties": false, "required": ["samples"],
		"properties": {"samples": {"type": "array", "minItems": 1, "maxItems": 6, "items": {"type": "integer"}}}
	}}}
}`)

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
			Timeout:   24 * time.Second,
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

	evidence, ok := marshalIncidentObservations(attempts)
	if !ok {
		return nil, false
	}
	body, err := json.Marshal(map[string]any{
		"model": model.model, "stream": false, "think": false, "format": ollamaIncidentSchema,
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

// Ollama chooses which evidence belongs together. The application describes the
// recorded outcomes so an unconfirmed attempt cannot become a confirmed claim.
func renderOllamaFindings(text string, attempts []store.IncidentAttempt) ([]incidentFinding, bool) {
	var output struct {
		Findings []struct {
			Samples []int `json:"samples"`
		} `json:"findings"`
	}
	if json.Unmarshal([]byte(text), &output) != nil || len(output.Findings) == 0 || len(output.Findings) > 3 {
		return nil, false
	}
	evidence := make([]store.IncidentAttempt, 0, len(attempts))
	seen := make(map[string]bool)
	failures := make(map[[2]string]store.IncidentAttempt)
	for _, group := range output.Findings {
		selected, ok := selectIncidentAttempts(group.Samples, attempts)
		if !ok {
			return nil, false
		}
		for _, attempt := range selected {
			if seen[attempt.AttemptID] {
				continue
			}
			seen[attempt.AttemptID] = true
			if attempt.Cause != "acknowledged" {
				delivery := [2]string{attempt.Destination, attempt.EventID}
				if previous := failures[delivery]; previous.AttemptNo < attempt.AttemptNo {
					failures[delivery] = attempt
				}
			}
			evidence = append(evidence, attempt)
		}
	}
	for _, attempt := range attempts {
		if attempt.Cause != "acknowledged" && len(failures) == 0 {
			return nil, false
		}
		if failure, ok := failures[[2]string{attempt.Destination, attempt.EventID}]; ok &&
			!seen[attempt.AttemptID] && isLaterAcknowledgment(failure, attempt) {
			evidence = append(evidence, attempt)
		}
	}
	return summarizeIncidentAttempts(evidence), true
}

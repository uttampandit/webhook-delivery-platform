package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

const (
	incidentOpenAIModel    = "gpt-6.1-terra"
	incidentOpenAIEndpoint = "https://api.openai.com/v1/responses"
)

type openAIIncidentModel struct {
	key    string
	client *http.Client
	active chan struct{}
}

func newOpenAIIncidentModel(key string) *openAIIncidentModel {
	return &openAIIncidentModel{
		key: key,
		client: &http.Client{
			Timeout: 7 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		active: make(chan struct{}, 1),
	}
}

func (model *openAIIncidentModel) source() string { return "openai" }

func (model *openAIIncidentModel) explain(ctx context.Context, attempts []store.IncidentAttempt) ([]incidentFinding, bool) {
	select {
	case model.active <- struct{}{}:
		defer func() { <-model.active }()
	default:
		return nil, false
	}

	evidence, ok := marshalIncidentObservations(attempts, false)
	if !ok {
		return nil, false
	}
	body, err := json.Marshal(map[string]any{
		"model": incidentOpenAIModel, "store": false,
		"instructions": incidentInstructions, "input": string(evidence),
		"max_output_tokens": 800,
		"reasoning":         map[string]string{"effort": "none"},
		"text": map[string]any{"format": map[string]any{
			"type": "json_schema", "name": "incident_explanation", "strict": true, "schema": incidentOutputSchema,
		}},
	})
	if err != nil {
		return nil, false
	}
	raw, ok := requestIncidentModel(ctx, model.client, incidentOpenAIEndpoint, model.key, body)
	if !ok {
		return nil, false
	}
	return parseIncidentOpenAIResponse(raw, attempts)
}

func parseIncidentOpenAIResponse(raw []byte, attempts []store.IncidentAttempt) ([]incidentFinding, bool) {
	var response struct {
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if json.Unmarshal(raw, &response) != nil || response.Status != "completed" {
		return nil, false
	}
	var text string
	for _, item := range response.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type != "output_text" || text != "" {
				return nil, false
			}
			text = part.Text
		}
	}
	return validateIncidentFindings(text, attempts)
}

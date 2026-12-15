package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

type incidentTestRepository struct {
	testRepository
	evidence store.IncidentEvidence
	tenant   string
}

func (repo *incidentTestRepository) ReadIncidentEvidence(_ context.Context, tenant string, seconds int) (store.IncidentEvidence, error) {
	repo.tenant = tenant
	return repo.evidence, nil
}

type incidentTransportFunc func(*http.Request) (*http.Response, error)

func (fn incidentTransportFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestIncidentExplanationHTTP(t *testing.T) {
	settings := testSettings(t)
	evidence := incidentEvalCases()[1].evidence
	repo := &incidentTestRepository{evidence: evidence}
	server := &Server{settings: settings, repository: repo, registry: settings.Registry()}
	handler := requestIDMiddleware(server)
	for _, tc := range []struct {
		method, token, body string
		status              int
	}{
		{http.MethodGet, testAPIToken, "", http.StatusMethodNotAllowed},
		{http.MethodPost, "", "", http.StatusUnauthorized},
		{http.MethodPost, testAPIToken, "{}", http.StatusBadRequest},
		{http.MethodPost, testAPIToken, "", http.StatusOK},
	} {
		request := httptest.NewRequest(tc.method, "/v1/destinations/activity/explanation", strings.NewReader(tc.body))
		request.Header.Set("Authorization", "Bearer "+tc.token)
		request.Header.Set("X-Tenant-ID", "untrusted")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.status {
			t.Fatalf("%s returned %d, want %d", tc.method, response.Code, tc.status)
		}
		if response.Code != http.StatusOK && repo.tenant != "" {
			t.Fatal("rejected request read evidence")
		}
		if response.Code == http.StatusOK {
			var result incidentExplanation
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil ||
				result.Source != "rules" || result.SampleSize != 2 || len(result.Findings) != 2 ||
				!strings.Contains(result.Findings[0].Text, "503") || response.Header().Get("Cache-Control") != "no-store" ||
				repo.tenant != settings.Registry().Tenant().ID {
				t.Fatalf("result=%+v err=%v tenant=%s", result, err, repo.tenant)
			}
		}
	}
}

func TestIncidentProviderInputAndFallback(t *testing.T) {
	evidence := incidentEvalCases()[1].evidence
	for _, tc := range []struct {
		name   string
		code   int
		output string
		source string
	}{
		{"grounded", 200, `{"findings":[{"text":"Fulfillment reported 503 while notifications acknowledged.","samples":[1,2]}]}`, "openai"},
		{"fabricated citation", 200, `{"findings":[{"text":"Unsupported.","samples":[3]}]}`, "rules"},
		{"missing citation", 200, `{"findings":[{"text":"Unsupported.","samples":[]}]}`, "rules"},
		{"malformed", 200, "invalid", "rules"},
		{"provider quota", 429, "", "rules"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := newOpenAIIncidentModel("test-provider-key")
			calls := 0
			model.client.Transport = incidentTransportFunc(func(request *http.Request) (*http.Response, error) {
				calls++
				if request.URL.String() != incidentOpenAIEndpoint || request.Method != http.MethodPost ||
					request.Header.Get("Authorization") != "Bearer test-provider-key" {
					t.Fatal("unexpected provider request")
				}
				var body struct {
					Model string `json:"model"`
					Store *bool  `json:"store"`
					Input string `json:"input"`
				}
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil ||
					body.Model != incidentOpenAIModel || body.Store == nil || *body.Store {
					t.Fatalf("unexpected provider request shape, err=%v", err)
				}
				var observations []map[string]json.RawMessage
				if err := json.Unmarshal([]byte(body.Input), &observations); err != nil || len(observations) != 2 {
					t.Fatalf("unexpected observations, err=%v", err)
				}
				for _, observation := range observations {
					if len(observation) != 5 || observation["sample"] == nil || string(observation["event_sample"]) != "1" || observation["destination"] == nil ||
						observation["cause"] == nil || observation["finished_at"] == nil {
						t.Fatal("the provider input was not limited to the allowlist")
					}
				}
				raw, err := json.Marshal(map[string]any{
					"status": "completed",
					"output": []any{map[string]any{
						"type":    "message",
						"content": []any{map[string]string{"type": "output_text", "text": tc.output}},
					}},
				})
				if err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			})
			settings := testSettings(t)
			server := &Server{settings: settings, registry: settings.Registry(),
				repository: &incidentTestRepository{evidence: evidence}, incidentModel: model}
			request := httptest.NewRequest(http.MethodPost, "/v1/destinations/activity/explanation", nil)
			request.Header.Set("Authorization", "Bearer "+testAPIToken)
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			var result incidentExplanation
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != 200 ||
				result.Source != tc.source || calls != 1 || !strings.Contains(result.Uncertainty, "unknown") {
				t.Fatalf("result=%+v status=%d calls=%d err=%v", result, response.Code, calls, err)
			}
			if links := result.Findings[0].Evidence; links[0].EventID != evidence.Attempts[0].EventID ||
				links[0].AttemptID != evidence.Attempts[0].AttemptID {
				t.Fatalf("wrong evidence links: %+v", links)
			}
		})
	}
}

type incidentEvalCase struct {
	name     string
	evidence store.IncidentEvidence
	want     string
}

func incidentEvalCases() []incidentEvalCase {
	now := time.Date(2026, 12, 9, 9, 1, 0, 0, time.UTC)
	outage := store.IncidentAttempt{EventID: "event-1", AttemptID: "attempt-1", Destination: "fulfillment", AttemptNo: 1, Cause: "http_503", FinishedAt: now.Add(-time.Second)}
	ackStatus := 204
	acknowledgment := store.IncidentAttempt{EventID: "event-1", AttemptID: "attempt-2", Destination: "notification", AttemptNo: 1, Cause: "acknowledged", FinishedAt: now.Add(-2 * time.Second), HTTPStatus: &ackStatus}
	makeEvidence := func(cause string) store.IncidentEvidence {
		attempt := outage
		attempt.Cause = cause
		return store.IncidentEvidence{SampledAt: now, Attempts: []store.IncidentAttempt{attempt, acknowledgment}}
	}
	return []incidentEvalCase{
		{"rate limiting", makeEvidence("http_429"), "rate limiting"},
		{"outage", makeEvidence("http_503"), "temporarily unavailable"},
		{"worker death", makeEvidence("unconfirmed_lease_expired"), "worker interruption is possible"},
		{"response loss", makeEvidence("unconfirmed_timeout"), "delayed or lost response is possible"},
	}
}

func TestIncidentRulesCases(t *testing.T) {
	for _, tc := range incidentEvalCases() {
		t.Run(tc.name, func(t *testing.T) {
			result := summarizeIncident(tc.evidence)
			if len(result.Findings) != 2 || !strings.Contains(result.Findings[0].Text, tc.want) ||
				!strings.Contains(result.Uncertainty, "the outcome at the receiver is unknown") ||
				result.Findings[0].Evidence[0].AttemptID != tc.evidence.Attempts[0].AttemptID {
				t.Fatalf("result=%+v", result)
			}
		})
	}
}

// This opt-in evaluation performs four billable requests using synthetic evidence.
// Inspect the emitted summaries side by side for accuracy and useful synthesis.
func TestIncidentOpenAILiveEvaluation(t *testing.T) {
	if os.Getenv("RUN_OPENAI_INCIDENT_EVAL") != "1" {
		t.Skip("set RUN_OPENAI_INCIDENT_EVAL=1 to evaluate with the live provider")
	}
	key := strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	if key == "" {
		t.Fatal("OPENAI_API_KEY is required for live evaluation")
	}
	evaluateIncidentModel(t, newOpenAIIncidentModel(key))
}

func evaluateIncidentModel(t *testing.T, model incidentModel) {
	t.Helper()
	for _, tc := range incidentEvalCases() {
		t.Run(tc.name, func(t *testing.T) {
			result := summarizeIncident(tc.evidence)
			findings, ok := model.explain(context.Background(), tc.evidence.Attempts)
			if !ok {
				t.Fatalf("model returned no usable output for %s", tc.name)
			}
			if model.source() == "ollama" {
				failure := tc.evidence.Attempts[0]
				cited := false
				for _, finding := range findings {
					for _, link := range finding.Evidence {
						cited = cited || link.AttemptID == failure.AttemptID
					}
				}
				if !cited {
					t.Fatalf("Ollama omitted the observed failure: %s", failure.Cause)
				}
			}
			t.Logf("Rules: %+v", result.Findings)
			t.Logf("%s: %+v", model.source(), findings)
			t.Logf("Shared uncertainty: %s", result.Uncertainty)
		})
	}
}

func TestIncidentOllamaHTTP(t *testing.T) {
	for _, tc := range []struct {
		name, reason, content, wantSource string
	}{
		{"valid", "stop", `{"findings":[{"text":"Fulfillment hit a 503 for event samples 11, 12, and 13. Notification replied with HTTP 204 for event_sample 2.", "samples":[1,2]}]}`, "ollama"},
		{"truncated", "length", `{"findings":[{"text":"Fulfillment hit a 503.", "samples":[1]}]}`, "rules"},
		{"unobserved attempt", "stop", `{"findings":[{"text":"Fulfillment hit a 503.", "samples":[3]}]}`, "rules"},
		{"wrong destination", "stop", `{"findings":[{"text":"Notification returned HTTP 503.", "samples":[1]}]}`, "rules"},
		{"wrong HTTP status", "stop", `{"findings":[{"text":"Fulfillment hit a 500.", "samples":[1]}]}`, "rules"},
		{"unsupported delay", "stop", `{"findings":[{"text":"Notification was delayed by 1s while Fulfillment returned a 503.", "samples":[1,2]}]}`, "rules"},
		{"omitted failure", "stop", `{"findings":[{"text":"Notification got a successful response.", "samples":[2]}]}`, "rules"},
		{"unsupported recovery", "stop", `{"findings":[{"text":"Fulfillment recovered after a 503.", "samples":[1,2]}]}`, "rules"},
		{"unsupported delivery", "stop", `{"findings":[{"text":"Fulfillment delivered every webhook despite the 503.", "samples":[1]}]}`, "rules"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				if request.Method != http.MethodPost || request.URL.Path != "/api/chat" ||
					request.Header.Get("Authorization") != "" {
					t.Error("unexpected Ollama request")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var body struct {
					Model    string          `json:"model"`
					Stream   *bool           `json:"stream"`
					Format   json.RawMessage `json:"format"`
					Messages []struct {
						Role    string `json:"role"`
						Content string `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil || body.Model != "local-fixture" ||
					body.Stream == nil || *body.Stream || string(body.Format) == "" || len(body.Messages) != 2 ||
					body.Messages[1].Role != "user" {
					t.Errorf("unexpected request body configuration: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				var samples []map[string]json.RawMessage
				if err := json.Unmarshal([]byte(body.Messages[1].Content), &samples); err != nil ||
					len(samples) != 2 || len(samples[0]) != 4 || !strings.Contains(string(samples[0]["cause"]), "HTTP 503") ||
					samples[0]["event_id"] != nil || samples[0]["attempt_id"] != nil {
					t.Errorf("unexpected evidence sent to Ollama: %v", err)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"done": true, "done_reason": tc.reason,
					"message": map[string]string{"role": "assistant", "content": tc.content},
				})
			}))
			defer provider.Close()
			settings := testSettings(t)
			model := newOllamaIncidentModel(provider.URL, "local-fixture")
			evidence := incidentEvalCases()[1].evidence
			server := &Server{settings: settings, registry: settings.Registry(), incidentModel: model,
				repository: &incidentTestRepository{evidence: evidence}}
			request := httptest.NewRequest(http.MethodPost, "/v1/destinations/activity/explanation", nil)
			request.Header.Set("Authorization", "Bearer "+testAPIToken)
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			var result incidentExplanation
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil ||
				response.Code != http.StatusOK || result.Source != tc.wantSource || len(result.Findings) == 0 ||
				result.Findings[0].Evidence[0].AttemptID != evidence.Attempts[0].AttemptID {
				t.Fatalf("source=%s status=%d response=%+v err=%v", result.Source, response.Code, result, err)
			}
			if tc.wantSource == "ollama" && result.Findings[0].Text != "Fulfillment hit a 503. Notification replied with HTTP 204." {
				t.Fatalf("model prose was rewritten: %q", result.Findings[0].Text)
			}
		})
	}
}

func TestIncidentOllamaLiveEvaluation(t *testing.T) {
	if os.Getenv("RUN_OLLAMA_INCIDENT_EVAL") != "1" {
		t.Skip("set RUN_OLLAMA_INCIDENT_EVAL=1 to evaluate the local provider")
	}
	origin := strings.TrimRight(os.Getenv("OLLAMA_URL"), "/")
	if origin == "" {
		origin = "http://127.0.0.1:11434"
	}
	model := os.Getenv("OLLAMA_MODEL")
	if model == "" {
		model = "qwen3:4b-instruct"
	}
	evaluateIncidentModel(t, newOllamaIncidentModel(origin, model))
}

func TestOllamaRejectsUnsupportedClaimsAboutUnconfirmedAttempts(t *testing.T) {
	evidence := incidentEvalCases()[2].evidence.Attempts
	for _, text := range []string{
		`{"findings":[{"text":"Fulfillment was unavailable. The outcome is unknown.", "samples":[1]}]}`,
		`{"findings":[{"text":"The worker crashed, but the webhook was delivered.", "samples":[1]}]}`,
		`{"findings":[{"text":"The worker’s lease expired during Fulfillment’s attempt.", "samples":[1]}]}`,
		`{"findings":[{"text":"Notification got a successful response.", "samples":[2]}]}`,
	} {
		if findings, ok := renderOllamaFindings(text, evidence); ok {
			t.Fatalf("unsafe narrative accepted: %+v", findings)
		}
	}
	findings, ok := renderOllamaFindings(`{"findings":[{"text":"The worker’s lease expired, so we do not know how Fulfillment handled the request.", "samples":[1]}]}`, evidence)
	if !ok || len(findings) != 1 || findings[0].Evidence[0].AttemptID != evidence[0].AttemptID ||
		findings[0].Text != "The worker’s lease expired, so we do not know how Fulfillment handled the request." {
		t.Fatalf("expected sourced prose about uncertainty: %+v, accepted=%v", findings, ok)
	}
}

func TestIncidentNarrativeCitesEvidenceForRecovery(t *testing.T) {
	evidence := incidentEvalCases()[1].evidence.Attempts
	failure, independent := evidence[0], evidence[1]
	acknowledgment := failure
	acknowledgment.AttemptID = "later-fulfillment-attempt"
	acknowledgment.AttemptNo = 2
	acknowledgment.Cause = "acknowledged"
	acknowledgment.FinishedAt = failure.FinishedAt.Add(time.Second)
	findings := summarizeIncidentAttempts([]store.IncidentAttempt{acknowledgment, failure, independent})
	if len(findings) != 3 || findings[0].Evidence[0].AttemptID != failure.AttemptID ||
		findings[1].Evidence[0].AttemptID != independent.AttemptID {
		t.Fatalf("story should describe the failure before independent acknowledgments: %+v", findings)
	}
	recovery := findings[2]
	if recovery.Text != "Fulfillment acknowledged a later attempt for one of the affected deliveries." ||
		len(recovery.Evidence) != 2 || recovery.Evidence[0].AttemptID != failure.AttemptID ||
		recovery.Evidence[1].AttemptID != acknowledgment.AttemptID {
		t.Fatalf("recovery should cite the earlier failure and later response: %+v", recovery)
	}

	modelText := `{"findings":[{"text":"Fulfillment hit a 503, then recovered on the next attempt.", "samples":[2,1]}]}`
	if findings, ok := renderOllamaFindings(modelText, []store.IncidentAttempt{acknowledgment, failure, independent}); !ok || len(findings) != 1 {
		t.Fatalf("expected sourced recovery prose: %+v", findings)
	}

	acknowledgment.EventID = "unrelated-event"
	if findings, ok := renderOllamaFindings(modelText, []store.IncidentAttempt{acknowledgment, failure, independent}); ok {
		t.Fatalf("one event's response cannot establish recovery of another: %+v", findings)
	}

	findings = summarizeIncidentAttempts([]store.IncidentAttempt{failure, acknowledgment})
	if strings.Contains(findings[1].Text, "affected deliveries") {
		t.Fatalf("one event's response cannot establish recovery of another: %+v", findings[1])
	}
}

func TestOllamaIncidentNotesKeepRecoveryCitationsSeparate(t *testing.T) {
	evidence := incidentEvalCases()[1].evidence.Attempts
	failure, notification := evidence[0], evidence[1]
	later := failure
	later.AttemptID = "later-fulfillment-attempt"
	later.AttemptNo++
	later.Cause = "acknowledged"
	later.FinishedAt = failure.FinishedAt.Add(time.Second)
	raw, ok := marshalOllamaIncidentNotes([]store.IncidentAttempt{later, failure, notification})
	if !ok {
		t.Fatal("could not encode observations")
	}
	var notes []struct {
		Observation string `json:"observation"`
		Samples     []int  `json:"samples"`
	}
	if err := json.Unmarshal(raw, &notes); err != nil {
		t.Fatal(err)
	}
	if len(notes) != 3 || !slices.Equal(notes[0].Samples, []int{2}) ||
		!slices.Equal(notes[1].Samples, []int{3}) || !slices.Equal(notes[2].Samples, []int{2, 1}) ||
		!strings.Contains(notes[2].Observation, "one of the affected deliveries") {
		t.Fatalf("unexpected references in Ollama notes: %+v", notes)
	}
}

func TestOllamaImpactCountsBeforeCitationLimit(t *testing.T) {
	failure := incidentEvalCases()[1].evidence.Attempts[0]
	var attempts []store.IncidentAttempt
	for i, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		failure.AttemptID = id
		if i >= 4 {
			failure.EventID = "private-other-event"
		}
		attempts = append(attempts, failure)
	}
	raw, ok := marshalOllamaIncidentNotes(attempts)
	var notes []struct {
		Count       int    `json:"distinct_deliveries"`
		Samples     []int  `json:"samples"`
		Observation string `json:"observation"`
	}
	if !ok || json.Unmarshal(raw, &notes) != nil || len(notes) != 1 || notes[0].Count != 2 || len(notes[0].Samples) != 6 || !strings.Contains(notes[0].Observation, "7 attempts") || strings.Contains(string(raw), "private-other-event") {
		t.Fatalf("incorrect impact or leaked identifier: %s", raw)
	}
}

func TestOllamaLaterReplyRequiresMatchingDelivery(t *testing.T) {
	attempts := incidentEvalCases()[1].evidence.Attempts
	for _, claim := range []string{"Fulfillment later replied successfully.", "Fulfillment replied successfully on a retry.", "The retry succeeded."} {
		if _, ok := renderOllamaFindings(`{"findings":[{"text":"`+claim+`","samples":[1,2]}]}`, attempts); ok {
			t.Errorf("accepted unrelated reply: %s", claim)
		}
	}
}

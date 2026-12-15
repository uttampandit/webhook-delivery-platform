package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

func (repo *incidentTestRepository) ReadIncidentEvidence(_ context.Context, tenant string) (store.IncidentEvidence, error) {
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
	acknowledgment := store.IncidentAttempt{EventID: "event-1", AttemptID: "attempt-2", Destination: "notification", AttemptNo: 1, Cause: "acknowledged", FinishedAt: now.Add(-2 * time.Second)}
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
				hasFailure := false
				for _, finding := range findings {
					hasFailure = hasFailure || strings.Contains(finding.Text, tc.want)
				}
				if !hasFailure {
					t.Fatalf("Ollama finding omitted the expected grounded outcome: %s", tc.want)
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
		{"valid", "stop", `{"findings":[{"samples":[1,2]}]}`, "ollama"},
		{"truncated", "length", `{"findings":[{"samples":[1,2]}]}`, "rules"},
		{"unobserved attempt", "stop", `{"findings":[{"samples":[3]}]}`, "rules"},
		{"omitted failure", "stop", `{"findings":[{"samples":[2]}]}`, "rules"},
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
					len(samples) != 2 || len(samples[0]) != 5 || string(samples[0]["cause"]) != `"http_503"` ||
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

func TestOllamaCombinesRepeatedOutcomesWithoutDuplicatingCitations(t *testing.T) {
	evidence := incidentEvalCases()[1].evidence.Attempts
	secondAcknowledgment := evidence[1]
	secondAcknowledgment.AttemptID = "notification-second-acknowledgment"
	evidence = append(evidence, secondAcknowledgment)
	findings, ok := renderOllamaFindings(`{"findings":[{"samples":[2]},{"samples":[1,2]},{"samples":[3]}]}`, evidence)
	if !ok || len(findings) != 2 {
		t.Fatalf("expected one failure and one acknowledgment finding: %+v, accepted=%v", findings, ok)
	}
	if findings[0].Text != "Fulfillment reported being temporarily unavailable on one attempt (HTTP 503)." ||
		findings[1].Text != "Notification responded successfully on 2 attempts in the same window." {
		t.Fatalf("unexpected summary: %+v", findings)
	}
	links := findings[1].Evidence
	if len(links) != 2 || links[0].AttemptID != evidence[1].AttemptID || links[1].AttemptID != evidence[2].AttemptID {
		t.Fatalf("expected two unique acknowledgment links: %+v", links)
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
	// Ollama selected the failure and the independent destination. The app
	// includes an observed follow-up only when it matches the same delivery.
	findings, ok := renderOllamaFindings(`{"findings":[{"samples":[2,3]}]}`, []store.IncidentAttempt{acknowledgment, failure, independent})
	if !ok || len(findings) != 3 || findings[0].Evidence[0].AttemptID != failure.AttemptID ||
		findings[1].Evidence[0].AttemptID != independent.AttemptID {
		t.Fatalf("story should describe the failure before independent acknowledgments: %+v", findings)
	}
	recovery := findings[2]
	if recovery.Text != "Fulfillment acknowledged a later attempt for one of the affected deliveries." ||
		len(recovery.Evidence) != 2 || recovery.Evidence[0].AttemptID != failure.AttemptID ||
		recovery.Evidence[1].AttemptID != acknowledgment.AttemptID {
		t.Fatalf("recovery should cite the earlier failure and later response: %+v", recovery)
	}

	acknowledgment.EventID = "unrelated-event"
	findings = summarizeIncidentAttempts([]store.IncidentAttempt{failure, acknowledgment})
	if strings.Contains(findings[1].Text, "affected deliveries") {
		t.Fatalf("one event's response cannot establish recovery of another: %+v", findings[1])
	}
}

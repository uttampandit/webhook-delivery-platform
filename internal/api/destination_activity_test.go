package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

type activityTestRepository struct {
	testRepository
	tenant   string
	deadline bool
}

func (repo *activityTestRepository) ReadDestinationActivity(ctx context.Context, tenant string, seconds int) (store.DestinationActivitySnapshot, error) {
	repo.tenant = tenant
	_, repo.deadline = ctx.Deadline()
	return store.DestinationActivitySnapshot{
		SampledAt: time.Unix(100, 0).UTC(),
		Items:     []store.DestinationActivity{{Code: "fulfillment", Backlog: 1}},
	}, nil
}

func TestDestinationActivityHTTP(t *testing.T) {
	settings := testSettings(t)
	repo := &activityTestRepository{}
	handler := NewHandler(settings, repo)
	for _, tc := range []struct {
		method, token string
		want          int
	}{
		{http.MethodGet, "", http.StatusUnauthorized},
		{http.MethodPost, testAPIToken, http.StatusMethodNotAllowed},
		{http.MethodGet, testAPIToken, http.StatusOK},
	} {
		request := httptest.NewRequest(tc.method, "/v1/destinations/activity", nil)
		if tc.token != "" {
			request.Header.Set("Authorization", "Bearer "+tc.token)
		}
		request.Header.Set("X-Tenant-ID", "forged")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Fatalf("%s %d, want %d", tc.method, response.Code, tc.want)
		}
		if tc.want != http.StatusOK && repo.tenant != "" {
			t.Fatal("rejected request reached repository")
		}
		if tc.want == http.StatusOK {
			var result destinationActivityResponse
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.SampledAt.Unix() != 100 ||
				result.WindowSeconds != 300 || len(result.Items) != 1 || result.Items[0].Backlog != 1 {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			if response.Header().Get("Cache-Control") != "no-store" || !repo.deadline ||
				repo.tenant != settings.Registry().Tenant().ID {
				t.Fatal("activity response must be private, time bound, and tenant scoped")
			}
		}
	}
}

func TestActivityWindow(t *testing.T) {
	for raw, want := range map[string]int{"": 300, "minutes=1": 60, "minutes=1440": 86400, "minutes=0": 0, "minutes=1441": 0, "minutes=1.5": 0, "minutes=7&minutes=9": 0, "other=10": 0} {
		if got, ok := activityWindow(raw); got != want || ok != (want > 0) {
			t.Errorf("%q got %d valid %v", raw, got, ok)
		}
	}
}

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

type destinationActivityResponse struct {
	SampledAt     time.Time                   `json:"sampled_at"`
	WindowSeconds int                         `json:"window_seconds"`
	Items         []store.DestinationActivity `json:"items"`
}

func (server *Server) getDestinationActivity(w http.ResponseWriter, r *http.Request) {
	seconds, valid := activityWindow(r.URL.RawQuery)
	if !valid {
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
	timeout := server.settings.DBStatementTimeout()
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	snapshot, err := server.repository.ReadDestinationActivity(ctx, principal.TenantID, seconds)
	if err != nil {
		writeError(w, r, codeDependencyUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(destinationActivityResponse{
		SampledAt: snapshot.SampledAt, WindowSeconds: seconds, Items: snapshot.Items,
	})
}

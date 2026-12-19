package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/uttampandit/webhook-delivery-platform/internal/monitor"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

type triageReader interface {
	ReadAttempts(context.Context, string, store.RunKey) (store.TriagePage, error)
	ReadInvestigation(context.Context, string, store.RunKey) (monitor.Report, error)
}

func (s *Server) triage(w http.ResponseWriter, r *http.Request, detail bool) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeError(w, r, codeUnauthorized)
		return
	}
	reader, ok := s.repository.(triageReader)
	if !ok {
		writeError(w, r, codeDependencyUnavailable)
		return
	}
	key, valid := parseTriage(r.URL.RawQuery, detail)
	if !valid {
		writeError(w, r, codeInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var result any
	var err error
	if detail {
		result, err = reader.ReadInvestigation(ctx, principal.TenantID, key)
	} else {
		result, err = reader.ReadAttempts(ctx, principal.TenantID, key)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, r, codeNotFound)
		return
	}
	if err != nil {
		writeError(w, r, codeDependencyUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(result)
}

func parseTriage(raw string, detail bool) (store.RunKey, bool) {
	var k store.RunKey
	if len(raw) > 256 {
		return k, false
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return k, false
	}
	param := "cursor"
	if detail {
		param = "id"
	}
	for name, v := range q {
		if len(v) != 1 || v[0] == "" || name != "repo" && name != param {
			return k, false
		}
	}
	k.Repository = q.Get("repo")
	if k.Repository == "" {
		k.Repository = monitor.Sources()[0].Repository
	}
	if _, err = k.Source(); err != nil {
		return k, false
	}
	if q.Get(param) == "" {
		return k, !detail
	}
	run, attempt, ok := strings.Cut(q.Get(param), ".")
	if !ok {
		return k, false
	}
	k.RunID, err = strconv.ParseInt(run, 10, 64)
	if err != nil || k.RunID < 1 {
		return k, false
	}
	n, err := strconv.ParseInt(attempt, 10, 32)
	k.Attempt = int(n)
	return k, err == nil && n > 0
}

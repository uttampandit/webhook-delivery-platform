package monitor

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const testPage = `"page":{"id":"kctbh9vrtdwd","updated_at":"2026-01-02T10:00:00Z"}`
const exampleIncident = `{"id":"case1","name":"Example","status":"future_state","created_at":"2026-01-02T08:00:00Z","updated_at":"2026-01-02T09:00:00Z","incident_updates":[{"id":"u1","incident_id":"case1","status":"investigating","body":"First\n report","created_at":"2026-01-02T08:00:00Z","updated_at":"2026-01-02T09:00:00Z"}]}`

func TestRecheckOpenIncident(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/incidents.json":
			fmt.Fprintf(w, `{%s,"incidents":[]}`, testPage)
		case "/api/v2/incidents/case1.json":
			fmt.Fprintf(w, `{%s,"incident":%s}`, testPage, exampleIncident)
		case "/api/v2/incidents/missing.json":
			w.WriteHeader(404)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer s.Close()
	f, err := history(t.Context(), client(), s.URL, []string{"../escape", "missing", "case1"})
	if err != nil || len(f.Incidents) != 1 || len(f.PageIDs) != 0 {
		t.Fatal("missing detail", err)
	}
	i := f.Incidents[0]
	if i.ID != "case1" || State(i.Status) != "unknown" || i.Status != "future_state" || i.Resolved != nil || i.Started != nil || i.Updates[0].Body != "First report" {
		t.Fatal("incorrect normalization")
	}
}

func TestRejectInvalidFeed(t *testing.T) {
	good := fmt.Sprintf(`{%s,"incidents":[%s]}`, testPage, exampleIncident)
	for _, body := range []string{good[:len(good)-1], strings.Replace(good, "case1", "../bad", 1), strings.Replace(good, "kctbh9vrtdwd", "wrong", 1), strings.Replace(good, "case1", "other", 1), strings.Replace(good, exampleIncident, exampleIncident+","+exampleIncident, 1)} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
		_, err := history(t.Context(), client(), s.URL, nil)
		s.Close()
		if err == nil {
			t.Fatal("accepted invalid page")
		}
	}
}

func TestBoundedDetailRequests(t *testing.T) {
	for code, want := range map[int]int{404: 5, 429: 1} {
		var calls atomic.Int32
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v2/incidents.json" {
				fmt.Fprintf(w, `{%s,"incidents":[]}`, testPage)
				return
			}
			calls.Add(1)
			w.WriteHeader(code)
		}))
		_, err := history(t.Context(), client(), s.URL, []string{"a", "b", "c", "d", "e", "f"})
		s.Close()
		if err != nil || int(calls.Load()) != want {
			t.Fatalf("HTTP %d got %d calls, %v", code, calls.Load(), err)
		}
	}
}

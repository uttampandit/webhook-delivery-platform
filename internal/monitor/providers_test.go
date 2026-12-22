package monitor

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProviderContracts(t *testing.T) {
	for _, p := range []Provider{Docker, Cloudflare} {
		t.Run(string(p), func(t *testing.T) {
			a := adapters[p]
			read := func(page, incident string) (Feed, error) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/api/v2/incidents.json" || !strings.Contains(r.UserAgent(), "github.com/uttampandit") || r.Header.Get("Authorization") != "" {
						t.Error("unexpected request")
					}
					fmt.Fprintf(w, `{%s,"incidents":[%s]}`, page, incident)
				}))
				defer srv.Close()
				a.origin = srv.URL
				return fetchStatus(t.Context(), client(), p, a, []string{"old"})
			}
			page := strings.Replace(testPage, githubPage, a.page, 1)
			resolved := strings.NewReplacer("future_state", "resolved", "investigating", "resolved").Replace(exampleIncident)
			f, err := read(page, resolved)
			if err != nil || len(f.Incidents) != 1 {
				t.Fatal(err)
			}
			i := f.Incidents[0]
			if len(i.Components) != 0 || i.Started != nil || (p == Docker) != (i.Resolved != nil) {
				t.Fatal(i)
			}
			if p.Link(i.ID) != adapters[p].origin+"/incidents/case1" || p.Link("../x") != "" {
				t.Fatal("unsafe link")
			}
			if _, err = read(testPage, resolved); err == nil {
				t.Fatal("wrong provider accepted")
			}
			if _, err = read(page, strings.Replace(resolved, "incident_updates", "changed", 1)); err == nil {
				t.Fatal("schema drift")
			}
			if _, err = read(page, strings.Replace(resolved, "2026-01", "bad", 1)); err == nil {
				t.Fatal("bad date")
			}
		})
	}
	if _, err := FetchProvider(t.Context(), "unknown", nil); err == nil {
		t.Fatal("unknown source")
	}
}

func TestStatusThrottle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	a := adapters[Cloudflare]
	a.origin = srv.URL
	f, err := fetchStatus(t.Context(), client(), Cloudflare, a, nil)
	if err == nil || f.RetryAt == nil || time.Until(*f.RetryAt) < 119*time.Minute {
		t.Fatal("lost backoff")
	}
}

func TestIndependentOverlap(t *testing.T) {
	now := time.Now().UTC()
	start := now.Add(-time.Minute)
	old := now.Add(-time.Hour)
	health := map[Provider]Health{GitHub: {LastComplete: &old}, Cloudflare: {Gap: "failed"}, Docker: {LastComplete: &now}}
	a := Attempt{Complete: true, Outcome: "failure", Started: &start, Updated: now, Jobs: []Job{{Label: "docker hub", Outcome: "failure", FailedSteps: []Step{{Label: "registry tests", Started: &start, Finished: &now, Outcome: "failure"}}}}}
	impacts := []Impact{{Provider: "docker", ID: "same", Started: &start, Resolved: &now, Components: []string{DockerRegistry}}, {Provider: "cloudflare", ID: "same", Started: &start, Resolved: &now}}
	explain := func() Report {
		return ExplainProviders(now, Sources()[4], a, Health{LastComplete: &now}, health, impacts)
	}
	r := explain()
	if r.Assessment != "relevant" || len(r.Evidence) != 2 || r.Evidence[1].Assessment != "context" {
		t.Fatal(r)
	}
	impacts[0].Components = nil
	if explain().Assessment != "possible" {
		t.Fatal("overstated missing registry evidence")
	}
	health[Docker] = Health{LastComplete: &old}
	if explain().Assessment != "insufficient data" {
		t.Fatal("stale Docker")
	}
	if dependency(Sources()[4], "docker hub", "setup") != "" || dependency(Sources()[4], "docker hub", "checkout") != "GitHub Git Operations" {
		t.Fatal("overbroad registry mapping")
	}
}

package monitor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const githubOrigin = "https://www.githubstatus.com"
const githubPage = "kctbh9vrtdwd"

var sourceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var errFeed = errors.New("invalid status response")

type Feed struct {
	RetryAt   *time.Time
	Updated   time.Time
	Incidents []Incident
	PageIDs   []string
}
type Incident struct {
	PageID     string `json:"page_id"`
	ID         string
	Name       string
	Status     string
	Created    time.Time  `json:"created_at"`
	Started    *time.Time `json:"started_at"`
	Resolved   *time.Time `json:"resolved_at"`
	Updated    time.Time  `json:"updated_at"`
	Components []struct{ ID string }
	Updates    []Update `json:"incident_updates"`
}
type Update struct {
	ID         string
	IncidentID string `json:"incident_id"`
	Status     string
	Body       string
	Created    time.Time `json:"created_at"`
	Updated    time.Time `json:"updated_at"`
	Digest     [32]byte  `json:"-"`
}

func State(s string) string {
	switch s {
	case "investigating", "identified", "monitoring", "resolved", "postmortem":
		return s
	}
	return "unknown"
}

func summary(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	text := []rune(strings.Join(strings.Fields(s), " "))
	return string(text[:min(240, len(text))])
}

func (i *Incident) normalize() bool {
	if !sourceID.MatchString(i.ID) || !sourceID.MatchString(i.Status) || i.Created.IsZero() || i.Updated.IsZero() || i.Updates == nil {
		return false
	}
	i.Name = summary(i.Name)
	if i.Name == "" {
		return false
	}
	for _, c := range i.Components {
		if !sourceID.MatchString(c.ID) {
			return false
		}
	}
	seen := map[string]bool{}
	for n := range i.Updates {
		u := &i.Updates[n]
		if seen[u.ID] || !sourceID.MatchString(u.ID) || u.IncidentID != i.ID || !sourceID.MatchString(u.Status) || u.Created.IsZero() || u.Updated.IsZero() {
			return false
		}
		seen[u.ID] = true
		u.Digest = sha256.Sum256([]byte(u.Status + "\x00" + u.Body))
		u.Body = summary(u.Body)
	}
	return true
}

type envelope struct {
	Page struct {
		ID      string
		Updated time.Time `json:"updated_at"`
	}
	Incidents []Incident
	Incident  Incident
}

func readPage(ctx context.Context, c *http.Client, url string, a adapter, feed *Feed) (envelope, bool, error) {
	var r Result
	data, stop := fetch(ctx, c, url, &r)
	if stop {
		retry := time.Now().UTC().Add(30 * time.Minute)
		if r.RetryAt != nil && r.RetryAt.After(retry) {
			retry = *r.RetryAt
		}
		feed.RetryAt = &retry
	}
	if r.Error != "" {
		return envelope{}, stop, errors.New(r.Error)
	}
	var doc envelope
	if json.Unmarshal(data, &doc) != nil || doc.Page.ID != a.page || doc.Page.Updated.IsZero() {
		return envelope{}, stop, errFeed
	}
	return doc, stop, nil
}

func history(ctx context.Context, c *http.Client, base string, open []string) (Feed, error) {
	a := adapters[GitHub]
	a.origin = base
	return fetchStatus(ctx, c, GitHub, a, open)
}

func fetchStatus(ctx context.Context, c *http.Client, p Provider, a adapter, open []string) (Feed, error) {
	var feed Feed
	base := a.origin
	doc, stop, err := readPage(ctx, c, base+"/api/v2/incidents.json", a, &feed)
	if err != nil {
		return feed, err
	}
	if doc.Incidents == nil || len(doc.Incidents) > a.capacity {
		return feed, errFeed
	}
	feed.Updated, feed.Incidents, feed.PageIDs = doc.Page.Updated.UTC(), doc.Incidents, []string{}
	seen := map[string]bool{}
	for n := range feed.Incidents {
		i := &feed.Incidents[n]
		if seen[i.ID] || !p.normalize(i) {
			return feed, errFeed
		}
		seen[i.ID] = true
		feed.PageIDs = append(feed.PageIDs, i.ID)
	}
	// Missing open incidents may have rolled off the recent page. Keep them
	// open on a failed lookup. The repository records incomplete coverage.
	remaining := 5
	for _, id := range open {
		if p != GitHub || stop || remaining == 0 {
			break
		}
		if seen[id] || !sourceID.MatchString(id) {
			continue
		}
		remaining--
		detail, limited, e := readPage(ctx, c, base+"/api/v2/incidents/"+id+".json", a, &feed)
		stop = limited
		if e == nil && detail.Incident.ID == id && p.normalize(&detail.Incident) {
			feed.Incidents = append(feed.Incidents, detail.Incident)
		}
	}
	if ctx.Err() != nil {
		return Feed{}, ctx.Err()
	}
	return feed, nil
}

// ValidID also constrains IDs used to construct a detail URL.
func ValidID(id string) bool { return sourceID.MatchString(id) }

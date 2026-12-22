package monitor

import (
	"context"
	"errors"
	"time"
)

const FreshFor = 45 * time.Minute
const DockerRegistry = "01M00EVP5B9Q25WG105ZAKTBBM"

type Provider string

const (
	GitHub     Provider = "github"
	Docker     Provider = "docker"
	Cloudflare Provider = "cloudflare"
)

type adapter struct {
	origin, page string
	capacity     int
}

var adapters = map[Provider]adapter{
	GitHub:     {githubOrigin, githubPage, 50},
	Docker:     {"https://www.dockerstatus.com", "01K74XC4TMWXW51JZXNY729350", 25},
	Cloudflare: {"https://www.cloudflarestatus.com", "yh6f0r4529hb", 50},
}

func (p Provider) Capacity() int { return adapters[p].capacity }
func (p Provider) Link(id string) string {
	a, ok := adapters[p]
	if !ok || !ValidID(id) {
		return ""
	}
	return a.origin + "/incidents/" + id
}

func FetchProvider(ctx context.Context, p Provider, open []string) (Feed, error) {
	a, ok := adapters[p]
	if !ok {
		return Feed{}, errors.New("unsupported status provider")
	}
	c := client()
	defer c.CloseIdleConnections()
	return fetchStatus(ctx, c, p, a, open)
}

// Docker's compatibility feed omits incident end times. Only use an explicit
// resolution update on a terminal incident. Never infer a region or component.
func (p Provider) normalize(i *Incident) bool {
	if i.PageID != "" && i.PageID != adapters[p].page {
		return false
	}
	if !i.normalize() {
		return false
	}
	if p == Docker && i.Resolved == nil && (i.Status == "resolved" || i.Status == "postmortem") {
		for _, u := range i.Updates {
			if u.Status == "resolved" && (i.Resolved == nil || u.Created.After(*i.Resolved)) {
				t := u.Created.UTC()
				i.Resolved = &t
			}
		}
	}
	return true
}

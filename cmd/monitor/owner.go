package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"html/template"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/api"
	"github.com/uttampandit/webhook-delivery-platform/internal/config"
	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

const sessionName = "__Host-delivery"
const lifetime = 15 * time.Minute

type owner struct {
	disabled      bool
	mu            sync.Mutex
	origin, token string
	verifier      []byte
	engine        *engine
	reads         http.Handler
	session, csrf string
	expiry, reset time.Time
	failures      int
}

func randomText() string {
	var raw [32]byte
	rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}
func newOwner(host, hash string, e *engine) *owner {
	verifier, err := hex.DecodeString(hash)
	if err != nil || len(verifier) != 32 {
		return nil
	}
	o := &owner{disabled: os.Getenv("MONITOR_DISABLE_DRILLS") != "", origin: "https://" + host, verifier: verifier, engine: e, token: randomText()}
	o.reads = api.NewHandler(config.MonitorReader(o.token), store.NewAPIReadRepository(e.pool))
	return o
}

var signIn = template.Must(template.New("owner").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Owner access · Webhook Delivery</title>
<style>body{margin:10vh auto;width:min(90%,420px);background:#f5f6f2;font:16px/1.55 system-ui;color:#143d38}form{background:white;border:1px solid #d0ded8;padding:24px;border-radius:18px}a{color:#175a50}input,button{display:block;width:100%;box-sizing:border-box;font:inherit;border:1px solid #8eaaa0;padding:10px;border-radius:8px;margin:8px 0 18px}button{background:#143d38;color:white;cursor:pointer}</style>
<a href="/">← CI Watch</a><h1>Owner access</h1><form action="/operator/session" method="post">
<label>Owner access key<input required type="password" name="key" maxlength="64" autocomplete="current-password"></label>
<button>Sign in</button>Sessions expire after 15 minutes or a service restart.</form><p>Exploring the public demo? <a href="/history">View recorded deliveries</a>.</p></html>`))
var consolePage = template.Must(template.New("console").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Private dashboard</title><meta name="csrf" content="{{.}}"><link rel="stylesheet" href="/operator/app.css"><div id="root">Loading private dashboard…</div><script type="module" src="/operator/app.js"></script></html>`))

func (o *owner) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256)
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil || len(r.PostForm["key"]) != 1 {
		w.WriteHeader(400)
		return
	}
	now := time.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	if !now.Before(o.reset) {
		o.failures = 0
		o.reset = now.Add(time.Minute)
	}
	if o.failures >= 6 {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(429)
		return
	}
	key := r.PostForm.Get("key")
	digest := sha256.Sum256([]byte(key))
	if len(key) != 64 || subtle.ConstantTimeCompare(digest[:], o.verifier) != 1 {
		o.failures++
		http.Error(w, "Sign-in failed. Return to the owner page and try again.", 401)
		return
	}
	o.session = randomText()
	o.csrf = randomText()
	o.expiry = now.Add(lifetime)
	setSession(w, o.session, int(lifetime.Seconds()))
	http.Redirect(w, r, "/operator", 303)
}
func setSession(w http.ResponseWriter, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: sessionName, Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: age})
}
func (o *owner) check(r *http.Request) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	c, err := r.Cookie(sessionName)
	if err != nil || o.session == "" || !time.Now().Before(o.expiry) || subtle.ConstantTimeCompare([]byte(c.Value), []byte(o.session)) != 1 {
		return ""
	}
	csrf := o.csrf
	if r.Method == "POST" {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrf)) != 1 {
			return ""
		}
		if r.URL.Path == "/operator/logout" {
			o.session = ""
			o.csrf = ""
		}
	}
	return csrf
}
func (o *owner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
	path := r.URL.Path
	if o == nil {
		http.NotFound(w, r)
		return
	}
	if len(r.URL.RawQuery) > 4096 || r.URL.RawPath != "" {
		w.WriteHeader(400)
		return
	}
	if r.Method == "POST" {
		if r.Header.Get("Origin") != o.origin || len(r.Header.Values("Origin")) != 1 {
			w.WriteHeader(403)
			return
		}
		if path == "/operator/session" {
			o.login(w, r)
			return
		}
	} else if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	csrf := o.check(r)
	if path == "/operator" && r.Method == "GET" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if csrf == "" {
			signIn.Execute(w, nil)
		} else {
			consolePage.Execute(w, csrf)
		}
		return
	}
	if csrf == "" {
		w.WriteHeader(401)
		return
	}
	if path == "/operator/drills" {
		o.drills(w, r)
		return
	}
	if r.Method == "POST" && path == "/operator/logout" {
		setSession(w, "", -1)
		w.WriteHeader(204)
		return
	}
	if r.Method == "GET" {
		switch path {
		case "/operator/app.js", "/operator/app.css":
			if strings.HasSuffix(path, "js") {
				w.Header().Set("Content-Type", "text/javascript")
			} else {
				w.Header().Set("Content-Type", "text/css")
			}
			http.ServeFile(w, r, path)
			return
		case "/operator/inbox":
			data, err := store.Inbox(r.Context(), o.engine.pool, config.TenantID)
			if err != nil {
				w.WriteHeader(503)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write(data)
			return
		}
	}
	apiPath := strings.TrimPrefix(path, "/operator")
	read := apiPath == "/v1/destinations" || apiPath == "/v1/destinations/activity" || apiPath == "/v1/events" || strings.HasPrefix(apiPath, "/v1/events/") || apiPath == "/v1/ci/attempts" || apiPath == "/v1/ci/investigation"
	if !(read && r.Method == "GET" || apiPath == "/v1/destinations/activity/explanation" && r.Method == "POST" && r.ContentLength == 0) {
		http.NotFound(w, r)
		return
	}
	req := r.Clone(r.Context())
	req.URL.Path = apiPath
	req.Header = http.Header{}
	req.Header.Set("Authorization", "Bearer "+o.token)
	o.reads.ServeHTTP(w, req)
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testOwner(t *testing.T, e *engine) (*owner, string) {
	t.Helper()
	key := randomText()
	hash := sha256.Sum256([]byte(key))
	return newOwner("example.org", hex.EncodeToString(hash[:]), e), key
}
func ownerRequest(o *owner, method, path, origin, body string, c *http.Cookie, csrf string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "https://example.org/operator"+path, strings.NewReader(body))
	if c != nil {
		req.AddCookie(c)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.Header.Set("X-CSRF-Token", csrf)
	rec := httptest.NewRecorder()
	o.ServeHTTP(rec, req)
	return rec
}
func TestOwnerBoundary(t *testing.T) {
	o, key := testOwner(t, &engine{})
	const origin = "https://example.org"
	call := func(method, path, source, body string, c *http.Cookie, csrf string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := ownerRequest(o, method, path, source, body, c, csrf)
		if rec.Code != want || rec.Header().Get("Referrer-Policy") != "same-origin" || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") || strings.Contains(rec.Body.String(), o.token) || strings.Contains(rec.Body.String(), key) {
			t.Fatal(path, rec.Code)
		}
		return rec
	}
	for _, p := range []string{"/app.js", "/inbox", "/v1/destinations", "/v1/events"} {
		call("GET", p, "", "", nil, "", 401)
	}
	call("POST", "/session", "https://other.example", "key="+key, nil, "", 403)
	call("GET", "", "", "", nil, "", 200)
	login := func() *http.Cookie {
		return call("POST", "/session", origin, "key="+key, nil, "", 303).Result().Cookies()[0]
	}
	c := login()
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 900 {
		t.Fatal("cookie")
	}
	call("GET", "", "", "", c, "", 200)
	call("POST", "/logout", origin, "", c, "bad", 401)
	call("POST", "/logout", "https://other.example", "", c, o.csrf, 403)
	call("POST", "/v1/events", origin, "", c, o.csrf, 404)
	call("POST", "/v1/deliveries/123/replay", origin, "", c, o.csrf, 404)
	call("POST", "/logout", origin, "", c, o.csrf, 204)
	call("GET", "/inbox", "", "", c, "", 401)
	c = login()
	o.expiry = time.Now().Add(-time.Second)
	call("GET", "/inbox", "", "", c, "", 401)
	for range 6 {
		call("POST", "/session", origin, "key=bad", nil, "", 401)
	}
	call("POST", "/session", origin, "key="+key, nil, "", 429)
}

func TestDrillBoundary(t *testing.T) {
	o, key := testOwner(t, &engine{})
	c := ownerRequest(o, "POST", "/session", o.origin, "key="+key, nil, "").Result().Cookies()[0]
	post := func(body, csrf string, cookie *http.Cookie, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "https://example.org/operator/drills", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", o.origin)
		r.Header.Set("Idempotency-Key", strings.Repeat("f", 32))
		r.Header.Set("X-CSRF-Token", csrf)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		o.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatal(rec.Code)
		}
	}
	post("{}", o.csrf, nil, 401)
	post("{}", "", c, 401)
	post(`{"mode":"healthy","url":"https://example.com"}`, o.csrf, c, 400)
	post(strings.Repeat("a", 514), o.csrf, c, 400)
	o.disabled = true
	post(`{"mode":"healthy"}`, o.csrf, c, 403)
}

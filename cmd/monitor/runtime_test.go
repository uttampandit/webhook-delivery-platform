package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestScheduledTrigger(t *testing.T) {
	now := time.Date(2026, 12, 22, 7, 38, 0, 0, time.UTC)
	var calls int
	var unavailable bool
	tr := trigger{"https://test.example/collect", [2]string{strings.Repeat("a", 48), strings.Repeat("b", 48)}, func() time.Time { return now }, func(ctx context.Context, slot time.Time) error {
		calls++
		if !slot.Equal(now.Add(-time.Minute)) {
			t.Error(slot)
		}
		if unavailable {
			return errors.New("postgres offline")
		}
		return nil
	}}
	sign := func(key, url string) string {
		digest := sha256.Sum256([]byte("collect"))
		c := claims{jwt.RegisteredClaims{Subject: url, Issuer: "Upstash", IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute))}, base64.URLEncoding.EncodeToString(digest[:])}
		s, e := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString([]byte(key))
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	check := func(sig, body string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/collect", strings.NewReader(body))
		req.Header.Set("Upstash-Signature", sig)
		w := httptest.NewRecorder()
		tr.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(w.Code, want)
		}
	}
	good := sign(tr.keys[0], tr.url)
	check("", "collect", 401)
	check(good, "changed", 401)
	check(good, strings.Repeat("x", 129), 401)
	check(sign(tr.keys[0], "https://other.example/collect"), "collect", 401)
	check(sign(strings.Repeat("x", 48), tr.url), "collect", 401)
	check(good, "collect", 204)
	check(sign(tr.keys[1], tr.url), "collect", 204)
	unavailable = true
	check(good, "collect", 503)
	now = now.Add(time.Hour)
	check(good, "collect", 401)
	if calls != 3 {
		t.Fatal(calls)
	}
}

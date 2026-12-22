package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeliveryWalkthrough(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		times        []string
	}{
		{"outage", "succeeded", []string{"0s", "1s", "3s"}},
		{"timeout", "succeeded", []string{"0s", "1s"}},
		{"exhausted", "dead", []string{"0s", "1s", "3s", "7s", "15s"}},
		{"replay", "succeeded", []string{"0s", "1s", "3s", "7s", "15s", "30s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, err := walkthrough(tc.name)
			if err != nil || len(e.Fulfillment.Attempts) != 1 || e.Fulfillment.Status != "succeeded" {
				t.Fatal(e, err)
			}
			n := e.Notification
			if n.Operation != "notify-1042" || n.Operation == e.Fulfillment.Operation || n.Status != tc.status || len(n.Attempts) != len(tc.times) {
				t.Fatal(n)
			}
			for i, a := range n.Attempts {
				if a.At != tc.times[i] || a.Number != i%5+1 || a.Cycle != i/5+1 {
					t.Fatal(a)
				}
			}
			if tc.name == "timeout" && n.Attempts[0].Response != "No response" {
				t.Fatal(n)
			}
		})
	}
}

func TestPublicPlaygroundRoutes(t *testing.T) {
	var d dashboard
	mux := http.NewServeMux()
	d.routes(mux)
	for _, path := range []string{"/playground", "/playground/timeout", "/playground/exhausted", "/playground/replay"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path+"?url=untrusted", nil))
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || strings.Contains(body, "untrusted") {
			t.Fatal(path, w.Code)
		}
		for _, want := range []string{"Interactive simulation", "pack-1042", "notify-1042", `href="/"`, "No order is stored"} {
			if !strings.Contains(body, want) {
				t.Fatal(path, want)
			}
		}
		if strings.Contains(body, `href="/playground/replay"`) != (path == "/playground/exhausted") {
			t.Fatal("unexpected replay link", path)
		}
	}
	for _, path := range []string{"/playground", "/playground/replay", "/v1/events", "/operator", "/playground/other"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != 404 && w.Code != 405 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestRecordedHistory(t *testing.T) {
	var d dashboard
	mux := http.NewServeMux()
	d.routes(mux)
	for path, status := range map[string]int{"/history": 200, "/history/app.map": 404, "/history/drill.v1.json": 404} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status || status == 200 && (!strings.Contains(w.Body.String(), "Recorded drill") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'")) {
			t.Fatal(path, w.Code)
		}
	}
}

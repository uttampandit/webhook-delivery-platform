package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublicSnapshot(t *testing.T) {
	old := time.Now().Add(-time.Hour)
	var d dashboard
	d.data.Store(&snapshot{Retry: &old, Providers: []sourceRow{{Name: "<script>", Complete: &old}, {Partial: true}, {}}, Workflows: []sourceRow{{Name: "example", Complete: &old}}})
	w := httptest.NewRecorder()
	d.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || w.Header().Get("Content-Security-Policy") == "" || strings.Contains(w.Body.String(), "<script>") {
		t.Fatal(w.Code)
	}
	for _, s := range []string{"GitHub API limit", ">Stale<", ">Partial<", ">Waiting<", "0 / 8", "&lt;script&gt;"} {
		if !strings.Contains(w.Body.String(), s) {
			t.Fatal(s)
		}
	}
}

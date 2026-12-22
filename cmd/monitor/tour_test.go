package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTour(t *testing.T) {
	mux := http.NewServeMux()
	new(dashboard).routes(mux)
	for i, step := range stages {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/tour?step="+step.Name, nil))
		html := rec.Body.String()
		if rec.Code != 200 || !strings.Contains(html, step.Title) || strings.Count(html, `aria-current="step"`) != 1 || strings.Contains(html, "<script") {
			t.Fatal(i, rec.Code)
		}
		if i+1 < len(stages) && !strings.Contains(html, "Next · "+stages[i+1].Name) {
			t.Fatal(i)
		}
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/store"
)

func dispatch(ctx context.Context, pending []store.PendingAlert) error {
	port := os.Getenv("API_HOST_PORT")
	if port == "" {
		port = "8080"
	}
	token := os.Getenv("API_TOKEN")
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 || token == "" {
		return errors.New("missing local API configuration")
	}
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	var failed error
	for _, a := range pending {
		req, err := http.NewRequestWithContext(ctx, "POST", "http://127.0.0.1:"+port+"/v1/events", bytes.NewReader(a.Body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", a.Key)
		res, err := client.Do(req)
		if err != nil {
			failed = err
			continue
		}
		res.Body.Close()
		if res.StatusCode != 202 && res.StatusCode != 200 {
			failed = errors.New("not accepted")
		}
	}
	return failed
}

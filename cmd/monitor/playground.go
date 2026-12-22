package main

import (
	"fmt"
	"net/http"
	"time"

	"github.com/uttampandit/webhook-delivery-platform/internal/delivery"
)

// All responses are fixtures. Only the retry decision runs real delivery code.
type attemptRow struct {
	Cycle, Number          int
	At, Response, Decision string
}
type exampleDelivery struct {
	Receiver, Operation, Status string
	Attempts                    []attemptRow
}
type example struct {
	Scenario, Summary, Evidence string
	Fulfillment, Notification   exampleDelivery
}

func decideExample(d *exampleDelivery, cycle int, elapsed time.Duration, responses ...int) error {
	policy := delivery.Policy{Jitter: func(_, upper time.Duration) time.Duration { return upper }}
	for n, code := range responses {
		result := delivery.SendResult{Outcome: delivery.HTTPFailure, HTTPStatus: &code}
		label := fmt.Sprintf("HTTP %d", code)
		switch code {
		case 204:
			result.Outcome = delivery.Acknowledged
		case 0:
			result = delivery.SendResult{Outcome: delivery.Unconfirmed, ErrorCode: "timeout"}
			label = "No response"
		}
		decision, err := policy.Decide(result, n+1, time.Unix(0, 0).Add(elapsed))
		if err != nil {
			return err
		}
		row := attemptRow{cycle, n + 1, elapsed.String(), label, ""}
		d.Status = decision.Status
		switch decision.Status {
		case "pending":
			row.Decision = "Retry in " + decision.RetryDelay.String()
		case "dead":
			row.Decision = "Stop after 5 attempts"
		case "succeeded":
			row.Decision = "Acknowledged"
		}
		d.Attempts = append(d.Attempts, row)
		if decision.Status != "pending" {
			break
		}
		elapsed += decision.RetryDelay
	}
	return nil
}

func walkthrough(scenario string) (example, error) {
	e := example{Scenario: scenario, Fulfillment: exampleDelivery{Receiver: "Fulfillment", Operation: "pack-1042"}, Notification: exampleDelivery{Receiver: "Notification", Operation: "notify-1042"}}
	if err := decideExample(&e.Fulfillment, 1, 0, 204); err != nil {
		return e, err
	}
	responses := []int{503, 503, 204}
	switch scenario {
	case "outage":
		e.Summary = "The warehouse accepts the order immediately. The notification service is unavailable twice, then recovers."
		e.Evidence = "Only the notification needs another attempt. Retrying the whole order could create a second shipment."
	case "timeout":
		responses = []int{0, 204}
		e.Summary = "The notification service saves the receipt, but its reply goes missing. The sender sees a timeout."
		e.Evidence = "The sender cannot tell whether the first request worked. In this example the receiver recognizes notify-1042 and acknowledges the retry without saving a second receipt."
	case "exhausted", "replay":
		responses = []int{503, 503, 503, 503, 503}
		e.Summary = "The notification service stays offline for five attempts. Automatic retries stop. Fulfillment is already complete."
		e.Evidence = "An operator can check the receiver, wait for recovery and replay only the stopped delivery."
	}
	if err := decideExample(&e.Notification, 1, 0, responses...); err != nil {
		return e, err
	}
	if scenario == "replay" && e.Notification.Status == "dead" {
		e.Summary = "The service recovers. At 30 seconds an operator replays the stopped notification and gets an acknowledgment."
		e.Evidence = "Replay starts a second retry cycle with the same operation ID, notify-1042. The warehouse never receives a second request."
		return e, decideExample(&e.Notification, 2, 30*time.Second, 204)
	}
	return e, nil
}

func (d *dashboard) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /tour", tour)
	mux.HandleFunc("GET /history", func(w http.ResponseWriter, r *http.Request) { renderPublic(w, "history", d.rules) })
	for _, file := range []string{"app.js", "app.css"} {
		mux.HandleFunc("GET /history/"+file, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			if file == "app.js" {
				w.Header().Set("Content-Type", "text/javascript")
			} else {
				w.Header().Set("Content-Type", "text/css")
			}
			http.ServeFile(w, r, "/hosted/"+file)
		})
	}
	mux.Handle("GET /{$}", d)
	for path, scenario := range map[string]string{"/playground": "outage", "/playground/timeout": "timeout", "/playground/exhausted": "exhausted", "/playground/replay": "replay"} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			e, err := walkthrough(scenario)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			renderPublic(w, "playground", e)
		})
	}
}

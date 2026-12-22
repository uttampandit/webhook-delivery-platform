package main

import "net/http"

type tourStep struct {
	Name, Title, What, Proof, URL, Link string
}

var stages = []tourStep{
	{"Source", "Why did the build fail?", "GitHub runs automated checks on every change. If one fails, a developer needs to decide whether to inspect their code or check an infrastructure outage first.", "Every 30 minutes we check five workflows and three status feeds. A stale feed means the picture is incomplete.", "/#workflows", "Check live workflows"},
	{"Finding", "Compare the failed step with an incident", "Suppose checkout fails during a Git operations outage. A matching time and component give the developer a lead. Only the logs can confirm what happened.", "Open a recent investigation to compare the failed step, the reported impact interval and any later attempt. A synthetic example appears when no findings are available.", "/#findings", "Inspect current evidence"},
	{"Outbox", "Keep eligible alerts through a crash", "For a fresh, relevant failure in this project, PostgreSQL stores a pending alert. Public projects provide comparison data. They never receive messages.", "The worker rechecks eligibility before acceptance. A stable request key and identical body let it retry after an interrupted handoff.", "https://github.com/uttampandit/webhook-delivery-platform/blob/main/internal/store/alerts.go", "Read the eligibility checks"},
	{"Event", "Accept the work together", "The alert becomes an event with one destination, the private inbox. The order example uses the same engine with two destinations, so you can see how they behave independently.", "One transaction saves the event and every requested delivery. Acceptance means the work is durable. The receivers may still be offline.", "/playground", "Explore a simulated order"},
	{"Delivery", "Keep a healthy receiver moving", "A warehouse can start packing even if the notification service is down. Independent queues keep one destination from using every worker slot.", "In this recorded worker drill the failure is reversed. Fulfillment retries while notifications succeed. Compare the two charts.", "/history?case=outage", "Compare recorded deliveries"},
	{"Attempt", "Stop after five failures", "Each send has its own attempt record. A short lease lets a replacement worker recover abandoned work. An outdated worker cannot overwrite the newer result.", "In the recording, five HTTP 503 responses stop automatic retries. Recovery starts a second cycle with the same operation ID. Expand attempt six.", "/history?case=replay", "Inspect a recorded replay"},
	{"Receipt", "What if the response disappears?", "A receiver can save an effect before the sender loses the connection. A second request is possible. The private inbox records only one receipt per operation using a database uniqueness constraint.", "Open Explain incident and follow the second citation. The recorded order shows two sends, one effect. Other receivers need their own duplicate protection.", "/history?case=timeout", "Follow the lost response"},
}

func tour(w http.ResponseWriter, r *http.Request) {
	current := 0
	if q := r.URL.Query().Get("step"); q != "" {
		for i, step := range stages {
			if q == step.Name {
				current = i
				break
			}
		}
	}
	page := struct {
		Steps      []tourStep
		Current    tourStep
		Number     int
		Prev, Next string
	}{Steps: stages, Current: stages[current], Number: current + 1}
	if current > 0 {
		page.Prev = stages[current-1].Name
	}
	if current+1 < len(stages) {
		page.Next = stages[current+1].Name
	}
	renderPublic(w, "tour", page)
}

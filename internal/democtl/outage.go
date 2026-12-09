package democtl

import (
	"context"
	"fmt"
	"time"
)

const (
	outageEvents   = 8
	outageInterval = 250 * time.Millisecond
)

var outageDestinations = [...]string{"fulfillment", "notification"}

type drillReport struct {
	RunID                    string                      `json:"run_id"`
	ScenarioID               string                      `json:"scenario_id"`
	RestoredAt               time.Time                   `json:"restored_at"`
	BacklogObservedClearedMs int64                       `json:"backlog_observed_cleared_ms"`
	ReplayCount              int                         `json:"replay_count"`
	Events                   []drillEvent                `json:"events"`
	ReceiverTotals           map[string]receiverEvidence `json:"receiver_totals"`
}

type drillEvent struct {
	ID                      string                      `json:"id"`
	Phase                   string                      `json:"phase"`
	BeforeRestore           map[string]deliveryEvidence `json:"before_restore,omitempty"`
	BeforeRestoreObservedAt *time.Time                  `json:"before_restore_observed_at,omitempty"`
	CreatedAt               time.Time                   `json:"created_at"`
	ConfirmedAt             map[string]time.Time        `json:"confirmed_at"`
	AckLatencyMs            map[string]int64            `json:"ack_latency_ms"`
}

func (c *Client) runOutageDrill(parent context.Context) (any, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	runID, err := newRunID()
	if err != nil {
		return nil, err
	}
	scenarioID, err := c.createScenario(ctx, runID+"_drill", "both", "http_503", "on")
	if err != nil {
		return nil, fmt.Errorf("create outage scenario: %w", err)
	}
	report := drillReport{RunID: runID, ScenarioID: scenarioID}
	if err = c.recoverScenario(ctx, scenarioID, "notification"); err != nil {
		return nil, fmt.Errorf("start healthy notification receiver: %w", err)
	}
	if err = c.publishDrillEvents(ctx, &report, "outage"); err != nil {
		return nil, err
	}
	for i := range report.Events {
		event := &report.Events[i]
		detail, waitErr := c.waitForEvent(ctx, event.ID, func(detail eventDetail) bool {
			fulfillment, hasFulfillment := detail.delivery("fulfillment")
			notification, hasNotification := detail.delivery("notification")
			return hasFulfillment && hasNotification && notification.Status == "succeeded" &&
				hasHTTPFailure(fulfillment, 503) && fulfillment.Status != "succeeded"
		}, "notification acknowledgment and fulfillment HTTP 503")
		if waitErr != nil {
			return nil, waitErr
		}
		evidence := scenarioReport{DeliveryIDs: map[string]string{}, OperationIDs: map[string]string{}}
		evidence.observe("before_restore", detail)
		event.BeforeRestore = evidence.Observations[0].Deliveries
		event.BeforeRestoreObservedAt = &evidence.Observations[0].ObservedAt
	}
	before, err := c.inspectScenario(ctx, scenarioID, "notification")
	if err != nil {
		return nil, err
	}
	if len(before) != 1 || before[0].EffectCount != outageEvents || before[0].RequestCount != outageEvents {
		return nil, fmt.Errorf("notification request and effect totals during outage must both equal %d", outageEvents)
	}
	if err = c.recoverScenario(ctx, scenarioID, "fulfillment"); err != nil {
		return nil, fmt.Errorf("restore fulfillment receiver: %w", err)
	}
	restored := time.Now()
	report.RestoredAt = restored.UTC()
	// While the worker retries old work, send a fresh cohort to both destinations.
	if err = c.publishDrillEvents(ctx, &report, "after_restore"); err != nil {
		return nil, err
	}
	expected := map[string]map[string]bool{"fulfillment": {}, "notification": {}}
	for i := range report.Events {
		event := &report.Events[i]
		detail, waitErr := c.waitForEvent(ctx, event.ID, func(detail eventDetail) bool {
			fulfillment, ok := detail.delivery("fulfillment")
			return ok && (fulfillment.Status == "dead" || fulfillment.Status == "succeeded")
		}, "fulfillment terminal state")
		if waitErr != nil {
			return nil, waitErr
		}
		fulfillment, _ := detail.delivery("fulfillment")
		if fulfillment.Status == "dead" {
			if event.Phase != "outage" || fulfillment.CycleNo != 1 || !hasHTTPFailure(fulfillment, 503) {
				return nil, fmt.Errorf("unexpected exhausted delivery for event %s", event.ID)
			}
			if _, err = c.replayDelivery(ctx, fulfillment.ID, report.RunID+"_"+event.ID); err != nil {
				return nil, fmt.Errorf("replay exhausted outage delivery: %w", err)
			}
			report.ReplayCount++
		}
		detail, err = c.waitForEvent(ctx, event.ID, func(detail eventDetail) bool {
			return len(detail.Deliveries) == len(outageDestinations) &&
				detail.Deliveries[0].Status == "succeeded" && detail.Deliveries[1].Status == "succeeded"
		}, "both destinations acknowledged")
		if err != nil {
			return nil, err
		}
		event.CreatedAt = detail.CreatedAt
		event.ConfirmedAt = make(map[string]time.Time)
		event.AckLatencyMs = make(map[string]int64)
		for _, delivery := range detail.Deliveries {
			if detail.CreatedAt.IsZero() || delivery.ConfirmedAt == nil || delivery.ConfirmedAt.Before(detail.CreatedAt) {
				return nil, fmt.Errorf("invalid acknowledgment timestamps for event %s", event.ID)
			}
			event.ConfirmedAt[delivery.DestinationCode] = *delivery.ConfirmedAt
			event.AckLatencyMs[delivery.DestinationCode] = delivery.ConfirmedAt.Sub(detail.CreatedAt).Milliseconds()
			expected[delivery.DestinationCode][delivery.OperationID] = true
		}
		if i+1 == outageEvents {
			report.BacklogObservedClearedMs = time.Since(restored).Milliseconds()
		}
	}
	evidence := scenarioReport{Receivers: make(map[string]receiverEvidence)}
	for _, code := range outageDestinations {
		if err = c.captureReceiver(ctx, &evidence, scenarioID, code); err != nil {
			return nil, err
		}
		receiver := evidence.Receivers[code]
		if !receiver.DedupeEnabled || receiver.EffectCount != int64(len(report.Events)) ||
			len(receiver.OperationCounts) != len(report.Events) {
			return nil, fmt.Errorf("%s effect totals do not match published events", code)
		}
		for _, operation := range receiver.OperationCounts {
			if operation.EffectCount != 1 || !expected[code][operation.OperationID] {
				return nil, fmt.Errorf("%s recorded an unexpected operation or effect count", code)
			}
			delete(expected[code], operation.OperationID)
		}
	}
	report.ReceiverTotals = evidence.Receivers
	return report, nil
}

func (c *Client) publishDrillEvents(ctx context.Context, report *drillReport, phase string) error {
	ticker := time.NewTicker(outageInterval)
	defer ticker.Stop()
	for i := range outageEvents {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
		order := fmt.Sprintf("%s_%s_%02d", report.RunID, phase, i+1)
		eventID, _, err := c.publishScenario(ctx, report.ScenarioID, order, []string{"fulfillment", "notification"})
		if err != nil {
			return fmt.Errorf("publish %s cohort event %d: %w", phase, i+1, err)
		}
		report.Events = append(report.Events, drillEvent{ID: eventID, Phase: phase})
	}
	return nil
}

package delivery

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIsolatedWorkerBudget(t *testing.T) {
	for _, tc := range []struct {
		slots int
		want  [3]int
	}{
		{1, [3]int{1, 0, 0}},
		{2, [3]int{0, 1, 1}},
		{4, [3]int{2, 1, 1}},
		{32, [3]int{30, 1, 1}},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		type request struct{ lane, slots int }
		requests := make(chan request, 3)
		claim := func(lane int) Claimer {
			return claimFunc(func(ctx context.Context, n int) ([]ClaimedDelivery, error) {
				requests <- request{lane, n}
				<-ctx.Done()
				return nil, nil
			})
		}
		options := WorkerOptions{Concurrency: tc.slots, PollInterval: time.Hour, FinalizeTimeout: time.Second, ShutdownTimeout: time.Second}
		finalizer := finalizeFunc(func(context.Context, ClaimedDelivery, SendResult) (FinalizationResult, error) { panic("no claims") })
		send := sendFunc(func(context.Context, ClaimedDelivery) SendResult { panic("no claims") })
		w, err := NewIsolatedWorker(claim(0), claim(1), claim(2), finalizer, send, options)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- w.Run(ctx) }()
		var got [3]int
		for blocked := 0; blocked < len(w.workers); blocked++ {
			select {
			case r := <-requests:
				got[r.lane] += r.slots
			case <-ctx.Done():
				cancel()
				t.Fatal("claim loops did not start independently")
			}
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("shutdown left a claim loop running")
		}
		if got != tc.want {
			t.Fatalf("%d slots: got %v want %v", tc.slots, got, tc.want)
		}
	}
}

func TestIsolatedWorkerRejectsInvalidBudget(t *testing.T) {
	for _, slots := range []int{0, 33} {
		c := claimFunc(func(context.Context, int) ([]ClaimedDelivery, error) { return nil, nil })
		f := finalizeFunc(func(context.Context, ClaimedDelivery, SendResult) (FinalizationResult, error) {
			return FinalizationResult{}, nil
		})
		s := sendFunc(func(context.Context, ClaimedDelivery) SendResult { return SendResult{} })
		_, err := NewIsolatedWorker(c, c, c, f, s, WorkerOptions{Concurrency: slots, PollInterval: time.Second, FinalizeTimeout: time.Second, ShutdownTimeout: time.Second})
		if !errors.Is(err, ErrWorkerConfiguration) {
			t.Fatalf("accepted %d slots", slots)
		}
	}
}

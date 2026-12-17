package delivery

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIsolatedWorkerBudget(t *testing.T) {
	for _, tc := range []struct {
		slots, f, n int
		want        [3]int
	}{
		{1, 0, 0, [3]int{1, 0, 0}},
		{2, 0, 0, [3]int{0, 1, 1}},
		{4, 0, 0, [3]int{2, 1, 1}},
		{32, 0, 0, [3]int{30, 1, 1}},
		{4, 2, 3, [3]int{1, 1, 2}},
		{4, 1, 1, [3]int{0, 1, 1}},
		{5, 4, 3, [3]int{2, 2, 1}},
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
		options := WorkerOptions{Concurrency: tc.slots, FulfillmentLimit: tc.f, NotificationLimit: tc.n, PollInterval: time.Hour, FinalizeTimeout: time.Second, ShutdownTimeout: time.Second}
		finalizer := finalizeFunc(func(context.Context, ClaimedDelivery, SendResult) (FinalizationResult, error) { panic("no claims") })
		send := sendFunc(func(context.Context, ClaimedDelivery) SendResult { panic("no claims") })
		w, err := NewIsolatedWorker(claim(1), claim(2), finalizer, send, options)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		// Check the shared budget separately from its first half-batch.
		shared := 0
		for _, worker := range w.workers {
			if worker.alternate != nil {
				shared = worker.options.Concurrency
			}
		}
		done := make(chan error, 1)
		go func() { done <- w.Run(ctx) }()
		var got [3]int
		got[0] = shared
		want := tc.want
		// Both the dedicated loop and the shared loop start with fulfillment.
		want[1] += (want[0] + 1) / 2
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
		if got != want {
			t.Fatalf("%d slots: got %v want %v", tc.slots, got, want)
		}
	}
}

func TestIsolatedWorkerRejectsInvalidBudget(t *testing.T) {
	for _, tc := range [][3]int{{0, 0, 0}, {33, 0, 0}, {4, 4, 0}, {4, 0, 4}, {4, -1, 1}, {4, 1, -1}, {1, 2, 1}} {
		c := claimFunc(func(context.Context, int) ([]ClaimedDelivery, error) { return nil, nil })
		f := finalizeFunc(func(context.Context, ClaimedDelivery, SendResult) (FinalizationResult, error) {
			return FinalizationResult{}, nil
		})
		s := sendFunc(func(context.Context, ClaimedDelivery) SendResult { return SendResult{} })
		_, err := NewIsolatedWorker(c, c, f, s, WorkerOptions{Concurrency: tc[0], FulfillmentLimit: tc[1], NotificationLimit: tc[2], PollInterval: time.Second, FinalizeTimeout: time.Second, ShutdownTimeout: time.Second})
		if !errors.Is(err, ErrWorkerConfiguration) {
			t.Fatalf("accepted invalid budget %v", tc)
		}
	}
}

func TestSharedSlotAllocation(t *testing.T) {
	first, second := new(claimFunc), new(claimFunc)
	for _, tc := range []struct {
		name            string
		available, want [2]int
		swap            bool
	}{
		{"both busy", [2]int{9, 9}, [2]int{3, 2}, false},
		{"first idle", [2]int{0, 9}, [2]int{0, 5}, false},
		{"second idle", [2]int{9, 0}, [2]int{5, 0}, true},
		{"second nearly empty", [2]int{9, 1}, [2]int{4, 1}, true},
		{"first nearly empty", [2]int{1, 9}, [2]int{1, 4}, false},
		{"first failed", [2]int{-1, 9}, [2]int{}, false},
		{"second failed", [2]int{9, -1}, [2]int{3, 0}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got [2]int
			swap := shareSlots(first, second, 5, func(c Claimer, slots int) int {
				i := 0
				if c == second {
					i = 1
				}
				if tc.available[i] < 0 {
					return -1
				}
				n := min(slots, tc.available[i]-got[i])
				got[i] += n
				return n
			})
			if got != tc.want || swap != tc.swap {
				t.Fatalf("got %v swap=%t, want %v swap=%t", got, swap, tc.want, tc.swap)
			}
		})
	}
}

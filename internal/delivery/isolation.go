package delivery

import (
	"context"
	"errors"
)

// IsolatedWorker runs independent claim loops against a single process budget.
// Reservations are made before claiming, so a slow endpoint cannot tie up a
// healthy endpoint's lease or leave a claimed delivery waiting for a semaphore.
type IsolatedWorker struct {
	workers []*Worker
}

func NewIsolatedWorker(fulfillment, notification Claimer, finalizer Finalizer, sender Sender, options WorkerOptions) (*IsolatedWorker, error) {
	if fulfillment == nil || notification == nil || options.Concurrency < 1 || options.Concurrency > 32 {
		return nil, ErrWorkerConfiguration
	}
	limit := max(1, options.Concurrency-1)
	f, n := options.FulfillmentLimit, options.NotificationLimit
	if f < 0 || n < 0 || f > limit || n > limit {
		return nil, ErrWorkerConfiguration
	}
	if f == 0 {
		f = limit
	}
	if n == 0 {
		n = limit
	}
	// Only the overlap of the two caps needs to be shared. Even if one
	// destination wins every shared slot, it cannot exceed its cap.
	shared := max(0, f+n-options.Concurrency)
	group := &IsolatedWorker{}
	add := func(c, alternate Claimer, n int) error {
		if n == 0 {
			return nil
		}
		opts := options
		opts.Concurrency = n
		worker, err := NewWorker(c, finalizer, sender, opts)
		if err != nil {
			return err
		}
		worker.alternate = alternate
		group.workers = append(group.workers, worker)
		return nil
	}
	if err := add(fulfillment, nil, f-shared); err != nil {
		return nil, err
	}
	if err := add(notification, nil, n-shared); err != nil {
		return nil, err
	}
	if err := add(fulfillment, notification, shared); err != nil {
		return nil, err
	}
	return group, nil
}

// shareSlots gives the first queue half the free slots (rounded up), then
// offers the remainder to the second. Each batch starts immediately. A
// negative count stops this poll on failure. The last winner goes second
// next time, so even a single freed slot alternates under sustained demand.
func shareSlots(first, second Claimer, free int, claim func(Claimer, int) int) (swap bool) {
	quota := (free + 1) / 2
	a := claim(first, quota)
	if a < 0 {
		return false
	}
	if a == free {
		return true
	}
	b := claim(second, free-a)
	if b < 0 {
		return a > 0
	}
	if a == quota && free > a+b {
		if claim(first, free-a-b) > 0 {
			return true
		}
	}
	return a > 0 && b == 0
}

func (w *IsolatedWorker) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, len(w.workers))
	for _, worker := range w.workers {
		go func(worker *Worker) { done <- worker.Run(ctx) }(worker)
	}
	var err error
	for range w.workers {
		err = errors.Join(err, <-done)
		cancel()
	}
	return err
}

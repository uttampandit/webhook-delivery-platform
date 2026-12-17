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

func NewIsolatedWorker(shared, fulfillment, notification Claimer, finalizer Finalizer, sender Sender, options WorkerOptions) (*IsolatedWorker, error) {
	if shared == nil || fulfillment == nil || notification == nil || options.Concurrency < 1 || options.Concurrency > 32 {
		return nil, ErrWorkerConfiguration
	}
	group := &IsolatedWorker{}
	add := func(c Claimer, n int) error {
		opts := options
		opts.Concurrency = n
		worker, err := NewWorker(c, finalizer, sender, opts)
		if err != nil {
			return err
		}
		group.workers = append(group.workers, worker)
		return nil
	}
	remaining := options.Concurrency
	if remaining >= 2 {
		for _, c := range []Claimer{fulfillment, notification} {
			if err := add(c, 1); err != nil {
				return nil, err
			}
			remaining--
		}
	}
	// A single slot has to stay shared. With two slots each destination has one.
	if remaining > 0 {
		if err := add(shared, remaining); err != nil {
			return nil, err
		}
	}
	return group, nil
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

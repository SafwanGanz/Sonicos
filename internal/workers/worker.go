package workers

import (
	"context"
	"log/slog"
	"slices"
	"time"
)

// Worker consumes jobs from a bounded channel and processes each with Handle,
// isolating failures per job and stopping on context cancellation.
type Worker[T any] struct {
	Queue  <-chan T
	Handle func(context.Context, T) error
	Logger *slog.Logger
}

// Run is the worker loop. It is safe to run many copies concurrently.
func (w *Worker[T]) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-w.Queue:
			if err := w.Handle(ctx, job); err != nil && w.Logger != nil {
				w.Logger.Error("worker job failed", "error", err)
			}
		}
	}
}

// RunOrdered admits work in channel order, keeping at most one active handler
// per key. A backlog in one chat need not occupy all the workers.
func (w *Worker[T]) RunOrdered(ctx context.Context, limit int, key func(T) string, grace time.Duration) {
	limit = max(1, limit)
	active := make(map[string]bool)
	done := make(chan string, limit)
	var waiting []T
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer func() {
		// Stop admitting new work immediately, but allow in-flight replies to finish.
		timer := time.AfterFunc(grace, cancel)
		defer timer.Stop()
		for len(active) > 0 {
			delete(active, <-done)
		}
	}()
	for ctx.Err() == nil {
		for i := 0; i < len(waiting) && len(active) < limit && ctx.Err() == nil; {
			job := waiting[i]
			id := key(job)
			if active[id] {
				i++
				continue
			}
			waiting = slices.Delete(waiting, i, i+1)
			active[id] = true
			go func() {
				defer func() { done <- id }()
				if err := w.Handle(work, job); err != nil && w.Logger != nil {
					w.Logger.Error("worker job failed", "error", err)
				}
			}()
		}
		input := w.Queue
		if len(waiting) >= max(1, cap(w.Queue)) || len(active) >= limit {
			input = nil
		}
		select {
		case <-ctx.Done():
			return
		case id := <-done:
			delete(active, id)
		case job, ok := <-input:
			if !ok {
				return
			}
			waiting = append(waiting, job)
		}
	}
}

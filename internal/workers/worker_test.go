package workers

import (
	"context"
	"testing"
	"time"
)

func TestOrderedWorkers(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	jobs := make(chan string, 3)
	jobs <- "a1"
	jobs <- "a2"
	jobs <- "b1"
	events := make(chan string, 3)
	release := make(chan struct{})
	worker := Worker[string]{Queue: jobs, Handle: func(ctx context.Context, job string) error {
		events <- job
		if job == "a1" {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return nil
	}}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		worker.RunOrdered(ctx, 2, func(job string) string { return job[:1] }, time.Second)
	}()
	next := func() string {
		select {
		case v := <-events:
			return v
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not progress")
			return ""
		}
	}
	first, second := next(), next()
	if first == "a2" || second == "a2" {
		t.Fatal("second job overtook first")
	}
	close(release)
	if next() != "a2" {
		t.Fatal("lost queued job")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("workers did not drain")
	}
}

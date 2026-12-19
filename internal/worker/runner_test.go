package worker_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
)

func TestRunnerRetriesThenSucceeds(t *testing.T) {
	store := memory.NewStore()
	matcher := matching.NewService(store)
	runner := worker.NewRunner(matcher, worker.Options{
		Concurrency: 2,
		PollTimeout: 50 * time.Millisecond,
		MaxRetries:  2,
		BaseBackoff: 5 * time.Millisecond,
	})

	var attempts atomic.Int32
	done := make(chan struct{})
	runner.Register(models.QueueIndexing, func(_ context.Context, _ models.Task) error {
		if attempts.Add(1) < 2 {
			return errors.New("transient failure")
		}
		close(done)
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := matcher.Enqueue(ctx, models.Task{ID: "t-retry", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = runner.Run(ctx)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for retry success")
	}

	cancel()
	<-runDone

	if attempts.Load() != 2 {
		t.Fatalf("got %d attempts want 2", attempts.Load())
	}
}

func TestRunnerStopsOnNonRetryableError(t *testing.T) {
	store := memory.NewStore()
	matcher := matching.NewService(store)
	runner := worker.NewRunner(matcher, worker.Options{
		Concurrency: 1,
		PollTimeout: 50 * time.Millisecond,
		MaxRetries:  3,
		BaseBackoff: 5 * time.Millisecond,
	})

	var attempts atomic.Int32
	called := make(chan struct{})
	runner.Register(models.QueueIndexing, func(_ context.Context, _ models.Task) error {
		attempts.Add(1)
		close(called)
		return models.ErrNonRetryable
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := matcher.Enqueue(ctx, models.Task{ID: "t-perm", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		_ = runner.Run(ctx)
	}()

	<-called
	time.Sleep(30 * time.Millisecond)
	cancel()
	<-runDone

	if attempts.Load() != 1 {
		t.Fatalf("got %d attempts want 1", attempts.Load())
	}
}

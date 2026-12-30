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

func startRunner(t *testing.T, matcher *matching.Service, maxRetries int, handler worker.Handler) (stop func()) {
	t.Helper()
	runner := worker.NewRunner(matcher, worker.Options{
		Concurrency: 1,
		PollTimeout: 10 * time.Millisecond,
		MaxRetries:  maxRetries,
		BaseBackoff: time.Millisecond,
	})
	runner.Register(models.QueueIndexing, handler)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = runner.Run(ctx)
	}()
	return func() {
		cancel()
		<-stopped
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out")
		panic("unreachable")
	}
}

func TestRunnerRecoversTaskFromDeadWorker(t *testing.T) {
	matcher := matching.NewService(memory.NewStore(), matching.WithTaskLease(60*time.Millisecond))
	ctx := context.Background()
	if _, err := matcher.Enqueue(ctx, models.Task{ID: "orphan", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	if _, err := matcher.Poll(ctx, models.QueueIndexing); err != nil {
		t.Fatalf("claim by worker that dies: %v", err)
	}

	handled := make(chan models.Task, 1)
	stop := startRunner(t, matcher, 3, func(_ context.Context, task models.Task) error {
		handled <- task
		return nil
	})
	defer stop()
	if task := receive(t, handled); task.ID != "orphan" || task.RetryCount != 1 {
		t.Fatalf("got task %+v want second attempt of orphan", task)
	}
}

func TestRunnerKeepsLeaseWhileHandlerRuns(t *testing.T) {
	const lease = 150 * time.Millisecond
	matcher := matching.NewService(memory.NewStore(), matching.WithTaskLease(lease))
	if _, err := matcher.Enqueue(context.Background(), models.Task{ID: "slow", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	var attempts atomic.Int32
	result := make(chan error, 1)
	stop := startRunner(t, matcher, 3, func(ctx context.Context, _ models.Task) error {
		attempts.Add(1)
		select {
		case <-time.After(3 * lease):
		case <-ctx.Done():
		}
		result <- ctx.Err()
		return ctx.Err()
	})
	defer stop()
	if err := receive(t, result); err != nil || attempts.Load() != 1 {
		t.Fatalf("got err=%v attempts=%d want one uninterrupted run", err, attempts.Load())
	}
}

func TestRunnerShutdownReturnsTaskWithoutUsingRetry(t *testing.T) {
	matcher := matching.NewService(memory.NewStore())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := matcher.Enqueue(ctx, models.Task{ID: "interrupted", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	started := make(chan struct{})
	stop := startRunner(t, matcher, 0, func(ctx context.Context, _ models.Task) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	receive(t, started)
	stop()

	task, err := matcher.Poll(ctx, models.QueueIndexing)
	if err != nil || task.ID != "interrupted" || task.RetryCount != 0 {
		t.Fatalf("got task %+v err=%v want interrupted with no retry used", task, err)
	}
}

func TestRunnerDoesNotReclaimPermanentlyFailedTask(t *testing.T) {
	matcher := matching.NewService(memory.NewStore(), matching.WithTaskLease(30*time.Millisecond))
	if _, err := matcher.Enqueue(context.Background(), models.Task{ID: "broken", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	var attempts atomic.Int32
	stop := startRunner(t, matcher, 3, func(context.Context, models.Task) error {
		attempts.Add(1)
		return models.ErrNonRetryable
	})
	time.Sleep(150 * time.Millisecond)
	stop()
	if attempts.Load() != 1 {
		t.Fatalf("got %d attempts want 1", attempts.Load())
	}
}

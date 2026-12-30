package matching_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

type idleStore struct {
	*memory.Store
	idle chan struct{}
}

func (s *idleStore) ClaimNext(ctx context.Context, queueName string, lease time.Duration) (models.Task, error) {
	task, err := s.Store.ClaimNext(ctx, queueName, lease)
	if errors.Is(err, models.ErrQueueEmpty) {
		s.idle <- struct{}{}
	}
	return task, err
}

func TestServiceEnqueueWakesWaitingPoller(t *testing.T) {
	store := &idleStore{Store: memory.NewStore(), idle: make(chan struct{}, 10)}
	svc := matching.NewService(store)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	type pollResult struct {
		task models.Task
		err  error
	}
	polled := make(chan pollResult, 1)
	go func() {
		task, err := svc.Poll(ctx, models.QueueIndexing)
		polled <- pollResult{task, err}
	}()
	<-store.idle

	matched, err := svc.Enqueue(ctx, models.Task{ID: "task-sync", QueueName: models.QueueIndexing})
	if err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	if !matched {
		t.Fatalf("expected the waiting poller to be woken")
	}
	got := <-polled
	if got.err != nil || got.task.ID != "task-sync" {
		t.Fatalf("got task %q err=%v want task-sync", got.task.ID, got.err)
	}
}

func TestServiceConcurrentPollersReceiveEveryTask(t *testing.T) {
	const pollers, tasks = 8, 400
	svc := matching.NewService(memory.NewStore())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	received := make(chan string, tasks)
	for range pollers {
		go func() {
			for {
				task, err := svc.Poll(ctx, models.QueueIndexing)
				if err != nil {
					return
				}
				received <- task.ID
			}
		}()
	}
	for i := range tasks {
		if _, err := svc.Enqueue(ctx, models.Task{ID: fmt.Sprintf("task-%d", i), QueueName: models.QueueIndexing}); err != nil {
			t.Fatalf("enqueue failed: %v", err)
		}
	}

	seen := make(map[string]struct{}, tasks)
	for len(seen) < tasks {
		select {
		case id := <-received:
			if _, dup := seen[id]; dup {
				t.Fatalf("task %s delivered twice", id)
			}
			seen[id] = struct{}{}
		case <-ctx.Done():
			t.Fatalf("got %d tasks want %d", len(seen), tasks)
		}
	}
}

func TestServicePersistsWhenNoPoller(t *testing.T) {
	store := memory.NewStore()
	svc := matching.NewService(store)
	ctx := context.Background()

	matched, err := svc.Enqueue(ctx, models.Task{
		ID:        "task-persisted",
		QueueName: models.QueueExtraction,
	})
	if err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	if matched {
		t.Fatalf("expected task to persist when no poller waits")
	}

	task, err := svc.Poll(ctx, models.QueueExtraction)
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	if task.ID != "task-persisted" {
		t.Fatalf("got task %q want task-persisted", task.ID)
	}
}

func TestServicePollCanceled(t *testing.T) {
	svc := matching.NewService(memory.NewStore())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := svc.Poll(ctx, models.QueueReflection)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got error %v want context.DeadlineExceeded", err)
	}
}

func TestServiceRequeueReturnsHeldTask(t *testing.T) {
	svc := matching.NewService(memory.NewStore())
	ctx := context.Background()
	if _, err := svc.Enqueue(ctx, models.Task{ID: "task-retry", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	held, err := svc.Poll(ctx, models.QueueIndexing)
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	if err := svc.Requeue(ctx, held, 1, time.Now().UTC().Add(-time.Second)); err != nil {
		t.Fatalf("requeue failed: %v", err)
	}

	claimed, err := svc.Poll(ctx, models.QueueIndexing)
	if err != nil || claimed.ID != held.ID || claimed.RetryCount != 1 {
		t.Fatalf("got task %+v err=%v want id=%s retry_count=1", claimed, err, held.ID)
	}
}

func TestServiceReclaimsTaskFromDeadWorker(t *testing.T) {
	svc := matching.NewService(memory.NewStore(), matching.WithTaskLease(time.Nanosecond))
	ctx := context.Background()
	const maxRetries = 1
	if _, err := svc.Enqueue(ctx, models.Task{ID: "abandoned", QueueName: models.QueueIndexing}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	dead, err := svc.Poll(ctx, models.QueueIndexing)
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	time.Sleep(time.Millisecond)

	reclaimed, err := svc.ReclaimExpired(ctx, maxRetries)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].Status != models.TaskStatusPending {
		t.Fatalf("got reclaimed %+v err=%v want one pending task", reclaimed, err)
	}
	retried, err := svc.Poll(ctx, models.QueueIndexing)
	if err != nil || retried.ID != dead.ID || retried.RetryCount != 1 {
		t.Fatalf("got task %+v err=%v want second attempt of %s", retried, err, dead.ID)
	}

	for name, call := range map[string]func() error{
		"extend":  func() error { return svc.ExtendLease(ctx, dead) },
		"fail":    func() error { return svc.Fail(ctx, dead) },
		"requeue": func() error { return svc.Requeue(ctx, dead, 1, time.Now()) },
	} {
		if err := call(); !errors.Is(err, models.ErrTaskLost) {
			t.Fatalf("%s by the dead worker: got %v want ErrTaskLost", name, err)
		}
	}

	reclaimed, err = svc.ReclaimExpired(ctx, maxRetries)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].Status != models.TaskStatusFailed {
		t.Fatalf("got reclaimed %+v err=%v want one failed task", reclaimed, err)
	}
}

func TestPollFindsTasksAddedByAnotherProcess(t *testing.T) {
	store := memory.NewStore()
	frontend := matching.NewService(store)
	worker := matching.NewService(store, matching.WithRecheckInterval(5*time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	polled := make(chan models.Task, 1)
	go func() {
		task, _ := worker.Poll(ctx, models.QueueIndexing)
		polled <- task
	}()
	for worker.WaiterCount(models.QueueIndexing) == 0 {
		time.Sleep(time.Millisecond)
	}
	if _, err := frontend.Enqueue(ctx, models.Task{ID: "remote", QueueName: models.QueueIndexing}); err != nil {
		t.Fatal(err)
	}
	if task := <-polled; task.ID != "remote" {
		t.Fatalf("got task %q want remote", task.ID)
	}
	if waiting := worker.WaiterCount(models.QueueIndexing); waiting != 0 {
		t.Fatalf("got %d waiters left want 0", waiting)
	}
}

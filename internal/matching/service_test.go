package matching_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func TestServiceSyncMatch(t *testing.T) {
	store := memory.NewStore()
	svc := matching.NewService(store)

	pollDone := make(chan models.Task, 1)
	pollErr := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	go func() {
		task, err := svc.Poll(ctx, models.QueueIndexing)
		if err != nil {
			pollErr <- err
			return
		}
		pollDone <- task
	}()

	var matched bool
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		ok, err := svc.Enqueue(ctx, models.Task{
			ID:        "task-sync",
			QueueName: models.QueueIndexing,
		})
		if err != nil {
			t.Fatalf("enqueue failed: %v", err)
		}
		if ok {
			matched = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !matched {
		t.Fatalf("expected synchronous handoff")
	}

	select {
	case task := <-pollDone:
		if task.ID != "task-sync" {
			t.Fatalf("got task %q want task-sync", task.ID)
		}
	case err := <-pollErr:
		t.Fatalf("poll failed: %v", err)
	case <-ctx.Done():
		t.Fatalf("timed out waiting for polled task")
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

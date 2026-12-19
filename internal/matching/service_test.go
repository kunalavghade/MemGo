package matching_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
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

	for svc.WaiterCount(models.QueueIndexing) == 0 {
		if ctx.Err() != nil {
			t.Fatalf("timed out waiting for poller registration")
		}
		runtime.Gosched()
	}

	var (
		matched bool
		wantID  string
	)
	for attempt := 0; attempt < 50 && !matched; attempt++ {
		wantID = fmt.Sprintf("task-sync-%d", attempt)
		ok, err := svc.Enqueue(ctx, models.Task{
			ID:        wantID,
			QueueName: models.QueueIndexing,
		})
		if err != nil {
			t.Fatalf("enqueue failed: %v", err)
		}
		matched = ok
		if !matched {
			runtime.Gosched()
		}
	}
	if !matched {
		t.Fatalf("expected synchronous handoff")
	}

	select {
	case task := <-pollDone:
		if task.ID != wantID {
			t.Fatalf("got task %q want %q", task.ID, wantID)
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

func TestServiceRequeuePersistsSyncMatchedTask(t *testing.T) {
	store := memory.NewStore()
	svc := matching.NewService(store)
	ctx := context.Background()

	task := models.Task{
		ID:        "task-sync-retry",
		QueueName: models.QueueIndexing,
		Payload:   map[string]any{"memory_id": "m-1"},
	}
	if err := svc.Requeue(ctx, task, 1, time.Now().UTC().Add(-time.Second)); err != nil {
		t.Fatalf("requeue failed: %v", err)
	}

	claimed, err := svc.Poll(ctx, models.QueueIndexing)
	if err != nil {
		t.Fatalf("poll failed: %v", err)
	}
	if claimed.ID != task.ID || claimed.RetryCount != 1 {
		t.Fatalf("got task %+v want id=%s retry_count=1", claimed, task.ID)
	}
}

package worker_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
)

func TestConflictResolverMergeAndKeepExisting(t *testing.T) {
	store := memory.NewStore()
	hist := history.NewService(store)
	matcher := matching.NewService(store)
	ctx := context.Background()

	ev, err := hist.Append(ctx, history.AppendRequest{
		MemoryID:        "mem-c1",
		TenantID:        "t-1",
		EventType:       models.EventMemoryCreated,
		ExpectedVersion: 0,
	})
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	if _, err := store.Create(ctx, models.Memory{
		ID:          "mem-c1",
		TenantID:    "t-1",
		MemoryType:  models.MemoryTypePreference,
		Content:     "prefers Go",
		Version:     ev.Version,
		LastEventID: ev.EventID,
	}); err != nil {
		t.Fatalf("create: %v", err)
	}

	resolver := worker.NewConflictResolver(worker.ConflictResolverDeps{
		Completer: stubCompleter{output: "```json\n{\"action\":\"merge\",\"content\":\"prefers Go and Python\"}\n```"},
		Metadata:  store,
		History:   hist,
		Matching:  matcher,
	})

	err = resolver.HandleTask(ctx, models.Task{
		ID:        "c-task-1",
		QueueName: models.QueueConflict,
		Payload: map[string]any{
			"tenant_id":         "t-1",
			"memory_id":         "mem-c1",
			"candidate_content": "prefers Python",
		},
	})
	if err != nil {
		t.Fatalf("merge conflict task: %v", err)
	}

	updated, err := store.GetByID(ctx, "t-1", "mem-c1")
	if err != nil {
		t.Fatalf("get updated: %v", err)
	}
	if updated.Version != 2 || updated.Content != "prefers Go and Python" {
		t.Fatalf("unexpected updated memory: %+v", updated)
	}

	idxTask, err := matcher.Poll(ctx, models.QueueIndexing)
	if err != nil || idxTask.Payload["memory_id"] != "mem-c1" {
		t.Fatalf("expected indexing task for mem-c1, got task=%+v err=%v", idxTask, err)
	}

	keepResolver := worker.NewConflictResolver(worker.ConflictResolverDeps{
		Completer: stubCompleter{output: `{"action":"keep_existing","content":""}`},
		Metadata:  store,
		History:   hist,
		Matching:  matcher,
	})
	err = keepResolver.HandleTask(ctx, models.Task{
		ID:        "c-task-2",
		QueueName: models.QueueConflict,
		Payload: map[string]any{
			"tenant_id":         "t-1",
			"memory_id":         "mem-c1",
			"candidate_content": "prefers Java",
		},
	})
	if err != nil {
		t.Fatalf("keep_existing conflict task: %v", err)
	}
	afterKeep, _ := store.GetByID(ctx, "t-1", "mem-c1")
	if afterKeep.Version != 2 || afterKeep.Content != "prefers Go and Python" {
		t.Fatalf("expected memory unchanged after keep_existing, got %+v", afterKeep)
	}
}

func TestConflictResolverRejectsInvalidPayload(t *testing.T) {
	resolver := worker.NewConflictResolver(worker.ConflictResolverDeps{
		Completer: stubCompleter{output: `{"action":"keep_existing"}`},
	})
	err := resolver.HandleTask(context.Background(), models.Task{
		ID:      "bad",
		Payload: map[string]any{"tenant_id": "t-1"},
	})
	if !errors.Is(err, models.ErrNonRetryable) {
		t.Fatalf("got error %v want ErrNonRetryable", err)
	}
}

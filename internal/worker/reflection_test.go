package worker_test

import (
	"context"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
)

func TestReflectorSweepExpired(t *testing.T) {
	store := memory.NewStore()
	hist := history.NewService(store)
	matcher := matching.NewService(store)
	ctx := context.Background()

	past := time.Now().UTC().Add(-time.Hour)
	future := time.Now().UTC().Add(time.Hour)

	expiredMem := models.Memory{
		ID:         "mem-expired",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypeEpisodic,
		Content:    "old session note",
		Version:    1,
		ExpiresAt:  &past,
	}
	activeMem := models.Memory{
		ID:         "mem-active",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypeSemantic,
		Content:    "keep this",
		Version:    1,
		ExpiresAt:  &future,
	}

	for _, m := range []models.Memory{expiredMem, activeMem} {
		ev, err := hist.Append(ctx, history.AppendRequest{
			MemoryID:        m.ID,
			TenantID:        m.TenantID,
			EventType:       models.EventMemoryCreated,
			ExpectedVersion: 0,
		})
		if err != nil {
			t.Fatalf("append %s: %v", m.ID, err)
		}
		m.LastEventID = ev.EventID
		if _, err := store.Create(ctx, m); err != nil {
			t.Fatalf("create %s: %v", m.ID, err)
		}
	}

	reflector := worker.NewReflector(worker.ReflectorDeps{
		Expiry:    store,
		Metadata:  store,
		History:   hist,
		Matching:  matcher,
		BatchSize: 10,
	})

	if err := reflector.HandleTask(ctx, models.Task{ID: "refl-1", QueueName: models.QueueReflection}); err != nil {
		t.Fatalf("reflection task failed: %v", err)
	}

	if _, err := store.GetByID(ctx, "t-1", "mem-expired"); err == nil {
		t.Fatalf("expected expired memory to be deleted")
	}
	if _, err := store.GetByID(ctx, "t-1", "mem-active"); err != nil {
		t.Fatalf("expected active memory to remain, got err=%v", err)
	}

	task, err := matcher.Poll(ctx, models.QueueIndexing)
	if err != nil {
		t.Fatalf("expected delete projection task in queue, got err=%v", err)
	}
	if task.Payload["memory_id"] != "mem-expired" || task.Payload["event_type"] != models.EventMemoryDeleted {
		t.Fatalf("unexpected delete projection task payload: %+v", task.Payload)
	}
}

func TestReflectorRunScheduler(t *testing.T) {
	store := memory.NewStore()
	matcher := matching.NewService(store)
	reflector := worker.NewReflector(worker.ReflectorDeps{
		Matching:  matcher,
		BatchSize: 25,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		reflector.RunScheduler(ctx, 15*time.Millisecond, nil)
	}()

	task, err := matcher.Poll(ctx, models.QueueReflection)
	if err != nil {
		t.Fatalf("expected scheduled reflection task, got err=%v", err)
	}
	if task.QueueName != models.QueueReflection || task.ID == "" {
		t.Fatalf("unexpected scheduled task: %+v", task)
	}
	cancel()
	<-done
}

func TestReflectorCompressMemories(t *testing.T) {
	store := memory.NewStore()
	hist := history.NewService(store)
	matcher := matching.NewService(store)
	ctx := context.Background()

	ids := []string{"old-1", "old-2"}
	for _, id := range ids {
		ev, err := hist.Append(ctx, history.AppendRequest{
			MemoryID:        id,
			TenantID:        "t-c",
			EventType:       models.EventMemoryCreated,
			ExpectedVersion: 0,
		})
		if err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
		if _, err := store.Create(ctx, models.Memory{
			ID:          id,
			TenantID:    "t-c",
			MemoryType:  models.MemoryTypeEpisodic,
			Content:     "note " + id,
			Version:     ev.Version,
			LastEventID: ev.EventID,
		}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}

	reflector := worker.NewReflector(worker.ReflectorDeps{
		Metadata:  store,
		History:   hist,
		Matching:  matcher,
		Completer: stubCompleter{output: "Combined note about old-1 and old-2."},
	})

	err := reflector.HandleTask(ctx, models.Task{
		ID:        "comp-1",
		QueueName: models.QueueReflection,
		Payload: map[string]any{
			"action":     "compress",
			"tenant_id":  "t-c",
			"memory_ids": []any{"old-1", "old-2"},
		},
	})
	if err != nil {
		t.Fatalf("compress task failed: %v", err)
	}

	for _, id := range ids {
		if _, err := store.GetByID(ctx, "t-c", id); err == nil {
			t.Fatalf("expected original memory %s to be deleted", id)
		}
	}
	events, err := hist.ListSince(ctx, "t-c", 0, 20)
	if err != nil || len(events) != 5 {
		t.Fatalf("expected 5 events (2 create + 1 summary create + 2 delete), got %d err=%v", len(events), err)
	}
}

func TestReflectorDeduplicateMemories(t *testing.T) {
	store := memory.NewStore()
	hist := history.NewService(store)
	matcher := matching.NewService(store)
	ctx := context.Background()
	now := time.Now().UTC()

	inputs := []models.Memory{
		{ID: "dup-low", TenantID: "t-d", MemoryType: models.MemoryTypeSemantic, Content: "Prefers  Go   channels", Importance: 0.4, UpdatedAt: now},
		{ID: "dup-high", TenantID: "t-d", MemoryType: models.MemoryTypeSemantic, Content: "prefers go channels", Importance: 0.9, UpdatedAt: now.Add(-time.Hour)},
		{ID: "unique", TenantID: "t-d", MemoryType: models.MemoryTypeSemantic, Content: "lives in Pune", Importance: 0.5, UpdatedAt: now},
	}
	for _, m := range inputs {
		ev, err := hist.Append(ctx, history.AppendRequest{
			MemoryID:        m.ID,
			TenantID:        m.TenantID,
			EventType:       models.EventMemoryCreated,
			ExpectedVersion: 0,
		})
		if err != nil {
			t.Fatalf("append %s: %v", m.ID, err)
		}
		m.Version = ev.Version
		m.LastEventID = ev.EventID
		if _, err := store.Create(ctx, m); err != nil {
			t.Fatalf("create %s: %v", m.ID, err)
		}
	}

	reflector := worker.NewReflector(worker.ReflectorDeps{
		Metadata: store,
		History:  hist,
		Matching: matcher,
	})
	if err := reflector.HandleTask(ctx, models.Task{
		ID:        "dedup-1",
		QueueName: models.QueueReflection,
		Payload: map[string]any{
			"action":    "deduplicate",
			"tenant_id": "t-d",
		},
	}); err != nil {
		t.Fatalf("deduplicate task failed: %v", err)
	}

	if _, err := store.GetByID(ctx, "t-d", "dup-low"); err == nil {
		t.Fatalf("expected lower-importance duplicate dup-low to be deleted")
	}
	if _, err := store.GetByID(ctx, "t-d", "dup-high"); err != nil {
		t.Fatalf("expected higher-importance dup-high to be kept, got %v", err)
	}
	if _, err := store.GetByID(ctx, "t-d", "unique"); err != nil {
		t.Fatalf("expected unique memory to be kept, got %v", err)
	}
	task, err := matcher.Poll(ctx, models.QueueIndexing)
	if err != nil {
		t.Fatalf("expected delete projection task, got %v", err)
	}
	if task.Payload["memory_id"] != "dup-low" || task.Payload["event_type"] != models.EventMemoryDeleted {
		t.Fatalf("unexpected dedup projection task: %+v", task.Payload)
	}
}

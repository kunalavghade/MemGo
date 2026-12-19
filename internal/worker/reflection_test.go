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

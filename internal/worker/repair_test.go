package worker_test

import (
	"context"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
)

type textEmbedder struct{ texts []string }

func (e *textEmbedder) ModelID() string { return "m" }
func (e *textEmbedder) Dimensions() int { return 2 }
func (e *textEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	e.texts = append(e.texts, texts...)
	return [][]float32{{2, 0}, {0, 5}}[:len(texts)], nil
}

func appendEvent(t *testing.T, store *memory.Store, memoryID string, eventType models.EventType, version int64, payload map[string]any) {
	t.Helper()
	_, err := store.Append(context.Background(), models.HistoryEvent{MemoryID: memoryID, TenantID: "t-1", EventType: eventType, Version: version, Payload: payload, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRepairRestoresOnlyLostMemories(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	appendEvent(t, store, "lost", models.EventMemoryCreated, 1, map[string]any{"memory_type": "profile", "content": "old"})
	appendEvent(t, store, "lost", models.EventMemoryUpdated, 2, map[string]any{"memory_type": "profile", "content": "allergic to nuts"})
	appendEvent(t, store, "deleted", models.EventMemoryCreated, 1, map[string]any{"content": "forget me"})
	appendEvent(t, store, "deleted", models.EventMemoryDeleted, 2, nil)
	appendEvent(t, store, "present", models.EventMemoryCreated, 1, map[string]any{"content": "still here"})
	if _, err := store.Create(ctx, models.Memory{ID: "present", TenantID: "t-1", Content: "still here", Version: 1}); err != nil {
		t.Fatal(err)
	}

	deps := worker.RepairDeps{Events: store, Metadata: store, History: history.NewService(store), Matching: matching.NewService(store)}
	report, err := worker.RepairTenant(ctx, deps, "t-1")
	if err != nil || report.MemoriesRestored != 1 {
		t.Fatalf("got report=%+v err=%v want 1 restored", report, err)
	}
	again, err := worker.RepairTenant(ctx, deps, "t-1")
	if err != nil || again.MemoriesRestored != 0 {
		t.Fatalf("second repair got %+v err=%v want nothing restored", again, err)
	}

	ids, err := store.FilterIDs(ctx, "t-1", nil, 0)
	if err != nil || len(ids) != 2 {
		t.Fatalf("got ids=%v err=%v want 2", ids, err)
	}
	memories, err := store.GetByIDs(ctx, "t-1", ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range memories {
		if m.ID != "present" && (m.Content != "allergic to nuts" || m.MemoryType != models.MemoryTypeProfile) {
			t.Fatalf("restored wrong content %+v", m)
		}
	}
}

func TestProjectorEmbedsEarlierTurnsOfSession(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	start := time.Now()
	for i, content := range []string{"first", "second", "third", "fourth"} {
		if _, err := store.Create(ctx, models.Memory{ID: content, TenantID: "t-1", Content: content, SessionID: "s", Version: 1, CreatedAt: start.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	embedder := &textEmbedder{}
	projector := worker.NewProjector(worker.ProjectorDeps{Metadata: store, Vector: store, Embedder: embedder, Sessions: store, ContextTurns: 2})
	err := projector.HandleTask(ctx, models.Task{ID: "t", Payload: map[string]any{"tenant_id": "t-1", "memory_id": "fourth", "event_id": int64(4)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(embedder.texts) != 2 || embedder.texts[0] != "fourth" || embedder.texts[1] != "second\nthird\nfourth" {
		t.Fatalf("got texts %q", embedder.texts)
	}
	hits, err := store.Search(ctx, storage.IndexSpec{TenantID: "t-1"}, storage.VectorQuery{Embedding: []float32{1, 1}, Limit: 1})
	if err != nil || len(hits) != 1 || hits[0].Score < 0.999 {
		t.Fatalf("vector should weigh both texts equally, got %+v err=%v", hits, err)
	}
}

func TestBackfillSkipsMemoriesDeletedLater(t *testing.T) {
	store := memory.NewStore()
	appendEvent(t, store, "gone", models.EventMemoryCreated, 1, map[string]any{"content": "x"})
	appendEvent(t, store, "gone", models.EventMemoryDeleted, 2, nil)
	projector := worker.NewProjector(worker.ProjectorDeps{Metadata: store, Vector: store, Embedder: &textEmbedder{}, Checkpoints: store})
	processed, err := projector.BackfillTenant(context.Background(), store, worker.BackfillRequest{TenantID: "t-1", Profile: storage.Profile{Name: "p"}, BatchSize: 10})
	if err != nil || processed != 2 {
		t.Fatalf("got processed=%d err=%v want 2", processed, err)
	}
}

func TestConflictKeepsNewFactWhenTargetWasDeleted(t *testing.T) {
	store := memory.NewStore()
	ctx := context.Background()
	resolver := worker.NewConflictResolver(worker.ConflictResolverDeps{
		Completer: stubCompleter{}, Metadata: store, History: history.NewService(store), Matching: matching.NewService(store),
	})
	task := models.Task{ID: "c-1", Payload: map[string]any{
		"tenant_id": "t-1", "memory_id": "gone", "candidate_content": "moved to Pune", "memory_type": "profile", "session_id": "s", "importance": 0.7,
	}}
	for range 2 {
		if err := resolver.HandleTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	ids, _ := store.FilterIDs(ctx, "t-1", nil, 0)
	if len(ids) != 1 {
		t.Fatalf("got %d memories want exactly 1", len(ids))
	}
	saved, _ := store.GetByID(ctx, "t-1", ids[0])
	if saved.Content != "moved to Pune" || saved.SessionID != "s" || saved.MemoryType != models.MemoryTypeProfile {
		t.Fatalf("unexpected memory %+v", saved)
	}
}

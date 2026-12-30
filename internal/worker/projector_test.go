package worker_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
)

type stubEmbedder struct {
	err   error
	calls int
}

func (e *stubEmbedder) ModelID() string { return "bge-small" }
func (e *stubEmbedder) Dimensions() int { return 2 }
func (e *stubEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	e.calls++
	if e.err != nil {
		return nil, e.err
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{0.6, 0.8}
	}
	return out, nil
}

type lexicalAdapter struct {
	store *memory.Store
}

func (a lexicalAdapter) Name() string                       { return a.store.Name() }
func (a lexicalAdapter) Capabilities() storage.Capabilities { return a.store.Capabilities() }
func (a lexicalAdapter) UpsertBatch(ctx context.Context, tenantID string, docs []models.LexicalDoc) error {
	return a.store.UpsertLexicalBatch(ctx, tenantID, docs)
}
func (a lexicalAdapter) DeleteBatch(ctx context.Context, tenantID string, ids []string) error {
	return a.store.DeleteLexicalBatch(ctx, tenantID, ids)
}
func (a lexicalAdapter) Search(ctx context.Context, tenantID string, query storage.LexicalQuery) ([]models.ScoredHit, error) {
	return a.store.SearchLexical(ctx, tenantID, query)
}
func (a lexicalAdapter) Close() error { return nil }

func TestProjectorCreateReplayAndDelete(t *testing.T) {
	store := memory.NewStore()
	embedder := &stubEmbedder{}
	router, err := storage.NewRouter("local-default", []storage.Profile{{
		Name:      "local-default",
		Vector:    storage.BackendConfig{Provider: "in-memory", Metric: storage.MetricCosine},
		Isolation: storage.IsolationSharedFilter,
	}}, nil)
	if err != nil {
		t.Fatalf("new router: %v", err)
	}

	projector := worker.NewProjector(worker.ProjectorDeps{
		Metadata:    store,
		Vector:      store,
		Lexical:     lexicalAdapter{store: store},
		Graph:       store,
		Embedder:    embedder,
		Checkpoints: store,
		Router:      router,
	})

	ctx := context.Background()
	mem := models.Memory{
		ID:         "mem-1",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypePreference,
		Content:    "prefers Go",
		Version:    1,
	}
	if _, err := store.Create(ctx, mem); err != nil {
		t.Fatalf("create memory: %v", err)
	}

	task := models.Task{
		ID:        "task-1",
		QueueName: models.QueueIndexing,
		Payload: map[string]any{
			"tenant_id":   "t-1",
			"memory_id":   "mem-1",
			"memory_type": "preference",
			"event_type":  "MemoryCreated",
			"event_id":    float64(5),
		},
	}
	if err := projector.HandleTask(ctx, task); err != nil {
		t.Fatalf("handle create task: %v", err)
	}
	if embedder.calls != 1 {
		t.Fatalf("got %d embed calls want 1", embedder.calls)
	}

	cp, err := store.GetCheckpoint(ctx, "local-default", "t-1")
	if err != nil || cp != 5 {
		t.Fatalf("got checkpoint %d err=%v want 5", cp, err)
	}

	if err := projector.HandleTask(ctx, task); err != nil {
		t.Fatalf("replay task: %v", err)
	}
	if embedder.calls != 2 {
		t.Fatalf("expected out-of-order/replay task to project idempotently, got %d embed calls", embedder.calls)
	}

	earlierTask := models.Task{
		ID:        "task-earlier",
		QueueName: models.QueueIndexing,
		Payload: map[string]any{
			"tenant_id":   "t-1",
			"memory_id":   "mem-1",
			"memory_type": "preference",
			"event_type":  "MemoryCreated",
			"event_id":    int64(3),
		},
	}
	if err := projector.HandleTask(ctx, earlierTask); err != nil {
		t.Fatalf("out-of-order task: %v", err)
	}
	cpAfterEarlier, err := store.GetCheckpoint(ctx, "local-default", "t-1")
	if err != nil || cpAfterEarlier != 5 {
		t.Fatalf("checkpoint must not regress on earlier event_id, got %d err=%v want 5", cpAfterEarlier, err)
	}

	deleteTask := models.Task{
		ID:        "task-2",
		QueueName: models.QueueIndexing,
		Payload: map[string]any{
			"tenant_id":  "t-1",
			"memory_id":  "mem-1",
			"event_type": "MemoryDeleted",
			"event_id":   int64(6),
		},
	}
	if err := projector.HandleTask(ctx, deleteTask); err != nil {
		t.Fatalf("handle delete task: %v", err)
	}

	hits, err := store.Search(ctx, storage.IndexSpec{TenantID: "t-1"}, storage.VectorQuery{
		Embedding: []float32{0.6, 0.8},
		Limit:     5,
	})
	if err != nil || len(hits) != 0 {
		t.Fatalf("expected 0 vector hits after delete, got %+v err=%v", hits, err)
	}
}

func TestProjectorRejectsMalformedPayload(t *testing.T) {
	projector := worker.NewProjector(worker.ProjectorDeps{})
	err := projector.HandleTask(context.Background(), models.Task{
		ID:      "bad",
		Payload: map[string]any{"tenant_id": "t-1"},
	})
	if !errors.Is(err, models.ErrNonRetryable) {
		t.Fatalf("got error %v want ErrNonRetryable", err)
	}
}

func TestProjectorSkipsMissingMemory(t *testing.T) {
	store := memory.NewStore()
	projector := worker.NewProjector(worker.ProjectorDeps{
		Metadata:    store,
		Vector:      store,
		Embedder:    &stubEmbedder{},
		Checkpoints: store,
	})
	err := projector.HandleTask(context.Background(), models.Task{
		ID: "task-missing",
		Payload: map[string]any{
			"tenant_id":  "t-gone",
			"memory_id":  "mem-gone",
			"event_type": "MemoryCreated",
			"event_id":   int64(1),
		},
	})
	if err != nil {
		t.Fatalf("expected nil for missing memory, got %v", err)
	}
}

func TestProjectorDoesNotAdvanceOnEmbedFailure(t *testing.T) {
	store := memory.NewStore()
	projector := worker.NewProjector(worker.ProjectorDeps{
		Metadata:    store,
		Vector:      store,
		Embedder:    &stubEmbedder{err: errors.New("upstream timeout")},
		Checkpoints: store,
	})

	ctx := context.Background()
	if _, err := store.Create(ctx, models.Memory{
		ID:         "mem-2",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypeSemantic,
		Content:    "memgo uses postgres",
		Version:    1,
	}); err != nil {
		t.Fatalf("create memory: %v", err)
	}

	err := projector.HandleTask(ctx, models.Task{
		ID: "task-fail",
		Payload: map[string]any{
			"tenant_id": "t-1",
			"memory_id": "mem-2",
			"event_id":  int64(9),
		},
	})
	if err == nil || errors.Is(err, models.ErrNonRetryable) {
		t.Fatalf("expected retryable error, got %v", err)
	}
	cp, _ := store.GetCheckpoint(ctx, "local-default", "t-1")
	if cp != 0 {
		t.Fatalf("checkpoint should stay 0 on failure, got %d", cp)
	}
}

func TestProjectorBackfillTenant(t *testing.T) {
	store := memory.NewStore()
	embedder := &stubEmbedder{}
	projector := worker.NewProjector(worker.ProjectorDeps{
		Metadata:    store,
		Vector:      store,
		Lexical:     lexicalAdapter{store: store},
		Embedder:    embedder,
		Checkpoints: store,
	})
	ctx := context.Background()

	for _, id := range []string{"m-1", "m-2", "m-3"} {
		_, err := store.Create(ctx, models.Memory{
			ID:         id,
			TenantID:   "t-bf",
			MemoryType: models.MemoryTypeEpisodic,
			Content:    "event " + id,
			Version:    1,
		})
		if err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
		_, err = store.Append(ctx, models.HistoryEvent{
			MemoryID:  id,
			TenantID:  "t-bf",
			EventType: models.EventMemoryCreated,
			Version:   1,
		})
		if err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}

	profile := storage.Profile{Name: "target-chroma", Isolation: storage.IsolationCollectionPerTenant}
	processed, err := projector.BackfillTenant(ctx, store, worker.BackfillRequest{TenantID: "t-bf", Profile: profile, BatchSize: 2})
	if err != nil {
		t.Fatalf("backfill failed: %v", err)
	}
	if processed != 3 {
		t.Fatalf("got processed %d want 3", processed)
	}
	cp, _ := store.GetCheckpoint(ctx, "target-chroma", "t-bf")
	if cp != 3 {
		t.Fatalf("got checkpoint %d want 3", cp)
	}

	for name, tc := range map[string]struct {
		fromStart bool
		want      int
	}{"resumes": {want: 0}, "starts over": {fromStart: true, want: 3}} {
		req := worker.BackfillRequest{TenantID: "t-bf", Profile: profile, BatchSize: 2, FromStart: tc.fromStart}
		if again, err := projector.BackfillTenant(ctx, store, req); err != nil || again != tc.want {
			t.Fatalf("%s: got %d err=%v want %d", name, again, err, tc.want)
		}
	}
}

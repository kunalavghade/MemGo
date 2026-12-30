package worker_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
	"github.com/kunalavghade/MemGo/llmcpp"
)

type stubCompleter struct {
	output string
	err    error
}

func (c stubCompleter) Complete(_ context.Context, _ []llmcpp.ChatMessage) (string, error) {
	return c.output, c.err
}

func TestExtractorParsesPersistsAndReplaysIdempotently(t *testing.T) {
	store := memory.NewStore()
	hist := history.NewService(store)
	matcher := matching.NewService(store)
	extractor := worker.NewExtractor(worker.ExtractorDeps{
		Completer: stubCompleter{
			output: "```json\n" +
				`[{"memory_type":"preference","content":"prefers Go","importance":1.4},` +
				`{"memory_type":"unknown","content":"lives in Pune","importance":-0.2},` +
				`{"memory_type":"skill","content":"ignored third","importance":0.5}]` +
				"\n```",
		},
		Metadata: store,
		History:  hist,
		Matching: matcher,
		MaxFacts: 2,
	})

	ctx := context.Background()
	task := models.Task{
		ID:        "extract-1",
		QueueName: models.QueueExtraction,
		Payload: map[string]any{
			"tenant_id": "t-1",
			"text":      "I prefer Go and live in Pune.",
		},
	}

	if err := extractor.HandleTask(ctx, task); err != nil {
		t.Fatalf("handle extract task: %v", err)
	}

	events, err := hist.ListSince(ctx, "t-1", 0, 10)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events want 2", len(events))
	}

	if err := extractor.HandleTask(ctx, task); err != nil {
		t.Fatalf("replay extract task: %v", err)
	}
	eventsAfterReplay, err := hist.ListSince(ctx, "t-1", 0, 10)
	if err != nil {
		t.Fatalf("list events after replay: %v", err)
	}
	if len(eventsAfterReplay) != 2 {
		t.Fatalf("expected idempotent replay with 2 events, got %d", len(eventsAfterReplay))
	}

	idxTask, err := matcher.Poll(ctx, models.QueueIndexing)
	if err != nil {
		t.Fatalf("poll indexing task: %v", err)
	}
	mem, err := store.GetByID(ctx, "t-1", idxTask.Payload["memory_id"].(string))
	if err != nil {
		t.Fatalf("get extracted memory: %v", err)
	}
	if mem.MemoryType != models.MemoryTypePreference || mem.Importance != 1.0 {
		t.Fatalf("unexpected memory: %+v", mem)
	}
}

func TestExtractorRejectsInvalidPayload(t *testing.T) {
	extractor := worker.NewExtractor(worker.ExtractorDeps{
		Completer: stubCompleter{output: "[]"},
	})
	err := extractor.HandleTask(context.Background(), models.Task{
		ID:      "bad",
		Payload: map[string]any{"tenant_id": "t-1"},
	})
	if !errors.Is(err, models.ErrNonRetryable) {
		t.Fatalf("got error %v want ErrNonRetryable", err)
	}
}

func TestExtractorRoutesDuplicateToConflictQueue(t *testing.T) {
	store := memory.NewStore()
	hist := history.NewService(store)
	matcher := matching.NewService(store)
	ctx := context.Background()

	if _, err := store.Create(ctx, models.Memory{ID: "mem-existing", TenantID: "t-1", Content: "prefers Go"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertBatch(ctx, storage.IndexSpec{TenantID: "t-1"}, []storage.VectorRecord{{
		MemoryID:   "mem-existing",
		TenantID:   "t-1",
		MemoryType: models.MemoryTypePreference,
		Version:    1,
		Embedding:  []float32{0.6, 0.8},
	}}); err != nil {
		t.Fatalf("seed vector: %v", err)
	}

	extractor := worker.NewExtractor(worker.ExtractorDeps{
		Completer:      stubCompleter{output: `[{"memory_type":"preference","content":"really prefers Go","importance":0.9}]`},
		Metadata:       store,
		History:        hist,
		Matching:       matcher,
		Embedder:       &stubEmbedder{},
		Vector:         store,
		DedupThreshold: 0.85,
	})

	err := extractor.HandleTask(ctx, models.Task{
		ID:        "extract-dup",
		QueueName: models.QueueExtraction,
		Payload:   map[string]any{"tenant_id": "t-1", "text": "I really prefer Go"},
	})
	if err != nil {
		t.Fatalf("handle extract dup: %v", err)
	}

	events, err := hist.ListSince(ctx, "t-1", 0, 10)
	if err != nil || len(events) != 0 {
		t.Fatalf("expected no new memory created on duplicate, got events=%+v err=%v", events, err)
	}

	conflictTask, err := matcher.Poll(ctx, models.QueueConflict)
	if err != nil {
		t.Fatalf("expected conflict task enqueued, got err=%v", err)
	}
	if conflictTask.Payload["memory_id"] != "mem-existing" || conflictTask.Payload["candidate_content"] != "really prefers Go" {
		t.Fatalf("unexpected conflict payload: %+v", conflictTask.Payload)
	}
}

func TestExtractorExtractsRelationsToGraph(t *testing.T) {
	store := memory.NewStore()
	hist := history.NewService(store)
	matcher := matching.NewService(store)
	ctx := context.Background()

	extractor := worker.NewExtractor(worker.ExtractorDeps{
		Completer: stubCompleter{
			output: `{"facts":[{"memory_type":"preference","content":"prefers Go","importance":0.9},{"memory_type":"semantic","content":"uses channels","importance":0.8}],"relations":[{"from_index":0,"to_index":1,"relation_type":"uses"}]}`,
		},
		Metadata: store,
		Graph:    store,
		History:  hist,
		Matching: matcher,
	})

	err := extractor.HandleTask(ctx, models.Task{
		ID:        "extract-graph",
		QueueName: models.QueueExtraction,
		Payload:   map[string]any{"tenant_id": "t-g", "text": "prefers Go and uses channels"},
	})
	if err != nil {
		t.Fatalf("handle extract graph task: %v", err)
	}

	events, err := hist.ListSince(ctx, "t-g", 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("expected 2 events, got %+v err=%v", events, err)
	}
	hits, err := store.Traverse(ctx, "t-g", []string{events[0].MemoryID}, 1, 5)
	if err != nil || len(hits) != 1 || hits[0].MemoryID != events[1].MemoryID {
		t.Fatalf("expected extracted edge %s -> %s, got hits=%+v err=%v", events[0].MemoryID, events[1].MemoryID, hits, err)
	}
}

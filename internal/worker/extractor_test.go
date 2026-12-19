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

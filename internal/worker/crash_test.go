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

const crashTenant = "t-crash"

var errCrash = errors.New("simulated crash")

// crashyStore fails the first commit, either before anything is saved or after everything is.
type crashyStore struct {
	*memory.Store
	crashBefore bool
	crashAfter  bool
}

func (s *crashyStore) Commit(ctx context.Context, commit models.Commit) ([]models.MemoryChange, error) {
	if s.crashBefore {
		s.crashBefore = false
		return nil, errCrash
	}
	applied, err := s.Store.Commit(ctx, commit)
	if s.crashAfter {
		s.crashAfter = false
		return nil, errCrash
	}
	return applied, err
}

type crashScenario struct {
	name    string
	queue   string
	payload map[string]any
	seed    []string
	want    []string
	// wantIndexTasks counts the projections that must be scheduled once the task has succeeded.
	wantIndexTasks int
	handler        func(store *crashyStore, hist *history.Service, matcher *matching.Service) worker.Handler
}

func crashScenarios() []crashScenario {
	return []crashScenario{
		{
			name:           "extract",
			queue:          models.QueueExtraction,
			payload:        map[string]any{"tenant_id": crashTenant, "text": "allergic to nuts, lives in Pune"},
			want:           []string{"allergic to nuts", "lives in Pune"},
			wantIndexTasks: 2,
			handler: func(store *crashyStore, hist *history.Service, matcher *matching.Service) worker.Handler {
				return worker.NewExtractor(worker.ExtractorDeps{
					Completer: stubCompleter{output: `[{"memory_type":"profile","content":"allergic to nuts"},{"memory_type":"profile","content":"lives in Pune"}]`},
					Metadata:  store, History: hist, Matching: matcher,
				}).HandleTask
			},
		},
		{
			name:           "resolve conflict",
			queue:          models.QueueConflict,
			payload:        map[string]any{"tenant_id": crashTenant, "memory_id": "m-0", "candidate_content": "lives in Mumbai"},
			seed:           []string{"lives in Pune"},
			want:           []string{"lives in Mumbai"},
			wantIndexTasks: 1,
			handler: func(store *crashyStore, hist *history.Service, matcher *matching.Service) worker.Handler {
				return worker.NewConflictResolver(worker.ConflictResolverDeps{
					Completer: stubCompleter{output: `{"action":"replace","content":"lives in Mumbai"}`},
					Metadata:  store, History: hist, Matching: matcher,
				}).HandleTask
			},
		},
		{
			name:           "compress",
			queue:          models.QueueReflection,
			payload:        map[string]any{"action": "compress", "tenant_id": crashTenant, "memory_ids": []any{"m-0", "m-1"}},
			seed:           []string{"likes tea", "likes coffee"},
			want:           []string{"likes tea and coffee"},
			wantIndexTasks: 3,
			handler: func(store *crashyStore, hist *history.Service, matcher *matching.Service) worker.Handler {
				return worker.NewReflector(worker.ReflectorDeps{
					Completer: stubCompleter{output: "likes tea and coffee"},
					Metadata:  store, History: hist, Matching: matcher,
				}).HandleTask
			},
		},
	}
}

func TestCrashDuringCommitNeverLosesMemory(t *testing.T) {
	crashes := map[string]func(*crashyStore){
		"before commit": func(s *crashyStore) { s.crashBefore = true },
		"after commit":  func(s *crashyStore) { s.crashAfter = true },
	}
	for _, scenario := range crashScenarios() {
		for crash, arm := range crashes {
			t.Run(scenario.name+" "+crash, func(t *testing.T) {
				runCrashScenario(t, scenario, arm)
			})
		}
	}
}

func runCrashScenario(t *testing.T, scenario crashScenario, arm func(*crashyStore)) {
	t.Helper()
	ctx := context.Background()
	store := &crashyStore{Store: memory.NewStore()}
	hist := history.NewService(store)
	matcher := matching.NewService(store, matching.WithTaskLease(1))
	seedMemories(t, hist, scenario.seed)
	if _, err := matcher.Enqueue(ctx, models.Task{ID: "crash-task", QueueName: scenario.queue, Payload: scenario.payload}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	arm(store)
	handler := scenario.handler(store, hist, matcher)

	first := claim(t, store, scenario.queue)
	if first == nil {
		t.Fatalf("expected the task to be claimable")
	}
	if err := handler(ctx, *first); !errors.Is(err, errCrash) {
		t.Fatalf("got %v want simulated crash", err)
	}

	if _, err := matcher.ReclaimExpired(ctx, 3); err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	if retry := claim(t, store, scenario.queue); retry != nil {
		if err := handler(ctx, *retry); err != nil {
			t.Fatalf("retry: %v", err)
		}
	}

	assertContents(t, store, scenario.want)
	indexTasks := 0
	for claim(t, store, models.QueueIndexing) != nil {
		indexTasks++
	}
	if indexTasks != scenario.wantIndexTasks {
		t.Fatalf("got %d index tasks want %d", indexTasks, scenario.wantIndexTasks)
	}
}

func claim(t *testing.T, store *crashyStore, queue string) *models.Task {
	t.Helper()
	task, err := store.ClaimNext(context.Background(), queue, 1)
	if errors.Is(err, models.ErrQueueEmpty) {
		return nil
	}
	if err != nil {
		t.Fatalf("claim from %s: %v", queue, err)
	}
	return &task
}

func seedMemories(t *testing.T, hist *history.Service, contents []string) {
	t.Helper()
	ids := []string{"m-0", "m-1"}
	for i, content := range contents {
		_, err := hist.Commit(context.Background(), history.CommitRequest{Changes: []history.ChangeRequest{{
			EventType: models.EventMemoryCreated,
			Memory:    models.Memory{ID: ids[i], TenantID: crashTenant, Content: content},
		}}})
		if err != nil {
			t.Fatalf("seed %s: %v", ids[i], err)
		}
	}
}

func assertContents(t *testing.T, store *crashyStore, want []string) {
	t.Helper()
	ctx := context.Background()
	ids, err := store.FilterIDs(ctx, crashTenant, nil, 0)
	if err != nil {
		t.Fatalf("list ids: %v", err)
	}
	memories, err := store.GetByIDs(ctx, crashTenant, ids)
	if err != nil {
		t.Fatalf("load memories: %v", err)
	}
	got := make(map[string]struct{}, len(memories))
	for _, memory := range memories {
		got[memory.Content] = struct{}{}
	}
	if len(memories) != len(want) {
		t.Fatalf("got memories %v want %v", got, want)
	}
	for _, content := range want {
		if _, ok := got[content]; !ok {
			t.Fatalf("lost memory %q, got %v", content, got)
		}
	}
}

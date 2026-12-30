package worker_test

import (
	"context"
	"testing"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
	"github.com/kunalavghade/MemGo/internal/worker"
)

type externalVectors struct {
	*memory.Store
	hits            []models.ScoredHit
	needsDimensions bool
	deletedWith     *storage.IndexSpec
}

func (v externalVectors) Capabilities() storage.Capabilities {
	return storage.Capabilities{NeedsDimensions: v.needsDimensions}
}

func (v externalVectors) Search(_ context.Context, _ storage.IndexSpec, query storage.VectorQuery) ([]models.ScoredHit, error) {
	return v.hits[:min(query.Limit, len(v.hits))], nil
}

func (v externalVectors) DeleteBatch(_ context.Context, spec storage.IndexSpec, _ []string) error {
	*v.deletedWith = spec
	return nil
}

type sizelessEmbedder struct{ stubEmbedder }

func (*sizelessEmbedder) Dimensions() int { return 0 }

func TestExtractorNeverMergesIntoAnotherAgentsMemory(t *testing.T) {
	store := memory.NewStore()
	ctx := t.Context()
	for id, agent := range map[string]string{"theirs": "agent-b", "mine": "agent-a"} {
		if _, err := store.Create(ctx, models.Memory{ID: id, TenantID: "t-1", AgentID: agent, Content: "prefers Go"}); err != nil {
			t.Fatal(err)
		}
	}
	theirs := models.ScoredHit{MemoryID: "theirs", Score: 0.99}
	mine := models.ScoredHit{MemoryID: "mine", Score: 0.95}

	for name, tc := range map[string]struct {
		hits       []models.ScoredHit
		wantTarget string
	}{
		"only another agent has it": {hits: []models.ScoredHit{theirs}},
		"own memory ranks second":   {hits: []models.ScoredHit{theirs, mine}, wantTarget: "mine"},
		"own memory is not close":   {hits: []models.ScoredHit{theirs, {MemoryID: "mine", Score: 0.2}}},
		"indexed memory is gone":    {hits: []models.ScoredHit{{MemoryID: "deleted", Score: 0.99}}},
	} {
		t.Run(name, func(t *testing.T) {
			queues := memory.NewStore()
			matcher := matching.NewService(queues)
			extractor := worker.NewExtractor(worker.ExtractorDeps{
				Completer: stubCompleter{output: `[{"memory_type":"preference","content":"likes Go","importance":0.9}]`},
				Metadata:  store,
				History:   history.NewService(queues),
				Matching:  matcher,
				Embedder:  &stubEmbedder{},
				Vector:    externalVectors{Store: store, hits: tc.hits},
			})
			task := models.Task{ID: "extract-1", Payload: map[string]any{"tenant_id": "t-1", "agent_id": "agent-a", "text": "I like Go"}}
			if err := extractor.HandleTask(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			depths, err := queues.QueueDepths(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			conflicts := 0
			for _, depth := range depths {
				if depth.Queue == models.QueueConflict {
					conflicts += int(depth.Tasks)
				}
			}
			if tc.wantTarget == "" {
				if conflicts != 0 {
					t.Fatalf("got %d conflict tasks want none", conflicts)
				}
				return
			}
			conflict, err := matcher.Poll(t.Context(), models.QueueConflict)
			if err != nil || conflict.Payload["memory_id"] != tc.wantTarget {
				t.Fatalf("got conflict %+v err=%v want target %s", conflict.Payload, err, tc.wantTarget)
			}
		})
	}
}

func TestDeleteUsesTheEmbeddingSizeWhenNoneIsConfigured(t *testing.T) {
	for name, tc := range map[string]struct {
		needsDimensions bool
		want            int
	}{
		"index named by size":     {needsDimensions: true, want: 2},
		"index not named by size": {want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			var used storage.IndexSpec
			projector := worker.NewProjector(worker.ProjectorDeps{
				Metadata: memory.NewStore(),
				Embedder: &sizelessEmbedder{},
				Vector:   externalVectors{Store: memory.NewStore(), needsDimensions: tc.needsDimensions, deletedWith: &used},
			})
			err := projector.HandleTask(t.Context(), models.Task{ID: "x", Payload: map[string]any{
				"tenant_id": "t-1", "memory_id": "m-1", "event_id": int64(1), "event_type": string(models.EventMemoryDeleted),
			}})
			if err != nil || used.Dimensions != tc.want {
				t.Fatalf("deleted with %d dimensions err=%v want %d", used.Dimensions, err, tc.want)
			}
		})
	}
}

type recordingVectors struct {
	*memory.Store
	written *storage.VectorRecord
}

func (v recordingVectors) UpsertBatch(_ context.Context, _ storage.IndexSpec, records []storage.VectorRecord) error {
	*v.written = records[0]
	return nil
}

func TestProjectorStoresTheOwnerWithTheVector(t *testing.T) {
	store := memory.NewStore()
	owned := models.Memory{ID: "m-1", TenantID: "t-1", AgentID: "agent-a", Namespace: "work", SessionID: "s-1", Content: "tea"}
	if _, err := store.Create(t.Context(), owned); err != nil {
		t.Fatal(err)
	}
	var written storage.VectorRecord
	projector := worker.NewProjector(worker.ProjectorDeps{
		Metadata: store, Embedder: &stubEmbedder{}, Vector: recordingVectors{Store: store, written: &written},
	})
	task := models.Task{ID: "x", Payload: map[string]any{"tenant_id": "t-1", "memory_id": "m-1", "event_id": int64(1)}}
	if err := projector.HandleTask(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if written.AgentID != "agent-a" || written.Namespace != "work" || written.SessionID != "s-1" {
		t.Fatalf("owner was not stored with the vector: %+v", written)
	}
}

//go:build integration

package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

func openIntegrationStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	store, err := Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		_ = store.Close()
		t.Fatalf("migrate postgres: %v", err)
	}
	if err := store.Migrate(ctx); err != nil {
		_ = store.Close()
		t.Fatalf("second migrate should be idempotent: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testUUID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

func TestIntegrationMetadataEventsAndCheckpoints(t *testing.T) {
	store := openIntegrationStore(t)
	ctx := context.Background()
	tenantID := testUUID()
	memoryID := testUUID()
	now := time.Now().UTC().Truncate(time.Microsecond)
	past := now.Add(-time.Hour)

	t.Cleanup(func() {
		_, _ = store.pool.Exec(context.Background(), `DELETE FROM memories WHERE tenant_id = $1`, tenantID)
		_, _ = store.pool.Exec(context.Background(), `DELETE FROM history_events WHERE tenant_id = $1`, tenantID)
		_, _ = store.pool.Exec(context.Background(), `DELETE FROM projection_checkpoints WHERE tenant_id = $1`, tenantID)
	})

	event, err := store.Append(ctx, models.HistoryEvent{
		MemoryID:  memoryID,
		TenantID:  tenantID,
		EventType: models.EventMemoryCreated,
		Version:   1,
		Payload:   map[string]any{"content": "prefers go concurrency"},
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("append event: %v", err)
	}

	mem := models.Memory{
		ID:          memoryID,
		TenantID:    tenantID,
		MemoryType:  models.MemoryTypePreference,
		Content:     "prefers go concurrency",
		Importance:  0.8,
		Confidence:  0.9,
		Metadata:    map[string]any{"env": "dev"},
		Version:     1,
		LastEventID: event.EventID,
		CreatedAt:   now,
		UpdatedAt:   now,
		ExpiresAt:   &past,
	}
	if _, err := store.Create(ctx, mem); err != nil {
		t.Fatalf("create memory: %v", err)
	}

	got, err := store.GetByID(ctx, tenantID, memoryID)
	if err != nil || got.Content != mem.Content {
		t.Fatalf("get memory: got=%+v err=%v", got, err)
	}

	mem.Version = 2
	mem.Content = "prefers go channels"
	mem.UpdatedAt = now.Add(time.Second)
	if _, err := store.Update(ctx, mem); err != nil {
		t.Fatalf("update memory: %v", err)
	}

	expired, err := store.ListExpired(ctx, now, 10)
	if err != nil {
		t.Fatalf("list expired: %v", err)
	}
	found := false
	for _, item := range expired {
		if item.ID == memoryID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected memory %s in expired list", memoryID)
	}

	if err := store.AdvanceCheckpoint(ctx, "local-default", tenantID, 10, "active"); err != nil {
		t.Fatalf("advance checkpoint: %v", err)
	}
	if err := store.AdvanceCheckpoint(ctx, "local-default", tenantID, 5, "active"); err != nil {
		t.Fatalf("regress checkpoint: %v", err)
	}
	cp, err := store.GetCheckpoint(ctx, "local-default", tenantID)
	if err != nil || cp != 10 {
		t.Fatalf("got checkpoint %d err=%v want 10", cp, err)
	}

	if err := store.Delete(ctx, tenantID, memoryID); err != nil {
		t.Fatalf("delete memory: %v", err)
	}
	if _, err := store.GetByID(ctx, tenantID, memoryID); !errors.Is(err, models.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestIntegrationVectorLexicalAndGraph(t *testing.T) {
	store := openIntegrationStore(t)
	ctx := context.Background()
	tenantID := testUUID()
	m1 := testUUID()
	m2 := testUUID()
	now := time.Now().UTC()

	t.Cleanup(func() {
		_, _ = store.pool.Exec(context.Background(), `DELETE FROM memory_links WHERE tenant_id = $1`, tenantID)
		_, _ = store.pool.Exec(context.Background(), `DELETE FROM memories WHERE tenant_id = $1`, tenantID)
	})

	for _, pair := range []struct {
		id      string
		content string
	}{
		{id: m1, content: "golang goroutines scheduler"},
		{id: m2, content: "postgres pgvector index"},
	} {
		_, err := store.Create(ctx, models.Memory{
			ID:         pair.id,
			TenantID:   tenantID,
			MemoryType: models.MemoryTypeSemantic,
			Content:    pair.content,
			Version:    1,
			CreatedAt:  now,
			UpdatedAt:  now,
		})
		if err != nil {
			t.Fatalf("create %s: %v", pair.id, err)
		}
	}

	spec := storage.IndexSpec{
		Profile:    "local-default",
		TenantID:   tenantID,
		ModelID:    "test-model-3d",
		Dimensions: 3,
		Metric:     storage.MetricCosine,
		Isolation:  storage.IsolationSharedFilter,
	}
	vec := store.Vector()
	if err := vec.EnsureIndex(ctx, spec); err != nil {
		t.Fatalf("ensure hnsw index: %v", err)
	}
	err := vec.UpsertBatch(ctx, spec, []storage.VectorRecord{
		{MemoryID: m1, TenantID: tenantID, MemoryType: models.MemoryTypeSemantic, Version: 1, Embedding: []float32{1, 0, 0}},
		{MemoryID: m2, TenantID: tenantID, MemoryType: models.MemoryTypeSemantic, Version: 1, Embedding: []float32{0, 1, 0}},
	})
	if err != nil {
		t.Fatalf("upsert embeddings: %v", err)
	}

	hits, err := vec.Search(ctx, spec, storage.VectorQuery{Embedding: []float32{1, 0, 0}, Limit: 2})
	if err != nil || len(hits) == 0 || hits[0].MemoryID != m1 {
		t.Fatalf("unexpected vector hits: hits=%+v err=%v", hits, err)
	}

	lexHits, err := store.Lexical().Search(ctx, tenantID, "goroutines", nil, 5)
	if err != nil || len(lexHits) != 1 || lexHits[0].MemoryID != m1 {
		t.Fatalf("unexpected lexical hits: hits=%+v err=%v", lexHits, err)
	}

	graph := store.Graph()
	if err := graph.UpsertEdges(ctx, tenantID, []models.Edge{{MemoryID: m1, RelatedMemoryID: m2, RelationType: "related_to"}}); err != nil {
		t.Fatalf("upsert edges: %v", err)
	}
	graphHits, err := graph.Traverse(ctx, tenantID, []string{m1}, 2, 5)
	if err != nil || len(graphHits) != 1 || graphHits[0].MemoryID != m2 {
		t.Fatalf("unexpected graph hits: hits=%+v err=%v", graphHits, err)
	}
}

func TestIntegrationTaskQueueSkipLocked(t *testing.T) {
	store := openIntegrationStore(t)
	ctx := context.Background()
	queueName := "int_queue_" + testUUID()
	now := time.Now().UTC()

	ids := []string{testUUID(), testUUID(), testUUID(), testUUID()}
	t.Cleanup(func() {
		_, _ = store.pool.Exec(context.Background(), `DELETE FROM task_queues WHERE queue_name = $1`, queueName)
	})

	for _, id := range ids {
		err := store.Enqueue(ctx, models.Task{
			ID:          id,
			QueueName:   queueName,
			Status:      models.TaskStatusPending,
			Payload:     map[string]any{"k": id},
			AvailableAt: now.Add(-time.Second),
			CreatedAt:   now,
		})
		if err != nil {
			t.Fatalf("enqueue %s: %v", id, err)
		}
	}

	claimed := make(map[string]struct{})
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, err := store.ClaimNext(ctx, queueName)
			if errors.Is(err, models.ErrQueueEmpty) {
				return
			}
			if err != nil {
				t.Errorf("claim next: %v", err)
				return
			}
			mu.Lock()
			if _, dup := claimed[task.ID]; dup {
				t.Errorf("duplicate task claimed: %s", task.ID)
			}
			claimed[task.ID] = struct{}{}
			mu.Unlock()
			if err := store.Complete(ctx, task.ID); err != nil {
				t.Errorf("complete %s: %v", task.ID, err)
			}
		}()
	}
	wg.Wait()

	if len(claimed) != len(ids) {
		t.Fatalf("got %d claimed tasks want %d", len(claimed), len(ids))
	}

	syncTaskID := testUUID()
	if err := store.Requeue(ctx, models.Task{
		ID:        syncTaskID,
		QueueName: queueName,
		Payload:   map[string]any{"sync": true},
		CreatedAt: now,
	}, 1, now.Add(-time.Second)); err != nil {
		t.Fatalf("requeue sync task: %v", err)
	}
	retried, err := store.ClaimNext(ctx, queueName)
	if err != nil || retried.ID != syncTaskID || retried.RetryCount != 1 {
		t.Fatalf("unexpected retried sync task: task=%+v err=%v", retried, err)
	}
}

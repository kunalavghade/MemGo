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

	lexHits, err := store.Lexical().Search(ctx, tenantID, storage.LexicalQuery{Text: "goroutines", Limit: 5})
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
			task, err := store.ClaimNext(ctx, queueName, time.Minute)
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
}

func newChange(tenantID string, memoryID string, eventType models.EventType, version int64, content string) models.MemoryChange {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return models.MemoryChange{
		Event: models.HistoryEvent{
			MemoryID: memoryID, TenantID: tenantID, EventType: eventType, Version: version, CreatedAt: now,
		},
		Memory: models.Memory{
			ID: memoryID, TenantID: tenantID, MemoryType: models.MemoryTypeProfile, Content: content,
			Version: version, CreatedAt: now, UpdatedAt: now,
		},
		IndexTaskID: testUUID(),
	}
}

func countRows(t *testing.T, store *Store, query string, args ...any) int {
	t.Helper()
	var count int
	if err := store.pool.QueryRow(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return count
}

func openTenant(t *testing.T) (*Store, string) {
	t.Helper()
	store := openIntegrationStore(t)
	tenantID := testUUID()
	t.Cleanup(func() { _, _ = store.WipeTenant(context.Background(), tenantID) })
	return store, tenantID
}

func TestIntegrationCommitSavesEverythingOrNothing(t *testing.T) {
	store, tenantID := openTenant(t)
	ctx := context.Background()
	const (
		tenantMemories = `SELECT COUNT(*) FROM memories WHERE tenant_id = $1`
		tenantEvents   = `SELECT COUNT(*) FROM history_events WHERE tenant_id = $1`
		tenantTasks    = `SELECT COUNT(*) FROM task_queues WHERE payload->>'tenant_id' = $1`
	)
	good := newChange(tenantID, testUUID(), models.EventMemoryCreated, 1, "allergic to nuts")
	stale := newChange(tenantID, testUUID(), models.EventMemoryUpdated, 5, "never existed")

	_, err := store.Commit(ctx, models.Commit{Changes: []models.MemoryChange{good, stale}})
	if !errors.Is(err, models.ErrConflict) {
		t.Fatalf("got %v want ErrConflict", err)
	}
	for _, query := range []string{tenantMemories, tenantEvents, tenantTasks} {
		if got := countRows(t, store, query, tenantID); got != 0 {
			t.Fatalf("rejected commit left %d rows for %q", got, query)
		}
	}

	applied, err := store.Commit(ctx, models.Commit{Changes: []models.MemoryChange{good}})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	for _, query := range []string{tenantMemories, tenantEvents, tenantTasks} {
		if got := countRows(t, store, query, tenantID); got != 1 {
			t.Fatalf("got %d rows want 1 for %q", got, query)
		}
	}
	saved, err := store.GetByID(ctx, tenantID, good.Memory.ID)
	if err != nil || saved.LastEventID != applied[0].Event.EventID || saved.LastEventID == 0 {
		t.Fatalf("got memory %+v err=%v want last event %d", saved, err, applied[0].Event.EventID)
	}

	if _, err := store.Commit(ctx, models.Commit{Changes: []models.MemoryChange{good}}); !errors.Is(err, models.ErrConflict) {
		t.Fatalf("replayed create: got %v want ErrConflict", err)
	}
	if _, err := store.Commit(ctx, models.Commit{Changes: []models.MemoryChange{
		newChange(tenantID, good.Memory.ID, models.EventMemoryDeleted, 2, ""),
	}}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.Commit(ctx, models.Commit{Changes: []models.MemoryChange{good}}); !errors.Is(err, models.ErrConflict) {
		t.Fatalf("replayed create after delete: got %v want ErrConflict", err)
	}

	if _, err := store.WipeTenant(ctx, tenantID); err != nil {
		t.Fatalf("wipe tenant: %v", err)
	}
	if got := countRows(t, store, tenantTasks, tenantID); got != 0 {
		t.Fatalf("tenant wipe left %d tasks", got)
	}
}

func TestIntegrationConcurrentCommitsHaveOneWinner(t *testing.T) {
	store, tenantID := openTenant(t)
	ctx := context.Background()
	memoryID := testUUID()

	for _, step := range []struct {
		eventType models.EventType
		version   int64
	}{{models.EventMemoryCreated, 1}, {models.EventMemoryUpdated, 2}} {
		const writers = 8
		results := make(chan error, writers)
		for range writers {
			go func() {
				_, err := store.Commit(ctx, models.Commit{Changes: []models.MemoryChange{
					newChange(tenantID, memoryID, step.eventType, step.version, "racing"),
				}})
				results <- err
			}()
		}
		winners := 0
		for range writers {
			err := <-results
			if err == nil {
				winners++
			} else if !errors.Is(err, models.ErrConflict) {
				t.Fatalf("%s: got %v want ErrConflict", step.eventType, err)
			}
		}
		if winners != 1 {
			t.Fatalf("%s: got %d winners want 1", step.eventType, winners)
		}
	}
	if got := countRows(t, store, `SELECT COUNT(*) FROM history_events WHERE memory_id = $1`, memoryID); got != 2 {
		t.Fatalf("got %d events want 2", got)
	}
}

func TestIntegrationReclaimsAbandonedTasks(t *testing.T) {
	store, tenantID := openTenant(t)
	ctx := context.Background()
	queueName := "int_reclaim_" + testUUID()
	const maxRetries = 1
	claim := func(lease time.Duration) models.Task {
		t.Helper()
		task, err := store.ClaimNext(ctx, queueName, lease)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		return task
	}
	statusOf := func(taskID string) string {
		t.Helper()
		var status string
		if err := store.pool.QueryRow(ctx, `SELECT status FROM task_queues WHERE task_id = $1`, taskID).Scan(&status); err != nil {
			t.Fatalf("read status: %v", err)
		}
		return status
	}
	reclaim := func(lease time.Duration) {
		t.Helper()
		if _, err := store.ReclaimExpired(ctx, maxRetries, lease); err != nil {
			t.Fatalf("reclaim: %v", err)
		}
	}

	now := time.Now().UTC()
	if err := store.Enqueue(ctx, models.Task{
		ID: testUUID(), QueueName: queueName, Status: models.TaskStatusPending,
		Payload:     map[string]any{"tenant_id": tenantID, "text": "keep me"},
		AvailableAt: now.Add(-time.Hour), CreatedAt: now,
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	held := claim(time.Minute)
	reclaim(time.Minute)
	if got := statusOf(held.ID); got != "RUNNING" {
		t.Fatalf("live task was reclaimed: status %s", got)
	}
	if err := store.ExtendLease(ctx, held, -time.Second); err != nil {
		t.Fatalf("extend: %v", err)
	}
	reclaim(time.Minute)

	second := claim(time.Minute)
	if second.RetryCount != 1 || second.Payload["text"] != "keep me" {
		t.Fatalf("got %+v want second attempt with its payload", second)
	}
	if err := store.Requeue(ctx, held, 1, now); !errors.Is(err, models.ErrTaskLost) {
		t.Fatalf("dead worker requeue: got %v want ErrTaskLost", err)
	}

	if _, err := store.pool.Exec(ctx, `UPDATE task_queues SET lease_expires_at = NULL WHERE task_id = $1`, held.ID); err != nil {
		t.Fatalf("simulate task claimed before upgrade: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE task_queues SET available_at = NOW() - INTERVAL '1 hour' WHERE task_id = $1`, held.ID); err != nil {
		t.Fatalf("age task: %v", err)
	}
	reclaim(time.Minute)
	if got := statusOf(held.ID); got != "FAILED" {
		t.Fatalf("got status %s want FAILED once out of retries", got)
	}
}

func createMemory(t *testing.T, store *Store, m models.Memory) string {
	t.Helper()
	m.ID, m.Version, m.UpdatedAt = testUUID(), 1, time.Now().UTC()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = m.UpdatedAt
	}
	if m.MemoryType == "" {
		m.MemoryType = models.MemoryTypeSemantic
	}
	if _, err := store.Create(context.Background(), m); err != nil {
		t.Fatalf("create memory: %v", err)
	}
	return m.ID
}

func TestIntegrationLexicalRanksRareWordsAboveCommonOnes(t *testing.T) {
	store, tenantID := openTenant(t)
	for range 8 {
		createMemory(t, store, models.Memory{TenantID: tenantID, Content: "Caroline said hello again today"})
	}
	rare := createMemory(t, store, models.Memory{TenantID: tenantID, Content: "the kayak trip was great"})

	hits, err := store.Lexical().Search(context.Background(), tenantID, storage.LexicalQuery{Text: "Did Caroline's friend go on a kayak?", Limit: 3})
	if err != nil || len(hits) != 3 || hits[0].MemoryID != rare {
		t.Fatalf("got hits=%+v err=%v want %s first", hits, err, rare)
	}
	none, err := store.Lexical().Search(context.Background(), tenantID, storage.LexicalQuery{Text: "the of and", Limit: 3})
	if err != nil || len(none) != 0 {
		t.Fatalf("stopword query got hits=%+v err=%v", none, err)
	}
}

func TestIntegrationSearchScope(t *testing.T) {
	store, tenantID := openTenant(t)
	ctx := context.Background()
	past := time.Now().Add(-time.Minute)
	agentID := "support-bot"
	wanted := models.Memory{TenantID: tenantID, Content: "tea", MemoryType: models.MemoryTypeProfile, AgentID: agentID, Namespace: "n", SessionID: "s", Metadata: map[string]any{"env": "dev"}}
	expired, otherSession := wanted, wanted
	expired.ExpiresAt = &past
	otherSession.SessionID = "s-2"
	wantedID := createMemory(t, store, wanted)
	ids := []string{wantedID, createMemory(t, store, expired), createMemory(t, store, otherSession)}

	spec := storage.IndexSpec{TenantID: tenantID, ModelID: "scope-model", Dimensions: 2, Metric: storage.MetricCosine}
	records := make([]storage.VectorRecord, len(ids))
	for i, id := range ids {
		records[i] = storage.VectorRecord{MemoryID: id, Version: 1, Embedding: []float32{1, 0}}
	}
	if err := store.Vector().UpsertBatch(ctx, spec, records); err != nil {
		t.Fatal(err)
	}

	scope := models.SearchScope{MemoryType: models.MemoryTypeProfile, AgentID: agentID, Namespace: "n", SessionID: "s", Metadata: map[string]any{"env": "dev"}}
	vectorHits, err := store.Vector().Search(ctx, spec, storage.VectorQuery{Embedding: []float32{1, 0}, Limit: 5, Scope: scope})
	if err != nil || len(vectorHits) != 1 || vectorHits[0].MemoryID != wantedID {
		t.Fatalf("vector hits=%+v err=%v", vectorHits, err)
	}
	lexicalHits, err := store.Lexical().Search(ctx, tenantID, storage.LexicalQuery{Text: "tea", Limit: 5, Scope: scope})
	if err != nil || len(lexicalHits) != 1 || lexicalHits[0].MemoryID != wantedID {
		t.Fatalf("lexical hits=%+v err=%v", lexicalHits, err)
	}
}

func TestIntegrationSessionOrder(t *testing.T) {
	store, tenantID := openTenant(t)
	ctx := context.Background()
	start := time.Now().UTC().Truncate(time.Microsecond)
	var ids []string
	for i := range 4 {
		ids = append(ids, createMemory(t, store, models.Memory{TenantID: tenantID, Content: "turn", SessionID: "s", CreatedAt: start.Add(time.Duration(i) * time.Second)}))
	}
	createMemory(t, store, models.Memory{TenantID: tenantID, Content: "turn", SessionID: "other", CreatedAt: start.Add(time.Second)})

	edges, err := store.SessionNeighbors(ctx, tenantID, []string{ids[0], ids[2]})
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool)
	for _, edge := range edges {
		got[edge.MemoryID+">"+edge.RelatedMemoryID] = true
	}
	if len(got) != 3 || !got[ids[0]+">"+ids[1]] || !got[ids[2]+">"+ids[1]] || !got[ids[2]+">"+ids[3]] {
		t.Fatalf("unexpected neighbors %v", got)
	}

	last, err := store.GetByID(ctx, tenantID, ids[3])
	if err != nil {
		t.Fatal(err)
	}
	previous, err := store.PreviousInSession(ctx, last, 2)
	if err != nil || len(previous) != 2 || previous[0].ID != ids[1] || previous[1].ID != ids[2] {
		t.Fatalf("got previous=%+v err=%v", previous, err)
	}
}

func TestIntegrationCheckpointStopsBeforeUnindexedEvents(t *testing.T) {
	store, tenantID := openTenant(t)
	ctx := context.Background()
	applied, err := store.Commit(ctx, models.Commit{Changes: []models.MemoryChange{newChange(tenantID, testUUID(), models.EventMemoryCreated, 1, "slow to index")}})
	if err != nil {
		t.Fatal(err)
	}
	pending := applied[0]
	if err := store.AdvanceCheckpoint(ctx, "p", tenantID, pending.Event.EventID+10, "active"); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetCheckpoint(ctx, "p", tenantID); err != nil || got != pending.Event.EventID-1 {
		t.Fatalf("got checkpoint %d err=%v want %d", got, err, pending.Event.EventID-1)
	}
	if err := store.Complete(ctx, pending.IndexTaskID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetCheckpoint(ctx, "p", tenantID); err != nil || got != pending.Event.EventID+10 {
		t.Fatalf("got checkpoint %d err=%v after indexing", got, err)
	}
}

func TestIntegrationPurgeAccessAndFeedback(t *testing.T) {
	store, tenantID := openTenant(t)
	ctx := context.Background()
	id := createMemory(t, store, models.Memory{TenantID: tenantID, Content: "tea"})
	if err := store.RecordAccess(ctx, tenantID, map[string]int64{id: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordFeedback(ctx, tenantID, id, 1, 0.5); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetByID(ctx, tenantID, id)
	if err != nil || got.AccessCount != 3 || got.LastAccessedAt == nil || got.FeedbackScore != 0.5 {
		t.Fatalf("got %+v err=%v", got, err)
	}
	if _, err := store.RecordFeedback(ctx, tenantID, testUUID(), 1, 0.5); !errors.Is(err, models.ErrNotFound) {
		t.Fatalf("got %v want ErrNotFound", err)
	}

	queue := "purge_" + testUUID()
	t.Cleanup(func() {
		_, _ = store.pool.Exec(context.Background(), `DELETE FROM task_queues WHERE queue_name = $1`, queue)
	})
	old := time.Now().Add(-48 * time.Hour)
	for _, task := range []models.Task{
		{Status: models.TaskStatusCompleted, CreatedAt: old},
		{Status: models.TaskStatusFailed, CreatedAt: old},
		{Status: models.TaskStatusCompleted, CreatedAt: time.Now()},
	} {
		task.ID, task.QueueName, task.AvailableAt = testUUID(), queue, task.CreatedAt
		if err := store.Enqueue(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.PurgeCompleted(ctx, 24*time.Hour, 1000); err != nil {
		t.Fatal(err)
	}
	if left := countRows(t, store, `SELECT COUNT(*) FROM task_queues WHERE queue_name = $1`, queue); left != 2 {
		t.Fatalf("got %d tasks left want the failed and the recent one", left)
	}
}

func TestIntegrationMigrateIsSafeAcrossProcesses(t *testing.T) {
	store, _ := openTenant(t)
	outcomes := make(chan error, 4)
	for range cap(outcomes) {
		go func() { outcomes <- store.Migrate(context.Background()) }()
	}
	for range cap(outcomes) {
		if err := <-outcomes; err != nil {
			t.Fatal(err)
		}
	}
}

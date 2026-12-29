package memory

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

type Store struct {
	mu          sync.RWMutex
	memories    map[string]models.Memory
	events      []models.HistoryEvent
	nextID      int64
	tasks       map[string]models.Task
	taskSeq     []string
	vectors     map[string]storage.VectorRecord
	docs        map[string]models.LexicalDoc
	edges       map[string][]models.Edge
	checkpoints map[string]int64
}

func NewStore() *Store {
	return &Store{
		memories:    make(map[string]models.Memory),
		tasks:       make(map[string]models.Task),
		vectors:     make(map[string]storage.VectorRecord),
		docs:        make(map[string]models.LexicalDoc),
		edges:       make(map[string][]models.Edge),
		checkpoints: make(map[string]int64),
	}
}

func (s *Store) Name() string {
	return "in-memory"
}

func (s *Store) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		SupportsHybrid:       false,
		SupportsNativeFilter: true,
		SupportsBatchUpsert:  true,
		SupportsQuantization: false,
		MaxBatchSize:         1000,
		IsolationModes:       []storage.IsolationMode{storage.IsolationSharedFilter},
		DistanceMetrics:      []storage.DistanceMetric{storage.MetricCosine},
	}
}

func (s *Store) Close() error {
	return nil
}

func (s *Store) Create(_ context.Context, m models.Memory) (models.Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memories[memoryKey(m.TenantID, m.ID)] = m
	return m, nil
}

func (s *Store) GetByID(_ context.Context, tenantID string, memoryID string) (models.Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.memories[memoryKey(tenantID, memoryID)]
	if !ok {
		return models.Memory{}, models.ErrNotFound
	}
	return m, nil
}

func (s *Store) GetByIDs(_ context.Context, tenantID string, memoryIDs []string) ([]models.Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]models.Memory, 0, len(memoryIDs))
	for _, id := range memoryIDs {
		if m, ok := s.memories[memoryKey(tenantID, id)]; ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *Store) Update(_ context.Context, m models.Memory) (models.Memory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := memoryKey(m.TenantID, m.ID)
	if _, ok := s.memories[key]; !ok {
		return models.Memory{}, models.ErrNotFound
	}
	s.memories[key] = m
	return m, nil
}

func (s *Store) Delete(_ context.Context, tenantID string, memoryID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := memoryKey(tenantID, memoryID)
	if _, ok := s.memories[key]; !ok {
		return models.ErrNotFound
	}
	delete(s.memories, key)
	return nil
}

func (s *Store) RecordAccess(_ context.Context, tenantID string, memoryIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range memoryIDs {
		key := memoryKey(tenantID, id)
		if m, ok := s.memories[key]; ok {
			m.AccessCount++
			s.memories[key] = m
		}
	}
	return nil
}

func (s *Store) WipeTenant(_ context.Context, tenantID string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deleted int64
	prefix := tenantID + "\x00"
	for k := range s.memories {
		if strings.HasPrefix(k, prefix) {
			delete(s.memories, k)
			deleted++
		}
	}
	for k := range s.vectors {
		if strings.HasPrefix(k, prefix) {
			delete(s.vectors, k)
		}
	}
	for k := range s.docs {
		if strings.HasPrefix(k, prefix) {
			delete(s.docs, k)
		}
	}
	for k := range s.edges {
		if strings.HasPrefix(k, prefix) {
			delete(s.edges, k)
		}
	}
	kept := s.events[:0]
	for _, ev := range s.events {
		if ev.TenantID != tenantID {
			kept = append(kept, ev)
		}
	}
	s.events = kept
	return deleted, nil
}

func (s *Store) FilterIDs(_ context.Context, tenantID string, _ map[string]any, limit int) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0)
	for _, m := range s.memories {
		if m.TenantID != tenantID {
			continue
		}
		ids = append(ids, m.ID)
		if limit > 0 && len(ids) >= limit {
			break
		}
	}
	return ids, nil
}

func (s *Store) ListUnindexed(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error) {
	return s.ListSince(ctx, tenantID, afterEventID, limit)
}

func (s *Store) ListExpired(_ context.Context, now time.Time, limit int) ([]models.Memory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	expired := make([]models.Memory, 0)
	for _, m := range s.memories {
		if m.ExpiresAt == nil || m.ExpiresAt.After(now) {
			continue
		}
		expired = append(expired, m)
		if limit > 0 && len(expired) >= limit {
			break
		}
	}
	return expired, nil
}

func (s *Store) LatestVersion(_ context.Context, tenantID string, memoryID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var latest int64
	for _, e := range s.events {
		if e.TenantID == tenantID && e.MemoryID == memoryID && e.Version > latest {
			latest = e.Version
		}
	}
	return latest, nil
}

func (s *Store) Append(_ context.Context, event models.HistoryEvent) (models.HistoryEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	event.EventID = s.nextID
	s.events = append(s.events, event)
	return event, nil
}

func (s *Store) ListByMemory(_ context.Context, tenantID string, memoryID string) ([]models.HistoryEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []models.HistoryEvent
	for _, e := range s.events {
		if e.TenantID == tenantID && e.MemoryID == memoryID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *Store) ListSince(_ context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []models.HistoryEvent
	for _, e := range s.events {
		if e.TenantID == tenantID && e.EventID > afterEventID {
			out = append(out, e)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *Store) Enqueue(_ context.Context, task models.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tasks[task.ID]; !exists {
		s.taskSeq = append(s.taskSeq, task.ID)
	}
	s.tasks[task.ID] = task
	return nil
}

func (s *Store) ClaimNext(_ context.Context, queueName string) (models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for _, id := range s.taskSeq {
		task, ok := s.tasks[id]
		if !ok || task.QueueName != queueName || task.Status != models.TaskStatusPending {
			continue
		}
		if task.AvailableAt.After(now) {
			continue
		}
		task.Status = models.TaskStatusRunning
		s.tasks[id] = task
		return task, nil
	}
	return models.Task{}, models.ErrQueueEmpty
}

func (s *Store) Complete(_ context.Context, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if task, ok := s.tasks[taskID]; ok {
		task.Status = models.TaskStatusCompleted
		s.tasks[taskID] = task
	}
	return nil
}

func (s *Store) Requeue(_ context.Context, task models.Task, retryCount int, availableAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tasks[task.ID]; !exists {
		s.taskSeq = append(s.taskSeq, task.ID)
	}
	task.Status = models.TaskStatusPending
	task.RetryCount = retryCount
	task.AvailableAt = availableAt
	s.tasks[task.ID] = task
	return nil
}

func (s *Store) EnsureIndex(_ context.Context, _ storage.IndexSpec) error {
	return nil
}

func (s *Store) UpsertBatch(_ context.Context, _ storage.IndexSpec, records []storage.VectorRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range records {
		key := memoryKey(rec.TenantID, rec.MemoryID)
		if existing, ok := s.vectors[key]; ok && existing.Version > rec.Version {
			continue
		}
		s.vectors[key] = rec
	}
	return nil
}

func (s *Store) DeleteBatch(_ context.Context, spec storage.IndexSpec, memoryIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range memoryIDs {
		delete(s.vectors, memoryKey(spec.TenantID, id))
	}
	return nil
}

func (s *Store) Search(_ context.Context, spec storage.IndexSpec, query storage.VectorQuery) ([]models.ScoredHit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	source := "vector:" + s.Name()
	hits := make([]models.ScoredHit, 0, len(s.vectors))
	for _, rec := range s.vectors {
		if rec.TenantID != spec.TenantID {
			continue
		}
		score := cosineSimilarity(query.Embedding, rec.Embedding)
		hits = append(hits, models.ScoredHit{
			MemoryID: rec.MemoryID,
			Score:    score,
			Source:   source,
		})
	}
	return sortAndLimit(hits, query.Limit), nil
}

func (s *Store) UpsertLexicalBatch(_ context.Context, tenantID string, docs []models.LexicalDoc) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, doc := range docs {
		key := memoryKey(tenantID, doc.MemoryID)
		if existing, ok := s.docs[key]; ok && existing.Version > doc.Version {
			continue
		}
		s.docs[key] = doc
	}
	return nil
}

func (s *Store) DeleteLexicalBatch(_ context.Context, tenantID string, memoryIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range memoryIDs {
		delete(s.docs, memoryKey(tenantID, id))
	}
	return nil
}

func (s *Store) SearchLexical(_ context.Context, tenantID string, text string, _ map[string]any, limit int) ([]models.ScoredHit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	terms := strings.Fields(strings.ToLower(text))
	if len(terms) == 0 {
		return nil, nil
	}
	hits := make([]models.ScoredHit, 0)
	for _, doc := range s.docs {
		if doc.TenantID != tenantID {
			continue
		}
		lower := strings.ToLower(doc.Content)
		matched := 0
		for _, term := range terms {
			if strings.Contains(lower, term) {
				matched++
			}
		}
		if matched == 0 {
			continue
		}
		hits = append(hits, models.ScoredHit{
			MemoryID: doc.MemoryID,
			Score:    float64(matched) / float64(len(terms)),
			Source:   "lexical:" + s.Name(),
		})
	}
	return sortAndLimit(hits, limit), nil
}

func (s *Store) UpsertEdges(_ context.Context, tenantID string, edges []models.Edge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range edges {
		key := memoryKey(tenantID, e.MemoryID)
		s.edges[key] = append(s.edges[key], e)
	}
	return nil
}

func (s *Store) DeleteMemory(_ context.Context, tenantID string, memoryID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.edges, memoryKey(tenantID, memoryID))
	return nil
}

func (s *Store) Traverse(_ context.Context, tenantID string, startIDs []string, maxDepth int, limit int) ([]models.ScoredHit, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if maxDepth <= 0 {
		maxDepth = 2
	}
	adj := make(map[string]map[string]struct{})
	prefix := tenantID + "\x00"
	for k, edges := range s.edges {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		for _, edge := range edges {
			if adj[edge.MemoryID] == nil {
				adj[edge.MemoryID] = make(map[string]struct{})
			}
			if adj[edge.RelatedMemoryID] == nil {
				adj[edge.RelatedMemoryID] = make(map[string]struct{})
			}
			adj[edge.MemoryID][edge.RelatedMemoryID] = struct{}{}
			adj[edge.RelatedMemoryID][edge.MemoryID] = struct{}{}
		}
	}
	seeds := make(map[string]struct{}, len(startIDs))
	type qItem struct {
		id    string
		depth int
	}
	var queue []qItem
	for _, id := range startIDs {
		if _, ok := seeds[id]; !ok {
			seeds[id] = struct{}{}
			queue = append(queue, qItem{id: id, depth: 0})
		}
	}
	bestDepth := make(map[string]int)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxDepth {
			continue
		}
		for neighbor := range adj[cur.id] {
			if _, isSeed := seeds[neighbor]; isSeed {
				continue
			}
			nextDepth := cur.depth + 1
			if prev, ok := bestDepth[neighbor]; !ok || nextDepth < prev {
				bestDepth[neighbor] = nextDepth
				queue = append(queue, qItem{id: neighbor, depth: nextDepth})
			}
		}
	}
	hits := make([]models.ScoredHit, 0, len(bestDepth))
	for id, depth := range bestDepth {
		hits = append(hits, models.ScoredHit{
			MemoryID: id,
			Score:    1.0 / float64(depth),
			Source:   "graph:" + s.Name(),
		})
	}
	return sortAndLimit(hits, limit), nil
}

func (s *Store) GetCheckpoint(_ context.Context, profileName string, tenantID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.checkpoints[memoryKey(profileName, tenantID)], nil
}

func (s *Store) AdvanceCheckpoint(_ context.Context, profileName string, tenantID string, eventID int64, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := memoryKey(profileName, tenantID)
	if eventID > s.checkpoints[key] {
		s.checkpoints[key] = eventID
	}
	return nil
}

func memoryKey(tenantID string, memoryID string) string {
	return tenantID + "\x00" + memoryID
}

func cosineSimilarity(a []float32, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		av := float64(a[i])
		bv := float64(b[i])
		dot += av * bv
		normA += av * av
		normB += bv * bv
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func sortAndLimit(hits []models.ScoredHit, limit int) []models.ScoredHit {
	slices.SortFunc(hits, func(a, b models.ScoredHit) int {
		if a.Score > b.Score {
			return -1
		}
		if a.Score < b.Score {
			return 1
		}
		return strings.Compare(a.MemoryID, b.MemoryID)
	})
	if limit > 0 && len(hits) > limit {
		return hits[:limit]
	}
	return hits
}

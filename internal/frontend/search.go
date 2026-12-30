package frontend

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/internal/telemetry"
)

const (
	defaultLimit        = 10
	maxSearchLimit      = 100
	minCandidates       = 100
	minSeeds            = 20
	graphSeeds          = 5
	graphDepth          = 2
	checkpointPollEvery = 10 * time.Millisecond

	degradedCheckpoint = "checkpoint_wait"
	degradedEmbedder   = "embedder"
	degradedReranker   = "reranker"
	degradedSessions   = "sessions"
)

type searchRequest struct {
	TenantID    string                 `json:"tenant_id"`
	AgentID     string                 `json:"agent_id,omitempty"`
	Namespace   string                 `json:"namespace,omitempty"`
	SessionID   string                 `json:"session_id,omitempty"`
	MemoryType  models.MemoryType      `json:"memory_type,omitempty"`
	Query       string                 `json:"query"`
	Embedding   []float32              `json:"embedding,omitempty"`
	Filter      map[string]any         `json:"filter,omitempty"`
	Limit       int                    `json:"limit,omitempty"`
	Consistency models.ConsistencyMode `json:"consistency,omitempty"`
	MinEventID  int64                  `json:"min_event_id,omitempty"`
}

func (r searchRequest) scope() models.SearchScope {
	return models.SearchScope{
		MemoryType: r.MemoryType,
		AgentID:    r.AgentID,
		Namespace:  r.Namespace,
		SessionID:  r.SessionID,
		Metadata:   r.Filter,
	}
}

func (r searchRequest) candidateLimit() int {
	return max(minCandidates, r.Limit*2)
}

func (r searchRequest) seedLimit() int {
	return max(minSeeds, r.Limit*2)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req searchRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := resolveOwner(r, owner{tenantID: req.TenantID, agentID: req.AgentID, namespace: req.Namespace})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	req.TenantID, req.AgentID, req.Namespace = target.tenantID, target.agentID, target.namespace
	if req.TenantID == "" || (req.Query == "" && len(req.Embedding) == 0) {
		writeError(w, http.StatusBadRequest, "tenant_id and query or embedding are required")
		return
	}
	req.Query = s.deps.Masker.Mask(req.Query)
	if req.Limit <= 0 {
		req.Limit = defaultLimit
	}
	req.Limit = min(req.Limit, maxSearchLimit)

	items, degraded, err := s.search(r.Context(), req)
	s.metrics.RecordSearchDegraded(len(degraded))
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	s.trackAccess(req.TenantID, items)
	writeJSON(w, http.StatusOK, models.SearchResult{
		Items:          items,
		DegradedStores: degraded,
		LatencyMs:      time.Since(start).Milliseconds(),
	})
}

func (s *Server) search(ctx context.Context, req searchRequest) ([]models.RankedMemory, []string, error) {
	retrieveCtx, retrieving := telemetry.Start(ctx, "search.retrieve")
	hits, degraded := s.retrieve(retrieveCtx, req)
	telemetry.End(retrieving, nil)
	fused := fuseHits(hits.vector, hits.lexical)
	if len(fused) == 0 {
		return []models.RankedMemory{}, degraded, nil
	}

	seeds := fused.top(req.seedLimit())
	expandCtx, expanding := telemetry.Start(ctx, "search.expand")
	degraded = append(degraded, s.expand(expandCtx, req, fused, seeds)...)
	telemetry.End(expanding, nil)

	items, err := s.loadCandidates(ctx, req, fused, seeds)
	if err != nil {
		return nil, degraded, err
	}
	items = ApplyRankingSignals(items, time.Now().UTC(), DefaultRankingWeights())
	items = items[:min(req.seedLimit(), len(items))]

	items, err = s.rerank(ctx, req.Query, items)
	if err != nil {
		degraded = append(degraded, degradedReranker)
	}
	return items[:min(req.Limit, len(items))], degraded, nil
}

type retrieval struct {
	vector  []models.ScoredHit
	lexical []models.ScoredHit
}

func (s *Server) retrieve(ctx context.Context, req searchRequest) (retrieval, []string) {
	vectorStore, spec := s.resolveVectorStore(req)
	canSearchVectors := vectorStore != nil && (len(req.Embedding) > 0 || s.embedder != nil)
	var pending <-chan embedOutcome
	if canSearchVectors && len(req.Embedding) == 0 {
		pending = s.embedder.start(ctx, req.Query)
	}

	var degraded []string
	if s.deps.Checkpoints != nil && needsCheckpointWait(req.Consistency, req.MinEventID) {
		if !s.waitForCheckpoint(ctx, s.resolveProfileName(req.TenantID, req.MemoryType), req.TenantID, req.MinEventID) {
			degraded = append(degraded, degradedCheckpoint)
		}
	}

	var (
		hits          retrieval
		vectorFailed  string
		lexicalFailed string
		wg            sync.WaitGroup
	)
	if canSearchVectors {
		wg.Go(func() {
			hits.vector, vectorFailed = s.searchVectors(ctx, req, vectorStore, spec, pending)
		})
	}
	if s.deps.Lexical != nil && req.Query != "" {
		wg.Go(func() {
			hits.lexical, lexicalFailed = s.searchLexical(ctx, req)
		})
	}
	wg.Wait()

	for _, failed := range []string{vectorFailed, lexicalFailed} {
		if failed != "" {
			degraded = append(degraded, failed)
		}
	}
	return hits, degraded
}

func (s *Server) searchVectors(ctx context.Context, req searchRequest, store storage.VectorStore, spec storage.IndexSpec, pending <-chan embedOutcome) ([]models.ScoredHit, string) {
	embedding := req.Embedding
	if pending != nil {
		vector, err := s.embedder.await(ctx, pending)
		if err != nil {
			s.deps.Logger.Warn("query embedding unavailable, using keyword search only", "tenant_id", req.TenantID, "error", err)
			return nil, degradedEmbedder
		}
		embedding = vector
	}
	storeCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
	defer cancel()
	hits, err := store.Search(storeCtx, spec, storage.VectorQuery{
		Embedding: embedding,
		Limit:     req.candidateLimit(),
		Scope:     req.scope(),
	})
	if err != nil {
		s.deps.Logger.Warn("vector search failed", "tenant_id", req.TenantID, "store", store.Name(), "error", err)
		return nil, store.Name()
	}
	return hits, ""
}

func (s *Server) searchLexical(ctx context.Context, req searchRequest) ([]models.ScoredHit, string) {
	storeCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
	defer cancel()
	hits, err := s.deps.Lexical.Search(storeCtx, req.TenantID, storage.LexicalQuery{
		Text:  req.Query,
		Limit: req.candidateLimit(),
		Scope: req.scope(),
	})
	if err != nil {
		s.deps.Logger.Warn("lexical search failed", "tenant_id", req.TenantID, "store", s.deps.Lexical.Name(), "error", err)
		return nil, s.deps.Lexical.Name()
	}
	return hits, ""
}

func (s *Server) resolveVectorStore(req searchRequest) (storage.VectorStore, storage.IndexSpec) {
	spec := storage.IndexSpec{TenantID: req.TenantID}
	if s.deps.Router != nil {
		profile := s.deps.Router.Resolve(req.TenantID, req.MemoryType)
		spec.Profile = profile.Name
		spec.ModelID = profile.Vector.EmbeddingModel
		spec.Dimensions = profile.Vector.Dimensions
		spec.Metric = profile.Vector.Metric
		spec.Isolation = profile.Isolation
	}
	if s.deps.VectorPool != nil && spec.Profile != "" {
		if pooled := s.deps.VectorPool.Vector(spec.Profile); pooled != nil {
			return pooled, spec
		}
	}
	return s.deps.Vector, spec
}

func (s *Server) expand(ctx context.Context, req searchRequest, fused candidateSet, seeds []models.ScoredHit) []string {
	seedIDs := memoryIDs(seeds)
	storeCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
	defer cancel()

	var (
		neighbors            []models.Edge
		graphHits            []models.ScoredHit
		sessionErr, graphErr error
		wg                   sync.WaitGroup
	)
	if sessions, ok := s.deps.Metadata.(storage.SessionStore); ok {
		wg.Go(func() { neighbors, sessionErr = sessions.SessionNeighbors(storeCtx, req.TenantID, seedIDs) })
	}
	if s.deps.Graph != nil {
		wg.Go(func() {
			graphHits, graphErr = s.deps.Graph.Traverse(storeCtx, req.TenantID, seedIDs[:min(graphSeeds, len(seedIDs))], graphDepth, req.seedLimit())
		})
	}
	wg.Wait()

	addGraphHits(fused, seeds, graphHits)
	boostNeighbors(fused, seeds, neighbors)

	var degraded []string
	if sessionErr != nil {
		s.deps.Logger.Warn("session expansion failed", "tenant_id", req.TenantID, "error", sessionErr)
		degraded = append(degraded, degradedSessions)
	}
	if graphErr != nil {
		s.deps.Logger.Warn("graph expansion failed", "tenant_id", req.TenantID, "error", graphErr)
		degraded = append(degraded, s.deps.Graph.Name())
	}
	return degraded
}

func (s *Server) loadCandidates(ctx context.Context, req searchRequest, fused candidateSet, seeds []models.ScoredHit) ([]models.RankedMemory, error) {
	candidates := fused.top(len(seeds) * 2)
	memories, err := s.deps.Metadata.GetByIDs(ctx, req.TenantID, memoryIDs(candidates))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	scope := req.scope()
	items := make([]models.RankedMemory, 0, len(memories))
	for _, memory := range memories {
		if !scope.Matches(memory, now) {
			continue
		}
		found := fused[memory.ID]
		items = append(items, models.RankedMemory{Memory: memory, Score: found.score, Source: found.source})
	}
	return items, nil
}

func (s *Server) rerank(ctx context.Context, query string, items []models.RankedMemory) ([]models.RankedMemory, error) {
	if s.deps.Reranker == nil || query == "" || len(items) < 2 {
		return items, nil
	}
	rerankCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
	defer cancel()
	reranked, err := s.deps.Reranker.Rerank(rerankCtx, query, items)
	if err != nil {
		s.deps.Logger.Warn("rerank failed, keeping fused order", "error", err)
		return items, err
	}
	return reranked, nil
}

func (s *Server) trackAccess(tenantID string, items []models.RankedMemory) {
	if s.access == nil || len(items) == 0 {
		return
	}
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.Memory.ID
	}
	s.access.track(tenantID, ids)
}

func memoryIDs(hits []models.ScoredHit) []string {
	ids := make([]string, len(hits))
	for i, hit := range hits {
		ids[i] = hit.MemoryID
	}
	return ids
}

func needsCheckpointWait(mode models.ConsistencyMode, minEventID int64) bool {
	if minEventID <= 0 {
		return false
	}
	return mode == models.ConsistencySession || mode == models.ConsistencyStrong
}

func (s *Server) resolveProfileName(tenantID string, memoryType models.MemoryType) string {
	if s.deps.Router == nil {
		return "local-default"
	}
	return s.deps.Router.Resolve(tenantID, memoryType).Name
}

func (s *Server) waitForCheckpoint(ctx context.Context, profileName string, tenantID string, minEventID int64) bool {
	waitCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
	defer cancel()

	ticker := time.NewTicker(checkpointPollEvery)
	defer ticker.Stop()

	for {
		cp, err := s.deps.Checkpoints.GetCheckpoint(waitCtx, profileName, tenantID)
		if err == nil && cp >= minEventID {
			return true
		}
		select {
		case <-waitCtx.Done():
			return false
		case <-ticker.C:
		}
	}
}

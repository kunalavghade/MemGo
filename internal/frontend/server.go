package frontend

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	headerTenantID  = "X-Tenant-ID"
	headerRequestID = "X-Request-ID"
	headerAPIKey    = "X-API-Key"
	defaultLimit    = 10
	maxSearchLimit  = 100
)

type CheckpointReader interface {
	GetCheckpoint(ctx context.Context, profileName string, tenantID string) (int64, error)
}

type QueryEmbedder interface {
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
}

type VectorPool interface {
	Vector(profileName string) storage.VectorStore
}

type AccessRecorder interface {
	RecordAccess(ctx context.Context, tenantID string, memoryIDs []string) error
}

type TenantWiper interface {
	WipeTenant(ctx context.Context, tenantID string) (int64, error)
}

type Dependencies struct {
	Metadata       storage.MetadataStore
	Vector         storage.VectorStore
	VectorPool     VectorPool
	Lexical        storage.LexicalStore
	Graph          storage.GraphStore
	Embedder       QueryEmbedder
	Reranker       Reranker
	History        *history.Service
	Matching       *matching.Service
	Checkpoints    CheckpointReader
	Router         *storage.Router
	Metrics        *Metrics
	APIKey         string
	TenantAPIKeys  string
	RateLimitRPS   int
	StoreTimeout   time.Duration
	RequestTimeout time.Duration
	MaxBodyBytes   int64
	Logger         *slog.Logger
}

type Server struct {
	deps    Dependencies
	metrics *Metrics
	auth    *Authenticator
	limiter *RateLimiter
	mux     *http.ServeMux
}

func NewServer(deps Dependencies) *Server {
	if deps.StoreTimeout <= 0 {
		deps.StoreTimeout = 250 * time.Millisecond
	}
	if deps.RequestTimeout <= 0 {
		deps.RequestTimeout = 10 * time.Second
	}
	if deps.MaxBodyBytes <= 0 {
		deps.MaxBodyBytes = 1 << 20
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	metrics := deps.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}

	s := &Server{
		deps:    deps,
		metrics: metrics,
		auth:    NewAuthenticator(deps.APIKey, deps.TenantAPIKeys),
		limiter: NewRateLimiter(deps.RateLimitRPS),
		mux:     http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.withRequestContext(s.mux)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /{$}", s.handleDashboard)
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /readyz", s.handleReady)
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.mux.HandleFunc("POST /v1/memories", s.handleCreateMemory)
	s.mux.HandleFunc("GET /v1/memories/{id}", s.handleGetMemory)
	s.mux.HandleFunc("GET /v1/memories/{id}/history", s.handleGetMemoryHistory)
	s.mux.HandleFunc("POST /v1/memories/{id}/links", s.handleAddMemoryLink)
	s.mux.HandleFunc("PATCH /v1/memories/{id}", s.handleUpdateMemory)
	s.mux.HandleFunc("DELETE /v1/memories/{id}", s.handleDeleteMemory)
	s.mux.HandleFunc("DELETE /v1/tenants/{tenant_id}", s.handleWipeTenant)
	s.mux.HandleFunc("POST /v1/memories/extract", s.handleExtractAsync)
	s.mux.HandleFunc("POST /v1/memories/search", s.handleSearch)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (s *Server) withRequestContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestID := r.Header.Get(headerRequestID)
		if requestID == "" {
			requestID = newID()
		}
		w.Header().Set(headerRequestID, requestID)

		trace := ResolveTrace(r.Header.Get(headerTraceparent))
		w.Header().Set(headerTraceparent, trace.Header)

		ctx, cancel := context.WithTimeout(WithTrace(r.Context(), trace), s.deps.RequestTimeout)
		defer cancel()

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		if authStatus := s.auth.Check(r); authStatus != http.StatusOK {
			label := "unauthorized"
			msg := "unauthorized"
			if authStatus == http.StatusForbidden {
				label = "forbidden"
				msg = "tenant mismatch"
			}
			writeError(rec, authStatus, msg)
			s.metrics.RecordRequest(label, rec.status, time.Since(start).Milliseconds())
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") && !s.limiter.Allow(r.Header.Get(headerTenantID)) {
			writeError(rec, http.StatusTooManyRequests, "rate limit exceeded")
			s.metrics.RecordRequest("rate_limited", rec.status, time.Since(start).Milliseconds())
			return
		}
		next.ServeHTTP(rec, r.WithContext(ctx))

		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		s.metrics.RecordRequest(route, rec.status, time.Since(start).Milliseconds())
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	var waiters map[string]int
	if s.deps.Matching != nil {
		waiters = map[string]int{
			models.QueueIndexing:   s.deps.Matching.WaiterCount(models.QueueIndexing),
			models.QueueExtraction: s.deps.Matching.WaiterCount(models.QueueExtraction),
			models.QueueReflection: s.deps.Matching.WaiterCount(models.QueueReflection),
			models.QueueConflict:   s.deps.Matching.WaiterCount(models.QueueConflict),
		}
	}
	s.metrics.WritePrometheus(w, waiters)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

type createMemoryRequest struct {
	TenantID   string            `json:"tenant_id"`
	AgentID    string            `json:"agent_id,omitempty"`
	Namespace  string            `json:"namespace,omitempty"`
	MemoryType models.MemoryType `json:"memory_type"`
	Content    string            `json:"content"`
	Importance float64           `json:"importance,omitempty"`
	Confidence float64           `json:"confidence,omitempty"`
	Metadata   map[string]any    `json:"metadata,omitempty"`
}

type createMemoryResponse struct {
	Memory      models.Memory `json:"memory"`
	EventID     int64         `json:"event_id"`
	TaskID      string        `json:"task_id"`
	SyncMatched bool          `json:"sync_matched"`
}

func (s *Server) handleCreateMemory(w http.ResponseWriter, r *http.Request) {
	var req createMemoryRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.TenantID == "" {
		req.TenantID = r.Header.Get(headerTenantID)
	}
	if req.TenantID == "" || req.Content == "" {
		writeError(w, http.StatusBadRequest, "tenant_id and content are required")
		return
	}
	if req.MemoryType == "" {
		req.MemoryType = models.MemoryTypeEpisodic
	}

	now := time.Now().UTC()
	memory := models.Memory{
		ID:         newID(),
		TenantID:   req.TenantID,
		AgentID:    req.AgentID,
		Namespace:  req.Namespace,
		MemoryType: req.MemoryType,
		Content:    req.Content,
		Importance: req.Importance,
		Confidence: req.Confidence,
		Metadata:   req.Metadata,
		Version:    1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	event, err := s.deps.History.Append(r.Context(), history.AppendRequest{
		MemoryID:        memory.ID,
		TenantID:        memory.TenantID,
		EventType:       models.EventMemoryCreated,
		ExpectedVersion: 0,
		Payload: map[string]any{
			"memory_type": memory.MemoryType,
			"content":     memory.Content,
		},
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	memory.LastEventID = event.EventID
	stored, err := s.deps.Metadata.Create(r.Context(), memory)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	taskID := newID()
	syncMatched := false
	if s.deps.Matching != nil {
		matched, err := s.deps.Matching.Enqueue(r.Context(), models.Task{
			ID:        taskID,
			QueueName: models.QueueIndexing,
			Payload: map[string]any{
				"tenant_id":   stored.TenantID,
				"memory_id":   stored.ID,
				"memory_type": stored.MemoryType,
				"event_type":  event.EventType,
				"version":     stored.Version,
				"event_id":    event.EventID,
			},
		})
		if err != nil {
			s.deps.Logger.Error("enqueue indexing task failed", "request_id", w.Header().Get(headerRequestID), "memory_id", stored.ID, "error", err)
			writeError(w, http.StatusInternalServerError, "failed to schedule indexing task")
			return
		}
		syncMatched = matched
	}

	writeJSON(w, http.StatusCreated, createMemoryResponse{
		Memory:      stored,
		EventID:     event.EventID,
		TaskID:      taskID,
		SyncMatched: syncMatched,
	})
}

func (s *Server) handleGetMemory(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get(headerTenantID)
	memoryID := r.PathValue("id")
	if tenantID == "" || memoryID == "" {
		writeError(w, http.StatusBadRequest, "X-Tenant-ID header and memory id are required")
		return
	}

	memory, err := s.deps.Metadata.GetByID(r.Context(), tenantID, memoryID)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, memory)
}

type historyResponse struct {
	MemoryID string                `json:"memory_id"`
	Events   []models.HistoryEvent `json:"events"`
}

func (s *Server) handleGetMemoryHistory(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get(headerTenantID)
	memoryID := r.PathValue("id")
	if tenantID == "" || memoryID == "" {
		writeError(w, http.StatusBadRequest, "X-Tenant-ID header and memory id are required")
		return
	}
	if s.deps.History == nil {
		writeError(w, http.StatusServiceUnavailable, "history service is unavailable")
		return
	}

	events, err := s.deps.History.ListByMemory(r.Context(), tenantID, memoryID)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	if events == nil {
		events = []models.HistoryEvent{}
	}
	writeJSON(w, http.StatusOK, historyResponse{
		MemoryID: memoryID,
		Events:   events,
	})
}

type addLinkRequest struct {
	RelatedMemoryID string `json:"related_memory_id"`
	RelationType    string `json:"relation_type"`
}

func (s *Server) handleAddMemoryLink(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get(headerTenantID)
	memoryID := r.PathValue("id")
	if tenantID == "" || memoryID == "" {
		writeError(w, http.StatusBadRequest, "X-Tenant-ID header and memory id are required")
		return
	}
	if s.deps.Graph == nil {
		writeError(w, http.StatusServiceUnavailable, "graph store is unavailable")
		return
	}

	var req addLinkRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.RelatedMemoryID == "" || req.RelationType == "" {
		writeError(w, http.StatusBadRequest, "related_memory_id and relation_type are required")
		return
	}
	if _, err := s.deps.Metadata.GetByID(r.Context(), tenantID, memoryID); err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	edge := models.Edge{
		MemoryID:        memoryID,
		RelatedMemoryID: req.RelatedMemoryID,
		RelationType:    req.RelationType,
	}
	if err := s.deps.Graph.UpsertEdges(r.Context(), tenantID, []models.Edge{edge}); err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, edge)
}

type updateMemoryRequest struct {
	ExpectedVersion int64             `json:"expected_version"`
	MemoryType      models.MemoryType `json:"memory_type,omitempty"`
	Content         *string           `json:"content,omitempty"`
	Importance      *float64          `json:"importance,omitempty"`
	Confidence      *float64          `json:"confidence,omitempty"`
	Metadata        map[string]any    `json:"metadata,omitempty"`
}

func (s *Server) handleUpdateMemory(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get(headerTenantID)
	memoryID := r.PathValue("id")
	if tenantID == "" || memoryID == "" {
		writeError(w, http.StatusBadRequest, "X-Tenant-ID header and memory id are required")
		return
	}

	var req updateMemoryRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ExpectedVersion < 1 {
		writeError(w, http.StatusBadRequest, "expected_version must be at least 1")
		return
	}

	existing, err := s.deps.Metadata.GetByID(r.Context(), tenantID, memoryID)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	updated := existing
	if req.MemoryType != "" {
		updated.MemoryType = req.MemoryType
	}
	if req.Content != nil {
		updated.Content = *req.Content
	}
	if req.Importance != nil {
		updated.Importance = *req.Importance
	}
	if req.Confidence != nil {
		updated.Confidence = *req.Confidence
	}
	if req.Metadata != nil {
		updated.Metadata = req.Metadata
	}
	updated.UpdatedAt = time.Now().UTC()

	event, err := s.deps.History.Append(r.Context(), history.AppendRequest{
		MemoryID:        updated.ID,
		TenantID:        updated.TenantID,
		EventType:       models.EventMemoryUpdated,
		ExpectedVersion: req.ExpectedVersion,
		Payload: map[string]any{
			"memory_type": updated.MemoryType,
			"content":     updated.Content,
		},
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	updated.Version = event.Version
	updated.LastEventID = event.EventID
	stored, err := s.deps.Metadata.Update(r.Context(), updated)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	taskID, syncMatched, err := s.enqueueProjection(r.Context(), stored, event)
	if err != nil {
		s.deps.Logger.Error("enqueue update indexing task failed", "request_id", w.Header().Get(headerRequestID), "memory_id", stored.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to schedule indexing task")
		return
	}

	writeJSON(w, http.StatusOK, createMemoryResponse{
		Memory:      stored,
		EventID:     event.EventID,
		TaskID:      taskID,
		SyncMatched: syncMatched,
	})
}

type deleteMemoryResponse struct {
	MemoryID    string `json:"memory_id"`
	EventID     int64  `json:"event_id"`
	TaskID      string `json:"task_id"`
	SyncMatched bool   `json:"sync_matched"`
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get(headerTenantID)
	memoryID := r.PathValue("id")
	if tenantID == "" || memoryID == "" {
		writeError(w, http.StatusBadRequest, "X-Tenant-ID header and memory id are required")
		return
	}

	existing, err := s.deps.Metadata.GetByID(r.Context(), tenantID, memoryID)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	event, err := s.deps.History.Append(r.Context(), history.AppendRequest{
		MemoryID:        existing.ID,
		TenantID:        existing.TenantID,
		EventType:       models.EventMemoryDeleted,
		ExpectedVersion: existing.Version,
		Payload: map[string]any{
			"memory_type": existing.MemoryType,
		},
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	if err := s.deps.Metadata.Delete(r.Context(), tenantID, memoryID); err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	taskID, syncMatched, err := s.enqueueProjection(r.Context(), existing, event)
	if err != nil {
		s.deps.Logger.Error("enqueue delete indexing task failed", "request_id", w.Header().Get(headerRequestID), "memory_id", existing.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to schedule delete projection task")
		return
	}

	writeJSON(w, http.StatusOK, deleteMemoryResponse{
		MemoryID:    existing.ID,
		EventID:     event.EventID,
		TaskID:      taskID,
		SyncMatched: syncMatched,
	})
}

func (s *Server) handleWipeTenant(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("tenant_id")
	headerTenant := r.Header.Get(headerTenantID)
	if tenantID == "" {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return
	}
	if headerTenant != "" && headerTenant != tenantID {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	wiper, ok := s.deps.Metadata.(TenantWiper)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "tenant wipe is not supported")
		return
	}
	deleted, err := wiper.WipeTenant(r.Context(), tenantID)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tenant_id": tenantID,
		"deleted":   deleted,
	})
}

type extractRequest struct {
	TenantID  string `json:"tenant_id,omitempty"`
	AgentID   string `json:"agent_id,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Text      string `json:"text"`
}

type extractResponse struct {
	TaskID      string `json:"task_id"`
	QueueName   string `json:"queue_name"`
	SyncMatched bool   `json:"sync_matched"`
}

func (s *Server) handleExtractAsync(w http.ResponseWriter, r *http.Request) {
	var req extractRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.TenantID == "" {
		req.TenantID = r.Header.Get(headerTenantID)
	}
	if req.TenantID == "" || req.Text == "" {
		writeError(w, http.StatusBadRequest, "tenant_id and text are required")
		return
	}
	if s.deps.Matching == nil {
		writeError(w, http.StatusServiceUnavailable, "task matching service is unavailable")
		return
	}

	taskID := newID()
	matched, err := s.deps.Matching.Enqueue(r.Context(), models.Task{
		ID:        taskID,
		QueueName: models.QueueExtraction,
		Payload: map[string]any{
			"tenant_id": req.TenantID,
			"agent_id":  req.AgentID,
			"namespace": req.Namespace,
			"text":      req.Text,
		},
	})
	if err != nil {
		s.deps.Logger.Error("enqueue extraction task failed", "request_id", w.Header().Get(headerRequestID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to schedule extraction task")
		return
	}

	writeJSON(w, http.StatusAccepted, extractResponse{
		TaskID:      taskID,
		QueueName:   models.QueueExtraction,
		SyncMatched: matched,
	})
}

func (s *Server) enqueueProjection(ctx context.Context, memory models.Memory, event models.HistoryEvent) (string, bool, error) {
	taskID := newID()
	if s.deps.Matching == nil {
		return taskID, false, nil
	}
	matched, err := s.deps.Matching.Enqueue(ctx, models.Task{
		ID:        taskID,
		QueueName: models.QueueIndexing,
		Payload: map[string]any{
			"tenant_id":   memory.TenantID,
			"memory_id":   memory.ID,
			"memory_type": memory.MemoryType,
			"event_type":  event.EventType,
			"version":     event.Version,
			"event_id":    event.EventID,
		},
	})
	return taskID, matched, err
}

type searchRequest struct {
	TenantID    string                 `json:"tenant_id"`
	MemoryType  models.MemoryType      `json:"memory_type,omitempty"`
	Query       string                 `json:"query"`
	Embedding   []float32              `json:"embedding,omitempty"`
	Filter      map[string]any         `json:"filter,omitempty"`
	Limit       int                    `json:"limit,omitempty"`
	Consistency models.ConsistencyMode `json:"consistency,omitempty"`
	MinEventID  int64                  `json:"min_event_id,omitempty"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req searchRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.TenantID == "" {
		req.TenantID = r.Header.Get(headerTenantID)
	}
	if req.TenantID == "" || (req.Query == "" && len(req.Embedding) == 0) {
		writeError(w, http.StatusBadRequest, "tenant_id and query or embedding are required")
		return
	}
	if req.Limit <= 0 {
		req.Limit = defaultLimit
	}
	if req.Limit > maxSearchLimit {
		req.Limit = maxSearchLimit
	}

	var preDegraded []string
	if needsCheckpointWait(req.Consistency, req.MinEventID) && s.deps.Checkpoints != nil {
		profileName := s.resolveProfileName(req.TenantID, req.MemoryType)
		if !s.waitForCheckpoint(r.Context(), profileName, req.TenantID, req.MinEventID) {
			preDegraded = append(preDegraded, "checkpoint_wait")
		}
	}

	if len(req.Embedding) == 0 && req.Query != "" && s.deps.Embedder != nil && s.deps.Vector != nil {
		embCtx, cancel := context.WithTimeout(r.Context(), s.deps.StoreTimeout)
		vectors, err := s.deps.Embedder.EmbedBatch(embCtx, []string{req.Query})
		cancel()
		if err != nil || len(vectors) != 1 || len(vectors[0]) == 0 {
			preDegraded = append(preDegraded, "embedder")
		} else {
			req.Embedding = vectors[0]
		}
	}

	resultSets, degraded := s.scatterGather(r.Context(), req)
	degraded = append(preDegraded, degraded...)

	poolLimit := req.Limit * 2
	if poolLimit < 20 {
		poolLimit = 20
	}
	if poolLimit > maxSearchLimit {
		poolLimit = maxSearchLimit
	}

	fused := FuseRRF(resultSets, defaultRRFConstant, poolLimit)
	if s.deps.Graph != nil && len(fused) > 0 {
		seedCount := min(len(fused), 5)
		seedIDs := make([]string, seedCount)
		for i := 0; i < seedCount; i++ {
			seedIDs[i] = fused[i].MemoryID
		}
		graphCtx, cancel := context.WithTimeout(r.Context(), s.deps.StoreTimeout)
		graphHits, err := s.deps.Graph.Traverse(graphCtx, req.TenantID, seedIDs, 2, poolLimit)
		cancel()
		if err != nil {
			degraded = append(degraded, s.deps.Graph.Name())
		} else if len(graphHits) > 0 {
			seenPrimary := make(map[string]struct{})
			for _, set := range resultSets {
				for _, h := range set {
					seenPrimary[h.MemoryID] = struct{}{}
				}
			}
			novelGraphHits := make([]models.ScoredHit, 0, len(graphHits))
			for _, h := range graphHits {
				if _, exists := seenPrimary[h.MemoryID]; !exists {
					novelGraphHits = append(novelGraphHits, h)
				}
			}
			if len(novelGraphHits) > 0 {
				weights := make([]float64, len(resultSets)+1)
				for i := range resultSets {
					weights[i] = 1.0
				}
				weights[len(resultSets)] = 0.9
				resultSets = append(resultSets, novelGraphHits)
				fused = FuseRRFWeighted(resultSets, weights, defaultRRFConstant, poolLimit)
			}
		}
	}

	s.metrics.RecordSearchDegraded(len(degraded))

	ids := make([]string, len(fused))
	for i, hit := range fused {
		ids[i] = hit.MemoryID
	}

	memories, err := s.deps.Metadata.GetByIDs(r.Context(), req.TenantID, ids)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	byID := make(map[string]models.Memory, len(memories))
	for _, m := range memories {
		byID[m.ID] = m
	}

	items := make([]models.RankedMemory, 0, len(fused))
	for _, hit := range fused {
		memory, ok := byID[hit.MemoryID]
		if !ok {
			continue
		}
		items = append(items, models.RankedMemory{
			Memory: memory,
			Score:  hit.Score,
			Source: hit.Source,
		})
	}

	items = ApplyRankingSignals(items, time.Now().UTC(), DefaultRankingWeights())
	if req.Query != "" && len(items) > 1 {
		items = BoostQueryCoverage(req.Query, items)
	}
	if s.deps.Reranker != nil && req.Query != "" && len(items) > 1 {
		rerankCtx, cancel := context.WithTimeout(r.Context(), s.deps.StoreTimeout)
		reranked, err := s.deps.Reranker.Rerank(rerankCtx, req.Query, items)
		cancel()
		if err != nil {
			degraded = append(degraded, "reranker")
			s.metrics.RecordSearchDegraded(1)
		} else {
			items = reranked
		}
	}
	if len(items) > req.Limit {
		items = items[:req.Limit]
	}

	returnedIDs := make([]string, len(items))
	for i, item := range items {
		returnedIDs[i] = item.Memory.ID
	}
	if len(returnedIDs) > 0 {
		if recorder, ok := s.deps.Metadata.(AccessRecorder); ok {
			_ = recorder.RecordAccess(r.Context(), req.TenantID, returnedIDs)
		}
	}

	writeJSON(w, http.StatusOK, models.SearchResult{
		Items:          items,
		DegradedStores: degraded,
		LatencyMs:      time.Since(start).Milliseconds(),
	})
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

	ticker := time.NewTicker(10 * time.Millisecond)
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

func (s *Server) scatterGather(ctx context.Context, req searchRequest) ([][]models.ScoredHit, []string) {
	type outcome struct {
		store string
		hits  []models.ScoredHit
		err   error
	}

	spec := storage.IndexSpec{TenantID: req.TenantID}
	if s.deps.Router != nil {
		profile := s.deps.Router.Resolve(req.TenantID, req.MemoryType)
		spec.Profile = profile.Name
		spec.ModelID = profile.Vector.EmbeddingModel
		spec.Dimensions = profile.Vector.Dimensions
		spec.Metric = profile.Vector.Metric
		spec.Isolation = profile.Isolation
	}

	candidateLimit := req.Limit * 3
	if candidateLimit < 30 {
		candidateLimit = 30
	}
	if candidateLimit > maxSearchLimit {
		candidateLimit = maxSearchLimit
	}

	var tasks []func() outcome
	vector := s.deps.Vector
	if s.deps.VectorPool != nil && spec.Profile != "" {
		if pooled := s.deps.VectorPool.Vector(spec.Profile); pooled != nil {
			vector = pooled
		}
	}
	if vector != nil && len(req.Embedding) > 0 {
		tasks = append(tasks, func() outcome {
			storeCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
			defer cancel()
			hits, err := vector.Search(storeCtx, spec, storage.VectorQuery{
				Embedding: req.Embedding,
				Limit:     candidateLimit,
				Filter:    req.Filter,
			})
			return outcome{store: vector.Name(), hits: hits, err: err}
		})
	}
	if s.deps.Lexical != nil && req.Query != "" {
		lexical := s.deps.Lexical
		tasks = append(tasks, func() outcome {
			storeCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
			defer cancel()
			hits, err := lexical.Search(storeCtx, req.TenantID, req.Query, req.Filter, candidateLimit)
			return outcome{store: lexical.Name(), hits: hits, err: err}
		})
	}

	outcomes := make([]outcome, len(tasks))
	var wg sync.WaitGroup
	for i, fn := range tasks {
		wg.Add(1)
		go func(idx int, work func() outcome) {
			defer wg.Done()
			outcomes[idx] = work()
		}(i, fn)
	}
	wg.Wait()

	resultSets := make([][]models.ScoredHit, 0, len(outcomes))
	var degraded []string
	for _, out := range outcomes {
		if out.err != nil {
			degraded = append(degraded, out.store)
			continue
		}
		resultSets = append(resultSets, out.hits)
	}
	return resultSets, degraded
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, s.deps.MaxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain a single JSON object")
	}
	return nil
}

func (s *Server) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, models.ErrNotFound):
		writeError(w, http.StatusNotFound, "resource not found")
	case errors.Is(err, models.ErrConflict):
		writeError(w, http.StatusConflict, "version conflict")
	case errors.Is(err, models.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.deps.Logger.Error("request failed", "request_id", w.Header().Get(headerRequestID), "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func newID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw[:])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

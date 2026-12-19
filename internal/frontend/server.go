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
	defaultLimit    = 10
	maxSearchLimit  = 100
)

type Dependencies struct {
	Metadata       storage.MetadataStore
	Vector         storage.VectorStore
	Lexical        storage.LexicalStore
	Graph          storage.GraphStore
	History        *history.Service
	Matching       *matching.Service
	Router         *storage.Router
	StoreTimeout   time.Duration
	RequestTimeout time.Duration
	MaxBodyBytes   int64
	Logger         *slog.Logger
}

type Server struct {
	deps Dependencies
	mux  *http.ServeMux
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

	s := &Server{
		deps: deps,
		mux:  http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.withRequestContext(s.mux)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /readyz", s.handleReady)
	s.mux.HandleFunc("POST /v1/memories", s.handleCreateMemory)
	s.mux.HandleFunc("GET /v1/memories/{id}", s.handleGetMemory)
	s.mux.HandleFunc("POST /v1/memories/search", s.handleSearch)
}

func (s *Server) withRequestContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := r.Header.Get(headerRequestID)
		if requestID == "" {
			requestID = newID()
		}
		w.Header().Set(headerRequestID, requestID)

		ctx, cancel := context.WithTimeout(r.Context(), s.deps.RequestTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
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

type searchRequest struct {
	TenantID   string            `json:"tenant_id"`
	MemoryType models.MemoryType `json:"memory_type,omitempty"`
	Query      string            `json:"query"`
	Embedding  []float32         `json:"embedding,omitempty"`
	Filter     map[string]any    `json:"filter,omitempty"`
	Limit      int               `json:"limit,omitempty"`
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

	resultSets, degraded := s.scatterGather(r.Context(), req)
	fused := FuseRRF(resultSets, defaultRRFConstant, req.Limit)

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

	writeJSON(w, http.StatusOK, models.SearchResult{
		Items:          items,
		DegradedStores: degraded,
		LatencyMs:      time.Since(start).Milliseconds(),
	})
}

func (s *Server) scatterGather(ctx context.Context, req searchRequest) ([][]models.ScoredHit, []string) {
	type outcome struct {
		store string
		hits  []models.ScoredHit
		err   error
	}

	var spec storage.IndexSpec
	if s.deps.Router != nil {
		profile := s.deps.Router.Resolve(req.TenantID, req.MemoryType)
		spec = storage.IndexSpec{
			Profile:    profile.Name,
			TenantID:   req.TenantID,
			ModelID:    profile.Vector.EmbeddingModel,
			Dimensions: profile.Vector.Dimensions,
			Metric:     profile.Vector.Metric,
			Isolation:  profile.Isolation,
		}
	}

	var tasks []func() outcome
	if s.deps.Vector != nil && len(req.Embedding) > 0 {
		vector := s.deps.Vector
		tasks = append(tasks, func() outcome {
			storeCtx, cancel := context.WithTimeout(ctx, s.deps.StoreTimeout)
			defer cancel()
			hits, err := vector.Search(storeCtx, spec, storage.VectorQuery{
				Embedding: req.Embedding,
				Limit:     req.Limit,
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
			hits, err := lexical.Search(storeCtx, req.TenantID, req.Query, req.Filter, req.Limit)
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

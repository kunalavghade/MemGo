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

	minBackgroundEmbed = 30 * time.Second
	feedbackWeight     = 0.3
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

type FeedbackRecorder interface {
	RecordFeedback(ctx context.Context, tenantID string, memoryID string, signal float64, weight float64) (float64, error)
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
	EmbedTimeout   time.Duration
	RequestTimeout time.Duration
	MaxBodyBytes   int64
	Logger         *slog.Logger
}

type Server struct {
	deps     Dependencies
	metrics  *Metrics
	auth     *Authenticator
	limiter  *RateLimiter
	embedder *queryEmbedder
	access   *accessTracker
	mux      *http.ServeMux
}

func NewServer(deps Dependencies) *Server {
	if deps.StoreTimeout <= 0 {
		deps.StoreTimeout = 250 * time.Millisecond
	}
	if deps.EmbedTimeout <= 0 {
		deps.EmbedTimeout = 2 * time.Second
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
	if deps.Embedder != nil {
		s.embedder = newQueryEmbedder(deps.Embedder, deps.EmbedTimeout, max(deps.RequestTimeout, minBackgroundEmbed))
	}
	if recorder, ok := deps.Metadata.(AccessRecorder); ok {
		s.access = newAccessTracker(recorder, deps.Logger)
	}
	s.registerRoutes()
	return s
}

func (s *Server) Close() {
	if s.access != nil {
		s.access.close()
	}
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
	s.mux.HandleFunc("POST /v1/memories/{id}/feedback", s.handleFeedback)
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
	SessionID  string            `json:"session_id,omitempty"`
	ExpiresAt  *time.Time        `json:"expires_at,omitempty"`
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
		SessionID:  req.SessionID,
		ExpiresAt:  req.ExpiresAt,
		MemoryType: req.MemoryType,
		Content:    req.Content,
		Importance: req.Importance,
		Confidence: req.Confidence,
		Metadata:   req.Metadata,
		Version:    1,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	change, syncMatched, err := s.commitChange(r.Context(), history.ChangeRequest{
		EventType: models.EventMemoryCreated,
		Memory:    memory,
		Payload:   memory.Snapshot(),
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	writeJSON(w, http.StatusCreated, createMemoryResponse{
		Memory:      change.Memory,
		EventID:     change.Event.EventID,
		TaskID:      change.IndexTaskID,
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
	ExpiresAt       *time.Time        `json:"expires_at,omitempty"`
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
	if req.ExpiresAt != nil {
		updated.ExpiresAt = req.ExpiresAt
	}
	updated.UpdatedAt = time.Now().UTC()

	change, syncMatched, err := s.commitChange(r.Context(), history.ChangeRequest{
		EventType:       models.EventMemoryUpdated,
		Memory:          updated,
		ExpectedVersion: req.ExpectedVersion,
		Payload:         updated.Snapshot(),
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, createMemoryResponse{
		Memory:      change.Memory,
		EventID:     change.Event.EventID,
		TaskID:      change.IndexTaskID,
		SyncMatched: syncMatched,
	})
}

type feedbackRequest struct {
	Helpful *bool `json:"helpful"`
}

type feedbackResponse struct {
	MemoryID      string  `json:"memory_id"`
	FeedbackScore float64 `json:"feedback_score"`
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request) {
	tenantID := r.Header.Get(headerTenantID)
	memoryID := r.PathValue("id")
	if tenantID == "" || memoryID == "" {
		writeError(w, http.StatusBadRequest, "X-Tenant-ID header and memory id are required")
		return
	}
	recorder, ok := s.deps.Metadata.(FeedbackRecorder)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "feedback is not supported by this store")
		return
	}
	var req feedbackRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Helpful == nil {
		writeError(w, http.StatusBadRequest, "helpful is required")
		return
	}

	signal := -1.0
	if *req.Helpful {
		signal = 1.0
	}
	score, err := recorder.RecordFeedback(r.Context(), tenantID, memoryID, signal, feedbackWeight)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, feedbackResponse{MemoryID: memoryID, FeedbackScore: score})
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

	change, syncMatched, err := s.commitChange(r.Context(), history.ChangeRequest{
		EventType:       models.EventMemoryDeleted,
		Memory:          existing,
		ExpectedVersion: existing.Version,
		Payload: map[string]any{
			"memory_type": existing.MemoryType,
		},
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, deleteMemoryResponse{
		MemoryID:    existing.ID,
		EventID:     change.Event.EventID,
		TaskID:      change.IndexTaskID,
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
	SessionID string `json:"session_id,omitempty"`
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
			"tenant_id":  req.TenantID,
			"agent_id":   req.AgentID,
			"namespace":  req.Namespace,
			"session_id": req.SessionID,
			"text":       req.Text,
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

func (s *Server) commitChange(ctx context.Context, req history.ChangeRequest) (models.MemoryChange, bool, error) {
	if s.deps.Matching != nil {
		req.IndexTaskID = newID()
	}
	applied, err := s.deps.History.Commit(ctx, history.CommitRequest{Changes: []history.ChangeRequest{req}})
	if err != nil {
		return models.MemoryChange{}, false, err
	}
	if s.deps.Matching == nil {
		return applied[0], false, nil
	}
	return applied[0], s.deps.Matching.Notify(models.QueueIndexing), nil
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

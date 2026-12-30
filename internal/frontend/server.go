package frontend

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/kunalavghade/MemGo/internal/auth"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/metrics"
	"github.com/kunalavghade/MemGo/internal/redact"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	headerTenantID  = "X-Tenant-ID"
	headerRequestID = "X-Request-ID"
	headerAPIKey    = "X-API-Key"

	minBackgroundEmbed = 30 * time.Second
	readyTimeout       = 2 * time.Second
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

type Dependencies struct {
	Metadata          storage.MetadataStore
	Vector            storage.VectorStore
	VectorPool        VectorPool
	Lexical           storage.LexicalStore
	Graph             storage.GraphStore
	Embedder          QueryEmbedder
	Reranker          Reranker
	History           *history.Service
	Matching          *matching.Service
	Checkpoints       CheckpointReader
	Router            *storage.Router
	Metrics           *metrics.Metrics
	Masker            *redact.Masker
	Ready             func(ctx context.Context) error
	Auth              *auth.Authenticator
	RequireClientCert bool
	RateLimitRPS      int
	StoreTimeout      time.Duration
	EmbedTimeout      time.Duration
	RequestTimeout    time.Duration
	MaxBodyBytes      int64
	Logger            *slog.Logger
}

type Server struct {
	deps     Dependencies
	metrics  *metrics.Metrics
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
	if deps.Auth == nil {
		deps.Auth = &auth.Authenticator{}
	}
	if deps.Metrics == nil {
		deps.Metrics = metrics.New()
	}

	s := &Server{
		deps:    deps,
		metrics: deps.Metrics,
		limiter: NewRateLimiter(deps.RateLimitRPS),
		mux:     http.NewServeMux(),
	}
	if deps.Embedder != nil {
		s.embedder = newQueryEmbedder(deps.Embedder, deps.EmbedTimeout, max(deps.RequestTimeout, minBackgroundEmbed))
	}
	if recorder, ok := deps.Metadata.(AccessRecorder); ok {
		s.access = newAccessTracker(recorder, deps.Logger)
	}
	if deps.Matching != nil {
		s.metrics.WatchWaiters(deps.Matching)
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
	s.mux.Handle("GET /metrics", s.metrics.Handler())
	s.mux.HandleFunc("POST /v1/memories", s.requireRole(auth.RoleWriter, s.handleCreateMemory))
	s.mux.HandleFunc("GET /v1/memories/{id}", s.requireRole(auth.RoleReader, s.handleGetMemory))
	s.mux.HandleFunc("GET /v1/memories/{id}/history", s.requireRole(auth.RoleReader, s.handleGetMemoryHistory))
	s.mux.HandleFunc("POST /v1/memories/{id}/links", s.requireRole(auth.RoleWriter, s.handleAddMemoryLink))
	s.mux.HandleFunc("POST /v1/memories/{id}/feedback", s.requireRole(auth.RoleWriter, s.handleFeedback))
	s.mux.HandleFunc("PATCH /v1/memories/{id}", s.requireRole(auth.RoleWriter, s.handleUpdateMemory))
	s.mux.HandleFunc("DELETE /v1/memories/{id}", s.requireRole(auth.RoleWriter, s.handleDeleteMemory))
	s.mux.HandleFunc("GET /v1/tenants/{tenant_id}/usage", s.requireRole(auth.RoleReader, s.handleTenantUsage))
	s.mux.HandleFunc("DELETE /v1/tenants/{tenant_id}", s.requireRole(auth.RoleAdmin, s.handleWipeTenant))
	s.mux.HandleFunc("POST /v1/memories/extract", s.requireRole(auth.RoleWriter, s.handleExtractAsync))
	s.mux.HandleFunc("POST /v1/memories/search", s.requireRole(auth.RoleReader, s.handleSearch))
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if s.deps.Ready != nil {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if err := s.deps.Ready(ctx); err != nil {
			s.deps.Logger.Warn("not ready", "error", err)
			writeError(w, http.StatusServiceUnavailable, "database is unreachable")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

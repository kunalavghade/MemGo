package frontend

import (
	"context"
	"net/http"
	"time"

	"github.com/kunalavghade/MemGo/internal/auth"
	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/models"
)

type createMemoryRequest struct {
	TenantID   string            `json:"tenant_id"`
	AgentID    string            `json:"agent_id,omitempty"`
	Namespace  string            `json:"namespace,omitempty"`
	SessionID  string            `json:"session_id,omitempty"`
	ExpiresAt  *time.Time        `json:"expires_at,omitempty"`
	OccurredAt *time.Time        `json:"occurred_at,omitempty"`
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
	target, err := resolveOwner(r, owner{tenantID: req.TenantID, agentID: req.AgentID, namespace: req.Namespace})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	if target.tenantID == "" || req.Content == "" {
		writeError(w, http.StatusBadRequest, "tenant_id and content are required")
		return
	}
	if req.MemoryType == "" {
		req.MemoryType = models.MemoryTypeEpisodic
	}

	now := time.Now().UTC()
	memory := models.Memory{
		ID:         newID(),
		TenantID:   target.tenantID,
		AgentID:    target.agentID,
		Namespace:  target.namespace,
		SessionID:  req.SessionID,
		ExpiresAt:  req.ExpiresAt,
		MemoryType: req.MemoryType,
		Content:    withRealDates(s.deps.Masker.Mask(req.Content), req.OccurredAt),
		Importance: req.Importance,
		Confidence: req.Confidence,
		Metadata:   withOccurredAt(req.Metadata, req.OccurredAt),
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
	memory, err := s.loadMemory(r)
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

	if auth.FromContext(r.Context()).IsScoped() {
		if _, err := s.loadMemory(r); err != nil {
			s.writeServiceError(w, r, err)
			return
		}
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
	var req updateMemoryRequest
	if err := s.decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ExpectedVersion < 1 {
		writeError(w, http.StatusBadRequest, "expected_version must be at least 1")
		return
	}

	existing, err := s.loadMemory(r)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	updated := existing
	if req.MemoryType != "" {
		updated.MemoryType = req.MemoryType
	}
	if req.Content != nil {
		updated.Content = s.deps.Masker.Mask(*req.Content)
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

type deleteMemoryResponse struct {
	MemoryID    string `json:"memory_id"`
	EventID     int64  `json:"event_id"`
	TaskID      string `json:"task_id"`
	SyncMatched bool   `json:"sync_matched"`
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	existing, err := s.loadMemory(r)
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

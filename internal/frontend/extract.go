package frontend

import (
	"net/http"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

type extractRequest struct {
	TenantID   string     `json:"tenant_id,omitempty"`
	AgentID    string     `json:"agent_id,omitempty"`
	Namespace  string     `json:"namespace,omitempty"`
	SessionID  string     `json:"session_id,omitempty"`
	OccurredAt *time.Time `json:"occurred_at,omitempty"`
	Text       string     `json:"text"`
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
	target, err := resolveOwner(r, owner{tenantID: req.TenantID, agentID: req.AgentID, namespace: req.Namespace})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	if target.tenantID == "" || req.Text == "" {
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
			"tenant_id":  target.tenantID,
			"agent_id":   target.agentID,
			"namespace":  target.namespace,
			"session_id": req.SessionID,
			"text":       datedConversation(s.deps.Masker.Mask(req.Text), req.OccurredAt),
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

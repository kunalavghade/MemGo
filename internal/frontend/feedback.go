package frontend

import (
	"context"
	"net/http"
)

type FeedbackRecorder interface {
	RecordFeedback(ctx context.Context, tenantID string, memoryID string, signal float64, weight float64) (float64, error)
}

type feedbackRequest struct {
	Helpful *bool `json:"helpful"`
}

type feedbackResponse struct {
	MemoryID      string  `json:"memory_id"`
	FeedbackScore float64 `json:"feedback_score"`
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request) {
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

	memory, err := s.loadMemory(r)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	signal := -1.0
	if *req.Helpful {
		signal = 1.0
	}
	score, err := recorder.RecordFeedback(r.Context(), memory.TenantID, memory.ID, signal, feedbackWeight)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, feedbackResponse{MemoryID: memory.ID, FeedbackScore: score})
}

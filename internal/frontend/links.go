package frontend

import (
	"net/http"

	"github.com/kunalavghade/MemGo/internal/models"
)

type addLinkRequest struct {
	RelatedMemoryID string `json:"related_memory_id"`
	RelationType    string `json:"relation_type"`
}

func (s *Server) handleAddMemoryLink(w http.ResponseWriter, r *http.Request) {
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
	memory, err := s.loadMemory(r)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}

	edge := models.Edge{
		MemoryID:        memory.ID,
		RelatedMemoryID: req.RelatedMemoryID,
		RelationType:    req.RelationType,
	}
	if err := s.deps.Graph.UpsertEdges(r.Context(), memory.TenantID, []models.Edge{edge}); err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, edge)
}

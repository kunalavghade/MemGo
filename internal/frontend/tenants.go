package frontend

import (
	"context"
	"net/http"

	"github.com/kunalavghade/MemGo/internal/auth"
	"github.com/kunalavghade/MemGo/internal/models"
)

type TenantWiper interface {
	WipeTenant(ctx context.Context, tenantID string) (int64, error)
}

func (s *Server) handleWipeTenant(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("tenant_id")
	if tenantID == "" {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return
	}
	principal := auth.FromContext(r.Context())
	if r.Header.Get(headerTenantID) != "" && r.Header.Get(headerTenantID) != tenantID || !principal.OwnsTenant(tenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	if principal.IsScoped() {
		writeError(w, http.StatusForbidden, "a credential limited to one agent or namespace cannot wipe a tenant")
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

type UsageReader interface {
	TenantUsage(ctx context.Context, tenantID string) (models.Usage, error)
}

func (s *Server) handleTenantUsage(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("tenant_id")
	if !auth.FromContext(r.Context()).OwnsTenant(tenantID) {
		writeError(w, http.StatusForbidden, "tenant mismatch")
		return
	}
	reader, ok := s.deps.Metadata.(UsageReader)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "usage is not supported by this store")
		return
	}
	usage, err := reader.TenantUsage(r.Context(), tenantID)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

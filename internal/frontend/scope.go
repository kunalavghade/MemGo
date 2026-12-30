package frontend

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/kunalavghade/MemGo/internal/auth"
	"github.com/kunalavghade/MemGo/internal/models"
)

var errForbidden = errors.New("forbidden")

type owner struct {
	tenantID  string
	agentID   string
	namespace string
}

func resolveOwner(r *http.Request, requested owner) (owner, error) {
	principal := auth.FromContext(r.Context())
	if requested.tenantID == "" {
		requested.tenantID = r.Header.Get(headerTenantID)
	}
	if !principal.OwnsTenant(requested.tenantID) {
		return owner{}, fmt.Errorf("%w: tenant mismatch", errForbidden)
	}
	var err error
	if requested.agentID, err = narrow("agent_id", requested.agentID, principal.AgentID); err != nil {
		return owner{}, err
	}
	requested.namespace, err = narrow("namespace", requested.namespace, principal.Namespace)
	return requested, err
}

func narrow(field string, requested string, allowed string) (string, error) {
	if allowed == "" {
		return requested, nil
	}
	if requested != "" && requested != allowed {
		return "", fmt.Errorf("%w: %s mismatch", errForbidden, field)
	}
	return allowed, nil
}

func (s *Server) loadMemory(r *http.Request) (models.Memory, error) {
	tenantID := r.Header.Get(headerTenantID)
	memoryID := r.PathValue("id")
	if tenantID == "" || memoryID == "" {
		return models.Memory{}, fmt.Errorf("X-Tenant-ID header and memory id are required: %w", models.ErrInvalidInput)
	}
	return s.loadAccessible(r, tenantID, memoryID)
}

func (s *Server) loadAccessible(r *http.Request, tenantID string, memoryID string) (models.Memory, error) {
	memory, err := s.deps.Metadata.GetByID(r.Context(), tenantID, memoryID)
	if err != nil {
		return models.Memory{}, err
	}
	if !auth.FromContext(r.Context()).CanAccess(memory) {
		return models.Memory{}, fmt.Errorf("memory %s is outside the caller's scope: %w", memoryID, models.ErrNotFound)
	}
	return memory, nil
}

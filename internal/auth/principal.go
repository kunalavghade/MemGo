package auth

import (
	"context"
	"fmt"
	"strings"

	"github.com/kunalavghade/MemGo/internal/models"
)

type Role int

const (
	RoleReader Role = iota + 1
	RoleWriter
	RoleAdmin
)

var rolesByName = map[string]Role{"reader": RoleReader, "writer": RoleWriter, "admin": RoleAdmin}

func ParseRole(name string) (Role, error) {
	role, ok := rolesByName[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return 0, fmt.Errorf("role %q must be reader, writer or admin", name)
	}
	return role, nil
}

type Principal struct {
	TenantID  string
	AgentID   string
	Namespace string
	Role      Role
}

func (p Principal) Can(required Role) bool {
	return p.Role >= required
}

func (p Principal) OwnsTenant(tenantID string) bool {
	return p.TenantID == "" || p.TenantID == tenantID
}

func (p Principal) IsScoped() bool {
	return p.AgentID != "" || p.Namespace != ""
}

func (p Principal) CanAccess(memory models.Memory) bool {
	return p.OwnsTenant(memory.TenantID) &&
		(p.AgentID == "" || p.AgentID == memory.AgentID) &&
		(p.Namespace == "" || p.Namespace == memory.Namespace)
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, principal)
}

func FromContext(ctx context.Context) Principal {
	principal, _ := ctx.Value(principalKey{}).(Principal)
	return principal
}

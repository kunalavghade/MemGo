package postgres

import (
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
)

func scopeFilter(alias string, scope models.SearchScope, args []any) (string, []any, error) {
	clause := fmt.Sprintf(" AND (%[1]s.expires_at IS NULL OR %[1]s.expires_at > NOW())", alias)
	add := func(format string, value any) {
		args = append(args, value)
		clause += " AND " + alias + "." + fmt.Sprintf(format, len(args))
	}
	if scope.MemoryType != "" {
		add("memory_type = $%d", string(scope.MemoryType))
	}
	if scope.AgentID != "" {
		add("agent_id::text = $%d", scope.AgentID)
	}
	if scope.Namespace != "" {
		add("namespace = $%d", scope.Namespace)
	}
	if scope.SessionID != "" {
		add("session_id = $%d", scope.SessionID)
	}
	if len(scope.Metadata) > 0 {
		metadata, err := marshalMap(scope.Metadata)
		if err != nil {
			return "", nil, fmt.Errorf("encoding metadata filter: %w", err)
		}
		add("metadata @> $%d::jsonb", metadata)
	}
	return clause, args, nil
}

package storage

import "github.com/kunalavghade/MemGo/internal/models"

const (
	FieldAgentID    = "memgo_agent_id"
	FieldNamespace  = "memgo_namespace"
	FieldSessionID  = "memgo_session_id"
	FieldMemoryType = "memory_type"
)

type Field struct {
	Name                 string
	Value                string
	MissingInOlderVector bool
}

func (r VectorRecord) ScopeFields() []Field {
	return []Field{
		{Name: FieldAgentID, Value: r.AgentID, MissingInOlderVector: true},
		{Name: FieldNamespace, Value: r.Namespace, MissingInOlderVector: true},
		{Name: FieldSessionID, Value: r.SessionID, MissingInOlderVector: true},
	}
}

func ScopeFilters(scope models.SearchScope) []Field {
	wanted := []Field{
		{Name: FieldMemoryType, Value: string(scope.MemoryType)},
		{Name: FieldAgentID, Value: scope.AgentID, MissingInOlderVector: true},
		{Name: FieldNamespace, Value: scope.Namespace, MissingInOlderVector: true},
		{Name: FieldSessionID, Value: scope.SessionID, MissingInOlderVector: true},
	}
	filters := make([]Field, 0, len(wanted))
	for _, field := range wanted {
		if field.Value != "" {
			filters = append(filters, field)
		}
	}
	return filters
}

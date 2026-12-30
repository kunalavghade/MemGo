package models

import (
	"reflect"
	"time"
)

type SearchScope struct {
	MemoryType MemoryType
	AgentID    string
	Namespace  string
	SessionID  string
	Metadata   map[string]any
}

func (s SearchScope) IsEmpty() bool {
	return s.MemoryType == "" && s.AgentID == "" && s.Namespace == "" && s.SessionID == "" && len(s.Metadata) == 0
}

func (s SearchScope) Matches(m Memory, now time.Time) bool {
	if m.ExpiresAt != nil && !m.ExpiresAt.After(now) {
		return false
	}
	return matchesOptional(string(s.MemoryType), string(m.MemoryType)) &&
		matchesOptional(s.AgentID, m.AgentID) &&
		matchesOptional(s.Namespace, m.Namespace) &&
		matchesOptional(s.SessionID, m.SessionID) &&
		containsObject(m.Metadata, s.Metadata)
}

func matchesOptional(want string, got string) bool {
	return want == "" || want == got
}

func containsObject(have map[string]any, want map[string]any) bool {
	for key, wanted := range want {
		got, ok := have[key]
		if !ok || !containsValue(got, wanted) {
			return false
		}
	}
	return true
}

func containsValue(have any, want any) bool {
	switch wanted := want.(type) {
	case map[string]any:
		got, ok := have.(map[string]any)
		return ok && containsObject(got, wanted)
	case []any:
		got, ok := have.([]any)
		return ok && containsAll(got, wanted)
	default:
		return reflect.DeepEqual(have, want)
	}
}

func containsAll(have []any, want []any) bool {
	for _, wanted := range want {
		if !containsAny(have, wanted) {
			return false
		}
	}
	return true
}

func containsAny(have []any, want any) bool {
	for _, got := range have {
		if containsValue(got, want) {
			return true
		}
	}
	return false
}

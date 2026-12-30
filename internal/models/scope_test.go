package models

import (
	"testing"
	"time"
)

func TestSearchScopeMatches(t *testing.T) {
	now := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Second), now.Add(time.Hour)
	base := Memory{
		MemoryType: MemoryTypeProfile, AgentID: "a", Namespace: "n", SessionID: "s",
		Metadata: map[string]any{"env": "dev", "tags": []any{"x", "y"}, "nested": map[string]any{"k": 1.0, "z": 2.0}},
	}
	withExpiry := func(at time.Time) Memory {
		m := base
		m.ExpiresAt = &at
		return m
	}
	cases := []struct {
		name   string
		scope  SearchScope
		memory Memory
		want   bool
	}{
		{"empty scope", SearchScope{}, base, true},
		{"expired", SearchScope{}, withExpiry(past), false},
		{"not yet expired", SearchScope{}, withExpiry(future), true},
		{"type mismatch", SearchScope{MemoryType: MemoryTypeSkill}, base, false},
		{"agent mismatch", SearchScope{AgentID: "b"}, base, false},
		{"namespace mismatch", SearchScope{Namespace: "b"}, base, false},
		{"session mismatch", SearchScope{SessionID: "b"}, base, false},
		{"all fields", SearchScope{MemoryType: MemoryTypeProfile, AgentID: "a", Namespace: "n", SessionID: "s"}, base, true},
		{"metadata subset", SearchScope{Metadata: map[string]any{"tags": []any{"y"}, "nested": map[string]any{"k": 1.0}}}, base, true},
		{"metadata missing key", SearchScope{Metadata: map[string]any{"other": "x"}}, base, false},
		{"metadata wrong element", SearchScope{Metadata: map[string]any{"tags": []any{"q"}}}, base, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.scope.Matches(tc.memory, now); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

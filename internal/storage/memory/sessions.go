package memory

import (
	"cmp"
	"context"
	"slices"

	"github.com/kunalavghade/MemGo/internal/models"
)

const relationSameSession = "same_session"

func (s *Store) SessionNeighbors(_ context.Context, tenantID string, memoryIDs []string) ([]models.Edge, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ordered := make(map[string][]models.Memory)
	var edges []models.Edge
	for _, id := range memoryIDs {
		seed, ok := s.memories[memoryKey(tenantID, id)]
		if !ok || seed.SessionID == "" {
			continue
		}
		if _, loaded := ordered[seed.SessionID]; !loaded {
			ordered[seed.SessionID] = s.sessionLocked(tenantID, seed.SessionID)
		}
		session := ordered[seed.SessionID]
		at := slices.IndexFunc(session, func(m models.Memory) bool { return m.ID == id })
		for _, near := range []int{at - 1, at + 1} {
			if near >= 0 && near < len(session) {
				edges = append(edges, models.Edge{MemoryID: id, RelatedMemoryID: session[near].ID, RelationType: relationSameSession})
			}
		}
	}
	return edges, nil
}

func (s *Store) PreviousInSession(_ context.Context, memory models.Memory, limit int) ([]models.Memory, error) {
	if memory.SessionID == "" || limit <= 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	session := s.sessionLocked(memory.TenantID, memory.SessionID)
	at := slices.IndexFunc(session, func(m models.Memory) bool { return m.ID == memory.ID })
	if at <= 0 {
		return nil, nil
	}
	return session[max(0, at-limit):at], nil
}

func (s *Store) sessionLocked(tenantID string, sessionID string) []models.Memory {
	var session []models.Memory
	for _, m := range s.memories {
		if m.TenantID == tenantID && m.SessionID == sessionID {
			session = append(session, m)
		}
	}
	slices.SortFunc(session, func(a, b models.Memory) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return session
}

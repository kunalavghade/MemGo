package memory

import (
	"context"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Store) Commit(_ context.Context, commit models.Commit) ([]models.MemoryChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, change := range commit.Changes {
		if err := s.checkVersionLocked(change); err != nil {
			return nil, err
		}
	}

	if err := s.enforceQuotasLocked(commit); err != nil {
		return nil, err
	}

	applied := make([]models.MemoryChange, 0, len(commit.Changes))
	for _, change := range commit.Changes {
		applied = append(applied, s.applyChangeLocked(change))
	}
	for _, task := range commit.Tasks {
		s.enqueueLocked(task)
	}
	if commit.CompletesTaskID != "" {
		s.completeLocked(commit.CompletesTaskID)
	}
	return applied, nil
}

func (s *Store) checkVersionLocked(change models.MemoryChange) error {
	memory := change.Memory
	expected := change.Event.Version - 1
	current := s.memories[memoryKey(memory.TenantID, memory.ID)].Version
	if change.Event.EventType == models.EventMemoryCreated {
		current = max(current, s.latestVersionLocked(memory.TenantID, memory.ID))
	}
	if current != expected {
		return fmt.Errorf("memory %s expected version %d got %d: %w", memory.ID, expected, current, models.ErrConflict)
	}
	return nil
}

func (s *Store) applyChangeLocked(change models.MemoryChange) models.MemoryChange {
	s.nextID++
	change = change.WithEventID(s.nextID)
	s.events = append(s.events, change.Event)

	key := memoryKey(change.Memory.TenantID, change.Memory.ID)
	if change.Event.EventType == models.EventMemoryDeleted {
		delete(s.memories, key)
	} else {
		s.memories[key] = change.Memory
	}
	if task, ok := change.IndexTask(); ok {
		s.enqueueLocked(task)
	}
	return change
}

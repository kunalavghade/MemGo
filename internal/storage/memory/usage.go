package memory

import (
	"context"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Store) SetQuotas(quotas models.Quotas) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quotas = quotas
}

func (s *Store) TenantUsage(_ context.Context, tenantID string) (models.Usage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return models.Usage{TenantID: tenantID, Memories: s.countLocked(tenantID), MemoryLimit: s.quotas.Limit(tenantID)}, nil
}

func (s *Store) QueueDepths(context.Context) ([]models.QueueDepth, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := make(map[models.QueueDepth]int64)
	for _, task := range s.tasks {
		if task.Status != models.TaskStatusCompleted {
			counts[models.QueueDepth{Queue: task.QueueName, Status: task.Status}]++
		}
	}
	depths := make([]models.QueueDepth, 0, len(counts))
	for key, tasks := range counts {
		key.Tasks = tasks
		depths = append(depths, key)
	}
	return depths, nil
}

func (s *Store) enforceQuotasLocked(commit models.Commit) error {
	for tenantID, added := range commit.AddedByTenant() {
		limit := s.quotas.Limit(tenantID)
		if added > 0 && limit > 0 && s.countLocked(tenantID)+added > limit {
			return fmt.Errorf("tenant %s may store %d memories: %w", tenantID, limit, models.ErrQuotaExceeded)
		}
	}
	return nil
}

func (s *Store) countLocked(tenantID string) int {
	count := 0
	for _, memory := range s.memories {
		if memory.TenantID == tenantID {
			count++
		}
	}
	return count
}

package memory

import (
	"context"
	"slices"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Store) Enqueue(_ context.Context, task models.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enqueueLocked(task)
	return nil
}

func (s *Store) ClaimNext(_ context.Context, queueName string, lease time.Duration) (models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for _, id := range s.taskSeq {
		task := s.tasks[id]
		if task.QueueName != queueName || task.Status != models.TaskStatusPending || task.AvailableAt.After(now) {
			continue
		}
		task.Status = models.TaskStatusRunning
		s.tasks[id] = task
		s.leases[id] = now.Add(lease)
		return task, nil
	}
	return models.Task{}, models.ErrQueueEmpty
}

func (s *Store) ExtendLease(_ context.Context, task models.Task, lease time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isHeldLocked(task) {
		return models.ErrTaskLost
	}
	s.leases[task.ID] = time.Now().UTC().Add(lease)
	return nil
}

func (s *Store) ReclaimExpired(_ context.Context, maxRetries int, _ time.Duration) ([]models.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	var reclaimed []models.Task
	for _, id := range slices.Clone(s.taskSeq) {
		task := s.tasks[id]
		if task.Status != models.TaskStatusRunning || s.leases[id].After(now) {
			continue
		}
		if task.RetryCount >= maxRetries {
			s.failLocked(id)
		} else {
			task.RetryCount++
			s.releaseLocked(task, now)
		}
		reclaimed = append(reclaimed, s.tasks[id])
	}
	return reclaimed, nil
}

func (s *Store) Complete(_ context.Context, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completeLocked(taskID)
	return nil
}

func (s *Store) Fail(_ context.Context, task models.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isHeldLocked(task) {
		return models.ErrTaskLost
	}
	s.failLocked(task.ID)
	return nil
}

func (s *Store) Requeue(_ context.Context, task models.Task, retryCount int, availableAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isHeldLocked(task) {
		return models.ErrTaskLost
	}
	held := s.tasks[task.ID]
	held.RetryCount = retryCount
	s.releaseLocked(held, availableAt)
	return nil
}

func (s *Store) isHeldLocked(task models.Task) bool {
	held, ok := s.tasks[task.ID]
	return ok && held.Status == models.TaskStatusRunning && held.RetryCount == task.RetryCount
}

func (s *Store) enqueueLocked(task models.Task) {
	if _, exists := s.tasks[task.ID]; exists {
		return
	}
	s.taskSeq = append(s.taskSeq, task.ID)
	s.tasks[task.ID] = task
}

func (s *Store) releaseLocked(task models.Task, availableAt time.Time) {
	task.Status = models.TaskStatusPending
	task.AvailableAt = availableAt
	s.tasks[task.ID] = task
	delete(s.leases, task.ID)
}

func (s *Store) completeLocked(taskID string) {
	task, ok := s.tasks[taskID]
	if !ok {
		return
	}
	task.Status = models.TaskStatusCompleted
	task.Payload = nil
	s.tasks[taskID] = task
	s.dropFromQueueLocked(taskID)
}

func (s *Store) failLocked(taskID string) {
	task := s.tasks[taskID]
	task.Status = models.TaskStatusFailed
	s.tasks[taskID] = task
	s.dropFromQueueLocked(taskID)
}

func (s *Store) dropFromQueueLocked(taskID string) {
	delete(s.leases, taskID)
	if i := slices.Index(s.taskSeq, taskID); i >= 0 {
		s.taskSeq = slices.Delete(s.taskSeq, i, i+1)
	}
}

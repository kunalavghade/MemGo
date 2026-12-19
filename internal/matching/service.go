package matching

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

type TaskRepository interface {
	Enqueue(ctx context.Context, task models.Task) error
	ClaimNext(ctx context.Context, queueName string) (models.Task, error)
	Complete(ctx context.Context, taskID string) error
	Requeue(ctx context.Context, task models.Task, retryCount int, availableAt time.Time) error
}

type waiter struct {
	ch chan models.Task
}

type Service struct {
	repo    TaskRepository
	mu      sync.Mutex
	waiters map[string][]*waiter
	now     func() time.Time
}

func NewService(repo TaskRepository) *Service {
	return &Service{
		repo:    repo,
		waiters: make(map[string][]*waiter),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) Enqueue(ctx context.Context, task models.Task) (bool, error) {
	if task.ID == "" || task.QueueName == "" {
		return false, fmt.Errorf("task id and queue_name are required: %w", models.ErrInvalidInput)
	}
	if task.Status == "" {
		task.Status = models.TaskStatusPending
	}
	if task.CreatedAt.IsZero() {
		task.CreatedAt = s.now()
	}
	if task.AvailableAt.IsZero() {
		task.AvailableAt = task.CreatedAt
	}

	if task.AvailableAt.After(s.now()) {
		if err := s.repo.Enqueue(ctx, task); err != nil {
			return false, fmt.Errorf("persisting delayed task %s: %w", task.ID, err)
		}
		return false, nil
	}

	if s.trySyncMatch(task) {
		return true, nil
	}

	if err := s.repo.Enqueue(ctx, task); err != nil {
		return false, fmt.Errorf("persisting task %s: %w", task.ID, err)
	}
	return false, nil
}

func (s *Service) Poll(ctx context.Context, queueName string) (models.Task, error) {
	if queueName == "" {
		return models.Task{}, fmt.Errorf("queue_name is required: %w", models.ErrInvalidInput)
	}
	if err := ctx.Err(); err != nil {
		return models.Task{}, err
	}

	task, err := s.repo.ClaimNext(ctx, queueName)
	if err == nil {
		return task, nil
	}
	if !errors.Is(err, models.ErrQueueEmpty) {
		return models.Task{}, fmt.Errorf("claiming task from queue %s: %w", queueName, err)
	}

	w := &waiter{ch: make(chan models.Task)}
	s.addWaiter(queueName, w)

	select {
	case task := <-w.ch:
		return task, nil
	case <-ctx.Done():
		s.removeWaiter(queueName, w)
		return models.Task{}, ctx.Err()
	}
}

func (s *Service) Complete(ctx context.Context, taskID string) error {
	if taskID == "" {
		return fmt.Errorf("task id is required: %w", models.ErrInvalidInput)
	}
	return s.repo.Complete(ctx, taskID)
}

func (s *Service) Requeue(ctx context.Context, task models.Task, retryCount int, availableAt time.Time) error {
	if task.ID == "" || task.QueueName == "" {
		return fmt.Errorf("task id and queue_name are required: %w", models.ErrInvalidInput)
	}
	task.Status = models.TaskStatusPending
	task.RetryCount = retryCount
	task.AvailableAt = availableAt
	if task.CreatedAt.IsZero() {
		task.CreatedAt = s.now()
	}
	return s.repo.Requeue(ctx, task, retryCount, availableAt)
}

func (s *Service) trySyncMatch(task models.Task) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	queue := s.waiters[task.QueueName]
	for len(queue) > 0 {
		w := queue[0]
		queue = queue[1:]
		task.Status = models.TaskStatusRunning
		select {
		case w.ch <- task:
			s.setWaitersLocked(task.QueueName, queue)
			return true
		default:
		}
	}
	s.setWaitersLocked(task.QueueName, queue)
	return false
}

func (s *Service) WaiterCount(queueName string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.waiters[queueName])
}

func (s *Service) addWaiter(queueName string, w *waiter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiters[queueName] = append(s.waiters[queueName], w)
}

func (s *Service) removeWaiter(queueName string, target *waiter) {
	s.mu.Lock()
	defer s.mu.Unlock()

	queue := s.waiters[queueName]
	for i, w := range queue {
		if w == target {
			queue = append(queue[:i], queue[i+1:]...)
			s.setWaitersLocked(queueName, queue)
			return
		}
	}
}

func (s *Service) setWaitersLocked(queueName string, queue []*waiter) {
	if len(queue) == 0 {
		delete(s.waiters, queueName)
		return
	}
	s.waiters[queueName] = queue
}

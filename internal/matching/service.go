package matching

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

type TaskRepository interface {
	Enqueue(ctx context.Context, task models.Task) error
	ClaimNext(ctx context.Context, queueName string, lease time.Duration) (models.Task, error)
	// ExtendLease, Fail and Requeue return models.ErrTaskLost when the task is no longer held at that attempt.
	ExtendLease(ctx context.Context, task models.Task, lease time.Duration) error
	Fail(ctx context.Context, task models.Task) error
	ReclaimExpired(ctx context.Context, maxRetries int, lease time.Duration) ([]models.Task, error)
	Complete(ctx context.Context, taskID string) error
	Requeue(ctx context.Context, task models.Task, retryCount int, availableAt time.Time) error
}

const DefaultTaskLease = time.Minute

type waiter struct {
	wake chan struct{}
}

type Option func(*Service)

// WithTaskLease sets how long a claimed task may go without renewal before it is given to another worker.
func WithTaskLease(lease time.Duration) Option {
	return func(s *Service) {
		if lease > 0 {
			s.lease = lease
		}
	}
}

type Service struct {
	repo    TaskRepository
	lease   time.Duration
	mu      sync.Mutex
	waiters map[string][]*waiter
	now     func() time.Time
}

func NewService(repo TaskRepository, opts ...Option) *Service {
	s := &Service{
		repo:    repo,
		lease:   DefaultTaskLease,
		waiters: make(map[string][]*waiter),
		now:     func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Service) TaskLease() time.Duration {
	return s.lease
}

// Enqueue persists the task before waking a worker and reports whether one was waiting.
func (s *Service) Enqueue(ctx context.Context, task models.Task) (bool, error) {
	if task.ID == "" || task.QueueName == "" {
		return false, fmt.Errorf("task id and queue_name are required: %w", models.ErrInvalidInput)
	}
	now := s.now()
	task = task.WithDefaults(now)
	if err := s.repo.Enqueue(ctx, task); err != nil {
		return false, fmt.Errorf("persisting task %s: %w", task.ID, err)
	}
	if task.AvailableAt.After(now) {
		return false, nil
	}
	return s.Notify(task.QueueName), nil
}

// Notify wakes one worker waiting on the queue and reports whether there was one.
func (s *Service) Notify(queueName string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	queue := s.waiters[queueName]
	if len(queue) == 0 {
		return false
	}
	queue[0].wake <- struct{}{}
	s.setWaitersLocked(queueName, queue[1:])
	return true
}

func (s *Service) Poll(ctx context.Context, queueName string) (models.Task, error) {
	if queueName == "" {
		return models.Task{}, fmt.Errorf("queue_name is required: %w", models.ErrInvalidInput)
	}
	for {
		if err := ctx.Err(); err != nil {
			return models.Task{}, err
		}
		// Registering before claiming means a task saved in between still wakes this worker.
		w := s.addWaiter(queueName)
		task, err := s.repo.ClaimNext(ctx, queueName, s.lease)
		if err == nil {
			s.releaseWaiter(queueName, w)
			return task, nil
		}
		if !errors.Is(err, models.ErrQueueEmpty) {
			s.releaseWaiter(queueName, w)
			return models.Task{}, fmt.Errorf("claiming task from queue %s: %w", queueName, err)
		}

		select {
		case <-w.wake:
		case <-ctx.Done():
			s.releaseWaiter(queueName, w)
			return models.Task{}, ctx.Err()
		}
	}
}

func (s *Service) ExtendLease(ctx context.Context, task models.Task) error {
	return s.repo.ExtendLease(ctx, task, s.lease)
}

func (s *Service) Fail(ctx context.Context, task models.Task) error {
	return s.repo.Fail(ctx, task)
}

// ReclaimExpired returns tasks abandoned by dead workers to their queues, or fails them once out of retries.
func (s *Service) ReclaimExpired(ctx context.Context, maxRetries int) ([]models.Task, error) {
	reclaimed, err := s.repo.ReclaimExpired(ctx, maxRetries, s.lease)
	if err != nil {
		return nil, err
	}
	for _, task := range reclaimed {
		if task.Status == models.TaskStatusPending {
			s.Notify(task.QueueName)
		}
	}
	return reclaimed, nil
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
	return s.repo.Requeue(ctx, task, retryCount, availableAt)
}

func (s *Service) WaiterCount(queueName string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.waiters[queueName])
}

func (s *Service) addWaiter(queueName string) *waiter {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := &waiter{wake: make(chan struct{}, 1)}
	s.waiters[queueName] = append(s.waiters[queueName], w)
	return w
}

// releaseWaiter unregisters w, passing on a wake-up it received but did not use.
func (s *Service) releaseWaiter(queueName string, w *waiter) {
	if !s.removeWaiter(queueName, w) {
		s.Notify(queueName)
	}
}

func (s *Service) removeWaiter(queueName string, target *waiter) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	queue := s.waiters[queueName]
	i := slices.Index(queue, target)
	if i < 0 {
		return false
	}
	s.setWaitersLocked(queueName, slices.Delete(queue, i, i+1))
	return true
}

func (s *Service) setWaitersLocked(queueName string, queue []*waiter) {
	if len(queue) == 0 {
		delete(s.waiters, queueName)
		return
	}
	s.waiters[queueName] = queue
}

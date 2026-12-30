package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Store) Enqueue(ctx context.Context, task models.Task) error {
	return insertTask(ctx, s.pool, task)
}

func insertTask(ctx context.Context, q querier, task models.Task) error {
	payloadJSON, err := marshalMap(task.Payload)
	if err != nil {
		return fmt.Errorf("encoding task %s payload: %w", task.ID, err)
	}
	_, err = q.Exec(ctx, `
		INSERT INTO task_queues (task_id, queue_name, status, payload, retry_count, available_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (task_id) DO NOTHING
	`, task.ID, task.QueueName, string(task.Status), payloadJSON, task.RetryCount, task.AvailableAt, task.CreatedAt)
	if err != nil {
		return fmt.Errorf("enqueueing task %s: %w", task.ID, err)
	}
	return nil
}

func (s *Store) ClaimNext(ctx context.Context, queueName string, lease time.Duration) (models.Task, error) {
	var (
		task        models.Task
		status      string
		payloadJSON []byte
	)
	err := s.pool.QueryRow(ctx, `
		WITH next_task AS (
			SELECT task_id
			FROM task_queues
			WHERE queue_name = $1
			  AND status = $2
			  AND available_at <= NOW()
			ORDER BY available_at ASC, created_at ASC
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		UPDATE task_queues AS t
		SET status = $3, lease_expires_at = NOW() + make_interval(secs => $4)
		FROM next_task
		WHERE t.task_id = next_task.task_id
		RETURNING t.task_id::text, t.queue_name, t.status, t.payload, t.retry_count, t.available_at, t.created_at
	`, queueName, string(models.TaskStatusPending), string(models.TaskStatusRunning), lease.Seconds()).Scan(
		&task.ID, &task.QueueName, &status, &payloadJSON, &task.RetryCount, &task.AvailableAt, &task.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.Task{}, models.ErrQueueEmpty
	}
	if err != nil {
		return models.Task{}, fmt.Errorf("claiming task from queue %s: %w", queueName, err)
	}
	task.Status = models.TaskStatus(status)
	if len(payloadJSON) > 0 {
		if err := json.Unmarshal(payloadJSON, &task.Payload); err != nil {
			return models.Task{}, fmt.Errorf("decoding task %s payload: %w", task.ID, err)
		}
	}
	return task, nil
}

func (s *Store) ExtendLease(ctx context.Context, task models.Task, lease time.Duration) error {
	return s.updateHeldTask(ctx, "extending lease of", task, `
		UPDATE task_queues
		SET lease_expires_at = NOW() + make_interval(secs => $3)
		WHERE task_id = $1 AND retry_count = $2 AND status = 'RUNNING'
	`, lease.Seconds())
}

func (s *Store) ReclaimExpired(ctx context.Context, maxRetries int, lease time.Duration) ([]models.Task, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE task_queues
		SET status = CASE WHEN retry_count >= $1 THEN 'FAILED' ELSE 'PENDING' END,
		    retry_count = CASE WHEN retry_count >= $1 THEN retry_count ELSE retry_count + 1 END,
		    available_at = NOW(),
		    lease_expires_at = NULL
		WHERE status = 'RUNNING'
		  AND COALESCE(lease_expires_at, available_at + make_interval(secs => $2)) <= NOW()
		RETURNING task_id::text, queue_name, status, retry_count
	`, maxRetries, lease.Seconds())
	if err != nil {
		return nil, fmt.Errorf("reclaiming expired tasks: %w", err)
	}
	defer rows.Close()

	reclaimed := make([]models.Task, 0)
	for rows.Next() {
		var task models.Task
		if err := rows.Scan(&task.ID, &task.QueueName, &task.Status, &task.RetryCount); err != nil {
			return nil, fmt.Errorf("scanning reclaimed task: %w", err)
		}
		reclaimed = append(reclaimed, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating reclaimed tasks: %w", err)
	}
	return reclaimed, nil
}

func (s *Store) Complete(ctx context.Context, taskID string) error {
	return completeTask(ctx, s.pool, taskID)
}

func completeTask(ctx context.Context, q querier, taskID string) error {
	_, err := q.Exec(ctx, `
		UPDATE task_queues
		SET status = 'COMPLETED', payload = '{}'::jsonb, lease_expires_at = NULL
		WHERE task_id = $1
	`, taskID)
	if err != nil {
		return fmt.Errorf("completing task %s: %w", taskID, err)
	}
	return nil
}

func (s *Store) PurgeCompleted(ctx context.Context, olderThan time.Duration, limit int) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM task_queues
		WHERE task_id IN (
			SELECT task_id
			FROM task_queues
			WHERE status = 'COMPLETED' AND created_at < NOW() - make_interval(secs => $1)
			ORDER BY created_at
			LIMIT $2
		)
	`, olderThan.Seconds(), limit)
	if err != nil {
		return 0, fmt.Errorf("purging completed tasks: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (s *Store) RequeueFailed(ctx context.Context, tenantID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE task_queues
		SET status = 'PENDING', retry_count = 0, available_at = NOW(), lease_expires_at = NULL
		WHERE status = 'FAILED' AND payload->>'tenant_id' = $1
	`, tenantID)
	if err != nil {
		return 0, fmt.Errorf("requeueing failed tasks for tenant %s: %w", tenantID, err)
	}
	return tag.RowsAffected(), nil
}

func (s *Store) Fail(ctx context.Context, task models.Task) error {
	return s.updateHeldTask(ctx, "failing", task, `
		UPDATE task_queues
		SET status = 'FAILED', lease_expires_at = NULL
		WHERE task_id = $1 AND retry_count = $2 AND status = 'RUNNING'
	`)
}

func (s *Store) Requeue(ctx context.Context, task models.Task, retryCount int, availableAt time.Time) error {
	return s.updateHeldTask(ctx, "requeueing", task, `
		UPDATE task_queues
		SET status = 'PENDING', retry_count = $3, available_at = $4, lease_expires_at = NULL
		WHERE task_id = $1 AND retry_count = $2 AND status = 'RUNNING'
	`, retryCount, availableAt)
}

func (s *Store) updateHeldTask(ctx context.Context, action string, task models.Task, query string, args ...any) error {
	tag, err := s.pool.Exec(ctx, query, append([]any{task.ID, task.RetryCount}, args...)...)
	if err != nil {
		return fmt.Errorf("%s task %s: %w", action, task.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%s task %s: %w", action, task.ID, models.ErrTaskLost)
	}
	return nil
}

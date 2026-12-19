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
	payloadJSON, err := marshalMap(task.Payload)
	if err != nil {
		return fmt.Errorf("encoding task %s payload: %w", task.ID, err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO task_queues (task_id, queue_name, status, payload, retry_count, available_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (task_id) DO NOTHING
	`, task.ID, task.QueueName, string(task.Status), payloadJSON, task.RetryCount, task.AvailableAt, task.CreatedAt)
	if err != nil {
		return fmt.Errorf("enqueueing task %s: %w", task.ID, err)
	}
	return nil
}

func (s *Store) ClaimNext(ctx context.Context, queueName string) (models.Task, error) {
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
		SET status = $3
		FROM next_task
		WHERE t.task_id = next_task.task_id
		RETURNING t.task_id::text, t.queue_name, t.status, t.payload, t.retry_count, t.available_at, t.created_at
	`, queueName, string(models.TaskStatusPending), string(models.TaskStatusRunning)).Scan(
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

func (s *Store) Complete(ctx context.Context, taskID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE task_queues
		SET status = $2
		WHERE task_id = $1
	`, taskID, string(models.TaskStatusCompleted))
	if err != nil {
		return fmt.Errorf("completing task %s: %w", taskID, err)
	}
	return nil
}

func (s *Store) Requeue(ctx context.Context, task models.Task, retryCount int, availableAt time.Time) error {
	payloadJSON, err := marshalMap(task.Payload)
	if err != nil {
		return fmt.Errorf("encoding task %s payload: %w", task.ID, err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO task_queues (task_id, queue_name, status, payload, retry_count, available_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (task_id) DO UPDATE
		SET status = EXCLUDED.status,
		    retry_count = EXCLUDED.retry_count,
		    available_at = EXCLUDED.available_at
	`, task.ID, task.QueueName, string(models.TaskStatusPending), payloadJSON, retryCount, availableAt, task.CreatedAt)
	if err != nil {
		return fmt.Errorf("requeueing task %s: %w", task.ID, err)
	}
	return nil
}

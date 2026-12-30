package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

func (s *Store) GetCheckpoint(ctx context.Context, profileName string, tenantID string) (int64, error) {
	var lastEventID int64
	err := s.pool.QueryRow(ctx, `
		SELECT LEAST(last_event_id, COALESCE((
			SELECT MIN((payload->>'event_id')::bigint) - 1
			FROM task_queues
			WHERE queue_name = 'indexing_queue'
			  AND status IN ('PENDING', 'RUNNING')
			  AND payload->>'tenant_id' = $2::uuid::text
		), last_event_id))
		FROM projection_checkpoints
		WHERE profile_name = $1 AND tenant_id = $2::uuid
	`, profileName, tenantID).Scan(&lastEventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("getting checkpoint for profile %s tenant %s: %w", profileName, tenantID, err)
	}
	return lastEventID, nil
}

func (s *Store) AdvanceCheckpoint(ctx context.Context, profileName string, tenantID string, eventID int64, status string) error {
	if status == "" {
		status = "active"
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO projection_checkpoints (profile_name, tenant_id, last_event_id, status, updated_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (profile_name, tenant_id) DO UPDATE
		SET last_event_id = GREATEST(projection_checkpoints.last_event_id, EXCLUDED.last_event_id),
		    status = EXCLUDED.status,
		    updated_at = NOW()
	`, profileName, tenantID, eventID, status)
	if err != nil {
		return fmt.Errorf("advancing checkpoint for profile %s tenant %s: %w", profileName, tenantID, err)
	}
	return nil
}

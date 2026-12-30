package postgres

import (
	"context"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Store) QueueDepths(ctx context.Context) ([]models.QueueDepth, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT queue_name, status, COUNT(*)
		FROM task_queues
		WHERE status IN ('PENDING', 'RUNNING', 'FAILED')
		GROUP BY queue_name, status
	`)
	if err != nil {
		return nil, fmt.Errorf("counting queued tasks: %w", err)
	}
	defer rows.Close()
	depths := make([]models.QueueDepth, 0)
	for rows.Next() {
		var depth models.QueueDepth
		if err := rows.Scan(&depth.Queue, &depth.Status, &depth.Tasks); err != nil {
			return nil, fmt.Errorf("scanning queue depth: %w", err)
		}
		depths = append(depths, depth)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating queue depths: %w", err)
	}
	return depths, nil
}

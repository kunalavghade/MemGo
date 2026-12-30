package postgres

import (
	"context"
	"fmt"
	"slices"

	"github.com/kunalavghade/MemGo/internal/models"
)

const relationSameSession = "same_session"

func (s *Store) SessionNeighbors(ctx context.Context, tenantID string, memoryIDs []string) ([]models.Edge, error) {
	if len(memoryIDs) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT seed.id::text, near.id::text
		FROM memories AS seed
		CROSS JOIN LATERAL (
			(SELECT p.id
			 FROM memories AS p
			 WHERE p.tenant_id = $1 AND p.session_id = seed.session_id AND (p.created_at, p.id) < (seed.created_at, seed.id)
			 ORDER BY p.created_at DESC, p.id DESC
			 LIMIT 1)
			UNION ALL
			(SELECT n.id
			 FROM memories AS n
			 WHERE n.tenant_id = $1 AND n.session_id = seed.session_id AND (n.created_at, n.id) > (seed.created_at, seed.id)
			 ORDER BY n.created_at, n.id
			 LIMIT 1)
		) AS near
		WHERE seed.tenant_id = $1 AND seed.id = ANY($2::uuid[]) AND seed.session_id IS NOT NULL
	`, tenantID, memoryIDs)
	if err != nil {
		return nil, fmt.Errorf("querying session neighbors: %w", err)
	}
	defer rows.Close()

	edges := make([]models.Edge, 0, len(memoryIDs)*2)
	for rows.Next() {
		edge := models.Edge{RelationType: relationSameSession}
		if err := rows.Scan(&edge.MemoryID, &edge.RelatedMemoryID); err != nil {
			return nil, fmt.Errorf("scanning session neighbor: %w", err)
		}
		edges = append(edges, edge)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating session neighbors: %w", err)
	}
	return edges, nil
}

func (s *Store) PreviousInSession(ctx context.Context, memory models.Memory, limit int) ([]models.Memory, error) {
	if memory.SessionID == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+memoryColumns+`
		FROM memories
		WHERE tenant_id = $1 AND session_id = $2 AND (created_at, id) < ($3, $4::uuid)
		ORDER BY created_at DESC, id DESC
		LIMIT $5
	`, memory.TenantID, memory.SessionID, memory.CreatedAt, memory.ID, limit)
	if err != nil {
		return nil, fmt.Errorf("querying earlier memories in session: %w", err)
	}
	defer rows.Close()

	previous := make([]models.Memory, 0, limit)
	for rows.Next() {
		earlier, err := scanMemory(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning earlier memory: %w", err)
		}
		previous = append(previous, earlier)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating earlier memories: %w", err)
	}
	slices.Reverse(previous)
	return previous, nil
}

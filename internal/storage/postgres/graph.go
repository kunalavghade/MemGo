package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

type GraphStore struct {
	pool *pgxpool.Pool
}

func (g *GraphStore) Name() string {
	return "postgres_links"
}

func (g *GraphStore) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		SupportsHybrid:       false,
		SupportsNativeFilter: true,
		SupportsBatchUpsert:  true,
		SupportsQuantization: false,
		MaxBatchSize:         1000,
		IsolationModes:       []storage.IsolationMode{storage.IsolationSharedFilter},
	}
}

func (g *GraphStore) UpsertEdges(ctx context.Context, tenantID string, edges []models.Edge) error {
	if len(edges) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, e := range edges {
		batch.Queue(`
			INSERT INTO memory_links (tenant_id, memory_id, related_memory_id, relation_type)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (tenant_id, memory_id, related_memory_id, relation_type) DO NOTHING
		`, tenantID, e.MemoryID, e.RelatedMemoryID, e.RelationType)
	}
	results := g.pool.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()

	for i := range edges {
		if _, err := results.Exec(); err != nil {
			return fmt.Errorf("upserting edge for memory %s: %w", edges[i].MemoryID, err)
		}
	}
	return nil
}

func (g *GraphStore) DeleteMemory(ctx context.Context, tenantID string, memoryID string) error {
	_, err := g.pool.Exec(ctx, `
		DELETE FROM memory_links
		WHERE tenant_id = $1 AND (memory_id = $2 OR related_memory_id = $2)
	`, tenantID, memoryID)
	if err != nil {
		return fmt.Errorf("deleting edges for memory %s: %w", memoryID, err)
	}
	return nil
}

func (g *GraphStore) Traverse(ctx context.Context, tenantID string, startIDs []string, maxDepth int, limit int) ([]models.ScoredHit, error) {
	if len(startIDs) == 0 {
		return []models.ScoredHit{}, nil
	}
	if maxDepth <= 0 {
		maxDepth = 2
	}
	if maxDepth > 5 {
		maxDepth = 5
	}
	if limit <= 0 {
		limit = 20
	}

	rows, err := g.pool.Query(ctx, `
		WITH RECURSIVE walk AS (
			SELECT seed AS related_memory_id, 0 AS depth
			FROM unnest($2::uuid[]) AS seed
			UNION
			SELECT near.id, w.depth + 1
			FROM walk AS w
			CROSS JOIN LATERAL (
				SELECT related_memory_id AS id FROM memory_links WHERE tenant_id = $1 AND memory_id = w.related_memory_id
				UNION ALL
				SELECT memory_id AS id FROM memory_links WHERE tenant_id = $1 AND related_memory_id = w.related_memory_id
			) AS near
			WHERE w.depth < $3
		)
		SELECT related_memory_id::text, 1.0 / MIN(depth)::float8 AS score
		FROM walk
		WHERE NOT (related_memory_id = ANY($2::uuid[]))
		GROUP BY related_memory_id
		ORDER BY score DESC, related_memory_id
		LIMIT $4
	`, tenantID, startIDs, maxDepth, limit)
	if err != nil {
		return nil, fmt.Errorf("traversing memory links: %w", err)
	}
	defer rows.Close()

	hits := make([]models.ScoredHit, 0, limit)
	for rows.Next() {
		var hit models.ScoredHit
		if err := rows.Scan(&hit.MemoryID, &hit.Score); err != nil {
			return nil, fmt.Errorf("scanning graph hit: %w", err)
		}
		hit.Source = "graph:" + g.Name()
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating graph hits: %w", err)
	}
	return hits, nil
}

func (g *GraphStore) Close() error {
	return nil
}

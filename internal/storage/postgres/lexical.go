package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

type LexicalStore struct {
	pool *pgxpool.Pool
}

func (l *LexicalStore) Name() string {
	return "postgres_tsvector"
}

func (l *LexicalStore) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		SupportsHybrid:       false,
		SupportsNativeFilter: true,
		SupportsBatchUpsert:  true,
		SupportsQuantization: false,
		MaxBatchSize:         1000,
		IsolationModes:       []storage.IsolationMode{storage.IsolationSharedFilter},
	}
}

func (l *LexicalStore) UpsertBatch(_ context.Context, _ string, _ []models.LexicalDoc) error {
	return nil
}

func (l *LexicalStore) DeleteBatch(_ context.Context, _ string, _ []string) error {
	return nil
}

func (l *LexicalStore) Search(ctx context.Context, tenantID string, text string, filter map[string]any, limit int) ([]models.ScoredHit, error) {
	if text == "" {
		return []models.ScoredHit{}, nil
	}
	if limit <= 0 {
		limit = 10
	}
	filterJSON, err := marshalMap(filter)
	if err != nil {
		return nil, fmt.Errorf("encoding lexical filter: %w", err)
	}

	hits, err := l.queryHits(ctx, `
		SELECT id::text, ts_rank_cd(to_tsvector('english', content), websearch_to_tsquery('english', $2)) AS score
		FROM memories
		WHERE tenant_id = $1
		  AND to_tsvector('english', content) @@ websearch_to_tsquery('english', $2)
		  AND ($3::jsonb = '{}'::jsonb OR metadata @> $3::jsonb)
		ORDER BY score DESC
		LIMIT $4
	`, tenantID, text, filterJSON, limit, 1.0)
	if err != nil {
		return nil, fmt.Errorf("searching postgres tsvector: %w", err)
	}
	if len(hits) >= limit {
		return hits, nil
	}

	seen := make(map[string]struct{}, len(hits))
	for _, hit := range hits {
		seen[hit.MemoryID] = struct{}{}
	}
	orHits, err := l.queryHits(ctx, `
		WITH q AS (
			SELECT NULLIF(replace(plainto_tsquery('english', $2)::text, ' & ', ' | '), '')::tsquery AS tsq
		)
		SELECT m.id::text, ts_rank_cd(to_tsvector('english', m.content), q.tsq) AS score
		FROM memories m, q
		WHERE m.tenant_id = $1
		  AND q.tsq IS NOT NULL
		  AND to_tsvector('english', m.content) @@ q.tsq
		  AND ($3::jsonb = '{}'::jsonb OR m.metadata @> $3::jsonb)
		ORDER BY score DESC
		LIMIT $4
	`, tenantID, text, filterJSON, limit, 0.5)
	if err != nil {
		return nil, fmt.Errorf("searching postgres tsvector fallback: %w", err)
	}
	for _, hit := range orHits {
		if _, exists := seen[hit.MemoryID]; exists {
			continue
		}
		hits = append(hits, hit)
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}

func (l *LexicalStore) queryHits(ctx context.Context, sql string, tenantID string, text string, filterJSON []byte, limit int, weight float64) ([]models.ScoredHit, error) {
	rows, err := l.pool.Query(ctx, sql, tenantID, text, filterJSON, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hits := make([]models.ScoredHit, 0, limit)
	for rows.Next() {
		var hit models.ScoredHit
		if err := rows.Scan(&hit.MemoryID, &hit.Score); err != nil {
			return nil, fmt.Errorf("scanning lexical hit: %w", err)
		}
		hit.Score *= weight
		hit.Source = "lexical:" + l.Name()
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating lexical hits: %w", err)
	}
	return hits, nil
}

func (l *LexicalStore) Close() error {
	return nil
}

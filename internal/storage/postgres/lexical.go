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

	rows, err := l.pool.Query(ctx, `
		SELECT id::text, ts_rank_cd(to_tsvector('english', content), websearch_to_tsquery('english', $2)) AS score
		FROM memories
		WHERE tenant_id = $1
		  AND to_tsvector('english', content) @@ websearch_to_tsquery('english', $2)
		  AND ($3::jsonb = '{}'::jsonb OR metadata @> $3::jsonb)
		ORDER BY score DESC
		LIMIT $4
	`, tenantID, text, filterJSON, limit)
	if err != nil {
		return nil, fmt.Errorf("searching postgres tsvector: %w", err)
	}
	defer rows.Close()

	hits := make([]models.ScoredHit, 0, limit)
	for rows.Next() {
		var hit models.ScoredHit
		if err := rows.Scan(&hit.MemoryID, &hit.Score); err != nil {
			return nil, fmt.Errorf("scanning lexical hit: %w", err)
		}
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

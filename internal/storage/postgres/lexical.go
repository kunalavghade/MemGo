package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const (
	bm25Saturation   = 1.2
	bm25LengthWeight = 0.3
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

func (l *LexicalStore) Search(ctx context.Context, tenantID string, query storage.LexicalQuery) ([]models.ScoredHit, error) {
	if query.Text == "" {
		return []models.ScoredHit{}, nil
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 10
	}
	scopeSQL, args, err := scopeFilter("m", query.Scope, []any{tenantID, query.Text, limit, bm25Saturation, bm25LengthWeight})
	if err != nil {
		return nil, err
	}

	rows, err := l.pool.Query(ctx, `
		WITH terms AS (
			SELECT ord, quote_literal(lexeme)::tsquery AS term
			FROM unnest(to_tsvector('english', $2)) WITH ORDINALITY AS t(lexeme, positions, weights, ord)
		),
		matches AS MATERIALIZED (
			SELECT m.id, t.ord, length(m.content_tsv)::float8 AS len
			FROM terms AS t
			JOIN memories AS m ON m.tenant_id = $1 AND m.content_tsv @@ t.term`+scopeSQL+`
		),
		corpus AS MATERIALIZED (
			SELECT COUNT(*)::float8 AS total FROM memories WHERE tenant_id = $1
		),
		term_weights AS MATERIALIZED (
			SELECT ord, ln(1 + (GREATEST(corpus.total - COUNT(*), 0) + 0.5) / (COUNT(*) + 0.5)) AS idf
			FROM matches, corpus
			GROUP BY ord, corpus.total
		),
		lengths AS MATERIALIZED (
			SELECT AVG(len) AS average FROM matches
		)
		SELECT matches.id::text,
		       SUM(idf * ($4::float8 + 1) / (1 + $4::float8 * (1 - $5::float8 + $5::float8 * len / average))) AS score
		FROM matches
		JOIN term_weights USING (ord)
		CROSS JOIN lengths
		GROUP BY matches.id
		ORDER BY score DESC, matches.id
		LIMIT $3
	`, args...)
	if err != nil {
		return nil, fmt.Errorf("searching postgres tsvector: %w", err)
	}
	defer rows.Close()

	source := "lexical:" + l.Name()
	hits := make([]models.ScoredHit, 0, limit)
	for rows.Next() {
		hit := models.ScoredHit{Source: source}
		if err := rows.Scan(&hit.MemoryID, &hit.Score); err != nil {
			return nil, fmt.Errorf("scanning lexical hit: %w", err)
		}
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

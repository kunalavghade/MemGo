package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

var validModelID = regexp.MustCompile(`^[a-zA-Z0-9._:/-]+$`)

type VectorStore struct {
	pool *pgxpool.Pool
}

func (v *VectorStore) Name() string {
	return "pgvector"
}

func (v *VectorStore) Capabilities() storage.Capabilities {
	return storage.Capabilities{
		SupportsHybrid:       false,
		SupportsNativeFilter: true,
		SupportsBatchUpsert:  true,
		SupportsQuantization: false,
		MaxBatchSize:         512,
		IsolationModes:       []storage.IsolationMode{storage.IsolationSharedFilter},
		DistanceMetrics:      []storage.DistanceMetric{storage.MetricCosine, storage.MetricDot, storage.MetricL2},
	}
}

func (v *VectorStore) EnsureIndex(ctx context.Context, spec storage.IndexSpec) error {
	query, err := buildHNSWIndexSQL(spec)
	if err != nil {
		return err
	}
	if _, err := v.pool.Exec(ctx, query); err != nil {
		return fmt.Errorf("creating pgvector index for model %s: %w", spec.ModelID, err)
	}
	return nil
}

func (v *VectorStore) UpsertBatch(ctx context.Context, spec storage.IndexSpec, records []storage.VectorRecord) error {
	if len(records) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, rec := range records {
		batch.Queue(`
			INSERT INTO memory_embeddings (memory_id, model_id, dimensions, metric, embedding, version, updated_at)
			VALUES ($1, $2, $3, $4, $5::vector, $6, NOW())
			ON CONFLICT (memory_id, model_id) DO UPDATE
			SET dimensions = EXCLUDED.dimensions,
			    metric = EXCLUDED.metric,
			    embedding = EXCLUDED.embedding,
			    version = EXCLUDED.version,
			    updated_at = NOW()
			WHERE memory_embeddings.version <= EXCLUDED.version
		`, rec.MemoryID, spec.ModelID, len(rec.Embedding), string(spec.Metric), formatVector(rec.Embedding), rec.Version)
	}
	results := v.pool.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()

	for i := range records {
		if _, err := results.Exec(); err != nil {
			return fmt.Errorf("upserting embedding for memory %s: %w", records[i].MemoryID, err)
		}
	}
	return nil
}

func (v *VectorStore) DeleteBatch(ctx context.Context, spec storage.IndexSpec, memoryIDs []string) error {
	if len(memoryIDs) == 0 {
		return nil
	}
	_, err := v.pool.Exec(ctx, `
		DELETE FROM memory_embeddings
		WHERE model_id = $1 AND memory_id = ANY($2::uuid[])
	`, spec.ModelID, memoryIDs)
	if err != nil {
		return fmt.Errorf("deleting embeddings batch: %w", err)
	}
	return nil
}

func (v *VectorStore) Search(ctx context.Context, spec storage.IndexSpec, query storage.VectorQuery) ([]models.ScoredHit, error) {
	if len(query.Embedding) == 0 {
		return []models.ScoredHit{}, nil
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 10
	}
	filterJSON, err := marshalMap(query.Filter)
	if err != nil {
		return nil, fmt.Errorf("encoding vector filter: %w", err)
	}
	dim := spec.Dimensions
	if dim <= 0 {
		dim = len(query.Embedding)
	}
	op, scoreExpr := distanceOperator(spec.Metric, dim)

	sqlQuery := fmt.Sprintf(`
		SELECT e.memory_id::text, %s AS score
		FROM memory_embeddings e
		JOIN memories m ON m.id = e.memory_id
		WHERE m.tenant_id = $1
		  AND e.model_id = $2
		  AND e.dimensions = $3
		  AND ($4::jsonb = '{}'::jsonb OR m.metadata @> $4::jsonb)
		ORDER BY (e.embedding::vector(%d)) %s ($5::vector(%d))
		LIMIT $6
	`, scoreExpr, dim, op, dim)

	rows, err := v.pool.Query(ctx, sqlQuery, spec.TenantID, spec.ModelID, dim, filterJSON, formatVector(query.Embedding), limit)
	if err != nil {
		return nil, fmt.Errorf("searching pgvector: %w", err)
	}
	defer rows.Close()

	hits := make([]models.ScoredHit, 0, limit)
	for rows.Next() {
		var hit models.ScoredHit
		if err := rows.Scan(&hit.MemoryID, &hit.Score); err != nil {
			return nil, fmt.Errorf("scanning pgvector hit: %w", err)
		}
		hit.Source = "vector:" + v.Name()
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating pgvector hits: %w", err)
	}
	return hits, nil
}

func (v *VectorStore) Close() error {
	return nil
}

func buildHNSWIndexSQL(spec storage.IndexSpec) (string, error) {
	if !validModelID.MatchString(spec.ModelID) {
		return "", fmt.Errorf("invalid model_id %q: %w", spec.ModelID, models.ErrInvalidInput)
	}
	if spec.Dimensions <= 0 || spec.Dimensions > 16000 {
		return "", fmt.Errorf("invalid dimensions %d: %w", spec.Dimensions, models.ErrInvalidInput)
	}
	opClass, ok := metricOpClass(spec.Metric)
	if !ok {
		return "", fmt.Errorf("unsupported metric %q: %w", spec.Metric, models.ErrInvalidInput)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%s", spec.ModelID, spec.Dimensions, spec.Metric)))
	idxName := "idx_mem_emb_hnsw_" + hex.EncodeToString(sum[:6])
	return fmt.Sprintf(
		"CREATE INDEX IF NOT EXISTS %s ON memory_embeddings USING hnsw ((embedding::vector(%d)) %s) WHERE model_id = '%s' AND dimensions = %d",
		idxName, spec.Dimensions, opClass, spec.ModelID, spec.Dimensions,
	), nil
}

func metricOpClass(metric storage.DistanceMetric) (string, bool) {
	switch metric {
	case storage.MetricCosine, "":
		return "vector_cosine_ops", true
	case storage.MetricDot:
		return "vector_ip_ops", true
	case storage.MetricL2:
		return "vector_l2_ops", true
	default:
		return "", false
	}
}

func distanceOperator(metric storage.DistanceMetric, dim int) (string, string) {
	switch metric {
	case storage.MetricDot:
		return "<#>", fmt.Sprintf("-(e.embedding::vector(%d) <#> $5::vector(%d))", dim, dim)
	case storage.MetricL2:
		return "<->", fmt.Sprintf("1.0 / (1.0 + (e.embedding::vector(%d) <-> $5::vector(%d)))", dim, dim)
	default:
		return "<=>", fmt.Sprintf("1.0 - (e.embedding::vector(%d) <=> $5::vector(%d))", dim, dim)
	}
}

func formatVector(values []float32) string {
	var b strings.Builder
	b.Grow(len(values)*10 + 2)
	b.WriteByte('[')
	for i, val := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(val), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

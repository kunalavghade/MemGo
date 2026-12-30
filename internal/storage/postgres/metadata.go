package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kunalavghade/MemGo/internal/models"
)

const memoryColumns = `
	id::text, tenant_id::text, COALESCE(agent_id::text, ''), COALESCE(namespace, ''), COALESCE(session_id, ''),
	memory_type, content, COALESCE(importance, 0), COALESCE(confidence, 0),
	metadata, version, COALESCE(last_event_id, 0), COALESCE(access_count, 0), last_accessed_at, feedback_score,
	created_at, updated_at, expires_at`

func (s *Store) Create(ctx context.Context, m models.Memory) (models.Memory, error) {
	if err := insertMemory(ctx, s.pool, m); err != nil {
		return models.Memory{}, err
	}
	return m, nil
}

func insertMemory(ctx context.Context, q querier, m models.Memory) error {
	metadataJSON, err := marshalMap(m.Metadata)
	if err != nil {
		return fmt.Errorf("encoding metadata for memory %s: %w", m.ID, err)
	}

	_, err = q.Exec(ctx, `
		INSERT INTO memories (
			id, tenant_id, agent_id, namespace, memory_type, content,
			importance, confidence, metadata, version, last_event_id,
			created_at, updated_at, expires_at, session_id, feedback_score
		) VALUES (
			$1, $2, NULLIF($3, '')::uuid, NULLIF($4, ''), $5, $6,
			$7, $8, $9, $10, $11,
			$12, $13, $14, NULLIF($15, ''), $16
		)
	`,
		m.ID, m.TenantID, m.AgentID, m.Namespace, string(m.MemoryType), m.Content,
		m.Importance, m.Confidence, metadataJSON, m.Version, m.LastEventID,
		m.CreatedAt, m.UpdatedAt, m.ExpiresAt, m.SessionID, m.FeedbackScore,
	)
	if err != nil {
		return fmt.Errorf("inserting memory %s: %w", m.ID, err)
	}
	return nil
}

func (s *Store) GetByID(ctx context.Context, tenantID string, memoryID string) (models.Memory, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+memoryColumns+`
		FROM memories
		WHERE tenant_id = $1 AND id = $2
	`, tenantID, memoryID)

	m, err := scanMemory(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.Memory{}, models.ErrNotFound
	}
	if err != nil {
		return models.Memory{}, fmt.Errorf("querying memory %s: %w", memoryID, err)
	}
	return m, nil
}

func (s *Store) GetByIDs(ctx context.Context, tenantID string, memoryIDs []string) ([]models.Memory, error) {
	if len(memoryIDs) == 0 {
		return []models.Memory{}, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT `+memoryColumns+`
		FROM memories
		WHERE tenant_id = $1 AND id = ANY($2::uuid[])
	`, tenantID, memoryIDs)
	if err != nil {
		return nil, fmt.Errorf("querying memories batch: %w", err)
	}
	defer rows.Close()

	out := make([]models.Memory, 0, len(memoryIDs))
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning memory row: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating memories batch: %w", err)
	}
	return out, nil
}

func (s *Store) Update(ctx context.Context, m models.Memory) (models.Memory, error) {
	if err := updateMemory(ctx, s.pool, m); err != nil {
		return models.Memory{}, err
	}
	return m, nil
}

func updateMemory(ctx context.Context, q querier, m models.Memory) error {
	metadataJSON, err := marshalMap(m.Metadata)
	if err != nil {
		return fmt.Errorf("encoding metadata for memory %s: %w", m.ID, err)
	}
	tag, err := q.Exec(ctx, `
		UPDATE memories
		SET memory_type = $3,
		    content = $4,
		    importance = $5,
		    confidence = $6,
		    metadata = $7,
		    version = $8,
		    last_event_id = $9,
		    updated_at = $10,
		    expires_at = $11
		WHERE tenant_id = $1 AND id = $2 AND version < $8
	`,
		m.TenantID, m.ID, string(m.MemoryType), m.Content,
		m.Importance, m.Confidence, metadataJSON, m.Version, m.LastEventID, m.UpdatedAt, m.ExpiresAt,
	)
	if err != nil {
		return fmt.Errorf("updating memory %s: %w", m.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return models.ErrNotFound
	}
	return nil
}

func (s *Store) Delete(ctx context.Context, tenantID string, memoryID string) error {
	return deleteMemory(ctx, s.pool, tenantID, memoryID)
}

func deleteMemory(ctx context.Context, q querier, tenantID string, memoryID string) error {
	tag, err := q.Exec(ctx, `
		DELETE FROM memories
		WHERE tenant_id = $1 AND id = $2
	`, tenantID, memoryID)
	if err != nil {
		return fmt.Errorf("deleting memory %s: %w", memoryID, err)
	}
	if tag.RowsAffected() == 0 {
		return models.ErrNotFound
	}
	return nil
}

func (s *Store) RecordAccess(ctx context.Context, tenantID string, hitsByID map[string]int64) error {
	if len(hitsByID) == 0 {
		return nil
	}
	ids := make([]string, 0, len(hitsByID))
	counts := make([]int64, 0, len(hitsByID))
	for _, id := range slices.Sorted(maps.Keys(hitsByID)) {
		ids = append(ids, id)
		counts = append(counts, hitsByID[id])
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE memories AS m
		SET access_count = m.access_count + seen.hits, last_accessed_at = NOW()
		FROM unnest($2::uuid[], $3::bigint[]) AS seen(id, hits)
		WHERE m.tenant_id = $1 AND m.id = seen.id
	`, tenantID, ids, counts)
	if err != nil {
		return fmt.Errorf("recording memory access batch: %w", err)
	}
	return nil
}

func (s *Store) RecordFeedback(ctx context.Context, tenantID string, memoryID string, signal float64, weight float64) (float64, error) {
	var score float64
	err := s.pool.QueryRow(ctx, `
		UPDATE memories
		SET feedback_score = feedback_score + $4 * ($3 - feedback_score)
		WHERE tenant_id = $1 AND id = $2
		RETURNING feedback_score
	`, tenantID, memoryID, signal, weight).Scan(&score)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, models.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("recording feedback for memory %s: %w", memoryID, err)
	}
	return score, nil
}

func (s *Store) WipeTenant(ctx context.Context, tenantID string) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("starting tenant wipe %s: %w", tenantID, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `DELETE FROM memories WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return 0, fmt.Errorf("deleting memories for tenant %s: %w", tenantID, err)
	}
	for _, query := range []string{
		`DELETE FROM history_events WHERE tenant_id = $1`,
		`DELETE FROM memory_links WHERE tenant_id = $1`,
		`DELETE FROM projection_checkpoints WHERE tenant_id = $1`,
		`DELETE FROM task_queues WHERE payload->>'tenant_id' = $1`,
	} {
		if _, err := tx.Exec(ctx, query, tenantID); err != nil {
			return 0, fmt.Errorf("wiping tenant %s: %w", tenantID, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("committing tenant wipe %s: %w", tenantID, err)
	}
	return tag.RowsAffected(), nil
}

func (s *Store) FilterIDs(ctx context.Context, tenantID string, filter map[string]any, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	filterJSON, err := marshalMap(filter)
	if err != nil {
		return nil, fmt.Errorf("encoding filter: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id::text
		FROM memories
		WHERE tenant_id = $1 AND ($2::jsonb = '{}'::jsonb OR metadata @> $2::jsonb)
		ORDER BY updated_at DESC
		LIMIT $3
	`, tenantID, filterJSON, limit)
	if err != nil {
		return nil, fmt.Errorf("filtering memory ids: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning memory id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating filtered memory ids: %w", err)
	}
	return ids, nil
}

func (s *Store) ListUnindexed(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error) {
	return s.ListSince(ctx, tenantID, afterEventID, limit)
}

func (s *Store) ListExpired(ctx context.Context, now time.Time, limit int) ([]models.Memory, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+memoryColumns+`
		FROM memories
		WHERE expires_at IS NOT NULL AND expires_at <= $1
		ORDER BY expires_at ASC
		LIMIT $2
	`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("listing expired memories: %w", err)
	}
	defer rows.Close()

	out := make([]models.Memory, 0)
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning expired memory: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating expired memories: %w", err)
	}
	return out, nil
}

func scanMemory(row pgx.Row) (models.Memory, error) {
	var (
		m            models.Memory
		memoryType   string
		metadataJSON []byte
	)
	err := row.Scan(
		&m.ID, &m.TenantID, &m.AgentID, &m.Namespace, &m.SessionID,
		&memoryType, &m.Content, &m.Importance, &m.Confidence,
		&metadataJSON, &m.Version, &m.LastEventID, &m.AccessCount, &m.LastAccessedAt, &m.FeedbackScore,
		&m.CreatedAt, &m.UpdatedAt, &m.ExpiresAt,
	)
	if err != nil {
		return models.Memory{}, err
	}
	m.MemoryType = models.MemoryType(memoryType)
	if len(metadataJSON) > 0 {
		if err := json.Unmarshal(metadataJSON, &m.Metadata); err != nil {
			return models.Memory{}, fmt.Errorf("decoding metadata for memory %s: %w", m.ID, err)
		}
	}
	return m, nil
}

func marshalMap(values map[string]any) ([]byte, error) {
	if len(values) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(values)
}

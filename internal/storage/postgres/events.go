package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
)

func (s *Store) LatestVersion(ctx context.Context, tenantID string, memoryID string) (int64, error) {
	return latestVersion(ctx, s.pool, tenantID, memoryID)
}

func latestVersion(ctx context.Context, q querier, tenantID string, memoryID string) (int64, error) {
	var latest int64
	err := q.QueryRow(ctx, `
		SELECT COALESCE(MAX(version), 0)
		FROM history_events
		WHERE tenant_id = $1 AND memory_id = $2
	`, tenantID, memoryID).Scan(&latest)
	if err != nil {
		return 0, fmt.Errorf("querying latest version for memory %s: %w", memoryID, err)
	}
	return latest, nil
}

func (s *Store) Append(ctx context.Context, event models.HistoryEvent) (models.HistoryEvent, error) {
	return insertEvent(ctx, s.pool, event)
}

func insertEvent(ctx context.Context, q querier, event models.HistoryEvent) (models.HistoryEvent, error) {
	payloadJSON, err := marshalMap(event.Payload)
	if err != nil {
		return models.HistoryEvent{}, fmt.Errorf("encoding payload for memory %s: %w", event.MemoryID, err)
	}

	err = q.QueryRow(ctx, `
		INSERT INTO history_events (memory_id, tenant_id, event_type, version, payload, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING event_id
	`, event.MemoryID, event.TenantID, string(event.EventType), event.Version, payloadJSON, event.CreatedAt).Scan(&event.EventID)
	if err != nil {
		return models.HistoryEvent{}, fmt.Errorf("inserting history event for memory %s: %w", event.MemoryID, err)
	}
	return event, nil
}

func (s *Store) ListByMemory(ctx context.Context, tenantID string, memoryID string) ([]models.HistoryEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_id, memory_id::text, tenant_id::text, event_type, version, payload, created_at
		FROM history_events
		WHERE tenant_id = $1 AND memory_id = $2
		ORDER BY version ASC
	`, tenantID, memoryID)
	if err != nil {
		return nil, fmt.Errorf("listing events for memory %s: %w", memoryID, err)
	}
	defer rows.Close()
	return collectEvents(rows)
}

func (s *Store) ListSince(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_id, memory_id::text, tenant_id::text, event_type, version, payload, created_at
		FROM history_events
		WHERE tenant_id = $1 AND event_id > $2
		ORDER BY event_id ASC
		LIMIT $3
	`, tenantID, afterEventID, limit)
	if err != nil {
		return nil, fmt.Errorf("listing events since %d: %w", afterEventID, err)
	}
	defer rows.Close()
	return collectEvents(rows)
}

type rowScanner interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func collectEvents(rows rowScanner) ([]models.HistoryEvent, error) {
	events := make([]models.HistoryEvent, 0)
	for rows.Next() {
		var (
			event       models.HistoryEvent
			eventType   string
			payloadJSON []byte
		)
		if err := rows.Scan(&event.EventID, &event.MemoryID, &event.TenantID, &eventType, &event.Version, &payloadJSON, &event.CreatedAt); err != nil {
			return nil, fmt.Errorf("scanning history event: %w", err)
		}
		event.EventType = models.EventType(eventType)
		if len(payloadJSON) > 0 {
			if err := json.Unmarshal(payloadJSON, &event.Payload); err != nil {
				return nil, fmt.Errorf("decoding history event %d payload: %w", event.EventID, err)
			}
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating history events: %w", err)
	}
	return events, nil
}

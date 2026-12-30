package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kunalavghade/MemGo/internal/models"
)

const uniqueViolationCode = "23505"

// querier is satisfied by both the pool and a transaction, so single writes and commits share the same SQL.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Store) Commit(ctx context.Context, commit models.Commit) ([]models.MemoryChange, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("starting memory commit: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	applied := make([]models.MemoryChange, 0, len(commit.Changes))
	for _, change := range commit.Changes {
		done, err := applyChange(ctx, tx, change)
		if err != nil {
			return nil, err
		}
		applied = append(applied, done)
	}
	for _, task := range commit.Tasks {
		if err := insertTask(ctx, tx, task); err != nil {
			return nil, err
		}
	}
	if commit.CompletesTaskID != "" {
		if err := completeTask(ctx, tx, commit.CompletesTaskID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("committing memory changes: %w", err)
	}
	return applied, nil
}

func applyChange(ctx context.Context, tx pgx.Tx, change models.MemoryChange) (models.MemoryChange, error) {
	if err := checkVersion(ctx, tx, change); err != nil {
		return models.MemoryChange{}, err
	}
	event, err := insertEvent(ctx, tx, change.Event)
	if err != nil {
		return models.MemoryChange{}, err
	}
	change = change.WithEventID(event.EventID)
	if err := writeMemory(ctx, tx, change); err != nil {
		return models.MemoryChange{}, err
	}
	if task, ok := change.IndexTask(); ok {
		if err := insertTask(ctx, tx, task); err != nil {
			return models.MemoryChange{}, err
		}
	}
	return change, nil
}

func checkVersion(ctx context.Context, tx pgx.Tx, change models.MemoryChange) error {
	memory := change.Memory
	expected := change.Event.Version - 1

	var current int64
	var err error
	if change.Event.EventType == models.EventMemoryCreated {
		current, err = latestVersion(ctx, tx, memory.TenantID, memory.ID)
	} else {
		current, err = lockMemoryVersion(ctx, tx, memory.TenantID, memory.ID)
	}
	if err != nil {
		return err
	}
	if current != expected {
		return fmt.Errorf("memory %s expected version %d got %d: %w", memory.ID, expected, current, models.ErrConflict)
	}
	return nil
}

func lockMemoryVersion(ctx context.Context, tx pgx.Tx, tenantID string, memoryID string) (int64, error) {
	var version int64
	err := tx.QueryRow(ctx, `
		SELECT version
		FROM memories
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE
	`, tenantID, memoryID).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("locking memory %s: %w", memoryID, err)
	}
	return version, nil
}

func writeMemory(ctx context.Context, tx pgx.Tx, change models.MemoryChange) error {
	switch change.Event.EventType {
	case models.EventMemoryCreated:
		return insertNewMemory(ctx, tx, change.Memory)
	case models.EventMemoryUpdated:
		return updateMemory(ctx, tx, change.Memory)
	case models.EventMemoryDeleted:
		return deleteMemory(ctx, tx, change.Memory.TenantID, change.Memory.ID)
	default:
		return fmt.Errorf("event type %q cannot change memory %s: %w", change.Event.EventType, change.Memory.ID, models.ErrInvalidInput)
	}
}

func insertNewMemory(ctx context.Context, tx pgx.Tx, memory models.Memory) error {
	err := insertMemory(ctx, tx, memory)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolationCode {
		return fmt.Errorf("memory %s already exists: %w", memory.ID, models.ErrConflict)
	}
	return err
}

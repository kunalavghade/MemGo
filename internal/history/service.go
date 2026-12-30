package history

import (
	"context"
	"fmt"
	"time"

	"github.com/kunalavghade/MemGo/internal/models"
)

type EventRepository interface {
	LatestVersion(ctx context.Context, tenantID string, memoryID string) (int64, error)
	Append(ctx context.Context, event models.HistoryEvent) (models.HistoryEvent, error)
	ListByMemory(ctx context.Context, tenantID string, memoryID string) ([]models.HistoryEvent, error)
	ListSince(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error)
	// Commit applies the whole commit or none of it, returning models.ErrConflict when a memory is not at the expected version.
	Commit(ctx context.Context, commit models.Commit) ([]models.MemoryChange, error)
}

type AppendRequest struct {
	MemoryID        string
	TenantID        string
	EventType       models.EventType
	ExpectedVersion int64
	Payload         map[string]any
}

type ChangeRequest struct {
	EventType       models.EventType
	Memory          models.Memory
	ExpectedVersion int64
	Payload         map[string]any
	IndexTaskID     string
}

type CommitRequest struct {
	Changes         []ChangeRequest
	Tasks           []models.Task
	CompletesTaskID string
}

type Service struct {
	repo EventRepository
	now  func() time.Time
}

func NewService(repo EventRepository) *Service {
	return &Service{
		repo: repo,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

func (s *Service) Append(ctx context.Context, req AppendRequest) (models.HistoryEvent, error) {
	if req.TenantID == "" || req.MemoryID == "" || req.EventType == "" {
		return models.HistoryEvent{}, fmt.Errorf("tenant_id, memory_id, and event_type are required: %w", models.ErrInvalidInput)
	}
	if req.ExpectedVersion < 0 {
		return models.HistoryEvent{}, fmt.Errorf("expected_version must not be negative: %w", models.ErrInvalidInput)
	}

	latest, err := s.repo.LatestVersion(ctx, req.TenantID, req.MemoryID)
	if err != nil {
		return models.HistoryEvent{}, fmt.Errorf("checking latest version for memory %s: %w", req.MemoryID, err)
	}
	if latest != req.ExpectedVersion {
		return models.HistoryEvent{}, fmt.Errorf("memory %s expected version %d got %d: %w", req.MemoryID, req.ExpectedVersion, latest, models.ErrConflict)
	}

	payload := req.Payload
	if payload == nil {
		payload = map[string]any{}
	}

	event := models.HistoryEvent{
		MemoryID:  req.MemoryID,
		TenantID:  req.TenantID,
		EventType: req.EventType,
		Version:   latest + 1,
		Payload:   payload,
		CreatedAt: s.now(),
	}
	appended, err := s.repo.Append(ctx, event)
	if err != nil {
		return models.HistoryEvent{}, fmt.Errorf("appending event %s for memory %s: %w", req.EventType, req.MemoryID, err)
	}
	return appended, nil
}

// Commit atomically records events, applies them to the memory rows and schedules follow-up tasks.
func (s *Service) Commit(ctx context.Context, req CommitRequest) ([]models.MemoryChange, error) {
	now := s.now()
	commit := models.Commit{
		Changes:         make([]models.MemoryChange, 0, len(req.Changes)),
		Tasks:           make([]models.Task, 0, len(req.Tasks)),
		CompletesTaskID: req.CompletesTaskID,
	}
	for _, change := range req.Changes {
		built, err := buildChange(change, now)
		if err != nil {
			return nil, err
		}
		commit.Changes = append(commit.Changes, built)
	}
	for _, task := range req.Tasks {
		if task.ID == "" || task.QueueName == "" {
			return nil, fmt.Errorf("task id and queue_name are required: %w", models.ErrInvalidInput)
		}
		commit.Tasks = append(commit.Tasks, task.WithDefaults(now))
	}

	applied, err := s.repo.Commit(ctx, commit)
	if err != nil {
		return nil, fmt.Errorf("committing %d memory changes: %w", len(commit.Changes), err)
	}
	return applied, nil
}

func buildChange(req ChangeRequest, now time.Time) (models.MemoryChange, error) {
	if req.Memory.TenantID == "" || req.Memory.ID == "" {
		return models.MemoryChange{}, fmt.Errorf("tenant_id and memory_id are required: %w", models.ErrInvalidInput)
	}
	switch req.EventType {
	case models.EventMemoryCreated:
		if req.ExpectedVersion != 0 {
			return models.MemoryChange{}, fmt.Errorf("creating memory %s requires expected_version 0: %w", req.Memory.ID, models.ErrInvalidInput)
		}
	case models.EventMemoryUpdated, models.EventMemoryDeleted:
		if req.ExpectedVersion < 1 {
			return models.MemoryChange{}, fmt.Errorf("changing memory %s requires a positive expected_version: %w", req.Memory.ID, models.ErrInvalidInput)
		}
	default:
		return models.MemoryChange{}, fmt.Errorf("event type %q cannot change memory %s: %w", req.EventType, req.Memory.ID, models.ErrInvalidInput)
	}

	payload := req.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	version := req.ExpectedVersion + 1
	memory := req.Memory
	memory.Version = version
	return models.MemoryChange{
		Event: models.HistoryEvent{
			MemoryID:  memory.ID,
			TenantID:  memory.TenantID,
			EventType: req.EventType,
			Version:   version,
			Payload:   payload,
			CreatedAt: now,
		},
		Memory:      memory,
		IndexTaskID: req.IndexTaskID,
	}, nil
}

func (s *Service) ListByMemory(ctx context.Context, tenantID string, memoryID string) ([]models.HistoryEvent, error) {
	if tenantID == "" || memoryID == "" {
		return nil, fmt.Errorf("tenant_id and memory_id are required: %w", models.ErrInvalidInput)
	}
	return s.repo.ListByMemory(ctx, tenantID, memoryID)
}

func (s *Service) ListSince(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenant_id is required: %w", models.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 100
	}
	return s.repo.ListSince(ctx, tenantID, afterEventID, limit)
}

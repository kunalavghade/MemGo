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
}

type AppendRequest struct {
	MemoryID        string
	TenantID        string
	EventType       models.EventType
	ExpectedVersion int64
	Payload         map[string]any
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

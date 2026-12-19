package history_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage/memory"
)

func TestServiceAppendAndConflict(t *testing.T) {
	svc := history.NewService(memory.NewStore())
	ctx := context.Background()

	first, err := svc.Append(ctx, history.AppendRequest{
		MemoryID:        "mem-1",
		TenantID:        "t-1",
		EventType:       models.EventMemoryCreated,
		ExpectedVersion: 0,
		Payload:         map[string]any{"content": "prefers go"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first.Version != 1 || first.EventID != 1 {
		t.Fatalf("got event %+v want version=1 event_id=1", first)
	}

	_, err = svc.Append(ctx, history.AppendRequest{
		MemoryID:        "mem-1",
		TenantID:        "t-1",
		EventType:       models.EventMemoryUpdated,
		ExpectedVersion: 0,
	})
	if !errors.Is(err, models.ErrConflict) {
		t.Fatalf("got error %v want ErrConflict", err)
	}

	second, err := svc.Append(ctx, history.AppendRequest{
		MemoryID:        "mem-1",
		TenantID:        "t-1",
		EventType:       models.EventMemoryUpdated,
		ExpectedVersion: 1,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if second.Version != 2 || second.EventID != 2 {
		t.Fatalf("got event %+v want version=2 event_id=2", second)
	}
}

func TestServiceAppendValidation(t *testing.T) {
	svc := history.NewService(memory.NewStore())
	_, err := svc.Append(context.Background(), history.AppendRequest{
		TenantID:  "t-1",
		EventType: models.EventMemoryCreated,
	})
	if !errors.Is(err, models.ErrInvalidInput) {
		t.Fatalf("got error %v want ErrInvalidInput", err)
	}
}

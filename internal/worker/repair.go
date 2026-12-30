package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const repairBatchSize = 500

type FailedTaskStore interface {
	RequeueFailed(ctx context.Context, tenantID string) (int64, error)
}

type RepairDeps struct {
	Events      EventReader
	Metadata    storage.MetadataStore
	History     *history.Service
	Matching    *matching.Service
	FailedTasks FailedTaskStore
}

type RepairReport struct {
	EventsScanned    int   `json:"events_scanned"`
	MemoriesRestored int   `json:"memories_restored"`
	TasksRequeued    int64 `json:"tasks_requeued"`
}

type lostMemory struct {
	memory    models.Memory
	isDeleted bool
}

func RepairTenant(ctx context.Context, deps RepairDeps, tenantID string) (RepairReport, error) {
	if tenantID == "" {
		return RepairReport{}, fmt.Errorf("tenant_id is required for repair: %w", models.ErrInvalidInput)
	}
	var report RepairReport
	latest, order, err := replayEvents(ctx, deps.Events, tenantID, &report)
	if err != nil {
		return report, err
	}
	for _, id := range order {
		state := latest[id]
		if state.isDeleted || state.memory.Content == "" {
			continue
		}
		restored, err := restoreIfMissing(ctx, deps, state.memory)
		if err != nil {
			return report, err
		}
		if restored {
			report.MemoriesRestored++
		}
	}
	if deps.FailedTasks != nil {
		report.TasksRequeued, err = deps.FailedTasks.RequeueFailed(ctx, tenantID)
	}
	return report, err
}

func replayEvents(ctx context.Context, events EventReader, tenantID string, report *RepairReport) (map[string]lostMemory, []string, error) {
	latest := make(map[string]lostMemory)
	var order []string
	var cursor int64
	for {
		batch, err := events.ListSince(ctx, tenantID, cursor, repairBatchSize)
		if err != nil {
			return nil, nil, fmt.Errorf("listing events after %d for repair: %w", cursor, err)
		}
		for _, event := range batch {
			cursor = event.EventID
			report.EventsScanned++
			state, seen := latest[event.MemoryID]
			if !seen {
				order = append(order, event.MemoryID)
			}
			next, err := applyEvent(state, event)
			if err != nil {
				return nil, nil, err
			}
			latest[event.MemoryID] = next
		}
		if len(batch) < repairBatchSize {
			return latest, order, nil
		}
	}
}

func applyEvent(state lostMemory, event models.HistoryEvent) (lostMemory, error) {
	if event.EventType == models.EventMemoryDeleted {
		state.isDeleted = true
		return state, nil
	}
	if event.EventType != models.EventMemoryCreated && event.EventType != models.EventMemoryUpdated {
		return state, nil
	}
	raw, err := json.Marshal(event.Payload)
	if err != nil {
		return state, fmt.Errorf("encoding event %d: %w", event.EventID, err)
	}
	if event.EventType == models.EventMemoryCreated {
		state = lostMemory{memory: models.Memory{CreatedAt: event.CreatedAt, Confidence: 1}}
	}
	if err := json.Unmarshal(raw, &state.memory); err != nil {
		return state, fmt.Errorf("decoding event %d: %w", event.EventID, err)
	}
	state.memory.ID = event.MemoryID
	state.memory.TenantID = event.TenantID
	state.memory.Version = event.Version
	state.memory.UpdatedAt = event.CreatedAt
	return state, nil
}

func restoreIfMissing(ctx context.Context, deps RepairDeps, memory models.Memory) (bool, error) {
	_, err := deps.Metadata.GetByID(ctx, memory.TenantID, memory.ID)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, models.ErrNotFound) {
		return false, fmt.Errorf("checking memory %s: %w", memory.ID, err)
	}

	lostVersion := memory.Version
	payload := memory.Snapshot()
	payload["reason"] = "repaired"
	payload["lost_memory_id"] = memory.ID
	memory.ID = hashUUID(fmt.Sprintf("repair:%s:%d", memory.ID, lostVersion))
	_, err = commitChanges(ctx, deps.History, deps.Matching, history.CommitRequest{
		Changes: []history.ChangeRequest{{EventType: models.EventMemoryCreated, Memory: memory, Payload: payload}},
	})
	if errors.Is(err, models.ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("restoring memory %s: %w", memory.ID, err)
	}
	return true, nil
}

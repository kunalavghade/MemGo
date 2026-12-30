package worker

import (
	"context"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
)

// commitChanges commits the request with an indexing task per change, then wakes workers for the scheduled tasks.
func commitChanges(ctx context.Context, hist *history.Service, matcher *matching.Service, req history.CommitRequest) ([]models.MemoryChange, error) {
	if matcher != nil {
		for i := range req.Changes {
			change := &req.Changes[i]
			change.IndexTaskID = hashUUID(fmt.Sprintf("index:%s:%s:%d", change.Memory.TenantID, change.Memory.ID, change.ExpectedVersion+1))
		}
	}
	applied, err := hist.Commit(ctx, req)
	if err != nil {
		return nil, err
	}
	if matcher != nil {
		for range req.Changes {
			matcher.Notify(models.QueueIndexing)
		}
		for _, task := range req.Tasks {
			matcher.Notify(task.QueueName)
		}
	}
	return applied, nil
}

func deleteRequest(memory models.Memory, payload map[string]any) history.ChangeRequest {
	payload["memory_type"] = memory.MemoryType
	return history.ChangeRequest{
		EventType:       models.EventMemoryDeleted,
		Memory:          memory,
		ExpectedVersion: memory.Version,
		Payload:         payload,
	}
}

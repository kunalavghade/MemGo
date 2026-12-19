package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

const defaultSweepBatchSize = 100

type ExpiryStore interface {
	ListExpired(ctx context.Context, now time.Time, limit int) ([]models.Memory, error)
}

type ReflectorDeps struct {
	Expiry    ExpiryStore
	Metadata  storage.MetadataStore
	History   *history.Service
	Matching  *matching.Service
	BatchSize int
}

type Reflector struct {
	deps ReflectorDeps
	now  func() time.Time
}

func NewReflector(deps ReflectorDeps) *Reflector {
	if deps.BatchSize <= 0 {
		deps.BatchSize = defaultSweepBatchSize
	}
	return &Reflector{
		deps: deps,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

func (r *Reflector) HandleTask(ctx context.Context, task models.Task) error {
	batchSize := r.deps.BatchSize
	if requested := int(readInt64(task.Payload, "batch_size")); requested > 0 {
		batchSize = min(requested, r.deps.BatchSize)
	}
	_, err := r.SweepExpired(ctx, batchSize)
	return err
}

func (r *Reflector) RunScheduler(ctx context.Context, interval time.Duration, logger *slog.Logger) {
	if interval <= 0 || r.deps.Matching == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	bucketSeconds := max(int64(interval.Seconds()), 1)
	for {
		select {
		case <-ctx.Done():
			return
		case tick := <-ticker.C:
			bucket := tick.UTC().Unix() / bucketSeconds
			task := models.Task{
				ID:        hashUUID(fmt.Sprintf("refl:%d", bucket)),
				QueueName: models.QueueReflection,
				Payload: map[string]any{
					"batch_size": r.deps.BatchSize,
					"bucket":     bucket,
				},
			}
			if _, err := r.deps.Matching.Enqueue(ctx, task); err != nil {
				logger.Error("enqueue scheduled reflection task failed", "error", err)
			}
		}
	}
}

func (r *Reflector) SweepExpired(ctx context.Context, batchSize int) (int, error) {
	if r.deps.Expiry == nil || r.deps.Metadata == nil || r.deps.History == nil {
		return 0, fmt.Errorf("reflector dependencies are not configured: %w", models.ErrNonRetryable)
	}
	if batchSize <= 0 {
		batchSize = r.deps.BatchSize
	}

	expired, err := r.deps.Expiry.ListExpired(ctx, r.now(), batchSize)
	if err != nil {
		return 0, fmt.Errorf("listing expired memories: %w", err)
	}

	deleted := 0
	for _, mem := range expired {
		event, err := r.deps.History.Append(ctx, history.AppendRequest{
			MemoryID:        mem.ID,
			TenantID:        mem.TenantID,
			EventType:       models.EventMemoryDeleted,
			ExpectedVersion: mem.Version,
			Payload: map[string]any{
				"memory_type": mem.MemoryType,
				"reason":      "ttl_expired",
			},
		})
		if err != nil {
			if errors.Is(err, models.ErrConflict) {
				continue
			}
			return deleted, fmt.Errorf("appending expiry delete event for memory %s: %w", mem.ID, err)
		}

		if err := r.deps.Metadata.Delete(ctx, mem.TenantID, mem.ID); err != nil {
			if errors.Is(err, models.ErrNotFound) {
				continue
			}
			return deleted, fmt.Errorf("deleting expired memory %s: %w", mem.ID, err)
		}

		if r.deps.Matching != nil {
			_, err := r.deps.Matching.Enqueue(ctx, models.Task{
				ID:        hashUUID(fmt.Sprintf("ttl-del:%s:%d", mem.ID, event.EventID)),
				QueueName: models.QueueIndexing,
				Payload: map[string]any{
					"tenant_id":   mem.TenantID,
					"memory_id":   mem.ID,
					"memory_type": mem.MemoryType,
					"event_type":  models.EventMemoryDeleted,
					"version":     event.Version,
					"event_id":    event.EventID,
				},
			})
			if err != nil {
				return deleted, fmt.Errorf("enqueueing delete projection for expired memory %s: %w", mem.ID, err)
			}
		}
		deleted++
	}
	return deleted, nil
}

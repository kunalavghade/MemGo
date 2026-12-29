package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/llmcpp"
)

const (
	defaultSweepBatchSize = 100
	compressSystemPrompt  = "Summarize the provided memories into one concise, durable factual statement preserving all key preferences, skills, and context. Return plain text only."
)

type ExpiryStore interface {
	ListExpired(ctx context.Context, now time.Time, limit int) ([]models.Memory, error)
}

type ReflectorDeps struct {
	Expiry    ExpiryStore
	Metadata  storage.MetadataStore
	History   *history.Service
	Matching  *matching.Service
	Completer LLMCompleter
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
	if action, _ := task.Payload["action"].(string); action == "compress" {
		tenantID, _ := task.Payload["tenant_id"].(string)
		rawIDs, _ := task.Payload["memory_ids"].([]any)
		ids := make([]string, 0, len(rawIDs))
		for _, item := range rawIDs {
			if id, ok := item.(string); ok && id != "" {
				ids = append(ids, id)
			}
		}
		_, err := r.CompressMemories(ctx, tenantID, ids, task.ID)
		return err
	}
	if action, _ := task.Payload["action"].(string); action == "deduplicate" {
		tenantID, _ := task.Payload["tenant_id"].(string)
		batchSize := r.deps.BatchSize
		if requested := int(readInt64(task.Payload, "batch_size")); requested > 0 {
			batchSize = min(requested, r.deps.BatchSize)
		}
		_, err := r.DeduplicateMemories(ctx, tenantID, batchSize)
		return err
	}
	batchSize := r.deps.BatchSize
	if requested := int(readInt64(task.Payload, "batch_size")); requested > 0 {
		batchSize = min(requested, r.deps.BatchSize)
	}
	_, err := r.SweepExpired(ctx, batchSize)
	return err
}

func (r *Reflector) CompressMemories(ctx context.Context, tenantID string, memoryIDs []string, taskID string) (models.Memory, error) {
	if tenantID == "" || len(memoryIDs) < 2 {
		return models.Memory{}, fmt.Errorf("tenant_id and at least 2 memory_ids are required for compression: %w", models.ErrInvalidInput)
	}
	if r.deps.Completer == nil || r.deps.Metadata == nil || r.deps.History == nil {
		return models.Memory{}, fmt.Errorf("reflector compression dependencies not configured: %w", models.ErrNonRetryable)
	}

	memories, err := r.deps.Metadata.GetByIDs(ctx, tenantID, memoryIDs)
	if err != nil {
		return models.Memory{}, fmt.Errorf("loading memories for compression: %w", err)
	}
	if len(memories) < 2 {
		return models.Memory{}, fmt.Errorf("need at least 2 existing memories to compress: %w", models.ErrInvalidInput)
	}

	var prompt strings.Builder
	for _, m := range memories {
		prompt.WriteString("- ")
		prompt.WriteString(m.Content)
		prompt.WriteByte('\n')
	}

	summary, err := r.deps.Completer.Complete(ctx, []llmcpp.ChatMessage{
		{Role: "system", Content: compressSystemPrompt},
		{Role: "user", Content: prompt.String()},
	})
	if err != nil {
		return models.Memory{}, fmt.Errorf("summarizing memories: %w", err)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return models.Memory{}, fmt.Errorf("compression llm returned empty summary")
	}

	now := r.now()
	summaryID := hashUUID("compress:" + taskID + ":" + tenantID)
	event, err := r.deps.History.Append(ctx, history.AppendRequest{
		MemoryID:        summaryID,
		TenantID:        tenantID,
		EventType:       models.EventMemoryCreated,
		ExpectedVersion: 0,
		Payload: map[string]any{
			"memory_type": models.MemoryTypeSemantic,
			"content":     summary,
			"reason":      "compressed",
			"source_ids":  memoryIDs,
		},
	})
	if err != nil {
		return models.Memory{}, fmt.Errorf("appending compressed summary event: %w", err)
	}

	compressed := models.Memory{
		ID:          summaryID,
		TenantID:    tenantID,
		MemoryType:  models.MemoryTypeSemantic,
		Content:     summary,
		Importance:  0.8,
		Confidence:  0.9,
		Version:     event.Version,
		LastEventID: event.EventID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if _, err := r.deps.Metadata.Create(ctx, compressed); err != nil {
		return models.Memory{}, fmt.Errorf("creating compressed summary memory: %w", err)
	}

	for _, old := range memories {
		delEv, err := r.deps.History.Append(ctx, history.AppendRequest{
			MemoryID:        old.ID,
			TenantID:        tenantID,
			EventType:       models.EventMemoryDeleted,
			ExpectedVersion: old.Version,
			Payload: map[string]any{
				"reason":      "compressed",
				"summary_id":  summaryID,
				"memory_type": old.MemoryType,
			},
		})
		if err != nil {
			if errors.Is(err, models.ErrConflict) {
				continue
			}
			return compressed, fmt.Errorf("appending delete event for compressed memory %s: %w", old.ID, err)
		}
		if err := r.deps.Metadata.Delete(ctx, tenantID, old.ID); err != nil && !errors.Is(err, models.ErrNotFound) {
			return compressed, fmt.Errorf("deleting compressed memory %s: %w", old.ID, err)
		}
		if r.deps.Matching != nil {
			_, _ = r.deps.Matching.Enqueue(ctx, models.Task{
				ID:        hashUUID(fmt.Sprintf("comp-del:%s:%d", old.ID, delEv.EventID)),
				QueueName: models.QueueIndexing,
				Payload: map[string]any{
					"tenant_id":   tenantID,
					"memory_id":   old.ID,
					"memory_type": old.MemoryType,
					"event_type":  models.EventMemoryDeleted,
					"version":     delEv.Version,
					"event_id":    delEv.EventID,
				},
			})
		}
	}

	if r.deps.Matching != nil {
		_, _ = r.deps.Matching.Enqueue(ctx, models.Task{
			ID:        hashUUID(fmt.Sprintf("comp-idx:%s:%d", summaryID, event.EventID)),
			QueueName: models.QueueIndexing,
			Payload: map[string]any{
				"tenant_id":   tenantID,
				"memory_id":   summaryID,
				"memory_type": compressed.MemoryType,
				"event_type":  models.EventMemoryCreated,
				"version":     compressed.Version,
				"event_id":    event.EventID,
			},
		})
	}
	return compressed, nil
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

func normalizeDedupKey(content string) string {
	return strings.ToLower(strings.Join(strings.Fields(content), " "))
}

func (r *Reflector) DeduplicateMemories(ctx context.Context, tenantID string, batchSize int) (int, error) {
	if tenantID == "" {
		return 0, fmt.Errorf("tenant_id is required for deduplication: %w", models.ErrInvalidInput)
	}
	if r.deps.Metadata == nil || r.deps.History == nil {
		return 0, fmt.Errorf("reflector deduplication dependencies not configured: %w", models.ErrNonRetryable)
	}
	if batchSize <= 0 {
		batchSize = r.deps.BatchSize
	}

	ids, err := r.deps.Metadata.FilterIDs(ctx, tenantID, nil, batchSize)
	if err != nil {
		return 0, fmt.Errorf("listing memory ids for deduplication: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	memories, err := r.deps.Metadata.GetByIDs(ctx, tenantID, ids)
	if err != nil {
		return 0, fmt.Errorf("loading memories for deduplication: %w", err)
	}

	seen := make(map[string]models.Memory, len(memories))
	deleted := 0
	for _, mem := range memories {
		key := normalizeDedupKey(mem.Content)
		if key == "" {
			continue
		}
		existing, ok := seen[key]
		if !ok {
			seen[key] = mem
			continue
		}
		keeper, victim := existing, mem
		if mem.Importance > existing.Importance || (mem.Importance == existing.Importance && mem.UpdatedAt.After(existing.UpdatedAt)) {
			keeper, victim = mem, existing
		}
		seen[key] = keeper

		event, err := r.deps.History.Append(ctx, history.AppendRequest{
			MemoryID:        victim.ID,
			TenantID:        tenantID,
			EventType:       models.EventMemoryDeleted,
			ExpectedVersion: victim.Version,
			Payload: map[string]any{
				"memory_type": victim.MemoryType,
				"reason":      "deduplicated",
				"kept_id":     keeper.ID,
			},
		})
		if err != nil {
			if errors.Is(err, models.ErrConflict) {
				continue
			}
			return deleted, fmt.Errorf("appending dedup delete event for memory %s: %w", victim.ID, err)
		}
		if err := r.deps.Metadata.Delete(ctx, tenantID, victim.ID); err != nil {
			if errors.Is(err, models.ErrNotFound) {
				continue
			}
			return deleted, fmt.Errorf("deleting duplicate memory %s: %w", victim.ID, err)
		}
		if r.deps.Matching != nil {
			_, err := r.deps.Matching.Enqueue(ctx, models.Task{
				ID:        hashUUID(fmt.Sprintf("dedup-del:%s:%d", victim.ID, event.EventID)),
				QueueName: models.QueueIndexing,
				Payload: map[string]any{
					"tenant_id":   tenantID,
					"memory_id":   victim.ID,
					"memory_type": victim.MemoryType,
					"event_type":  models.EventMemoryDeleted,
					"version":     event.Version,
					"event_id":    event.EventID,
				},
			})
			if err != nil {
				return deleted, fmt.Errorf("enqueueing delete projection for duplicate memory %s: %w", victim.ID, err)
			}
		}
		deleted++
	}
	return deleted, nil
}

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
	purgeBatchSize        = 5000
	maxPurgeBatches       = 20
	compressSystemPrompt  = "Summarize the provided memories into one concise, durable factual statement preserving all key preferences, skills, and context. Return plain text only."
)

type ExpiryStore interface {
	ListExpired(ctx context.Context, now time.Time, limit int) ([]models.Memory, error)
}

type TaskPurger interface {
	PurgeCompleted(ctx context.Context, olderThan time.Duration, limit int) (int64, error)
}

type ReflectorDeps struct {
	Expiry        ExpiryStore
	Metadata      storage.MetadataStore
	History       *history.Service
	Matching      *matching.Service
	Completer     LLMCompleter
	BatchSize     int
	Purger        TaskPurger
	TaskRetention time.Duration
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
	if err := r.purgeCompletedTasks(ctx); err != nil {
		return err
	}
	_, err := r.SweepExpired(ctx, batchSize)
	return err
}

func (r *Reflector) purgeCompletedTasks(ctx context.Context) error {
	if r.deps.Purger == nil || r.deps.TaskRetention <= 0 {
		return nil
	}
	for range maxPurgeBatches {
		purged, err := r.deps.Purger.PurgeCompleted(ctx, r.deps.TaskRetention, purgeBatchSize)
		if err != nil {
			return fmt.Errorf("purging completed tasks: %w", err)
		}
		if purged < purgeBatchSize {
			return nil
		}
	}
	return nil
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
	compressed := models.Memory{
		ID:         summaryID,
		TenantID:   tenantID,
		MemoryType: models.MemoryTypeSemantic,
		Content:    summary,
		Importance: 0.8,
		Confidence: 0.9,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	changes := make([]history.ChangeRequest, 0, len(memories)+1)
	changes = append(changes, history.ChangeRequest{
		EventType: models.EventMemoryCreated,
		Memory:    compressed,
		Payload: map[string]any{
			"memory_type": models.MemoryTypeSemantic,
			"content":     summary,
			"reason":      "compressed",
			"source_ids":  memoryIDs,
		},
	})
	for _, old := range memories {
		changes = append(changes, deleteRequest(old, map[string]any{"reason": "compressed", "summary_id": summaryID}))
	}

	applied, err := commitChanges(ctx, r.deps.History, r.deps.Matching, history.CommitRequest{
		Changes:         changes,
		CompletesTaskID: taskID,
	})
	if err != nil {
		return models.Memory{}, fmt.Errorf("replacing %d memories with summary %s: %w", len(memories), summaryID, err)
	}
	return applied[0].Memory, nil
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
		ok, err := r.deleteMemory(ctx, mem, map[string]any{"reason": "ttl_expired"})
		if err != nil {
			return deleted, fmt.Errorf("deleting expired memory %s: %w", mem.ID, err)
		}
		if !ok {
			continue
		}
		deleted++
	}
	return deleted, nil
}

func (r *Reflector) deleteMemory(ctx context.Context, memory models.Memory, payload map[string]any) (bool, error) {
	_, err := commitChanges(ctx, r.deps.History, r.deps.Matching, history.CommitRequest{
		Changes: []history.ChangeRequest{deleteRequest(memory, payload)},
	})
	if errors.Is(err, models.ErrConflict) {
		return false, nil
	}
	return err == nil, err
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

		ok, err = r.deleteMemory(ctx, victim, map[string]any{"reason": "deduplicated", "kept_id": keeper.ID})
		if err != nil {
			return deleted, fmt.Errorf("deleting duplicate memory %s: %w", victim.ID, err)
		}
		if !ok {
			continue
		}
		deleted++
	}
	return deleted, nil
}

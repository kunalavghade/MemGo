package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/llmcpp"
)

const conflictSystemPrompt = "Given an existing memory and a conflicting candidate update, return only JSON with keys action (keep_existing|replace|merge) and content (string)."

type ConflictResolverDeps struct {
	Completer LLMCompleter
	Metadata  storage.MetadataStore
	History   *history.Service
	Matching  *matching.Service
}

type ConflictResolver struct {
	deps ConflictResolverDeps
	now  func() time.Time
}

func NewConflictResolver(deps ConflictResolverDeps) *ConflictResolver {
	return &ConflictResolver{
		deps: deps,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

type conflictDecision struct {
	Action  string `json:"action"`
	Content string `json:"content"`
}

func (r *ConflictResolver) HandleTask(ctx context.Context, task models.Task) error {
	tenantID, _ := task.Payload["tenant_id"].(string)
	memoryID, _ := task.Payload["memory_id"].(string)
	candidate, _ := task.Payload["candidate_content"].(string)
	candidate = strings.TrimSpace(candidate)
	if tenantID == "" || memoryID == "" || candidate == "" {
		return fmt.Errorf("invalid conflict payload for task %s: %w", task.ID, models.ErrNonRetryable)
	}
	if r.deps.Completer == nil {
		return fmt.Errorf("conflict completer not configured: %w", models.ErrNonRetryable)
	}

	existing, err := r.deps.Metadata.GetByID(ctx, tenantID, memoryID)
	if err != nil {
		return fmt.Errorf("loading memory %s for conflict resolution: %w", memoryID, err)
	}

	userPrompt := fmt.Sprintf("Existing: %s\nCandidate: %s", existing.Content, candidate)
	raw, err := r.deps.Completer.Complete(ctx, []llmcpp.ChatMessage{
		{Role: "system", Content: conflictSystemPrompt},
		{Role: "user", Content: userPrompt},
	})
	if err != nil {
		return fmt.Errorf("calling conflict llm for memory %s: %w", memoryID, err)
	}

	decision, err := parseConflictDecision(raw)
	if err != nil {
		return fmt.Errorf("parsing conflict decision for memory %s: %w", memoryID, err)
	}
	if decision.Action == "keep_existing" {
		return nil
	}

	event, err := r.deps.History.Append(ctx, history.AppendRequest{
		MemoryID:        existing.ID,
		TenantID:        existing.TenantID,
		EventType:       models.EventMemoryUpdated,
		ExpectedVersion: existing.Version,
		Payload: map[string]any{
			"memory_type": existing.MemoryType,
			"content":     decision.Content,
			"reason":      "conflict_" + decision.Action,
			"source_task": task.ID,
		},
	})
	if err != nil {
		return fmt.Errorf("appending resolved memory %s: %w", existing.ID, err)
	}

	updated := existing
	updated.Content = decision.Content
	updated.Version = event.Version
	updated.LastEventID = event.EventID
	updated.UpdatedAt = r.now()

	if _, err := r.deps.Metadata.Update(ctx, updated); err != nil {
		return fmt.Errorf("updating resolved memory %s: %w", updated.ID, err)
	}
	if r.deps.Matching != nil {
		_, err := r.deps.Matching.Enqueue(ctx, models.Task{
			ID:        hashUUID(fmt.Sprintf("conflict-idx:%s:%d", updated.ID, event.EventID)),
			QueueName: models.QueueIndexing,
			Payload: map[string]any{
				"tenant_id":   updated.TenantID,
				"memory_id":   updated.ID,
				"memory_type": updated.MemoryType,
				"event_type":  event.EventType,
				"version":     updated.Version,
				"event_id":    event.EventID,
			},
		})
		if err != nil {
			return fmt.Errorf("enqueueing index task for resolved memory %s: %w", updated.ID, err)
		}
	}
	return nil
}

func parseConflictDecision(raw string) (conflictDecision, error) {
	cleaned := stripCodeFence(strings.TrimSpace(raw))
	var decision conflictDecision
	if err := json.Unmarshal([]byte(cleaned), &decision); err != nil {
		return conflictDecision{}, fmt.Errorf("invalid json decision: %w", err)
	}
	decision.Action = strings.ToLower(strings.TrimSpace(decision.Action))
	decision.Content = strings.TrimSpace(decision.Content)

	switch decision.Action {
	case "keep_existing":
		return decision, nil
	case "replace", "merge":
		if decision.Content == "" {
			return conflictDecision{}, fmt.Errorf("action %q requires non-empty content", decision.Action)
		}
		return decision, nil
	default:
		return conflictDecision{}, fmt.Errorf("unsupported conflict action %q", decision.Action)
	}
}

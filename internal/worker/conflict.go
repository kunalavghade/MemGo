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

	updated := existing
	updated.Content = decision.Content
	updated.UpdatedAt = r.now()
	_, err = commitChanges(ctx, r.deps.History, r.deps.Matching, history.CommitRequest{
		Changes: []history.ChangeRequest{{
			EventType:       models.EventMemoryUpdated,
			Memory:          updated,
			ExpectedVersion: existing.Version,
			Payload: map[string]any{
				"memory_type": existing.MemoryType,
				"content":     decision.Content,
				"reason":      "conflict_" + decision.Action,
				"source_task": task.ID,
			},
		}},
		CompletesTaskID: task.ID,
	})
	if err != nil {
		return fmt.Errorf("saving resolved memory %s: %w", existing.ID, err)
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

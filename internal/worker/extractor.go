package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kunalavghade/MemGo/internal/history"
	"github.com/kunalavghade/MemGo/internal/matching"
	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
	"github.com/kunalavghade/MemGo/llmcpp"
)

const (
	defaultMaxExtractedFacts = 20
	extractionSystemPrompt   = "Extract durable facts about the user or project as a JSON array of objects with keys memory_type (profile|preference|skill|semantic|episodic), content (string), and importance (0..1). Return only JSON."
)

type LLMCompleter interface {
	Complete(ctx context.Context, messages []llmcpp.ChatMessage) (string, error)
}

type ExtractorDeps struct {
	Completer LLMCompleter
	Metadata  storage.MetadataStore
	History   *history.Service
	Matching  *matching.Service
	MaxFacts  int
}

type Extractor struct {
	deps ExtractorDeps
	now  func() time.Time
}

func NewExtractor(deps ExtractorDeps) *Extractor {
	if deps.MaxFacts <= 0 {
		deps.MaxFacts = defaultMaxExtractedFacts
	}
	return &Extractor{
		deps: deps,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

type extractedFact struct {
	MemoryType string  `json:"memory_type"`
	Content    string  `json:"content"`
	Importance float64 `json:"importance"`
}

func (e *Extractor) HandleTask(ctx context.Context, task models.Task) error {
	tenantID, _ := task.Payload["tenant_id"].(string)
	text, _ := task.Payload["text"].(string)
	if tenantID == "" || strings.TrimSpace(text) == "" {
		return fmt.Errorf("invalid extraction payload for task %s: %w", task.ID, models.ErrNonRetryable)
	}
	if e.deps.Completer == nil {
		return fmt.Errorf("extraction completer not configured: %w", models.ErrNonRetryable)
	}
	agentID, _ := task.Payload["agent_id"].(string)
	namespace, _ := task.Payload["namespace"].(string)

	raw, err := e.deps.Completer.Complete(ctx, []llmcpp.ChatMessage{
		{Role: "system", Content: extractionSystemPrompt},
		{Role: "user", Content: text},
	})
	if err != nil {
		return fmt.Errorf("calling extraction llm for task %s: %w", task.ID, err)
	}

	facts, err := parseExtractedFacts(raw, e.deps.MaxFacts)
	if err != nil {
		return fmt.Errorf("parsing extraction output for task %s: %w", task.ID, err)
	}

	for idx, fact := range facts {
		memoryID := deterministicMemoryID(task.ID, idx)
		event, err := e.deps.History.Append(ctx, history.AppendRequest{
			MemoryID:        memoryID,
			TenantID:        tenantID,
			EventType:       models.EventMemoryCreated,
			ExpectedVersion: 0,
			Payload: map[string]any{
				"memory_type": fact.MemoryType,
				"content":     fact.Content,
				"source_task": task.ID,
			},
		})
		if err != nil {
			if errors.Is(err, models.ErrConflict) {
				continue
			}
			return fmt.Errorf("appending extracted memory %s: %w", memoryID, err)
		}

		now := e.now()
		mem := models.Memory{
			ID:          memoryID,
			TenantID:    tenantID,
			AgentID:     agentID,
			Namespace:   namespace,
			MemoryType:  normalizeMemoryType(fact.MemoryType),
			Content:     fact.Content,
			Importance:  clampUnit(fact.Importance),
			Confidence:  1.0,
			Version:     event.Version,
			LastEventID: event.EventID,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if _, err := e.deps.Metadata.Create(ctx, mem); err != nil {
			return fmt.Errorf("creating extracted memory %s: %w", memoryID, err)
		}
		if e.deps.Matching != nil {
			_, err := e.deps.Matching.Enqueue(ctx, models.Task{
				ID:        deterministicTaskID(task.ID, idx),
				QueueName: models.QueueIndexing,
				Payload: map[string]any{
					"tenant_id":   mem.TenantID,
					"memory_id":   mem.ID,
					"memory_type": mem.MemoryType,
					"event_type":  event.EventType,
					"version":     mem.Version,
					"event_id":    event.EventID,
				},
			})
			if err != nil {
				return fmt.Errorf("enqueueing index task for extracted memory %s: %w", memoryID, err)
			}
		}
	}
	return nil
}

func parseExtractedFacts(raw string, maxFacts int) ([]extractedFact, error) {
	cleaned := stripCodeFence(strings.TrimSpace(raw))
	var parsed []extractedFact
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
		return nil, fmt.Errorf("invalid json facts: %w", err)
	}

	facts := make([]extractedFact, 0, min(len(parsed), maxFacts))
	for _, fact := range parsed {
		fact.Content = strings.TrimSpace(fact.Content)
		if fact.Content == "" {
			continue
		}
		facts = append(facts, fact)
		if len(facts) >= maxFacts {
			break
		}
	}
	return facts, nil
}

func stripCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[idx+1:]
	}
	if end := strings.LastIndex(s, "```"); end >= 0 {
		s = s[:end]
	}
	return strings.TrimSpace(s)
}

func normalizeMemoryType(raw string) models.MemoryType {
	switch models.MemoryType(strings.ToLower(strings.TrimSpace(raw))) {
	case models.MemoryTypeProfile:
		return models.MemoryTypeProfile
	case models.MemoryTypePreference:
		return models.MemoryTypePreference
	case models.MemoryTypeSkill:
		return models.MemoryTypeSkill
	case models.MemoryTypeSemantic:
		return models.MemoryTypeSemantic
	default:
		return models.MemoryTypeEpisodic
	}
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func deterministicMemoryID(taskID string, index int) string {
	return hashUUID(fmt.Sprintf("mem:%s:%d", taskID, index))
}

func deterministicTaskID(taskID string, index int) string {
	return hashUUID(fmt.Sprintf("idx:%s:%d", taskID, index))
}

func hashUUID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(sum[:16])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

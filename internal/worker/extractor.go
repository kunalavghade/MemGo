package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
	defaultDedupThreshold    = 0.85
	extractionSystemPrompt   = "Extract durable facts and optional relations as JSON: {\"facts\":[{\"memory_type\":\"profile|preference|skill|semantic|episodic\",\"content\":\"...\",\"importance\":0.8}],\"relations\":[{\"from_index\":0,\"to_index\":1,\"relation_type\":\"RELATED_TO\"}]}. Return only JSON."
)

var validRelationPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

type LLMCompleter interface {
	Complete(ctx context.Context, messages []llmcpp.ChatMessage) (string, error)
}

type ExtractorDeps struct {
	Completer      LLMCompleter
	Metadata       storage.MetadataStore
	Graph          storage.GraphStore
	History        *history.Service
	Matching       *matching.Service
	Embedder       Embedder
	Vector         storage.VectorStore
	VectorPool     VectorPool
	Router         *storage.Router
	DedupThreshold float64
	MaxFacts       int
}

type Extractor struct {
	deps ExtractorDeps
	now  func() time.Time
}

func NewExtractor(deps ExtractorDeps) *Extractor {
	if deps.MaxFacts <= 0 {
		deps.MaxFacts = defaultMaxExtractedFacts
	}
	if deps.DedupThreshold <= 0 {
		deps.DedupThreshold = defaultDedupThreshold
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

type extractedRelation struct {
	FromIndex    int    `json:"from_index"`
	ToIndex      int    `json:"to_index"`
	RelationType string `json:"relation_type"`
}

type extractionBundle struct {
	Facts     []extractedFact     `json:"facts"`
	Relations []extractedRelation `json:"relations"`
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

	facts, relations, err := parseExtractionBundle(raw, e.deps.MaxFacts)
	if err != nil {
		return fmt.Errorf("parsing extraction output for task %s: %w", task.ID, err)
	}

	resolvedIDs := make([]string, len(facts))
	for idx, fact := range facts {
		memType := normalizeMemoryType(fact.MemoryType)
		duplicateID, err := e.findDuplicate(ctx, tenantID, memType, fact.Content)
		if err != nil {
			return fmt.Errorf("checking duplicate for extracted fact %d: %w", idx, err)
		}
		if duplicateID != "" && e.deps.Matching != nil {
			resolvedIDs[idx] = duplicateID
			_, err := e.deps.Matching.Enqueue(ctx, models.Task{
				ID:        hashUUID(fmt.Sprintf("conflict:%s:%d", task.ID, idx)),
				QueueName: models.QueueConflict,
				Payload: map[string]any{
					"tenant_id":         tenantID,
					"memory_id":         duplicateID,
					"candidate_content": fact.Content,
				},
			})
			if err != nil {
				return fmt.Errorf("enqueueing conflict task for duplicate memory %s: %w", duplicateID, err)
			}
			continue
		}

		memoryID := deterministicMemoryID(task.ID, idx)
		resolvedIDs[idx] = memoryID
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

	if e.deps.Graph != nil && len(relations) > 0 {
		edges := make([]models.Edge, 0, len(relations))
		for _, rel := range relations {
			if rel.FromIndex < 0 || rel.FromIndex >= len(resolvedIDs) || rel.ToIndex < 0 || rel.ToIndex >= len(resolvedIDs) {
				continue
			}
			if rel.FromIndex == rel.ToIndex {
				continue
			}
			srcID := resolvedIDs[rel.FromIndex]
			dstID := resolvedIDs[rel.ToIndex]
			relType := strings.ToUpper(strings.TrimSpace(rel.RelationType))
			if srcID == "" || dstID == "" || !validRelationPattern.MatchString(relType) {
				continue
			}
			edges = append(edges, models.Edge{
				MemoryID:        srcID,
				RelatedMemoryID: dstID,
				RelationType:    relType,
			})
		}
		if len(edges) > 0 {
			if err := e.deps.Graph.UpsertEdges(ctx, tenantID, edges); err != nil {
				return fmt.Errorf("upserting extracted edges: %w", err)
			}
		}
	}
	return nil
}

func (e *Extractor) findDuplicate(ctx context.Context, tenantID string, memType models.MemoryType, content string) (string, error) {
	if e.deps.Embedder == nil {
		return "", nil
	}
	profile := storage.Profile{Name: "local-default", Isolation: storage.IsolationSharedFilter}
	if e.deps.Router != nil {
		profile = e.deps.Router.Resolve(tenantID, memType)
	}
	vector := e.deps.Vector
	if e.deps.VectorPool != nil && profile.Name != "" {
		if pooled := e.deps.VectorPool.Vector(profile.Name); pooled != nil {
			vector = pooled
		}
	}
	if vector == nil {
		return "", nil
	}

	vectors, err := e.deps.Embedder.EmbedBatch(ctx, []string{content})
	if err != nil {
		return "", fmt.Errorf("embedding candidate fact: %w", err)
	}
	if len(vectors) != 1 || len(vectors[0]) == 0 {
		return "", nil
	}

	modelID := profile.Vector.EmbeddingModel
	if modelID == "" {
		modelID = e.deps.Embedder.ModelID()
	}
	dims := profile.Vector.Dimensions
	if dims <= 0 {
		dims = e.deps.Embedder.Dimensions()
	}
	metric := profile.Vector.Metric
	if metric == "" {
		metric = storage.MetricCosine
	}

	hits, err := vector.Search(ctx, storage.IndexSpec{
		Profile:    profile.Name,
		TenantID:   tenantID,
		ModelID:    modelID,
		Dimensions: dims,
		Metric:     metric,
		Isolation:  profile.Isolation,
	}, storage.VectorQuery{
		Embedding: vectors[0],
		Limit:     1,
	})
	if err != nil {
		return "", fmt.Errorf("searching for duplicate memory: %w", err)
	}
	if len(hits) == 0 || hits[0].Score < e.deps.DedupThreshold {
		return "", nil
	}
	return hits[0].MemoryID, nil
}

func parseExtractionBundle(raw string, maxFacts int) ([]extractedFact, []extractedRelation, error) {
	cleaned := stripCodeFence(strings.TrimSpace(raw))
	if strings.HasPrefix(cleaned, "[") {
		var parsed []extractedFact
		if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil {
			return nil, nil, fmt.Errorf("invalid json facts: %w", err)
		}
		return filterFacts(parsed, maxFacts), nil, nil
	}
	var bundle extractionBundle
	if err := json.Unmarshal([]byte(cleaned), &bundle); err != nil {
		return nil, nil, fmt.Errorf("invalid json extraction bundle: %w", err)
	}
	return filterFacts(bundle.Facts, maxFacts), bundle.Relations, nil
}

func filterFacts(parsed []extractedFact, maxFacts int) []extractedFact {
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
	return facts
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

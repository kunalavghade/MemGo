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
	duplicateCandidates      = 20
	extractionSystemPrompt   = "Extract durable facts and optional relations as JSON: {\"facts\":[{\"memory_type\":\"profile|preference|skill|semantic|episodic\",\"content\":\"...\",\"importance\":0.8}],\"relations\":[{\"from_index\":0,\"to_index\":1,\"relation_type\":\"RELATED_TO\"}]}. When the text gives a date for something, include that date in the fact. Return only JSON."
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
	req := history.CommitRequest{CompletesTaskID: task.ID}
	for idx, fact := range facts {
		duplicateID, err := e.findDuplicate(ctx, taskOwner(task), normalizeMemoryType(fact.MemoryType), fact.Content)
		if err != nil {
			return fmt.Errorf("checking duplicate for extracted fact %d: %w", idx, err)
		}
		if duplicateID != "" && e.deps.Matching != nil {
			resolvedIDs[idx] = duplicateID
			req.Tasks = append(req.Tasks, models.Task{
				ID:        hashUUID(fmt.Sprintf("conflict:%s:%d", task.ID, idx)),
				QueueName: models.QueueConflict,
				Payload:   e.conflictPayload(task, duplicateID, fact),
			})
			continue
		}
		resolvedIDs[idx] = deterministicMemoryID(task.ID, idx)
		req.Changes = append(req.Changes, e.createRequest(task, resolvedIDs[idx], fact))
	}

	if err := e.linkFacts(ctx, tenantID, resolvedIDs, relations); err != nil {
		return err
	}
	_, err = commitChanges(ctx, e.deps.History, e.deps.Matching, req)
	if errors.Is(err, models.ErrConflict) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("saving extracted facts for task %s: %w", task.ID, err)
	}
	return nil
}

func (e *Extractor) createRequest(task models.Task, memoryID string, fact extractedFact) history.ChangeRequest {
	now := e.now()
	memory := taskOwner(task)
	memory.ID = memoryID
	memory.MemoryType = normalizeMemoryType(fact.MemoryType)
	memory.Content = fact.Content
	memory.Importance = clampUnit(fact.Importance)
	memory.Confidence = 1.0
	memory.CreatedAt = now
	memory.UpdatedAt = now
	payload := memory.Snapshot()
	payload["source_task"] = task.ID
	return history.ChangeRequest{EventType: models.EventMemoryCreated, Memory: memory, Payload: payload}
}

func (e *Extractor) conflictPayload(task models.Task, duplicateID string, fact extractedFact) map[string]any {
	owner := taskOwner(task)
	return map[string]any{
		"tenant_id":         owner.TenantID,
		"agent_id":          owner.AgentID,
		"namespace":         owner.Namespace,
		"session_id":        owner.SessionID,
		"memory_id":         duplicateID,
		"memory_type":       string(normalizeMemoryType(fact.MemoryType)),
		"importance":        clampUnit(fact.Importance),
		"candidate_content": fact.Content,
		"observed_at":       e.now().Format(time.RFC3339),
	}
}

func taskOwner(task models.Task) models.Memory {
	read := func(key string) string {
		value, _ := task.Payload[key].(string)
		return value
	}
	return models.Memory{
		TenantID:  read("tenant_id"),
		AgentID:   read("agent_id"),
		Namespace: read("namespace"),
		SessionID: read("session_id"),
	}
}

func (e *Extractor) linkFacts(ctx context.Context, tenantID string, memoryIDs []string, relations []extractedRelation) error {
	if e.deps.Graph == nil {
		return nil
	}
	edges := make([]models.Edge, 0, len(relations))
	for _, rel := range relations {
		if rel.FromIndex < 0 || rel.FromIndex >= len(memoryIDs) || rel.ToIndex < 0 || rel.ToIndex >= len(memoryIDs) {
			continue
		}
		if rel.FromIndex == rel.ToIndex {
			continue
		}
		relType := strings.ToUpper(strings.TrimSpace(rel.RelationType))
		if !validRelationPattern.MatchString(relType) {
			continue
		}
		edges = append(edges, models.Edge{
			MemoryID:        memoryIDs[rel.FromIndex],
			RelatedMemoryID: memoryIDs[rel.ToIndex],
			RelationType:    relType,
		})
	}
	if len(edges) == 0 {
		return nil
	}
	if err := e.deps.Graph.UpsertEdges(ctx, tenantID, edges); err != nil {
		return fmt.Errorf("upserting extracted edges: %w", err)
	}
	return nil
}

func (e *Extractor) findDuplicate(ctx context.Context, owner models.Memory, memType models.MemoryType, content string) (string, error) {
	tenantID := owner.TenantID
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

	scope := models.SearchScope{AgentID: owner.AgentID, Namespace: owner.Namespace}
	hits, err := vector.Search(ctx, vectorIndexSpec(e.deps.Embedder, profile, tenantID), storage.VectorQuery{
		Embedding: vectors[0],
		Limit:     duplicateCandidates,
		Scope:     scope,
	})
	if err != nil {
		return "", fmt.Errorf("searching for duplicate memory: %w", err)
	}
	return e.closestInScope(ctx, tenantID, scope, hits)
}

func (e *Extractor) closestInScope(ctx context.Context, tenantID string, scope models.SearchScope, hits []models.ScoredHit) (string, error) {
	closeIDs := make([]string, 0, len(hits))
	for _, hit := range hits {
		if hit.Score >= e.deps.DedupThreshold {
			closeIDs = append(closeIDs, hit.MemoryID)
		}
	}
	if len(closeIDs) == 0 {
		return "", nil
	}
	memories, err := e.deps.Metadata.GetByIDs(ctx, tenantID, closeIDs)
	if err != nil {
		return "", fmt.Errorf("loading duplicate candidates: %w", err)
	}
	now := e.now()
	inScope := make(map[string]bool, len(memories))
	for _, memory := range memories {
		inScope[memory.ID] = scope.Matches(memory, now)
	}
	for _, id := range closeIDs {
		if inScope[id] {
			return id, nil
		}
	}
	return "", nil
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

func hashUUID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(sum[:16])
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32]
}

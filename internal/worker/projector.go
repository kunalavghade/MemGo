package worker

import (
	"context"
	"fmt"

	"github.com/kunalavghade/MemGo/internal/models"
	"github.com/kunalavghade/MemGo/internal/storage"
)

type Embedder interface {
	ModelID() string
	Dimensions() int
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
}

type CheckpointStore interface {
	GetCheckpoint(ctx context.Context, profileName string, tenantID string) (int64, error)
	AdvanceCheckpoint(ctx context.Context, profileName string, tenantID string, eventID int64, status string) error
}

type EventReader interface {
	ListSince(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error)
}

type VectorPool interface {
	Vector(profileName string) storage.VectorStore
}

type ProjectorDeps struct {
	Metadata    storage.MetadataStore
	Vector      storage.VectorStore
	VectorPool  VectorPool
	Lexical     storage.LexicalStore
	Graph       storage.GraphStore
	Embedder    Embedder
	Checkpoints CheckpointStore
	Router      *storage.Router
}

type Projector struct {
	deps ProjectorDeps
}

func NewProjector(deps ProjectorDeps) *Projector {
	return &Projector{deps: deps}
}

func (p *Projector) HandleTask(ctx context.Context, task models.Task) error {
	tenantID, _ := task.Payload["tenant_id"].(string)
	memoryID, _ := task.Payload["memory_id"].(string)
	eventID := readInt64(task.Payload, "event_id")
	if tenantID == "" || memoryID == "" || eventID <= 0 {
		return fmt.Errorf("invalid indexing payload for task %s: %w", task.ID, models.ErrNonRetryable)
	}

	rawType, _ := task.Payload["memory_type"].(string)
	if rawType == "" {
		if memType, ok := task.Payload["memory_type"].(models.MemoryType); ok {
			rawType = string(memType)
		}
	}
	eventTypeStr, _ := task.Payload["event_type"].(string)
	if eventTypeStr == "" {
		if evType, ok := task.Payload["event_type"].(models.EventType); ok {
			eventTypeStr = string(evType)
		}
	}
	if eventTypeStr == "" {
		eventTypeStr = string(models.EventMemoryCreated)
	}

	profile := p.resolveProfile(tenantID, models.MemoryType(rawType))
	if p.deps.Checkpoints != nil {
		lastEventID, err := p.deps.Checkpoints.GetCheckpoint(ctx, profile.Name, tenantID)
		if err != nil {
			return fmt.Errorf("reading checkpoint for tenant %s: %w", tenantID, err)
		}
		if eventID <= lastEventID {
			return nil
		}
	}

	eventType := models.EventType(eventTypeStr)
	if eventType == models.EventMemoryDeleted {
		if err := p.deleteFromIndexes(ctx, profile, tenantID, memoryID); err != nil {
			return err
		}
		return p.advance(ctx, profile.Name, tenantID, eventID, "active")
	}

	mem, err := p.deps.Metadata.GetByID(ctx, tenantID, memoryID)
	if err != nil {
		return fmt.Errorf("loading memory %s for projection: %w", memoryID, err)
	}
	if err := p.upsertToIndexes(ctx, profile, mem); err != nil {
		return err
	}
	return p.advance(ctx, profile.Name, tenantID, eventID, "active")
}

func (p *Projector) BackfillTenant(ctx context.Context, events EventReader, tenantID string, profile storage.Profile, batchSize int) (int, error) {
	if tenantID == "" || profile.Name == "" || events == nil {
		return 0, fmt.Errorf("tenant_id, profile name, and event reader are required: %w", models.ErrInvalidInput)
	}
	if batchSize <= 0 {
		batchSize = 100
	}

	var cursor int64
	if p.deps.Checkpoints != nil {
		existing, err := p.deps.Checkpoints.GetCheckpoint(ctx, profile.Name, tenantID)
		if err != nil {
			return 0, fmt.Errorf("reading backfill checkpoint: %w", err)
		}
		cursor = existing
	}

	processed := 0
	for {
		batch, err := events.ListSince(ctx, tenantID, cursor, batchSize)
		if err != nil {
			return processed, fmt.Errorf("listing events for backfill after %d: %w", cursor, err)
		}
		if len(batch) == 0 {
			return processed, nil
		}
		for _, ev := range batch {
			if ev.EventType == models.EventMemoryDeleted {
				if err := p.deleteFromIndexes(ctx, profile, tenantID, ev.MemoryID); err != nil {
					return processed, err
				}
			} else {
				mem, err := p.deps.Metadata.GetByID(ctx, tenantID, ev.MemoryID)
				if err != nil {
					return processed, fmt.Errorf("loading memory %s during backfill: %w", ev.MemoryID, err)
				}
				if err := p.upsertToIndexes(ctx, profile, mem); err != nil {
					return processed, err
				}
			}
			cursor = ev.EventID
			processed++
		}
		if err := p.advance(ctx, profile.Name, tenantID, cursor, "backfilling"); err != nil {
			return processed, err
		}
		if len(batch) < batchSize {
			break
		}
	}
	if err := p.advance(ctx, profile.Name, tenantID, cursor, "active"); err != nil {
		return processed, err
	}
	return processed, nil
}

func (p *Projector) upsertToIndexes(ctx context.Context, profile storage.Profile, mem models.Memory) error {
	if p.deps.Lexical != nil {
		err := p.deps.Lexical.UpsertBatch(ctx, mem.TenantID, []models.LexicalDoc{{
			MemoryID:   mem.ID,
			TenantID:   mem.TenantID,
			MemoryType: mem.MemoryType,
			Version:    mem.Version,
			Content:    mem.Content,
			Metadata:   mem.Metadata,
		}})
		if err != nil {
			return fmt.Errorf("projecting lexical memory %s: %w", mem.ID, err)
		}
	}

	vector := p.vectorStore(profile.Name)
	if vector != nil && p.deps.Embedder != nil {
		vectors, err := p.deps.Embedder.EmbedBatch(ctx, []string{mem.Content})
		if err != nil {
			return fmt.Errorf("embedding memory %s: %w", mem.ID, err)
		}
		if len(vectors) != 1 || len(vectors[0]) == 0 {
			return fmt.Errorf("embedder returned invalid vector for memory %s", mem.ID)
		}
		spec := p.indexSpec(profile, mem.TenantID)
		err = vector.UpsertBatch(ctx, spec, []storage.VectorRecord{{
			MemoryID:   mem.ID,
			TenantID:   mem.TenantID,
			MemoryType: mem.MemoryType,
			Version:    mem.Version,
			Embedding:  vectors[0],
			Metadata:   mem.Metadata,
		}})
		if err != nil {
			return fmt.Errorf("projecting vector memory %s: %w", mem.ID, err)
		}
	}
	return nil
}

func (p *Projector) deleteFromIndexes(ctx context.Context, profile storage.Profile, tenantID string, memoryID string) error {
	if p.deps.Lexical != nil {
		if err := p.deps.Lexical.DeleteBatch(ctx, tenantID, []string{memoryID}); err != nil {
			return fmt.Errorf("deleting lexical memory %s: %w", memoryID, err)
		}
	}
	if vector := p.vectorStore(profile.Name); vector != nil {
		if err := vector.DeleteBatch(ctx, p.indexSpec(profile, tenantID), []string{memoryID}); err != nil {
			return fmt.Errorf("deleting vector memory %s: %w", memoryID, err)
		}
	}
	if p.deps.Graph != nil {
		if err := p.deps.Graph.DeleteMemory(ctx, tenantID, memoryID); err != nil {
			return fmt.Errorf("deleting graph memory %s: %w", memoryID, err)
		}
	}
	return nil
}

func (p *Projector) vectorStore(profileName string) storage.VectorStore {
	if p.deps.VectorPool != nil && profileName != "" {
		if pooled := p.deps.VectorPool.Vector(profileName); pooled != nil {
			return pooled
		}
	}
	return p.deps.Vector
}

func (p *Projector) advance(ctx context.Context, profileName string, tenantID string, eventID int64, status string) error {
	if p.deps.Checkpoints == nil {
		return nil
	}
	return p.deps.Checkpoints.AdvanceCheckpoint(ctx, profileName, tenantID, eventID, status)
}

func (p *Projector) resolveProfile(tenantID string, memoryType models.MemoryType) storage.Profile {
	if p.deps.Router == nil {
		return storage.Profile{
			Name:      "local-default",
			Isolation: storage.IsolationSharedFilter,
		}
	}
	return p.deps.Router.Resolve(tenantID, memoryType)
}

func (p *Projector) indexSpec(profile storage.Profile, tenantID string) storage.IndexSpec {
	modelID := profile.Vector.EmbeddingModel
	dims := profile.Vector.Dimensions
	if p.deps.Embedder != nil {
		if modelID == "" {
			modelID = p.deps.Embedder.ModelID()
		}
		if dims <= 0 {
			dims = p.deps.Embedder.Dimensions()
		}
	}
	metric := profile.Vector.Metric
	if metric == "" {
		metric = storage.MetricCosine
	}
	return storage.IndexSpec{
		Profile:    profile.Name,
		TenantID:   tenantID,
		ModelID:    modelID,
		Dimensions: dims,
		Metric:     metric,
		Isolation:  profile.Isolation,
	}
}

func readInt64(payload map[string]any, key string) int64 {
	raw, ok := payload[key]
	if !ok {
		return 0
	}
	switch v := raw.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	default:
		return 0
	}
}

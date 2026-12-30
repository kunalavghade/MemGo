package storage

import (
	"context"

	"github.com/kunalavghade/MemGo/internal/models"
)

type IsolationMode string

const (
	IsolationSharedFilter        IsolationMode = "shared_filter"
	IsolationCollectionPerTenant IsolationMode = "collection_per_tenant"
	IsolationDBPerTenant         IsolationMode = "db_per_tenant"
)

type DistanceMetric string

const (
	MetricCosine DistanceMetric = "cosine"
	MetricDot    DistanceMetric = "dot"
	MetricL2     DistanceMetric = "l2"
)

type Capabilities struct {
	SupportsHybrid       bool
	SupportsNativeFilter bool
	SupportsBatchUpsert  bool
	SupportsQuantization bool
	NeedsDimensions      bool
	MaxBatchSize         int
	IsolationModes       []IsolationMode
	DistanceMetrics      []DistanceMetric
}

type IndexSpec struct {
	Profile    string
	TenantID   string
	ModelID    string
	Dimensions int
	Metric     DistanceMetric
	Isolation  IsolationMode
}

type VectorRecord struct {
	MemoryID   string
	TenantID   string
	AgentID    string
	Namespace  string
	SessionID  string
	MemoryType models.MemoryType
	Version    int64
	Embedding  []float32
	Metadata   map[string]any
}

type VectorQuery struct {
	Embedding []float32
	Limit     int
	Scope     models.SearchScope
	EfSearch  int
}

type LexicalQuery struct {
	Text  string
	Limit int
	Scope models.SearchScope
}

type VectorStore interface {
	Name() string
	Capabilities() Capabilities
	EnsureIndex(ctx context.Context, spec IndexSpec) error
	UpsertBatch(ctx context.Context, spec IndexSpec, records []VectorRecord) error
	DeleteBatch(ctx context.Context, spec IndexSpec, memoryIDs []string) error
	Search(ctx context.Context, spec IndexSpec, query VectorQuery) ([]models.ScoredHit, error)
	Close() error
}

type LexicalStore interface {
	Name() string
	Capabilities() Capabilities
	UpsertBatch(ctx context.Context, tenantID string, docs []models.LexicalDoc) error
	DeleteBatch(ctx context.Context, tenantID string, memoryIDs []string) error
	Search(ctx context.Context, tenantID string, query LexicalQuery) ([]models.ScoredHit, error)
	Close() error
}

type GraphStore interface {
	Name() string
	Capabilities() Capabilities
	UpsertEdges(ctx context.Context, tenantID string, edges []models.Edge) error
	DeleteMemory(ctx context.Context, tenantID string, memoryID string) error
	Traverse(ctx context.Context, tenantID string, startIDs []string, maxDepth int, limit int) ([]models.ScoredHit, error)
	Close() error
}

type SessionStore interface {
	SessionNeighbors(ctx context.Context, tenantID string, memoryIDs []string) ([]models.Edge, error)
	PreviousInSession(ctx context.Context, memory models.Memory, limit int) ([]models.Memory, error)
}

type MetadataStore interface {
	Create(ctx context.Context, memory models.Memory) (models.Memory, error)
	GetByID(ctx context.Context, tenantID string, memoryID string) (models.Memory, error)
	GetByIDs(ctx context.Context, tenantID string, memoryIDs []string) ([]models.Memory, error)
	Update(ctx context.Context, memory models.Memory) (models.Memory, error)
	Delete(ctx context.Context, tenantID string, memoryID string) error
	FilterIDs(ctx context.Context, tenantID string, filter map[string]any, limit int) ([]string, error)
	ListUnindexed(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]models.HistoryEvent, error)
}

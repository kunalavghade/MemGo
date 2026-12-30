# Pluggable Storage Architecture

MemGo keeps PostgreSQL (`history_events` + `memories`) as the single canonical source of truth while letting users route memory indexes to their preferred database for latency, recall, isolation, or local-run requirements.

## Core Principles

1. **Event-driven projections instead of inline dual-writes.** API writes commit once to PostgreSQL; background workers project committed events into configured indexes idempotently.
2. **Four narrow store interfaces.** Metadata, vector, lexical (BM25/exact), and graph concerns evolve independently.
3. **Capability negotiation.** Drivers declare what they support so the Frontend query planner uses each backend's strengths rather than lowest-common-denominator queries.
4. **Named storage profiles.** Route by `(tenant_id, memory_type)` instead of a single global backend env var.
5. **Embedding model versioning.** Collections and `pgvector` rows are keyed by `(model_id, dim, metric)` so switching between cloud APIs and local `llmcpp/` models never corrupts search.
6. **Build-tag pluggability.** Core binary ships with PostgreSQL built in; external drivers register via Go build tags so unused SDKs stay out of the binary.

## Write & Projection Flow

```mermaid
flowchart LR
    Client["Client / Agent"] --> Frontend["Frontend Service"]
    Frontend -->|"1. Atomic tx"| PG["PostgreSQL (memories + history_events)"]
    Frontend -->|"2. Schedule"| Matching["Matching Service (task_queues + worker wake-up)"]
    Matching --> Worker["Indexer Worker"]
    Worker -->|"3. UpsertBatch (idempotent)"| Stores["Target Profile Stores (Vector / Lexical / Graph)"]
    Worker -->|"4. Advance cursor"| CP["projection_checkpoints"]
```

- Every projection operation carries `(memory_id, version)` and `event_id`.
- Workers ignore stale writes where incoming `version` is lower than the indexed version, making retries and replays safe.
- **Consistency modes** (per request):
  - `eventual` (default): query target profile stores directly for minimum latency.
  - `session` / `strong`: wait until `projection_checkpoints.last_event_id >= required_event_id` (bounded by request timeout) or merge unindexed recent rows from PostgreSQL in the Frontend.

## Store Interfaces & Capability Negotiation

```go
package storage

import "context"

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
    MemoryType string
    Version    int64
    Embedding  []float32
    Metadata   map[string]any
}

type VectorQuery struct {
    Embedding []float32
    Limit     int
    Filter    map[string]any
    EfSearch  int
}

type ScoredHit struct {
    MemoryID string
    Score    float64
    Source   string
}

type VectorStore interface {
    Name() string
    Capabilities() Capabilities
    EnsureIndex(ctx context.Context, spec IndexSpec) error
    UpsertBatch(ctx context.Context, spec IndexSpec, records []VectorRecord) error
    DeleteBatch(ctx context.Context, spec IndexSpec, memoryIDs []string) error
    Search(ctx context.Context, spec IndexSpec, query VectorQuery) ([]ScoredHit, error)
    Close() error
}

type LexicalStore interface {
    Name() string
    Capabilities() Capabilities
    UpsertBatch(ctx context.Context, tenantID string, docs []LexicalDoc) error
    DeleteBatch(ctx context.Context, tenantID string, memoryIDs []string) error
    Search(ctx context.Context, tenantID string, text string, filter map[string]any, limit int) ([]ScoredHit, error)
    Close() error
}

type GraphStore interface {
    Name() string
    Capabilities() Capabilities
    UpsertEdges(ctx context.Context, tenantID string, edges []Edge) error
    DeleteMemory(ctx context.Context, tenantID string, memoryID string) error
    Traverse(ctx context.Context, tenantID string, startIDs []string, maxDepth int, limit int) ([]ScoredHit, error)
    Close() error
}

type MetadataStore interface {
    GetByIDs(ctx context.Context, tenantID string, ids []string) ([]Memory, error)
    FilterIDs(ctx context.Context, tenantID string, filter map[string]any, limit int) ([]string, error)
    ListUnindexed(ctx context.Context, tenantID string, afterEventID int64, limit int) ([]MemoryEvent, error)
}
```

### Supported Backends

| Interface | Default (Built-in) | Pluggable Backends |
| :--- | :--- | :--- |
| `MetadataStore` | PostgreSQL | SQLite (planned for embedded local runs with `llmcpp/`) |
| `VectorStore` | `pgvector` | `Qdrant`, `Milvus`, `ChromaDB`, `Pinecone`, `Weaviate` |
| `LexicalStore` | PostgreSQL `tsvector` | Native sparse/hybrid (Qdrant/Milvus/Weaviate), OpenSearch, Meilisearch |
| `GraphStore` | PostgreSQL `memory_links` | `Neo4j`, `FalkorDB`, `Apache AGE` |

### Query Planner Rules

- `SupportsHybrid == true`: push dense + sparse query down to the backend.
- `SupportsHybrid == false`: scatter to `VectorStore` + `LexicalStore` concurrently via `errgroup`, then fuse with Reciprocal Rank Fusion (RRF).
- `SupportsNativeFilter == false`: over-fetch and post-filter against `MetadataStore`.
- Each store runs with its own timeout budget inside `errgroup`. If a secondary store (for example `GraphStore`) times out, return fused results from the remaining stores with `degraded_stores` populated instead of failing the request.

## Driver Registry & Build Tags

Drivers register factory functions in `internal/storage/registry.go`:

```go
type VectorFactory func(ctx context.Context, cfg map[string]any) (VectorStore, error)

func RegisterVectorDriver(name string, factory VectorFactory)
```

- Built-in drivers (`pgvector`, Postgres `tsvector`, Postgres `memory_links`) compile in by default.
- External drivers live under `internal/storage/vector/<driver>/` and `internal/storage/graph/<driver>/` behind build tags such as `-tags qdrant,chromadb,milvus,neo4j`.
- Out-of-tree backends can be added later over a gRPC driver plugin protocol without recompiling MemGo.

## Named Storage Profiles & Routing

```yaml
storage_profiles:
  local-default:
    vector:
      provider: pgvector
      embedding_model: bge-small-en-v1.5
      dimensions: 384
      metric: cosine
    lexical:
      provider: postgres_tsvector
    graph:
      provider: postgres_links
    isolation: shared_filter

  dev-chroma:
    vector:
      provider: chromadb
      url: http://chromadb:8000
      embedding_model: nomic-embed-text
      dimensions: 768
      metric: cosine
      options:
        batch_size: 256
    lexical:
      provider: postgres_tsvector
    graph:
      provider: postgres_links
    isolation: collection_per_tenant

  high-throughput:
    vector:
      provider: qdrant
      url: http://qdrant:6333
      embedding_model: text-embedding-3-small
      dimensions: 1536
      metric: cosine
      options:
        quantization: int8
        ef_search: 64
        batch_size: 512
    lexical:
      provider: qdrant_sparse
    graph:
      provider: postgres_links
    isolation: collection_per_tenant

  high-recall:
    vector:
      provider: milvus
      url: milvus:19530
      embedding_model: text-embedding-3-large
      dimensions: 3072
      metric: cosine
      options:
        index_type: HNSW
        m: 32
        ef_construction: 256
        ef_search: 128
    lexical:
      provider: milvus_bm25
    graph:
      provider: neo4j
      uri: neo4j://neo4j:7687
    isolation: collection_per_tenant

routing:
  default_profile: local-default
  rules:
    - match:
        memory_type: episodic
        age_days_gt: 90
      profile: local-default
    - match:
        tenant_tier: enterprise
      profile: high-throughput
```

## PostgreSQL Schema (Canonical + Projection Tracking)

```sql
CREATE TABLE memories (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    agent_id UUID,
    namespace TEXT,
    memory_type TEXT NOT NULL,
    content TEXT NOT NULL,
    importance FLOAT,
    confidence FLOAT,
    metadata JSONB,
    version BIGINT NOT NULL DEFAULT 1,
    last_event_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ
);

CREATE TABLE memory_embeddings (
    memory_id UUID NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    model_id TEXT NOT NULL,
    dimensions INT NOT NULL,
    metric TEXT NOT NULL,
    embedding VECTOR,
    version BIGINT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (memory_id, model_id)
);

CREATE TABLE history_events (
    event_id BIGSERIAL PRIMARY KEY,
    memory_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    event_type TEXT NOT NULL,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE task_queues (
    task_id UUID PRIMARY KEY,
    queue_name TEXT NOT NULL,
    status TEXT NOT NULL,
    payload JSONB NOT NULL,
    retry_count INT NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE memory_versions (
    id UUID PRIMARY KEY,
    memory_id UUID NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    old_content TEXT,
    new_content TEXT,
    reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE memory_links (
    tenant_id UUID NOT NULL,
    memory_id UUID NOT NULL,
    related_memory_id UUID NOT NULL,
    relation_type TEXT NOT NULL,
    PRIMARY KEY (tenant_id, memory_id, related_memory_id, relation_type)
);

CREATE TABLE storage_profiles (
    name TEXT PRIMARY KEY,
    config JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE projection_checkpoints (
    profile_name TEXT NOT NULL,
    tenant_id UUID NOT NULL,
    last_event_id BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (profile_name, tenant_id)
);
```

`pgvector` HNSW/IVFFlat indexes require a fixed dimension per index, so create partial expression indexes per `model_id` (casting `embedding::vector(384)`, `embedding::vector(1536)`, etc.) or partition `memory_embeddings` by `model_id`.

## Zero-Downtime Backend Migration

Because `history_events` is canonical, moving a tenant from one profile to another (for example `local-default` → `high-throughput` or `dev-chroma` → `high-recall`) runs as a background Worker workflow:

1. Create a checkpoint row for `(target_profile, tenant_id)` at `last_event_id = 0` with `status = 'backfilling'`.
2. Replay committed events in bounded batches into the target profile's stores (re-embedding only when `embedding_model` or `dimensions` changed).
3. Switch `status = 'dual_projecting'` so new writes update both old and target profiles while optional shadow reads compare recall and latency.
4. Atomically flip the tenant's active profile pointer once `target.last_event_id == old.last_event_id`.
5. Retain the old index briefly for instant rollback, then drop or delete it.

## Multi-Tenant Isolation & GDPR Deletion

- `shared_filter`: lowest cost for many small tenants; delete runs filtered `DeleteBatch`.
- `collection_per_tenant` / `db_per_tenant`: eliminates noisy neighbors and turns GDPR tenant deletion into dropping a collection/namespace plus purging canonical Postgres rows.

## Driver Performance Baseline

- Reuse a single persistent HTTP/gRPC client per driver instance with connection pooling and keep-alive.
- Batch upserts/deletes according to `Capabilities.MaxBatchSize` with bounded concurrency.
- Respect caller `context.Context` deadlines on every network and DB call.
- Pre-size hit slices and avoid copying embedding vectors across layers.

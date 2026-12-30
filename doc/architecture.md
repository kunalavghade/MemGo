# MemGo 🧠 — Open Source AI Memory Platform

[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)
[![Go Version](https://img.shields.io/badge/Go-1.22+-00ADD8?logo=go)](https://go.dev/)
[![Docker](https://img.shields.io/badge/Docker-Ready-2496ED?logo=docker)](https://www.docker.com/)

**MemGo** is a blazing-fast, highly concurrent, open-source AI memory platform designed as reusable infrastructure for AI agents, chatbots, copilots, and autonomous systems. 

Built natively in Go, MemGo utilizes an **event-driven, long-polling architecture inspired by Temporal.io**. It completely removes the need for external message brokers like Kafka, Redis, or RabbitMQ by implementing its own task-routing, state management, and worker polling directly over PostgreSQL.

While MemGo functions completely **out-of-the-box using only PostgreSQL**, its storage engine features a highly extensible, pluggable interface architecture. Users can seamlessly connect external, high-performance **Vector Databases** (like Qdrant, Milvus, or ChromaDB) and **Graph Databases** (like Neo4j) depending on their scale requirements.

---

## 🎯 Vision & Goals

- **Zero Middleware:** No Kafka, no Redis, no RabbitMQ. Bring your own Database (PostgreSQL / pgvector) and MemGo handles the rest.
- **Temporal-Like Concurrency:** Built-in Durable Execution. Background tasks (LLM extraction, vector embedding, reflections) are queued and executed via long-polling workers.
- **Single Binary / Single Image:** One Docker container handles everything. Run `memgo server` to run all roles, or scale independently (e.g., `memgo worker`).
- **High Throughput:** Written in Go to leverage goroutines and fan-out/fan-in patterns for massive parallel retrieval and LLM processing.
- **Pluggable Storage:** Use Postgres for everything out-of-the-box, or plug in dedicated Vector/Graph DBs as your agent workloads scale.

---

## 🏗️ Technical Architecture Deep Dive

MemGo splits routing, state, and execution into distinct containerized services that can scale independently, ensuring heavy LLM extraction tasks never block your primary API.

```text
                 User / AI Agent
                      │ (REST / gRPC)
                      ▼
          ┌───────────────────────┐
          │   Frontend Service    │ (API Gateway, Auth, Routing)
          └───────┬───────┬───────┘
                  │       │
      ┌───────────┘       └───────────┐
      ▼ (Mutate State)                ▼ (Schedule Work)
┌──────────────┐             ┌────────────────┐
│   History    │             │    Matching    │ (Task Queues)
│   Service    │             │    Service     │ (Long Polling)
└──────┬───────┘             └──────┬─────────┘
       │                            │
       ▼                            ▼
┌──────────────┐             ┌────────────────────────────────────────────────────────┐
│  Source of   │             │             Pluggable Storage Layer                    │
│    Truth     │             ├─────────────────┬──────────────────┬───────────────────┤
│ (PostgreSQL) │             │    Vector DB    │  Relational DB   │     Graph DB      │
└──────────────┘             │   (Pluggable)   │    (Default)     │    (Pluggable)    │
                             └──────┬──────────┴────────┬─────────┴─────────┬─────────┘
                                    ▼                    ▼                   ▼
                               ┌──────────┐        ┌────────────┐      ┌───────────┐
                               │  Qdrant  │        │ PostgreSQL │      │   Neo4j   │
                               │  Milvus  │        │ (pgvector) │      │  FalkorDB │
                               │ Pinecone │        └────────────┘      └───────────┘
                               │ ChromaDB │
                               └──────────┘
```

### The 4 Core Subsystems

#### 1. Frontend Service (The Gateway)
The Frontend is a stateless API gateway that serves as the entry point for all client SDKs, Agents, and HTTP/gRPC requests.
*   **Routing & Rate Limiting:** Validates inbound API calls and routes them to the appropriate internal subsystem (History or Matching).
*   **Synchronous Scatter-Gather:** For direct queries (e.g., retrieving memory context), the Frontend bypasses task queues. It uses Go's `errgroup` to query the Vector Store (semantic lookup), Relational Store (metadata filter), and Graph Store (relationship map) simultaneously in parallel, aggregating and reranking them into a cohesive context payload.
*   **Authentication:** Handles API keys, tenant isolation, and RBAC.

#### 2. History Service (Event Sourcing & State)
The History Service is the brain of the durable execution model. Instead of just updating a row in a database when a memory changes, it appends an "Event" to an immutable ledger.
*   **Event Sourcing:** Maintains an append-only log of every state transition (e.g., `MemoryCreated`, `ExtractionStarted`, `ExtractionCompleted`).
*   **Durable State Management:** If a worker crashes mid-extraction, the History service knows exactly where it left off and can instruct a new worker to resume from the last successful event.
*   **Conflict Resolution:** Detects when two concurrent workers attempt to modify the same memory profile and triggers a specialized conflict-resolution workflow using the history event log.

#### 3. Matching Service (Task Routing)
The Matching Service replaces traditional message brokers like Kafka and Redis. It handles task-routing via long-lived gRPC streams over lightweight, indexing-optimized Postgres queue tables.
*   **Postgres-Backed Queues:** Maintains logical Task Queues in PostgreSQL.
*   **Long-Polling:** Workers open a long-lived gRPC connection to the Matching Service, waiting for work using Go channels and `context.Context`.
*   **Synchronous Matching:** *Crucial for low latency.* Every task is saved to Postgres first. If a Worker is already polling when the Frontend submits it, that Worker is woken immediately in memory instead of waiting for its next poll.
*   **Lease Recovery:** A running Worker keeps renewing a lease on its task. If the Worker dies, the lease expires (`MEMGO_TASK_LEASE`) and another Worker picks the task up.

#### 4. Worker Service (The Compute Engine)
Workers handle compute-heavy operations like LLM extraction, generating vector arrays, and scheduling reflection tasks. They contain no state and simply ask the Matching Service for work, execute it, and report the results back to the History Service.
*   **LLM Extraction:** Chunks conversations, calls external LLMs (OpenAI, Ollama, etc.), and extracts durable facts using parallel goroutines.
*   **Embeddings:** Generates vector embeddings for the extracted memories.
*   **Background Cron Jobs (Reflection):** Periodically wakes up via internal timers to run deduplication, decay (forgetting sweeps), and memory summarization sweeps without external cron tools.

---

## 🗄️ Pluggable Storage Layer (Drivers & Profiles)

MemGo treats PostgreSQL (`memories` + `history_events`) as the single canonical source of truth and projects indexes asynchronously via workers—eliminating inline dual-write inconsistencies. Storage is split into four narrow Go interfaces (`MetadataStore`, `VectorStore`, `LexicalStore`, and `GraphStore`) registered through a build-tag-gated driver registry. See [storage-architecture.md](storage-architecture.md) for the full design, Go interfaces, capability negotiation, and zero-downtime migration flow.

### 1. Vector Database Interface (`VectorStore`)
Handles high-dimensional embeddings and ANN search with batch-first writes (`UpsertBatch`, `DeleteBatch`) and `Capabilities()` negotiation (hybrid search, native filtering, quantization, batch limits, isolation modes). Embeddings are versioned by `(model_id, dimensions, metric)` so cloud APIs and local `llmcpp/` models can coexist cleanly.
*   **Default:** `PostgreSQL + pgvector` (`memory_embeddings` table)
*   **Pluggable Options:** `Qdrant`, `Milvus`, `ChromaDB`, `Pinecone`, `Weaviate`

### 2. Lexical Search Interface (`LexicalStore`)
Handles BM25 / exact-match retrieval for IDs, names, and error codes. When a `VectorStore` lacks native hybrid search, the Frontend scatters to both stores and fuses their normalized scores.
*   **Default:** PostgreSQL `tsvector`
*   **Pluggable Options:** Native sparse/hybrid (`Qdrant`, `Milvus`, `Weaviate`), `OpenSearch`, `Meilisearch`

### 3. Graph Database Interface (`GraphStore`)
Tracks semantic structures and dependencies (e.g., `User(A) -> LivesIn -> Pune`). Useful for Knowledge Graphs and Memory Scopes.
*   **Default:** Emulated via PostgreSQL tabular relationships (`memory_links`).
*   **Pluggable Options:** `Neo4j`, `FalkorDB`, `Apache AGE`

### 4. Named Storage Profiles & Routing
Instead of forcing one global backend across every workload, named **storage profiles** route by `(tenant_id, memory_type)` (for example, `local-default` on `pgvector`, `dev-chroma` on `ChromaDB`, `high-throughput` on quantized `Qdrant`, or `high-recall` on `Milvus` + `Neo4j`). Switching a tenant between profiles runs as an event-replay backfill with shadow-read verification and atomic cutover.

---

## 🚀 20-Phase Development Roadmap

### Phase 1: Core Engine & Single Binary Foundation
- [x] Build the single CLI entrypoint (`memgo start --role=all`).
- [x] Implement the **Frontend** API layer (HTTP REST + gRPC `memgo.v1.MemoryService`).
- [x] Implement the **History** service for appending memory events to Postgres.
- [x] Setup Dockerfile and Kubernetes Helm charts for easy multi-role deployment.

### Phase 2: Temporal-Like Task Routing (Matching)
- [x] Build the **Matching** service logic over Postgres.
- [x] Implement long-polling for internal **Workers** using Go channels and `context.Context`.
- [x] Support "Synchronous Matching": save every task first, then instantly wake a worker that is already polling.

### Phase 3: Parallel Memory Extraction (Workers)
- [x] Build the worker execution logic.
- [x] Frontend drops a task into Matching. Workers pick it up concurrently and run LLM extraction (`llmcpp`).
- [x] Retries on failure: Matching service automatically re-queues tasks if an LLM times out.

### Phase 4: Event-Sourced Conflict Resolution
- [x] Detect conflicts via the History event log when concurrent workers attempt to update the same memory.
- [x] Use a specialized worker queue (`QueueConflict`) to resolve conflicts via LLM decision-making (`keep_existing` | `replace` | `merge`). Maintain version history for every update.

### Phase 5: Concurrent Deduplication
- [x] Build pipeline: `New Memory → Vector Search → Duplicate threshold → QueueConflict` inside `Extractor`.

### Phase 6: Memory Ranking
- [x] Calculate dynamic scores based on: `semantic_similarity + importance + confidence + recency + frequency + feedback`.
- [x] Redis/Dragonfly caching layer or in-memory LRU cache (`llm.NewCachedEmbedder`, `MEMGO_EMBEDDING_CACHE_SIZE`).

### Phase 7: Pluggable Storage & Scatter-Gather Retrieval Pipeline
- [x] Build `MetadataStore`, `VectorStore` (`pgvector`, `Qdrant`, `ChromaDB`, `Milvus`, `Pinecone`, `Weaviate`), `LexicalStore`, and `GraphStore` (`postgres_links`, `Neo4j`) Go interfaces with `Capabilities()` negotiation and a build-tag-gated driver registry.
- [x] Replace inline dual-writes with event-driven index projections tracked via `projection_checkpoints` (supporting `eventual` and `session`/`strong` read consistency).
- [x] Add named storage profiles and `(tenant_id, memory_type)` routing with zero-downtime backfill support (`BackfillTenant`).
- [x] Scatter-gather in the Frontend service with per-store timeouts and `degraded_stores` partial responses across Vector, Lexical, and Graph stores.
- [x] Build hybrid score fusion, session-neighbour boosts, cross-encoder reranking (`HTTPReranker`), and context building.

### Phase 8: Background Reflection (Cron Workers)
- [x] Built-in cron-like scheduling in the Worker service (`MEMGO_REFLECTION_INTERVAL`).
- [x] Periodic tasks: TTL sweeps, deduplication (`DeduplicateMemories`), and memory summarization/compression (`action: "compress"`).

### Phase 9: Forgetting Policies
- [x] Background garbage collection sweeps for TTLs (`Reflector.SweepExpired`).
- [x] Explicit "forget" (`DELETE`, MCP `forget_memory`) and access frequency decay.
- [x] Storage quotas (memory count per tenant).

### Phase 10: Knowledge Graph Generation
- [x] Extract entity relationships alongside facts in `Extractor` and persist via `GraphStore.UpsertEdges`.

### Phase 11: Multi-Modal Memory
- [ ] Parallel processing queues for Text, Images, Audio, Video, PDFs, and Code.

### Phase 12: Memory Scopes
- [x] Reader, writer and admin roles, limited to a tenant, agent or namespace.
- [ ] Finer levels: personal, project, team and organization.

### Phase 13: SDKs
- [x] Go SDK (Primary, `pkg/sdk/`)
- [ ] Python, TypeScript, Java, and Rust SDKs connecting via REST (all but Rust done).

### Phase 14 & 15: Providers & Integrations
- [x] **LLMs:** OpenAI, Claude, Gemini, Grok, Ollama, llama.cpp (local via `llmcpp/`), Cohere, HuggingFace.
- [x] **MCP:** `memgo mcp` stdio server.
- [ ] **Frameworks:** LangChain, LangGraph, LlamaIndex, AutoGen and Mastra done; CrewAI and Haystack pending.

### Phase 16: High-Throughput APIs
- [x] Expose REST (for ease of use) and gRPC (`memgo.v1.MemoryService` on `:9090`).

### Phase 17: Dashboard
- [x] Embedded single-binary dashboard at `GET /` (create, search, links, history, live `/metrics`).

### Phase 18: Observability
- [x] Native OpenTelemetry instrumentation in all Go services.
- [x] Prometheus metrics, Grafana dashboard, and OTLP traces for Jaeger.

### Phase 19: Security
- [x] TLS and client certificates for HTTP and gRPC; components meet only in Postgres.
- [x] OIDC/JWT verification, GDPR delete endpoint, and PII masking of new memories.
- [ ] PII masking sweep over memories stored earlier.

### Phase 20: Enterprise Scalability
- [x] Worker autoscaling on queue depth (KEDA).
- [ ] Database sharding, High Availability (HA), and streaming ingestion (Kafka/Redpanda edge adapters).

---

## 🗄️ Database Schema (PostgreSQL Default)

To support the Temporal-like architecture, the default schema includes state, events, and task queues natively.

```sql
-- Final Computed State (Canonical Source of Truth; no hardcoded vector column)
CREATE TABLE memories (
    id UUID PRIMARY KEY,
    tenant_id UUID NOT NULL,
    agent_id UUID,
    namespace TEXT,
    session_id TEXT,
    memory_type TEXT NOT NULL,
    content TEXT NOT NULL,
    importance FLOAT,
    confidence FLOAT,
    metadata JSONB,
    version BIGINT NOT NULL DEFAULT 1,
    last_event_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ,
    access_count BIGINT NOT NULL DEFAULT 0,
    last_accessed_at TIMESTAMPTZ,
    feedback_score FLOAT NOT NULL DEFAULT 0,
    content_tsv TSVECTOR GENERATED ALWAYS AS (to_tsvector('english', content)) STORED
);

-- Optional Local Embeddings (pgvector backend only; versioned per model)
CREATE TABLE memory_embeddings (
    memory_id UUID NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    tenant_id UUID NOT NULL,
    model_id TEXT NOT NULL,
    dimensions INT NOT NULL,
    metric TEXT NOT NULL,
    embedding HALFVEC,
    version BIGINT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (memory_id, model_id)
);

-- The Append-Only Ledger (The "Write" Layer for History Service)
CREATE TABLE history_events (
    event_id BIGSERIAL PRIMARY KEY,
    memory_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    event_type TEXT NOT NULL,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Task Queues (For the Matching Service)
CREATE TABLE task_queues (
    task_id UUID PRIMARY KEY,
    queue_name TEXT NOT NULL,
    status TEXT NOT NULL,
    payload JSONB NOT NULL,
    retry_count INT NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Memory Tracking Versions
CREATE TABLE memory_versions (
    id UUID PRIMARY KEY,
    memory_id UUID NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    version BIGINT NOT NULL,
    old_content TEXT,
    new_content TEXT,
    reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Knowledge Graph relationships (Emulated when Graph DB is off)
CREATE TABLE memory_links (
    tenant_id UUID NOT NULL,
    memory_id UUID NOT NULL,
    related_memory_id UUID NOT NULL,
    relation_type TEXT NOT NULL,
    PRIMARY KEY (tenant_id, memory_id, related_memory_id, relation_type)
);

-- Named Storage Profiles (Per-tenant / per-memory-type backend routing)
CREATE TABLE storage_profiles (
    name TEXT PRIMARY KEY,
    config JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Projection Cursors (Drives idempotent indexing & zero-downtime migrations)
CREATE TABLE projection_checkpoints (
    profile_name TEXT NOT NULL,
    tenant_id UUID NOT NULL,
    last_event_id BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (profile_name, tenant_id)
);
```

---

## 💻 SDK Usage Example (Go)

```go
package main

import (
	"context"
	"log"
	"github.com/yourorg/memgo/pkg/sdk"
)

func main() {
	client := memgo.NewClient(memgo.Options{
		Host: "localhost:8080", // Connects to the Frontend service
	})
	ctx := context.Background()

	// 1. Asynchronous Extraction (Handled by MemGo Workers)
	// Returns instantly. Workers chunk and run parallel LLM extraction.
	taskID, err := client.Memory.ExtractAsync(ctx, "User is switching to Go for better concurrency.")
	if err != nil {
		log.Fatal(err)
	}

	// 2. Scatter-Gather Retrieval (Fast, Synchronous)
	// Uses goroutines to query Relational, Vector, and Graph databases simultaneously.
	results, err := client.Memory.Search(ctx, memgo.SearchQuery{
		Query: "What programming languages does the user prefer?",
		Limit: 5,
	})
	
	log.Printf("Retrieved %d memories in %v", len(results.Items), results.Latency)
}
```

---

## 📦 Containerization & Configuration

MemGo is distributed as a single `memgo:latest` Docker image. You choose what to plug in via basic environment settings.

```yaml
services:
  memgo:
    image: memgo:latest
    command: server start --role=all
    ports:
      - "8080:8080"
    environment:
      # Mandatory Core Database (Acts as Queue + Event Log + Metadata)
      - DATABASE_URL=postgres://user:pass@postgres-db:5432/memgo
      
      # Optional: Plug an external Vector DB (Disables local pgvector)
      # Supported: pgvector | qdrant | milvus | chromadb | pinecone | weaviate
      - VECTOR_STORE_PROVIDER=qdrant
      - QDRANT_URL=http://qdrant:6333
      # - VECTOR_STORE_PROVIDER=chromadb
      # - CHROMADB_URL=http://chromadb:8000
      
      # Optional: Plug an external Graph DB (Disables local postgres table mapping)
      - GRAPH_STORE_PROVIDER=neo4j
      - NEO4J_URI=neo4j://neo4j:7687
```

**Microservices Scale-Out (Kubernetes)**
For enterprise workloads, deploy the same image but scale the worker and frontend independently.
```bash
# Start 3 API Gateways
docker run memgo:latest server start --role=frontend --replicas=3

# Start 10 Workers for heavy LLM processing
docker run memgo:latest server start --role=worker --replicas=10
```

---

## 📁 Repository Structure

```text
memgo/
├── cmd/
│   └── memgo/            # Single CLI entrypoint (start frontend/worker/all)
├── doc/                  # Architecture, API, and design docs (storage-architecture.md)
├── internal/             
│   ├── frontend/         # API, Routing, Auth logic, Scatter-Gather Engine
│   ├── history/          # Event sourcing, DB appending, Versioning
│   ├── matching/         # Task queue management & long-polling channels
│   ├── worker/           # Task execution, LLM extraction, Reflection Crons
│   ├── storage/          # Driver registry & pluggable stores (pgvector, qdrant, milvus, chromadb, neo4j)
│   └── models/           # Domain structs & DB mappings
├── llmcpp/               # Local LLM & embedding runtime (llama.cpp) for local runs
├── pkg/                  
│   └── sdk/              # MemGo Go SDK
├── deployments/
│   ├── docker/           # Single multi-stage Dockerfile
│   └── helm/             # Kubernetes charts
├── go.mod
└── go.sum
```

---

## 🛠️ Recommended Tech Stack

| Layer | Technology |
| :--- | :--- |
| **Language** | Go 1.22+ (Highly recommending Go 1.23+ for built-in interning tools) |
| **API Framework** | gRPC / Go Fiber (REST) |
| **Workers/Queues** | Native Internal Engine via PostgreSQL `SKIP LOCKED` and Go Channels |
| **Primary State DB** | PostgreSQL |
| **Vector DB (Pluggable)** | pgvector (Default) / Qdrant / Milvus / ChromaDB / Pinecone |
| **Graph DB (Pluggable)** | Postgres Table Emulation (Default) / Neo4j / FalkorDB |
| **Cache Layer** | Internal Go LRU Cache / Redis / DragonflyDB |
| **Observability** | OpenTelemetry + Prometheus + Grafana |
| **Deployment** | Docker + Kubernetes |

---

# 🗺️ Complete Engineer Learning Roadmap

To build MemGo, you need to master a specific intersection of systems programming, database internals, and AI infrastructure. Here is the exact topic-by-topic breakdown you need to study, organized by execution phases.

### 📚 Prerequisites
Before starting, you should have a firm grasp of basic Go syntax (pointers, structs, interfaces) and standard SQL database fundamentals.

---

### 🟢 Phase 1: Advanced Go Concurrency & Networking
*Goal: Master Go's runtime primitives to handle parallel execution without memory leaks.*

*   **Concurrency Primitives:**
    *   **Goroutines & Channels:** Unbuffered vs. buffered channels, channel directional semantics, the `select` statement, and closing channels safely.
    *   **Synchronization (`sync` package):** `sync.WaitGroup`, `sync.Mutex` vs. `sync.RWMutex`, `sync.Once`, and atomic operations (`sync/atomic`).
*   **Structured Concurrency (Crucial for MemGo):**
    *   **`golang.org/x/sync/errgroup`:** Learn how to spawn multiple tasks (e.g., fetching from Vector DB and Postgres simultaneously) and cancel all of them if one fails.
    *   **Context Propagation:** Master `context.Context` for cancellation, timeouts (`context.WithTimeout`), and deadlines to prevent LLM calls from hanging forever.
    *   **Fan-Out / Fan-In Pattern:** Learn how to distribute a single large task (chunking a conversation) across multiple worker goroutines, then aggregate the results securely using thread-safe structures.
*   **Memory Optimization (Go 1.23+):**
    *   **The `unique` Package (Interning):** Learn how to use Go 1.23's `unique.Make[T]()` to deduplicate identical strings and values in memory. This is highly useful for storing repetitive memory facts efficiently.
*   **Networking Protocols:**
    *   **gRPC & Protocol Buffers:** Learn how to write `.proto` files, generate Go code, and build unary and streaming gRPC endpoints for internal microservice communication.

---

### 🟢 Phase 2: Distributed Workflows & Event Sourcing
*Goal: Build the Temporal-like routing engine directly inside PostgreSQL.*

*   **Event Sourcing Principles:**
    *   Learn how to design system state using an append-only event log (e.g., `history_events` table) rather than standard inline updates (`UPDATE` statements).
    *   **Idempotency & Replay:** Learn how to ensure that if a worker retries a task, it doesn't duplicate the memory state or rewrite existing historical states.
*   **PostgreSQL as a Message Queue:**
    *   **`SELECT ... FOR UPDATE SKIP LOCKED`:** This is the most critical SQL concept to learn. It allows multiple Go workers to pull tasks from a single Postgres table concurrently without blocking each other.
*   **Long-Polling Design in Go:**
    *   Learn how to hold HTTP or gRPC requests open using `select` loops and channels, allowing the Matching Service to instantly push tasks to idle workers without DB polling overhead.

---

### 🟢 Phase 3: AI Storage Engineering (Vectors & Graphs)
*Goal: Master how high-dimensional data is stored, indexed, and retrieved.*

*   **Vector Mathematics Basics:**
    *   Understand high-dimensional embeddings (e.g., 1536 dimensions for OpenAI).
    *   Learn how similarity search works under the hood: Cosine Similarity vs. Dot Product vs. Euclidean Distance.
*   **PostgreSQL `pgvector` Extension:**
    *   Learn how to install and configure `pgvector`.
    *   **Vector Indexing:** Study the differences between Exact Nearest Neighbor (KNN) and Approximate Nearest Neighbor (ANN). Master setting up **HNSW** and **IVFFlat** indexes in Postgres.
*   **Pluggable Interfaces in Go:**
    *   Learn how to use Go `interface{}` to abstract storage layers. Build a `VectorStore` interface so you can swap `pgvector` for external engines like **Qdrant**, **Milvus**, or **ChromaDB** via environment variables.
*   **Knowledge Graphs:**
    *   Learn the basics of Graph structures (Nodes, Edges, Properties).
    *   Learn how to emulate graph traversals in SQL (recursive CTEs) or use an external graph engine like **Neo4j** (learning Cypher query language).

---

### 🟢 Phase 4: AI Context Extraction & Processing
*Goal: Bridge your Go infrastructure with Large Language Models safely.*

*   **Structured LLM Outputs:**
    *   Learn how to force LLMs to return strict JSON data payloads using Native Function Calling (Tools) or libraries like **Instructor (Go)**. This ensures your Go structs can Unmarshal the extracted facts reliably.
*   **RAG (Retrieval-Augmented Generation) Pipelines:**
    *   **Chunking Strategies:** Learn how to properly tokenize and chunk long conversations before passing them to the embedding model.
    *   **Scatter-Gather Retrieval:** Practice executing parallel queries to metadata and vector stores, then combining the results.
*   **Reranking (Cross-Encoders):**
    *   Learn how to take raw Vector DB results and pass them through a lightweight Reranker model (like Cohere Rerank or BGE-Reranker) to sort memories by actual relevance before returning them to the prompt context.
*   **Conflict & Deduplication Logic:**
    *   Study logic algorithms for semantic compression. How do you instruct an LLM to decide if a new memory ("User prefers Go") updates, conflicts with, or duplicates an old memory ("User wants to learn Golang")?

---

### 🟢 Phase 5: Cloud-Native Packaging & Observability
*Goal: Prepare MemGo for production deployment and open-source distribution.*

*   **Single-Binary Multiplexing:**
    *   Learn the **`spf13/cobra`** package to create a CLI that can start different roles from the same binary (e.g., `memgo start --role=worker`).
*   **Dockerization:**
    *   Learn how to write **Multi-Stage Dockerfiles** for Go. Since Go compiles to a static binary, you can build it in a heavy container and move it to a tiny `scratch` or `alpine` container (resulting in a <20MB image).
*   **Observability (OpenTelemetry):**
    *   Learn how to instrument your Go code using the OpenTelemetry SDK (`go.opentelemetry.io/otel`).
    *   Practice passing trace spans across contexts so you can track a request's lifecycle from the Frontend API, into the Database, over to the Worker, and out to the LLM API.

---

## 🤝 Contributing
Contributions are welcome! Please read our [Contributing Guidelines](CONTRIBUTING.md) to get started.

## 📄 License
This project is licensed under the Apache 2.0 License - see the [LICENSE](LICENSE) file for details.
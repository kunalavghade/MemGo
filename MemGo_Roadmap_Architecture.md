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
*   **Synchronous Matching:** *Crucial for low latency.* If a Worker is actively polling the Matching service at the exact moment the Frontend submits a new task, the task is handed directly to the Worker in memory—bypassing the database write entirely.

#### 4. Worker Service (The Compute Engine)
Workers handle compute-heavy operations like LLM extraction, generating vector arrays, and scheduling reflection tasks. They contain no state and simply ask the Matching Service for work, execute it, and report the results back to the History Service.
*   **LLM Extraction:** Chunks conversations, calls external LLMs (OpenAI, Ollama, etc.), and extracts durable facts using parallel goroutines.
*   **Embeddings:** Generates vector embeddings for the extracted memories.
*   **Background Cron Jobs (Reflection):** Periodically wakes up via internal timers to run deduplication, decay (forgetting sweeps), and memory summarization sweeps without external cron tools.

---

## 🗄️ Pluggable Storage Layer (Drivers Interface)

MemGo abstracts storage through clean Go interfaces (`interfaces.go`). If you don't configure external engines, MemGo defaults to using **PostgreSQL** for relational state, **pgvector** for semantic search, and structured JSONB tables for lightweight entity tracking.

### 1. Vector Database Interface (`VectorStore`)
Handles high-dimensional embeddings. When an external provider is enabled, writes are mirrored to both the relational source of truth and the Vector DB. Retrieval requests query the external Vector DB directly.
*   **Default:** `PostgreSQL + pgvector`
*   **Pluggable Options:** `Qdrant`, `Milvus`, `ChromaDB`, `Pinecone`, `Weaviate`

### 2. Graph Database Interface (`GraphStore`)
Tracks semantic structures and dependencies (e.g., `User(A) -> LivesIn -> Pune`). Useful for Knowledge Graphs and Memory Scopes.
*   **Default:** Emulated via PostgreSQL tabular relationships (`memory_links`).
*   **Pluggable Options:** `Neo4j`, `FalkorDB`, `Apache AGE`

---

## 🚀 20-Phase Development Roadmap

### Phase 1: Core Engine & Single Binary Foundation
- [ ] Build the single CLI entrypoint (`memgo start --role=all`).
- [ ] Implement the **Frontend** API layer (Go Fiber / gRPC).
- [ ] Implement the **History** service for appending memory events to Postgres.
- [ ] Setup Dockerfile and Kubernetes Helm charts for easy multi-role deployment.

### Phase 2: Temporal-Like Task Routing (Matching)
- [ ] Build the **Matching** service logic over Postgres.
- [ ] Implement long-polling for internal **Workers** using Go channels and `context.Context`.
- [ ] Support "Synchronous Matching": pass tasks instantly without hitting the DB queue if a worker is actively polling.

### Phase 3: Parallel Memory Extraction (Workers)
- [ ] Build the worker execution logic.
- [ ] Frontend drops a task into Matching. Workers pick it up concurrently, chunk it, and run LLM extraction in parallel goroutines.
- [ ] Retries on failure: Matching service automatically re-queues tasks if an LLM times out.

### Phase 4: Event-Sourced Conflict Resolution
- [ ] Detect conflicts via the History event log when concurrent workers attempt to update the same memory.
- [ ] Use a specialized worker queue to resolve conflicts via LLM decision-making. Maintain version history for every update.

### Phase 5: Concurrent Deduplication
- [ ] Build pipeline: `New Memory → Vector Search → Concurrent Top-K LLM Comparison (errgroup) → Insert/Update`.

### Phase 6: Memory Ranking
- [ ] Calculate dynamic scores based on: `semantic_similarity + importance + confidence + recency + frequency + feedback`.
- [ ] Redis/Dragonfly caching layer or in-memory LRU cache for instantly retrieving top-ranked memories.

### Phase 7: Pluggable Storage & Scatter-Gather Retrieval Pipeline
- [ ] Build `VectorStore` (`pgvector`, `Qdrant`, `Milvus`, `ChromaDB`, `Pinecone`, `Weaviate`) and `GraphStore` Go interfaces with a driver registry so unused backends stay out of the hot path/binary.
- [ ] Use Go's `errgroup` in the Frontend service to fetch from Relational, Vector, and Graph stores simultaneously.
- [ ] Build cross-encoder reranking and context building.

### Phase 8: Background Reflection (Cron Workers)
- [ ] Built-in cron-like scheduling in the Worker service.
- [ ] Periodic tasks: Merge duplicates, compress memories, generate summaries, and promote short-term to long-term memory.

### Phase 9: Forgetting Policies
- [ ] Background garbage collection sweeps for TTLs.
- [ ] Implement explicit "forget", storage quotas, and access frequency decay.

### Phase 10: Knowledge Graph Generation
- [ ] Concurrently extract entity relationships (e.g., `User -> Likes -> Go`) to build traversable graphs.

### Phase 11: Multi-Modal Memory
- [ ] Parallel processing queues for Text, Images, Audio, Video, PDFs, and Code.

### Phase 12: Memory Scopes
- [ ] Enforce strict RBAC for Personal, Project, Team, Organization, Agent, and Session levels.

### Phase 13: SDKs
- [ ] Go SDK (Primary)
- [ ] Python, TypeScript, Java, and Rust SDKs connecting via gRPC/REST.

### Phase 14 & 15: Providers & Integrations
- [ ] **LLMs:** OpenAI, Claude, Gemini, Grok, Ollama, llama.cpp (local via `llmcpp/`), Llama, Qwen.
- [ ] **Frameworks:** LangChain, LangGraph, LlamaIndex, CrewAI, AutoGen, Haystack, Mastra.

### Phase 16: High-Throughput APIs
- [ ] Expose REST (for ease of use) and gRPC (for high-speed agent-to-agent communication).

### Phase 17: Dashboard
- [ ] Build React / Go Fiber dashboard for Timeline, Graph Explorer, Worker Activity, and Storage Analytics.

### Phase 18: Observability
- [ ] Native OpenTelemetry instrumentation in all Go services.
- [ ] Prometheus metrics, Grafana dashboards, and Jaeger distributed tracing.

### Phase 19: Security
- [ ] Mutual TLS (mTLS) between MemGo components.
- [ ] JWT, OAuth, GDPR delete endpoints, and parallel PII masking sweeps.

### Phase 20: Enterprise Scalability
- [ ] HPA (Horizontal Pod Autoscaling) for workers based on queue depth.
- [ ] Database sharding, High Availability (HA), and streaming ingestion (Kafka/Redpanda edge adapters).

---

## 🗄️ Database Schema (PostgreSQL Default)

To support the Temporal-like architecture, the default schema includes state, events, and task queues natively.

```sql
-- Final Computed State (The "Read" Layer)
CREATE TABLE memories (
    id UUID PRIMARY KEY,
    tenant_id UUID,
    agent_id UUID,
    namespace TEXT,
    memory_type TEXT,
    content TEXT,
    embedding VECTOR(1536), -- pgvector extension
    importance FLOAT,
    confidence FLOAT,
    metadata JSONB,
    created_at TIMESTAMP,
    updated_at TIMESTAMP,
    expires_at TIMESTAMP
);

-- The Append-Only Ledger (The "Write" Layer for History Service)
CREATE TABLE history_events (
    event_id BIGSERIAL PRIMARY KEY,
    memory_id UUID,
    event_type TEXT, -- e.g., 'ExtractionStarted', 'MemoryUpdated'
    payload JSONB,
    timestamp TIMESTAMP
);

-- Task Queues (For the Matching Service)
CREATE TABLE task_queues (
    task_id UUID PRIMARY KEY,
    queue_name TEXT, -- e.g., 'extraction_queue', 'reflection_queue'
    status TEXT,     -- 'PENDING', 'RUNNING'
    payload JSONB,
    retry_count INT DEFAULT 0
);

-- Memory Tracking Versions
CREATE TABLE memory_versions (
    id UUID PRIMARY KEY,
    memory_id UUID,
    old_content TEXT,
    new_content TEXT,
    reason TEXT,
    created_at TIMESTAMP
);

-- Knowledge Graph relationships (Emulated when Graph DB is off)
CREATE TABLE memory_links (
    memory_id UUID,
    related_memory_id UUID,
    relation_type TEXT,
    PRIMARY KEY (memory_id, related_memory_id, relation_type)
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
├── doc/                  # Architecture, API, and design documentation
├── internal/             
│   ├── frontend/         # API, Routing, Auth logic, Scatter-Gather Engine
│   ├── history/          # Event sourcing, DB appending, Versioning
│   ├── matching/         # Task queue management & long-polling channels
│   ├── worker/           # Task execution, LLM extraction, Reflection Crons
│   ├── storage/          # Pluggable Driver Interface (pgvector, qdrant, milvus, chromadb, neo4j)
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
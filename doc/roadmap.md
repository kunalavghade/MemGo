# MemGo 🧠

[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)
[![Go Version](https://img.shields.io/badge/Go-1.22+-00ADD8?logo=go)](https://go.dev/)
[![Docker](https://img.shields.io/badge/Docker-Ready-2496ED?logo=docker)](https://www.docker.com/)

**MemGo** is an open-source, heavily concurrent AI memory platform for agents and autonomous systems. 

Built in Go, MemGo utilizes an **event-driven, long-polling architecture inspired by Temporal.io**. It completely removes the need for external message brokers like Kafka or Redis. MemGo implements its own task-routing, state management, and worker polling directly over PostgreSQL. 

While MemGo functions completely **out-of-the-box using only PostgreSQL**, its storage engine features a highly extensible, pluggable interface architecture. Users can seamlessly connect external, high-performance **Vector Databases** (like Qdrant, Milvus, or ChromaDB) and **Graph Databases** (like Neo4j) depending on their scale requirements.

---

## 🎯 Vision & Goals

- **Zero Middleware:** No Kafka, no Redis, no RabbitMQ. Bring your own Database (PostgreSQL / pgvector) and MemGo handles the rest.
- **Temporal-Like Concurrency:** Built-in Durable Execution. Background tasks (LLM extraction, vector embedding, reflections) are queued and executed via long-polling workers.
- **Single Binary / Single Image:** One Docker container handles everything. Run `memgo server` to run all roles, or scale independently (e.g., `memgo worker`).
- **High Throughput:** Written in Go to leverage goroutines and fan-out/fan-in patterns for massive parallel retrieval and LLM processing.
- **Pluggable Storage:** Use Postgres for everything out-of-the-box, or plug in dedicated Vector/Graph DBs as your agent workloads scale.

---

## 🏗️ Architecture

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

### The 4 Internal Subsystems:
1. **Frontend:** Stateless API gateway. Handles user requests, authenticates, and routes to History/Matching. Executes parallel Scatter-Gather retrieval.
2. **History (Event Sourcing):** Appends every memory change to an event log in Postgres before mutating the final state. Ensures no data is ever lost.
3. **Matching (Task Queues):** Holds in-memory task queues backed by Postgres. Workers use long-polling (gRPC streams) to instantly pick up extraction/reflection tasks.
4. **Worker (Compute):** Executes the heavy lifting. Polls the Matching service, calls LLMs (OpenAI, Ollama, etc.), computes embeddings, and reports success back to the History service.

---

## 🚀 Development Roadmap

### Phase 1: Core Engine & Single Binary Foundation
- [x] Build the single CLI entrypoint (`memgo start --role=all`).
- [x] Implement the **Frontend** API layer (HTTP REST + gRPC `memgo.v1.MemoryService` on `:9090`).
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
- [x] Use a specialized worker queue to resolve conflicts via LLM decision-making (`internal/worker/conflict.go`).

### Phase 5: Memory Types & Scopes
- [x] Isolate memories by Tenant, Agent, Namespace, and Session in search.
- [x] Classify memories: Profile, Preferences, Skills, Semantic, and Episodic.

### Phase 6: Pluggable Storage & Scatter-Gather Retrieval
- [x] Build `VectorStore`, `LexicalStore`, `MetadataStore`, and `GraphStore` Go interfaces with driver registry and profile pool.
- [x] Scatter-gather in the Frontend service across Vector, Lexical, and Graph stores simultaneously with `degraded_stores` fallback.
- [x] Merge, rerank, and return context to the agent in milliseconds (score fusion + session neighbours + weighted signals + `HTTPReranker` wired via `MEMGO_RERANK_*`).

### Phase 7: Background Reflection & Garbage Collection
- [x] Built-in cron-like scheduling in the Worker service (`MEMGO_REFLECTION_INTERVAL`).
- [x] Run deduplication, compression, and TTL forgetting sweeps automatically without external cron tools (`SweepExpired`, `CompressMemories`, and `DeduplicateMemories`).

### Phase 8: SDKs
- [x] **Go SDK** (Native, `pkg/sdk/`).
- [ ] Python, TypeScript, Java and Rust SDKs connecting via REST (all but Rust done).

### Phase 9: Providers & Integrations
- [x] **LLMs:** OpenAI, Claude, Gemini, Grok, Ollama, llama.cpp (local via `llmcpp/`), Cohere, HuggingFace.
- [x] **Vector DBs:** pgvector (Native), Qdrant, Milvus, ChromaDB, Pinecone, Weaviate (Pluggable).
- [ ] **Graph DBs:** Postgres Emulated (Native), Neo4j (Pluggable) done; Apache AGE pending.
- [x] **MCP:** `memgo mcp` stdio server.
- [ ] **Frameworks:** LangChain, LangGraph, LlamaIndex, AutoGen and Mastra done; CrewAI pending.

### Phase 10: Security & Operations
- [x] Roles, OIDC tokens, client certificates, quotas and PII masking ([security.md](security.md)).
- [x] Traces, Grafana dashboard and queue-based autoscaling ([observability.md](observability.md)).

### Not started
- [ ] Images and audio.
- [ ] Sharding, and Kafka/Redpanda ingestion.
- [ ] Finer team and project permissions.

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

## 🗄️ Database Schema (PostgreSQL)

To support the Temporal-like architecture, the default schema includes state, events, and task queues natively.

| Table | Purpose | Core Columns |
| :--- | :--- | :--- |
| **memories** | Final computed state | `id`, `tenant_id`, `content`, `embedding (VECTOR)`, `metadata (JSONB)` |
| **history_events** | Append-only event log | `event_id`, `memory_id`, `event_type`, `payload`, `timestamp` |
| **task_queues** | Backing for Matching Service | `task_id`, `queue_name`, `status`, `payload`, `retry_count` |
| **memory_links** | Knowledge Graph relationships | `memory_id`, `related_memory_id`, `relation_type` |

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
│   ├── frontend/         # API, Routing, Auth logic
│   ├── history/          # Event sourcing, DB appending
│   ├── matching/         # Task queue management & long-polling
│   ├── worker/           # Task execution, LLM extraction, Reflection
│   ├── storage/          # Pluggable Store (pgvector, qdrant, milvus, chromadb, neo4j)
│   └── models/           # Domain structs
├── llmcpp/               # Local LLM & embedding runtime (llama.cpp) for local runs
├── pkg/                  
│   └── sdk/              # MemGo Go SDK
├── deployments/
│   ├── docker/           # Single multi-stage Dockerfile
│   └── helm/             # Kubernetes charts
├── go.mod
└── go.sum
```
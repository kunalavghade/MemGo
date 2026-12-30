<div align="center">

# MemGo

**High-concurrency, event-sourced AI memory infrastructure — built in Go, zero external brokers.**

[![CI](https://github.com/kunalavghade/MemGo/actions/workflows/ci.yml/badge.svg)](https://github.com/kunalavghade/MemGo/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Docker](https://img.shields.io/badge/Docker-Ready-2496ED?logo=docker&logoColor=white)](deployments/docker/Dockerfile)
[![Helm](https://img.shields.io/badge/Helm-Chart-0F1689?logo=helm&logoColor=white)](deployments/helm/memgo)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

[Quickstart](#-quickstart) · [Architecture](#-architecture) · [Benchmarks](#-benchmarks) · [Backends](#-pluggable-backends) · [SDKs](#-sdks) · [Docs](#-documentation)

</div>

---

Most AI memory stacks force you to babysit **Kafka + Redis + Celery + a Vector DB + a Graph DB** before storing your first fact.

**MemGo** replaces all of that middleware with a **single Go binary** and **PostgreSQL**. Inspired by Temporal's architecture, MemGo combines append-only event sourcing, `FOR UPDATE SKIP LOCKED` task queues, crash-safe tasks with instant worker wake-up, and pluggable storage profiles — so you can start on Postgres in 30 seconds and route enterprise tenants to Qdrant, Milvus, ChromaDB, or Neo4j without rewriting a line of agent code.

---

## ✨ Why MemGo?

- **Zero External Brokers** — No Kafka, no Redis, no RabbitMQ. Task routing, retries, scheduling, and event logs run natively over PostgreSQL.
- **Temporal-Style Durability** — Events, memories and follow-up tasks commit in one transaction, and tasks from dead workers are recovered automatically. Append-only `history_events`, optimistic concurrency (`409 Conflict`), idempotent event-driven index projections, and `projection_checkpoints` with `session`/`strong` read consistency.
- **True Pluggability (Build-Tag Slim Binaries)** — Compile in only the backends you ship: `pgvector` (default), `ChromaDB`, `Qdrant`, `Milvus`, and `Neo4j`.
- **Multi-Tenant Profile Routing** — Route by `(tenant_id, memory_type)` using `MEMGO_STORAGE_CONFIG` with per-profile circuit breakers and zero-downtime `memgo backfill`.
- **Local-First AI** — Built-in `llmcpp/` client speaks `/v1/embeddings` and `/v1/chat/completions` for offline **Ollama** or **`llama.cpp`** runs (separate embedding and chat models supported).
- **Hybrid Scatter-Gather Search** — Concurrent Vector + Lexical (`tsvector`) + Graph traversal fused with RRF, weighted by `importance`, `confidence`, and `recency`, plus optional cross-encoder `/v1/rerank` and graceful `degraded_stores` responses.
- **Built-In Dashboard & Observability** — Embedded dark-mode UI at `GET /` (zero Node/React build step), Prometheus `/metrics`, `MEMGO_API_KEY` auth, and per-tenant token-bucket rate limiting.
- **Zero-Dependency SDKs** — Official clients for **Go**, **Python**, and **TypeScript**.

---

## 🏗️ Architecture

```mermaid
flowchart LR
    Client["AI Agent / SDK / UI"] --> Frontend["Frontend Service (HTTP + Scatter-Gather)"]
    Frontend -->|"Atomic Event"| History["History Service"]
    Frontend -->|"Wake Worker"| Matching["Matching Service (SKIP LOCKED)"]
    History --> PG["PostgreSQL (Canonical Source of Truth)"]
    Matching --> Worker["Worker Service (Projector / Extractor / Conflict / Reflector)"]
    Worker -->|"Embeddings / LLM"| LLM["Ollama / llama.cpp / OpenAI-Compatible"]
    Worker -->|"Idempotent Projections"| Stores["Pluggable Storage Pool"]
    Frontend -->|"Concurrent Read + RRF"| Stores
    subgraph Stores["Pluggable Storage Pool"]
        Vector["Vector: pgvector / ChromaDB / Qdrant / Milvus"]
        Lexical["Lexical: PostgreSQL tsvector"]
        Graph["Graph: memory_links / Neo4j"]
    end
```

---

## ⚡ Quickstart

### 1. Zero-infra local run (in-memory)

```bash
make run MODE=memory
```

Open the embedded dashboard at **`http://localhost:8080/`**.

### 2. Full local production-like stack (Postgres + `pgvector` + Ollama)

```bash
POSTGRES_PORT=5433 make compose-up
make llm-up
POSTGRES_PORT=5433 make run-full
```

*(Uses `5433` if port `5432` is already busy locally; omit `POSTGRES_PORT` otherwise.)*

### 3. Verify everything in seconds

```bash
make e2e          # 10-step functional smoke test
make e2e-bench    # concurrent throughput & p50/p95/p99 latency benchmark
make simulate     # multi-tenant concurrent AI agent simulation
```

### 4. Build with only the drivers you need

```bash
go build -o bin/memgo ./cmd/memgo
go build -tags chromadb -o bin/memgo ./cmd/memgo
go build -tags qdrant -o bin/memgo ./cmd/memgo
go build -tags chromadb,qdrant,milvus,neo4j -o bin/memgo ./cmd/memgo
```

---

## 📊 Benchmarks

Measured with `go test -bench=. -benchmem -benchtime=500ms` on **Apple M4 Pro**:

| Benchmark | Latency | Memory / Op | Allocs / Op |
| :--- | :---: | :---: | :---: |
| `FuseRRF` (3×50 hits) | **10.6 µs** | 13.6 KB | 4 |
| `ApplyRankingSignals` (50 items) | **10.1 µs** | 10.9 KB | 1 |
| `SearchHandler` (HTTP scatter-gather, 200 docs) | **88.2 µs** | 63.9 KB | 325 |
| `VectorSearch1000x384` (in-memory exact) | **655 µs** | 41.0 KB | 2 |
| `CosineSimilarity384` | **505 ns** | 0 B | 0 |
| `CosineSimilarity1536` | **3.02 µs** | 0 B | 0 |
| `EnqueuePersist` | **676 ns** | 674 B | 2 |

---

## 🔌 Pluggable Backends

| Layer | Built-in Default | Pluggable Drivers (Build Tag) | Live Container Verified |
| :--- | :--- | :--- | :---: |
| **Canonical DB & Queues** | PostgreSQL (`pgx/v5`) | — | Yes |
| **Vector Store** | `pgvector` (HNSW) | `chromadb`, `qdrant` (`int8`), `milvus`, `pinecone`, `weaviate` | `pgvector`, `chromadb`, `qdrant` |
| **Lexical Store** | PostgreSQL `tsvector` | — | Yes |
| **Graph Store** | PostgreSQL `memory_links` (CTE) | `neo4j` (Query API v2) | `postgres_links`, `neo4j` |
| **Embeddings / LLM** | — | `internal/llm/` (`openai`, `llamacpp`, `ollama`, `gemini`, `cohere`, `huggingface`) | Unit-tested |
| **Reranker** | — | HTTP `/v1/rerank` (Cohere, BGE, vLLM) | Unit-tested |

Zero-downtime profile migration:

```bash
DATABASE_URL=postgres://memgo:memgo_dev_password@localhost:5433/memgo?sslmode=disable \
MEMGO_STORAGE_CONFIG=deployments/docker/storage-profiles.example.json \
  go run -tags chromadb,qdrant ./cmd/memgo backfill --tenant=<tenant-uuid> --profile=high-throughput
```

---

## 🧰 SDKs

All three official SDKs are **zero-dependency** and cover `create`, `get`, `update`, `delete`, `history`, `link`, `extractAsync`, and `search`:

- **Go** — [`pkg/sdk/`](pkg/sdk/client.go)
- **Python** — [`pkg/sdk-python/`](pkg/sdk-python/memgo.py) (`urllib.request`, Python 3.8+)
- **TypeScript** — [`pkg/sdk-ts/`](pkg/sdk-ts/index.ts) (native `fetch`, Node 22+ / Bun / Deno / browser)

```go
client, _ := sdk.NewClient(sdk.Options{
    BaseURL:  "http://localhost:8080",
    TenantID: "00000000-0000-4000-8000-000000000001",
})
created, _ := client.Create(ctx, sdk.CreateRequest{
    MemoryType: sdk.MemoryTypePreference,
    Content:    "Prefers Go concurrency",
})
results, _ := client.Search(ctx, sdk.SearchRequest{
    Query:       "concurrency",
    Limit:       5,
    Consistency: sdk.ConsistencySession,
    MinEventID:  created.EventID,
})
```

---

## 📚 Documentation

| Doc | What's Inside |
| :--- | :--- |
| [doc/architecture.md](doc/architecture.md) | System deep dive, 4 internal subsystems, 20-phase roadmap, learning path |
| [doc/storage-architecture.md](doc/storage-architecture.md) | Event-driven projections, Go store interfaces, capabilities, zero-downtime migrations |
| [doc/api.md](doc/api.md) | Every HTTP endpoint, `curl` examples, Go SDK snippet, and complete env var reference |
| [doc/testing.md](doc/testing.md) | Unit tests, benchmarks, live Postgres/ChromaDB/Qdrant/Neo4j smoke tests, `make run-full` |
| [doc/docker.md](doc/docker.md) | Complete Docker Compose profiles, `llamacpp`/`ollama` auto-pull, auth, and standalone builds |
| [doc/roadmap.md](doc/roadmap.md) | High-level roadmap, schema overview, and deployment summary |

---

## 📁 Repository Layout

```text
memgo/
├── cmd/memgo/            CLI entrypoint (start, backfill) & build-tag driver registration
├── doc/                  Architecture, storage, API, testing & roadmap docs
├── internal/
│   ├── config/           Environment loader & validation
│   ├── frontend/         HTTP API, scatter-gather RRF, reranker, rate limiter, UI & metrics
│   ├── history/          Append-only event sourcing with optimistic concurrency
│   ├── matching/         Durable SKIP LOCKED task queues, worker wake-up & lease recovery
│   ├── models/           Domain structs, queue/event constants & sentinel errors
│   ├── storage/          Interfaces, registry, router, pool, circuit breaker & migrations
│   │   ├── graph/        neo4j driver
│   │   ├── memory/       In-memory dev store & benchmarks
│   │   ├── postgres/     pgx/v5 repositories (pgvector, tsvector, CTE links, SKIP LOCKED)
│   │   └── vector/       chromadb, qdrant & milvus drivers
│   └── worker/           Runner, Projector, Extractor (dedup), ConflictResolver & Reflector
├── llmcpp/               Local llama.cpp / Ollama HTTP client
├── pkg/
│   ├── sdk/              Go SDK
│   ├── sdk-python/       Python SDK
│   └── sdk-ts/           TypeScript SDK
├── scripts/              start.sh, setup-llm.sh, e2e.sh, bench.sh, simulate.sh
├── deployments/
│   ├── docker/           Dockerfile, docker-compose.yml, smoke overlay & sample config
│   └── helm/memgo/       Kubernetes Helm chart (frontend, worker, HPA)
└── Makefile
```

---

## 🚢 Deployment

- **Docker Compose:** `deployments/docker/docker-compose.yml` (`pgvector/pgvector:pg16` + `memgo`)
- **Kubernetes Helm:** `helm install memgo deployments/helm/memgo` (independent `frontend` & `worker` scaling + HPA)
- **CI:** [`.github/workflows/ci.yml`](.github/workflows/ci.yml) runs `gofmt`, `go vet`, `-race` unit tests, live `pgvector` integration tests, Python & TS SDK tests, full driver builds, and `helm lint`.

---

## 🤝 Contributing

Contributions, benchmarks, and new storage drivers are welcome! Run `make fmt && make vet && make test` before opening a PR.

## 📄 License

Licensed under the [Apache 2.0 License](https://opensource.org/licenses/Apache-2.0).

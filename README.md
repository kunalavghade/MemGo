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
- **Hybrid Scatter-Gather Search** — Vector and BM25 keyword scores are fused, then lifted by neighbouring turns of the same session, graph links, `importance`, `confidence`, `recency`, access frequency and user feedback, plus optional cross-encoder `/v1/rerank` and graceful `degraded_stores` responses.
- **Built-In Dashboard & Observability** — Embedded dark-mode UI at `GET /` (zero Node/React build step), Prometheus metrics, OpenTelemetry traces and a ready Grafana dashboard ([docs](doc/observability.md)).
- **Access Control** — API keys or OIDC tokens with reader, writer and admin roles, agent and namespace limits, client certificates, quotas, rate limits and optional PII masking ([docs](doc/security.md)).
- **Agent Framework Adapters** — LangChain and LangGraph, LlamaIndex, AutoGen, Vercel AI SDK and Mastra.
- **MCP Server** — `memgo mcp` gives Claude, Cursor and other MCP clients long-term memory backed by your own database.
- **Small SDKs** — Official clients for **Go**, **Python**, **TypeScript** and **Java**.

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
    Frontend -->|"Concurrent Read + Fusion"| Stores
    subgraph Stores["Pluggable Storage Pool"]
        Vector["Vector: pgvector / ChromaDB / Qdrant / Milvus"]
        Lexical["Lexical: PostgreSQL tsvector"]
        Graph["Graph: memory_links / Neo4j"]
    end
```

---

## ⚡ Quickstart

### Run everything locally

You need Docker, Python 3 and, ideally, [Ollama](https://ollama.com). Without Ollama the script runs it in Docker, which downloads several GB and is slower on a Mac. On Linux it always runs in Docker unless you set `MEMGO_LLM=host`; Ollama must then listen on an address containers can reach, such as `OLLAMA_HOST=0.0.0.0`.

```bash
./memgo.sh start
```

```bash
./memgo.sh test
```

```bash
./memgo.sh benchmark
```

`start` runs Postgres, the API and two workers in Docker, protected by generated keys, with local models. `test` checks the running system end to end and restarts parts of it on purpose. `benchmark` measures speed, whether the right memory is found, and whether a local model answers correctly from it. `./memgo.sh stop` stops everything and keeps your data.

If port 8080 is taken: `MEMGO_PORT=8090 MEMGO_GRPC_PORT=9190 ./memgo.sh start`.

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

### 4. Connect an MCP client

With MemGo running, add this to your MCP client's configuration:

```json
{
  "mcpServers": {
    "memgo": {
      "command": "/path/to/memgo",
      "args": ["mcp", "--url", "http://localhost:8080", "--tenant", "00000000-0000-4000-8000-000000000001"]
    }
  }
}
```

Set `MEMGO_API_KEY` in its environment if the server requires a key. Tools: `save_memory`, `search_memory`, `update_memory`, `forget_memory`, `memory_history`, `rate_memory`.

### 5. Build with only the drivers you need

```bash
go build -o bin/memgo ./cmd/memgo
go build -tags chromadb -o bin/memgo ./cmd/memgo
go build -tags qdrant -o bin/memgo ./cmd/memgo
go build -tags chromadb,qdrant,milvus,neo4j -o bin/memgo ./cmd/memgo
```

---

## 📊 Benchmarks

### Finding the right memory (LoCoMo)

All 10 LoCoMo conversations: 5,882 turns stored one memory each, and 1,982 questions scored by whether the turns that hold the answer come back in the top 10. Every system used the same text, the same `nomic-embed-text` embeddings, the same PostgreSQL and the same Apple M4 Pro.

| System | Recall@10 | MRR | Search p50 | Search p95 |
| :--- | :---: | :---: | :---: | :---: |
| **MemGo, with `session_id`** | **0.805** | **0.569** | **5.0 ms** | **6.7 ms** |
| MemGo, without `session_id` | 0.736 | 0.545 | 5.0 ms | 7.2 ms |
| MemGo before this release | 0.683 | 0.488 | 19.3 ms | 28.3 ms |
| mem0 2.2.1, with the same embedding prompts as MemGo | 0.640 | 0.471 | 15.8 ms | 19.5 ms |
| mem0 2.2.1, default prompts | 0.603 | 0.416 | 16.0 ms | 19.5 ms |

How to read this:

- It measures retrieval, not the quality of final answers. mem0 ran with `infer=False`, so its LLM fact extraction was not used and is not judged here.
- mem0 ran with spaCy keyword search on and its HNSW index off, which was its fastest setup here with identical accuracy.
- Latencies use cached embeddings, one request at a time. MemGo was called over HTTP, mem0 in-process. With live Ollama embeddings MemGo's p50 was 27 ms, most of it spent in the model.
- MemGo's ranking was tuned on conversations 1–5. On the untouched 6–10 it scores 0.796 with sessions and 0.731 without; mem0 scores 0.623.
- mem0 is ahead on the 92 open-domain questions (0.446 against 0.426). Sessions do not help multi-hop questions (0.487 with, 0.498 without).
- Only mem0 was compared. Zep, Letta and others were not tested.

Reproduce it with [`benchmarks/compare_mem0.py`](benchmarks/README.md#compare-with-mem0).

### Components

Measured with `go test -bench=. -benchmem -benchtime=500ms` on **Apple M4 Pro**:

| Benchmark | Latency | Memory / Op | Allocs / Op |
| :--- | :---: | :---: | :---: |
| `ApplyRankingSignals` (50 items) | **13.2 µs** | 13.6 KB | 1 |
| `SearchHandler` (HTTP, in-memory store, 200 docs) | **167 µs** | 110.3 KB | 340 |
| `VectorSearch1000x384` (in-memory exact) | **711 µs** | 41.0 KB | 2 |
| `CosineSimilarity384` | **463 ns** | 0 B | 0 |
| `CosineSimilarity1536` | **2.13 µs** | 0 B | 0 |
| `EnqueuePersist` | **508 ns** | 673 B | 2 |

---

## 🔌 Pluggable Backends

| Layer | Built-in Default | Pluggable Drivers (Build Tag) | Live Container Verified |
| :--- | :--- | :--- | :---: |
| **Canonical DB & Queues** | PostgreSQL (`pgx/v5`) | — | Yes |
| **Vector Store** | `pgvector` (HNSW) | `chromadb`, `qdrant` (`int8`), `milvus`, `pinecone`, `weaviate` | `pgvector`, `chromadb`, `qdrant`, `milvus` |
| **Lexical Store** | PostgreSQL `tsvector` | — | Yes |
| **Graph Store** | PostgreSQL `memory_links` (CTE) | `neo4j` (Query API v2) | `postgres_links`, `neo4j` |
| **Embeddings / LLM** | — | `internal/llm/` (`openai`, `llamacpp`, `ollama`, `gemini`, `cohere`, `huggingface`) | Unit-tested |
| **Reranker** | — | HTTP `/v1/rerank` (Cohere, BGE, vLLM) | Unit-tested |

### Upgrading an existing database

This release rewrites the `memories` and `memory_embeddings` tables on first start. Back up the database, stop every older MemGo process, then start the new version; searches and writes wait until the rewrite ends. Existing embeddings keep working. Older memories have no `session_id`, so they get the faster search and better ranking but not the session boost.

If an older version lost memories in a crash, `memgo repair --tenant=<tenant-uuid>` restores them from the event history and retries failed tasks.

Things to check when upgrading from 0.2: gRPC callers must now send their own API key; a tenant key can no longer name another tenant in the request body; and a malformed `MEMGO_TENANT_API_KEYS` entry stops start-up. Milvus collections could not be created before 0.3, so run `memgo backfill` if you had selected Milvus.

If you use Qdrant, ChromaDB, Milvus, Weaviate or Pinecone, re-index each tenant once after upgrading, so searches for one agent, namespace or session are filtered inside the database. Until then older memories are still found, but one agent's results can be crowded out by others. The server can stay up; every memory is embedded again:

```bash
memgo backfill --tenant=<tenant-uuid> --profile=<profile> --reindex
```

Zero-downtime profile migration:

```bash
DATABASE_URL=postgres://memgo:memgo_dev_password@localhost:5433/memgo?sslmode=disable \
MEMGO_STORAGE_CONFIG=deployments/docker/storage-profiles.example.json \
  go run -tags chromadb,qdrant ./cmd/memgo backfill --tenant=<tenant-uuid> --profile=high-throughput
```

---

## 🧰 SDKs

The Go, Python and TypeScript SDKs have **no dependencies**; Java uses Jackson. They cover `create`, `get`, `update`, `delete`, `history`, `link`, `extractAsync`, `feedback`, `usage`, and `search`.

- **Go** — [`pkg/sdk/`](pkg/sdk/client.go)
- **Python** — [`pkg/sdk-python/`](pkg/sdk-python/README.md) (Python 3.9+, with LangChain, LlamaIndex and AutoGen adapters)
- **TypeScript** — [`pkg/sdk-ts/`](pkg/sdk-ts/README.md) (native `fetch`, with AI SDK and Mastra tools)
- **Java** — [`pkg/sdk-java/`](pkg/sdk-java/README.md) (Java 17+)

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
| [doc/security.md](doc/security.md) | API keys, OIDC tokens, roles, TLS, quotas and PII masking |
| [doc/observability.md](doc/observability.md) | Metrics, traces, Grafana and queue-based scaling |
| [doc/testing.md](doc/testing.md) | Unit tests, benchmarks, live tests for Postgres and every local database, `make run-full` |
| [doc/docker.md](doc/docker.md) | Complete Docker Compose profiles, `llamacpp`/`ollama` auto-pull, auth, and standalone builds |
| [doc/roadmap.md](doc/roadmap.md) | High-level roadmap, schema overview, and deployment summary |

---

## 📁 Repository Layout

```text
memgo/
├── cmd/memgo/            CLI entrypoint (start, backfill, repair, mcp) & build-tag driver registration
├── doc/                  Architecture, storage, API, testing & roadmap docs
├── internal/
│   ├── auth/             API keys, OIDC tokens, roles & scopes
│   ├── config/           Environment loader & validation
│   ├── frontend/         HTTP API, hybrid search, reranker, rate limiter, UI & metrics
│   ├── history/          Append-only event sourcing with optimistic concurrency
│   ├── matching/         Durable SKIP LOCKED task queues, worker wake-up & lease recovery
│   ├── mcp/              Model Context Protocol server over stdio
│   ├── metrics/          Prometheus metrics
│   ├── models/           Domain structs, queue/event constants & sentinel errors
│   ├── redact/           PII masking
│   ├── storage/          Interfaces, registry, router, pool, circuit breaker & migrations
│   │   ├── graph/        neo4j driver
│   │   ├── memory/       In-memory dev store & benchmarks
│   │   ├── postgres/     pgx/v5 repositories (pgvector, tsvector, CTE links, SKIP LOCKED)
│   │   └── vector/       chromadb, qdrant & milvus drivers
│   ├── telemetry/        OpenTelemetry tracing
│   ├── tlsconfig/        TLS & client certificates
│   └── worker/           Runner, Projector, Extractor (dedup), ConflictResolver & Reflector
├── llmcpp/               Local llama.cpp / Ollama HTTP client
├── pkg/
│   ├── sdk/              Go SDK
│   ├── sdk-java/         Java SDK
│   ├── sdk-python/       Python SDK & framework adapters
│   └── sdk-ts/           TypeScript SDK
├── memgo.sh              Start, test and benchmark the whole system locally
├── tests/e2e/            End-to-end tests used by memgo.sh
├── scripts/              start.sh, setup-llm.sh, e2e.sh, bench.sh, simulate.sh
├── deployments/
│   ├── docker/           Dockerfile, docker-compose.yml, smoke overlay & sample config
│   ├── helm/memgo/       Kubernetes Helm chart (frontend, worker, HPA, KEDA)
│   └── observability/    Prometheus config & Grafana dashboard
└── Makefile
```

---

## 🚢 Deployment

- **Docker Compose:** `deployments/docker/docker-compose.yml` (`pgvector/pgvector:pg16` + `memgo`)
- **Kubernetes Helm:** `helm install memgo deployments/helm/memgo` (independent `frontend` & `worker` scaling + HPA)
- **CI:** [`.github/workflows/ci.yml`](.github/workflows/ci.yml) runs `gofmt`, `go vet`, `-race` unit tests, live `pgvector` integration tests, Python, TypeScript & Java SDK tests, `golangci-lint`, full driver builds, and `helm lint`.

---

## 🤝 Contributing

Contributions, benchmarks and new storage drivers are welcome. Start with [CONTRIBUTING.md](CONTRIBUTING.md).

## 📄 License

Licensed under the [Apache 2.0 License](LICENSE).

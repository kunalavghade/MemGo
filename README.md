# MemGo

High-concurrency, event-sourced AI memory platform in Go. Uses PostgreSQL (`history_events`, `memories`, `task_queues` with `FOR UPDATE SKIP LOCKED`, `pgvector`, `tsvector`, and `memory_links`) as the canonical source of truth with zero external broker dependencies, plus build-tag-gated pluggable vector backends (`chromadb`, `qdrant`) and an offline `llama.cpp` client (`llmcpp/`).

## Quickstart

Run locally with the ephemeral in-memory store:

```bash
make run MODE=memory
```

Open the embedded dashboard at `http://localhost:8080/`.

Start with any backend (`memory`, `postgres`, `chromadb`, `qdrant`, `milvus`, `neo4j`) and run the E2E smoke test or benchmark in a second terminal:

```bash
POSTGRES_PORT=5433 make run MODE=postgres
make e2e
make e2e-bench
```

Run with PostgreSQL + `pgvector` via Docker Compose:

```bash
docker compose -f deployments/docker/docker-compose.yml up --build
```

Build with optional pluggable vector drivers:

```bash
go build -o bin/memgo ./cmd/memgo
go build -tags chromadb -o bin/memgo ./cmd/memgo
go build -tags qdrant -o bin/memgo ./cmd/memgo
go build -tags chromadb,qdrant -o bin/memgo ./cmd/memgo
```

Run tests with the race detector:

```bash
go test -race ./...
```

Run live PostgreSQL + `pgvector` integration tests:

```bash
DATABASE_URL=postgres://memgo:memgo_dev_password@localhost:5432/memgo?sslmode=disable \
  go test -tags integration -race -count=1 ./internal/storage/postgres
```

Backfill a tenant into a target storage profile (zero-downtime migration replay):

```bash
DATABASE_URL=postgres://memgo:memgo_dev_password@localhost:5432/memgo?sslmode=disable \
MEMGO_STORAGE_CONFIG=deployments/docker/storage-profiles.example.json \
  go run -tags chromadb,qdrant ./cmd/memgo backfill --tenant=<tenant-uuid> --profile=high-throughput --batch-size=256
```

## Repository Layout

```text
memgo/
├── cmd/memgo/            CLI entrypoint (all, frontend, matching, worker) and driver build tags
├── doc/                  API reference and storage architecture docs
├── internal/
│   ├── config/           Environment config loader and validation
│   ├── frontend/         HTTP gateway, scatter-gather RRF search, Prometheus metrics
│   ├── history/          Append-only event sourcing with optimistic concurrency
│   ├── matching/         In-memory synchronous matching and repository-backed task queues
│   ├── models/           Domain types, queue/event constants, sentinel errors
│   ├── storage/          Interfaces, registry, profile router, JSON config loader, migrations
│   │   ├── memory/       In-memory store for local development and tests
│   │   ├── postgres/     pgx/v5 repositories (pgvector, tsvector, recursive CTE links, SKIP LOCKED)
│   │   └── vector/       Pluggable drivers (chromadb, qdrant)
│   └── worker/           Runner, idempotent event Projector, LLM Extractor
├── llmcpp/               Local llama.cpp HTTP client (/v1/embeddings, /v1/chat/completions)
├── pkg/sdk/              Self-contained Go SDK
└── deployments/docker/   Dockerfile, docker-compose.yml, storage-profiles.example.json
```

## Documentation

- [API & Configuration Reference](doc/api.md)
- [Testing Guide](doc/testing.md)
- [Pluggable Storage Architecture](doc/storage-architecture.md)
- [Architecture Roadmap](MemGo_Roadmap_Architecture.md)
- [Roadmap](MemGo_Roadmap.md)

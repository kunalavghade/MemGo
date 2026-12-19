# Testing Guide

Every layer of MemGo can be tested independently or as a full local production-like stack.

## 1. Unit Tests & Lint (No Docker, No LLM)

```bash
make fmt
make vet
make test
make helm-lint
python3 -m unittest discover -s pkg/sdk-python -v
node --test pkg/sdk-ts/index.test.ts
```

## 2. Go Microbenchmarks

```bash
go test -run='^$' -bench=. -benchmem -benchtime=500ms \
  ./internal/frontend ./internal/matching ./internal/storage/memory
```

## 3. Live PostgreSQL + `pgvector` Integration Tests

If port `5432` is already in use on your machine, override `POSTGRES_PORT=5433`:

```bash
POSTGRES_PORT=5433 make compose-up
DATABASE_URL="postgres://memgo:memgo_dev_password@localhost:5433/memgo?sslmode=disable" \
  make test-integration
make compose-down
```

## 4. Live Multi-Backend Smoke Tests (`ChromaDB`, `Qdrant`, `Neo4j`)

```bash
make smoke-up
make test-smoke
make smoke-down
```

`Milvus` runs when `MILVUS_URL` is set (skipped otherwise).

## 5. Full Local Production-Like Run (Real Postgres + Real Local LLM)

Terminal 1 — start Postgres + pull/start local LLM (`ollama` or `llama-server`):

```bash
POSTGRES_PORT=5433 make compose-up
make llm-up
```

Terminal 2 — start MemGo wired to real Postgres + real Ollama embeddings/chat:

```bash
POSTGRES_PORT=5433 make run-full
```

Open the embedded dashboard at `http://localhost:8080/`.

Defaults for `make run-full` (all overridable):
- `MEMGO_EMBEDDING_URL=http://localhost:11434`
- `MEMGO_EMBEDDING_MODEL=nomic-embed-text`
- `MEMGO_CHAT_MODEL=qwen2.5:1.5b`
- `MEMGO_EMBEDDING_DIMENSIONS=768`
- `MODE=postgres` (also supports `chromadb`, `qdrant`, `milvus`, `neo4j`)

## 6. E2E Smoke Test, Benchmark & Multi-Agent Simulation

Run against any running MemGo server (in-memory or `make run-full`):

```bash
make e2e
make e2e-bench
make simulate
```

Heavier load example:

```bash
CONCURRENCY=32 REQUESTS=1000 make e2e-bench
AGENTS=20 MEMORIES_PER_AGENT=30 make simulate
```

## 7. Verify Real LLM Extraction

With `make run-full` running:

```bash
curl -sS -X POST http://localhost:8080/v1/memories/extract \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"00000000-0000-4000-8000-000000000001","text":"User prefers Go concurrency and lives in Pune."}'
```

Then search for `"Pune"` in the dashboard or via `POST /v1/memories/search`.

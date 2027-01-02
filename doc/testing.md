# Testing Guide

Every MemGo workflow — unit tests, live databases, local LLM inference, benchmarks, and Helm validation — is driven through `make` and Docker Compose profiles.

## Quick Reference

| Goal | Command |
| :--- | :--- |
| Full containerized stack (auto-pulls models, UI on `:8080`) | `POSTGRES_PORT=5433 make stack-up` |
| Run E2E + simulation + benchmark against running stack | `make test-docker` |
| Run all offline checks (vet, Go `-race`, SDKs, Helm) | `make test-all` |
| Check status / tail logs / tear down | `make stack-ps` · `make stack-logs` · `make stack-down` |
| Format, vet, unit tests (Go only) | `make fmt && make vet && make test` |
| Start Postgres + `pgvector` only | `POSTGRES_PORT=5433 make compose-up` |
| Start MemGo + Postgres + optional profile | `POSTGRES_PORT=5433 PROFILE=<name> make compose-profile` |
| Stop all Compose containers | `make compose-down` |
| Live Postgres + `pgvector` integration tests | `DATABASE_URL=... make test-integration` |
| Whole system in Docker with local models | `./memgo.sh test` |
| Speed and accuracy | `./memgo.sh benchmark` |
| Live ChromaDB / Qdrant / Weaviate / Milvus / Neo4j tests | `make smoke-up && make test-smoke && make smoke-down` |
| Run 10-step HTTP E2E check | `make e2e` |
| Run concurrent HTTP benchmark | `make e2e-bench` |
| Run multi-tenant agent simulation | `make simulate` |
| Validate Helm chart & `llama.cpp` pod | `make helm-lint && make helm-template` |

> **Port note:** If `5432` is already used on your machine, pass `POSTGRES_PORT=5433`. Otherwise you can omit `POSTGRES_PORT`.

---

## 1. Docker Compose Profiles

`deployments/docker/docker-compose.yml` always starts **`postgres`** (`pgvector/pgvector:pg16`, with healthcheck) and **`memgo`** (built with `chromadb,qdrant,milvus,neo4j`). The **dashboard UI is embedded in `memgo`** and is always live at **`http://localhost:8080/`** (or `http://localhost:${MEMGO_PORT}/`). Add extra services on demand using `PROFILE`:

| Profile | Extra Containers Started | Default Port(s) |
| :--- | :--- | :--- |
| `ollama` | `ollama/ollama:latest` | `11434` |
| `llamacpp` | `ghcr.io/ggml-org/llama.cpp:server` (mounts `llmcpp/models/`) | `8081` → `8080` |
| `chromadb` | `chromadb/chroma:latest` | `8000` |
| `qdrant` | `qdrant/qdrant:latest` | `6333` |
| `neo4j` | `neo4j:5` | `7474`, `7687` |
| `all` | All of the above | All above |

### Start a Profile

```bash
POSTGRES_PORT=5433 PROFILE=ollama make compose-profile
```

```bash
POSTGRES_PORT=5433 PROFILE=qdrant VECTOR_STORE_PROVIDER=qdrant make compose-profile
```

```bash
POSTGRES_PORT=5433 PROFILE=neo4j GRAPH_STORE_PROVIDER=neo4j make compose-profile
```

```bash
POSTGRES_PORT=5433 PROFILE=all make compose-profile
```

### Start With Containerized `llama.cpp`

`llamacpp` auto-downloads the GGUF model from Hugging Face into the named `llamacpp_cache` Docker volume (no manual `curl` or `llmcpp/models/` folder needed):

```bash
POSTGRES_PORT=5433 PROFILE=llamacpp make stack-up
```

### Stop & Clean Up

```bash
make compose-down
```

---

## 2. Full Local Run With Host Ollama

If you prefer running Ollama natively on your machine (faster GPU/Metal on Apple Silicon):

### Terminal 1 — Start Postgres & pull models

```bash
POSTGRES_PORT=5433 make compose-up
make llm-up
```

`make llm-up` starts `ollama serve` if needed and pulls `nomic-embed-text` (768 dims) and `qwen2.5:1.5b`.

### Terminal 2 — Start MemGo

```bash
POSTGRES_PORT=5433 make run-full
```

Open the dashboard at **`http://localhost:8080/`**.

Default env vars used by `make run-full` (all overridable):

| Variable | Default |
| :--- | :--- |
| `MODE` | `postgres` (also supports `chromadb`, `qdrant`, `milvus`, `neo4j`) |
| `MEMGO_EMBEDDING_URL` | `http://localhost:11434` |
| `MEMGO_EMBEDDING_MODEL` | `nomic-embed-text` |
| `MEMGO_CHAT_MODEL` | `qwen2.5:1.5b` |
| `MEMGO_EMBEDDING_DIMENSIONS` | `768` |

---

## 3. E2E Checks, Benchmarks & Simulation

Run these in a second terminal against **any** running MemGo server (`make run MODE=memory`, `make run-full`, or `make compose-profile`):

```bash
make e2e
make e2e-bench
make simulate
```

| Target | What It Tests | Useful Overrides |
| :--- | :--- | :--- |
| `make e2e` | `/healthz`, `/readyz`, CRUD, `409` conflict, `/links`, `/search` with `session` consistency, `/history`, `DELETE` + `404`, `/metrics` | `BASE_URL`, `MEMGO_API_KEY` |
| `make e2e-bench` | Concurrent `POST`, `GET`, and `POST /search` throughput (`rps`) and `p50`/`p95`/`p99` latency; cleans up its rows | `CONCURRENCY=32 REQUESTS=1000` |
| `make simulate` | Parallel multi-tenant agents verifying isolation, graph links, conflicts, and history; prints `errors=0` summary | `AGENTS=20 MEMORIES_PER_AGENT=30` |

### Test Real LLM Extraction

When running with Ollama or `llama.cpp` configured:

```bash
curl -sS -X POST http://localhost:8080/v1/memories/extract \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"00000000-0000-4000-8000-000000000001","text":"User prefers Go concurrency and lives in Pune."}'
```

You can also trigger extraction directly from the **Extract Memories (LLM)** card in `http://localhost:8080/`.

---

## 4. Database Integration & Smoke Tests

### PostgreSQL + `pgvector`

Tests idempotent migrations, CRUD, TTL expiry queries, HNSW index creation, `tsvector`, recursive CTE traversal, and concurrent `FOR UPDATE SKIP LOCKED` claims:

```bash
POSTGRES_PORT=5433 make compose-up
DATABASE_URL="postgres://memgo:memgo_dev_password@localhost:5433/memgo?sslmode=disable" \
  make test-integration
make compose-down
```

### ChromaDB, Qdrant, Weaviate, Milvus & Neo4j

CI runs these on every pull request, one job per database. To run one locally, name it with `DB`; without `DB` all five start, which downloads about 1.1 GB:

```bash
make smoke-up DB=qdrant
make test-smoke DB=qdrant
make smoke-down
```

`make smoke-down` also deletes the test data. Image versions are pinned in `deployments/docker/docker-compose.smoke.yml`.

Every vector driver must pass the same checks in `internal/storage/storagetest`: ranking and scores for each distance, metadata and agent filters, vectors written by older versions, updates, deletes, large batches and tenant separation. Pinecone has no local server, so it is only tested against a fake one.

---

## 5. Fast Local Checks (No Docker Required)

```bash
make fmt
make vet
make test
PYTHONPATH=pkg/sdk-python python3 -m unittest discover -s pkg/sdk-python/tests -v
node --test pkg/sdk-ts/*.test.ts
make test-java
```

Run Go CPU/allocation microbenchmarks:

```bash
go test -run='^$' -bench=. -benchmem -benchtime=500ms \
  ./internal/frontend ./internal/matching ./internal/storage/memory
```

---

## 6. Helm Chart Verification

Lint the chart and render manifests with the optional `llama.cpp` pod and worker HPA enabled:

```bash
make helm-lint
make helm-template
```

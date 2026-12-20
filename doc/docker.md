# Running MemGo With Docker

Everything in MemGo runs cleanly in containers via `deployments/docker/docker-compose.yml`. The **dashboard UI** is embedded in the `memgo` container and is always live at **`http://localhost:8080/`** (or `http://localhost:${MEMGO_PORT}/`).

> **Port conflict?** If `5432` is already used on your machine, prefix commands with `POSTGRES_PORT=5433`.

---

## 1. Fastest Start (Postgres + `pgvector` + Ollama + Auto-Pull Models)

```bash
POSTGRES_PORT=5433 make stack-up
```

This starts:
- `postgres` (`pgvector/pgvector:pg16`, waits until healthy)
- `ollama` (with persistent `ollama_data` volume)
- `ollama-init` (one-shot container that pulls `nomic-embed-text` + `qwen2.5:1.5b` automatically)
- `memgo` (built with all drivers: `chromadb,qdrant,milvus,neo4j,pinecone,weaviate`)

Open **`http://localhost:8080/`**, then run the full test suite against the running stack:

```bash
make test-docker
```

---

## 2. All Compose Profiles

| Profile | Command | Extra Service(s) | Port(s) |
| :--- | :--- | :--- | :--- |
| `ollama` (default) | `POSTGRES_PORT=5433 make stack-up` | `ollama`, `ollama-init` | `11434` |
| `llamacpp` | `POSTGRES_PORT=5433 PROFILE=llamacpp make stack-up` | `ghcr.io/ggml-org/llama.cpp:server` (auto-downloads GGUF via `-hf`) | `8081` |
| `chromadb` | `POSTGRES_PORT=5433 PROFILE=chromadb VECTOR_STORE_PROVIDER=chromadb make compose-profile` | `chromadb/chroma:latest` | `8000` |
| `qdrant` | `POSTGRES_PORT=5433 PROFILE=qdrant VECTOR_STORE_PROVIDER=qdrant make compose-profile` | `qdrant/qdrant:latest` | `6333` |
| `neo4j` | `POSTGRES_PORT=5433 PROFILE=neo4j GRAPH_STORE_PROVIDER=neo4j make compose-profile` | `neo4j:5` | `7474`, `7687` |
| `all` | `POSTGRES_PORT=5433 PROFILE=all make compose-profile` | All of the above | All above |

---

## 3. Switching Embedding Providers

Pass env vars directly to Compose or `make`:

```bash
POSTGRES_PORT=5433 \
MEMGO_EMBEDDING_PROVIDER=gemini \
MEMGO_EMBEDDING_MODEL=text-embedding-004 \
MEMGO_EMBEDDING_DIMENSIONS=768 \
MEMGO_EMBEDDING_API_KEY=<your-key> \
make compose-profile
```

Supported `MEMGO_EMBEDDING_PROVIDER` values: `ollama`, `llamacpp`, `openai`, `gemini`, `cohere`, `huggingface`.

---

## 4. Security & Rate Limiting in Docker

```bash
POSTGRES_PORT=5433 \
MEMGO_API_KEY=admin-secret \
MEMGO_TENANT_API_KEYS=tenant-a:key-a,tenant-b:key-b \
MEMGO_RATE_LIMIT_RPS=50 \
make stack-up
```

`/healthz`, `/readyz`, `/metrics`, and `GET /` remain open for probes and UI loading; `/v1/*` enforces the keys (`401` on bad/missing key, `403` on tenant mismatch, `429` over rate limit).

---

## 5. Run Standalone Image (Slim or Full)

Build only what you need with `BUILD_TAGS`:

```bash
docker build -f deployments/docker/Dockerfile -t memgo:slim .
docker build -f deployments/docker/Dockerfile --build-arg BUILD_TAGS=chromadb,qdrant -t memgo:cq .
docker build -f deployments/docker/Dockerfile --build-arg BUILD_TAGS=chromadb,qdrant,milvus,neo4j,pinecone,weaviate -t memgo:all .
```

Run an in-memory container (zero Postgres):

```bash
docker run --rm -p 8080:8080 memgo:slim start --role=all
```

Run a one-off `backfill` migration inside the Compose network:

```bash
docker compose -f deployments/docker/docker-compose.yml run --rm memgo \
  backfill --tenant=<tenant-uuid> --profile=high-throughput --batch-size=256
```

---

## 6. Inspect & Clean Up

```bash
make stack-ps
make stack-logs
make stack-down
```

To also wipe persistent Postgres & Ollama volumes:

```bash
docker compose -f deployments/docker/docker-compose.yml --profile all down -v
```

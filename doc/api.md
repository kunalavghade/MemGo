# MemGo HTTP API & Configuration Reference

## Endpoints

All memory endpoints scope data by tenant via `X-Tenant-ID` header (or `tenant_id` field in `POST` request bodies). Every response echoes `X-Request-ID`.

| Method | Path | Purpose |
| :--- | :--- | :--- |
| `GET` | `/healthz` | Liveness check (`{"status":"ok"}`) |
| `GET` | `/readyz` | Readiness check, `503` when Postgres is unreachable |
| `GET` | `/metrics` | Prometheus text exposition (`0.0.4`) |
| `POST` | `/v1/memories` | Append `MemoryCreated`, persist row, enqueue projection (`201 Created`) |
| `GET` | `/v1/memories/{id}` | Fetch canonical memory (`200 OK` / `404 Not Found`) |
| `GET` | `/v1/memories/{id}/history` | List append-only event log for a memory (`200 OK`) |
| `POST` | `/v1/memories/{id}/links` | Add a knowledge-graph edge from a memory (`201 Created`) |
| `PATCH` | `/v1/memories/{id}` | Optimistic update requiring `expected_version` (`200 OK` / `409 Conflict`) |
| `DELETE` | `/v1/memories/{id}` | Append `MemoryDeleted`, delete row, enqueue delete projection (`200 OK`) |
| `POST` | `/v1/memories/{id}/feedback` | Record whether a memory was helpful, which moves its ranking (`200 OK`) |
| `GET` | `/v1/tenants/{tenant_id}/usage` | Stored memories and the quota (`200 OK`) |
| `DELETE` | `/v1/tenants/{tenant_id}` | GDPR wipe of all memories, events, links, and checkpoints for a tenant (`200 OK`) |
| `POST` | `/v1/memories/extract` | Enqueue async LLM extraction task (`202 Accepted`) |
| `POST` | `/v1/memories/search` | Hybrid vector, keyword, session and graph search (`200 OK`) |

### Create

```bash
curl -sS -X POST http://localhost:8080/v1/memories \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"00000000-0000-4000-8000-000000000001","memory_type":"preference","content":"Prefers Go concurrency"}'
```

Optional fields: `session_id` (the conversation it came from), `agent_id`, `namespace`, `metadata`, `importance`, `confidence` and `expires_at` (RFC 3339). Send `session_id` and create turns in order when you can: neighbouring turns improve each other's recall. Expired memories are never returned by search.

Send `occurred_at` (RFC 3339, in the speaker's own time zone) when the text was said at a known time. Words like "yesterday", "last month" or "two weeks ago" are then saved with their real date, so `I moved yesterday` becomes `I moved yesterday (7 May 2023)`. The time itself is kept in `metadata.occurred_at`. `POST /v1/memories/extract` accepts it too. English only.

### Update

```bash
curl -sS -X PATCH http://localhost:8080/v1/memories/<memory-id> \
  -H 'X-Tenant-ID: 00000000-0000-4000-8000-000000000001' \
  -H 'Content-Type: application/json' \
  -d '{"expected_version":1,"content":"Prefers Go channels"}'
```

### Search

Supports `consistency: "eventual" | "session" | "strong"` with optional `min_event_id`. If the tenant's projection checkpoint lags past `MEMGO_STORE_TIMEOUT` or a store times out, results still return with `degraded_stores` populated.

```bash
curl -sS -X POST http://localhost:8080/v1/memories/search \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"00000000-0000-4000-8000-000000000001","query":"channels","limit":5,"consistency":"session","min_event_id":1}'
```

`memory_type`, `agent_id`, `namespace`, `session_id` and `filter` (exact metadata match) limit results to matching memories.

If the embedding model is slower than `MEMGO_QUERY_EMBED_TIMEOUT`, search answers from keywords and lists `embedder` in `degraded_stores`. The embedding keeps loading in the background, so a cold model recovers.

### Feedback

```bash
curl -sS -X POST http://localhost:8080/v1/memories/<memory-id>/feedback \
  -H 'X-Tenant-ID: 00000000-0000-4000-8000-000000000001' \
  -H 'Content-Type: application/json' \
  -d '{"helpful":true}'
```

### Async Extraction

Requires `MEMGO_EMBEDDING_URL` and `MEMGO_EMBEDDING_MODEL` pointing at a `llama-server` (or OpenAI-compatible) endpoint.

```bash
curl -sS -X POST http://localhost:8080/v1/memories/extract \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"00000000-0000-4000-8000-000000000001","text":"User prefers Go and lives in Pune."}'
```

## Go SDK (`pkg/sdk`)

```go
client, err := sdk.NewClient(sdk.Options{
    BaseURL:  "http://localhost:8080",
    TenantID: "00000000-0000-4000-8000-000000000001",
})
if err != nil {
    log.Fatal(err)
}
defer client.Close()

created, err := client.Create(ctx, sdk.CreateRequest{
    MemoryType: sdk.MemoryTypePreference,
    Content:    "Prefers Go concurrency",
})
results, err := client.Search(ctx, sdk.SearchRequest{
    Query:       "concurrency",
    Limit:       5,
    Consistency: sdk.ConsistencySession,
    MinEventID:  created.EventID,
})
```

## Environment Variables

| Variable | Default | Notes |
| :--- | :--- | :--- |
| `MEMGO_ROLE` | `all` | `all`, `frontend`, `matching`, `worker` |
| `MEMGO_HTTP_ADDR` | `:8080` | HTTP listen address |
| `MEMGO_GRPC_ADDR` | `:9090` | Reserved gRPC listen address |
| `MEMGO_API_KEY` | empty | When set, protects `/v1/*` via `Authorization: Bearer` or `X-API-Key` |
| `MEMGO_TENANT_API_KEYS` | empty | Per-tenant key bindings `tenantA:keyA,tenantB:keyB:reader` (`403` on tenant mismatch) |
| `MEMGO_OIDC_ISSUER`, `MEMGO_OIDC_AUDIENCE` | empty | Accept JWTs from this issuer for this audience. See [security.md](security.md) for claim settings |
| `MEMGO_TLS_CERT_FILE`, `MEMGO_TLS_KEY_FILE` | empty | Serve HTTPS and gRPC over TLS |
| `MEMGO_TLS_CLIENT_CA_FILE` | empty | Require a client certificate from this authority |
| `MEMGO_MEMORY_QUOTA` | `0` | Memories each tenant may store, `0` for no limit (`507` when full) |
| `MEMGO_TENANT_MEMORY_QUOTAS` | empty | Per-tenant limits `tenantA:50000,tenantB:1000` |
| `MEMGO_MASK_PII` | `false` | Mask personal data before storing |
| `MEMGO_METRICS_ADDR` | empty | Extra address for `/metrics` and `/healthz`, for workers |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | empty | Export traces over OTLP/HTTP |
| `DATABASE_URL` | empty | Enables PostgreSQL; falls back to in-memory store when empty |
| `VECTOR_STORE_PROVIDER` | `pgvector` (when DB set) | `pgvector`, `chromadb` (`-tags chromadb`), `qdrant` (`-tags qdrant`) |
| `CHROMADB_URL` | empty | Required when `VECTOR_STORE_PROVIDER=chromadb` |
| `CHROMADB_TENANT` | `default_tenant` | ChromaDB tenant |
| `CHROMADB_DATABASE` | `default_database` | ChromaDB database |
| `CHROMADB_API_KEY` | empty | Optional Bearer token |
| `QDRANT_URL` | empty | Required when `VECTOR_STORE_PROVIDER=qdrant` |
| `QDRANT_API_KEY` | empty | Optional `api-key` header |
| `QDRANT_QUANTIZATION` | empty | Set `int8` for scalar quantization |
| `MILVUS_URL` | empty | Required when `VECTOR_STORE_PROVIDER=milvus` (`-tags milvus`) |
| `MILVUS_TOKEN` | empty | Optional Bearer token |
| `PINECONE_URL` | empty | Required when `VECTOR_STORE_PROVIDER=pinecone` (`-tags pinecone`) |
| `PINECONE_API_KEY` | empty | Optional `Api-Key` header |
| `WEAVIATE_URL` | empty | Required when `VECTOR_STORE_PROVIDER=weaviate` (`-tags weaviate`) |
| `WEAVIATE_API_KEY` | empty | Optional Bearer token |
| `WEAVIATE_CLASS` | `MemGoMemory` | Weaviate class name |
| `GRAPH_STORE_PROVIDER` | `postgres_links` (when DB set) | `postgres_links`, `neo4j` (`-tags neo4j`) |
| `NEO4J_URL` | empty | Required when `GRAPH_STORE_PROVIDER=neo4j` |
| `NEO4J_DATABASE` | `neo4j` | Neo4j database name |
| `NEO4J_USER` | empty | Neo4j Basic Auth username |
| `NEO4J_PASSWORD` | empty | Neo4j Basic Auth password |
| `MEMGO_EMBEDDING_PROVIDER` | `openai` | `openai`, `llamacpp`, `ollama`, `gemini`, `cohere`, `huggingface` |
| `MEMGO_EMBEDDING_URL` | empty | Enables embedding provider (optional for `gemini`/`cohere`/`huggingface`/`ollama` defaults) |
| `MEMGO_EMBEDDING_MODEL` | empty | Required when `MEMGO_EMBEDDING_URL` or `MEMGO_EMBEDDING_PROVIDER` is set |
| `MEMGO_CHAT_URL` | `MEMGO_EMBEDDING_URL` | Optional separate base URL for chat extraction & conflict resolution (e.g. `http://llamacpp-chat:8080`) |
| `MEMGO_CHAT_MODEL` | `MEMGO_EMBEDDING_MODEL` | Optional separate model for `/extract` and conflict resolution |
| `MEMGO_EMBEDDING_DIMENSIONS` | `0` | Expected vector dimension (strict check when `> 0`) |
| `MEMGO_EMBEDDING_API_KEY` | empty | Optional Bearer token |
| `MEMGO_RERANK_URL` | empty | Enables cross-encoder reranking via `/v1/rerank` (Cohere/BGE/vLLM) |
| `MEMGO_RERANK_MODEL` | empty | Optional reranker model name |
| `MEMGO_RERANK_API_KEY` | empty | Optional Bearer token |
| `MEMGO_STORAGE_CONFIG` | empty | Path to JSON storage profile config (see `deployments/docker/storage-profiles.example.json`) |
| `MEMGO_DEFAULT_PROFILE` | `local-default` | Default storage profile name |
| `MEMGO_REQUEST_TIMEOUT` | `10s` | Per-request timeout |
| `MEMGO_STORE_TIMEOUT` | `250ms` | Per-store scatter-gather and checkpoint wait timeout |
| `MEMGO_QUERY_EMBED_TIMEOUT` | `2s` | How long search waits for the query embedding before using keywords only (at most `MEMGO_REQUEST_TIMEOUT`) |
| `MEMGO_CONTEXT_TURNS` | `2` | Earlier turns of a session blended into each embedding (`0`–`10`, `0` disables) |
| `MEMGO_VECTOR_INDEX_MIN_ROWS` | `50000` | Build the `pgvector` HNSW index once this many embeddings exist (needs `MEMGO_EMBEDDING_DIMENSIONS`) |
| `MEMGO_SHUTDOWN_TIMEOUT` | `15s` | Graceful HTTP shutdown timeout |
| `MEMGO_POLL_TIMEOUT` | `30s` | Worker long-poll timeout |
| `MEMGO_TASK_LEASE` | `1m` | How long a task may go without renewal before another worker takes it over (minimum `5s`) |
| `MEMGO_TASK_RECHECK_INTERVAL` | `500ms` | How often a worker looks for tasks created by other processes |
| `MEMGO_TASK_RETENTION` | `168h` | How long completed tasks are kept (`0` keeps them forever) |
| `MEMGO_REFLECTION_INTERVAL` | `5m` | Periodic TTL sweep interval (negative rejected) |
| `MEMGO_WORKER_CONCURRENCY` | `8` | Max concurrent tasks per worker |
| `MEMGO_MAX_BATCH_SIZE` | `256` | Default batch size |
| `MEMGO_MAX_RETRIES` | `3` | Max retry attempts per task |
| `MEMGO_RATE_LIMIT_RPS` | `0` | Per-tenant requests/sec limit on `/v1/*` (`0` disables) |
| `MEMGO_MAX_BODY_BYTES` | `1048576` | HTTP JSON body limit (1 MiB) |

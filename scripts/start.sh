#!/usr/bin/env bash
set -euo pipefail

MODE="${1:-memory}"
HTTP_ADDR="${MEMGO_HTTP_ADDR:-:8080}"
ROLE="${MEMGO_ROLE:-all}"
PG_PORT="${POSTGRES_PORT:-5432}"
DEFAULT_DB="postgres://memgo:memgo_dev_password@localhost:${PG_PORT}/memgo?sslmode=disable"

case "$MODE" in
  memory)
    exec go run ./cmd/memgo start --role="$ROLE" --http-addr="$HTTP_ADDR"
    ;;
  postgres)
    export DATABASE_URL="${DATABASE_URL:-$DEFAULT_DB}"
    exec go run ./cmd/memgo start --role="$ROLE" --http-addr="$HTTP_ADDR"
    ;;
  chromadb)
    export DATABASE_URL="${DATABASE_URL:-$DEFAULT_DB}"
    export VECTOR_STORE_PROVIDER=chromadb
    export CHROMADB_URL="${CHROMADB_URL:-http://localhost:8000}"
    exec go run -tags chromadb ./cmd/memgo start --role="$ROLE" --http-addr="$HTTP_ADDR"
    ;;
  qdrant)
    export DATABASE_URL="${DATABASE_URL:-$DEFAULT_DB}"
    export VECTOR_STORE_PROVIDER=qdrant
    export QDRANT_URL="${QDRANT_URL:-http://localhost:6333}"
    exec go run -tags qdrant ./cmd/memgo start --role="$ROLE" --http-addr="$HTTP_ADDR"
    ;;
  milvus)
    export DATABASE_URL="${DATABASE_URL:-$DEFAULT_DB}"
    export VECTOR_STORE_PROVIDER=milvus
    export MILVUS_URL="${MILVUS_URL:-http://localhost:19530}"
    exec go run -tags milvus ./cmd/memgo start --role="$ROLE" --http-addr="$HTTP_ADDR"
    ;;
  neo4j)
    export DATABASE_URL="${DATABASE_URL:-$DEFAULT_DB}"
    export GRAPH_STORE_PROVIDER=neo4j
    export NEO4J_URL="${NEO4J_URL:-http://localhost:7474}"
    exec go run -tags neo4j ./cmd/memgo start --role="$ROLE" --http-addr="$HTTP_ADDR"
    ;;
  *)
    echo "usage: $0 [memory|postgres|chromadb|qdrant|milvus|neo4j]" >&2
    exit 1
    ;;
esac

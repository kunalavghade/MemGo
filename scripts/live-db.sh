#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE=(docker compose -p memgo-smoke -f "${ROOT_DIR}/deployments/docker/docker-compose.smoke.yml")
ALL_DATABASES=(chromadb qdrant weaviate milvus neo4j)
START_TIMEOUT_SECONDS="${START_TIMEOUT_SECONDS:-180}"

export CHROMADB_URL="${CHROMADB_URL:-http://localhost:${CHROMADB_PORT:-8000}}"
export QDRANT_URL="${QDRANT_URL:-http://localhost:${QDRANT_PORT:-6333}}"
export WEAVIATE_URL="${WEAVIATE_URL:-http://localhost:${WEAVIATE_PORT:-8081}}"
export MILVUS_URL="${MILVUS_URL:-http://localhost:${MILVUS_PORT:-19530}}"
export NEO4J_URL="${NEO4J_URL:-http://localhost:${NEO4J_PORT:-7474}}"
export NEO4J_USER="${NEO4J_USER:-neo4j}"
export NEO4J_PASSWORD="${NEO4J_PASSWORD:-memgo_dev_password}"

usage() {
  echo "usage: $0 up|test|down [${ALL_DATABASES[*]}]" >&2
  exit 2
}

health_url() {
  case "$1" in
    chromadb) echo "${CHROMADB_URL}/api/v2/heartbeat" ;;
    qdrant) echo "${QDRANT_URL}/readyz" ;;
    weaviate) echo "${WEAVIATE_URL}/v1/.well-known/ready" ;;
    milvus) echo "http://localhost:${MILVUS_HEALTH_PORT:-9092}/healthz" ;;
    neo4j) echo "${NEO4J_URL}" ;;
    *) usage ;;
  esac
}

package_path() {
  case "$1" in
    neo4j) echo "./internal/storage/graph/neo4j" ;;
    *) echo "./internal/storage/vector/$1" ;;
  esac
}

wait_until_ready() {
  local url deadline=$((SECONDS + START_TIMEOUT_SECONDS))
  url="$(health_url "$1")"
  until curl -sf -m 5 "${url}" >/dev/null; do
    if ((SECONDS >= deadline)); then
      echo "$1 was not ready after ${START_TIMEOUT_SECONDS}s, its last log lines:" >&2
      "${COMPOSE[@]}" logs --tail 60 "$1" >&2
      return 1
    fi
    sleep 2
  done
  echo "$1 is ready"
}

[[ $# -ge 1 ]] || usage
action="$1"
shift
databases=("$@")
[[ $# -gt 0 ]] || databases=("${ALL_DATABASES[@]}")
for database in "${databases[@]}"; do
  health_url "${database}" >/dev/null
done

case "${action}" in
  up)
    "${COMPOSE[@]}" up -d "${databases[@]}"
    for database in "${databases[@]}"; do wait_until_ready "${database}"; done
    ;;
  test)
    packages=()
    for database in "${databases[@]}"; do packages+=("$(package_path "${database}")"); done
    cd "${ROOT_DIR}"
    go test -tags integration -race -count=1 -v -run Integration "${packages[@]}"
    ;;
  down)
    "${COMPOSE[@]}" down -v
    ;;
  *) usage ;;
esac

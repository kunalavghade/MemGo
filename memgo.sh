#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
STATE_DIR="${ROOT_DIR}/.memgo-local"
ENV_FILE="${STATE_DIR}/env"
COMPOSE_FILE="${ROOT_DIR}/deployments/docker/docker-compose.local.yml"
HOST_OLLAMA="http://localhost:11434"
START_TIMEOUT_SECONDS="${START_TIMEOUT_SECONDS:-120}"

say() { printf '\n\033[1m%s\033[0m\n' "$*"; }
fail() { printf '\033[31m%s\033[0m\n' "$*" >&2; exit 1; }

usage() {
  cat <<'TEXT'
MemGo on your machine, with a real database and local language models.

  ./memgo.sh start            start everything in Docker
  ./memgo.sh test             test the running system end to end
  ./memgo.sh benchmark        measure speed and accuracy, about 5 minutes
  ./memgo.sh benchmark --full use the whole LoCoMo dataset

  ./memgo.sh status | logs | stop
  ./memgo.sh reset            stop and delete all local data

Settings: MEMGO_PORT, MEMGO_GRPC_PORT, MEMGO_CHAT_MODEL, MEMGO_LLM=docker|host
TEXT
}

compose() { docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" "$@"; }
random_hex() { od -An -N16 -tx1 /dev/urandom | tr -d ' \n'; }
new_uuid() { python3 -c 'import uuid; print(uuid.uuid4())'; }
is_up() { curl -sf -m 5 "$1" >/dev/null 2>&1; }

wait_for() {
  local name="$1" url="$2" deadline=$((SECONDS + START_TIMEOUT_SECONDS))
  until is_up "${url}"; do
    ((SECONDS < deadline)) || return 1
    sleep 1
  done
  echo "${name} is ready"
}

require_tools() {
  local tool
  for tool in docker curl python3; do
    command -v "${tool}" >/dev/null || fail "${tool} is required"
  done
  docker info >/dev/null 2>&1 || fail "Docker is not running. Start Docker and try again."
}

save_setting() {
  local key="$1" value="$2" kept
  kept="$(grep -v "^${key}=" "${ENV_FILE}" || true)"
  printf '%s\n%s=%s\n' "${kept}" "${key}" "${value}" | sed '/^$/d' >"${ENV_FILE}"
}

create_settings() {
  [[ -f "${ENV_FILE}" ]] && return
  mkdir -p "${STATE_DIR}"
  (umask 077 && cat >"${ENV_FILE}" <<SETTINGS
LOCAL_POSTGRES_PASSWORD=$(random_hex)
LOCAL_API_KEY=$(random_hex)
LOCAL_TENANT=$(new_uuid)
LOCAL_TENANT_KEY=$(random_hex)
LOCAL_READER_KEY=$(random_hex)
LOCAL_QUOTA_TENANT=$(new_uuid)
LOCAL_EMBED_MODEL=nomic-embed-text
LOCAL_EMBED_DIMENSIONS=768
SETTINGS
  )
}

update_settings() {
  save_setting LOCAL_PORT "${MEMGO_PORT:-8080}"
  save_setting LOCAL_GRPC_PORT "${MEMGO_GRPC_PORT:-9090}"
  save_setting LOCAL_CHAT_MODEL "${MEMGO_CHAT_MODEL:-qwen2.5:1.5b}"
}

load_settings() {
  [[ -f "${ENV_FILE}" ]] || fail "MemGo has not been started yet. Run: ./memgo.sh start"
  set -a
  # shellcheck disable=SC1090
  source "${ENV_FILE}"
  set +a
}

start_models() {
  local llm="${MEMGO_LLM:-}"
  [[ -n "${llm}" || "$(uname)" == "Darwin" ]] || llm=docker
  if [[ "${llm}" != "docker" ]]; then
    if ! is_up "${HOST_OLLAMA}/api/tags" && command -v ollama >/dev/null; then
      echo "Starting Ollama"
      nohup ollama serve >"${STATE_DIR}/ollama.log" 2>&1 &
      wait_for "Ollama" "${HOST_OLLAMA}/api/tags" || fail "Ollama did not start, see ${STATE_DIR}/ollama.log"
    fi
    if is_up "${HOST_OLLAMA}/api/tags"; then
      echo "Using the Ollama on this machine"
      save_setting LOCAL_OLLAMA_URL http://host.docker.internal:11434
      save_setting LOCAL_OLLAMA_HOST_URL "${HOST_OLLAMA}"
      return
    fi
  fi
  echo "Running Ollama in Docker. The first start downloads several GB."
  save_setting LOCAL_OLLAMA_URL http://ollama:11434
  save_setting LOCAL_OLLAMA_HOST_URL "http://localhost:${LOCAL_OLLAMA_PORT:-11435}"
  load_settings
  compose --profile ollama up -d ollama
  wait_for "Ollama" "${LOCAL_OLLAMA_HOST_URL}/api/tags" || fail "Ollama did not start"
}

pull_model() {
  local model="$1"
  if curl -sf "${LOCAL_OLLAMA_HOST_URL}/api/show" -d "{\"model\":\"${model}\"}" >/dev/null; then
    echo "${model} is installed"
    return
  fi
  echo "Downloading ${model}"
  curl -sf "${LOCAL_OLLAMA_HOST_URL}/api/pull" -d "{\"model\":\"${model}\",\"stream\":false}" | grep -q success ||
    fail "Could not download ${model}"
}

start() {
  require_tools
  create_settings
  update_settings
  load_settings
  local base_url="http://localhost:${LOCAL_PORT}"
  if is_up "${base_url}/healthz" && [[ -z "$(compose ps -q --status running api)" ]]; then
    fail "Port ${LOCAL_PORT} is already in use. Try: MEMGO_PORT=8090 MEMGO_GRPC_PORT=9190 ./memgo.sh start"
  fi

  say "1/3 Language models"
  start_models
  load_settings
  pull_model "${LOCAL_EMBED_MODEL}"
  pull_model "${LOCAL_CHAT_MODEL}"

  say "2/3 Building MemGo"
  compose build --quiet api

  say "3/3 Starting Postgres, the API and two workers"
  compose up -d --remove-orphans
  if ! wait_for "MemGo" "${base_url}/readyz"; then
    compose logs --tail 40 api >&2
    fail "MemGo did not become ready"
  fi

  say "MemGo is running"
  cat <<TEXT
Dashboard  ${base_url}
gRPC       localhost:${LOCAL_GRPC_PORT}
Tenant     ${LOCAL_TENANT}
API keys   ${ENV_FILE}

Next: ./memgo.sh test
TEXT
}

ensure_running() {
  if [[ -f "${ENV_FILE}" ]]; then
    load_settings
    is_up "http://localhost:${LOCAL_PORT}/readyz" && return
  fi
  start
  load_settings
}

run_tests() {
  ensure_running
  say "Testing MemGo end to end"
  MEMGO_COMPOSE_FILE="${COMPOSE_FILE}" MEMGO_ENV_FILE="${ENV_FILE}" \
    PYTHONPATH="${ROOT_DIR}/pkg/sdk-python" \
    python3 "${ROOT_DIR}/tests/e2e/run.py" "$@"
}

run_benchmark() {
  ensure_running
  say "Measuring speed and accuracy"
  [[ -f "${ROOT_DIR}/benchmarks/data/locomo10.json" ]] ||
    python3 "${ROOT_DIR}/benchmarks/download.py" --dataset locomo
  MEMGO_API_KEY="${LOCAL_API_KEY}" OLLAMA_URL="${LOCAL_OLLAMA_HOST_URL}" \
    python3 "${ROOT_DIR}/benchmarks/benchmark.py" --base-url "http://localhost:${LOCAL_PORT}" "$@"
}

reset() {
  load_settings
  read -r -p "This deletes every memory in the local database. Type yes to continue: " answer
  [[ "${answer}" == "yes" ]] || fail "Nothing was deleted"
  compose --profile ollama down -v
  rm -f "${ENV_FILE}"
}

command="${1:-help}"
[[ $# -eq 0 ]] || shift
case "${command}" in
  start) start ;;
  test) run_tests "$@" ;;
  benchmark | bench) run_benchmark "$@" ;;
  status) load_settings && compose ps ;;
  logs) load_settings && compose logs -f --tail 100 ;;
  stop) load_settings && compose --profile ollama stop ;;
  reset) reset ;;
  help | -h | --help) usage ;;
  *) usage >&2 && exit 2 ;;
esac

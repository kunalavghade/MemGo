#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"
TENANT_ID="${TENANT_ID:-00000000-0000-4000-8000-000000000001}"
AUTH_ARGS=()
if [[ -n "${MEMGO_API_KEY:-}" ]]; then
  AUTH_ARGS=(-H "Authorization: Bearer ${MEMGO_API_KEY}")
fi

json_field() {
  python3 -c '
import json, sys
val = json.load(sys.stdin)
for key in sys.argv[1].split("."):
    val = val[key]
print(len(val) if isinstance(val, list) else val)
' "$1"
}

echo "1. healthz & readyz"
curl -sf "${BASE_URL}/healthz" | grep -q '"ok"'
curl -sf "${BASE_URL}/readyz" | grep -q '"ready"'

echo "2. create memories"
CREATE1=$(curl -sf -X POST "${BASE_URL}/v1/memories" \
  "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H 'Content-Type: application/json' \
  -d "{\"tenant_id\":\"${TENANT_ID}\",\"memory_type\":\"preference\",\"content\":\"Prefers Go concurrency\",\"importance\":0.9,\"confidence\":0.95}")
MEM1_ID=$(printf '%s' "$CREATE1" | json_field "memory.id")

CREATE2=$(curl -sf -X POST "${BASE_URL}/v1/memories" \
  "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H 'Content-Type: application/json' \
  -d "{\"tenant_id\":\"${TENANT_ID}\",\"memory_type\":\"semantic\",\"content\":\"Uses channels and goroutines\"}")
MEM2_ID=$(printf '%s' "$CREATE2" | json_field "memory.id")

echo "3. get memory"
GOT_CONTENT=$(curl -sf "${BASE_URL}/v1/memories/${MEM1_ID}" "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}" | json_field "content")
[[ "$GOT_CONTENT" == "Prefers Go concurrency" ]]

echo "4. patch memory (v1 -> v2)"
PATCH=$(curl -sf -X PATCH "${BASE_URL}/v1/memories/${MEM1_ID}" \
  "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}" -H 'Content-Type: application/json' \
  -d '{"expected_version":1,"content":"Prefers Go channels"}')
VERSION=$(printf '%s' "$PATCH" | json_field "memory.version")
EVENT_ID=$(printf '%s' "$PATCH" | json_field "event_id")
[[ "$VERSION" == "2" ]]

echo "5. stale patch returns 409"
STALE_STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "${BASE_URL}/v1/memories/${MEM1_ID}" \
  "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}" -H 'Content-Type: application/json' \
  -d '{"expected_version":1,"content":"stale"}')
[[ "$STALE_STATUS" == "409" ]]

echo "6. add graph link"
curl -sf -X POST "${BASE_URL}/v1/memories/${MEM1_ID}/links" \
  "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}" -H 'Content-Type: application/json' \
  -d "{\"related_memory_id\":\"${MEM2_ID}\",\"relation_type\":\"RELATED_TO\"}" | grep -q "$MEM2_ID"

echo "7. search with session consistency"
SEARCH=$(curl -sf -X POST "${BASE_URL}/v1/memories/search" \
  "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H 'Content-Type: application/json' \
  -d "{\"tenant_id\":\"${TENANT_ID}\",\"query\":\"channels\",\"limit\":5,\"consistency\":\"session\",\"min_event_id\":${EVENT_ID}}")
ITEM_COUNT=$(printf '%s' "$SEARCH" | json_field "items")
[[ "$ITEM_COUNT" -ge 1 ]]

echo "8. check history"
HIST_COUNT=$(curl -sf "${BASE_URL}/v1/memories/${MEM1_ID}/history" "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}" | json_field "events")
[[ "$HIST_COUNT" == "2" ]]

echo "9. delete & verify 404"
curl -sf -X DELETE "${BASE_URL}/v1/memories/${MEM1_ID}" "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}" > /dev/null
curl -sf -X DELETE "${BASE_URL}/v1/memories/${MEM2_ID}" "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}" > /dev/null
DEL_STATUS=$(curl -s -o /dev/null -w "%{http_code}" "${BASE_URL}/v1/memories/${MEM1_ID}" "${AUTH_ARGS[@]+"${AUTH_ARGS[@]}"}" -H "X-Tenant-ID: ${TENANT_ID}")
[[ "$DEL_STATUS" == "404" ]]

echo "10. check metrics"
curl -sf "${BASE_URL}/metrics" | grep -q '^memgo_http_requests_total'

echo "E2E passed against ${BASE_URL} (tenant=${TENANT_ID}, search_items=${ITEM_COUNT}, history_events=${HIST_COUNT})"

#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"
AGENTS="${AGENTS:-6}"
MEMORIES_PER_AGENT="${MEMORIES_PER_AGENT:-15}"

python3 - "$BASE_URL" "$AGENTS" "$MEMORIES_PER_AGENT" <<'PYEOF'
import concurrent.futures
import json
import os
import random
import statistics
import sys
import time
import urllib.error
import urllib.request
import uuid

base_url = sys.argv[1].rstrip("/")
agents = int(sys.argv[2])
per_agent = int(sys.argv[3])
api_key = os.environ.get("MEMGO_API_KEY", "").strip()

topics = [
    ("preference", "prefers Go concurrency with channels"),
    ("skill", "builds distributed systems on Kubernetes"),
    ("semantic", "PostgreSQL pgvector powers HNSW similarity search"),
    ("profile", "staff backend engineer focused on reliability"),
    ("episodic", "debugged high tail latency during traffic spike"),
]
relations = ["RELATED_TO", "USES", "PREFERS"]

def call(method, path, tenant_id, body=None, expected=(200, 201)):
    headers = {"X-Tenant-ID": tenant_id}
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"
    data = None
    if body is not None:
        headers["Content-Type"] = "application/json"
        data = json.dumps(body).encode("utf-8")
    req = urllib.request.Request(base_url + path, data=data, headers=headers, method=method)
    start = time.perf_counter()
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            raw = resp.read()
            status = resp.status
    except urllib.error.HTTPError as err:
        raw = err.read()
        status = err.code
    ms = (time.perf_counter() - start) * 1000.0
    if status not in expected:
        raise AssertionError(f"{method} {path} returned {status} (want {expected}): {raw.decode('utf-8', 'replace')}")
    return status, ms, (json.loads(raw) if raw else None)

def run_agent(agent_idx):
    tenant_id = str(uuid.uuid4())
    rng = random.Random(agent_idx + 100)
    latencies = []
    created = []
    ops = 0

    for i in range(per_agent):
        mem_type, base_text = rng.choice(topics)
        _, ms, res = call("POST", "/v1/memories", tenant_id, {
            "tenant_id": tenant_id,
            "memory_type": mem_type,
            "content": f"agent-{agent_idx} item-{i} {base_text}",
            "importance": round(rng.uniform(0.3, 1.0), 2),
            "confidence": round(rng.uniform(0.5, 1.0), 2),
        }, expected=(201,))
        latencies.append(ms)
        created.append((res["memory"]["id"], res["event_id"]))
        ops += 1

    for i in range(0, len(created) - 1, 2):
        src_id, _ = created[i]
        dst_id, _ = created[i + 1]
        _, ms, _ = call("POST", f"/v1/memories/{src_id}/links", tenant_id, {
            "related_memory_id": dst_id,
            "relation_type": rng.choice(relations),
        }, expected=(201,))
        latencies.append(ms)
        ops += 1

    target_id, _ = created[0]
    _, ms, patched = call("PATCH", f"/v1/memories/{target_id}", tenant_id, {
        "expected_version": 1,
        "content": f"agent-{agent_idx} updated preference channels goroutines",
    }, expected=(200,))
    latencies.append(ms)
    ops += 1
    assert patched["memory"]["version"] == 2
    latest_event_id = patched["event_id"]

    status, ms, _ = call("PATCH", f"/v1/memories/{target_id}", tenant_id, {
        "expected_version": 1,
        "content": "stale overwrite must fail",
    }, expected=(409,))
    assert status == 409
    latencies.append(ms)
    ops += 1

    _, ms, search = call("POST", "/v1/memories/search", tenant_id, {
        "tenant_id": tenant_id,
        "query": f"agent-{agent_idx} channels",
        "limit": 10,
        "consistency": "session",
        "min_event_id": latest_event_id,
    }, expected=(200,))
    latencies.append(ms)
    ops += 1
    for item in search.get("items", []):
        if item["memory"]["tenant_id"] != tenant_id:
            raise AssertionError(f"tenant isolation breach: got {item['memory']['tenant_id']} want {tenant_id}")

    _, ms, hist = call("GET", f"/v1/memories/{target_id}/history", tenant_id, expected=(200,))
    latencies.append(ms)
    ops += 1
    assert len(hist["events"]) == 2

    other_tenant = str(uuid.uuid4())
    status, ms, _ = call("GET", f"/v1/memories/{target_id}", other_tenant, expected=(404,))
    assert status == 404
    latencies.append(ms)
    ops += 1

    for mem_id, _ in created:
        _, ms, _ = call("DELETE", f"/v1/memories/{mem_id}", tenant_id, expected=(200,))
        latencies.append(ms)
        ops += 1

    status, ms, _ = call("GET", f"/v1/memories/{target_id}", tenant_id, expected=(404,))
    assert status == 404
    latencies.append(ms)
    ops += 1

    return ops, latencies

def percentile(values, pct):
    ordered = sorted(values)
    idx = min(int(len(ordered) * pct / 100.0), len(ordered) - 1)
    return ordered[idx]

start = time.perf_counter()
all_latencies = []
total_ops = 0

with concurrent.futures.ThreadPoolExecutor(max_workers=agents) as pool:
    futures = [pool.submit(run_agent, i) for i in range(agents)]
    for f in concurrent.futures.as_completed(futures):
        ops, lats = f.result()
        total_ops += ops
        all_latencies.extend(lats)

elapsed = time.perf_counter() - start
with urllib.request.urlopen(base_url + "/metrics", timeout=10) as resp:
    metrics = resp.read().decode("utf-8", "replace")
assert "memgo_http_requests_total" in metrics

print(
    f"SIMULATION PASSED: agents={agents} total_ops={total_ops} errors=0 "
    f"elapsed={elapsed:.2f}s rps={total_ops/elapsed:.1f} "
    f"p50={percentile(all_latencies, 50):.2f}ms "
    f"p95={percentile(all_latencies, 95):.2f}ms "
    f"p99={percentile(all_latencies, 99):.2f}ms "
    f"avg={statistics.mean(all_latencies):.2f}ms"
)
PYEOF

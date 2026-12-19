#!/usr/bin/env bash
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"
CONCURRENCY="${CONCURRENCY:-16}"
REQUESTS="${REQUESTS:-400}"

python3 - "$BASE_URL" "$CONCURRENCY" "$REQUESTS" <<'PYEOF'
import concurrent.futures
import json
import os
import statistics
import sys
import time
import urllib.request
import uuid

base_url = sys.argv[1].rstrip("/")
concurrency = int(sys.argv[2])
total = int(sys.argv[3])
tenant_id = str(uuid.uuid4())
api_key = os.environ.get("MEMGO_API_KEY", "").strip()

headers = {"Content-Type": "application/json", "X-Tenant-ID": tenant_id}
if api_key:
    headers["Authorization"] = f"Bearer {api_key}"

def req(method, path, body=None):
    data = json.dumps(body).encode("utf-8") if body is not None else None
    r = urllib.request.Request(base_url + path, data=data, headers=headers, method=method)
    start = time.perf_counter()
    with urllib.request.urlopen(r, timeout=15) as resp:
        raw = resp.read()
    ms = (time.perf_counter() - start) * 1000.0
    return ms, (json.loads(raw) if raw else None)

def percentile(values, pct):
    if not values:
        return 0.0
    ordered = sorted(values)
    idx = min(int(len(ordered) * pct / 100.0), len(ordered) - 1)
    return ordered[idx]

def run_bench(name, fn, count):
    start = time.perf_counter()
    latencies = []
    results = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=concurrency) as pool:
        futures = [pool.submit(fn, i) for i in range(count)]
        for f in concurrent.futures.as_completed(futures):
            ms, res = f.result()
            latencies.append(ms)
            results.append(res)
    elapsed = time.perf_counter() - start
    rps = count / elapsed if elapsed > 0 else 0.0
    print(
        f"{name:<14} n={count:<5} c={concurrency:<3} "
        f"rps={rps:8.1f}  "
        f"p50={percentile(latencies, 50):6.2f}ms  "
        f"p95={percentile(latencies, 95):6.2f}ms  "
        f"p99={percentile(latencies, 99):6.2f}ms  "
        f"avg={statistics.mean(latencies):6.2f}ms"
    )
    return results

print(f"MemGo E2E benchmark against {base_url} (tenant={tenant_id})")

created = run_bench(
    "POST memory",
    lambda i: req("POST", "/v1/memories", {
        "tenant_id": tenant_id,
        "memory_type": "semantic",
        "content": f"golang concurrent benchmark memory item {i} scheduler channels",
        "importance": 0.7,
        "confidence": 0.9,
    }),
    total,
)
ids = [c["memory"]["id"] for c in created if c and "memory" in c]

run_bench(
    "GET memory",
    lambda i: req("GET", f"/v1/memories/{ids[i % len(ids)]}"),
    total,
)

run_bench(
    "POST search",
    lambda i: req("POST", "/v1/memories/search", {
        "tenant_id": tenant_id,
        "query": "golang channels",
        "limit": 10,
    }),
    total,
)

with concurrent.futures.ThreadPoolExecutor(max_workers=concurrency) as pool:
    list(pool.map(lambda mid: req("DELETE", f"/v1/memories/{mid}"), ids))

print(f"Cleaned up {len(ids)} benchmark memories")
PYEOF

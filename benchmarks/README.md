# MemGo Benchmarks (`LoCoMo` & `LongMemEval`)

Zero-dependency Python 3 evaluation suite for benchmarking MemGo's retrieval quality (**Session Recall@K**, **MRR**, **Answer Hit@K**) and latency (**p50 / p95 / p99**) against:

- **[LoCoMo](https://raw.githubusercontent.com/snap-research/locomo/main/data/locomo10.json)** (`snap-research/locomo`)
- **[LongMemEval](https://github.com/xiaowu0162/LongMemEval)** (`xiaowu0162/longmemeval-cleaned`)

## Quickstart

### 1. Download Datasets

```bash
make bench-download
```

Saves to `benchmarks/data/` (gitignored):
- `benchmarks/data/locomo10.json`
- `benchmarks/data/longmemeval_oracle.json`

### 2. Ensure MemGo Is Running

```bash
POSTGRES_PORT=5433 make stack-up
```

### 3. Run Benchmarks & Generate Reports

```bash
make bench-locomo
make bench-longmemeval
```

Custom limits / consistency:

```bash
python3 benchmarks/run_locomo.py --max-samples 10 --top-k 10 --consistency session
python3 benchmarks/run_longmemeval.py --max-questions 100 --top-k 10 --consistency session
```

Generated reports are written to `benchmarks/reports/` (gitignored):
- `locomo_report.html`, `locomo_report.md` & `locomo_report.json`
- `longmemeval_report.html`, `longmemeval_report.md` & `longmemeval_report.json`

Each report includes an automated **Where We Need to Improve** diagnostic section flagging weak categories, ranking gaps, and latency bottlenecks with actionable tuning suggestions. The HTML report is self-contained (dark theme, inline SVG category chart, KPI cards, and sample misses).

Each conversation/question runs in its own isolated tenant UUID and wipes its data cleanly via `DELETE /v1/tenants/{id}` afterward (pass `--keep-data` to inspect in the UI at `http://localhost:8080/`).

Turns are stored with their `session_id`; pass `--no-sessions` to `run_locomo.py` to measure without it.

## Compare With mem0

`compare_mem0.py` runs either system over the same LoCoMo turns and questions and prints Recall@K, MRR and latency as JSON. It needs a running Ollama with `nomic-embed-text`, and for mem0 a separate empty PostgreSQL database with `pgvector`.

```bash
python3 -m venv .venv
.venv/bin/pip install 'mem0ai==2.2.1' 'psycopg[binary,pool]' ollama 'spacy>=3.7'
.venv/bin/python -m spacy download en_core_web_sm
```

```bash
python3 benchmarks/compare_mem0.py --system memgo
```

```bash
MEM0_DATABASE_URL=postgresql://user:password@localhost:5432/mem0 .venv/bin/python benchmarks/compare_mem0.py --system mem0 --mem0-prompts
```

mem0 runs with `infer=False`, so this compares retrieval only. `--mem0-prompts` gives it the same query and document prompts MemGo uses.

## Unit Tests

```bash
python3 -m unittest discover -s benchmarks -v
```

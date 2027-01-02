# MemGo Benchmarks (`LoCoMo` & `LongMemEval`)

Zero-dependency Python 3 evaluation suite for benchmarking MemGo's retrieval quality (**Session Recall@K**, **MRR**, **Answer Hit@K**) and latency (**p50 / p95 / p99**) against:

- **[LoCoMo](https://raw.githubusercontent.com/snap-research/locomo/main/data/locomo10.json)** (`snap-research/locomo`)
- **[LongMemEval](https://github.com/xiaowu0162/LongMemEval)** (`xiaowu0162/longmemeval-cleaned`)

## The short way

```bash
./memgo.sh benchmark
```

It uses two conversations and 60 graded answers. `--full` uses all ten and 300 answers; `--no-answers` skips the language model. The report goes to `benchmarks/reports/benchmark.md`.

- **Finding the right memory** is Recall@10: the share of a question's evidence that appears in the ten results.
- **Answering correctly** has a local model answer from those results and grades it with the same model. The score depends on that model, so only compare runs that used the same one. Questions with no answer in the conversation are left out.

Full run on 2 January 2027, on an Apple M4 Pro with 24 GB of memory. It takes 20 to 30 minutes.

| Measure | Result |
|---|---|
| Finding the right memory | Recall@10 80.8%, MRR 0.572, 1,982 questions |
| Answering correctly | 70.3% of 300 questions, answered and graded by `gemma4:latest` |
| Search, one at a time | p50 19.7 ms, p95 25.7 ms, including the embedding |

What changed the answer score, on 120 questions from conversations 6 to 10, which were not used for tuning. Question types are weighted as in the full dataset:

| Setup | Correct | Date questions |
|---|---|---|
| Ten memories, short answer prompt | 57.3% | 43% |
| The same, with `occurred_at` | 61.7% | 63% |
| `occurred_at`, photo captions, 20 memories, short reasoning before the answer | 75.1% | 63% |

Only `occurred_at` is a change inside MemGo. The rest is how the app uses it, and the photo captions come with the dataset: MemGo does not read images yet. When the same model was given exactly the right memories instead of searching, it answered 81% of 80 questions, so a stronger model is needed to go far beyond that.

The answer score carries a margin of about 6 points either way at this sample size. Close other heavy programs first: the answer model, Docker and a build together can use up 24 GB.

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

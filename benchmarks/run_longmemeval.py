import argparse
import json
import os
import sys
import time
import uuid
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Dict, List

from eval_common import (
    BenchClient,
    answer_hit,
    default_base_url,
    latency_summary,
    session_recall_and_rr,
    stratified_sample,
    write_report,
)

DEFAULT_DATA = Path(__file__).resolve().parent / "data" / "longmemeval_oracle.json"
DEFAULT_REPORTS = Path(__file__).resolve().parent / "reports"


def format_session(turns: List[Dict[str, Any]], max_chars: int) -> str:
    parts = []
    for turn in turns:
        role = str(turn.get("role", "user")).capitalize()
        content = str(turn.get("content", "")).strip()
        if content:
            parts.append(f"{role}: {content}")
    joined = "\n".join(parts)
    if max_chars > 0 and len(joined) > max_chars:
        return joined[:max_chars]
    return joined


def run_benchmark(args: argparse.Namespace) -> int:
    data_path = Path(args.data)
    if not data_path.exists():
        print(f"Dataset not found at {data_path}. Run: python3 benchmarks/download.py --dataset longmemeval", file=sys.stderr)
        return 1

    entries = json.loads(data_path.read_text(encoding="utf-8"))
    if args.max_questions > 0:
        entries = stratified_sample(entries, "question_type", args.max_questions)

    client = BenchClient(args.base_url, api_key=os.environ.get("MEMGO_API_KEY", ""))
    ingest_lats: List[float] = []
    search_lats: List[float] = []
    cat_stats: Dict[str, Dict[str, float]] = defaultdict(lambda: {"count": 0, "recall": 0.0, "rr": 0.0, "ans_hit": 0.0})
    misses: List[Dict[str, Any]] = []
    total_q = 0
    total_recall = 0.0
    total_rr = 0.0
    total_hit = 0.0

    for idx, entry in enumerate(entries, start=1):
        tenant_id = str(uuid.uuid4())
        question = str(entry.get("question", "")).strip()
        answer = entry.get("answer", "")
        qtype = str(entry.get("question_type", "unknown"))
        gold_sids = [str(s) for s in entry.get("answer_session_ids", []) if s]
        hay_sids = entry.get("haystack_session_ids", [])
        hay_sessions = entry.get("haystack_sessions", [])
        hay_dates = entry.get("haystack_dates", [])
        last_event_id = 0

        try:
            for s_idx, turns in enumerate(hay_sessions):
                sid = str(hay_sids[s_idx]) if s_idx < len(hay_sids) else f"session-{s_idx}"
                date_str = str(hay_dates[s_idx]) if s_idx < len(hay_dates) else ""
                body = format_session(turns, args.max_session_chars)
                if not body:
                    continue
                if date_str:
                    body = f"[{date_str}]\n{body}"
                ms, resp = client.create_memory(
                    tenant_id=tenant_id,
                    content=body,
                    memory_type="episodic",
                    metadata={"session_id": sid, "date": date_str},
                )
                ingest_lats.append(ms)
                last_event_id = max(last_event_id, int(resp.get("event_id", 0)))

            if args.settle_seconds > 0:
                time.sleep(args.settle_seconds)

            ms, resp = client.search(
                tenant_id=tenant_id,
                query=question,
                limit=args.top_k,
                consistency=args.consistency,
                min_event_id=last_event_id if args.consistency in ("session", "strong") else 0,
            )
            search_lats.append(ms)
            if resp.get("degraded_stores"):
                print(f"[question {idx}] warning: degraded={resp['degraded_stores']}", file=sys.stderr)

            items = resp.get("items", [])
            retrieved_texts = [it["memory"]["content"] for it in items]
            retrieved_sids = [str((it["memory"].get("metadata") or {}).get("session_id", "")) for it in items]

            recall, rr = session_recall_and_rr(gold_sids, retrieved_sids)
            hit = 1.0 if answer_hit(answer, retrieved_texts) else 0.0

            total_q += 1
            total_recall += recall
            total_rr += rr
            total_hit += hit
            bucket = cat_stats[qtype]
            bucket["count"] += 1
            bucket["recall"] += recall
            bucket["rr"] += rr
            bucket["ans_hit"] += hit

            if hit == 0.0 and recall == 0.0:
                misses.append({"category": qtype, "question": question, "answer": str(answer)})
        finally:
            if not args.keep_data:
                client.wipe_tenant(tenant_id)

        if idx % 10 == 0 or idx == len(entries):
            print(f"[question {idx}/{len(entries)}] Recall@{args.top_k}={total_recall/total_q:.4f} MRR={total_rr/total_q:.4f}")

    if total_q == 0:
        print("No questions evaluated.", file=sys.stderr)
        return 1

    by_category = {
        cat: {
            "count": row["count"],
            "recall_at_k": row["recall"] / row["count"],
            "mrr": row["rr"] / row["count"],
            "answer_hit_at_k": row["ans_hit"] / row["count"],
        }
        for cat, row in cat_stats.items()
    }
    summary = {
        "dataset": "LongMemEval",
        "base_url": args.base_url,
        "timestamp": datetime.now(timezone.utc).isoformat(),
        "questions_evaluated": total_q,
        "top_k": args.top_k,
        "consistency": args.consistency,
        "recall_at_k": total_recall / total_q,
        "mrr": total_rr / total_q,
        "answer_hit_at_k": total_hit / total_q,
        "ingest_latency": latency_summary(ingest_lats),
        "search_latency": latency_summary(search_lats),
    }

    json_path, md_path, html_path = write_report(Path(args.report_dir), "longmemeval", summary, by_category, misses)
    print(f"LongMemEval done: Recall@{args.top_k}={summary['recall_at_k']:.4f} MRR={summary['mrr']:.4f} AnswerHit@{args.top_k}={summary['answer_hit_at_k']:.4f}")
    print(f"Reports: {html_path} | {md_path} | {json_path}")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description="Run LongMemEval benchmark against MemGo.")
    parser.add_argument("--base-url", default=default_base_url())
    parser.add_argument("--data", default=str(DEFAULT_DATA))
    parser.add_argument("--report-dir", default=str(DEFAULT_REPORTS))
    parser.add_argument("--top-k", type=int, default=10)
    parser.add_argument("--max-questions", type=int, default=20)
    parser.add_argument("--max-session-chars", type=int, default=4000)
    parser.add_argument("--consistency", choices=["eventual", "session", "strong"], default="session")
    parser.add_argument("--settle-seconds", type=float, default=0.0)
    parser.add_argument("--keep-data", action="store_true")
    return run_benchmark(parser.parse_args())


if __name__ == "__main__":
    sys.exit(main())

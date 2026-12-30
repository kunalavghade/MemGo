import argparse
import json
import os
import re
import sys
import time
import uuid
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Dict, List

from eval_common import (
    BenchClient,
    OllamaChatClient,
    answer_hit,
    default_base_url,
    extract_memory_id,
    latency_summary,
    resolve_relative_dates,
    session_recall_and_rr,
    split_evidence_ids,
    write_report,
)

CATEGORY_NAMES = {
    1: "multi-hop",
    2: "temporal",
    3: "open-domain",
    4: "single-hop",
    5: "adversarial",
}

DEFAULT_DATA = Path(__file__).resolve().parent / "data" / "locomo10.json"
DEFAULT_REPORTS = Path(__file__).resolve().parent / "reports"


def iter_sessions(conversation: Dict[str, Any]) -> List[Dict[str, Any]]:
    sessions = []
    for key, val in conversation.items():
        if not key.startswith("session_") or not isinstance(val, list):
            continue
        date_key = key + "_date_time"
        sessions.append({
            "session_key": key,
            "date_time": conversation.get(date_key, ""),
            "turns": val,
        })
    sessions.sort(key=lambda s: int(s["session_key"].split("_")[1]) if s["session_key"].split("_")[1].isdigit() else 0)
    return sessions


TOPIC_STOPWORDS = {
    "about", "after", "again", "always", "another", "around", "because", "before", "being", "between",
    "could", "didn", "doesn", "doing", "every", "first", "found", "going", "gonna", "great", "having",
    "hello", "inside", "little", "maybe", "might", "never", "other", "really", "right", "should", "since",
    "somebody", "something", "sometimes", "still", "thank", "thanks", "their", "there", "these", "thing",
    "things", "think", "those", "though", "through", "today", "tomorrow", "totally", "until", "using",
    "wanna", "where", "which", "while", "would", "yesterday", "yourself",
}


def extract_topic_tokens(text: str, excluded: set) -> List[str]:
    tokens = []
    seen = set()
    for tok in re.findall(r"[a-zA-Z]{5,}", text.lower()):
        if tok in TOPIC_STOPWORDS or tok in excluded or tok in seen:
            continue
        seen.add(tok)
        tokens.append(tok)
    return tokens


def build_topic_links(turn_records: List[tuple], speakers: set) -> List[tuple]:
    buckets: Dict[str, List[str]] = defaultdict(list)
    for memory_id, _session_key, raw_text in turn_records:
        for tok in extract_topic_tokens(raw_text, speakers):
            buckets[tok].append(memory_id)
    links = []
    seen_pairs = set()
    for mem_ids in buckets.values():
        if len(mem_ids) < 2 or len(mem_ids) > 10:
            continue
        for i in range(len(mem_ids) - 1):
            pair = (mem_ids[i], mem_ids[i + 1])
            if pair[0] != pair[1] and pair not in seen_pairs:
                seen_pairs.add(pair)
                links.append(pair)
    return links


def format_turn_content(date_prefix: str, speaker: str, text: str, context_lines: List[str]) -> str:
    current = f"{speaker}: {text}"
    if not context_lines:
        return f"{date_prefix}{current}"
    joined = " | ".join(context_lines + [current])
    return f"{date_prefix}{joined}"


def run_benchmark(args: argparse.Namespace) -> int:
    data_path = Path(args.data)
    if not data_path.exists():
        print(f"Dataset not found at {data_path}. Run: python3 benchmarks/download.py --dataset locomo", file=sys.stderr)
        return 1

    samples = json.loads(data_path.read_text(encoding="utf-8"))
    if args.max_samples > 0:
        samples = samples[: args.max_samples]

    client = BenchClient(args.base_url, api_key=os.environ.get("MEMGO_API_KEY", ""))
    chat_client = OllamaChatClient(args.llm_url, args.llm_model) if (args.session_summary or args.llm_eval) else None
    ingest_lats: List[float] = []
    search_lats: List[float] = []
    cat_stats: Dict[str, Dict[str, float]] = defaultdict(lambda: {"count": 0, "recall": 0.0, "rr": 0.0, "ans_hit": 0.0})
    misses: List[Dict[str, Any]] = []
    total_q = 0
    total_recall = 0.0
    total_rr = 0.0
    total_hit = 0.0

    for sample_idx, sample in enumerate(samples, start=1):
        tenant_id = str(uuid.uuid4())
        conversation = sample.get("conversation", {})
        sessions = iter_sessions(conversation)
        last_event_id = 0

        try:
            turn_records = []
            speakers = set()
            for session in sessions:
                date_prefix = f"[{session['date_time']}] " if session["date_time"] else ""
                history_lines: List[str] = []
                session_turn_ids: List[str] = []
                prev_memory_id = ""
                for turn in session["turns"]:
                    speaker = turn.get("speaker", "Speaker")
                    text = str(turn.get("text", "")).strip()
                    if not text:
                        continue
                    speakers.add(speaker.lower())
                    dia_id = str(turn.get("dia_id", ""))
                    if args.anchor_dates and session["date_time"]:
                        text = resolve_relative_dates(text, session["date_time"])
                    window = history_lines[-args.context_window :] if args.context_window > 0 else []
                    content = format_turn_content(date_prefix, speaker, text, window)
                    history_lines.append(f"{speaker}: {text}")
                    ms, resp = client.create_memory(
                        tenant_id=tenant_id,
                        content=content,
                        memory_type="episodic",
                        metadata={"session": session["session_key"], "dia_id": dia_id},
                        session_id="" if args.no_sessions else session["session_key"],
                    )
                    ingest_lats.append(ms)
                    last_event_id = max(last_event_id, int(resp.get("event_id", 0)))
                    memory_id = extract_memory_id(resp)
                    if memory_id:
                        session_turn_ids.append(memory_id)
                        turn_records.append((memory_id, session["session_key"], text))
                        if args.link_adjacent and prev_memory_id:
                            client.link_memories(tenant_id, prev_memory_id, memory_id, "next_turn")
                        prev_memory_id = memory_id
                if args.session_summary and chat_client is not None and history_lines:
                    try:
                        summary_text = chat_client.summarize_session(session["date_time"], history_lines)
                    except Exception as exc:
                        print(f"[sample {sample_idx}] warning: session_summary failed: {exc}", file=sys.stderr)
                        summary_text = ""
                    if summary_text:
                        ms, resp = client.create_memory(
                            tenant_id=tenant_id,
                            content=f"{date_prefix}Session Summary: {summary_text}",
                            memory_type="semantic",
                            metadata={"session": session["session_key"], "kind": "session_summary"},
                            importance=0.85,
                        )
                        ingest_lats.append(ms)
                        last_event_id = max(last_event_id, int(resp.get("event_id", 0)))
                        sum_id = extract_memory_id(resp)
                        if args.link_adjacent and sum_id and session_turn_ids:
                            client.link_memories(tenant_id, sum_id, session_turn_ids[0], "summarizes")
            if args.link_entities and turn_records:
                for src_id, dst_id in build_topic_links(turn_records, speakers):
                    client.link_memories(tenant_id, src_id, dst_id, "shared_topic")

            if args.settle_seconds > 0:
                time.sleep(args.settle_seconds)

            qa_list = sample.get("qa", [])
            if args.max_qa > 0:
                qa_list = qa_list[: args.max_qa]

            degraded_count = 0
            for qa in qa_list:
                question = str(qa.get("question", "")).strip()
                cat_raw = qa.get("category", 0)
                category = CATEGORY_NAMES.get(cat_raw, str(cat_raw))
                answer = qa.get("answer", "")
                if cat_raw == 5 and not str(answer).strip():
                    answer = qa.get("adversarial_answer", "")
                evidence = split_evidence_ids(qa.get("evidence", []))
                if not question:
                    continue

                ms, resp = client.search(
                    tenant_id=tenant_id,
                    query=question,
                    limit=args.top_k,
                    consistency=args.consistency,
                    min_event_id=last_event_id if args.consistency in ("session", "strong") else 0,
                )
                search_lats.append(ms)
                if resp.get("degraded_stores"):
                    degraded_count += 1

                items = resp.get("items", [])
                retrieved_texts = [it["memory"]["content"] for it in items]
                retrieved_dias = [str((it["memory"].get("metadata") or {}).get("dia_id", "")) for it in items]

                recall, rr = session_recall_and_rr(evidence, retrieved_dias)
                if args.llm_eval and chat_client is not None:
                    try:
                        generated = chat_client.answer_question(question, retrieved_texts)
                    except Exception:
                        generated = ""
                    hit = 1.0 if answer_hit(answer, [generated]) else 0.0
                else:
                    hit = 1.0 if answer_hit(answer, retrieved_texts) else 0.0

                total_q += 1
                total_recall += recall
                total_rr += rr
                total_hit += hit
                bucket = cat_stats[category]
                bucket["count"] += 1
                bucket["recall"] += recall
                bucket["rr"] += rr
                bucket["ans_hit"] += hit

                if hit == 0.0 and recall == 0.0:
                    misses.append({"category": category, "question": question, "answer": str(answer)})
            if degraded_count:
                print(f"[sample {sample_idx}] warning: {degraded_count}/{len(qa_list)} searches degraded (check worker/embedder backlog)", file=sys.stderr)
        finally:
            if not args.keep_data:
                client.wipe_tenant(tenant_id)

        print(f"[sample {sample_idx}/{len(samples)}] evaluated tenant={tenant_id[:8]} total_q={total_q}")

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
        "dataset": "LoCoMo",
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

    json_path, md_path, html_path = write_report(Path(args.report_dir), "locomo", summary, by_category, misses)
    print(f"LoCoMo done: Recall@{args.top_k}={summary['recall_at_k']:.4f} MRR={summary['mrr']:.4f} AnswerHit@{args.top_k}={summary['answer_hit_at_k']:.4f}")
    print(f"Reports: {html_path} | {md_path} | {json_path}")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description="Run LoCoMo benchmark against MemGo.")
    parser.add_argument("--base-url", default=default_base_url())
    parser.add_argument("--data", default=str(DEFAULT_DATA))
    parser.add_argument("--report-dir", default=str(DEFAULT_REPORTS))
    parser.add_argument("--top-k", type=int, default=10)
    parser.add_argument("--max-samples", type=int, default=1)
    parser.add_argument("--max-qa", type=int, default=0)
    parser.add_argument("--consistency", choices=["eventual", "session", "strong"], default="session")
    parser.add_argument("--settle-seconds", type=float, default=0.0)
    parser.add_argument("--context-window", type=int, default=0)
    parser.add_argument("--no-sessions", action="store_true")
    parser.add_argument("--link-adjacent", action="store_true")
    parser.add_argument("--link-entities", action="store_true")
    parser.add_argument("--anchor-dates", action="store_true")
    parser.add_argument("--session-summary", action="store_true")
    parser.add_argument("--llm-eval", action="store_true")
    parser.add_argument("--llm-url", default=os.environ.get("OLLAMA_URL", "http://localhost:11434"))
    parser.add_argument("--llm-model", default=os.environ.get("MEMGO_CHAT_MODEL", "qwen2.5:1.5b"))
    parser.add_argument("--keep-data", action="store_true")
    return run_benchmark(parser.parse_args())


if __name__ == "__main__":
    sys.exit(main())

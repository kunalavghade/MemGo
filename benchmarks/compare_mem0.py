import argparse
import json
import os
import sys
import time
import uuid
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from statistics import mean
from typing import Any, Dict, Iterator, List, Tuple

from eval_common import BenchClient, default_base_url, latency_summary, session_recall_and_rr, split_evidence_ids
from run_locomo import CATEGORY_NAMES, DEFAULT_DATA, format_turn_content, iter_sessions

Turn = Dict[str, str]
WARMUP_QUESTIONS = 30


class MemGoSystem:
    def __init__(self, args: argparse.Namespace) -> None:
        self.client = BenchClient(args.base_url, api_key=os.environ.get("MEMGO_API_KEY", ""))
        self.uses_sessions = not args.no_sessions
        self.tenants: Dict[int, str] = defaultdict(lambda: str(uuid.uuid4()))
        self.last_event_ids: Dict[int, int] = defaultdict(int)

    def add(self, conversation_id: int, turn: Turn) -> None:
        _, created = self.client.create_memory(
            self.tenants[conversation_id],
            turn["text"],
            metadata={"dia_id": turn["dia_id"]},
            session_id=turn["session"] if self.uses_sessions else "",
        )
        self.last_event_ids[conversation_id] = created["event_id"]

    def wait_until_indexed(self, timeout_seconds: float) -> None:
        deadline = time.monotonic() + timeout_seconds
        for conversation_id, event_id in self.last_event_ids.items():
            while self._is_degraded(conversation_id, event_id):
                if time.monotonic() > deadline:
                    raise TimeoutError(f"conversation {conversation_id} was not indexed in {timeout_seconds:.0f}s")
                time.sleep(0.5)

    def _is_degraded(self, conversation_id: int, event_id: int) -> bool:
        _, found = self.client.search(
            self.tenants[conversation_id], "ready", 1, consistency="session", min_event_id=event_id
        )
        return bool(found.get("degraded_stores"))

    def search(self, conversation_id: int, question: str, limit: int) -> List[str]:
        _, found = self.client.search(self.tenants[conversation_id], question, limit)
        if found.get("degraded_stores"):
            print(f"degraded search: {found['degraded_stores']}", file=sys.stderr)
        return [str((item["memory"].get("metadata") or {}).get("dia_id", "")) for item in found["items"]]

    def close(self) -> None:
        for tenant_id in self.tenants.values():
            self.client.wipe_tenant(tenant_id)


class Mem0System:
    def __init__(self, args: argparse.Namespace) -> None:
        os.environ.setdefault("MEM0_TELEMETRY", "False")
        os.environ.setdefault("OPENAI_API_KEY", "unused")
        from mem0 import Memory
        from mem0.utils.spacy_models import get_nlp_lemma

        if get_nlp_lemma() is None:
            raise RuntimeError("install spacy and en_core_web_sm so mem0 can use its keyword search")
        self.memory = Memory.from_config({
            "vector_store": {
                "provider": "pgvector",
                "config": {
                    "connection_string": args.mem0_database_url,
                    "collection_name": f"compare_{uuid.uuid4().hex[:8]}",
                    "embedding_model_dims": args.dimensions,
                    "hnsw": False,
                    "maxconn": 20,
                },
            },
            "embedder": {
                "provider": "ollama",
                "config": {
                    "model": args.embedding_model,
                    "embedding_dims": args.dimensions,
                    "ollama_base_url": args.ollama_url,
                },
            },
        })
        if args.mem0_prompts:
            self._add_prompts()
        self.memory.search("create the table", filters={"user_id": "none"}, top_k=1)

    def _add_prompts(self) -> None:
        embedder = self.memory.embedding_model
        embed = embedder.embed

        def embed_with_prompt(text: str, memory_action: str = "add") -> List[float]:
            prompt = "search_query: " if memory_action == "search" else "search_document: "
            return embed(prompt + text, memory_action)

        embedder.embed = embed_with_prompt

    def add(self, conversation_id: int, turn: Turn) -> None:
        self.memory.add(
            [{"role": "user", "content": turn["text"]}],
            user_id=str(conversation_id),
            metadata={"dia_id": turn["dia_id"]},
            infer=False,
        )

    def wait_until_indexed(self, timeout_seconds: float) -> None:
        return None

    def search(self, conversation_id: int, question: str, limit: int) -> List[str]:
        found = self.memory.search(question, filters={"user_id": str(conversation_id)}, top_k=limit)
        return [str((item.get("metadata") or {}).get("dia_id", "")) for item in found["results"]]

    def close(self) -> None:
        self.memory.vector_store.delete_col()


SYSTEMS = {"memgo": MemGoSystem, "mem0": Mem0System}


def iter_turns(sample: Dict[str, Any]) -> Iterator[Turn]:
    for session in iter_sessions(sample["conversation"]):
        date_prefix = f"[{session['date_time']}] " if session["date_time"] else ""
        for turn in session["turns"]:
            text = str(turn.get("text", "")).strip()
            if text:
                yield {
                    "dia_id": str(turn.get("dia_id", "")),
                    "session": session["session_key"],
                    "text": format_turn_content(date_prefix, turn.get("speaker", "Speaker"), text, []),
                }


def iter_questions(samples: List[Dict[str, Any]]) -> Iterator[Tuple[int, str, str, List[str]]]:
    for conversation_id, sample in enumerate(samples):
        for qa in sample.get("qa", []):
            evidence = split_evidence_ids(qa.get("evidence", []))
            if evidence:
                category = CATEGORY_NAMES.get(qa.get("category"), "other")
                yield conversation_id, category, str(qa["question"]), evidence


def evaluate(system: Any, samples: List[Dict[str, Any]], args: argparse.Namespace) -> Dict[str, Any]:
    def ingest(conversation_id: int) -> None:
        for turn in iter_turns(samples[conversation_id]):
            system.add(conversation_id, turn)

    with ThreadPoolExecutor(max_workers=args.concurrency) as pool:
        list(pool.map(ingest, range(len(samples))))
    system.wait_until_indexed(args.index_timeout)

    questions = list(iter_questions(samples))
    for conversation_id, _, question, _ in questions[:WARMUP_QUESTIONS]:
        system.search(conversation_id, question, args.top_k)

    latencies: List[float] = []
    scores: Dict[str, List[Tuple[float, float]]] = defaultdict(list)
    for conversation_id, category, question, evidence in questions:
        start = time.perf_counter()
        retrieved = system.search(conversation_id, question, args.top_k)
        latencies.append((time.perf_counter() - start) * 1000.0)
        score = session_recall_and_rr(evidence, retrieved)
        scores["all"].append(score)
        scores[category].append(score)
    return {
        "system": args.system,
        "top_k": args.top_k,
        "latency": latency_summary(latencies),
        "scores": {
            name: {"questions": len(rows), "recall": mean(r for r, _ in rows), "mrr": mean(rr for _, rr in rows)}
            for name, rows in sorted(scores.items())
        },
    }


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Score MemGo and mem0 on the same LoCoMo evidence retrieval task")
    parser.add_argument("--system", choices=sorted(SYSTEMS), required=True)
    parser.add_argument("--data", default=str(DEFAULT_DATA))
    parser.add_argument("--top-k", type=int, default=10)
    parser.add_argument("--max-samples", type=int, default=0)
    parser.add_argument("--concurrency", type=int, default=10)
    parser.add_argument("--index-timeout", type=float, default=600.0)
    parser.add_argument("--base-url", default=default_base_url())
    parser.add_argument("--no-sessions", action="store_true")
    parser.add_argument("--ollama-url", default=os.environ.get("OLLAMA_URL", "http://localhost:11434"))
    parser.add_argument("--embedding-model", default="nomic-embed-text")
    parser.add_argument("--dimensions", type=int, default=768)
    parser.add_argument("--mem0-database-url", default=os.environ.get("MEM0_DATABASE_URL", ""))
    parser.add_argument("--mem0-prompts", action="store_true")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    samples = json.loads(Path(args.data).read_text(encoding="utf-8"))
    if args.max_samples > 0:
        samples = samples[: args.max_samples]
    system = SYSTEMS[args.system](args)
    try:
        print(json.dumps(evaluate(system, samples, args), indent=2))
    finally:
        system.close()
    return 0


if __name__ == "__main__":
    sys.exit(main())

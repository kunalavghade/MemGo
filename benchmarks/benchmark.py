import argparse
import json
import os
import random
import statistics
import sys
import time
import urllib.request
import uuid
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Callable, Dict, List

from eval_common import BenchClient, default_base_url, extract_memory_id, percentile, session_recall_and_rr, split_evidence_ids
from run_locomo import CATEGORY_NAMES, DEFAULT_DATA, DEFAULT_REPORTS, format_turn_content, iter_sessions

ADVERSARIAL = 5
TOP_K = 10
ANSWER_MEMORIES = 20
TURN_TIME_FORMAT = "%I:%M %p on %d %B, %Y"
QUICK_CONVERSATIONS = 2
QUICK_ANSWERS = 60
FULL_ANSWERS = 300
SPEED_REQUESTS = 400
SPEED_WORKERS = 16
INDEX_TIMEOUT_SECONDS = 900
SAMPLE_SEED = 7
PREFERRED_ANSWER_MODELS = ("gemma4:latest", "qwen3:latest", "qwen2.5:7b", "qwen2.5:1.5b")

ANSWER_PROMPT = (
    "You answer questions about people from saved memories of their conversations. Each memory starts with the date it was said. "
    "Work out real dates from words like yesterday, last week or next month using that date. Combine several memories when needed "
    "and list every item that fits. If the memories do not say it directly, give the most likely answer they support. "
    "Think in at most three short sentences, then write the last line as 'Answer: ' followed by a short phrase."
)
JUDGE_PROMPT = (
    "You grade answers. Reply CORRECT if the given answer states the same fact as the expected answer, even if it is "
    "worded differently, longer, or formats a date differently. Otherwise reply WRONG. Reply with that one word."
)


class ChatModel:
    def __init__(self, base_url: str, model: str) -> None:
        self.base_url = base_url.rstrip("/")
        self.model = model

    def ask(self, system: str, user: str) -> str:
        body = {
            "model": self.model,
            "stream": False,
            "think": False,
            "keep_alive": "10m",
            "options": {"temperature": 0, "num_predict": 300, "num_ctx": 8192},
            "messages": [{"role": "system", "content": system}, {"role": "user", "content": user}],
        }
        request = urllib.request.Request(self.base_url + "/api/chat", data=json.dumps(body).encode())
        with urllib.request.urlopen(request, timeout=180) as response:
            return json.load(response)["message"]["content"].strip()


def pick_answer_model(base_url: str) -> str:
    with urllib.request.urlopen(base_url.rstrip("/") + "/api/tags", timeout=10) as response:
        installed = {model["name"] for model in json.load(response)["models"]}
    return next((name for name in PREFERRED_ANSWER_MODELS if name in installed), "")


def timed(run: Callable[[int], Any], count: int, workers: int) -> Dict[str, float]:
    def once(number: int) -> float:
        started = time.perf_counter()
        run(number)
        return (time.perf_counter() - started) * 1000

    started = time.perf_counter()
    with ThreadPoolExecutor(workers) as pool:
        latencies = list(pool.map(once, range(count)))
    return {"per_second": count / (time.perf_counter() - started), **latency(latencies)}


def latency(values: List[float]) -> Dict[str, float]:
    return {"p50_ms": percentile(values, 50), "p95_ms": percentile(values, 95), "p99_ms": percentile(values, 99)}


def wait_until_indexed(client: BenchClient, tenant: str, event_id: int) -> None:
    deadline = time.monotonic() + INDEX_TIMEOUT_SECONDS
    while client.search(tenant, "ready", 1, "session", event_id)[1].get("degraded_stores"):
        if time.monotonic() > deadline:
            raise TimeoutError(f"indexing did not finish within {INDEX_TIMEOUT_SECONDS} seconds")
        time.sleep(0.5)


def measure_speed(client: BenchClient) -> Dict[str, Dict[str, float]]:
    tenant = str(uuid.uuid4())
    replies: List[Dict[str, Any]] = []

    def save(number: int) -> None:
        replies.append(client.create_memory(tenant, f"Shipment {number} left warehouse {number % 17} on truck {number % 29}")[1])

    try:
        started = time.monotonic()
        results = {"save": timed(save, SPEED_REQUESTS, SPEED_WORKERS)}
        wait_until_indexed(client, tenant, max(int(reply["event_id"]) for reply in replies))
        results["index"] = {"per_second": SPEED_REQUESTS / (time.monotonic() - started)}
        results["search, new question"] = timed(
            lambda number: client.search(tenant, f"Which truck carried shipment {number}?"), SPEED_REQUESTS, SPEED_WORKERS
        )
        results["search, repeated question"] = timed(
            lambda number: client.search(tenant, f"Which truck carried shipment {number % 20}?"), SPEED_REQUESTS, SPEED_WORKERS
        )
        return results
    finally:
        client.wipe_tenant(tenant)


def turn_text(turn: Dict[str, Any]) -> str:
    text = str(turn.get("text", "")).strip()
    photo = turn.get("blip_caption")
    return f"{text} [shares a photo: {photo}]".strip() if photo else text


def said_at(date_time: str) -> str:
    return datetime.strptime(date_time, TURN_TIME_FORMAT).strftime("%Y-%m-%dT%H:%M:%SZ") if date_time else ""


def final_answer(reply: str) -> str:
    return reply.rsplit("Answer:", 1)[-1].strip()


def store_conversation(client: BenchClient, tenant: str, conversation: Dict[str, Any]) -> int:
    last_event = 0
    for session in iter_sessions(conversation):
        date = f"[{session['date_time']}] " if session["date_time"] else ""
        for turn in session["turns"]:
            text = turn_text(turn)
            if not text:
                continue
            _, reply = client.create_memory(
                tenant,
                format_turn_content(date, turn["speaker"], text, []),
                metadata={"dia_id": turn["dia_id"]},
                session_id=session["session_key"],
                occurred_at=said_at(session["date_time"]),
            )
            assert extract_memory_id(reply)
            last_event = max(last_event, int(reply["event_id"]))
    return last_event


def search_question(client: BenchClient, tenant: str, qa: Dict[str, Any]) -> Dict[str, Any]:
    elapsed, reply = client.search(tenant, qa["question"], ANSWER_MEMORIES)
    memories = [item["memory"] for item in reply["items"]]
    recall, reciprocal_rank = session_recall_and_rr(
        split_evidence_ids(qa["evidence"]), [str((memory.get("metadata") or {}).get("dia_id", "")) for memory in memories[:TOP_K]]
    )
    return {
        "category": qa["category"],
        "question": qa["question"],
        "expected": str(qa.get("answer", "")),
        "memories": [memory["content"] for memory in memories],
        "recall": recall,
        "reciprocal_rank": reciprocal_rank,
        "ms": elapsed,
        "degraded": bool(reply.get("degraded_stores")),
    }


def measure_retrieval(client: BenchClient, conversations: List[Dict[str, Any]]) -> List[Dict[str, Any]]:
    results = []
    for number, sample in enumerate(conversations, start=1):
        tenant = str(uuid.uuid4())
        try:
            wait_until_indexed(client, tenant, store_conversation(client, tenant, sample["conversation"]))
            questions = [qa for qa in sample["qa"] if qa.get("evidence")]
            results += [search_question(client, tenant, qa) for qa in questions]
        finally:
            client.wipe_tenant(tenant)
        print(f"  conversation {number} of {len(conversations)}: {len(questions)} questions", flush=True)
    return results


def is_correct(model: ChatModel, result: Dict[str, Any]) -> bool:
    memories = "\n".join(result["memories"])
    result["answer"] = final_answer(model.ask(ANSWER_PROMPT, f"Memories:\n{memories}\n\nQuestion: {result['question']}"))
    verdict = model.ask(
        JUDGE_PROMPT, f"Question: {result['question']}\nExpected answer: {result['expected']}\nGiven answer: {result['answer']}"
    )
    result["correct"] = verdict.upper().startswith("CORRECT")
    return result["correct"]


def measure_answers(model: ChatModel, results: List[Dict[str, Any]], count: int) -> List[Dict[str, Any]]:
    answerable = [result for result in results if result["category"] != ADVERSARIAL]
    sample = random.Random(SAMPLE_SEED).sample(answerable, min(count, len(answerable)))
    for number, result in enumerate(sample, start=1):
        is_correct(model, result)
        if number % 20 == 0:
            print(f"  {number} of {len(sample)} answers graded", flush=True)
    return sample


def by_category(results: List[Dict[str, Any]], field: str) -> Dict[str, Dict[str, float]]:
    groups: Dict[str, List[float]] = {}
    for result in results:
        groups.setdefault(CATEGORY_NAMES[result["category"]], []).append(float(result[field]))
    return {name: {"score": statistics.mean(values), "questions": len(values)} for name, values in sorted(groups.items())}


def render(report: Dict[str, Any]) -> str:
    lines = ["# MemGo benchmark", "", f"{report['time']}, {report['conversations']} LoCoMo conversations", "", "## Speed", ""]
    lines += [f"{SPEED_WORKERS} requests at a time.", "", "| Operation | Per second | p50 | p95 | p99 |", "|---|---|---|---|---|"]
    for name, row in report["speed"].items():
        times = [f"{row[key]:.1f} ms" if key in row else "" for key in ("p50_ms", "p95_ms", "p99_ms")]
        lines.append(f"| {name} | {row['per_second']:.0f} | {' | '.join(times)} |")
    found = report["retrieval"]
    lines += ["", "## Finding the right memory", ""]
    lines += [f"Recall@{TOP_K} {found['recall']:.1%}, MRR {found['mrr']:.3f}, {found['questions']} questions, one at a time"]
    lines += [f"p50 {found['p50_ms']:.1f} ms, p95 {found['p95_ms']:.1f} ms, {found['degraded']} incomplete searches", ""]
    lines += category_table(found["by_category"])
    if "answers" in report:
        answers = report["answers"]
        lines += ["", "## Answering correctly", ""]
        lines += [f"{answers['score']:.1%} of {answers['questions']} questions, answered and graded by {answers['model']}", ""]
        lines += category_table(answers["by_category"])
    return "\n".join(lines) + "\n"


def category_table(rows: Dict[str, Dict[str, float]]) -> List[str]:
    return ["| Question type | Score | Questions |", "|---|---|---|"] + [
        f"| {name} | {row['score']:.1%} | {row['questions']} |" for name, row in rows.items()
    ]


def save(report: Dict[str, Any], folder: Path) -> str:
    text = render(report)
    folder.mkdir(parents=True, exist_ok=True)
    (folder / "benchmark.json").write_text(json.dumps(report, indent=2), encoding="utf-8")
    (folder / "benchmark.md").write_text(text, encoding="utf-8")
    return text


def run(args: argparse.Namespace) -> Dict[str, Any]:
    client = BenchClient(args.base_url, api_key=os.environ.get("MEMGO_API_KEY", ""), timeout=60)
    conversations = json.loads(Path(args.data).read_text(encoding="utf-8"))[: None if args.full else QUICK_CONVERSATIONS]
    print("Speed", flush=True)
    speed = measure_speed(client)
    print("Finding the right memory", flush=True)
    results = measure_retrieval(client, conversations)
    report = {
        "time": datetime.now(timezone.utc).strftime("%Y-%m-%d %H:%M UTC"),
        "conversations": len(conversations),
        "speed": speed,
        "retrieval": {
            "questions": len(results),
            "recall": statistics.mean(result["recall"] for result in results),
            "mrr": statistics.mean(result["reciprocal_rank"] for result in results),
            "degraded": sum(result["degraded"] for result in results),
            **latency([result["ms"] for result in results]),
            "by_category": by_category(results, "recall"),
        },
    }
    save(report, Path(args.report_dir))
    model = args.answer_model or pick_answer_model(args.llm_url)
    if args.no_answers or not model:
        return report
    print(f"Answering correctly, with {model}", flush=True)
    graded = measure_answers(ChatModel(args.llm_url, model), results, args.answers or (FULL_ANSWERS if args.full else QUICK_ANSWERS))
    report["answers"] = {
        "model": model,
        "questions": len(graded),
        "score": statistics.mean(result["correct"] for result in graded),
        "by_category": by_category(graded, "correct"),
        "details": [{key: result[key] for key in ("question", "expected", "answer", "correct", "recall")} for result in graded],
    }
    return report


def main() -> int:
    parser = argparse.ArgumentParser(description="Measure the speed and accuracy of a running MemGo.")
    parser.add_argument("--base-url", default=default_base_url())
    parser.add_argument("--data", default=str(DEFAULT_DATA))
    parser.add_argument("--full", action="store_true", help="use all ten conversations")
    parser.add_argument("--answers", type=int, default=0, help="how many questions to answer and grade")
    parser.add_argument("--no-answers", action="store_true")
    parser.add_argument("--answer-model", default="")
    parser.add_argument("--llm-url", default=os.environ.get("OLLAMA_URL", "http://localhost:11434"))
    parser.add_argument("--report-dir", default=str(DEFAULT_REPORTS))
    args = parser.parse_args()

    report = run(args)
    text = save(report, Path(args.report_dir))
    print(f"\n{text}\nSaved to {Path(args.report_dir) / 'benchmark.md'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())

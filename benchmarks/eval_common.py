import html
import json
import os
import re
import statistics
import time
import urllib.error
import urllib.request
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any, Dict, Iterable, List, Optional, Tuple


class BenchClient:
    def __init__(self, base_url: str, api_key: str = "", timeout: float = 30.0) -> None:
        self.base_url = base_url.rstrip("/")
        self.api_key = api_key.strip()
        self.timeout = timeout

    def _call(
        self,
        method: str,
        path: str,
        tenant_id: str,
        body: Optional[Dict[str, Any]] = None,
    ) -> Tuple[float, Any]:
        headers = {"X-Tenant-ID": tenant_id}
        if self.api_key:
            headers["Authorization"] = f"Bearer {self.api_key}"
        data = None
        if body is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(body).encode("utf-8")
        req = urllib.request.Request(
            self.base_url + path,
            data=data,
            headers=headers,
            method=method,
        )
        start = time.perf_counter()
        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            raw = resp.read()
        ms = (time.perf_counter() - start) * 1000.0
        return ms, (json.loads(raw) if raw else {})

    def create_memory(
        self,
        tenant_id: str,
        content: str,
        memory_type: str = "episodic",
        metadata: Optional[Dict[str, Any]] = None,
        importance: float = 0.7,
        confidence: float = 0.9,
        session_id: str = "",
        occurred_at: str = "",
    ) -> Tuple[float, Dict[str, Any]]:
        payload: Dict[str, Any] = {
            "tenant_id": tenant_id,
            "memory_type": memory_type,
            "content": content,
            "importance": importance,
            "confidence": confidence,
        }
        if metadata:
            payload["metadata"] = metadata
        if session_id:
            payload["session_id"] = session_id
        if occurred_at:
            payload["occurred_at"] = occurred_at
        return self._call("POST", "/v1/memories", tenant_id, payload)

    def search(
        self,
        tenant_id: str,
        query: str,
        limit: int = 10,
        consistency: str = "eventual",
        min_event_id: int = 0,
    ) -> Tuple[float, Dict[str, Any]]:
        payload: Dict[str, Any] = {
            "tenant_id": tenant_id,
            "query": query,
            "limit": limit,
            "consistency": consistency,
        }
        if min_event_id > 0:
            payload["min_event_id"] = min_event_id
        return self._call("POST", "/v1/memories/search", tenant_id, payload)

    def wipe_tenant(self, tenant_id: str) -> None:
        try:
            self._call("DELETE", f"/v1/tenants/{tenant_id}", tenant_id)
        except urllib.error.HTTPError:
            pass

    def link_memories(
        self,
        tenant_id: str,
        memory_id: str,
        related_memory_id: str,
        relation_type: str = "next_turn",
    ) -> Tuple[float, Dict[str, Any]]:
        return self._call(
            "POST",
            f"/v1/memories/{memory_id}/links",
            tenant_id,
            {"related_memory_id": related_memory_id, "relation_type": relation_type},
        )


def extract_memory_id(resp: Dict[str, Any]) -> str:
    inner = resp.get("memory")
    if isinstance(inner, dict) and inner.get("id"):
        return str(inner["id"])
    return str(resp.get("id") or "")


WEEKDAYS = {
    "monday": 0,
    "tuesday": 1,
    "wednesday": 2,
    "thursday": 3,
    "friday": 4,
    "saturday": 5,
    "sunday": 6,
}


def parse_anchor_date(date_str: str) -> Optional[datetime]:
    raw = str(date_str or "").strip()
    if not raw:
        return None
    cleaned = re.sub(r"^\d{1,2}:\d{2}\s*(?:am|pm)\s+on\s+", "", raw, flags=re.I).strip()
    for fmt in ("%d %B, %Y", "%d %B %Y", "%Y-%m-%d", "%Y/%m/%d"):
        try:
            return datetime.strptime(cleaned, fmt)
        except ValueError:
            continue
    return None


def _fmt_dmy(dt: datetime) -> str:
    return f"{dt.day} {dt.strftime('%B %Y')}"


def resolve_relative_dates(text: str, date_str: str) -> str:
    anchor = parse_anchor_date(date_str)
    if anchor is None or not text:
        return text
    notes: List[str] = []
    lower = text.lower()
    anchor_dmy = _fmt_dmy(anchor)

    if re.search(r"\byesterday\b", lower):
        notes.append(_fmt_dmy(anchor - timedelta(days=1)))
    if re.search(r"\btoday\b", lower):
        notes.append(anchor_dmy)
    if re.search(r"\btomorrow\b", lower):
        notes.append(_fmt_dmy(anchor + timedelta(days=1)))
    if re.search(r"\blast\s+year\b", lower):
        notes.append(str(anchor.year - 1))
    if re.search(r"\bthis\s+year\b", lower):
        notes.append(str(anchor.year))
    if re.search(r"\blast\s+month\b", lower):
        first_of_month = anchor.replace(day=1)
        prev_month = first_of_month - timedelta(days=1)
        notes.append(prev_month.strftime("%B %Y"))
    if re.search(r"\blast\s+week\b", lower):
        notes.append(f"the week before {anchor_dmy}")
        notes.append(_fmt_dmy(anchor - timedelta(days=7)))
    for m in re.finditer(r"\b(?:last|this)\s+(monday|tuesday|wednesday|thursday|friday|saturday|sunday)\b", lower):
        day_name = m.group(1)
        target_wd = WEEKDAYS[day_name]
        delta = (anchor.weekday() - target_wd) % 7
        if delta == 0:
            delta = 7
        notes.append(f"the {day_name} before {anchor_dmy}")
        notes.append(_fmt_dmy(anchor - timedelta(days=delta)))
    for m in re.finditer(r"\b(\d+)\s+years?\s+ago\b", lower):
        notes.append(str(anchor.year - int(m.group(1))))

    if not notes:
        return text
    deduped = list(dict.fromkeys(notes))
    return f"{text} [dates: {'; '.join(deduped)}]"


class OllamaChatClient:
    def __init__(self, base_url: str = "http://localhost:11434", model: str = "qwen2.5:1.5b", timeout: float = 90.0) -> None:
        self.base_url = base_url.rstrip("/")
        self.model = model
        self.timeout = timeout

    def chat(self, system_prompt: str, user_prompt: str) -> str:
        payload = json.dumps({
            "model": self.model,
            "stream": False,
            "keep_alive": "10m",
            "options": {"temperature": 0.0, "num_predict": 160},
            "messages": [
                {"role": "system", "content": system_prompt},
                {"role": "user", "content": user_prompt},
            ],
        }).encode("utf-8")
        req = urllib.request.Request(
            self.base_url + "/api/chat",
            data=payload,
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            parsed = json.loads(resp.read())
        return str(((parsed.get("message") or {}).get("content")) or "").strip()

    def summarize_session(self, date_time: str, turns: List[str]) -> str:
        transcript = "\n".join(turns)[:6000]
        date_note = f"Session timestamp: {date_time}\n" if date_time else ""
        return self.chat(
            "Summarize this conversation session into 2-4 dense factual sentences listing explicit entities, activities, preferences, plans, and resolved ISO/calendar dates. Plain text only.",
            f"{date_note}{transcript}",
        )

    def answer_question(self, question: str, contexts: List[str]) -> str:
        joined = "\n".join(f"[{i+1}] {c}" for i, c in enumerate(contexts[:10]))
        return self.chat(
            "Answer the question concisely using ONLY the retrieved memories. If the answer is unknown, say unknown. Keep answers under 20 words.",
            f"Memories:\n{joined}\n\nQuestion: {question}",
        )


def normalize_text(text: str) -> str:
    lowered = str(text).lower()
    cleaned = re.sub(r"[^a-z0-9\s]", " ", lowered)
    return re.sub(r"\s+", " ", cleaned).strip()


def answer_hit(answer: Any, retrieved_texts: Iterable[str]) -> bool:
    norm_ans = normalize_text(answer)
    if not norm_ans:
        return False
    combined = normalize_text(" ".join(retrieved_texts))
    if norm_ans in combined:
        return True
    ans_tokens = set(norm_ans.split())
    if not ans_tokens:
        return False
    combined_tokens = set(combined.split())
    overlap = len(ans_tokens & combined_tokens) / len(ans_tokens)
    return overlap >= 0.8


def session_recall_and_rr(gold_ids: Iterable[str], retrieved_ids: List[str]) -> Tuple[float, float]:
    gold = set(gold_ids)
    if not gold:
        return 0.0, 0.0
    hits = len(gold & set(retrieved_ids))
    recall = hits / len(gold)
    rr = 0.0
    for idx, rid in enumerate(retrieved_ids, start=1):
        if rid in gold:
            rr = 1.0 / idx
            break
    return recall, rr


def split_evidence_ids(raw_evidence: Iterable[Any]) -> List[str]:
    ids: List[str] = []
    for item in raw_evidence:
        for part in str(item).split(";"):
            cleaned = part.strip()
            if cleaned:
                ids.append(cleaned)
    return ids


def stratified_sample(entries: List[Dict[str, Any]], key: str, limit: int) -> List[Dict[str, Any]]:
    if limit <= 0 or limit >= len(entries):
        return list(entries)
    buckets: Dict[str, List[Dict[str, Any]]] = {}
    for entry in entries:
        bucket = str(entry.get(key, "unknown"))
        buckets.setdefault(bucket, []).append(entry)
    ordered_keys = sorted(buckets)
    selected: List[Dict[str, Any]] = []
    round_idx = 0
    while len(selected) < limit:
        added = False
        for k in ordered_keys:
            items = buckets[k]
            if round_idx < len(items):
                selected.append(items[round_idx])
                added = True
                if len(selected) >= limit:
                    break
        if not added:
            break
        round_idx += 1
    return selected


def percentile(values: List[float], pct: float) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    idx = min(int(len(ordered) * pct / 100.0), len(ordered) - 1)
    return ordered[idx]


def latency_summary(values: List[float]) -> Dict[str, float]:
    if not values:
        return {"count": 0, "avg_ms": 0.0, "p50_ms": 0.0, "p95_ms": 0.0, "p99_ms": 0.0}
    return {
        "count": len(values),
        "avg_ms": round(statistics.mean(values), 2),
        "p50_ms": round(percentile(values, 50), 2),
        "p95_ms": round(percentile(values, 95), 2),
        "p99_ms": round(percentile(values, 99), 2),
    }


def _category_recommendation(category: str) -> Tuple[str, str]:
    key = category.lower()
    if "temporal" in key:
        return (
            "Strengthen temporal retrieval and date grounding",
            "Preserve ISO timestamps in memory metadata, boost recency/date-range filters in hybrid search, and extract explicit event dates during ingestion.",
        )
    if "multi-hop" in key or "multi-session" in key:
        return (
            "Improve multi-hop and cross-session synthesis",
            "Increase graph link extraction coverage, raise graph traversal depth in retrieval, and test a larger top_k so connected facts land in the result window.",
        )
    if "update" in key or "conflict" in key:
        return (
            "Tighten knowledge-update and deduplication handling",
            "Lower the semantic deduplication threshold, prefer newer versions on conflict, and ensure outdated memories are superseded cleanly.",
        )
    if "adversarial" in key or "abstention" in key:
        return (
            "Reduce false-positive matches on adversarial queries",
            "Apply a stricter minimum relevance threshold, add lexical verification or reranking, and penalize low-confidence matches.",
        )
    if "single" in key or "open-domain" in key or "preference" in key:
        return (
            "Upgrade semantic recall for direct factual queries",
            "Evaluate a stronger embedding model or higher dimensions, tune chunk sizes, and add a reranker on top of hybrid vector + FTS candidates.",
        )
    return (
        f"Tune retrieval pipeline for {category}",
        "Inspect sample misses for this category, compare vector vs. lexical candidate scores, and adjust hybrid RRF weights accordingly.",
    )


def analyze_improvements(
    summary: Dict[str, Any],
    by_category: Dict[str, Dict[str, float]],
    misses: List[Dict[str, Any]],
) -> List[Dict[str, str]]:
    findings: List[Dict[str, str]] = []
    severity_rank = {"high": 0, "medium": 1, "low": 2}

    for cat in sorted(by_category):
        row = by_category[cat]
        recall = float(row.get("recall_at_k", 0.0))
        mrr = float(row.get("mrr", 0.0))
        hit = float(row.get("answer_hit_at_k", 0.0))
        if recall >= 0.7 and mrr >= 0.5 and hit >= 0.6:
            continue
        severity = "high" if (recall < 0.5 or hit < 0.4 or mrr < 0.3) else "medium"
        title, action = _category_recommendation(cat)
        findings.append({
            "severity": severity,
            "area": f"Category: {cat}",
            "title": title,
            "metric": f"Recall@K={recall:.3f}, MRR={mrr:.3f}, Hit@K={hit:.3f} (n={int(row.get('count', 0))})",
            "action": action,
        })

    overall_recall = float(summary.get("recall_at_k", 0.0))
    overall_mrr = float(summary.get("mrr", 0.0))
    if overall_recall - overall_mrr > 0.25:
        findings.append({
            "severity": "medium",
            "area": "Ranking Quality",
            "title": "Relevant memories are found but ranked too low",
            "metric": f"Recall@K={overall_recall:.3f} vs MRR={overall_mrr:.3f} (gap={overall_recall - overall_mrr:.3f})",
            "action": "Tune hybrid RRF fusion weights, increase candidate pool before ranking, or add a cross-encoder reranker to push gold sessions into top-3.",
        })

    search_p95 = float((summary.get("search_latency") or {}).get("p95_ms", 0.0))
    if search_p95 > 500.0:
        findings.append({
            "severity": "high" if search_p95 > 1500.0 else "medium",
            "area": "Search Latency",
            "title": "Search p95 exceeds 500 ms target",
            "metric": f"Search p95={search_p95:.1f} ms",
            "action": "Tune HNSW ef_search or enable quantized vectors, run embeddings on GPU/host Ollama instead of CPU container, or cache repeated query embeddings.",
        })

    ingest_p95 = float((summary.get("ingest_latency") or {}).get("p95_ms", 0.0))
    if ingest_p95 > 1000.0:
        findings.append({
            "severity": "low",
            "area": "Ingest Latency",
            "title": "Ingest p95 is above 1 s",
            "metric": f"Ingest p95={ingest_p95:.1f} ms",
            "action": "Batch async embedding tasks in the worker queue and verify database connection pooling and write contention under load.",
        })

    if not findings and misses:
        findings.append({
            "severity": "low",
            "area": "Edge Cases",
            "title": "Overall metrics are healthy; inspect remaining misses",
            "metric": f"{len(misses)} total miss(es) recorded",
            "action": "Review the sample misses below for phrasing mismatches, truncation limits, or missing metadata before raising top_k.",
        })

    if not findings:
        findings.append({
            "severity": "low",
            "area": "Baseline Healthy",
            "title": "All tracked categories meet target thresholds",
            "metric": f"Recall@K={overall_recall:.3f}, MRR={overall_mrr:.3f}",
            "action": "Run the full dataset with stricter top_k (e.g. --top-k 5) and --consistency session to stress-test retrieval precision.",
        })

    findings.sort(key=lambda item: (severity_rank.get(item["severity"], 9), item["area"]))
    return findings


def _score_color(value: float) -> str:
    if value >= 0.75:
        return "#34d399"
    if value >= 0.5:
        return "#fbbf24"
    return "#f87171"


def _render_category_chart_svg(by_category: Dict[str, Dict[str, float]]) -> str:
    if not by_category:
        return '<p class="muted">No category data available.</p>'
    categories = sorted(by_category)
    label_w = 190
    bar_max_w = 430
    row_h = 62
    pad_top = 18
    height = pad_top + len(categories) * row_h + 12
    width = label_w + bar_max_w + 80
    series = [
        ("recall_at_k", "Recall@K", "#5ea1ff"),
        ("mrr", "MRR", "#7c6bff"),
        ("answer_hit_at_k", "Answer Hit@K", "#34d399"),
    ]
    elements: List[str] = []
    for tick in (0.0, 0.25, 0.5, 0.75, 1.0):
        x = label_w + tick * bar_max_w
        elements.append(f'<line x1="{x:.1f}" y1="0" x2="{x:.1f}" y2="{height - 16}" stroke="#1e2a45" stroke-dasharray="3,3" />')
        elements.append(f'<text x="{x:.1f}" y="{height - 2}" fill="#8ea0c2" font-size="11" text-anchor="middle">{int(tick * 100)}%</text>')

    for idx, cat in enumerate(categories):
        row = by_category[cat]
        y_base = pad_top + idx * row_h
        safe_cat = html.escape(cat, quote=True)
        count = int(row.get("count", 0))
        elements.append(f'<text x="{label_w - 12}" y="{y_base + 22}" fill="#e6eeff" font-size="12" font-weight="600" text-anchor="end">{safe_cat}</text>')
        elements.append(f'<text x="{label_w - 12}" y="{y_base + 38}" fill="#8ea0c2" font-size="10" text-anchor="end">n={count}</text>')
        for s_idx, (field, label, color) in enumerate(series):
            val = max(0.0, min(1.0, float(row.get(field, 0.0))))
            bar_w = val * bar_max_w
            by = y_base + s_idx * 14
            elements.append(
                f'<rect x="{label_w}" y="{by}" width="{bar_max_w}" height="10" rx="4" fill="#16213a" />'
                f'<rect x="{label_w}" y="{by}" width="{bar_w:.1f}" height="10" rx="4" fill="{color}">'
                f'<title>{safe_cat} {label}: {val:.4f}</title></rect>'
                f'<text x="{label_w + bar_max_w + 8}" y="{by + 9}" fill="#c6d4f2" font-size="10">{val * 100:.1f}%</text>'
            )

    legend = (
        '<div class="legend">'
        '<span><i style="background:#5ea1ff"></i>Recall@K</span>'
        '<span><i style="background:#7c6bff"></i>MRR</span>'
        '<span><i style="background:#34d399"></i>Answer Hit@K</span>'
        '</div>'
    )
    svg = f'<svg viewBox="0 0 {width} {height}" width="100%" role="img" aria-label="Category scores chart">{"".join(elements)}</svg>'
    return legend + svg


def render_html_report(
    summary: Dict[str, Any],
    by_category: Dict[str, Dict[str, float]],
    misses: List[Dict[str, Any]],
    improvements: List[Dict[str, str]],
) -> str:
    dataset = html.escape(str(summary.get("dataset", "Benchmark")), quote=True)
    base_url = html.escape(str(summary.get("base_url", "")), quote=True)
    timestamp = html.escape(str(summary.get("timestamp", "")), quote=True)
    consistency = html.escape(str(summary.get("consistency", "")), quote=True)
    top_k = int(summary.get("top_k", 10))
    questions = int(summary.get("questions_evaluated", 0))
    recall = float(summary.get("recall_at_k", 0.0))
    mrr = float(summary.get("mrr", 0.0))
    hit = float(summary.get("answer_hit_at_k", 0.0))
    ingest_lat = summary.get("ingest_latency") or {}
    search_lat = summary.get("search_latency") or {}

    cat_rows = []
    for cat in sorted(by_category):
        row = by_category[cat]
        r_val = float(row.get("recall_at_k", 0.0))
        m_val = float(row.get("mrr", 0.0))
        h_val = float(row.get("answer_hit_at_k", 0.0))
        cat_rows.append(
            "<tr>"
            f"<td><code>{html.escape(cat, quote=True)}</code></td>"
            f"<td class=\"num\">{int(row.get('count', 0))}</td>"
            f"<td class=\"num\"><span class=\"pill\" style=\"color:{_score_color(r_val)}\">{r_val:.4f}</span></td>"
            f"<td class=\"num\"><span class=\"pill\" style=\"color:{_score_color(m_val)}\">{m_val:.4f}</span></td>"
            f"<td class=\"num\"><span class=\"pill\" style=\"color:{_score_color(h_val)}\">{h_val:.4f}</span></td>"
            "</tr>"
        )

    improvement_cards = []
    for item in improvements:
        sev = html.escape(item.get("severity", "low"), quote=True)
        area = html.escape(item.get("area", ""), quote=True)
        title = html.escape(item.get("title", ""), quote=True)
        metric = html.escape(item.get("metric", ""), quote=True)
        action = html.escape(item.get("action", ""), quote=True)
        improvement_cards.append(
            f'<div class="imp-card sev-{sev}">'
            f'<div class="imp-head"><span class="badge badge-{sev}">{sev.upper()}</span><span class="imp-area">{area}</span></div>'
            f'<h3>{title}</h3>'
            f'<p class="imp-metric">{metric}</p>'
            f'<p class="imp-action">{action}</p>'
            '</div>'
        )

    miss_rows = []
    for miss in misses[:15]:
        miss_rows.append(
            "<tr>"
            f"<td><code>{html.escape(str(miss.get('category', '')), quote=True)}</code></td>"
            f"<td>{html.escape(str(miss.get('question', '')), quote=True)}</td>"
            f"<td><code>{html.escape(str(miss.get('answer', '')), quote=True)}</code></td>"
            "</tr>"
        )

    misses_section = ""
    if miss_rows:
        misses_section = (
            '<section class="card">'
            f'<h2>Sample Misses ({len(misses)} total)</h2>'
            '<table><thead><tr><th>Category</th><th>Question</th><th>Gold Answer</th></tr></thead>'
            f'<tbody>{"".join(miss_rows)}</tbody></table>'
            '</section>'
        )

    return f"""<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>{dataset} Benchmark Report — MemGo</title>
<style>
  :root {{
    color-scheme: dark;
    --bg: #070b14;
    --card: #10182c;
    --card-alt: #0c1324;
    --border: #1e2a45;
    --text: #e6eeff;
    --muted: #8ea0c2;
    --blue: #5ea1ff;
    --violet: #7c6bff;
    --green: #34d399;
    --amber: #fbbf24;
    --red: #f87171;
  }}
  * {{ box-sizing: border-box; }}
  body {{
    margin: 0;
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Inter, Roboto, sans-serif;
    background: var(--bg);
    color: var(--text);
    line-height: 1.5;
  }}
  .wrap {{ max-width: 1120px; margin: 0 auto; padding: 32px 24px 56px; }}
  header {{ display: flex; flex-wrap: wrap; justify-content: space-between; align-items: flex-end; gap: 16px; margin-bottom: 24px; }}
  h1 {{ margin: 0; font-size: 28px; letter-spacing: -0.02em; }}
  h2 {{ margin: 0 0 14px; font-size: 18px; }}
  h3 {{ margin: 6px 0; font-size: 15px; }}
  .meta {{ display: flex; flex-wrap: wrap; gap: 10px; font-size: 12px; color: var(--muted); }}
  .meta span {{ background: var(--card); border: 1px solid var(--border); padding: 4px 10px; border-radius: 999px; }}
  .kpis {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 14px; margin-bottom: 20px; }}
  .kpi {{ background: var(--card); border: 1px solid var(--border); border-radius: 14px; padding: 16px 18px; }}
  .kpi-label {{ font-size: 12px; color: var(--muted); text-transform: uppercase; letter-spacing: 0.04em; }}
  .kpi-val {{ font-size: 28px; font-weight: 700; margin-top: 6px; }}
  .card {{ background: var(--card); border: 1px solid var(--border); border-radius: 14px; padding: 20px 22px; margin-bottom: 20px; }}
  .grid-2 {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr)); gap: 20px; }}
  .legend {{ display: flex; gap: 18px; margin-bottom: 12px; font-size: 12px; color: var(--muted); }}
  .legend i {{ display: inline-block; width: 10px; height: 10px; border-radius: 3px; margin-right: 6px; vertical-align: middle; }}
  table {{ width: 100%; border-collapse: collapse; font-size: 13px; }}
  th, td {{ padding: 10px 12px; border-bottom: 1px solid var(--border); text-align: left; vertical-align: top; }}
  th {{ color: var(--muted); font-weight: 600; font-size: 12px; text-transform: uppercase; letter-spacing: 0.03em; }}
  .num {{ text-align: right; font-variant-numeric: tabular-nums; }}
  .pill {{ background: var(--card-alt); border: 1px solid var(--border); padding: 2px 8px; border-radius: 999px; font-weight: 600; }}
  code {{ background: #16213a; padding: 2px 6px; border-radius: 6px; font-size: 12px; color: #c6d4f2; }}
  .imp-grid {{ display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 14px; }}
  .imp-card {{ background: var(--card-alt); border: 1px solid var(--border); border-left: 4px solid var(--blue); border-radius: 10px; padding: 14px 16px; }}
  .imp-card.sev-high {{ border-left-color: var(--red); }}
  .imp-card.sev-medium {{ border-left-color: var(--amber); }}
  .imp-card.sev-low {{ border-left-color: var(--green); }}
  .imp-head {{ display: flex; justify-content: space-between; align-items: center; gap: 8px; }}
  .badge {{ font-size: 10px; font-weight: 700; padding: 2px 8px; border-radius: 999px; letter-spacing: 0.05em; }}
  .badge-high {{ background: rgba(248, 113, 113, 0.16); color: var(--red); }}
  .badge-medium {{ background: rgba(251, 191, 36, 0.16); color: var(--amber); }}
  .badge-low {{ background: rgba(52, 211, 153, 0.16); color: var(--green); }}
  .imp-area {{ font-size: 11px; color: var(--muted); }}
  .imp-metric {{ font-size: 12px; color: var(--blue); margin: 4px 0 8px; font-variant-numeric: tabular-nums; }}
  .imp-action {{ font-size: 13px; color: #c6d4f2; margin: 0; }}
  .muted {{ color: var(--muted); font-size: 13px; }}
</style>
</head>
<body>
<div class="wrap">
  <header>
    <div>
      <h1>{dataset} Benchmark Report</h1>
      <p class="muted" style="margin:4px 0 0">MemGo retrieval quality, latency profile, and improvement diagnostics</p>
    </div>
    <div class="meta">
      <span>Endpoint: {base_url}</span>
      <span>Consistency: {consistency}</span>
      <span>Top-K: {top_k}</span>
      <span>UTC: {timestamp}</span>
    </div>
  </header>

  <section class="kpis">
    <div class="kpi"><div class="kpi-label">Recall@{top_k}</div><div class="kpi-val" style="color:{_score_color(recall)}">{recall * 100:.1f}%</div></div>
    <div class="kpi"><div class="kpi-label">MRR</div><div class="kpi-val" style="color:{_score_color(mrr)}">{mrr:.3f}</div></div>
    <div class="kpi"><div class="kpi-label">Answer Hit@{top_k}</div><div class="kpi-val" style="color:{_score_color(hit)}">{hit * 100:.1f}%</div></div>
    <div class="kpi"><div class="kpi-label">Search p95</div><div class="kpi-val">{float(search_lat.get("p95_ms", 0.0)):.1f} ms</div></div>
    <div class="kpi"><div class="kpi-label">Questions</div><div class="kpi-val">{questions}</div></div>
  </section>

  <section class="card">
    <h2>Where We Need to Improve</h2>
    <div class="imp-grid">{"".join(improvement_cards)}</div>
  </section>

  <section class="card">
    <h2>Category Performance Chart</h2>
    {_render_category_chart_svg(by_category)}
  </section>

  <div class="grid-2">
    <section class="card">
      <h2>Breakdown by Category</h2>
      <table>
        <thead><tr><th>Category</th><th class="num">Count</th><th class="num">Recall@K</th><th class="num">MRR</th><th class="num">Answer Hit@K</th></tr></thead>
        <tbody>{"".join(cat_rows)}</tbody>
      </table>
    </section>

    <section class="card">
      <h2>Latency Breakdown (ms)</h2>
      <table>
        <thead><tr><th>Operation</th><th class="num">Avg</th><th class="num">p50</th><th class="num">p95</th><th class="num">p99</th></tr></thead>
        <tbody>
          <tr><td>Ingest</td><td class="num">{float(ingest_lat.get("avg_ms", 0.0)):.2f}</td><td class="num">{float(ingest_lat.get("p50_ms", 0.0)):.2f}</td><td class="num">{float(ingest_lat.get("p95_ms", 0.0)):.2f}</td><td class="num">{float(ingest_lat.get("p99_ms", 0.0)):.2f}</td></tr>
          <tr><td>Search</td><td class="num">{float(search_lat.get("avg_ms", 0.0)):.2f}</td><td class="num">{float(search_lat.get("p50_ms", 0.0)):.2f}</td><td class="num">{float(search_lat.get("p95_ms", 0.0)):.2f}</td><td class="num">{float(search_lat.get("p99_ms", 0.0)):.2f}</td></tr>
        </tbody>
      </table>
    </section>
  </div>

  {misses_section}
</div>
</body>
</html>
"""


def write_report(
    report_dir: Path,
    name: str,
    summary: Dict[str, Any],
    by_category: Dict[str, Dict[str, float]],
    misses: List[Dict[str, Any]],
) -> Tuple[Path, Path, Path]:
    report_dir.mkdir(parents=True, exist_ok=True)
    json_path = report_dir / f"{name}_report.json"
    md_path = report_dir / f"{name}_report.md"
    html_path = report_dir / f"{name}_report.html"
    improvements = analyze_improvements(summary, by_category, misses)

    payload = {
        "summary": summary,
        "by_category": by_category,
        "improvements": improvements,
        "sample_misses": misses[:15],
    }
    json_path.write_text(json.dumps(payload, indent=2), encoding="utf-8")

    lines = [
        f"# {summary['dataset']} Benchmark Report — MemGo",
        "",
        f"- **Endpoint:** `{summary['base_url']}`",
        f"- **Timestamp (UTC):** `{summary['timestamp']}`",
        f"- **Questions Evaluated:** `{summary['questions_evaluated']}`",
        f"- **Top-K:** `{summary['top_k']}`",
        f"- **Consistency:** `{summary['consistency']}`",
        "",
        "## Overall Metrics",
        "",
        "| Metric | Value |",
        "| :--- | :---: |",
        f"| **Session Recall@{summary['top_k']}** | **{summary['recall_at_k']:.4f}** |",
        f"| **MRR** | **{summary['mrr']:.4f}** |",
        f"| **Answer Hit@{summary['top_k']}** | **{summary['answer_hit_at_k']:.4f}** |",
        f"| Ingest Latency (p50 / p95 / p99) | {summary['ingest_latency']['p50_ms']} / {summary['ingest_latency']['p95_ms']} / {summary['ingest_latency']['p99_ms']} ms |",
        f"| Search Latency (p50 / p95 / p99) | {summary['search_latency']['p50_ms']} / {summary['search_latency']['p95_ms']} / {summary['search_latency']['p99_ms']} ms |",
        "",
        "## Where We Need to Improve",
        "",
    ]
    for item in improvements:
        lines.append(
            f"- **[{item['severity'].upper()}] {item['area']} — {item['title']}** ({item['metric']}): {item['action']}"
        )

    lines.extend([
        "",
        "## Breakdown by Category",
        "",
        "| Category | Count | Recall@K | MRR | Answer Hit@K |",
        "| :--- | :---: | :---: | :---: | :---: |",
    ])
    for cat in sorted(by_category):
        row = by_category[cat]
        lines.append(
            f"| `{cat}` | {int(row['count'])} | {row['recall_at_k']:.4f} | {row['mrr']:.4f} | {row['answer_hit_at_k']:.4f} |"
        )

    if misses:
        lines.extend(["", "## Sample Misses", ""])
        for miss in misses[:10]:
            lines.append(f"- **[{miss['category']}]** Q: {miss['question']} | Gold: `{miss['answer']}`")

    md_path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    html_path.write_text(render_html_report(summary, by_category, misses, improvements), encoding="utf-8")
    return json_path, md_path, html_path


def default_base_url() -> str:
    return os.environ.get("BASE_URL", "http://localhost:8080")

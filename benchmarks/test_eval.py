import json
import tempfile
import unittest
from pathlib import Path

from eval_common import (
    analyze_improvements,
    answer_hit,
    extract_memory_id,
    latency_summary,
    resolve_relative_dates,
    session_recall_and_rr,
    split_evidence_ids,
    stratified_sample,
    write_report,
)
from run_locomo import build_topic_links, format_turn_content


class TestEvalCommon(unittest.TestCase):
    def test_answer_hit_exact_and_token_overlap(self):
        self.assertTrue(answer_hit("Pune, India", ["User lives in Pune India since 2020"]))
        self.assertTrue(answer_hit("Go concurrency", ["prefers concurrency using Go channels"]))
        self.assertFalse(answer_hit("Rust async", ["prefers Go concurrency"]))

    def test_session_recall_and_rr(self):
        recall, rr = session_recall_and_rr(["s2", "s4"], ["s1", "s2", "s3"])
        self.assertAlmostEqual(recall, 0.5)
        self.assertAlmostEqual(rr, 0.5)

        recall_miss, rr_miss = session_recall_and_rr(["s9"], ["s1", "s2"])
        self.assertEqual(recall_miss, 0.0)
        self.assertEqual(rr_miss, 0.0)

    def test_resolve_relative_dates(self):
        out = resolve_relative_dates("I went to support group yesterday and painted last year.", "1:56 pm on 8 May, 2023")
        self.assertIn("7 May 2023", out)
        self.assertIn("2022", out)

        out2 = resolve_relative_dates("I ran a race last sunday.", "1:14 pm on 25 May, 2023")
        self.assertIn("the sunday before 25 May 2023", out2)
        self.assertIn("21 May 2023", out2)

    def test_extract_memory_id(self):
        self.assertEqual(extract_memory_id({"memory": {"id": "m-1"}, "event_id": 2}), "m-1")
        self.assertEqual(extract_memory_id({"id": "m-2"}), "m-2")
        self.assertEqual(extract_memory_id({}), "")

    def test_build_topic_links_chains_shared_topics(self):
        records = [
            ("m1", "session_1", "Caroline loves pottery classes"),
            ("m2", "session_2", "Caroline went swimming"),
            ("m3", "session_3", "Caroline finished her pottery mug"),
        ]
        self.assertEqual(build_topic_links(records, {"caroline"}), [("m1", "m3")])

    def test_format_turn_content(self):
        self.assertEqual(format_turn_content("[May 1] ", "Alice", "Hi", []), "[May 1] Alice: Hi")
        self.assertEqual(
            format_turn_content("[May 1] ", "Bob", "Yes!", ["Alice: Do you like Go?"]),
            "[May 1] Alice: Do you like Go? | Bob: Yes!",
        )

    def test_split_evidence_ids(self):
        self.assertEqual(split_evidence_ids(["D1:3", "D8:6; D9:17", "  "]), ["D1:3", "D8:6", "D9:17"])

    def test_stratified_sample_balances_categories(self):
        entries = (
            [{"question_type": "a", "i": i} for i in range(10)]
            + [{"question_type": "b", "i": i} for i in range(10)]
            + [{"question_type": "c", "i": i} for i in range(10)]
        )
        sampled = stratified_sample(entries, "question_type", 6)
        counts = {}
        for item in sampled:
            counts[item["question_type"]] = counts.get(item["question_type"], 0) + 1
        self.assertEqual(counts, {"a": 2, "b": 2, "c": 2})

    def test_latency_summary(self):
        stats = latency_summary([10.0, 20.0, 30.0, 40.0])
        self.assertEqual(stats["count"], 4)
        self.assertEqual(stats["avg_ms"], 25.0)
        self.assertEqual(stats["p50_ms"], 30.0)

    def test_analyze_improvements_flags_weak_categories_and_latency(self):
        summary = {
            "recall_at_k": 0.72,
            "mrr": 0.40,
            "search_latency": {"p95_ms": 850.0},
            "ingest_latency": {"p95_ms": 1200.0},
        }
        by_cat = {
            "temporal": {"count": 5, "recall_at_k": 0.4, "mrr": 0.25, "answer_hit_at_k": 0.35},
            "single-hop": {"count": 5, "recall_at_k": 0.9, "mrr": 0.85, "answer_hit_at_k": 0.9},
        }
        findings = analyze_improvements(summary, by_cat, [])
        areas = [item["area"] for item in findings]
        self.assertIn("Category: temporal", areas)
        self.assertNotIn("Category: single-hop", areas)
        self.assertIn("Ranking Quality", areas)
        self.assertIn("Search Latency", areas)
        self.assertIn("Ingest Latency", areas)

    def test_write_report_creates_json_md_and_html(self):
        with tempfile.TemporaryDirectory() as tmp:
            summary = {
                "dataset": "LoCoMo",
                "base_url": "http://localhost:8080",
                "timestamp": "2026-12-21T00:00:00+00:00",
                "questions_evaluated": 2,
                "top_k": 10,
                "consistency": "eventual",
                "recall_at_k": 0.75,
                "mrr": 0.6,
                "answer_hit_at_k": 0.8,
                "ingest_latency": {"avg_ms": 12, "p50_ms": 10, "p95_ms": 20, "p99_ms": 30},
                "search_latency": {"avg_ms": 55, "p50_ms": 50, "p95_ms": 90, "p99_ms": 120},
            }
            by_cat = {
                "single-hop": {"count": 2, "recall_at_k": 0.75, "mrr": 0.6, "answer_hit_at_k": 0.8},
            }
            misses = [{"category": "multi-hop", "question": "Where <script>alert(1)</script>?", "answer": "Pune"}]
            json_path, md_path, html_path = write_report(Path(tmp), "locomo", summary, by_cat, misses)

            self.assertTrue(json_path.exists())
            self.assertTrue(md_path.exists())
            self.assertTrue(html_path.exists())
            parsed = json.loads(json_path.read_text(encoding="utf-8"))
            self.assertEqual(parsed["summary"]["dataset"], "LoCoMo")
            self.assertIn("improvements", parsed)
            md_text = md_path.read_text(encoding="utf-8")
            self.assertIn("# LoCoMo Benchmark Report", md_text)
            self.assertIn("## Where We Need to Improve", md_text)
            self.assertIn("single-hop", md_text)
            html_text = html_path.read_text(encoding="utf-8")
            self.assertIn("LoCoMo Benchmark Report", html_text)
            self.assertIn("Where We Need to Improve", html_text)
            self.assertIn("<svg", html_text)
            self.assertNotIn("<script>alert(1)</script>", html_text)
            self.assertIn("&lt;script&gt;alert(1)&lt;/script&gt;", html_text)


if __name__ == "__main__":
    unittest.main()

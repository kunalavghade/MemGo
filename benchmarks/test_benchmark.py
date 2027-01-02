import unittest

from benchmark import by_category, final_answer, measure_answers, render, said_at, turn_text


class ScriptedModel:
    model = "scripted"

    def __init__(self, verdict):
        self.verdict = verdict

    def ask(self, system, user):
        return self.verdict if "grade answers" in system else "Lisbon"


def result(category, recall):
    return {"category": category, "question": "Where?", "expected": "Lisbon", "memories": ["Lives in Lisbon"], "recall": recall}


class BenchmarkTest(unittest.TestCase):
    def test_unanswerable_questions_are_not_graded(self):
        graded = measure_answers(ScriptedModel("CORRECT"), [result(4, 1.0), result(5, 0.0)], 10)
        self.assertEqual([(row["category"], row["correct"]) for row in graded], [(4, True)])

    def test_incorrect_is_not_read_as_correct(self):
        self.assertFalse(measure_answers(ScriptedModel("INCORRECT"), [result(4, 1.0)], 1)[0]["correct"])

    def test_only_the_final_line_is_graded(self):
        self.assertEqual(final_answer("She said yesterday.\nAnswer: 7 May 2023"), "7 May 2023")
        self.assertEqual(final_answer("7 May 2023"), "7 May 2023")

    def test_photos_and_times_are_stored(self):
        self.assertEqual(turn_text({"text": "Look!", "blip_caption": "a red cup"}), "Look! [shares a photo: a red cup]")
        self.assertEqual(said_at("1:56 pm on 8 May, 2023"), "2023-05-08T13:56:00Z")

    def test_report_shows_each_question_type(self):
        rows = by_category([result(4, 1.0), result(4, 0.0), result(2, 1.0)], "recall")
        self.assertEqual(rows["single-hop"], {"score": 0.5, "questions": 2})
        text = render({
            "time": "now", "conversations": 1, "speed": {"index": {"per_second": 5}},
            "retrieval": {"recall": 0.5, "mrr": 0.5, "questions": 3, "p50_ms": 1, "p95_ms": 2, "degraded": 0, "by_category": rows},
        })
        self.assertIn("| single-hop | 50.0% | 2 |", text)


if __name__ == "__main__":
    unittest.main()

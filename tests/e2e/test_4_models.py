import unittest

from stack import TenantCase, eventually


class LanguageModel(TenantCase):
    def extract(self, text, **fields):
        reply = self.request("POST", "/v1/memories/extract", {"text": text, **fields})
        self.assertEqual(reply.status, 202, reply.body)

    def test_facts_are_extracted_from_a_conversation(self):
        self.extract("Hi, I'm Tomas. I moved to Lisbon last year and I work as a marine biologist.", agent_id="assistant")

        def knows_lisbon():
            return [fact for fact in self.found("Where does Tomas live?", agent_id="assistant") if "Lisbon" in fact]

        self.assertTrue(eventually(knows_lisbon, "fact extraction"))
        self.assertEqual(self.found("Where does Tomas live?", agent_id="someone-else"), [])


if __name__ == "__main__":
    unittest.main()

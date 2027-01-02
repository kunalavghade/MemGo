import json
import shutil
import struct
import subprocess
import unittest

from stack import ADMIN_KEY, GRPC_ADDR, TenantCase, compose, eventually

FACTS = [
    "Maria is allergic to peanuts",
    "The team deploys to production every Thursday",
    "Maria adopted a greyhound called Comet",
    "The office moved to the fourth floor in March",
    "The backup server keeps thirty days of snapshots",
]


class Search(TenantCase):
    def remember_facts(self, **fields):
        last = None
        for fact in FACTS:
            last = self.remember(fact, **fields)
        self.wait_until_indexed(last)
        return last

    def test_finds_memories_by_meaning(self):
        self.remember_facts()
        questions = {
            "What food must she avoid?": FACTS[0],
            "When do we release new versions?": FACTS[1],
            "Does she have a pet?": FACTS[2],
        }
        for question, answer in questions.items():
            self.assertIn(answer, self.found(question, limit=2), question)

    def test_a_write_is_searchable_right_away(self):
        for number in range(5):
            last = self.remember(f"Locker {number} belongs to visitor {number}")
            self.assertIn(f"Locker {number} belongs to visitor {number}", self.found(f"locker {number}", last))

    def test_agents_and_tenants_do_not_see_each_other(self):
        self.remember("Agent one likes tea", agent_id="one")
        last = self.remember("Agent two likes coffee", agent_id="two")
        self.wait_until_indexed(last)
        self.assertEqual(self.found("What drink?", agent_id="one"), ["Agent one likes tea"])
        other = self.request("POST", "/v1/memories/search", {"query": "drink"}, tenant="00000000-0000-4000-8000-00000000dead")
        self.assertEqual(other["items"], [])

    def test_metadata_filter(self):
        self.remember("Paris in spring", metadata={"trip": "2025"})
        last = self.remember("Paris in autumn", metadata={"trip": "2026"})
        self.wait_until_indexed(last)
        self.assertEqual(self.found("Paris", filter={"trip": "2026"}), ["Paris in autumn"])

    def test_linked_memories_are_pulled_in(self):
        source = self.remember("Project Heron starts in June")
        target = self.remember("Budget approval came from Priya")
        link = {"related_memory_id": target["memory"]["id"], "relation_type": "DEPENDS_ON"}
        path = f"/v1/memories/{source['memory']['id']}/links"
        self.assertEqual(self.request("POST", path, link).status, 201)
        self.wait_until_indexed(target)
        self.assertIn("Budget approval came from Priya", self.found("Project Heron"))

    def test_feedback_moves_the_score(self):
        last = self.remember("Works best in the morning")
        self.wait_until_indexed(last)
        before = self.search("When does work go best?")["items"][0]["score"]
        path = f"/v1/memories/{last['memory']['id']}/feedback"
        self.assertEqual(self.request("POST", path, {"helpful": False}).status, 200)
        self.assertLess(self.search("When does work go best?")["items"][0]["score"], before)

    def test_mcp_server_saves_and_finds(self):
        def message(number, method, params):
            return json.dumps({"jsonrpc": "2.0", "id": number, "method": method, "params": params})

        def talk(*messages):
            lines = [message(1, "initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "e2e", "version": "1"}})]
            lines.append(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}))
            lines += [message(number, "tools/call", params) for number, params in enumerate(messages, start=2)]
            return compose(
                "run", "--rm", "-T", "--no-deps", "api", "mcp", "--url", "http://api:8080", "--tenant", self.tenant,
                stdin="\n".join(lines) + "\n",
            )

        self.assertNotIn('"isError":true', talk({"name": "save_memory", "arguments": {"content": "The spare key is under the fern"}}))
        eventually(lambda: "under the fern" in talk({"name": "search_memory", "arguments": {"query": "where is the spare key"}}), "MCP search")

    def test_grpc_checks_the_key_and_answers(self):
        curl = shutil.which("curl")
        if "HTTP2" not in subprocess.run([curl, "--version"], capture_output=True, text=True).stdout:
            self.skipTest("this curl has no HTTP/2")
        memory_id = self.remember("Reached over gRPC")["memory"]["id"]
        payload = json.dumps({"tenant_id": self.tenant, "id": memory_id}).encode()

        def get_memory(*headers):
            command = [curl, "-s", "-m", "10", "--http2-prior-knowledge", "--data-binary", "@-", "-H", "Content-Type: application/grpc+json", "-H", "TE: trailers"]
            for header in headers:
                command += ["-H", header]
            command.append(f"http://{GRPC_ADDR}/memgo.v1.MemoryService/GetMemory")
            return subprocess.run(command, input=b"\0" + struct.pack(">I", len(payload)) + payload, capture_output=True).stdout

        self.assertIn(b"Reached over gRPC", get_memory(f"Authorization: Bearer {ADMIN_KEY}"))
        self.assertNotIn(b"Reached over gRPC", get_memory())


if __name__ == "__main__":
    unittest.main()

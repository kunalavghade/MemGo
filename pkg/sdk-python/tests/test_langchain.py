import unittest

from fakes import FakeClient

try:
    from memgo.integrations.langchain import MemGoRetriever, memgo_tools
except ImportError as err:
    raise unittest.SkipTest(f"langchain-core is not installed: {err}")

from memgo.integrations import MemoryScope


class TestLangChain(unittest.TestCase):
    def test_retriever_returns_documents_from_its_scope(self):
        client = FakeClient()
        retriever = MemGoRetriever(client=client, scope=MemoryScope(agent_id="a-1"), limit=3)

        documents = retriever.invoke("what do they drink?")

        self.assertEqual((documents[0].id, documents[0].page_content), ("m-1", "likes tea"))
        self.assertEqual(documents[0].metadata, {"topic": "drinks", "memory_type": "semantic", "score": 0.9})
        self.assertEqual((client.calls[0][1]["agent_id"], client.calls[0][1]["limit"]), ("a-1", 3))

    def test_tools_search_and_save(self):
        client = FakeClient()
        tools = {tool.name: tool for tool in memgo_tools(client, MemoryScope(namespace="n-1"))}

        self.assertEqual(tools["search_memories"].invoke({"query": "drink"}), ["likes tea"])
        self.assertEqual(tools["save_memory"].invoke({"content": "likes tea"}), "m-1")
        self.assertEqual((client.calls[1][1]["content"], client.calls[1][1]["namespace"]), ("likes tea", "n-1"))


if __name__ == "__main__":
    unittest.main()

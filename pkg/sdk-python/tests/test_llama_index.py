import unittest

from fakes import FakeClient

try:
    from llama_index.core.base.llms.types import ChatMessage

    from memgo.integrations.llama_index import MemGoMemoryBlock, MemGoRetriever
except ImportError as err:
    raise unittest.SkipTest(f"llama-index-core is not installed: {err}")

from memgo.integrations import MemoryScope


class TestLlamaIndex(unittest.IsolatedAsyncioTestCase):
    async def test_retriever_returns_scored_nodes(self):
        retriever = MemGoRetriever(FakeClient(), limit=3)
        for nodes in (retriever.retrieve("drink"), await retriever.aretrieve("drink")):
            self.assertEqual((nodes[0].node.get_content(), nodes[0].score), ("likes tea", 0.9))

    async def test_memory_block_stores_messages_and_recalls(self):
        client = FakeClient()
        block = MemGoMemoryBlock(client=client, scope=MemoryScope(session_id="s-1"))

        await block.aput([ChatMessage(role="user", content="I like tea")])
        recalled = await block.aget([ChatMessage(role="user", content="drink?")])

        self.assertEqual(client.calls[0][1]["content"], "user: I like tea")
        self.assertEqual(client.calls[0][1]["session_id"], "s-1")
        self.assertIn("- likes tea", recalled)
        self.assertEqual(await block.aget([]), "")


if __name__ == "__main__":
    unittest.main()

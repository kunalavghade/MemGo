import unittest

from fakes import FakeClient

try:
    from autogen_core.memory import MemoryContent, MemoryMimeType
    from autogen_core.model_context import BufferedChatCompletionContext
    from autogen_core.models import UserMessage

    from memgo.integrations.autogen import MemGoMemory
except ImportError as err:
    raise unittest.SkipTest(f"autogen-core is not installed: {err}")


class TestAutoGen(unittest.IsolatedAsyncioTestCase):
    async def test_relevant_memories_are_added_to_the_context(self):
        context = BufferedChatCompletionContext(buffer_size=5)
        await context.add_message(UserMessage(content="drink?", source="user"))

        result = await MemGoMemory(FakeClient()).update_context(context)

        messages = await context.get_messages()
        self.assertEqual(result.memories.results[0].content, "likes tea")
        self.assertIn("- likes tea", messages[-1].content)

    async def test_add_stores_text_and_rejects_other_content(self):
        client = FakeClient()
        memory = MemGoMemory(client)
        await memory.add(MemoryContent(content="likes tea", mime_type=MemoryMimeType.TEXT, metadata={"k": 1}))
        self.assertEqual((client.calls[0][1]["content"], client.calls[0][1]["metadata"]), ("likes tea", {"k": 1}))
        with self.assertRaises(ValueError):
            await memory.add(MemoryContent(content={"a": 1}, mime_type=MemoryMimeType.JSON))


if __name__ == "__main__":
    unittest.main()

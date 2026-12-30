from typing import List

from langchain_core.callbacks import CallbackManagerForRetrieverRun
from langchain_core.documents import Document
from langchain_core.retrievers import BaseRetriever
from langchain_core.tools import BaseTool, StructuredTool
from pydantic import ConfigDict, Field

from ..client import MemGoClient
from .scope import MemoryScope, recall


class MemGoRetriever(BaseRetriever):
    model_config = ConfigDict(arbitrary_types_allowed=True)

    client: MemGoClient
    scope: MemoryScope = Field(default_factory=MemoryScope)
    limit: int = 10

    def _get_relevant_documents(
        self, query: str, *, run_manager: CallbackManagerForRetrieverRun
    ) -> List[Document]:
        documents = []
        for item in recall(self.client, self.scope, query, self.limit):
            memory = item["memory"]
            metadata = {
                **(memory.get("metadata") or {}),
                "memory_type": memory.get("memory_type"),
                "score": item.get("score"),
            }
            documents.append(
                Document(
                    id=memory["id"], page_content=memory["content"], metadata=metadata
                )
            )
        return documents


def memgo_tools(
    client: MemGoClient, scope: MemoryScope = MemoryScope(), limit: int = 5
) -> List[BaseTool]:
    def search_memories(query: str) -> List[str]:
        items = recall(client, scope, query, limit)
        return [item["memory"]["content"] for item in items]

    def save_memory(content: str) -> str:
        created = client.create(content, memory_type="semantic", **scope.as_arguments())
        return str(created["memory"]["id"])

    return [
        StructuredTool.from_function(
            search_memories,
            name="search_memories",
            description="Search long-term memory for facts about the user or task.",
        ),
        StructuredTool.from_function(
            save_memory,
            name="save_memory",
            description="Save one lasting fact to long-term memory.",
        ),
    ]

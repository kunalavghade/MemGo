import asyncio
from typing import Any, List, Optional

from llama_index.core.base.llms.types import ChatMessage
from llama_index.core.bridge.pydantic import ConfigDict, Field
from llama_index.core.memory import BaseMemoryBlock
from llama_index.core.retrievers import BaseRetriever
from llama_index.core.schema import NodeWithScore, QueryBundle, TextNode

from ..client import MemGoClient
from .scope import MemoryScope, as_notes, recall


class MemGoRetriever(BaseRetriever):
    def __init__(
        self,
        client: MemGoClient,
        scope: MemoryScope = MemoryScope(),
        limit: int = 10,
        **kwargs: Any,
    ) -> None:
        self._client = client
        self._scope = scope
        self._limit = limit
        super().__init__(**kwargs)

    def _retrieve(self, query_bundle: QueryBundle) -> List[NodeWithScore]:
        items = recall(self._client, self._scope, query_bundle.query_str, self._limit)
        return [
            NodeWithScore(
                node=TextNode(
                    id_=item["memory"]["id"],
                    text=item["memory"]["content"],
                    metadata=item["memory"].get("metadata") or {},
                ),
                score=item.get("score"),
            )
            for item in items
        ]

    async def _aretrieve(self, query_bundle: QueryBundle) -> List[NodeWithScore]:
        return await asyncio.to_thread(self._retrieve, query_bundle)


class MemGoMemoryBlock(BaseMemoryBlock[str]):
    model_config = ConfigDict(arbitrary_types_allowed=True)

    name: str = "MemGo"
    client: MemGoClient
    scope: MemoryScope = Field(default_factory=MemoryScope)
    limit: int = 5

    async def _aget(
        self, messages: Optional[List[ChatMessage]] = None, **block_kwargs: Any
    ) -> str:
        if not messages:
            return ""
        query = messages[-1].content or ""
        items = await asyncio.to_thread(
            recall, self.client, self.scope, query, self.limit
        )
        return as_notes([item["memory"]["content"] for item in items])

    async def _aput(self, messages: List[ChatMessage]) -> None:
        for message in messages:
            if not message.content:
                continue
            await asyncio.to_thread(
                self.client.create,
                f"{message.role.value}: {message.content}",
                **self.scope.as_arguments(),
            )

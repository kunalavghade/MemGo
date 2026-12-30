import asyncio
from typing import Any, Optional, Union

from autogen_core import CancellationToken
from autogen_core.memory import (
    Memory,
    MemoryContent,
    MemoryMimeType,
    MemoryQueryResult,
    UpdateContextResult,
)
from autogen_core.model_context import ChatCompletionContext
from autogen_core.models import SystemMessage

from ..client import MemGoClient
from .scope import MemoryScope, as_notes, recall


class MemGoMemory(Memory):
    def __init__(
        self,
        client: MemGoClient,
        scope: MemoryScope = MemoryScope(),
        limit: int = 5,
    ) -> None:
        self._client = client
        self._scope = scope
        self._limit = limit

    async def update_context(
        self, model_context: ChatCompletionContext
    ) -> UpdateContextResult:
        messages = await model_context.get_messages()
        latest = messages[-1].content if messages else ""
        found = await self.query(latest if isinstance(latest, str) else "")
        notes = as_notes([str(memory.content) for memory in found.results])
        if notes:
            await model_context.add_message(SystemMessage(content=notes))
        return UpdateContextResult(memories=found)

    async def query(
        self,
        query: Union[str, MemoryContent],
        cancellation_token: Optional[CancellationToken] = None,
        **kwargs: Any,
    ) -> MemoryQueryResult:
        text = query if isinstance(query, str) else str(query.content)
        items = await asyncio.to_thread(
            recall, self._client, self._scope, text, self._limit
        )
        return MemoryQueryResult(
            results=[
                MemoryContent(
                    content=item["memory"]["content"],
                    mime_type=MemoryMimeType.TEXT,
                    metadata={"id": item["memory"]["id"], "score": item.get("score")},
                )
                for item in items
            ]
        )

    async def add(
        self,
        content: MemoryContent,
        cancellation_token: Optional[CancellationToken] = None,
    ) -> None:
        if not isinstance(content.content, str):
            raise ValueError("MemGo stores text memories only")
        await asyncio.to_thread(
            self._client.create,
            content.content,
            memory_type="semantic",
            metadata=content.metadata,
            **self._scope.as_arguments(),
        )

    async def clear(self) -> None:
        raise NotImplementedError(
            "MemGo does not clear memories through an agent; delete them by id"
        )

    async def close(self) -> None:
        return None

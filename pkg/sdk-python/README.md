# MemGo Python SDK

Standard library only. Framework adapters are optional extras.

```bash
pip install "memgo-sdk[langchain] @ git+https://github.com/kunalavghade/MemGo#subdirectory=pkg/sdk-python"
```

```python
from memgo import MemGoClient

client = MemGoClient("http://localhost:8080", tenant_id="acme", api_key="...")
client.create("prefers aisle seats", memory_type="preference")
client.search("seating")
```

Every adapter takes a `MemoryScope`, which limits reads and writes to one tenant, agent, namespace or session.

| Framework | Extra | Classes |
|---|---|---|
| LangChain, LangGraph | `langchain` | `MemGoRetriever`, `memgo_tools` |
| LlamaIndex | `llama-index` | `MemGoRetriever`, `MemGoMemoryBlock` |
| AutoGen | `autogen` | `MemGoMemory` |

```python
from memgo.integrations import MemoryScope
from memgo.integrations.langchain import memgo_tools

tools = memgo_tools(client, MemoryScope(agent_id="support-bot"))
```

Run the tests from this folder with `PYTHONPATH=. python -m unittest discover -s tests -v`. Adapter tests are skipped when their framework is not installed.

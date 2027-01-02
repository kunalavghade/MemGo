# Language models

> MemGo uses AI models through small adapters, so you can change provider with a setting.

## Two different jobs

```mermaid
flowchart LR
    subgraph E["Embedding model: needed for search by meaning"]
        T["Text"] --> N["List of numbers"]
    end
    subgraph C["Chat model: optional"]
        X["Conversation"] --> F["Facts"]
        Y["Two conflicting facts"] --> Z["A decision"]
    end
```

| Job | Used when | Without it |
|---|---|---|
| Embedding | Indexing a memory, and searching | Search by words still works |
| Chat | Extracting facts, settling conflicts, summarising | Apps save memories themselves |

## One plug, many providers

```mermaid
flowchart TB
    M["MemGo"] --> R["Provider chosen<br/>in the settings"]
    R --> L["On your machine:<br/>Ollama, llama.cpp"]
    R --> H["Hosted: OpenAI, Gemini, Cohere,<br/>Hugging Face, Grok, Anthropic (chat)"]
```

## From question to numbers

```mermaid
flowchart TB
    Q["Question"] --> C{"Asked<br/>recently?"}
    C -- yes --> V["Reuse the numbers"]
    C -- no --> P["Add the hint this<br/>model expects"]
    P --> A["Ask the model"]
    A --> S["Remember the result"]
    S --> V
```

Some models give better results when told whether a text is a question or a stored note. MemGo knows the hint for common models and adds it for you.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| The model is slow during a search | The search stops waiting and uses words only. The late result is still remembered for next time |
| The model is down during indexing | The task is retried, and nothing is lost |
| Too many questions arrive at once | Waiting questions are limited, and extra ones use words only |

## Why it is built this way

- **Models are reached over the network.** They can run anywhere, on your machine or in the cloud, and MemGo stays small.
- **Each set of numbers is labelled with its model.** Numbers from different models cannot be compared, so they are never mixed. Changing model means indexing again.

## Where to look

`internal/llm` for providers and the cache, and `llmcpp` for the OpenAI-style connection.

**Related:** [Search](search.md), [Background workers](background-workers.md)

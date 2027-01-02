# The big picture

AI assistants forget everything between conversations. MemGo gives them a memory: an app saves what matters, and later asks for what is relevant.

## Who uses it

```mermaid
flowchart LR
    App["Your app or AI agent"]
    Ops["Person running MemGo"]
    MemGo(["MemGo"])
    DB[("PostgreSQL<br/>the source of truth")]
    Extra[("Optional databases<br/>Qdrant, Milvus, Chroma,<br/>Weaviate, Pinecone, Neo4j")]
    AI["Language models<br/>local or cloud"]
    App -- "save, search, forget" --> MemGo
    Ops -- "settings, dashboard, metrics" --> MemGo
    MemGo -- "every memory and its history" --> DB
    MemGo -. "search copies" .-> Extra
    MemGo -- "turn text into numbers,<br/>pull out facts" --> AI
```

*MemGo sits between your app, your databases and your models. Dotted lines are optional.*

## The parts

```mermaid
flowchart TB
    Client["Apps, SDKs, MCP tools"]
    subgraph Fast["Fast side: answers right away"]
        GW["Gateway"]
        SE["Search"]
        HI["History"]
    end
    subgraph Slow["Slow side: works in the background"]
        Q["Task queues"]
        W["Workers"]
    end
    subgraph Data["Data"]
        PG[("PostgreSQL")]
        IDX[("Search indexes:<br/>meaning, words, links")]
    end
    AI["Language models"]
    Client --> GW
    GW -- "save" --> HI
    GW -- "find" --> SE
    HI -- "memory + event + task,<br/>all or nothing" --> PG
    PG --- Q
    Q --> W
    W -- "update" --> IDX
    W <--> AI
    SE --> IDX
    SE --> PG
    SE -- "meaning of the question" --> AI
```

*The fast side never waits for slow AI work when saving. It writes the memory down, leaves a task, and answers.*

| Part | Its one job |
|---|---|
| Gateway | Check who is asking, then send the request to the right place |
| History | Save a change and the record of that change together |
| Task queues | Hold work safely until a worker takes it |
| Workers | Do the slow work: embeddings, facts, clean-up |
| Search | Combine several ways of looking and return the best matches |
| Storage | Hide the differences between databases |
| Language models | Hide the differences between AI providers |

## The life of a memory

```mermaid
sequenceDiagram
    autonumber
    participant App
    participant Gateway
    participant DB as PostgreSQL
    participant Worker
    participant AI as Embedding model
    App->>Gateway: Remember "Prefers tea"
    Gateway->>DB: Save memory, event and task together
    DB-->>Gateway: Saved
    Gateway-->>App: Done (a few milliseconds)
    Note over Worker: Wakes up, or checks the queue
    Worker->>DB: Take the task
    Worker->>AI: What does this text mean?
    AI-->>Worker: A list of numbers
    Worker->>DB: Update the search indexes
    App->>Gateway: What does the user like to drink?
    Gateway-->>App: "Prefers tea"
```

*Saving and indexing are separate. A search made right after saving can ask to wait until the memory is indexed.*

## Four ideas that explain most of the design

### 1. One source of truth

PostgreSQL holds every memory and the full list of changes. Search indexes are only copies. If one is lost or replaced, MemGo can build it again.

```mermaid
flowchart LR
    Truth[("Memories + events<br/>(the truth)")] -- "can always rebuild" --> V[("Meaning index")]
    Truth -- "can always rebuild" --> L[("Word index")]
    Truth -- "can always rebuild" --> G[("Link index")]
```

### 2. All or nothing

A memory, its history event and its background task are written in one step. Either all three exist or none do. A crash in the middle leaves nothing broken.

### 3. Work can be repeated safely

A worker can die at any moment, so any task may run twice. Tasks are written so that the second run changes nothing extra.

### 4. Bend, don't break

If an index or model is slow, search carries on with what it has and says what was missing.

```mermaid
flowchart TD
    Q["A search arrives"] --> A{"Meaning search<br/>working?"}
    A -- yes --> B["Use meaning and words"]
    A -- no --> C["Use words only"]
    B --> R["Answer"]
    C --> R2["Answer, and name<br/>what was missing"]
```

## One program, any size

The same program can do everything in one process, or be split up.

```mermaid
flowchart LR
    subgraph Small["Laptop or small server"]
        One["MemGo<br/>everything in one process"] --> P1[("PostgreSQL")]
    end
    subgraph Large["Bigger deployment"]
        F1["Gateway"] --> P2[("PostgreSQL")]
        F2["Gateway"] --> P2
        W1["Worker"] --> P2
        W2["Worker"] --> P2
        W3["Worker"] --> P2
    end
```

*Gateways and workers keep nothing important in their own memory, so you can add or remove them freely. They meet only through PostgreSQL.*

## What MemGo does not do yet

- Images, audio, video and PDFs. Today it stores text.
- Spread one customer's data over several PostgreSQL servers.
- Erase a customer's copies from outside databases. Erasing clears PostgreSQL, and search stops returning the copies, but they must be removed from the outside database by hand.
- Write the final answer for your user. It returns memories, and your app's model writes the answer.

The [roadmap](../roadmap.md) lists what is planned.

**Next:** pick a module from [the map](README.md#the-map).

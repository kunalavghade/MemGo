# Startup and deployment

> One program. A setting decides which parts of it run.

## Starting up

```mermaid
flowchart TD
    A["Read settings"] --> B{"Do they<br/>make sense?"}
    B -- no --> X["Stop and list<br/>every problem"]
    B -- yes --> C["Connect to databases<br/>and upgrade their structure"]
    C --> D["Connect to models"]
    D --> E{"Role"}
    E -- "all" --> F["Gateway and workers"]
    E -- "frontend" --> G["Gateway only"]
    E -- "worker" --> H["Workers only"]
```

## Stopping

```mermaid
flowchart LR
    S["Told to stop"] --> A["Take no new work"] --> B["Finish requests,<br/>hand tasks back"] --> C["Save counters<br/>and traces"] --> D["Exit"]
```

## Ways to run it

| Way | For |
|---|---|
| One program with no database | A quick look. Nothing is kept |
| `./memgo.sh start` | Everything on your machine in Docker, close to a real setup |
| Docker Compose | One server, with optional databases |
| Helm | Kubernetes, with gateways and workers scaled separately |

## The local setup

```mermaid
flowchart LR
    You["You"] --> API["Gateway"]
    API --> PG[("PostgreSQL")]
    W1["Worker 1"] --> PG
    W2["Worker 2"] --> PG
    API --> OL["Ollama on your machine"]
    W1 --> OL
    W2 --> OL
```

## Other commands

| Command | Use it to |
|---|---|
| `memgo backfill` | Fill or refresh a search index from the history |
| `memgo repair` | Restore missing memories and retry failed tasks |
| `memgo mcp` | Give an AI assistant access |

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| A setting is wrong | MemGo refuses to start and names every wrong setting at once |
| The gateway is busy but the queue is empty | Add gateways |
| The queue keeps growing | Add workers. On Kubernetes this can happen by itself, based on queue length |

## Why it is built this way

- **One program, not many services.** Easy to try and easy to run, and you can still split it up later without changing anything else.
- **The image holds only MemGo.** There is no shell or other tools inside, so there is less to attack and less to update.

## Where to look

`cmd/memgo`, `internal/config`, and `deployments`. Setup is in the [Docker guide](../../docker.md).

**Related:** [Observability](observability.md), [Task queues](task-queues.md)

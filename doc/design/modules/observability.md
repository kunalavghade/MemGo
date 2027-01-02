# Observability

> Numbers tell you something is wrong. Traces show you where. Logs say why.

## The picture

```mermaid
flowchart LR
    M["MemGo"] -- "numbers" --> P["Prometheus"] --> G["Grafana dashboard"]
    M -- "traces" --> J["Jaeger or similar"]
    M -- "logs" --> L["Your log tool"]
```

## Following one request

A trace continues from the request into the background work it caused, even when another process does that work.

```mermaid
sequenceDiagram
    participant G as Gateway
    participant Q as Queue
    participant W as Worker
    Note over G,W: One trace
    G->>Q: Save, and leave a task carrying the trace ID
    Q->>W: Task with the same trace ID
    W->>W: Embed and index
```

## What to watch

| Question | Look at |
|---|---|
| Is it up? | `/healthz` for the process, `/readyz` for its database |
| Is it slow? | Request time |
| Are searches incomplete? | Degraded searches. Anything steadily above zero needs a look |
| Is background work keeping up? | Unfinished tasks. A number that keeps growing means too few workers or a slow model |
| Is work failing? | Tasks by outcome |

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| The trace collector is down | MemGo keeps working, and only traces are missed |
| You see short bursts of connection warnings | The database restarted. Look for the "recovered" message that follows |
| The same queue number comes from every process | They all read one database, so take the highest, not the sum |

## Why it is built this way

- **Open standards.** Use the tools you already have.
- **IDs, not contents.** Logs name a memory or request by its ID, so private text stays out of them.

## Where to look

`internal/metrics` and `internal/telemetry`. The full list of metrics is in the [observability guide](../../observability.md).

**Related:** [Startup and deployment](startup-and-deployment.md)

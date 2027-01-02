# Task queues

> Slow work is written down first and done later. A task can be delayed, but it cannot be lost.

## The picture

```mermaid
flowchart LR
    S["A memory is saved"] --> Q[("Queue in<br/>PostgreSQL")]
    Q --> W1["Worker 1"]
    Q --> W2["Worker 2"]
    Q --> W3["Worker 3"]
```

*Each waiting task goes to one worker. Workers never stand in line behind each other, because a task someone is taking is simply skipped by the rest.*

There are four queues:

| Queue | What the work is |
|---|---|
| Indexing | Make a memory searchable |
| Extraction | Pull facts out of a conversation |
| Conflict | Decide what to do when a new fact looks like an old one |
| Reflection | Clean up |

## The life of a task

```mermaid
stateDiagram-v2
    [*] --> Waiting: written down
    Waiting --> Running: a worker takes it
    Running --> Done: finished
    Running --> Waiting: failed, try again later
    Running --> Waiting: worker disappeared
    Running --> Failed: failed too many times
    Failed --> Waiting: repair command
    Done --> [*]: removed after a week
```

## Leases: surviving a dead worker

```mermaid
sequenceDiagram
    participant W1 as Worker 1
    participant Q as Queue
    participant W2 as Worker 2
    W1->>Q: Take a task, mine for one minute
    W1->>Q: Still working, renew
    Note over W1: Crashes
    Note over Q: Nobody renews. The minute runs out
    W2->>Q: Any abandoned tasks?
    Q-->>W2: Yes, this one
    W2->>Q: Finished
```

A worker that comes back late cannot mark the task as done, because it no longer holds it.

## How workers hear about new tasks

- **In the same process:** the worker is woken at once.
- **In another process:** it checks the queue every half second.

Waking is only a shortcut. The queue in PostgreSQL is what counts, so a missed wake-up costs half a second and nothing else.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| A task fails | It is tried again, waiting longer each time, up to three retries |
| A task can never succeed | It is marked failed at once instead of wasting retries |
| The database is down | Workers wait longer between tries, up to five seconds, and log when it is back |
| MemGo is told to stop | Running work is handed back to the queue |

## Why it is built this way

- **The queue lives in PostgreSQL.** There is no extra system to run, and a task can be saved in the same step as the memory it belongs to.
- **A task may run twice.** Promising "exactly once" across crashes is not realistic. Making repeats harmless is.

## Where to look

`internal/matching` hands out tasks, and the runner in `internal/worker` works through them.

**Related:** [History](history.md), [Background workers](background-workers.md)

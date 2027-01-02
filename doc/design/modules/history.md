# History

> MemGo never just overwrites. Each change is written down as a permanent event, together with the change itself.

## The picture

```mermaid
flowchart LR
    C["A change"] --> V{"Is this based on<br/>the latest version?"}
    V -- no --> X["Conflict:<br/>nothing is saved"]
    V -- yes --> TX
    subgraph TX["One step: all or nothing"]
        direction TB
        E["Add an event"]
        M["Update the memory"]
        T["Leave an indexing task"]
    end
    TX --> OK["Saved"]
```

## One memory over time

```mermaid
timeline
    title The story of one memory
    Version 1 : Created : "Lives in Pune"
    Version 2 : Updated : "Lives in Lisbon"
    Version 3 : Deleted : The memory is gone, its story stays
```

*The memory shows what is true now. The events show how it got there.*

## What the events make possible

- **Explain:** show why an assistant believes something, and when that changed.
- **Rebuild:** fill a new search database from the beginning.
- **Repair:** bring back a memory that should exist but does not.
- **Wait:** each event has a growing number. A search can say "wait until event 120 is indexed".

## Two edits at the same time

```mermaid
sequenceDiagram
    participant A as App A
    participant M as MemGo
    participant B as App B
    A->>M: Change version 1 to "Lisbon"
    B->>M: Change version 1 to "Porto"
    M-->>A: Saved as version 2
    M-->>B: Conflict, it is now version 2
    B->>M: Read again, then decide
```

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| The process dies while saving | The database undoes the whole step. No half-saved memory |
| An old event exists but its memory is missing | `memgo repair` restores it from the events |
| A customer asks to be erased | Their memories and events are both removed from PostgreSQL. Copies in an outside database must be removed there for now |

## Why it is built this way

- **Events and memories are both kept.** Reading the current memory stays fast, because nothing has to be replayed.
- **The indexing task is part of the same step.** There can never be a saved memory that nobody was told to index.

## Where to look

`internal/history` for the rules, and the PostgreSQL store for the single all-or-nothing step.

**Related:** [Task queues](task-queues.md), [Background workers](background-workers.md)

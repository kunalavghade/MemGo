# Background workers

> Workers turn saved text into useful memory: they index it, pull out facts, settle contradictions and clean up.

## The picture

```mermaid
flowchart TB
    R["Runner<br/>takes tasks, limits how many<br/>run at once, handles retries"]
    R --> I["Indexing"]
    R --> E["Fact extraction"]
    R --> C["Settling conflicts"]
    R --> F["Clean-up"]
    E -- "looks like something<br/>we already know" --> C
    E -- "new fact" --> I
    C -- "changed memory" --> I
    F -- "deleted memory" --> I
```

*Every change ends at indexing, so search always catches up.*

## Indexing

Makes one memory findable by meaning, by words and by links. If the memory belongs to a conversation, its meaning is mixed with the two turns before it. "Yes, I love it!" is useless alone, but clear after "Have you tried the new cafe?".

```mermaid
flowchart LR
    M["Memory"] --> A["Its own meaning"]
    P["The turns before it"] --> B["Meaning in context"]
    A --> X["Blend"]
    B --> X
    X --> V[("Meaning index")]
    V --> N["Note: indexed up to<br/>this event"]
```

## Fact extraction

```mermaid
flowchart TD
    T["A conversation"] --> L["Ask a language model for<br/>facts and how they relate"]
    L --> D{"Close to a memory<br/>we already have?"}
    D -- no --> S["Save as a new memory"]
    D -- yes --> C["Send to conflict settling"]
    S --> G["Link related facts"]
```

## Settling conflicts

The old memory says "Lives in Pune". A new fact says "Lives in Lisbon". A language model sees both, with their times, and picks one:

| Choice | Result |
|---|---|
| Keep | Nothing changes |
| Replace | The new fact takes over, and the old one stays in the history |
| Merge | One memory that holds both |

## Clean-up

- Every five minutes: remove expired memories and old finished tasks.
- On request: remove repeated memories, keeping the more important one, or fold several memories into one summary.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| The language model answers with nonsense | The task is retried, and no bad fact is saved |
| The memory was deleted before its task ran | Nothing to do, and the task is finished |
| The same extraction runs twice | New memories get the same IDs as the first time, so there are no copies |
| The old memory vanished before the conflict was settled | The new fact is saved as its own memory |

## Why it is built this way

- **Extraction is optional.** Without a chat model you can still save and search memories yourself.
- **The clean-up timer is shared safely.** With many workers, each time slot creates only one clean-up task.

## Where to look

`internal/worker`. Each job has its own file named after what it does.

**Related:** [Task queues](task-queues.md), [Language models](language-models.md), [Real dates](real-dates.md)

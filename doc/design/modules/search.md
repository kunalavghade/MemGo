# Search

> Look in several ways at once, combine the results, and return the best few.

## The picture

```mermaid
flowchart TB
    Q["Where does Tomas live?"] --> M["By meaning<br/>similar ideas"]
    Q --> W["By words<br/>same terms"]
    M --> F["Combine into one list"]
    W --> F
    F --> N["Look around the best ones:<br/>neighbours in the conversation,<br/>linked memories"]
    N --> L["Load the memories and<br/>check the caller may see them"]
    L --> S["Small adjustments"]
    S --> R{"Reranker<br/>set up?"}
    R -- yes --> RR["Let it reorder the list"]
    R -- no --> A["Return the best"]
    RR --> A
```

## Why two ways of looking

| Question | By meaning | By words |
|---|---|---|
| "What food must she avoid?" finds "allergic to peanuts" | good | misses, no shared words |
| "Error E4512" | vague | exact |

Each covers what the other misses. Both run at the same time, so using two costs little more than using the slower one.

## How a score is made

```mermaid
flowchart LR
    A["Meaning: half"] --> T(("Main<br/>score"))
    B["Words: half"] --> T
    T --> X["Plus help from conversation<br/>neighbours and links"]
    X --> Y["Plus small nudges: feedback,<br/>importance, confidence,<br/>how recent, how often used"]
    Y --> Z["Final order"]
```

*The nudges are small on purpose. They settle close calls and should not beat a clearly better match.*

## Asking for fresh results

Indexing happens just after saving. The caller chooses how to treat that gap.

| Choice | Meaning |
|---|---|
| Eventual | Answer now with what is indexed. The default |
| Session or strong | First wait briefly until a given change is indexed |

## Where the time goes

With a local model, most of a search is spent turning the question into numbers. MemGo's own share is a few milliseconds. Repeated questions skip the model because recent ones are remembered.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| The embedding model is slow or down | Words only, and the answer lists `embedder` as missing |
| One database is slow | It is given a short time limit, then left out and listed |
| Indexing has not caught up in time | Results are returned anyway, marked as possibly incomplete |
| The reranker fails | The order from before it is used |

## Why it is built this way

- **Permissions are checked twice.** Inside each database, so the best allowed results are found, and again on the loaded memory, so an old index can never leak anything.
- **A missing part is reported, not hidden.** The app can decide whether to retry.

## Where to look

The search and ranking files in `internal/frontend`.

**Related:** [Storage](storage.md), [Language models](language-models.md), [Testing and benchmarks](testing-and-benchmarks.md)

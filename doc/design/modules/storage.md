# Storage

> MemGo describes what it needs from a database. Anything that can do it can be plugged in.

## The picture

```mermaid
flowchart TB
    Core["The rest of MemGo"]
    Core --> MS["Memories and history"]
    Core --> VS["Search by meaning"]
    Core --> LS["Search by words"]
    Core --> GS["Links between memories"]
    MS --> PG[("PostgreSQL")]
    VS --> PG
    LS --> PG
    GS --> PG
    VS -.-> O1[("Qdrant, Milvus, Chroma,<br/>Weaviate, Pinecone")]
    GS -.-> O2[("Neo4j")]
```

*PostgreSQL can do all four jobs, so it is the only one you need. Dotted lines are swaps you can choose.*

There is also an in-memory store for tests and quick trials. It forgets everything when it stops.

## What PostgreSQL holds

```mermaid
erDiagram
    MEMORY ||--o{ EVENT : "has a story of"
    MEMORY ||--o| EMBEDDING : "is found through"
    MEMORY ||--o{ LINK : "is connected by"
    MEMORY }o--o| SESSION : "was said in"
    TENANT ||--o{ MEMORY : owns
    TENANT ||--o{ CHECKPOINT : "is indexed up to"
    TASK }o--|| TENANT : "is work for"
```

*Tenants and sessions are labels on the other records, not tables of their own.*

## Choosing databases per customer

A **profile** names a set of databases and a model. **Rules** pick a profile, and the first match wins.

```mermaid
flowchart LR
    R["Tenant + kind of memory"] --> A{"Rule 1<br/>matches?"}
    A -- yes --> P1["Profile: fast"]
    A -- no --> B{"Rule 2<br/>matches?"}
    B -- yes --> P2["Profile: local"]
    B -- no --> P3["Default profile"]
```

## Moving to another search database

```mermaid
flowchart LR
    A["Add a profile for<br/>the new database"] --> B["Backfill: copy memories<br/>into it from the history"]
    B --> C["You compare it with the old<br/>one on real questions"]
    C --> D["Change the rule"]
```

*The old index stays until you remove it, so you can go back by changing the rule again.*

## Adding a database

1. Write a driver that can save, delete and search.
2. Say what it supports, such as its largest batch.
3. Register it under a name.
4. Run the shared driver tests. They check the same behaviour for every database, including keeping customers apart.

Drivers are included only when asked for at build time, so the standard program stays small.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| An outside database keeps failing | A circuit breaker stops calling it for a while, then lets one try through |
| The database structure is out of date | It is upgraded at startup, and only one process does it at a time |
| An outside index holds older data without agent labels | Those records can still be found, and the permission check on the memory itself decides |

## Why it is built this way

- **PostgreSQL stays the source of truth.** An outside database is only a copy, so choosing one is never a one-way door.
- **Small separate contracts.** A database can be good at just one job and still be useful.

## Where to look

`internal/storage`, with one folder for each database. The [storage architecture](../../storage-architecture.md) page has the technical detail.

**Related:** [Search](search.md), [History](history.md)

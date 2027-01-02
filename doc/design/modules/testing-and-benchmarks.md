# Testing and benchmarks

> Tests ask "does it work?". Benchmarks ask "how well, and how fast?".

## Layers of tests

```mermaid
flowchart TB
    E["End to end: the real system in Docker,<br/>with crashes on purpose"]
    D["Each real database:<br/>one shared set of driver tests"]
    I["Real PostgreSQL:<br/>saving, queues, limits"]
    U["Small fast tests next to the code"]
    E --- D --- I --- U
```

*Most tests are at the bottom, where they run in seconds. Fewer, slower ones sit at the top.*

| You changed | Run |
|---|---|
| Anything | `go test ./...` |
| PostgreSQL code | The integration tests |
| A database driver | The live tests for that database |
| How parts work together | `./memgo.sh test` |
| Ranking, search or indexing | `./memgo.sh benchmark` too |

The [testing guide](../../testing.md) has the exact commands.

## What the benchmark measures

```mermaid
flowchart LR
    C["Long conversations<br/>(LoCoMo dataset)"] --> S["Saved in MemGo"]
    Q["Questions with<br/>known answers"] --> F["Search"]
    S --> F
    F --> R["1. Was the right<br/>memory found?"]
    F --> A["A language model<br/>answers from the results"]
    A --> G["2. Was the<br/>answer right?"]
    F --> T["3. How long<br/>did it take?"]
```

## Reading the scores fairly

- **Finding** measures MemGo. **Answering** measures MemGo and the language model together. A weak model gives wrong answers even with perfect memories.
- Compare answer scores only when the answering model, the grading and the questions are the same.
- Tune on some conversations and report on others. Otherwise a better score may only mean better guessing.
- Small samples move a lot by chance. Check a surprising gain again with more questions.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| The end-to-end tests print connection errors in Docker | Expected. They stop the database and the workers on purpose |
| A benchmark is stopped early | The speed and finding scores are already saved |

## Why it is built this way

- **Every database passes the same tests.** That is what makes "plug in any database" a promise rather than a hope.
- **Crashes are tested for real.** Killing a running worker finds problems that reading the code does not.

## Where to look

Go tests sit next to the code, `tests/e2e` holds the end-to-end tests, and `benchmarks` holds the benchmarks.

**Related:** [Storage](storage.md), [Search](search.md)

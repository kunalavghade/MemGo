# Real dates

> "Yesterday" only makes sense on the day it was said. MemGo writes the real date next to it while it still knows.

## The picture

```mermaid
flowchart LR
    A["I moved yesterday"] --> R["Real dates"]
    B["Said on 8 May 2023"] --> R
    R --> C["I moved yesterday<br/>(7 May 2023)"]
```

*This happens only when the app says when something was said, using `occurred_at`. Otherwise the text is left alone.*

## What it understands

Examples for something said on Wednesday 29 March 2023:

| Words | Becomes |
|---|---|
| yesterday, last night | 28 March 2023 |
| tomorrow | 30 March 2023 |
| last Friday | 24 March 2023 |
| last week | the week before 29 March 2023 |
| last month | February 2023 |
| three years ago | around 2020 |

Vague words stay vague. "Last week" does not become an invented exact day.

## Where it is used

```mermaid
flowchart TD
    S["Saving a memory"] --> D["Real dates"]
    E["Sending a conversation<br/>for fact extraction"] --> D
    D --> M["Dates are in the text, so search,<br/>people and models can all see them"]
```

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| The date is already written next to the word | It is not added twice |
| "Today's world" or "yesterday's news" | Left alone, because these are usually figures of speech |
| The text is not in English | Left alone for now |

## Why it is built this way

- **The original words stay.** The date is added, not swapped in, so nothing the person said is lost.
- **It uses fixed rules, not an AI model.** It takes millionths of a second and always gives the same result.
- **It happens when saving.** Searching does not get any slower.

## Where to look

`internal/reldate`.

**Related:** [Gateway](gateway.md), [Background workers](background-workers.md)

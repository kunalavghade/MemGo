# How MemGo works

These pages explain MemGo with pictures and plain words. You do not need to know Go to follow them.

**New here?** Read the [big picture](high-level-design.md) first. It takes about ten minutes. Then open only the module you want to change.

## The map

```mermaid
flowchart TB
    HLD["The big picture<br/>(high-level design)"]
    HLD --> In["Getting in"]
    HLD --> Core["Keeping memories safe"]
    HLD --> Out["Finding memories"]
    HLD --> Run["Running it"]
    In --> G["Gateway"]
    In --> A["Access and safety"]
    In --> C["Clients"]
    Core --> H["History"]
    Core --> M["Task queues"]
    Core --> W["Background workers"]
    Core --> D["Real dates"]
    Out --> S["Search"]
    Out --> ST["Storage"]
    Out --> L["Language models"]
    Run --> B["Startup and deployment"]
    Run --> O["Observability"]
    Run --> T["Testing and benchmarks"]
```

| Page | The question it answers |
|---|---|
| [The big picture](high-level-design.md) | What are the parts, and how do they work together? |
| [Gateway](modules/gateway.md) | What happens to a request when it arrives? |
| [Access and safety](modules/access-and-safety.md) | Who may see what, and how is private data protected? |
| [History](modules/history.md) | How is a memory saved without ever being half-saved? |
| [Task queues](modules/task-queues.md) | How does slow work get done later without being lost? |
| [Background workers](modules/background-workers.md) | What happens to a memory after it is saved? |
| [Real dates](modules/real-dates.md) | How does "yesterday" stay meaningful a year later? |
| [Search](modules/search.md) | How does MemGo find the right memory? |
| [Storage](modules/storage.md) | How can any database be plugged in? |
| [Language models](modules/language-models.md) | How does MemGo use AI models, and what if they are down? |
| [Clients](modules/clients.md) | How do apps and AI agents talk to MemGo? |
| [Startup and deployment](modules/startup-and-deployment.md) | How does one program run as one process or many? |
| [Observability](modules/observability.md) | How do I see what MemGo is doing? |
| [Testing and benchmarks](modules/testing-and-benchmarks.md) | How do we know it works, and how well? |

## Words used here

| Word | Meaning |
|---|---|
| **Memory** | One thing worth remembering, such as "Prefers tea" |
| **Tenant** | One customer. Customers never see each other's memories |
| **Agent, namespace, session** | Smaller boxes inside a tenant: which assistant, which area, which conversation |
| **Embedding** | A list of numbers that stands for the meaning of a text. Texts with similar meaning have similar numbers |
| **Event** | A permanent note that something changed |
| **Task** | A piece of work to do later |
| **Lease** | A time-limited claim on a task. If the worker stops renewing it, someone else may take over |
| **Profile** | A named choice of databases and embedding model |

## Keeping these pages useful

Each module page has the same parts: the idea, a picture, the steps, what happens when things go wrong, and why it was built this way. Explain ideas, not lines of code, so a page stays true when the code moves. If your change makes a picture wrong, fix the picture in the same pull request.

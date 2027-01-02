# Gateway

> The front door. It checks every request, sends it to the right place, and never does slow work itself.

## The picture

```mermaid
flowchart TB
    R["Request"] --> T["Start a timer<br/>and give it an ID"]
    T --> K{"Known<br/>caller?"}
    K -- no --> E1["401"]
    K -- yes --> O{"Their own<br/>tenant?"}
    O -- no --> E2["403"]
    O -- yes --> L{"Too many<br/>requests?"}
    L -- yes --> E3["429"]
    L -- no --> P{"Allowed to<br/>do this?"}
    P -- no --> E4["403"]
    P -- yes --> H["Do the work"]
    H --> A["Answer, and count it<br/>in the metrics"]
```

*Checks run from cheapest to most specific. Health, metrics and dashboard pages skip them because they hold no memories.*

## What it can be asked to do

| Request | Handled by |
|---|---|
| Save, change or delete a memory | [History](history.md) |
| Show a memory's past | [History](history.md) |
| Pull facts out of a conversation | Left as a task for [workers](background-workers.md) |
| Search | [Search](search.md) |
| Link two memories, or rate one as helpful | Saved directly |
| See usage, or erase a customer | Saved directly; erasing needs the admin role |

## Saving, step by step

1. Work out the owner: which tenant, agent and namespace.
2. Hide private details, if masking is on.
3. Turn words like "yesterday" into [real dates](real-dates.md), if the time is known.
4. Hand the change to History and answer as soon as it is saved.

## REST and gRPC

Both offer the same memories. A gRPC call is passed through the same front door as a REST call, so the same checks apply and there is only one set of rules.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| Two people edit the same memory at once | The first wins. The second gets "409 conflict" and can read the new version and retry |
| A request is badly formed | A clear 400 that says what is wrong |
| A customer is over their limit | 507, and nothing is saved |
| PostgreSQL is down | `/readyz` says "not ready" so traffic can go elsewhere |

## Why it is built this way

- **It keeps no important state.** Any gateway can answer any request, so adding more is easy.
- **The caller names the version they edited.** This catches lost updates without locking memories while people think.

## Where to look

`internal/frontend` for REST and the dashboard, `internal/grpcapi` for gRPC.

**Related:** [Access and safety](access-and-safety.md), [Search](search.md), [History](history.md)

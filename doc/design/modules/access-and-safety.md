# Access and safety

> Every caller gets the smallest view it needs, and customers can never see each other.

## Boxes inside boxes

```mermaid
flowchart TB
    subgraph T1["Tenant: Acme"]
        subgraph N1["Namespace: support"]
            A1["Agent: support-bot"]
        end
        subgraph N2["Namespace: sales"]
            A2["Agent: sales-bot"]
        end
    end
    subgraph T2["Tenant: Globex"]
        A3["Agent: helper"]
    end
    T1 -. "never crosses" .- T2
```

*A key can be tied to a whole tenant. A sign-in token can be narrowed further, to one agent or namespace.*

## Who can do what

| Role | Read and search | Save, change, delete | Erase a whole customer |
|---|:---:|:---:|:---:|
| Reader | yes | | |
| Writer | yes | yes | |
| Admin | yes | yes | yes |

## How a caller is recognised

```mermaid
flowchart TD
    C["Credential sent<br/>with the request"] --> K{"Matches a<br/>known key?"}
    K -- yes --> P["Caller: tenant + role"]
    K -- no --> O{"Sign-in provider<br/>set up?"}
    O -- no --> X["Refused"]
    O -- yes --> V{"Token signed<br/>and valid?"}
    V -- no --> X
    V -- yes --> P2["Caller: tenant, role,<br/>agent and namespace<br/>read from the token"]
```

MemGo checks tokens from your sign-in provider. It does not have its own sign-in page.

## Other protections

- **Masking** swaps emails, phone numbers, card numbers, US social security numbers and common secret keys for labels such as `[EMAIL]` before anything is saved. It is off unless you turn it on.
- **Rate limits** work like a bucket of tokens. Each request takes one, and the bucket refills steadily, so short bursts are fine.
- **Quotas** cap how many memories a customer may store.
- **Encrypted connections** can be required, including a certificate from each client.

```mermaid
flowchart LR
    T["Mail me at sam@example.com"] --> M["Masking"] --> S["Mail me at [EMAIL]"] --> DB[("Saved")]
```

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| A caller asks for another tenant | 403, and nothing is read |
| A narrowed caller asks for a memory outside its box | "Not found", so it cannot even learn that the memory exists |
| No keys are configured | Access is open. This is meant for trying MemGo on your own machine only |
| Many saves arrive at the limit together | They are counted one at a time, so the quota cannot be slipped past |

## Why it is built this way

- **Masking happens before saving.** Private text never reaches the history, the indexes or the AI model used later.
- **Masking is pattern-based.** It is fast and predictable, but it cannot catch everything, such as names. Memories saved before it was turned on are not changed.

## Where to look

`internal/auth`, `internal/redact`, `internal/tlsconfig`, and the rate limit in `internal/frontend`. Setup is in the [security guide](../../security.md).

**Related:** [Gateway](gateway.md), [Storage](storage.md)

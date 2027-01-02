# Clients

> Several ways in, all leading to the same front door.

## The picture

```mermaid
flowchart LR
    P["Python, TypeScript,<br/>Java, Go apps"] --> SDK["SDKs"]
    F["Agent frameworks"] --> AD["Adapters"] --> SDK
    AI["AI assistants and editors"] --> MCP["MCP server"]
    SVC["Other services"] --> GR["gRPC"]
    SDK --> GW["Gateway"]
    MCP --> GW
    GR --> GW
```

| Way in | Good for |
|---|---|
| SDK | Most apps. Save and search in a couple of lines |
| Adapters | Using MemGo as the memory of an agent framework |
| MCP | Letting an AI assistant save and look up memories by itself |
| REST | Any language |
| gRPC | Service to service |

## An assistant using MCP

```mermaid
sequenceDiagram
    participant U as Person
    participant A as AI assistant
    participant M as MemGo MCP
    U->>A: I'm allergic to peanuts
    A->>M: save_memory
    M-->>A: Saved
    Note over U,A: Days later, a new conversation
    U->>A: Suggest a snack
    A->>M: search_memory: food the person avoids
    M-->>A: Allergic to peanuts
    A-->>U: How about fruit and cheese?
```

The assistant decides when to use the tools. It can also update, forget and rate memories, and look at their history.

## Getting good results as an app

- Send the **session**, and save turns in order. Neighbouring turns help each other get found.
- Send **when** something was said, so [dates](real-dates.md) stay meaningful.
- To read your own write, pass the event number from saving into the next search.

## When things go wrong

| If this happens | MemGo does this |
|---|---|
| MemGo refuses a request | The SDK raises an error with the status and request ID, which you can find in the traces |
| An MCP tool fails | The assistant gets a readable message and can carry on |

## Why it is built this way

- **Thin clients.** The rules live in MemGo, so every language behaves the same.
- **MCP runs beside the assistant.** It speaks over simple input and output and calls MemGo like any other client, with the same keys and limits.

## Where to look

`pkg` for the SDKs and adapters, `internal/mcp` for MCP, and `proto` for gRPC. Every request is in the [API guide](../../api.md).

**Related:** [Gateway](gateway.md)

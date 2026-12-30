# MemGo TypeScript SDK

Uses the built-in `fetch` and has no runtime dependencies.

```ts
import { MemGoClient } from "memgo-sdk";

const client = new MemGoClient({ baseUrl: "http://localhost:8080", tenantId: "acme" });
await client.create({ content: "prefers aisle seats", memory_type: "preference" });
await client.search({ query: "seating" });
```

`memgo-sdk/ai-sdk` adds ready-made tools for the Vercel AI SDK, which Mastra agents also accept:

```ts
import { memgoTools } from "memgo-sdk/ai-sdk";

const tools = memgoTools(client, { scope: { agent_id: "support-bot" } });
```

Run `npm install`, then `npm test` and `npm run build`.

import assert from "node:assert/strict";
import test from "node:test";
import { MemGoClient } from "./index.ts";

const adapter = await import("./ai-sdk.ts").catch((error: { code?: string }) => {
  if (error.code !== "ERR_MODULE_NOT_FOUND") throw error;
  return undefined;
});

test("tools search and save inside their scope", { skip: !adapter && "ai is not installed" }, async () => {
  const bodies: Array<Record<string, unknown>> = [];
  const memory = { id: "m-1", content: "likes tea" };
  const fakeFetch: typeof fetch = async (input, init) => {
    bodies.push(JSON.parse(String(init?.body)));
    const reply = String(input).endsWith("/search") ? { items: [{ memory }] } : { memory };
    return new Response(JSON.stringify(reply));
  };
  const client = new MemGoClient({ baseUrl: "http://memgo.test", tenantId: "t-1", fetchImpl: fakeFetch });
  const tools = adapter!.memgoTools(client, { scope: { agent_id: "a-1" }, limit: 3 });
  const options = { toolCallId: "c-1", messages: [], context: undefined } as never;

  assert.deepEqual(await tools.searchMemories.execute!({ query: "drink" }, options), ["likes tea"]);
  assert.equal(await tools.saveMemory.execute!({ content: "likes tea" }, options), "m-1");
  assert.deepEqual([bodies[0].agent_id, bodies[0].limit], ["a-1", 3]);
  assert.deepEqual([bodies[1].agent_id, bodies[1].content], ["a-1", "likes tea"]);
});

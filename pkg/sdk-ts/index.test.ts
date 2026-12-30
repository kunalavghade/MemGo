import assert from "node:assert/strict";
import test from "node:test";
import { MemGoClient, MemGoError } from "./index.ts";

test("rejects invalid baseUrl", () => {
  assert.throws(() => new MemGoClient({ baseUrl: "localhost:8080" }));
});

test("sends tenant, auth, and body across endpoints", async () => {
  const calls: Array<{ url: string; method: string; headers: Record<string, string> }> = [];

  const fakeFetch: typeof fetch = async (input, init) => {
    const url = String(input);
    const headers = (init?.headers ?? {}) as Record<string, string>;
    calls.push({ url, method: init?.method ?? "GET", headers });
    if (url.endsWith("/v1/memories")) {
      return new Response(JSON.stringify({ memory: { id: "m-1" }, event_id: 1, task_id: "t-1", sync_matched: false }), { status: 201 });
    }
    return new Response(JSON.stringify({ items: [], latency_ms: 1 }), { status: 200 });
  };

  const client = new MemGoClient({
    baseUrl: "http://memgo.local:8080/",
    tenantId: "t-1",
    apiKey: "secret",
    fetchImpl: fakeFetch,
  });

  const created = await client.create({ content: "prefers go", memory_type: "preference" });
  assert.equal(created.memory.id, "m-1");
  await client.search({ query: "go", limit: 5, consistency: "session", min_event_id: 1 });

  assert.equal(calls[0].method, "POST");
  assert.equal(calls[0].url, "http://memgo.local:8080/v1/memories");
  assert.equal(calls[0].headers["Authorization"], "Bearer secret");
  assert.equal(calls[0].headers["X-Tenant-ID"], "t-1");
});

test("sends session scope and feedback", async () => {
  const calls: Array<{ url: string; body: Record<string, unknown> }> = [];
  const fakeFetch: typeof fetch = async (input, init) => {
    calls.push({ url: String(input), body: JSON.parse(String(init?.body)) });
    return new Response(JSON.stringify({}), { status: 200 });
  };
  const client = new MemGoClient({ baseUrl: "http://memgo.local:8080", tenantId: "t-1", fetchImpl: fakeFetch });

  await client.search({ query: "tea", session_id: "s-1" });
  await client.feedback("m-1", false);

  assert.equal(calls[0].body.session_id, "s-1");
  assert.equal(calls[1].url, "http://memgo.local:8080/v1/memories/m-1/feedback");
  assert.deepEqual(calls[1].body, { helpful: false });
});

test("throws MemGoError on non-2xx response", async () => {
  const fakeFetch: typeof fetch = async () =>
    new Response(JSON.stringify({ error: "resource not found" }), {
      status: 404,
      headers: { "X-Request-ID": "req-42" },
    });

  const client = new MemGoClient({
    baseUrl: "http://memgo.local:8080",
    tenantId: "t-1",
    fetchImpl: fakeFetch,
  });

  await assert.rejects(
    () => client.get("missing"),
    (err: unknown) => {
      assert.ok(err instanceof MemGoError);
      assert.equal(err.statusCode, 404);
      assert.equal(err.requestId, "req-42");
      return true;
    },
  );
});

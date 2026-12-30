import { jsonSchema, tool } from "ai";
import type { MemGoClient } from "./index.ts";

export interface MemoryScope {
  tenant_id?: string;
  agent_id?: string;
  namespace?: string;
  session_id?: string;
}

export interface MemGoToolOptions {
  scope?: MemoryScope;
  limit?: number;
}

export function memgoTools(
  client: MemGoClient,
  { scope = {}, limit = 5 }: MemGoToolOptions = {},
) {
  return {
    searchMemories: tool({
      description:
        "Search long-term memory for facts about the user or task.",
      inputSchema: textInput<"query">("query", "What to look for"),
      execute: async ({ query }) => {
        const found = await client.search({ ...scope, query, limit });
        return found.items.map((item) => item.memory.content);
      },
    }),
    saveMemory: tool({
      description: "Save one lasting fact to long-term memory.",
      inputSchema: textInput<"content">("content", "The fact to remember"),
      execute: async ({ content }) => {
        const created = await client.create({
          ...scope,
          content,
          memory_type: "semantic",
        });
        return created.memory.id;
      },
    }),
  };
}

function textInput<Name extends string>(name: Name, description: string) {
  return jsonSchema<Record<Name, string>>({
    type: "object",
    properties: { [name]: { type: "string", description } },
    required: [name],
    additionalProperties: false,
  });
}

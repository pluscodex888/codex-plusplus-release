import { testToken, testAuthorization, authenticatedFetch as fetch } from "./test-http-auth.js";
import test from "node:test";
import assert from "node:assert/strict";
import { OfficialAppServerResponsesAdapter, officialRequestSessionId,
  type OfficialAppServerAdapterTurn, type OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";
import { OfficialAppServerResponsesHttpService } from "./official-app-server-responses-http-service.js";

const childMetadata = (thread = "child") => ({ thread_id: thread, session_id: "parent",
  "x-codex-parent-thread-id": "parent", "x-openai-subagent": "collab_spawn" });

test("explicit native child thread does not inherit the parent's session queue", () => {
  const request = { metadata: { session_id: "parent" }, client_metadata: childMetadata() };
  const original = structuredClone(request);
  assert.equal(officialRequestSessionId(request), "child");
  assert.deepEqual(request, original);
});

for (const [label, change] of [
  ["no collab marker", { "x-openai-subagent": undefined }],
  ["no parent identity", { "x-codex-parent-thread-id": undefined }],
  ["different root identity", { session_id: "another-root" }],
  ["root thread itself", { thread_id: "parent" }],
] as const) test(`ordinary routing remains unchanged: ${label}`, () => {
  assert.equal(officialRequestSessionId({ metadata: { session_id: "parent" },
    client_metadata: { ...childMetadata(), ...change } }), "parent");
});

test("unrelated explicit scope is not replaced by a child or a prompt cache key", () => {
  assert.equal(officialRequestSessionId({ metadata: { session_id: "other-scope" },
    client_metadata: childMetadata(), prompt_cache_key: "cache-only" }), "other-scope");
  assert.equal(officialRequestSessionId({ metadata: { session_id: "parent" },
    client_metadata: { context_window_id: "window", turn_id: "turn" }, prompt_cache_key: "cache-only" }), "parent");
  assert.equal(officialRequestSessionId({ metadata: { session_id: "parent" },
    client_metadata: childMetadata("sibling") }), "sibling");
});

test("legacy HTTP sync separates a child while the parent turn is still active", { timeout: 4000 }, async () => {
  let serial = 0;
  const calls: Array<{ method: string; params: Record<string, unknown> }> = [];
  const transport: OfficialAppServerResponsesTransport = {
    clientOwnedRequestContext: true,
    async request(method, params = {}) {
      calls.push({ method, params });
      if (method === "thread/start") return { thread: { id: `native-${++serial}` } };
      if (method === "turn/start") return { turn: { id: `turn-${serial}` } };
      return {};
    },
    subscribe() { return () => {}; },
  };
  const adapter = new OfficialAppServerResponsesAdapter(transport);
  const turns: OfficialAppServerAdapterTurn[] = [], requests: Record<string, unknown>[] = [];
  const originalStart = adapter.start.bind(adapter);
  adapter.start = async (...args) => {
    requests.push(structuredClone(args[0]));
    const turn = await originalStart(...args); turns.push(turn); return turn;
  };
  const service = new OfficialAppServerResponsesHttpService({ bearerToken: testToken,  adapter });
  const base = await service.start();
  const submit = async (context: Record<string, unknown>) => {
    const response = await fetch(`${base}/codexpp/server-assistant/sessions/sync`, {
      method: "POST", headers: { "content-type": "application/json" },
      body: JSON.stringify({ targetModel: "gpt-test", context }), signal: AbortSignal.timeout(700),
    });
    assert.equal(response.status, 200); return response.json();
  };
  const input = [{ type: "message", role: "user", content: [{ type: "input_text", text: "exact caller input" }] }];
  const child = { externalSessionId: "parent", client_metadata: childMetadata(), input };
  const before = structuredClone(child);
  try {
    const parentResult = await submit({ externalSessionId: "parent", input });
    const childResult = await submit(child);
    assert.notEqual(childResult.threadId, parentResult.threadId);
    assert.equal(parentResult.externalSessionId, "parent");
    assert.equal(childResult.externalSessionId, "child");
    assert.equal(requests[1].metadata && (requests[1].metadata as Record<string, unknown>).session_id, "child");
    assert.deepEqual(requests[1].client_metadata, child.client_metadata);
    assert.deepEqual(requests[1].input, input);
    assert.deepEqual(child, before);
    assert.equal(calls.filter(call => call.method === "turn/interrupt").length, 0);
  } finally {
    for (const turn of turns) turn.close();
    await service.stop();
  }
});

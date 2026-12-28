import { strict as assert } from "node:assert";
import { test } from "node:test";
import { OfficialAppServerResponsesAdapter } from "./official-app-server-responses-adapter.js";
import type { OfficialAppServerResponsesTransport } from "./official-app-server-responses-adapter.js";
import type { JsonRpcNotification } from "./official-app-server-http-bridge.js";

class ContinuationTransport implements OfficialAppServerResponsesTransport {
  calls: Array<{method: string; params: Record<string, unknown>}> = [];
  private threads = 0;
  private turns = 0;
  async request(method: string, params: Record<string, unknown> = {}): Promise<unknown> {
    this.calls.push({method, params});
    if (method === "thread/start") return {thread: {id: `thread-${++this.threads}`}};
    if (method === "turn/start") return {turn: {id: `turn-${++this.turns}`}};
    if (method === "thread/inject_items" || method === "turn/interrupt") return {};
    throw Error(`unexpected ${method}`);
  }
  subscribe(_listener: (notification: JsonRpcNotification) => void): () => void { return () => {}; }
}
const input = (text: string) => [{type: "message", role: "user", content: text}];
async function seed(adapter: OfficialAppServerResponsesAdapter) {
  const old = await adapter.start({response_id: "response-old", input: input("first")});
  old.close();
  // Custom-tool turns intentionally start a fresh native thread from the
  // complete downstream window; both response IDs still belong to this session.
  const current = await adapter.start({response_id: "response-current",
    tools: [{type: "custom", name: "echo", format: {type: "text"}}], input: input("second")});
  assert.notEqual(current.threadId, old.threadId);
  return {old, current};
}

test("queued previous_response_id retains its own native thread despite later queued continuations", async () => {
  const transport = new ContinuationTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {externalSessionId: "fifo-continuations"});
  const {old, current} = await seed(adapter);
  const olderPromise = adapter.start({previous_response_id: "response-old", input: input("third")});
  const newerPromise = adapter.start({previous_response_id: "response-current", input: input("fourth")});
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(transport.calls.filter(c => c.method === "turn/start").length, 2);
  current.close();
  const older = await olderPromise;
  older.close();
  const newer = await newerPromise;
  newer.close();
  assert.equal(older.threadId, old.threadId);
  assert.equal(newer.threadId, current.threadId);
  assert.deepEqual(transport.calls.filter(c => c.method === "turn/start").map(c => c.params.threadId),
    [old.threadId, current.threadId, old.threadId, current.threadId]);
});

test("a rejected seventeenth continuation cannot change the thread used by admitted requests", async () => {
  const transport = new ContinuationTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {externalSessionId: "fifo-full"});
  const {current} = await seed(adapter);
  const pending = Array.from({length: 15}, (_, i) => adapter.start({input: input(`queued-${i}`)}));
  await new Promise(resolve => setImmediate(resolve));
  await assert.rejects(adapter.start({previous_response_id: "response-old", input: input("rejected")}),
    (error: any) => error.statusCode === 429);
  current.close();
  const threadIds: string[] = [];
  for (const promise of pending) {
    const turn = await promise;
    threadIds.push(turn.threadId);
    turn.close();
  }
  assert.deepEqual(threadIds, Array(15).fill(current.threadId));
});

test("a continuation rejected during input validation does not become the current thread", async () => {
  const transport = new ContinuationTransport();
  const adapter = new OfficialAppServerResponsesAdapter(transport, {externalSessionId: "fifo-invalid"});
  const {current} = await seed(adapter);
  current.close();
  await assert.rejects(adapter.start({previous_response_id: "response-old", input: []}));
  const after = await adapter.start({input: input("after invalid request")});
  after.close();
  assert.equal(after.threadId, current.threadId);
});

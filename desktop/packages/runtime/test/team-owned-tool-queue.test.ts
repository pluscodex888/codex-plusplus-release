import assert from "node:assert/strict";
import test from "node:test";
import { TeamOwnedProvider, type TeamOwnedProviderPorts } from "../src/team/team-owned-provider";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import type { OwnedTeamToolCall, OwnedTeamToolResult, TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";

const grant = { run_id: "a".repeat(32), task_id: "b".repeat(32), grant_id: "c".repeat(32), grant_token: "fixture-only",
  client_instance_id: "fixture-client", model: "glm-5.3-flash", reasoning_effort: "high", bundle_digest: "d".repeat(64) };
const tools = [{ type: "function" as const, name: "team_read_file", description: "read", inputSchema: { type: "object" } }];
const request = JSON.stringify({ model: grant.model, reasoning: { effort: grant.reasoning_effort }, input: [], stream: true, parallel_tool_calls: true });
const ports = (): TeamOwnedProviderPorts => ({ grant, tools, assertAuthority() {}, nextStepIdempotencyKey: () => "step-fixture",
  forward: async () => { throw new Error("unexpected provider request"); } });
const result = (id: string, success = true): OwnedTeamToolResult => ({ success, contentItems: [{ type: "inputText", text: "receipt-" + id }] });
const tick = () => new Promise<void>(resolve => setImmediate(resolve));
function latch() { let resolve!: () => void; const promise = new Promise<void>(r => { resolve = r; }); return { promise, resolve }; }
function fixture(execute: (call: OwnedTeamToolCall) => Promise<OwnedTeamToolResult>) {
  const sent: any[] = [], notices: string[] = [], failures: string[] = [];
  let authorized = true, owned = true;
  const provider = { ...ports(), assertAuthority() { if (!authorized) throw Error("revoked"); } };
  const runtime = new OwnedTeamAppServer({ executable: "D:/unused-fixture.exe", accountHome: "D:/unused-fixture", cwd: "D:/unused-fixture",
    provider, assertOwnerScope() { if (!owned) throw Error("owner-changed"); },
    historyJournal: { registerOwnedThread() {}, ownedThread: () => undefined, appendOwnedHistory() {}, appendOwnedTurnHistory() {} },
    toolDispatcher: { execute } as unknown as TeamOwnedToolDispatcher,
    onNotification: method => notices.push(method), onFailure: code => failures.push(code) });
  // Exercise the real line receiver, queue and private provider without starting
  // a native process or claiming installed-runtime/isolation acceptance.
  const native = runtime as any;
  native.child = { killed: false, stdin: { write(raw: string) { sent.push(JSON.parse(raw)); } } };
  native.threads.set("thread-fixture", { turnId: "turn-fixture" });
  const receive = (message: unknown): Promise<void> => native.receive(JSON.stringify(message));
  const call = (id: string, args: unknown = { path: id }) => receive({ id: "rpc-" + id, method: "item/tool/call",
    params: { threadId: "thread-fixture", turnId: "turn-fixture", callId: id, tool: tools[0].name, arguments: args } });
  return { runtime, native, sent, notices, failures, call, receive, revoke: () => { authorized = false; }, changeOwner: () => { owned = false; } };
}

test("owned provider defaults to one call; only queued runtime advertises batch calls", async () => {
  const ordinary = new TeamOwnedProvider(ports());
  assert.equal(JSON.parse(ordinary.prepare(request)).parallel_tool_calls, false);
  const f = fixture(async call => result(call.callId));
  try { assert.equal(JSON.parse(f.native.provider.prepare(request)).parallel_tool_calls, true); }
  finally { f.runtime.close(); }
});

test("completed command check failure reaches the model without stopping its tool turn", async () => {
  const completed = { ...result("known-check-failure", false), completion: { state: "completed", outcome: "fail" } } as OwnedTeamToolResult;
  const calls: string[] = [];
  const f = fixture(async call => { calls.push(call.callId); return call.callId === "first" ? completed : result(call.callId); });
  try {
    await f.call("first");
    assert.deepEqual(f.failures, [], "known failed checks are results, not an unknown execution");
    await f.call("second");
    assert.deepEqual(calls, ["first", "second"]);
    const reply=f.sent.find(value=>value.id==="rpc-first").result;
    assert.equal(reply.success,false,"do not disguise a failed check as success");
    assert.equal(reply.completion,undefined,"internal completion metadata is not native CLI wire data");
  } finally { f.runtime.close(); }
});

for (const completion of [undefined,{state:"unknown",outcome:"fail"},{state:"completed",outcome:"unknown"},{state:"completed",outcome:"pass"}]) {
  test("unknown or inconsistent completion still stops a failed tool: "+JSON.stringify(completion),async()=>{
    let count=0;
    const f=fixture(async()=>{count++;return {...result("unconfirmed",false),completion} as OwnedTeamToolResult;});
    try {await f.call("first");await f.call("second");assert.equal(count,1);assert.ok(f.failures.includes("team_tool_queue_stopped"));}
    finally {f.runtime.close();}
  });
}

test("queued runtime provider forwards two exact calls and original call IDs over real local HTTP", async () => {
  const f = fixture(async call => result(call.callId)), provider: TeamOwnedProvider = f.native.provider;
  const items = ["first", "second"].map((id, i) => ({ type: "function_call", id: "fc-" + id, call_id: "call-" + id,
    name: tools[0].name, arguments: JSON.stringify({ path: i === 0 ? "business.md" : "technical.md" }) }));
  const events: unknown[] = [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } }];
  items.forEach((item, output_index) => events.push({ type: "response.output_item.added", output_index, item }, { type: "response.output_item.done", output_index, item }));
  events.push({ type: "response.completed", response: { id: "r", status: "completed", output: items, usage: { input_tokens: 1, output_tokens: 2, total_tokens: 3 } } });
  const sse = events.map((event: any) => `event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`).join("");
  let forwarded: any;
  f.native.options.provider.forward = async (raw: string) => { forwarded = JSON.parse(raw); return new Response(sse, { headers: { "Content-Type": "text/event-stream" } }); };
  try {
    const base = await provider.listen();
    const response = await fetch(base + "/responses", { method: "POST", headers: { Authorization: "Bearer " + provider.token }, body: request });
    assert.equal(response.status, 200); assert.equal(await response.text(), sse);
    assert.equal(forwarded.parallel_tool_calls, true); assert.deepEqual(forwarded.tools.map((tool: any) => tool.name), [tools[0].name]);
  } finally { f.runtime.close(); }
});

test("tool RPCs run FIFO with original IDs/results; ordinary RPC and notifications stay responsive", async () => {
  const release = latch(), order: string[] = []; let running = 0, maximum = 0;
  const f = fixture(async call => { running++; maximum = Math.max(maximum, running); order.push("start:" + call.callId);
    if (call.callId === "first") await release.promise; order.push("end:" + call.callId); running--; return result(call.callId); });
  try {
    const first = f.call("first"), second = f.call("second");
    assert.deepEqual(order, ["start:first"]);
    const rpc = f.native.call("fixture/read", {});
    const outgoing = f.sent.at(-1);
    await f.receive({ id: outgoing.id, result: { ready: true } }); assert.deepEqual(await rpc, { ready: true });
    await f.receive({ method: "item/started", params: { threadId: "thread-fixture" } }); assert.deepEqual(f.notices, ["item/started"]);
    release.resolve(); await Promise.all([first, second]);
    assert.equal(maximum, 1); assert.deepEqual(order, ["start:first", "end:first", "start:second", "end:second"]);
    assert.deepEqual(f.sent.filter(value => String(value.id).startsWith("rpc-")), [
      { id: "rpc-first", result: result("first") }, { id: "rpc-second", result: result("second") }]);
    assert.equal(f.native.toolQueueCalls, 0); assert.equal(f.native.toolQueueBytes, 0);
  } finally { release.resolve(); f.runtime.close(); }
});

for (const failure of ["throw", "unsuccessful", "revoked", "owner", "turn", "interrupt", "close", "namespace", "malformed"] as const) {
  test("serial queue stops remaining dispatch after " + failure, async () => {
    const release = latch(), calls: string[] = [];
    const f = fixture(async call => { calls.push(call.callId); await release.promise;
      if (failure === "throw") throw Error("actual effect requires reconciliation");
      return result(call.callId, failure !== "unsuccessful"); });
    try {
      const first = f.call("first"), second = f.call("second");
      if (failure === "revoked") f.revoke();
      if (failure === "owner") f.changeOwner();
      if (failure === "turn") f.native.threads.get("thread-fixture").turnId = "new-turn";
      if (failure === "namespace" || failure === "malformed") await f.receive({ id: "rpc-invalid", method: "item/tool/call", params: {
        threadId: "thread-fixture", turnId: "turn-fixture", callId: failure === "malformed" ? null : "invalid", tool: tools[0].name,
        namespace: "not-allowed", arguments: {} } });
      if (failure === "interrupt") {
        const interrupt = f.runtime.interrupt("thread-fixture"), outgoing = f.sent.at(-1);
        await f.receive({ id: outgoing.id, result: {} }); await interrupt;
      }
      if (failure === "close") f.runtime.close();
      release.resolve(); await Promise.all([first, second]);
      await f.call("third");
      assert.deepEqual(calls, ["first"]);
      const replies = f.sent.filter(value => String(value.id).startsWith("rpc-"));
      assert.ok(replies.every(value => value.result.success === false));
      if (failure === "close") assert.equal(replies.length, 0);
      assert.equal(f.native.toolQueueCalls, 0); assert.equal(f.native.toolQueueBytes, 0);
    } finally { release.resolve(); f.runtime.close(); }
  });
}

test("tool queue count and byte budgets include active call and do not launch overflow", async () => {
  for (const kind of ["count", "bytes"] as const) {
    const release = latch(), calls: string[] = [];
    const f = fixture(async call => { calls.push(call.callId); await release.promise; return result(call.callId); });
    try {
      const pending = [f.call("first")];
      if (kind === "count") for (let n = 1; n <= 32; n++) pending.push(f.call("queued-" + n));
      else pending.push(f.call("oversize", { path: "x".repeat(1024 * 1024) }));
      assert.ok(f.native.toolQueueCalls <= 32); assert.ok(f.native.toolQueueBytes <= 1024 * 1024);
      release.resolve(); await Promise.all(pending); await tick();
      assert.deepEqual(calls, ["first"]); assert.ok(f.failures.length); assert.equal(f.native.toolQueueCalls, 0);
    } finally { release.resolve(); f.runtime.close(); }
  }
});

test("turn terminal cannot overtake an active dispatcher receipt or pending tool", async () => {
  const receipt = latch(), calls: string[] = [];
  const f = fixture(async call => { calls.push(call.callId); await receipt.promise; return result(call.callId); });
  try {
    const first = f.call("first"), second = f.call("second");
    await assert.rejects(f.receive({ method: "turn/completed", params: { threadId: "thread-fixture", turn: { id: "turn-fixture", status: "completed" } } }), /terminal_before_results/);
    assert.equal(f.native.threads.get("thread-fixture").turnId, "turn-fixture");
    assert.deepEqual(f.notices, []);
    receipt.resolve(); await Promise.all([first, second]); assert.deepEqual(calls, ["first"]);
    await assert.rejects(f.receive({ method: "turn/completed", params: { threadId: "thread-fixture", turn: { id: "turn-fixture", status: "completed" } } }), /terminal_before_results/);
    f.runtime.close();
    await f.receive({ method: "turn/completed", params: { threadId: "thread-fixture", turn: { id: "turn-fixture", status: "completed" } } });
    assert.deepEqual(f.notices, []);
  } finally { receipt.resolve(); f.runtime.close(); }
});

test("ordinary completed turn is delivered after all dispatcher receipts return", async () => {
  const f = fixture(async call => result(call.callId)); let refreshed = 0;
  // This check isolates terminal ordering. Original complete-history parsing
  // is also run from team-owned-runtime.test.ts; no disk durability is claimed.
  f.native.refreshHistory = () => { refreshed++; };
  try {
    await Promise.all([f.call("first"), f.call("second")]);
    await f.receive({ method: "turn/completed", params: { threadId: "thread-fixture", turn: { id: "turn-fixture", status: "completed" } } });
    assert.equal(refreshed, 1); assert.deepEqual(f.notices, ["turn/completed"]);
    assert.equal(f.native.threads.get("thread-fixture").turnId, undefined);
    assert.equal(f.sent.filter(value => value.result?.success === true).length, 2);
  } finally { f.runtime.close(); }
});

test("a turn admits 4096 unique calls then refuses more without forgetting original IDs", async () => {
  let executions = 0;
  const f = fixture(async call => { executions++; return result(call.callId); });
  try {
    for (let n = 0; n < 4096; n++) await f.call("bounded-" + n);
    const seen = f.native.threads.get("thread-fixture").toolCallIds;
    assert.equal(seen.size, 4096);
    const original = [...seen];
    await f.call("overflow"); await f.call("bounded-0", { path: "changed" });
    assert.equal(executions, 4096); assert.deepEqual([...seen], original);
    assert.equal(f.sent.find(value => value.id === "rpc-overflow")?.result.success, false);
    assert.equal(f.sent.at(-1).result.success, false);
  } finally { f.runtime.close(); }
});

for (const phase of ["pending", "completed"] as const) for (const changed of [false, true]) {
  test(`duplicate ${phase} call ID with ${changed ? "changed" : "same"} arguments requires reconciliation, never dispatches twice`, async () => {
    const receipt = latch(), calls: string[] = [];
    const f = fixture(async call => { calls.push(call.callId); await receipt.promise; return result(call.callId); });
    try {
      const first = f.call("original", { path: "source.md" });
      if (phase === "completed") { receipt.resolve(); await first; }
      await f.receive({ id: "rpc-duplicate", method: "item/tool/call", params: { threadId: "thread-fixture", turnId: "turn-fixture",
        callId: "original", tool: tools[0].name, arguments: { path: changed ? "other.md" : "source.md" } } });
      receipt.resolve(); await first; await f.call("later");
      assert.deepEqual(calls, ["original"]);
      assert.equal(f.sent.find(value => value.id === "rpc-duplicate")?.result.success, false);
      assert.equal(f.sent.find(value => value.id === "rpc-later")?.result.success, false);
    } finally { receipt.resolve(); f.runtime.close(); }
  });
}

for (const state of ["active", "stopped", "closed", "revoked", "owner"] as const) {
  test("owned provider refuses a new model request when queue authority is " + state, async () => {
    const receipt = latch();
    const f = fixture(async call => { await receipt.promise; return result(call.callId, false); });
    let work: Promise<void> | undefined;
    try {
      if (state === "active" || state === "stopped") work = f.call("first");
      if (state === "stopped") { receipt.resolve(); await work; }
      if (state === "closed") f.runtime.close();
      if (state === "revoked") f.revoke();
      if (state === "owner") f.changeOwner();
      assert.throws(() => f.native.provider.prepare(request), /queue_not_ready|revoked|owner-changed/);
    } finally { receipt.resolve(); await work; f.runtime.close(); }
  });
}

test("provider rechecks trusted queue readiness after preparing a request, before actual forwarding", async () => {
  let ready = true, forwarded = 0;
  const provider = new TeamOwnedProvider({ ...ports(), nextStepIdempotencyKey() { ready = false; return "step-fixture"; },
    forward: async () => { forwarded++; return new Response(); } }, () => { if (!ready) throw Error("queue-stopped"); });
  try {
    const base = await provider.listen();
    const response = await fetch(base + "/responses", { method: "POST", headers: { Authorization: "Bearer " + provider.token }, body: request });
    assert.equal(response.status, 502); assert.equal(forwarded, 0);
    assert.equal((await response.json() as any).error.code, "team_owned_provider_rejected");
  } finally { provider.close(); }
});

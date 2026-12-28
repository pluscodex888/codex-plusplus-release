import test from "node:test";
import assert from "node:assert/strict";
import { installTeamNativeConnectionFence, getTeamNativeConnectionFence, type TeamNativeConnectionFenceContract } from "../src/team/team-native-connection-fence";

const contract: TeamNativeConnectionFenceContract = { fingerprintId: "chatgpt-26.911.7940", contract: "team-native-mutation-fence/v1" };
const request = (method: string, threadId = "thread-a") => ({ id: `${method}-${threadId}`, method, params: { threadId } });
function deferred<T = void>() { let resolve!: (value: T | PromiseLike<T>) => void; let reject!: (error: unknown) => void; const promise = new Promise<T>((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; }
function fixture() {
  const calls: Array<{ path: string; receiver: unknown; args: any[] }> = [];
  const result = { native: true };
  const connection = {
    internalResponseHandlers: new Map<string, unknown>(),
    sendInternalRequest(this: unknown, ...args: any[]) { calls.push({ path: "internal", receiver: this, args }); return result; },
    clientRequestQueue: {
      pendingRequests: new Map<string, unknown>(),
      dispatch(this: unknown, ...args: any[]) { calls.push({ path: "queue", receiver: this, args }); return result; },
    },
  };
  const original = { internal: connection.sendInternalRequest, queue: connection.clientRequestQueue.dispatch };
  const install = () => installTeamNativeConnectionFence(connection, { enabled: true, contract })!;
  return { connection, calls, result, original, install };
}

test("disabled or unverified installation preserves both methods and original result/receiver/args", () => {
  for (const options of [{ enabled: false, contract }, { enabled: true }, { enabled: true, contract: { ...contract, fingerprintId: "unknown" } as any }]) {
    const f = fixture();
    assert.equal(installTeamNativeConnectionFence(f.connection, options), undefined);
    assert.equal(f.connection.sendInternalRequest, f.original.internal);
    assert.equal(f.connection.clientRequestQueue.dispatch, f.original.queue);
    assert.equal(getTeamNativeConnectionFence(f.connection), undefined);
  }
  const f = fixture(), fence = f.install();
  assert.equal(f.install(), fence);
  assert.equal(getTeamNativeConnectionFence(f.connection), fence);
  const receiver = { originalThis: true }, req = request("turn/start"), opts = { timeoutMs: 3 };
  assert.equal(f.connection.sendInternalRequest.call(receiver, req, opts), f.result);
  const dest = { type: "host" }, schedule = { priority: "high" };
  assert.equal(f.connection.clientRequestQueue.dispatch.call(receiver, dest, req, "id", schedule, 7), f.result);
  assert.equal(f.calls[0].receiver, receiver);
  assert.equal(f.calls[0].args[0], req);
  assert.equal(f.calls[0].args[1], opts);
  assert.equal(f.calls[1].receiver, receiver);
  assert.deepEqual(f.calls[1].args, [dest, req, "id", schedule, 7]);
});

test("desktop queue and mobile internal mutations cannot enter the history transaction", async () => {
  const f = fixture(), fence = f.install(), entered = deferred(), finish = deferred();
  const transaction = fence.withExclusiveThread("thread-a", async () => { entered.resolve(); await finish.promise; return "applied"; });
  await entered.promise;
  const desktop = f.connection.clientRequestQueue.dispatch({ type: "window" }, request("turn/start"), "id", {}, 9);
  const mobile = f.connection.sendInternalRequest(request("turn/steer"), { timeoutMs: 20 });
  assert.equal(f.calls.length, 0);
  finish.resolve();
  assert.equal(await transaction, "applied");
  assert.equal(await desktop, f.result);
  assert.equal(await mobile, f.result);
  assert.deepEqual(f.calls.map(call => call.path), ["queue", "internal"]);
});

test("exclusive protection is registered synchronously before callback acquisition", async () => {
  const f = fixture(), fence = f.install(), finish = deferred();
  const transaction = fence.withExclusiveThread("thread-a", () => finish.promise);
  const queued = f.connection.sendInternalRequest(request("thread/rollback"));
  assert.equal(f.calls.length, 0);
  finish.resolve();
  await transaction;
  await queued;
  assert.equal(f.calls.length, 1);
});

test("all protected mutation routes wait, reads, interrupt and another thread retain exact native return", async () => {
  const f = fixture(), fence = f.install(), entered = deferred(), finish = deferred();
  const transaction = fence.withExclusiveThread("thread-a", async () => { entered.resolve(); await finish.promise; });
  await entered.promise;
  const mutations = ["turn/start", "turn/steer", "turn/addUserMessage", "thread/resume", "thread/inject_items", "thread/rollback", "thread/compact/start", "thread/compact", "thread/archive", "thread/unarchive", "thread/delete"];
  const pending = mutations.map(method => f.connection.sendInternalRequest(request(method)));
  assert.equal(f.calls.length, 0);
  for (const req of [request("turn/interrupt"), request("thread/read"), request("turn/start", "thread-b")]) assert.equal(f.connection.sendInternalRequest(req), f.result);
  assert.equal(f.connection.clientRequestQueue.dispatch({}, request("turn/interrupt"), "id", {}, null), f.result);
  assert.equal(f.calls.length, 4);
  finish.resolve(); await transaction; await Promise.all(pending);
  assert.equal(f.calls.length, 4 + mutations.length);
});

test("native pending desktop queued/sent and internal mutations refuse transaction until acknowledged", async () => {
  for (const method of ["turn/start", "turn/addUserMessage"]) for (const kind of ["queued", "sent", "internal"]) {
    const f = fixture(), fence = f.install(), req = request(method);
    if (kind === "internal") f.connection.internalResponseHandlers.set("id", { method: req.method, conversationId: "thread-a", startedAtMs: 1 });
    else f.connection.clientRequestQueue.pendingRequests.set("id", { id: "id", request: req, method: req.method, params: req.params, conversationId: "thread-a", queuedAtMs: 0, startedAtMs: kind === "sent" ? 1 : null });
    let invoked = false;
    await assert.rejects(fence.withExclusiveThread("thread-a", async () => { invoked = true; }), /pending_mutation/);
    assert.equal(invoked, false);
    f.connection.internalResponseHandlers.clear(); f.connection.clientRequestQueue.pendingRequests.clear();
    await fence.withExclusiveThread("thread-a", async () => { invoked = true; });
    assert.equal(invoked, true);
  }
});

test("unknown pending shapes refuse rather than assume idle; valid foreign pending does not block", async () => {
  const f = fixture(), fence = f.install();
  for (const value of [null, {}, { method: "turn/start", startedAtMs: 1 }, { method: "turn/steer", conversationId: "thread-a", startedAtMs: null }]) {
    f.connection.internalResponseHandlers.set("id", value);
    await assert.rejects(fence.withExclusiveThread("thread-a", async () => {}), /pending_unknown/);
  }
  f.connection.internalResponseHandlers.set("id", { method: "turn/start", conversationId: "thread-b", startedAtMs: 1 });
  await fence.withExclusiveThread("thread-a", async () => {});
  const req = request("turn/start");
  f.connection.clientRequestQueue.pendingRequests.set("id", { method: req.method, request: req, params: req.params, conversationId: "wrong", startedAtMs: null });
  await assert.rejects(fence.withExclusiveThread("thread-a", async () => {}), /pending_unknown/);
});

test("transaction injection and nested same-thread action are reentrant without self-deadlock", async () => {
  const f = fixture(), fence = f.install();
  await fence.withExclusiveThread("thread-a", async () => {
    assert.equal(f.connection.sendInternalRequest(request("thread/inject_items")), f.result);
    assert.equal(f.connection.clientRequestQueue.dispatch({}, request("thread/inject_items"), "id", {}, null), f.result);
    await fence.withExclusiveThread("thread-a", async () => { assert.equal(f.connection.sendInternalRequest(request("thread/inject_items")), f.result); });
    await assert.rejects(fence.withExclusiveThread("thread-b", async () => {}), /nested_thread/);
  });
  assert.equal(f.calls.length, 3);
});

test("ALS descendants cannot leak reentrant authority beyond callback lifetime", async () => {
  const f = fixture(), fence = f.install(), escapedReady = deferred(), runEscaped = deferred(), secondReady = deferred(), finishSecond = deferred();
  let escaped!: Promise<any>;
  await fence.withExclusiveThread("thread-a", async () => {
    escaped = (async () => { await runEscaped.promise; escapedReady.resolve(); return f.connection.sendInternalRequest(request("thread/inject_items")); })();
  });
  const second = fence.withExclusiveThread("thread-a", async () => { secondReady.resolve(); await finishSecond.promise; });
  await secondReady.promise;
  runEscaped.resolve(); await escapedReady.promise;
  assert.equal(f.calls.length, 0);
  finishSecond.resolve(); await second; await escaped;
  assert.equal(f.calls.length, 1);
});

test("failed transactions release queued mutations and following exclusive work", async () => {
  const f = fixture(), fence = f.install(), entered = deferred(), finish = deferred();
  const error = new Error("readback failed");
  const failed = fence.withExclusiveThread("thread-a", async () => { entered.resolve(); await finish.promise; throw error; });
  const assertion = assert.rejects(failed, e => e === error);
  await entered.promise;
  const queued = f.connection.sendInternalRequest(request("turn/start"));
  let secondRan = false;
  const second = fence.withExclusiveThread("thread-a", async () => { assert.equal(f.calls.length, 0); secondRan = true; });
  finish.resolve(); await assertion; await second; await queued;
  assert.equal(secondRan, true);
  assert.equal(f.calls.length, 1);
});

test("hook replacement refuses exclusive acquisition without silently reinstalling", async () => {
  for (const target of ["internal", "dispatch", "queue"]) {
    const f = fixture(), fence = f.install();
    if (target === "internal") f.connection.sendInternalRequest = f.original.internal;
    if (target === "dispatch") f.connection.clientRequestQueue.dispatch = f.original.queue;
    if (target === "queue") f.connection.clientRequestQueue = { dispatch: f.original.queue, pendingRequests: new Map() };
    assert.equal(f.install(), fence);
    await assert.rejects(fence.withExclusiveThread("thread-a", async () => {}), /hook_changed/);
  }
});

test("hook replacement during history transaction cannot be reported as a successful exclusive operation", async () => {
  const f = fixture(), fence = f.install();
  await assert.rejects(fence.withExclusiveThread("thread-a", async () => {
    f.connection.clientRequestQueue.dispatch = f.original.queue;
    return "must not report completion";
  }), /hook_changed/);
});

test("separate threads hold independent exclusive transactions", async () => {
  const f = fixture(), fence = f.install(), aEntered = deferred(), bEntered = deferred(), finish = deferred();
  const a = fence.withExclusiveThread("thread-a", async () => { aEntered.resolve(); await finish.promise; });
  await aEntered.promise;
  const b = fence.withExclusiveThread("thread-b", async () => { bEntered.resolve(); await finish.promise; });
  await bEntered.promise;
  assert.equal(f.calls.length, 0);
  finish.resolve(); await Promise.all([a, b]);
});

test("conversationId takes precedence exactly as the native pending schema", async () => {
  const f = fixture(), fence = f.install(), entered = deferred(), finish = deferred();
  const transaction = fence.withExclusiveThread("thread-a", async () => { entered.resolve(); await finish.promise; });
  await entered.promise;
  const queued = f.connection.sendInternalRequest({ id: "i", method: "thread/inject_items", params: { conversationId: "thread-a", threadId: "thread-b" } });
  assert.equal(f.calls.length, 0);
  finish.resolve(); await transaction; await queued;
});

test("unsupported native connection shape or frozen methods is not partially installed", () => {
  const f = fixture();
  assert.equal(installTeamNativeConnectionFence({}, { enabled: true, contract }), undefined);
  Object.freeze(f.connection.clientRequestQueue);
  assert.equal(f.install(), undefined);
  assert.equal(f.connection.sendInternalRequest, f.original.internal);
  assert.equal(f.connection.clientRequestQueue.dispatch, f.original.queue);
});

import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamNativeSideCoordinator, type NativeSideAdmission, type NativeSideCoordinatorPorts } from "../src/team/team-native-side-coordinator";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { handleTeamNativeDesktopSteer, TeamNativeSideIngress } from "../src/team/team-native-side-ingress";

function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const directory = mkdtempSync(join(temp, "native-side-coordinator-")), path = join(directory, "side.sqlite");
  let db = new DatabaseSync(path), current: TeamOwnerScopeSnapshot = Object.freeze({ accountScope: "a".repeat(64), generation: 1,
    owner: { authority: "https://example.test", answerUserId: "answer-a", relayUserId: "1" } });
  const original = current, parent = "1".repeat(32), calls: string[] = [], notices: unknown[] = [], lookups: string[] = [], reads: string[] = [];
  const snapshots = new Map<string, Record<string, unknown>>(), streams = new Map<string, { controller: ReadableStreamDefaultController<Uint8Array>; id: string; runId: string }>();
  let parentActive = true, serial = 2, sourceCaptures = 0;
  const startBody = (input: Parameters<NativeSideCoordinatorPorts["execute"]>[0]) => {
    const id = teamBytesDigest(canonicalJSON(["team-workstream/v1", input.ownerScope.accountScope, input.threadId, input.parentRunId, input.messageId]));
    return JSON.stringify({ model: "team:1", context_receipt_id: "accepted-receipt", client_turn_id: id, idempotency_key: id,
      input: input.input, max_model_steps: 7, max_cost_quota: 123, budget_policy_version: "policy-before-restart",
      workstream_protocol: "team-workstream/v1", parent_run_id: input.parentRunId }, null, 2) + "\n";
  };
  const ports: NativeSideCoordinatorPorts = {
    database: db as unknown as TeamSqliteDatabase,
    assertScope: value => { if (value !== current) throw new Error("team_owner_scope_stale"); },
    capture: input => {
      sourceCaptures++;
      if (!parentActive || input.parentRunId !== parent) throw new Error("team_side_parent_unavailable");
      if (input.expectedNativeTurnId !== "native-turn") throw new Error("team_side_native_turn_mismatch");
      return { clientTurnId: teamBytesDigest(canonicalJSON(["team-workstream/v1", input.ownerScope.accountScope, input.threadId, input.parentRunId, input.messageId])),
        threadId: input.threadId, parentRunId: input.parentRunId, nativeTurnId: input.expectedNativeTurnId, messageId: input.messageId,
        inputRaw: canonicalJSON(input.input), model: "team:1" };
    },
    execute: async input => {
      input.onRunStartPrepared(startBody(input));
      calls.push(input.messageId);
      const id = teamBytesDigest(canonicalJSON(["team-workstream/v1", input.ownerScope.accountScope, input.threadId, input.parentRunId, input.messageId]));
      const runId = (serial++).toString(16).padStart(32, "0");
      input.onRunAccepted(runId);
      snapshots.set(runId, { id: runId, session_id: input.threadId, parent_run_id: input.parentRunId,
        workstream_id: runId, workstream_kind: "intake", state: "running" });
      const body = new ReadableStream<Uint8Array>({ start: controller => streams.set(input.messageId, { controller, id, runId }) });
      return new Response(body, { headers: { "content-type": "text/event-stream" } });
    },
    lookupRun: async (_scope, raw) => { lookups.push(raw); return { status: 404, body: Buffer.from('{"success":false}') }; },
    readRun: async (_scope, runId) => { reads.push(runId); return structuredClone(snapshots.get(runId)!); },
    notify: async notice => { notices.push(notice); },
  };
  let coordinator = new TeamNativeSideCoordinator(ports);
  t.after(() => { db.close(); assert.ok(directory.startsWith(temp + "\\")); rmSync(directory, { recursive: true, force: true }); });
  const admission = (messageId: string, overrides: Partial<NativeSideAdmission> = {}): NativeSideAdmission => ({ ownerScope: current,
    threadId: "thread", parentRunId: parent, expectedNativeTurnId: "native-turn", messageId, input: [{ type: "text", text: "Full request " + messageId }],
    origin: "desktop", correlation: { requestId: "request-" + messageId, connectionId: "connection", hostId: "local", webContentsId: 1 }, fingerprintId: "chatgpt-26.911.7940", ...overrides });
  const snapshotCompleted = (messageId: string, text = "Reply " + messageId) => {
    const entry = streams.get(messageId)!;
    Object.assign(snapshots.get(entry.runId)!, { state: "completed", assistant_action: "respond", completion_scope: "turn", assistant_reply: text, assistant_reply_digest: teamBytesDigest(text) });
    return entry;
  };
  return { get coordinator() { return coordinator; }, get scope() { return current; }, original, ports, calls, notices, snapshots, streams, admission, snapshotCompleted, startBody, lookups, reads,
    captures: () => sourceCaptures,
    readStored: (id: string) => JSON.parse(String(db.prepare("SELECT record_json FROM team_native_side_messages WHERE client_turn_id=?").get(id)!.record_json)),
    stopParent: () => { parentActive = false; },
    changeOwner: (account = "b") => { current = Object.freeze({ accountScope: account.repeat(64), generation: current.generation + 1,
      owner: { authority: "https://example.test", answerUserId: "answer-" + account, relayUserId: account === "a" ? "1" : "2" } }); return current; },
    reopen: () => { db.close(); db = new DatabaseSync(path); ports.database = db as unknown as TeamSqliteDatabase; coordinator = new TeamNativeSideCoordinator(ports); return coordinator; },
    waitCalls: async (count: number) => { for (let i = 0; calls.length < count && i < 20; i++) await new Promise(resolve => setImmediate(resolve)); assert.equal(calls.length, count); },
    finish: (messageId: string, options: { text?: string; responseId?: string; snapshotText?: string; failed?: boolean; duplicate?: boolean } = {}) => {
      const text = options.text ?? "Reply " + messageId;
      const entry = options.failed ? streams.get(messageId)! : snapshotCompleted(messageId, options.snapshotText ?? text);
      if (options.failed) snapshots.get(entry.runId)!.state = "failed";
      const type = options.failed ? "response.failed" : "response.completed";
      const response = { id: options.responseId ?? "resp_team_" + entry.id, model: "team:1", status: options.failed ? "failed" : "completed",
        output: options.failed ? [] : [{ id: "msg_team_" + entry.id, type: "message", role: "assistant", status: "completed", content: [{ type: "output_text", text, annotations: [] }] }] };
      const raw = `event: ${type}\r\ndata: ${JSON.stringify({ type, response })}\r\n\r\n`;
      const bytes = new TextEncoder().encode(raw + (options.duplicate ? raw : ""));
      // Split inside UTF-8 and SSE boundaries; the projection must retain bytes.
      for (let i = 0; i < bytes.length; i += 11) entry.controller.enqueue(bytes.slice(i, i + 11)); entry.controller.close();
    },
  };
}

test("side history pages retain every message across restart and account/thread boundaries", t => {
  const f = fixture(t), ids: string[] = [];
  for (let n = 1; n <= 23; n++) ids.push(f.coordinator.admit(f.admission("page-" + n)).clientTurnId);
  f.coordinator.admit(f.admission("different-thread", { threadId: "other-thread" }));
  f.changeOwner(); f.coordinator.admit(f.admission("different-account")); f.changeOwner("a"); f.reopen();
  const all: string[] = []; let before: number | undefined;
  do {
    const next = f.coordinator.readPage(f.scope, "thread", before);
    all.unshift(...next.records.map(row => row.clientTurnId)); before = next.olderThan ?? undefined;
  } while (before !== undefined);
  assert.deepEqual(all, ids); assert.equal(f.calls.length, 0);
  assert.deepEqual(JSON.parse(f.coordinator.readMessage(f.scope, ids[0])!.inputRaw), f.admission("page-1").input);
  f.changeOwner(); assert.equal(f.coordinator.readMessage(f.scope, ids[0]), undefined);
});

test("native-turn history hint preserves old ACK recovery without capturing later direct turns", async t => {
  const f = fixture(t);
  let activePrimary = true, ownerCalls = 0, executions = 0;
  const ingress = new TeamNativeSideIngress({
    handlesThread: (thread, turn) => activePrimary && thread === "thread" || !!turn && f.coordinator.hasNativeTurn(thread, turn),
    ownerScope: async () => { ownerCalls++; return f.scope; },
    assertScope: scope => f.ports.assertScope(scope),
    primaryIdentity: () => activePrimary ? { parentRunId: "1".repeat(32), nativeTurnId: "native-turn" } : undefined,
    readThread: (scope, thread) => f.coordinator.readThread(scope, thread),
    admit: input => f.coordinator.admit(input),
    execute: async () => { executions++; },
  });
  const admission = f.admission("old-side"), request = {
    params: { threadId: admission.threadId, expectedTurnId: admission.expectedNativeTurnId,
      input: admission.input, clientUserMessageId: admission.messageId },
    origin: admission.origin, correlation: admission.correlation, fingerprintId: admission.fingerprintId,
  };
  const first = await ingress.acceptSteer(request);
  assert.ok(first); assert.equal(f.captures(), 1); assert.equal(executions, 0);
  assert.equal(f.coordinator.hasNativeTurn("thread", "native-turn"), true);
  assert.equal(f.coordinator.hasNativeTurn("thread", "later-direct-turn"), false);
  assert.equal(f.coordinator.hasNativeTurn("other-thread", "native-turn"), false);
  assert.equal(f.coordinator.hasNativeTurn("thread", ""), false);
  activePrimary = false; f.stopParent(); f.reopen();
  // This receipt really survived in SQLite; same turn/message retries are
  // owner checked and resolve the existing admission without recapture.
  const retry = await ingress.acceptSteer(request);
  assert.deepEqual(retry!.receipt, first.receipt);
  assert.equal(ownerCalls, 2); assert.equal(f.captures(), 1); assert.equal(executions, 0);

  const direct = { ...request, params: { ...request.params, expectedTurnId: "later-direct-turn", clientUserMessageId: "direct-message" },
    correlation: { ...request.correlation, requestId: "direct-steer" } };
  assert.equal(await ingress.acceptSteer(direct), null);
  const sent: unknown[] = [];
  assert.equal(await handleTeamNativeDesktopSteer(ingress,
    { type: "mcp-request", hostId: "local", request: { id: "direct-steer", method: "turn/steer", params: direct.params } },
    { connectionId: "connection", webContentsId: 1, fingerprintId: "chatgpt-26.911.7940" },
    value => sent.push(value), error => { throw error; }), false);
  assert.equal(ownerCalls, 2); assert.equal(f.captures(), 1); assert.equal(executions, 0);
  assert.deepEqual(sent, []); assert.deepEqual(f.calls, []); assert.deepEqual(f.reads, []); assert.deepEqual(f.lookups, []);

  // A live primary always owns the ingress decision; a stale/future native
  // turn must still fail inside team intake rather than escape into native.
  activePrimary = true;
  await assert.rejects(ingress.acceptSteer(direct), /team_side_parent_unavailable/);
  assert.equal(ownerCalls, 3); assert.equal(f.captures(), 1); assert.equal(executions, 0);
});

test("committed context reads full verified pairs through a stable predecessor watermark and excludes unknown/current/future records", async t => {
  const f = fixture(t), a = f.coordinator.admit(f.admission("context-a"));
  const done = f.coordinator.execute(f.scope, a.clientTurnId); await f.waitCalls(1); f.finish("context-a", { text: "Answer 🧪" }); await done;
  const b = f.coordinator.admit(f.admission("context-b")), c = f.coordinator.admit(f.admission("context-c"));
  const before = f.coordinator.committedHistory(f.scope, "thread", b.clientTurnId);
  assert.equal(before.watermark, a.admissionSequence); assert.equal(before.beforeClientTurnId, b.clientTurnId);
  assert.deepEqual(before.entries.map(item => item.clientTurnId), [a.clientTurnId]);
  assert.equal(before.entries[0].reply, "Answer 🧪"); assert.equal(before.entries[0].inputRaw, canonicalJSON(f.admission("context-a").input));
  const full = f.coordinator.committedHistory(f.scope, "thread");
  assert.equal(full.watermark, c.admissionSequence); assert.equal(full.entries.length, 1);
  assert.throws(() => f.coordinator.committedHistory(f.scope, "wrong-thread", b.clientTurnId), /identity_invalid/);
  assert.deepEqual(f.reopen().committedHistory(f.scope, "thread", b.clientTurnId), before);
  f.changeOwner(); assert.equal(f.coordinator.committedHistory(f.scope, "thread").entries.length, 0);
  assert.throws(() => f.coordinator.committedHistory(f.scope, "thread", b.clientTurnId), /not_found/);
  assert.equal(f.calls.length, 1); assert.equal(f.lookups.length, 0);
});

test("model-context history includes more than a UI page of committed receipts", async t => {
  const f = fixture(t), ids: string[] = [];
  for (let n = 0; n < 12; n++) {
    const name = "full-context-" + n, receipt = f.coordinator.admit(f.admission(name)); ids.push(receipt.clientTurnId);
    const done = f.coordinator.execute(f.scope, receipt.clientTurnId); await f.waitCalls(n + 1); f.finish(name); await done;
  }
  assert.equal(f.coordinator.readPage(f.scope, "thread").records.length, 10);
  assert.deepEqual(f.coordinator.committedHistory(f.scope, "thread").entries.map(item => item.clientTurnId), ids);
});

test("admission is durable before ACK and executes nothing; duplicate correlation and body are bound", async t => {
  const f = fixture(t), input = f.admission("one"), receipt = f.coordinator.admit(input);
  assert.equal(receipt.state, "queued"); assert.deepEqual(f.calls, []);
  const stored = f.readStored(receipt.clientTurnId);
  assert.equal(stored.inputRaw, canonicalJSON(input.input)); assert.deepEqual(stored.originalOwnerScope, f.scope);
  assert.equal(stored.nativeTurnId, "native-turn"); assert.deepEqual(stored.correlation, input.correlation);
  assert.equal("originalOwnerScope" in receipt, false); assert.equal("correlation" in receipt, false);
  assert.deepEqual(f.coordinator.admit(input), receipt); assert.equal(f.captures(), 1);
  const rerouted = { ...input, correlation: { requestId: 42, connectionId: "reconnected", hostId: "local" as const, commandId: "one" }, origin: "mobile" as const };
  assert.deepEqual(f.coordinator.admit(rerouted), receipt); assert.deepEqual(f.readStored(receipt.clientTurnId).correlation, input.correlation);
  f.changeOwner("a");
  assert.deepEqual(f.coordinator.admit({ ...rerouted, ownerScope: f.scope }), receipt); assert.equal(f.captures(), 1);
  input.ownerScope = f.scope;
  assert.deepEqual(f.coordinator.admit(input), receipt);
  assert.throws(() => f.coordinator.admit({ ...input, input: [{ text: "changed" }] }), /message_conflict/);
  assert.throws(() => f.coordinator.admit({ ...input, expectedNativeTurnId: "different-native" }), /message_conflict/);
  assert.throws(() => f.coordinator.admit({ ...input, messageId: "two" }), /correlation_conflict/);
  const batch = { requestId: "batch-request", connectionId: "mobile", hostId: "local" as const };
  f.coordinator.admit(f.admission("batch-a", { origin: "mobile", correlation: { ...batch, commandId: "batch-a" } }));
  f.coordinator.admit(f.admission("batch-b", { origin: "mobile", correlation: { ...batch, commandId: "batch-b" } }));
  f.reopen(); assert.deepEqual(f.coordinator.get(f.scope, receipt.clientTurnId), receipt);
  assert.equal(f.coordinator.readThread(f.scope, "thread")[0].inputRaw, stored.inputRaw);
  await new Promise(resolve => setImmediate(resolve)); assert.deepEqual(f.calls, []);
  assert.ok(f.notices.every(value => !Object.hasOwn(value as object, "reply") && !Object.hasOwn(value as object, "inputRaw")));
});

test("FIFO starts only ACKed messages in admission order and stores separate completed replies", async t => {
  const f = fixture(t), a = f.coordinator.admit(f.admission("a")), b = f.coordinator.admit(f.admission("b"));
  const second = f.coordinator.execute(f.scope, b.clientTurnId); assert.deepEqual(f.calls, []);
  const first = f.coordinator.execute(f.scope, a.clientTurnId); await f.waitCalls(1);
  assert.equal(f.coordinator.get(f.scope, a.clientTurnId)!.state, "accepted");
  f.finish("a", { text: "完整旁路答复 🧪" }); const finishedA = await first; await f.waitCalls(2);
  f.finish("b"); const finishedB = await second;
  assert.equal(finishedA.state, "completed"); assert.equal(finishedA.reply, "完整旁路答复 🧪"); assert.equal(finishedA.replyDigest, teamBytesDigest(finishedA.reply!));
  assert.equal(finishedA.completionScope, "turn"); assert.notEqual(finishedA.sideTurnId, finishedB.sideTurnId);
  assert.deepEqual(f.calls, ["a", "b"]);
  assert.equal((await f.coordinator.execute(f.scope, a.clientTurnId)).reply, finishedA.reply); assert.equal(f.calls.length, 2);
  f.stopParent(); assert.equal(f.coordinator.admit(f.admission("a")).state, "completed");
  f.reopen(); assert.equal(f.coordinator.readThread(f.scope, "thread").length, 2); assert.equal(f.calls.length, 2);
});

test("owner generation, same-thread accounts and stopped/native-mismatched parents are isolated", async t => {
  const f = fixture(t), oldScope = f.scope, a = f.coordinator.admit(f.admission("same"));
  f.changeOwner(); assert.equal(f.coordinator.get(f.scope, a.clientTurnId), undefined); assert.deepEqual(f.coordinator.readThread(f.scope, "thread"), []);
  assert.throws(() => f.coordinator.admit(f.admission("stale", { ownerScope: oldScope })), /scope_stale/);
  const b = f.coordinator.admit(f.admission("same")); assert.notEqual(a.clientTurnId, b.clientTurnId);
  assert.throws(() => f.coordinator.admit(f.admission("wrong", { expectedNativeTurnId: "wrong" })), /native_turn_mismatch/);
  f.stopParent(); assert.throws(() => f.coordinator.admit(f.admission("stopped")), /parent_unavailable/);
  const failed = await f.coordinator.execute(f.scope, b.clientTurnId); assert.equal(failed.state, "failed"); assert.deepEqual(f.calls, []);
});

test("lost stream preserves accepted run identity and recovers by read-only snapshot without new effects", async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("lost")), execution = f.coordinator.execute(f.scope, item.clientTurnId);
  await f.waitCalls(1); f.streams.get("lost")!.controller.close();
  assert.equal((await execution).state, "needs_recovery"); assert.ok(f.coordinator.get(f.scope, item.clientTurnId)!.childRunId);
  assert.equal((await f.coordinator.execute(f.scope, item.clientTurnId)).state, "needs_recovery"); assert.equal(f.calls.length, 1);
  f.snapshotCompleted("lost"); f.reopen();
  const recovered = await f.coordinator.recover(f.scope, item.clientTurnId);
  assert.equal(recovered.state, "completed"); assert.equal(recovered.reply, "Reply lost"); assert.equal(f.calls.length, 1);
});

test("restart with sent outcome unknown never redispatches or skips the unknown FIFO barrier", async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("unknown")), later = f.coordinator.admit(f.admission("later"));
  const stored = f.readStored(item.clientTurnId); stored.state = "dispatching";
  f.ports.database.prepare("UPDATE team_native_side_messages SET record_json=? WHERE client_turn_id=?").run(JSON.stringify(stored), item.clientTurnId);
  f.reopen(); assert.equal(f.coordinator.get(f.scope, item.clientTurnId)!.state, "needs_recovery");
  assert.equal((await f.coordinator.execute(f.scope, item.clientTurnId)).state, "needs_recovery");
  assert.equal((await f.coordinator.recover(f.scope, item.clientTurnId)).state, "needs_recovery");
  assert.equal((await f.coordinator.execute(f.scope, later.clientTurnId)).state, "queued"); assert.deepEqual(f.calls, []);
});

for (const terminal of ["failed", "canceled"]) test("source " + terminal + " never creates an assistant completion", async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("failed")), execution = f.coordinator.execute(f.scope, item.clientTurnId);
  await f.waitCalls(1); f.finish("failed", { failed: true }); f.snapshots.get(f.streams.get("failed")!.runId)!.state = terminal; const result = await execution;
  assert.equal(result.state, "failed"); assert.equal(result.completionScope, undefined); assert.equal(result.reply, undefined);
});

test("an accepted run survives restart as recovery-only and can complete without starting work", async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("accepted")), runId = "7".repeat(32);
  const stored = f.readStored(item.clientTurnId); stored.state = "accepted"; stored.childRunId = runId;
  f.ports.database.prepare("UPDATE team_native_side_messages SET record_json=? WHERE client_turn_id=?").run(JSON.stringify(stored), item.clientTurnId);
  f.snapshots.set(runId, { id: runId, session_id: "thread", parent_run_id: stored.parentRunId, workstream_id: runId, workstream_kind: "intake",
    state: "completed", completion_scope: "turn", assistant_action: "respond", assistant_reply: "Recovered fact", assistant_reply_digest: teamBytesDigest("Recovered fact") });
  f.reopen(); assert.equal(f.coordinator.get(f.scope, item.clientTurnId)!.state, "needs_recovery");
  assert.equal((await f.coordinator.recover(f.scope, item.clientTurnId)).reply, "Recovered fact"); assert.deepEqual(f.calls, []);
});

for (const mode of ["response_identity", "snapshot_body", "duplicate_terminal", "nonterminal_snapshot", "snapshot_parent"] as const) test("malformed side completion remains recoverable: " + mode, async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission(mode)), execution = f.coordinator.execute(f.scope, item.clientTurnId); await f.waitCalls(1);
  f.finish(mode, { ...(mode === "response_identity" ? { responseId: "resp_wrong" } : {}), ...(mode === "snapshot_body" ? { snapshotText: "other actual reply" } : {}), duplicate: mode === "duplicate_terminal" });
  const snapshot = f.snapshots.get(f.streams.get(mode)!.runId)!;
  if (mode === "nonterminal_snapshot") snapshot.state = "awaiting_assistant";
  if (mode === "snapshot_parent") snapshot.parent_run_id = "f".repeat(32);
  const result = await execution; assert.equal(result.state, "needs_recovery"); assert.equal(result.reply, undefined); assert.equal(result.completionScope, undefined);
});

test("owner switch during dispatch records uncertainty and emits identity-only notifications", async t => {
  const f = fixture(t), scope = f.scope, item = f.coordinator.admit(f.admission("switch")), execution = f.coordinator.execute(scope, item.clientTurnId); await f.waitCalls(1);
  f.changeOwner(); f.finish("switch"); const result = await execution;
  assert.equal(result.state, "needs_recovery"); assert.equal(f.coordinator.get(f.scope, item.clientTurnId), undefined);
  await new Promise(resolve => setImmediate(resolve)); assert.ok(f.notices.every(notice => !Object.hasOwn(notice as object, "reply")));
});

test("server acceptance followed by adapter error is unknown, with no automatic fallback", async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("ack-lost"));
  f.ports.execute = async input => { input.onRunStartPrepared(f.startBody(input)); f.calls.push(input.messageId); input.onRunAccepted("2".repeat(32)); return Response.json({ error: "projection failed" }, { status: 502 }); };
  const result = await f.coordinator.execute(f.scope, item.clientTurnId);
  assert.equal(result.state, "needs_recovery"); assert.equal(result.childRunId, "2".repeat(32));
  await f.coordinator.execute(f.scope, item.clientTurnId); assert.deepEqual(f.calls, ["ack-lost"]);
});

test("lost run_start ACK recovers the original frozen request by lookup, then verifies the child snapshot", async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("start-ack-lost")), runId = "9".repeat(32);
  let frozen = "";
  f.ports.execute = async input => {
    frozen = f.startBody(input); input.onRunStartPrepared(frozen);
    assert.equal(f.readStored(item.clientTurnId).startBodyRaw, frozen);
    assert.equal(f.readStored(item.clientTurnId).startBodyDigest, teamBytesDigest(frozen));
    f.calls.push(input.messageId); throw new Error("server accepted, connection ended before receipt");
  };
  const failed = await f.coordinator.execute(f.scope, item.clientTurnId);
  assert.equal(failed.state, "needs_recovery"); assert.equal(failed.childRunId, undefined);
  assert.equal("startBodyRaw" in failed, false); assert.equal("startBodyDigest" in f.coordinator.readThread(f.scope, "thread")[0], false);
  f.reopen(); f.stopParent(); f.changeOwner("a"); // Reading prior facts needs neither a live parent nor a new context/budget.
  f.ports.capture = () => { assert.fail("recovery must not prepare a new context"); };
  f.ports.lookupRun = async (scope, raw) => {
    assert.equal(scope, f.scope); f.lookups.push(raw); assert.equal(raw, frozen);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { run_id: runId,
      parent_run_id: item.parentRunId, workstream_id: runId, workstream_kind: "intake", state: "completed" } })) };
  };
  f.ports.readRun = async (scope, id) => {
    assert.equal(scope, f.scope); assert.equal(id, runId); f.reads.push(id);
    assert.equal(f.readStored(item.clientTurnId).childRunId, runId); // Receipt is durable before run_get.
    return { id, session_id: "thread", parent_run_id: item.parentRunId, workstream_id: id, workstream_kind: "intake",
      state: "completed", completion_scope: "turn", assistant_action: "respond", assistant_reply: "保留原答复 🧪", assistant_reply_digest: teamBytesDigest("保留原答复 🧪") };
  };
  const recovered = await f.coordinator.recover(f.scope, item.clientTurnId);
  assert.equal(recovered.state, "completed"); assert.equal(recovered.reply, "保留原答复 🧪"); assert.equal(recovered.completionScope, "turn");
  assert.equal(f.readStored(item.clientTurnId).startBodyRaw, frozen);
  await f.coordinator.recover(f.scope, item.clientTurnId); await f.coordinator.execute(f.scope, item.clientTurnId);
  assert.deepEqual(f.calls, ["start-ack-lost"]); assert.deepEqual(f.lookups, [frozen]); assert.deepEqual(f.reads, [runId]);
});

for (const status of [404, 409, 502]) test("lookup HTTP " + status + " preserves uncertainty and the FIFO barrier without redispatch", async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("unknown")), later = f.coordinator.admit(f.admission("later"));
  f.ports.execute = async input => { input.onRunStartPrepared(f.startBody(input)); f.calls.push(input.messageId); throw new Error("ACK lost"); };
  await f.coordinator.execute(f.scope, item.clientTurnId); f.reopen();
  f.ports.lookupRun = async (_scope, raw) => { f.lookups.push(raw); return { status, body: Buffer.from('{"success":false}') }; };
  const result = await f.coordinator.recover(f.scope, item.clientTurnId);
  assert.equal(result.state, "needs_recovery"); assert.equal(result.failureCode, "side_lookup_http_" + status);
  assert.equal(result.reply, undefined); assert.equal(result.childRunId, undefined);
  await f.coordinator.execute(f.scope, item.clientTurnId);
  assert.equal((await f.coordinator.execute(f.scope, later.clientTurnId)).state, "queued");
  assert.deepEqual(f.calls, ["unknown"]); assert.equal(f.lookups.length, 1); assert.deepEqual(f.reads, []);
});

for (const changed of ["bytes", "budget", "input", "parent", "digest"] as const) test("frozen run_start body cannot be replaced: " + changed, async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission(changed)); let frozen = "";
  f.ports.execute = async input => {
    frozen = f.startBody(input); input.onRunStartPrepared(frozen); input.onRunStartPrepared(frozen);
    if (changed === "digest") {
      const row = f.readStored(item.clientTurnId); row.startBodyDigest = "0".repeat(64);
      f.ports.database.prepare("UPDATE team_native_side_messages SET record_json=? WHERE client_turn_id=?").run(JSON.stringify(row), item.clientTurnId);
    }
    const body = JSON.parse(frozen);
    if (changed === "budget") body.max_model_steps++;
    if (changed === "input") body.input = [];
    if (changed === "parent") body.parent_run_id = "f".repeat(32);
    const next = changed === "bytes" ? frozen + " " : changed === "digest" ? frozen : JSON.stringify(body);
    assert.throws(() => input.onRunStartPrepared(next), /start_body_(conflict|identity_mismatch)/);
    throw new Error("no changed request may be sent");
  };
  assert.equal((await f.coordinator.execute(f.scope, item.clientTurnId)).state, "needs_recovery");
  assert.equal(f.readStored(item.clientTurnId).startBodyRaw, frozen); assert.deepEqual(f.calls, []);
});

for (const mode of ["lookup_parent", "lookup_workstream", "lookup_primary", "snapshot_thread", "snapshot_waiting", "hash_corrupt", "owner_switch", "transport"] as const) test("unverified lookup cannot complete or start new work: " + mode, async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission(mode)), runId = "8".repeat(32), originalScope = f.scope;
  f.ports.execute = async input => { input.onRunStartPrepared(f.startBody(input)); f.calls.push(input.messageId); throw new Error("ACK lost"); };
  await f.coordinator.execute(f.scope, item.clientTurnId); f.reopen();
  if (mode === "hash_corrupt") {
    const row = f.readStored(item.clientTurnId); row.startBodyRaw += " ";
    f.ports.database.prepare("UPDATE team_native_side_messages SET record_json=? WHERE client_turn_id=?").run(JSON.stringify(row), item.clientTurnId);
  }
  f.ports.lookupRun = async (_scope, raw) => {
    f.lookups.push(raw);
    if (mode === "transport") throw new Error("offline");
    if (mode === "owner_switch") f.changeOwner();
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { run_id: runId, parent_run_id: mode === "lookup_parent" ? "f".repeat(32) : item.parentRunId,
      workstream_id: mode === "lookup_workstream" ? item.parentRunId : runId, workstream_kind: mode === "lookup_primary" ? "primary" : "intake" } })) };
  };
  f.snapshots.set(runId, { id: runId, session_id: mode === "snapshot_thread" ? "wrong-thread" : "thread", parent_run_id: item.parentRunId,
    workstream_id: runId, workstream_kind: "intake", state: mode === "snapshot_waiting" ? "awaiting_assistant" : "completed",
    completion_scope: "turn", assistant_action: "respond", assistant_reply: "unverified", assistant_reply_digest: teamBytesDigest("unverified") });
  if (mode === "owner_switch") {
    await assert.rejects(f.coordinator.recover(originalScope, item.clientTurnId), /scope_stale/);
    assert.equal(f.coordinator.get(f.scope, item.clientTurnId), undefined);
  } else {
    const result = await f.coordinator.recover(f.scope, item.clientTurnId);
    assert.equal(result.state, "needs_recovery"); assert.equal(result.reply, undefined); assert.equal(result.completionScope, undefined);
  }
  if (!mode.startsWith("snapshot")) assert.deepEqual(f.reads, []);
  if (mode === "hash_corrupt") assert.deepEqual(f.lookups, []);
  assert.deepEqual(f.calls, [mode]);
});

for (const known of [false, true]) test("concurrent recovery shares one read and cannot overwrite completion: known child " + known, async t => {
  const f = fixture(t), item = f.coordinator.admit(f.admission("concurrent")), runId = "6".repeat(32);
  f.ports.execute = async input => {
    input.onRunStartPrepared(f.startBody(input)); if (known) input.onRunAccepted(runId);
    f.calls.push(input.messageId); throw new Error("connection lost");
  };
  await f.coordinator.execute(f.scope, item.clientTurnId); f.reopen();
  let release!: () => void;
  const pause = new Promise<void>(resolve => { release = resolve; });
  f.ports.lookupRun = async (_scope, raw) => {
    f.lookups.push(raw); await pause;
    // An accidental second lookup returning later must never regress completion.
    return f.lookups.length === 1 ? { status: 200, body: Buffer.from(JSON.stringify({ success: true,
      data: { run_id: runId, parent_run_id: item.parentRunId, workstream_id: runId, workstream_kind: "intake" } })) }
      : { status: 404, body: Buffer.from('{}') };
  };
  f.ports.readRun = async (_scope, id) => {
    f.reads.push(id); await pause;
    return { id, session_id: "thread", parent_run_id: item.parentRunId, workstream_id: id, workstream_kind: "intake",
      state: f.reads.length === 1 ? "completed" : "running", completion_scope: "turn", assistant_action: "respond",
      assistant_reply: "One verified reply", assistant_reply_digest: teamBytesDigest("One verified reply") };
  };
  const a = f.coordinator.recover(f.scope, item.clientTurnId), b = f.coordinator.recover(f.scope, item.clientTurnId);
  release(); const results = await Promise.all([a, b]);
  assert.equal(results[0].state, "completed"); assert.deepEqual(results[0], results[1]);
  assert.equal(f.coordinator.get(f.scope, item.clientTurnId)!.reply, "One verified reply");
  assert.equal(f.lookups.length, known ? 0 : 1); assert.deepEqual(f.reads, [runId]); assert.deepEqual(f.calls, ["concurrent"]);
});

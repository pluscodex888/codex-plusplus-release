import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, mkdirSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { TeamPublicWorkspaceRegistry, readTeamDirectReturnHint, type InitialTeamHandoffFile, type PublicTeamWorkspace } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "../src/team/codex-team-agent-adapter";
import { committedTeamSideHistory } from "../src/team/team-side-context-history";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamContextReceipt } from "../src/team/team-context-store";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamNativeHistoryApplyPort } from "../src/team/team-native-history-apply";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

function errorText(error: unknown): string | undefined {
  if (!(error instanceof Error)) return undefined;
  const cause = (error as Error & { cause?: unknown }).cause;
  return cause instanceof Error ? cause.message : error.message;
}

function fixture(t: TestContext, seeded = true) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "return-runtime-")), project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64), scope = { accountScope } as TeamOwnerScopeSnapshot;
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  let handoffRaw: string | null = null, creates = 0, raw = '[{"type":"message","id":"msg_prior","role":"user","content":"original native"}]';
  let owner = true, depth = 0, injected = 0, dispatched = 0, failContext = false, failAck = false, applyMode = "apply", crashRead = false;
  const proofs = new Set<string>(), calls: string[] = [], postBodies: string[] = [];
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: true, read: () => handoffRaw,
    createIfAbsent(id, next) { creates++; if (handoffRaw !== null) return "conflict"; handoffRaw = next; proofs.add(id); return "applied"; },
    compareAndReplace({ commitId, expectedRaw, candidateRaw }) { if (handoffRaw !== expectedRaw) return "conflict"; handoffRaw = candidateRaw; proofs.add(commitId); return "applied"; },
    inspectCommit: id => proofs.has(id) ? "durably_applied" : "not_started" };
  const options = { localAppData: root, accountScope, openDatabase, createFile: () => file };
  let registry = new TeamPublicWorkspaceRegistry(options), databasePath = "", lastReceipt: TeamContextReceipt;
  const projectId = "2".repeat(32), runId = "1".repeat(32), mirrors = new Map<string, { receipt: TeamContextReceipt; raw: string }>();
  if (seeded) {
    const workspace = registry.open(physical, "native-turn", () => {}, false, "thread"), store = workspace.store, r = store.registration;
    databasePath = teamContextPaths(root, accountScope, r.workspaceId).databasePath;
    const identity = { accountScope, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch, clientInstanceId: workspace.clientInstanceId,
      threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "client-turn", teamId: "1" };
    const binding = { threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "client-turn", model: "team:1", input: [], physical, ownerScope: scope } as unknown as PublicTeamBinding;
    const accept = (key: string, historyRaw: string) => {
      const context = preparePublicTeamContext({ binding, store, clientInstanceId: workspace.clientInstanceId, toolsCapabilities: {}, handoffRaw: handoffRaw!, historyRaw, idempotencyKey: key });
      const parsed = validateTeamContext(Buffer.from(context.body!).toString(), context.action === "project_adopt" ? "adopt" : "submit");
      const revision = key === "initial" ? 1 : 2, id = String(revision).repeat(32);
      lastReceipt = { project_id: projectId, context_receipt_id: id, snapshot_id: id, context_revision: revision,
        digest: parsed.digest, workspace_epoch: r.workspaceEpoch, history_bytes: Buffer.byteLength(historyRaw) };
      store.acceptContextReceipt(key, lastReceipt); return lastReceipt;
    };
    store.preparePublicRunSource(identity, () => ({ nativeBaselineRaw: raw, initialHistoryRaw: raw, inputRaw: "[]" }));
    accept("initial", raw); store.bindPublicRunSource(identity, runId, "initial");
    const outcome = { state: "accepted", run_id: runId }, result = { ...JSON.parse(handoffRaw!), revision: 1, last_commit_id: "result", project_outcome: outcome };
    result.payload_digest = teamHandoffDigest(JSON.stringify(result));
    file.compareAndReplace({ commitId: "result", expectedRaw: handoffRaw!, candidateRaw: JSON.stringify(result) });
    const roleHistoryRaw = '[{"type":"function_call","id":"fc_original","call_id":"call.original","name":"exec","arguments":"{}"},{"type":"function_call_output","id":"out_original","call_id":"call.original","output":"original tool result"}]';
    store.savePublicRunHistory(runId, "thread", roleHistoryRaw); accept("completed", roleHistoryRaw);
    store.commitPublicRunSource(identity, { completedRunRaw: JSON.stringify({ id: runId, project_id: projectId, session_id: "thread", state: "completed", version: 1,
      tasks: [], handoffs: [], input_snapshot_id: lastReceipt!.snapshot_id }), roleHistoryRaw,
      nativeProjectionRaw: JSON.stringify([{ id: "msg_team_client-turn", type: "message", role: "assistant", status: "completed", content: [{ type: "output_text", text: JSON.stringify(outcome), annotations: [] }] }]), resultHandoffRaw: handoffRaw! });
    workspace.close(true);
  }
  let bridge: any, historyReceipt: any, includeSide = true, bridgeCount = 0;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    assert.ok(depth > 0, "all return network calls stay under native fence"); calls.push(request.action);
    const bodyText = request.body ? Buffer.from(request.body).toString() : "", body = bodyText ? JSON.parse(bodyText) : {};
    if (request.action === "project_context") {
      postBodies.push(bodyText); if (failContext) throw new Error("first-context-failure");
      const parsed = validateTeamContext(bodyText), id = String(lastReceipt!.context_revision + 1).repeat(32);
      lastReceipt = { ...lastReceipt!, context_receipt_id: id, snapshot_id: id, context_revision: lastReceipt!.context_revision + 1,
        digest: parsed.digest, history_bytes: Buffer.byteLength(parsed.originalHistoryJson) };
      mirrors.set(id, { receipt: lastReceipt, raw: parsed.originalHistoryJson }); return response(lastReceipt);
    }
    if (request.action === "context_receipt_read") {
      const mirror = mirrors.get(request.contextReceiptId!)!; assert.ok(mirror);
      return { status: 200, body: Buffer.from('{"success":true,"data":' + JSON.stringify({ ...mirror.receipt, history_digest: teamBytesDigest(mirror.raw) }).slice(0, -1) + ',"history":' + mirror.raw + '}}') };
    }
    if (request.action === "session_bridge_prepare") {
      const same = bridge?.intent_key === body.intent_key;
      const next = { ...body, intent_id: same ? bridge.intent_id : "12345678-1234-4123-8123-" + (++bridgeCount).toString(16).padStart(12, "0"), state: "prepared" };
      if (same) assert.deepEqual(next, bridge); else bridge = next;
      return response(bridge);
    }
    if (request.action === "session_bridge_read") return response(bridge);
    if (request.action === "session_bridge_history_import") {
      const historyRaw = body.history_raw; assert.equal(typeof historyRaw, "string");
      historyReceipt = { ...body, history_raw: undefined, intent_id: bridge.intent_id, history_digest: body.source_history_digest, history_bytes: Buffer.byteLength(historyRaw), state: "cached" };
      return response(historyReceipt);
    }
    if (request.action === "session_bridge_history_read") return response(historyReceipt);
    if (request.action === "session_bridge_ack") {
      assert.equal(body.applied, true); bridge = { ...bridge, state: "committed", observed_digest: body.observed_digest };
      if (failAck) throw new Error("first-ack-response-lost"); return response(bridge);
    }
    throw new Error("unexpected action: " + request.action);
  } };
  function response(data: unknown) { return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) }; }
  const assertScope = () => { if (!owner) throw new Error("owner-revoked"); };
  const runtimeOptions: ConstructorParameters<typeof TeamPublicRuntime>[0] = {
    bindings: {} as any, localAppData: root, openDatabase, workerExecutable: () => "unused", ownedExecutable: () => "unused", nodeExecutable: () => "unused",
    transport: () => transport, readCapabilities: async () => { throw new Error("direct must not read team scheduling capabilities"); }, assertScope,
    createWorkspaceRegistry: () => registry, forward: async () => { throw new Error("direct must not use role forwarding"); },
    readSideHistory: () => {
      const id = "b".repeat(64), inputRaw = canonicalJSON([{ type: "text", text: "independent side question" }]), reply = "independent side reply";
      return committedTeamSideHistory(accountScope, "thread", includeSide ? 1 : 0, includeSide ? [{ clientTurnId: id, sequence: 1, nativeTurnId: "native-turn",
        userMessageId: "msg_team_side_user_" + id, assistantMessageId: "msg_team_" + id, inputRaw, inputDigest: teamBytesDigest(inputRaw), reply, replyDigest: teamBytesDigest(reply) }] : []);
    },
  };
  let runtime = new TeamPublicRuntime(runtimeOptions);
  const input = (threadId = "thread", targetModel = "gpt-6-sol") => ({ ownerScope: scope, physical, threadId, targetModel, signal: new AbortController().signal,
    createNativePort(workspace: PublicTeamWorkspace): TeamNativeHistoryApplyPort {
      const check = () => { assertScope(); workspace.assertWriteOwnership(); };
      return { assertOwner: check, withExclusiveThread: async (_id, action) => { check(); depth++; try { return await action(); } finally { depth--; } },
        readTarget: async id => { check(); assert.ok(depth > 0);
          if (crashRead) {
            crashRead = false; await Promise.resolve();
            assert.equal(workspace.store.directReturns().pending(id), undefined);
            assert.equal(workspace.store.directReturns().lease(id)?.phase, "admitted");
            registry.close(); registry = new TeamPublicWorkspaceRegistry(options); runtime = new TeamPublicRuntime(runtimeOptions);
            throw new Error("host-exit-while-first-read-pending");
          }
          const r = workspace.store.registration; return { accountScope, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
          sessionId: id, threadId: id, fingerprintId: WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId, status: "idle", historyRaw: raw }; },
        injectItems: async (_id, items) => { check(); assert.ok(depth > 0); injected++;
          if (applyMode === "unknown") throw new Error("first-native-rpc-failure");
          raw = JSON.stringify([...JSON.parse(raw), ...items]);
          if (applyMode === "lost-response") throw new Error("native-response-lost-after-apply");
        } };
    } });
  const dispatch = async () => { dispatched++; if (seeded) assert.ok(depth > 0, "original turn/start stays under fence"); return "original-direct-result"; };
  t.after(() => { registry.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { root, physical, openDatabase, input, calls, postBodies, dispatch, get runtime() { return runtime; }, get raw() { return raw; },
    get creates() { return creates; }, get injected() { return injected; }, get dispatched() { return dispatched; }, get databasePath() { return databasePath; },
    setFailContext(value: boolean) { failContext = value; }, setFailAck(value: boolean) { failAck = value; }, setApplyMode(value: string) { applyMode = value; },
    setRaw(value: string) { raw = value; }, setOwner(value: boolean) { owner = value; },
    crashDuringFirstRead() { crashRead = true; },
    reopen() { registry.close(); registry = new TeamPublicWorkspaceRegistry(options); runtime = new TeamPublicRuntime(runtimeOptions); },
    crashRegistry() { registry.close(); registry = new TeamPublicWorkspaceRegistry(options); runtime = new TeamPublicRuntime(runtimeOptions); },
    observeDelayedNativeCompletion() { const db = new DatabaseSync(databasePath); try {
      const row = db.prepare("SELECT boundary_json FROM team_direct_return_checkpoints WHERE state='prepared'").get()!;
      raw = JSON.parse(String(row.boundary_json)).historyRaw;
    } finally { db.close(); } },
    changeHandoff() { const next = { ...JSON.parse(handoffRaw!), revision: 2, irrelevantLaterEdit: true }; next.payload_digest = teamHandoffDigest(JSON.stringify(next)); handoffRaw = JSON.stringify(next); },
    alter(sql: string) { const db = new DatabaseSync(databasePath); try { db.exec(sql); } finally { db.close(); } } };
}

test("cold direct hint does not create files; unrelated direct has no team network or HANDOFF", async t => {
  const f = fixture(t, false), absent = join(f.root, "never-created");
  assert.equal(readTeamDirectReturnHint(absent, "thread", f.openDatabase), false); assert.equal(existsSync(absent), false);
  assert.equal(await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), "original-direct-result");
  assert.equal(f.creates, 0); assert.equal(f.calls.length, 0); assert.equal(f.injected, 0);
});

test("return admission provenance precedes the first native read and recovers a crash before any snapshot or mutation", async t => {
  const f = fixture(t); f.crashDuringFirstRead();
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), (error: any) => {
    assert.equal(errorText(error), "host-exit-while-first-read-pending"); return true;
  });
  assert.equal(f.calls.length, 0); assert.equal(f.injected, 0); assert.equal(f.dispatched, 0);
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 1);
});

test("real runtime returns complete role and side history before the original direct send and deduplicates next turn", async t => {
  const f = fixture(t); assert.equal(readTeamDirectReturnHint(f.root, "thread", f.openDatabase), true);
  assert.equal(readTeamDirectReturnHint(f.root, "unrelated", f.openDatabase), false);
  const original = JSON.parse(f.raw), creates = f.creates;
  assert.equal(await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), "original-direct-result");
  const history = JSON.parse(f.raw); assert.deepEqual(history[0], original[0]); assert.equal(history.length, 3);
  assert.match(history[1].content[0].text, /independent side reply/); assert.match(history[2].content[0].text, /call.original/);
  assert.match(history[2].content[0].text, /original tool result/); assert.equal(f.injected, 1); assert.equal(f.creates, creates);
  assert.ok(f.calls.indexOf("context_receipt_read") < f.calls.indexOf("session_bridge_prepare"));
  assert.equal(f.calls.at(-1), "session_bridge_ack"); assert.equal(f.dispatched, 1);
  f.reopen(); f.calls.length = 0;
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch); assert.equal(f.calls.length, 0); assert.equal(f.injected, 1);
});

test("pending context retries original frozen bytes after registry/SQLite reopen and preserves selected model", async t => {
  const f = fixture(t); f.setFailContext(true);
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /first-context-failure/);
  assert.equal(f.injected, 0); assert.equal(f.dispatched, 0); const originalBody = f.postBodies[0];
  f.reopen(); f.setFailContext(false); f.changeHandoff();
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input("thread", "other-model"), f.dispatch), /target_pending/);
  f.reopen(); await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  assert.equal(f.postBodies[1], originalBody); assert.equal(f.injected, 1); assert.equal(f.dispatched, 1);
});

test("unknown native outcome stays pending and never injects again after restart", async t => {
  const f = fixture(t); f.setApplyMode("unknown");
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /first-native-rpc-failure/);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 0); f.reopen(); f.calls.length = 0; f.setApplyMode("apply");
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /team_history_native_unknown/);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 0);
  assert.ok(f.calls.every(action => action.endsWith("read"))); assert.ok(!f.calls.includes("session_bridge_ack"));
});

test("a delayed complete native write resolves an unknown claim by readback without injection", async t => {
  const f = fixture(t); f.setApplyMode("unknown");
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /first-native-rpc-failure/);
  f.observeDelayedNativeCompletion(); f.reopen(); f.calls.length = 0;
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 1); assert.equal(f.calls.at(-1), "session_bridge_ack");
});

test("successful native write with lost RPC response commits only after full readback", async t => {
  const f = fixture(t); f.setApplyMode("lost-response");
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch); assert.equal(f.injected, 1); assert.equal(f.dispatched, 1);
  assert.equal(f.calls.at(-1), "session_bridge_ack");
});

test("lost ACK response reopens exact return transaction and GET-confirms without another native write", async t => {
  const f = fixture(t); f.setFailAck(true);
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /first-ack-response-lost/);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 0); f.reopen(); f.calls.length = 0; f.setFailAck(false);
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 1); assert.ok(f.calls.every(action => action.endsWith("read")));
});

test("crash after committed return but before workspace release reclaims only its exact old execution", async t => {
  const f = fixture(t);
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), async () => {
    f.crashRegistry(); throw new Error("simulated-host-exit-before-direct-send");
  }), (error: any) => { assert.equal(errorText(error), "simulated-host-exit-before-direct-send"); return true; });
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 0); f.calls.length = 0;
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 1); assert.equal(f.calls.length, 0);
});

test("a second deduplicated direct send retains recoverable no-op lease provenance across a crash", async t => {
  const f = fixture(t); await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), async () => {
    f.crashRegistry(); throw new Error("second-direct-exit");
  }), (error: any) => { assert.equal(errorText(error), "second-direct-exit"); return true; });
  f.calls.length = 0;
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  assert.equal(f.injected, 1); assert.equal(f.dispatched, 2); assert.equal(f.calls.length, 0);
});

test("reclaimed committed execution gives a changed native snapshot a new recoverable transaction identity", async t => {
  const f = fixture(t);
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), async () => {
    f.crashRegistry(); throw new Error("first-exit");
  }));
  f.setRaw("[]"); f.setFailContext(true);
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /first-context-failure/);
  f.reopen(); f.setFailContext(false);
  await f.runtime.withPreparedDirectReturn(f.input(), f.dispatch);
  assert.equal(f.injected, 2); assert.equal(f.dispatched, 1);
  assert.equal(f.postBodies.length, 3); assert.equal(f.postBodies[1], f.postBodies[2]);
  assert.notEqual(JSON.parse(f.postBodies[0]).client_turn_id, JSON.parse(f.postBodies[1]).client_turn_id);
});

test("full return above the byte budget rejects before context submission or native mutation", async t => {
  const f = fixture(t); f.setRaw(JSON.stringify([{ type: "message", role: "user", content: "x".repeat(2 * 1024 * 1024) }]));
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /history_too_large/);
  assert.equal(f.calls.length, 0); assert.equal(f.injected, 0); assert.equal(f.dispatched, 0);
});

test("a different unfinished operation cannot be reclaimed as the return transaction", async t => {
  const f = fixture(t); f.setFailContext(true); await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch));
  f.alter("INSERT INTO team_operations(operation_id,input_digest,execution_id,input_json,state,result_json) VALUES('unrelated-operation','digest','other-execution','{}','prepared',NULL)");
  f.reopen(); f.setFailContext(false); f.calls.length = 0;
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /workspace requires/);
  assert.equal(f.calls.length, 0); assert.equal(f.injected, 0); assert.equal(f.dispatched, 0);
});

test("owner revocation and corrupted frozen history cannot start a model request", async t => {
  const f = fixture(t); f.setOwner(false); await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /owner-revoked/);
  f.setOwner(true); f.setFailContext(true); await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch));
  f.alter("UPDATE team_direct_return_checkpoints SET seed_json='{}'"); f.reopen(); f.calls.length = 0;
  await assert.rejects(f.runtime.withPreparedDirectReturn(f.input(), f.dispatch), /checkpoint_corrupt/);
  assert.equal(f.calls.length, 0); assert.equal(f.injected, 0); assert.equal(f.dispatched, 0);
});

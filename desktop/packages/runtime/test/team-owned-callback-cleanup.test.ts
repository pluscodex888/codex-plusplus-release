import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { request } from "node:http";
import { mkdtempSync, mkdirSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import { TeamOwnedProvider } from "../src/team/team-owned-provider";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TeamProviderHistory } from "../src/team/team-provider-history";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { TeamPhysicalControllerLease } from "../src/team/team-physical-controller-lease";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { stopTeamRoleResources, TEAM_ROLE_CLEANUP_MS } from "../src/team/team-role-cleanup";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}
const flush = async () => { for (let n = 0; n < 40; n++) await Promise.resolve(); };

function fixture(t: TestContext) {
  const root = mkdtempSync(join(resolve(process.env.TEMP!), "callback-cleanup-"));
  assert.match(root, /^D:\\team-scratch\\/i);
  const project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64);
  const dbPaths = new Map<unknown, string>();
  const openDatabase = (path: string): TeamSqliteDatabase => {
    const db = new DatabaseSync(path); dbPaths.set(db, path); return db as unknown as TeamSqliteDatabase;
  };
  let fileRaw: string | null = null, current = true;
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope, openDatabase,
    createFile: () => ({ externalWriterCASVerified: false, read: () => fileRaw,
      compareAndReplace: () => "unknown",
      inspectCommit: id => fileRaw !== null && JSON.parse(fileRaw).last_commit_id === id ? "durably_applied" : "unknown",
      createIfAbsent: (_id, raw) => { fileRaw = raw; return "applied"; } }) });
  const assertScope = () => { if (!current) throw Error("fixture_owner_revoked"); };
  const workspace = registry.open(physical, "execution", assertScope), store = workspace.store;
  const holder = workspace.retainCleanup!();
  const databasePath = dbPaths.get((store as any).db)!;
  assert.ok(databasePath);
  const grant = { run_id: "b".repeat(32), task_id: "c".repeat(32), grant_id: "d".repeat(32),
    grant_token: "synthetic-not-a-production-credential", client_instance_id: workspace.clientInstanceId,
    model: "fixture-model", reasoning_effort: "low", bundle_digest: "e".repeat(64) };
  const stepId = "f".repeat(32), operationId = "1".repeat(32), requestKey = "original-step-key";
  const forwardEntered = deferred<void>(), upstream = deferred<Response>(), admissionEntered = deferred<void>();
  const admission = deferred<{ status: number; body: Buffer }>();
  const calls = { forward: 0, admitted: 0, execute: 0, result: 0, completed: 0, childStop: 0, terminated: 0 };
  const history = new TeamProviderHistory({ runId: grant.run_id, taskId: grant.task_id, grantId: grant.grant_id }, "[]", store);
  const authority: TeamToolAuthority = { ownerScope: accountScope, authGeneration: "1", executionId: grant.run_id,
    workspaceEpoch: store.registration.workspaceEpoch, grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1",
    expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["read_file"], allowedEffects: ["read"],
    canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  let operationKey = "";
  const dispatcher = new TeamOwnedToolDispatcher({ grant, gate: new TeamPreToolGate(() => authority, store, workspace.assertWriteOwnership),
    journal: store, assertOwnerScope: assertScope, toolAliases: { team_read: "read_file" },
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async envelope => {
      if (envelope.action !== "operation_admit") { calls.result++; throw Error("unexpected_result_delivery_after_revoke"); }
      calls.admitted++;
      assert.equal(envelope.runId, grant.run_id);
      const body = JSON.parse(Buffer.from(envelope.body!).toString("utf8"));
      assert.equal(body.grant_id, grant.grant_id); assert.equal(body.client_instance_id, grant.client_instance_id);
      operationKey = body.operation_key; admissionEntered.resolve(); return admission.promise;
    } }, operation: (call, key) => ({ ...authority, operationId: key, tool: call.tool, args: call.args, effect: "read", canonicalPaths: [] }),
    execute: async () => { calls.execute++; return { success: true, contentItems: [] }; } });
  const runtime = new OwnedTeamAppServer({ executable: join(root, "never-started.exe"), accountHome: join(root, "home"), cwd: project,
    assertOwnerScope: assertScope, historyJournal: store, toolDispatcher: dispatcher,
    provider: { grant, tools: [{ type: "function", name: "team_read", description: "fixture read", inputSchema: { type: "object" } }],
      assertAuthority: assertScope, nextStepIdempotencyKey: () => requestKey, history,
      forward: async body => {
        calls.forward++;
        const metadata = JSON.parse(JSON.parse(body).metadata.aiopentool_team);
        assert.equal(metadata.run_id, grant.run_id); assert.equal(metadata.grant_id, grant.grant_id);
        forwardEntered.resolve(); return upstream.promise;
      }, onCompletedResponse: () => { calls.completed++; } } });
  // Only the child/lifecycle are synthetic. The real HTTP provider, receiver,
  // queue, dispatcher, operation gate, SQLite journals and OS lease are used.
  const native = runtime as any, sent: unknown[] = [];
  native.child = { killed: false, stdin: { write: (raw: string) => { sent.push(JSON.parse(raw)); } } };
  native.threads.set("original-thread", { turnId: "original-turn" });
  const exit = { runtimeInstanceId: runtime.runtimeInstanceId, exitCode: 0, signal: null, observedAtMs: Date.now() };
  native.lifecycle = { stop: async () => { calls.childStop++; return exit; }, join: async () => exit, terminate: () => { calls.terminated++; }, observedExit: () => exit };
  const provider: TeamOwnedProvider = native.provider;
  const response = () => new Response('data: {"type":"response.completed","response":{"status":"completed","output":[]}}\n\n',
    { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": stepId } });
  const completeAdmission = () => admission.resolve({ status: 200, body: Buffer.from(JSON.stringify({ success: true,
    data: { operation_key: operationKey, operation_id: operationId, state: "admitted" } })) });
  t.after(async () => { upstream.resolve(response()); completeAdmission(); runtime.close(); await runtime.stop(); holder.release(); registry.close(); });
  const controllerLease = () => TeamPhysicalControllerLease.acquire({ localAppData: root, physicalId: physical.physicalId,
    accountScope: "9".repeat(64), openDatabase });
  return { runtime, native, provider, history, store, workspace, holder, registry, calls, sent, grant, stepId, requestKey,
    operationId, operationKey: () => operationKey, databasePath, controllerLease, forwardEntered, admissionEntered,
    releaseForward: () => upstream.resolve(response()), completeAdmission,
    revoke: () => { current = false; authority.frozen = true; store.freezeAuth("1", "fixture-logout"); },
    call: (callId: string) => native.receive(JSON.stringify({ id: "rpc-" + callId, method: "item/tool/call",
      params: { threadId: "original-thread", turnId: "original-turn", callId, tool: "team_read", arguments: { path: "original.txt" } } })) as Promise<void> };
}

function beginCleanup(f: ReturnType<typeof fixture>) {
  let joined = 0, recorded = false;
  const releaseJoined = () => { if (joined && recorded) f.holder.release(); };
  const promise = stopTeamRoleResources({ runtimeInstanceId: f.runtime.runtimeInstanceId, stopRuntime: () => f.runtime.stop(), joinRuntime: () => f.runtime.joinStopped(),
    stopBrokers: async () => {}, closeRuntime: () => f.runtime.close(), onJoined: () => { joined++; releaseJoined(); } })
    .then(fact => { recorded = true; releaseJoined(); return fact; });
  return { promise, joined: () => joined };
}

test("real provider late HTTP callback retains original step and physical lease after logout and cleanup deadline", { timeout: 10000 }, async t => {
  const f = fixture(t), base = await f.provider.listen();
  const httpDone = new Promise<void>(done => {
    const req = request(base + "/responses", { method: "POST", headers: { Authorization: `Bearer ${f.provider.token}` } }, res => {
      res.resume(); res.once("end", done); res.once("error", done);
    });
    req.once("error", done);
    req.end(JSON.stringify({ model: f.grant.model, reasoning: { effort: f.grant.reasoning_effort }, input: [], stream: true }));
  });
  await f.forwardEntered.promise;
  t.mock.timers.enable({ apis: ["setTimeout"] }); let clock = 0; t.mock.method(performance, "now", () => clock);
  f.revoke(); const cleanup = beginCleanup(f); await flush();
  f.workspace.close(false); f.registry.close();
  assert.equal(f.calls.childStop, 1); assert.equal(cleanup.joined(), 0);
  f.holder.assertCurrent(); assert.throws(f.workspace.assertWriteOwnership, /closed/);
  assert.throws(f.controllerLease, /lease_unavailable/);
  assert.equal(JSON.parse(f.store.readProviderHistory(f.history.id)!).pending, f.requestKey);
  assert.throws(() => f.provider.prepare("{}"), /closed|queue_not_ready|owner_revoked/);
  clock = TEAM_ROLE_CLEANUP_MS + 1; t.mock.timers.tick(TEAM_ROLE_CLEANUP_MS);
  const fact = await cleanup.promise, frozen = canonicalJSON(fact);
  assert.equal(fact.state, "unknown"); assert.deepEqual(fact.pending, ["runtime"]); assert.equal(cleanup.joined(), 0);
  assert.throws(f.controllerLease, /lease_unavailable/);
  f.releaseForward(); await f.runtime.stop(); await flush(); await httpDone;
  assert.equal(cleanup.joined(), 1); assert.equal(canonicalJSON(fact), frozen);
  assert.equal(f.calls.forward, 1); assert.equal(f.calls.completed, 0); assert.equal(f.calls.execute, 0);
  assert.throws(() => f.store.readProviderHistory(f.history.id), /closed|not open|open database/i);
  const read = new DatabaseSync(f.databasePath, { readOnly: true });
  try {
    const row = read.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(f.history.id)!;
    const original = JSON.parse(String(row.state_json));
    assert.equal(original.pending, f.requestKey); assert.equal(original.pendingStepId, f.stepId);
    assert.equal(original.binding, f.history.id); assert.equal(original.terminal, false);
  } finally { read.close(); }
  // Acquiring a physical lease after join proves handle release only. The
  // logical workspace remains reconciliation-required; this grants no work.
  const physical = f.controllerLease(); physical.release();
});

test("real queued dispatcher preserves late admission and unsent result while child exit alone cannot release cleanup", { timeout: 10000 }, async t => {
  const f = fixture(t), call = f.call("original-call"); await f.admissionEntered.promise;
  const expectedKey = teamBytesDigest(canonicalJSON([f.grant.run_id, f.grant.task_id, "original-thread", "original-turn", "original-call"]));
  assert.equal(f.operationKey(), expectedKey);
  f.revoke(); const cleanup = beginCleanup(f); await flush();
  let returned = false; void cleanup.promise.then(() => { returned = true; });
  f.workspace.close(false); f.registry.close();
  assert.equal(f.calls.childStop, 1); assert.equal(returned, false); assert.equal(cleanup.joined(), 0);
  f.holder.assertCurrent(); assert.throws(f.workspace.assertWriteOwnership, /closed/); assert.throws(f.controllerLease, /lease_unavailable/);
  const pending = f.store.pendingOutbox();
  assert.deepEqual(pending.filter(row => row.kind === "tool_result"), []);
  assert.ok(pending.some(row => row.eventId === "revoke:1" && row.kind === "auth_revoked"));
  await f.call("another-call"); assert.equal(f.calls.admitted, 1, "stopping cannot admit another native call");
  f.completeAdmission(); await call; const fact = await cleanup.promise; await flush();
  assert.equal(fact.state, "complete", "only resource cleanup completed, never the revoked tool execution");
  assert.equal(cleanup.joined(), 1); assert.equal(f.calls.execute, 0); assert.equal(f.calls.result, 0); assert.equal(f.calls.completed, 0);
  assert.throws(() => f.store.pendingOutbox(), /closed|not open|open database/i);
  const read = new DatabaseSync(f.databasePath, { readOnly: true });
  try {
    const row = read.prepare(`SELECT o.input_json,o.state,a.remote_id,q.payload,q.status FROM team_operations o
      JOIN team_operation_admissions a ON a.operation_key=o.operation_id
      JOIN team_outbox q ON q.event_id=o.operation_id WHERE o.operation_id=?`).get(expectedKey)!;
    assert.ok(row); assert.equal(row.remote_id, f.operationId); assert.equal(row.state, "unknown"); assert.equal(row.status, "pending");
    const original = JSON.parse(String(row.input_json)), result = JSON.parse(String(row.payload));
    assert.equal(original.executionId, f.grant.run_id); assert.equal(original.grantId, f.grant.grant_id);
    assert.equal(result.operation_id, f.operationId); assert.equal(result.client_instance_id, f.grant.client_instance_id);
    assert.equal(result.state, "failed"); assert.equal(result.result.dispatch, "not_started");
  } finally { read.close(); }
  const physical = f.controllerLease(); physical.release();
});

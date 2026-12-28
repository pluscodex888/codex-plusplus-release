import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamPublicRunSourceIdentity, type TeamContextReceipt } from "../src/team/team-context-store";
import { teamBytesDigest, teamHandoffDigest, validateTeamContext, validateTeamHandoff } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { PublicTeamWorkspace } from "../src/team/team-public-workspace";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const nativeRaw = '[ {"type":"message","role":"user","content":"prior native","opaque":1.0} ]';
const initialRaw = '[ {"type":"message","role":"user","content":"prior native","opaque":1.0}, {"type":"message","role":"user","content":"separate side context"} ]';
const roleRaw = '[ {"type":"message","role":"user","content":"role-specific constraints"}, {"type":"function_call","call_id":"same","name":"read","arguments":"{}"}, {"type":"function_call_output","call_id":"same","output":"actual output","opaque":1.0} ]';
const runId = "1".repeat(32), projectId = "2".repeat(32), commitId = "4".repeat(32);
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "public-source-")), project = join(root, "project"); mkdirSync(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical: resolvePhysicalWorkspace(project) };
  const identity: TeamPublicRunSourceIdentity = { accountScope: registration.accountScope, workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client", threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "client-turn", teamId: "1" };
  let fileRaw = handoff(0), closed = false; const proofs = new Set<string>();
  const file = { externalWriterCASVerified: true, read: () => fileRaw, inspectCommit: (id: string) => proofs.has(id) ? "durably_applied" as const : "not_started" as const,
    createIfAbsent() { return "conflict" as const; }, compareAndReplace(input: { commitId: string; expectedRaw: string; candidateRaw: string }) {
      if (input.expectedRaw !== fileRaw) return "conflict" as const; fileRaw = input.candidateRaw; proofs.add(input.commitId); return "applied" as const;
    } };
  const open = () => TeamContextStore.open(root, registration, path => new DatabaseSync(path) as unknown as TeamSqliteDatabase, file);
  let store = open();
  const rolloutPath = join(root, "rollout.jsonl");
  writeFileSync(rolloutPath, JSON.stringify({ type: "session_meta", payload: { id: "thread" } }) + '\n{"type":"response_item","payload":' + nativeRaw.slice(2, -2) + '}\n'
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const binding = { threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "client-turn", model: "team:1", ownerScope: { accountScope: registration.accountScope }, physical: registration.physical,
    input: [{ type: "text", text: "new request" }], rolloutPath, requestId: "request" } as unknown as PublicTeamBinding;
  const workspace: PublicTeamWorkspace = { get store() { return store; }, file, clientInstanceId: "client", assertWriteOwnership() {}, close() { store.close(); closed = true; } };
  t.after(() => { if (!closed) store.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  function handoff(revision: number, outcome = false) {
    const value = { schema_version: 1, project_key: "project", state_epoch: "state", revision, tasks: [], ...(outcome ? { last_commit_id: commitId, project_outcome: { state: "accepted", run_id: runId } } : {}) };
    return JSON.stringify({ ...value, payload_digest: teamHandoffDigest(JSON.stringify(value)) });
  }
  function context(historyRaw: string, key: string) {
    const request = preparePublicTeamContext({ binding, store, clientInstanceId: "client", toolsCapabilities: {}, handoffRaw: fileRaw, historyRaw, idempotencyKey: key });
    const raw = Buffer.from(request.body!).toString(), parsed = validateTeamContext(raw, request.action === "project_adopt" ? "adopt" : "submit");
    const revision = (store.currentContextReceipt("client", "1", "thread", "native")?.revision ?? 0) + 1;
    const receipt: TeamContextReceipt = { project_id: projectId, context_receipt_id: "receipt-" + revision, snapshot_id: "receipt-" + revision, context_revision: revision,
      digest: parsed.digest, workspace_epoch: "epoch", history_bytes: Buffer.byteLength(parsed.originalHistoryJson) };
    store.acceptContextReceipt(key, receipt); return { raw, receipt, request };
  }
  function completed() {
    fileRaw = handoff(1, true); proofs.add(commitId);
    store.savePublicRunHistory(runId, "thread", roleRaw);
    const accepted = context(roleRaw, "final");
    const run = { id: runId, project_id: projectId, session_id: "thread", state: "completed", version: 1, tasks: [], handoffs: [], input_snapshot_id: accepted.receipt.context_receipt_id };
    const projection = [{ id: "msg_team_client-turn", type: "message", role: "assistant", status: "completed", content: [{ type: "output_text", text: JSON.stringify(JSON.parse(fileRaw).project_outcome), annotations: [] }] }];
    return { completedRunRaw: JSON.stringify(run), roleHistoryRaw: roleRaw, nativeProjectionRaw: JSON.stringify(projection), resultHandoffRaw: fileRaw, run, accepted };
  }
  function seed() {
    store.preparePublicRunSource(identity, () => ({ nativeBaselineRaw: nativeRaw, initialHistoryRaw: initialRaw, inputRaw: JSON.stringify(binding.input) }));
    const initial = context(initialRaw, "initial");
    store.preparePublicRunStart(identity, "initial", () => JSON.stringify({ model: binding.model,
      context_receipt_id: initial.receipt.context_receipt_id, client_turn_id: identity.clientTurnId, idempotency_key: identity.clientTurnId,
      input: binding.input, max_model_steps: 1, max_cost_quota: 1 }));
    store.bindPublicRunSource(identity, runId, "initial"); return initial;
  }
  return { root, identity, binding, workspace, file, proofs, get store() { return store; }, seed, context, completed,
    reopen() { if (!closed) store.close(); store = open(); closed = false; }, setFile(raw: string) { fileRaw = raw; },
    replaceCompleted(raw: string) { const db = new DatabaseSync(teamContextPaths(root, registration.accountScope, registration.workspaceId).databasePath);
      try { db.prepare("UPDATE team_public_run_sources SET completed_json=? WHERE client_turn_id=?").run(raw, identity.clientTurnId); } finally { db.close(); } } };
}

test("completed source survives SQLite reopen with native, side-enriched input, role history and projection kept independent", t => {
  const f = fixture(t), initial = f.seed();
  assert.deepEqual(f.store.completedPublicRunSources(f.identity), []);
  const input = f.completed(), source = f.store.commitPublicRunSource(f.identity, input);
  assert.equal(source.nativeBaselineRaw, nativeRaw); assert.equal(source.initialHistoryRaw, initialRaw); assert.equal(source.roleHistoryRaw, roleRaw);
  assert.equal(source.initialContext.rawBody, initial.raw); assert.equal(source.initialContext.receipt.context_receipt_id, "receipt-1");
  assert.equal(source.acceptedContext.receipt.context_receipt_id, "receipt-2"); assert.notEqual(source.nativeProjectionRaw, roleRaw);
  f.reopen(); assert.deepEqual(f.store.completedPublicRunSource(f.identity), source);
  assert.deepEqual(f.store.completedPublicRunSources(f.identity), [source]);
  const retry = f.store.preparePublicRunSource(f.identity, () => { throw new Error("must not reread native rollout"); });
  assert.equal(retry.nativeBaselineRaw, nativeRaw);
  assert.deepEqual(f.store.commitPublicRunSource(f.identity, input), source);
});

test("a retry's newer receipt never replaces the first accepted context or fabricates matching history", t => {
  const f = fixture(t), initial = f.seed(), input = f.completed();
  const source = f.store.commitPublicRunSource(f.identity, input);
  f.context(initialRaw, "new-retry");
  const retry = f.store.bindPublicRunSource(f.identity, runId, "new-retry");
  assert.equal(retry.initialContext!.rawBody, initial.raw);
  assert.equal(f.store.completedPublicRunSource(f.identity)!.acceptedContext.receipt.context_receipt_id, "receipt-2");
  assert.throws(() => f.store.commitPublicRunSource(f.identity, { ...input, completedRunRaw: JSON.stringify({ ...input.run, input_snapshot_id: "receipt-3" }) }), /source_changed/);
  assert.deepEqual(f.store.completedPublicRunSource(f.identity), source);
});

test("reopen revalidates committed evidence against its accepted receipt and ignores a later current HANDOFF", t => {
  const f = fixture(t); f.seed(); const input = f.completed(), source = f.store.commitPublicRunSource(f.identity, input);
  for (const patch of [
    { completedRunRaw: JSON.stringify({ ...input.run, state: "failed" }) },
    { completedRunRaw: JSON.stringify({ ...input.run, input_snapshot_id: "other" }) },
    { nativeProjectionRaw: JSON.stringify([{ ...JSON.parse(input.nativeProjectionRaw)[0], content: [{ type: "output_text", text: "forged", annotations: [] }] }]) },
    { resultHandoffRaw: JSON.stringify({ ...JSON.parse(input.resultHandoffRaw), project_outcome: { state: "accepted", run_id: "another" } }) },
    { acceptedContext: { ...source.acceptedContext, receipt: { ...source.acceptedContext.receipt, project_id: "other" } } },
  ]) {
    f.replaceCompleted(JSON.stringify({ ...source, ...patch })); f.reopen();
    assert.throws(() => f.store.completedPublicRunSource(f.identity));
  }
  f.replaceCompleted(JSON.stringify(source)); f.setFile("a later run owns the current HANDOFF now"); f.reopen();
  assert.deepEqual(f.store.completedPublicRunSource(f.identity), source);
  assert.deepEqual(f.store.commitPublicRunSource(f.identity, input), source, "exact retries do not require the old current HANDOFF");
});

test("a prepared source fences only its own thread and is never listed as completed", t => {
  const f = fixture(t);
  assert.equal(f.store.hasPublicRunSource("thread"), false);
  f.store.preparePublicRunSource(f.identity, () => ({ nativeBaselineRaw: nativeRaw, initialHistoryRaw: initialRaw, inputRaw: "[]" }));
  assert.equal(f.store.hasPublicRunSource("thread"), true); assert.equal(f.store.hasPublicRunSource("other"), false);
  assert.deepEqual(f.store.completedPublicRunSources(f.identity), []);
  f.reopen(); assert.equal(f.store.hasPublicRunSource("thread"), true);
});

test("failed, canceled, incomplete, wrong-project or unconfirmed-result snapshots never become committed sources", t => {
  const f = fixture(t); f.seed(); const input = f.completed();
  for (const patch of [{ state: "failed" }, { state: "canceled" }, { state: "running" }, { project_id: "other" }, { session_id: "other" }, { input_snapshot_id: "missing" }, { workstream_id: "side" }, { workspace_epoch: "other" }]) {
    assert.throws(() => f.store.commitPublicRunSource(f.identity, { ...input, completedRunRaw: JSON.stringify({ ...input.run, ...patch }) }));
    assert.equal(f.store.completedPublicRunSource(f.identity), undefined);
  }
  assert.throws(() => f.store.commitPublicRunSource(f.identity, { ...input, roleHistoryRaw: "[]" }), /context_mismatch/);
  assert.throws(() => f.store.commitPublicRunSource(f.identity, { ...input, nativeProjectionRaw: roleRaw }), /projection_invalid/);
  f.proofs.clear(); assert.throws(() => f.store.commitPublicRunSource(f.identity, input), /result_unconfirmed/);
  f.reopen(); assert.deepEqual(f.store.completedPublicRunSources(f.identity), []);
});

test("owner, workspace epoch, client, thread, native turn and team identities cannot cross-read or overwrite sources", t => {
  const f = fixture(t); f.seed(); f.store.commitPublicRunSource(f.identity, f.completed());
  for (const patch of [{ accountScope: "b".repeat(64) }, { workspaceId: "other" }, { workspaceEpoch: "other" }, { clientInstanceId: "other" }, { threadId: "other" }, { nativeTurnId: "other" }, { teamId: "2" }]) {
    assert.throws(() => f.store.completedPublicRunSource({ ...f.identity, ...patch }), /identity_conflict/);
  }
  assert.equal(f.store.completedPublicRunSource({ ...f.identity, clientTurnId: "absent" }), undefined);
  assert.deepEqual(f.store.completedPublicRunSources({ ...f.identity, threadId: "another" }), []);
  assert.deepEqual(f.store.completedPublicRunSources({ ...f.identity, clientInstanceId: "another" }), []);
});

test("real run-session projection persists a verified source before close and reopens without an in-memory session", async t => {
  const f = fixture(t), transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: terminal.run })) }) };
  let recovered = false;
  const session = new TeamPublicRunSession({ binding: f.binding, workspace: f.workspace, transport, initialHistoryRaw: initialRaw, toolsCapabilities: {}, budget: { maxModelSteps: 1, maxCostQuota: 1 }, assertScope() {}, roleExecutor: {
    execute: async () => { throw new Error("no role execution at completed projection"); },
    recoverCompleted: async () => { if (recovered) return undefined; recovered = true; return { historyRaw: roleRaw, modelStepId: "5".repeat(32), result: {}, review: false, submitted: true }; },
  } });
  const prepared = session.prepare();
  const parsed = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt");
  const receipt = { project_id: projectId, context_receipt_id: "receipt-1", snapshot_id: "receipt-1", context_revision: 1, digest: parsed.digest, workspace_epoch: "epoch", history_bytes: Buffer.byteLength(initialRaw) };
  prepared.acceptReceipt!(receipt); prepared.runAccepted!({ run_id: runId });
  const terminal = f.completed();
  // The real advance recovery branch records role history before projecting
  // completion; the test never assigns the coordinator's private history.
  await prepared.beforeEvents!(runId, new AbortController().signal);
  assert.equal(f.store.completedPublicRunSource(f.identity), undefined);
  await prepared.beforeEvents!(runId, new AbortController().signal);
  const projected = prepared.projectEvents!(runId, []); assert.match(projected.sse, /response.completed/);
  const source = f.store.completedPublicRunSource(f.identity)!; assert.ok(source);
  assert.equal(source.nativeBaselineRaw, "[" + nativeRaw.slice(2, -2) + "]");
  assert.equal(source.roleHistoryRaw, roleRaw); assert.equal(source.initialHistoryRaw, initialRaw);
  prepared.close!(); f.reopen(); assert.deepEqual(f.store.completedPublicRunSources(f.identity), [source]);
});

test("aborted public projection never commits despite a completed server snapshot", async t => {
  const f = fixture(t); f.seed(); const terminal = f.completed();
  const abort = new AbortController();
  const session = new TeamPublicRunSession({ binding: f.binding, workspace: f.workspace, initialHistoryRaw: initialRaw, toolsCapabilities: {}, budget: { maxModelSteps: 1, maxCostQuota: 1 }, assertScope() {},
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data: terminal.run })) }) }, roleExecutor: { execute: async () => { throw new Error("must not execute"); } } });
  const prepared = session.prepare();
  (session as unknown as { runId: string; historyRaw: string }).runId = runId;
  (session as unknown as { historyRaw: string }).historyRaw = roleRaw;
  await prepared.beforeEvents!(runId, abort.signal); abort.abort(new Error("client disconnected"));
  assert.throws(() => prepared.projectEvents!(runId, []), /client disconnected/);
  assert.equal(f.store.completedPublicRunSource(f.identity), undefined);
});

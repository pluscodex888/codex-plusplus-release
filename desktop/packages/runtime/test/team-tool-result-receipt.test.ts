import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import { mkdirSync, mkdtempSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { canonicalJSON, teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import { TeamContextStore, ReadOnlyTeamHandoffFile } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPreToolGate, type TeamToolAuthority, type TeamToolOperation } from "../src/team/team-pre-tool-gate";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { readTeamToolResultReceipt, teamToolReplyWithReceipt } from "../src/team/team-tool-result-receipt";
import { recoverTeamOperationFacts } from "../src/team/team-operation-fact-recovery";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const fixturePath = resolve("packages/runtime/test/fixtures/team-tool-result-receipt/ordinary-tool-response-fixture.json");
test("actual NewAPI handler bytes validate, without promoting a receipt to task acceptance", () => {
  const f = JSON.parse(readFileSync(fixturePath, "utf8")), r = f.response.operation_receipt;
  const { schema, result_digest, state, ...identity } = r;
  const payload = JSON.stringify({ run_id: r.run_id, operation_id: r.operation_id, client_instance_id: r.client_instance_id, state, result: f.result });
  assert.deepEqual(readTeamToolResultReceipt(JSON.stringify(f.response), identity, payload), r);
  for (const field of Object.keys(r)) assert.throws(() => readTeamToolResultReceipt(JSON.stringify({ ...f.response,
    operation_receipt: { ...r, [field]: "changed" } }), identity, payload), /receipt_invalid/);
  for (const receipt of [null, [], false, { ...r, extra: "untrusted" }]) assert.throws(() => readTeamToolResultReceipt(
    JSON.stringify({ success: true, operation_receipt: receipt }), identity, payload), /receipt_invalid/);
  assert.equal(readTeamToolResultReceipt('{"success":true}', identity, payload), undefined);
});

function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "tool-receipt-")), project = join(root, "project"); mkdirSync(project);
  const dbPath = join(root, "journal.sqlite"), physical = resolvePhysicalWorkspace(project);
  const registration = { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", physical };
  let db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
  let store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json")));
  const grant = { run_id: "1".repeat(32), task_id: "2".repeat(32), grant_id: "3".repeat(32), grant_token: "test-not-persisted",
    client_instance_id: "client", model: "fixture", reasoning_effort: "low", bundle_digest: "b".repeat(64) };
  const authority: TeamToolAuthority = { ownerScope: registration.accountScope, authGeneration: "scope-1", executionId: grant.run_id,
    workspaceEpoch: registration.workspaceEpoch, grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 30000,
    frozen: false, allowedTools: ["read_file"], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const call = { threadId: "thread", turnId: "turn", callId: "call", tool: "read_file", args: { path: "README.md" } };
  const key = teamBytesDigest(canonicalJSON([grant.run_id, grant.task_id, call.threadId, call.turnId, call.callId])), remoteId = "4".repeat(32);
  const native = { success: true, contentItems: [{ type: "inputText", text: "actual local result" }], operationFacts: { size: 12 },
    artifacts: [{ path: "README.md", digest: "c".repeat(64), state: "completed" as const }] };
  const state = { executes: 0, lose: false, omit: false, mutate: undefined as ((r: any) => void) | undefined, active: true, revoke: false, bodies: [] as string[] };
  const check = () => { if (!state.active) throw Error("owner_changed"); };
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const b = JSON.parse(Buffer.from(request.body!).toString());
    if (request.action === "operation_admit") return { status: 200, body: Buffer.from(JSON.stringify({ success: true,
      data: { operation_id: remoteId, operation_key: key, state: "admitted" } })) };
    assert.equal(request.action, "operation_result"); state.bodies.push(Buffer.from(request.body!).toString());
    const r = { schema: "team-tool-result-receipt/v1", operation_id: remoteId, operation_key: key, run_id: grant.run_id, task_id: grant.task_id,
      grant_id: grant.grant_id, client_instance_id: grant.client_instance_id, tool_name: "read_file", state: b.state, result_digest: teamJSONDigest(JSON.stringify(b.result)) };
    state.mutate?.(r); if (state.revoke) state.active = false;
    if (state.lose) { state.lose = false; throw Error("result_ack_lost"); }
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(!state.omit ? { operation_receipt: r } : {}) })) };
  } };
  const operation = (): TeamToolOperation => ({ operationId: key, ownerScope: registration.accountScope, authGeneration: authority.authGeneration,
    executionId: grant.run_id, workspaceEpoch: registration.workspaceEpoch, grantId: grant.grant_id, grantRevision: "1", assignmentRevision: "1",
    tool: "read_file", effect: "read", canonicalPaths: [join(project, "README.md")], args: call.args });
  const dispatcher = () => new TeamOwnedToolDispatcher({ grant, gate: new TeamPreToolGate(() => authority, store, check), journal: store,
    operation, assertOwnerScope: check, transport, execute: async () => { state.executes++; return native; } });
  t.after(() => store.close()); // retain bounded D fixture; no cleanup
  return { grant, native, state, key, transport, registration, operation, check, call, dispatcher,
    get store() { return store; }, get db() { return db; },
    reopen() { store.close(); db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
      store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json"))); },
  };
}

test("ordinary actual dispatcher persists receipt and ACK before returning a separate model note", async t => {
  const f = fixture(t), reply = await f.dispatcher().execute(f.call);
  const note = JSON.parse((reply.contentItems.at(-1) as any).text);
  assert.equal(note.receipt.operation_id, "4".repeat(32)); assert.equal(note.evidence.version, note.receipt.result_digest);
  assert.equal(note.artifacts[0].ref, "artifact:" + "4".repeat(32) + ":README.md");
  assert.equal(reply.operationFacts, undefined); assert.equal(f.native.contentItems.length, 1);
  assert.equal(JSON.stringify(f.state.bodies).includes("team-tool-evidence"), false);
  assert.equal(f.store.pendingOutbox().length, 0); f.reopen();
  const saved = f.db.prepare("SELECT operation_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(f.key)!;
  assert.deepEqual(JSON.parse(saved.operation_receipt_json as string), note.receipt);
  await assert.rejects(f.dispatcher().execute(f.call), /existing operation/); assert.equal(f.state.executes, 1);
});

for (const mode of ["legacy", "malformed", "late_owner", "lost_response"] as const) test("ordinary receipt boundary " + mode, async t => {
  const f = fixture(t); f.state.omit = mode === "legacy"; f.state.revoke = mode === "late_owner";
  f.state.lose = mode === "lost_response"; if (mode === "malformed") f.state.mutate = r => { r.task_id = "9".repeat(32); };
  if (mode === "legacy") { assert.deepEqual(await f.dispatcher().execute(f.call), teamToolReplyWithReceipt(f.native)); return; }
  await assert.rejects(f.dispatcher().execute(f.call), mode === "malformed" ? /receipt_invalid/ : mode === "late_owner" ? /owner_changed/ : /result_ack_lost/);
  assert.equal(f.store.pendingOutbox().length, 1); assert.equal(f.state.executes, 1);
  if (mode === "lost_response") { const old = f.store.pendingOutbox()[0]; f.reopen();
    await f.dispatcher().deliverResult(old.eventId, old.payload); assert.deepEqual(f.state.bodies, [f.state.bodies[0], f.state.bodies[0]]);
    assert.equal(f.store.pendingOutbox().length, 0); assert.equal(f.state.executes, 1); }
});

test("facts-only recovery validates receipt before its second ACK entry, preserving local facts", async t => {
  const f = fixture(t); f.state.lose = true; await assert.rejects(f.dispatcher().execute(f.call), /result_ack_lost/);
  const scope = { accountScope: f.registration.accountScope, authGeneration: 1, workspaceId: f.registration.workspaceId,
    workspaceEpoch: f.registration.workspaceEpoch, physicalWorkspaceId: f.registration.physical.physicalId, projectKey: f.registration.projectKey,
    clientInstanceId: f.grant.client_instance_id };
  const b = { ...scope, runId: f.grant.run_id, taskId: f.grant.task_id, grantId: f.grant.grant_id, runVersion: 1, workerEpoch: 1,
    threadGeneration: "generation", role: "assistant", allowedTools: ["read_file"] };
  const attempt = { scope, threadGeneration: b.threadGeneration, seed: { runId: b.runId, taskId: b.taskId, runVersion: 1, workerEpoch: 1, role: b.role },
    grant: { binding: b, reference: { bindingDigest: teamBytesDigest(canonicalJSON(b)) } } } as any;
  const run = { id: b.runId, client_instance_id: b.clientInstanceId, workspace_id: b.workspaceId, workspace_epoch: b.workspaceEpoch,
    version: 1, worker_epoch: 1, tasks: [{ id: b.taskId, role_key: b.role }] };
  const recover = () => recoverTeamOperationFacts({ attempt, run, store: f.store, authGeneration: 1, transport: f.transport,
    signal: new AbortController().signal, assertScope: f.check });
  f.state.mutate = r => { r.result_digest = "0".repeat(64); };
  await assert.rejects(recover(), /fact_recovery_incomplete/); assert.equal(f.store.pendingOutbox().length, 1);
  f.state.mutate = undefined; await recover(); assert.equal(f.store.pendingOutbox().length, 0); assert.equal(f.state.executes, 1);
});

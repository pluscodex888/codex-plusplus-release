import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import childProcess from "node:child_process";
import { DatabaseSync } from "node:sqlite";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { TeamOwnerScopeSession } from "../src/team/team-owner-scope";
import { TeamRoleAttemptStore, teamRoleOperationGrants } from "../src/team/team-role-attempt-store";
import { TeamProtectedGrantStore, type TeamProtectedGrantBinding } from "../src/team/team-protected-grant";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { recoverVisibleTeamResults } from "../src/team/team-saved-result-entry";
import { canonicalJSON, teamBytesDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamOperationResultBody } from "../src/team/team-operation-fact-recovery";
import { TeamNativeRuntimeCapture } from "../src/team/team-native-runtime-capture";
import { captureBinding } from "../src/team/team-runtime-capture-contract";
import type { TeamControlRequest, TeamControlTransport } from "../src/team/team-control-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

const runId = "1".repeat(32), taskId = "2".repeat(32), grantId = "3".repeat(32), operationId = "4".repeat(32);
const operationKey = "5".repeat(64), bindingDigest = "6".repeat(64), threadId = "native-thread", executionId = "original-turn";
const reply = (data: unknown = {}) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
const capability = (answer = "original-account") => ({ status: 200, body: JSON.stringify({ success: true, data: {
  protocol: "team-read/v1", read_enabled: true, execution_enabled: false,
  owner_scope: { authority: "https://synthetic.example/v1", answer_user_id: answer, relay_user_id: "1" },
} }) });

async function fixture(t: TestContext, tool = "write_file", localState: "completed" | "unknown" = "unknown", captureRecovery = true) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "operation-facts-")), project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), oldSession = new TeamOwnerScopeSession();
  oldSession.invalidate(); oldSession.invalidate();
  const oldOwner = await oldSession.refresh({ teamRead: async () => capability() }); assert.equal(oldOwner.generation, 2);
  let currentSession = oldSession, currentOwner = oldOwner, raw: string | null = null;
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: false, read: () => raw,
    createIfAbsent: (_id, value) => { if (raw !== null) return "conflict"; raw = value; return "applied"; },
    inspectCommit: () => "durably_applied", compareAndReplace: () => assert.fail("recovery must not publish HANDOFF") };
  const captureWorker = join(root, "must-not-launch-capture.exe"), captureProofDirectory = join(root, "image-tool-proofs");
  const options = { localAppData: root, accountScope: oldOwner.accountScope,
    ...(tool === "capture_runtime_page" && captureRecovery ? { captureRecovery: { worker: () => captureWorker, proofDirectory: captureProofDirectory } } : {}),
    openDatabase: (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase, createFile: () => file };
  let registry = new TeamPublicWorkspaceRegistry(options);
  const check = () => { if (!currentSession.isCurrent(currentOwner) || currentOwner.accountScope !== options.accountScope) throw Error("fixture current owner changed"); };
  const workspace = registry.open(physical, executionId, check, false, threadId), r = workspace.store.registration, client = workspace.clientInstanceId;
  const dbPath = teamContextPaths(root, options.accountScope, r.workspaceId).databasePath;
  const scope = { accountScope: r.accountScope, authGeneration: oldOwner.generation, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
    physicalWorkspaceId: physical.physicalId, projectKey: r.projectKey, clientInstanceId: client };
  const capture = tool === "capture_runtime_page" ? (() => {
    const examples = JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/runtime-candidate-collection-v1/examples.json"), "utf8"));
    const candidate = JSON.parse(examples.binding_raw), sourceResult = { schema_version: 1, outcome: "delivered", summary: "Original static candidate" };
    Object.assign(candidate.scope, { owner_key: r.accountScope, team_id: "1", project_id: "a".repeat(32), run_id: runId, task_id: taskId,
      plan_version: 1, worker_epoch: 1, session_id: threadId, client_instance_id: client, workspace_id: r.workspaceId, workspace_epoch: r.workspaceEpoch });
    Object.assign(candidate.source, { run_id: runId, plan_version: 1, worker_epoch: 1, result_digest: teamBytesDigest(canonicalJSON(sourceResult)) });
    const candidateBody = canonicalJSON(candidate), candidateDigest = teamBytesDigest(candidateBody);
    const body = canonicalJSON({ schema: "team-runtime-page-capture-binding/v1", authority: "delegated_plan", mode: "fixed_page",
      scope: candidate.scope, candidate_binding_sha256: candidateDigest, spec: candidate.spec, manifest: candidate.manifest });
    const digest = teamBytesDigest(body), binding = captureBinding(body, candidateBody), spec = JSON.parse(candidate.spec.body);
    const input = (prefix: string, raw: string) => { const sha = teamBytesDigest(raw);
      return { key: prefix + sha, source: candidate.spec_origin.input_ref, state: "loaded", version: sha, digest: sha, body: raw }; };
    return { body, digest, binding, candidateBody, spec, inputs: [input("runtime_candidate_binding_", candidateBody), input("runtime_page_capture_binding_", body),
      ...[[candidate.spec, candidate.spec_origin], [candidate.manifest, candidate.manifest_origin]].map(([d, o]) =>
        ({ key: o.input_key, source: o.input_ref, state: "loaded", body: d.body, digest: d.sha256, version: d.sha256 })),
      { key: candidate.source.input_key, source: candidate.source.input_ref, state: "loaded", body: "", digest: "", version: "" }],
      reviewTargets: [{ task_id: candidate.source.task_id, role_key: candidate.source.role_key, submission_id: candidate.source.submission_id,
        result_digest: candidate.source.result_digest, result: sourceResult, acceptance_ids: [], evidence: [] }] };
  })() : undefined;
  const role = capture ? "regression_testing" : "developer", visual = tool === "write_file" || !!capture;
  const content = { ready: true, run_id: runId, task_id: taskId, role_snapshot: { role_key: role, effective_model: "synthetic", reasoning_effort: "high" },
    ...(capture ? { project_id: capture.binding.scope.project_id, workspace_epoch: r.workspaceEpoch, input_snapshot_id: capture.binding.scope.input_snapshot_id,
      allowed_tools: [tool], inputs: capture.inputs, review_targets: capture.reviewTargets } : {}) };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) };
  const db = new DatabaseSync(dbPath);
  // Only fixture seeding has a synthetic in-memory credential. No token is
  // stored, and every production recovery credential restore is trapped below.
  const attempts = new TeamRoleAttemptStore(db as unknown as TeamSqliteDatabase, scope, { restore: () => ({ token: "synthetic-ephemeral-never-stored" }) } as never);
  const initial = attempts.begin({ runId, taskId, role, runVersion: 1, workerEpoch: 1, bundleRaw: JSON.stringify(bundle), historyRaw: "[]" }).attempt;
  const b: TeamProtectedGrantBinding = { ...scope, runId, taskId, grantId, threadGeneration: initial.threadGeneration,
    runVersion: 1, workerEpoch: 1, role, model: "synthetic", reasoningEffort: "high", bundleDigest: bundle.bundle_digest,
    capabilitiesDigest: "7".repeat(64), allowedTools: [tool], writePaths: capture ? [capture.spec.output.png_path, capture.spec.output.evidence_path] : ["result.txt"] };
  const snapshot = { run_id: runId, task_id: taskId, grant_id: grantId, client_instance_id: client, workspace_id: r.workspaceId,
    workspace_epoch: r.workspaceEpoch, run_version: 1, worker_epoch: 1, model: b.model, reasoning_effort: b.reasoningEffort,
    bundle_digest: b.bundleDigest, capabilities_digest: b.capabilitiesDigest, allowed_tools: b.allowedTools, write_paths: b.writePaths, expires_at: 1,
    ...(visual ? { visual_execution: { schema: "team-visual-operation-begin/v1", binding_digest: bindingDigest, begin_required: true } } : {}) };
  attempts.attachGrant(initial.id, { binding: b, grantSnapshot: snapshot,
    reference: { ref: "original-credential-not-needed", bindingDigest: teamBytesDigest(canonicalJSON(b)) } });
  attempts.markUnknown(initial.id); const attempt = attempts.read(initial.id)!; db.close();
  workspace.store.savePublicRunHistory(runId, threadId, "[]");
  const input = { operationId: operationKey, executionId: runId, ownerScope: r.accountScope, authGeneration: "scope-2", workspaceEpoch: r.workspaceEpoch,
    grantId, grantRevision: "1", assignmentRevision: "1", tool, effect: visual ? "write" : "read",
    ...(capture ? { executionBackend: "windows-team-runtime-page-capture/v1" } : {}),
    canonicalPaths: b.writePaths.map(path => join(project, path)), args: capture ? { binding_digest: capture.digest }
      : tool === "verify_image_assets" ? { mode: "self" } : { path: "result.txt", content: "already-written" } };
  workspace.store.prepareOperation(operationKey, runId, canonicalJSON(input)); workspace.store.recordOperationAdmission(operationKey, operationId);
  const native = { success: true, content: "original native final", bytes: 15, sha256: "8".repeat(64) };
  const result = localState === "unknown" ? { dispatch: "may_have_started", result: native } : native;
  workspace.store.finishOperation(operationKey, localState, canonicalJSON(result));
  const payload = JSON.stringify({ run_id: runId, operation_id: operationId, client_instance_id: client, state: localState, result });
  workspace.store.queueToolResult(operationKey, payload);
  const context = { operationKey, operationId, runId, taskId, grantId, clientInstanceId: client, bindingDigest, requestDigest: teamBytesDigest(canonicalJSON(input.args)) };
  if (visual) {
    const journal = workspace.store.visualOperationStartJournal(); journal.request(context);
    if (capture) {
      journal.authorize(context, reply({ operation_id: operationId, start_id: "b".repeat(32), started_at_ms: 1790900000123, may_execute: true }));
      journal.claimDispatch(context);
    }
  }
  writeFileSync(join(project, "result.txt"), "already-written");
  const rollout = join(root, "rollout.jsonl"); writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: threadId } }) + "\n"
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const run = { id: runId, project_id: "a".repeat(32), client_instance_id: client, workspace_id: r.workspaceId, workspace_epoch: r.workspaceEpoch,
    session_id: threadId, version: 2, worker_epoch: 2, state: "canceled", tasks: [{ id: taskId, role_key: role, state: "canceled" }], handoffs: [] };
  const read = () => { const db = new DatabaseSync(dbPath); try { return {
    role: String(db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(attempt.id)!.state_json),
    operation: db.prepare("SELECT * FROM team_operations WHERE operation_id=?").get(operationKey),
    outbox: db.prepare("SELECT * FROM team_outbox WHERE event_id=?").get(operationKey)!,
    start: visual ? db.prepare("SELECT raw FROM team_visual_operation_starts WHERE operation_key=?").get(operationKey) : undefined,
  }; } finally { db.close(); } };
  const frozen = read();
  t.mock.method(TeamProtectedGrantStore.prototype, "restore", () => assert.fail("facts-only recovery must not decrypt a grant"));
  t.mock.method(childProcess, "spawn", () => assert.fail("facts-only recovery must not launch a writer or model"));
  t.mock.method(childProcess, "spawnSync", () => assert.fail("facts-only recovery must not probe or launch a writer"));
  t.mock.method(TeamNativeRuntimeCapture.prototype, "execute", async () => assert.fail("capture recovery must not execute a browser or publish files"));
  t.after(() => { registry.close(); assert.ok(resolve(root).startsWith(temp + "\\"));
    if (process.env.TEAM_RECOVERY_KEEP_TEST_SCRATCH === "1") {
      console.log(JSON.stringify({ event: "synthetic-recovery-scratch-retained", path: root })); return;
    }
    console.log(JSON.stringify({ event: "test-scratch-cleanup", script: "packages/runtime/test/team-operation-fact-recovery.test.ts", path: root }));
    rmSync(root, { recursive: true, force: true }); });
  const binding = (): PublicTeamBinding => ({ ownerScope: currentOwner, physical, threadId, clientTurnId: executionId,
    nativeTurnId: "native-turn", requestId: "synthetic-request", model: "team:1", input: [{ type: "text", text: "original goal" }], rolloutPath: rollout });
  const executor = (transport: TeamControlTransport) => new TeamOwnedRoleExecutor({ executable: "must-not-run.exe", nodeExecutable: process.execPath,
    ...(capture && captureRecovery ? { workerExecutable: captureWorker } : {}),
    accountHome: root, workspace, binding: binding(), transport, capabilitiesDigest: b.capabilitiesDigest, assertScope: check,
    forward: async () => assert.fail("facts-only recovery must not request a model") });
  return { root, project, physical, workspace, r, run, attempt, context, payload, read, frozen, binding, executor, check, dbPath,
    capture, captureWorker, captureProofDirectory, canonicalPaths: input.canonicalPaths,
    get registry() { return registry; }, get owner() { return currentOwner; },
    async restart() { registry.close(); currentSession = new TeamOwnerScopeSession(); currentOwner = await currentSession.refresh({ teamRead: async () => capability() });
      assert.equal(currentOwner.generation, 0); assert.equal(currentOwner.accountScope, oldOwner.accountScope);
      registry = new TeamPublicWorkspaceRegistry(options); assert.equal(registry.clientInstanceId, client); },
    async switchAccount() { currentSession.invalidate(); currentOwner = await currentSession.refresh({ teamRead: async () => capability("different-account") }); },
    recover(transport: TeamControlTransport) { return registry.recoverCompletedReports(physical, threadId, transport, check, new AbortController().signal, executionId, currentOwner.generation); },
    assertFacts() { const after = read(); assert.equal(after.role, frozen.role); assert.deepEqual(after.operation, frozen.operation);
      assert.equal(after.outbox.payload, payload); assert.equal(readFileSync(join(project, "result.txt"), "utf8"), "already-written"); },
  };
}

function wire(f: Awaited<ReturnType<typeof fixture>>, onResult?: (request: TeamControlRequest) => Promise<void>, onRead?: () => Promise<void>) {
  const requests: TeamControlRequest[] = [];
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    requests.push(structuredClone(request));
    if (request.action === "run_get") { await onRead?.(); return reply(f.run); }
    if (request.action === "operation_result") {
      assert.equal(Buffer.from(request.body!).toString(), teamOperationResultBody(f.payload, runId).toString()); await onResult?.(request); return reply();
    }
    if (request.action === "operation_start_read") {
      assert.equal(request.runId, runId); assert.equal(request.candidateId, operationId); assert.equal(request.body, undefined);
      return reply({ operation_id: operationId, state: "started", start_id: "b".repeat(32), started_at_ms: 1790900000123, may_execute: false });
    }
    if (request.action === "run_reconcile") return reply();
    assert.fail("unexpected execution or credential action: " + request.action);
  } };
  return { requests, transport };
}

test("unknown attempt remains non-replayable when its tool fact is acknowledged", async t => {
  const f = await fixture(t), w = wire(f), executor = f.executor(w.transport);
  const originalRun = { ...f.run, version: 1, worker_epoch: 1 }, task = f.run.tasks[0];
  assert.throws(() => executor.assertTaskCanStart(originalRun, task), /team_role_attempt_recovery_required/);
  await executor.recoverOperationFacts(f.run, new AbortController().signal);
  f.assertFacts(); assert.equal(f.read().outbox.status, "acked");
  assert.equal(JSON.parse(f.read().role).state, "unknown");
  assert.throws(() => executor.assertTaskCanStart(originalRun, task), /team_role_attempt_recovery_required/);
  assert.deepEqual(w.requests.map(r => r.action), ["operation_result", "operation_start_read"]);
});

// This fixture represents an already persisted renewal, not permission to
// perform one. No transition, credential, model or native execution is invoked.
function preserveOldOperationGrant(f: Awaited<ReturnType<typeof fixture>>) {
  const db = new DatabaseSync(f.dbPath);
  try {
    const a = JSON.parse(String(db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(f.attempt.id)!.state_json));
    const old = structuredClone(a.grant), next = structuredClone(old);
    next.binding.grantId = "9".repeat(32); next.binding.threadGeneration += "-renewed";
    next.reference.bindingDigest = teamBytesDigest(canonicalJSON(next.binding)); next.grantSnapshot.grant_id = next.binding.grantId;
    a.reportCorrection = { originalGrant: old, grant: next };
    a.grant = next; a.threadGeneration = next.binding.threadGeneration;
    db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify(a), f.attempt.id);
    return JSON.parse(JSON.stringify(a));
  } finally { db.close(); }
}

test("old grant result survives renewed grant and restart without changing unknown role or executing tools", async t => {
  const f = await fixture(t), a = preserveOldOperationGrant(f), frozen = f.read();
  const current = wire(f);
  assert.throws(() => f.executor(current.transport).assertTaskCanStart({ ...f.run, version: 1, worker_epoch: 1 }, f.run.tasks[0]), /recovery_required/);
  assert.equal(current.requests.length, 0);
  await f.restart(); const w = wire(f);
  assert.equal(await f.recover(w.transport), 0);
  assert.deepEqual(w.requests.map(r => r.action), ["run_get", "operation_result", "operation_start_read"]);
  const after = f.read(); assert.equal(after.role, frozen.role); assert.equal(JSON.parse(after.role).state, "unknown");
  assert.deepEqual(after.operation, frozen.operation); assert.equal(after.outbox.payload, frozen.outbox.payload); assert.equal(after.outbox.status, "acked");
  assert.equal(JSON.parse(after.role).grant.binding.grantId, a.grant.binding.grantId);
  assert.throws(() => f.registry.open(f.physical, "another-turn", f.check), /recovery|occupied|current owner/);
  await f.recover(w.transport); assert.equal(w.requests.length, 3);
});

test("old grant lost ACK is retried as the same saved result after another restart", async t => {
  const f = await fixture(t, "write_file", "completed"); preserveOldOperationGrant(f); const frozen = f.read();
  await f.restart(); const first = wire(f, async () => { throw Error("lost_old_grant_result_ack"); });
  await assert.rejects(f.recover(first.transport), /fact_recovery_incomplete/); assert.equal(f.read().outbox.status, "pending");
  await f.restart(); const second = wire(f); await f.recover(second.transport);
  assert.deepEqual(first.requests.find(r => r.action === "operation_result"), second.requests.find(r => r.action === "operation_result"));
  assert.equal(f.read().role, frozen.role); assert.deepEqual(f.read().operation, frozen.operation); assert.equal(f.read().outbox.status, "acked");
});

test("old grant cross-task binding is rejected before a result is sent", async t => {
  const f = await fixture(t), a = preserveOldOperationGrant(f), db = new DatabaseSync(f.dbPath);
  try {
    a.reportCorrection.originalGrant.binding.taskId = "a".repeat(32);
    a.reportCorrection.originalGrant.reference.bindingDigest = teamBytesDigest(canonicalJSON(a.reportCorrection.originalGrant.binding));
    db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify(a), f.attempt.id);
  } finally { db.close(); }
  await f.restart(); const w = wire(f); await assert.rejects(f.recover(w.transport), /fact_recovery_incomplete/);
  assert.equal(w.requests.some(r => r.action === "operation_result"), false); assert.equal(f.read().outbox.status, "pending");
});

test("old grant identity ignores observation timestamps but rejects conflicting immutable bindings", async t => {
  const f = await fixture(t), a = preserveOldOperationGrant(f);
  a.reportCorrection.grant.grantSnapshot.server_now = 123;
  assert.equal(teamRoleOperationGrants(a).length, 2);
  a.reportCorrection.grant.binding.taskId = "a".repeat(32);
  assert.throws(() => teamRoleOperationGrants(a), /grant_history_conflict/);
});

for (const state of ["canceled", "failed", "completed"]) test("real registry restart generation 2 to 0 reports original facts after " + state, async t => {
  const f = await fixture(t); f.run.state = state; await f.restart(); const w = wire(f);
  assert.equal(await f.recover(w.transport), 0, "tool fact acknowledgement is not role completion");
  assert.deepEqual(w.requests.map(r => r.action), ["run_get", "operation_result", "operation_start_read"]);
  f.assertFacts(); assert.equal(f.read().outbox.status, "acked");
  assert.equal(JSON.parse(String(f.read().start!.raw)).observation.may_execute, false);
  assert.equal(JSON.parse(f.read().role).scope.authGeneration, 2);
  assert.throws(() => f.registry.open(f.physical, "another-turn", f.check), /recovery|occupied|current owner/);
  await f.recover(w.transport); assert.equal(w.requests.length, 3, "acknowledged facts do not cause repeated I/O");
});

test("lost result ACK survives another registry restart and resends identical original bytes only", async t => {
  const f = await fixture(t, "write_file", "completed"); await f.restart();
  const first = wire(f, async () => { throw Error("synthetic committed response was lost"); });
  await assert.rejects(f.recover(first.transport), /fact_recovery_incomplete/);
  assert.equal(f.read().outbox.status, "pending"); assert.ok(f.read().start); f.assertFacts();
  await f.restart(); const second = wire(f); await f.recover(second.transport); f.assertFacts();
  assert.deepEqual(second.requests.map(r => r.action), ["run_get", "operation_result"]);
  assert.deepEqual(first.requests.find(r => r.action === "operation_result"), second.requests.find(r => r.action === "operation_result"));
  assert.equal(f.read().outbox.status, "acked");
});

for (const phase of ["before", "run-response", "result-response"] as const) test("current account change rejects registry facts at " + phase, async t => {
  const f = await fixture(t); await f.restart();
  const w = wire(f, phase === "result-response" ? () => f.switchAccount() : undefined, phase === "run-response" ? () => f.switchAccount() : undefined);
  if (phase === "before") await f.switchAccount();
  await assert.rejects(f.recover(w.transport)); f.assertFacts(); assert.equal(f.read().outbox.status, "pending");
  assert.equal(w.requests.some(r => r.action === "operation_start_read"), false);
  assert.equal(w.requests.filter(r => r.action === "operation_result").length, phase === "result-response" ? 1 : 0);
});

test("real registry root and epoch boundaries never migrate old facts", async t => {
  const f = await fixture(t); await f.restart(); const w = wire(f), other = join(f.root, "other"); mkdirSync(other);
  assert.equal(await f.registry.recoverCompletedReports(resolvePhysicalWorkspace(other), threadId, w.transport, f.check, new AbortController().signal), 0);
  const db = new DatabaseSync(f.dbPath); db.prepare("UPDATE team_workspace SET workspace_epoch=? WHERE singleton=1").run("different-epoch"); db.close();
  await assert.rejects(f.recover(w.transport), /scope_mismatch/); assert.equal(w.requests.length, 0); f.assertFacts();
});

async function preparedSession(f: Awaited<ReturnType<typeof fixture>>, transport: TeamControlTransport) {
  const session = new TeamPublicRunSession({ binding: f.binding(), workspace: f.workspace, transport, assertScope: f.check,
    toolsCapabilities: { tools: [] }, budget: { maxModelSteps: 1, maxCostQuota: 1 }, initialHistoryRaw: "[]", roleExecutor: f.executor(transport) });
  const prepared = session.prepare(), parsed = validateTeamContext(Buffer.from(prepared.context.body!).toString(), "adopt");
  prepared.acceptReceipt!({ project_id: f.run.project_id, context_receipt_id: "c".repeat(32), snapshot_id: "c".repeat(32), context_revision: 1,
    digest: parsed.digest, workspace_epoch: f.r.workspaceEpoch, history_bytes: 2 });
  prepared.runAccepted!({ run_id: runId }); return session;
}

for (const state of ["canceled", "failed", "cancel_requested", "awaiting_quiescence"]) test("production run advance drains facts after " + state + " without restarting a role", async t => {
  const f = await fixture(t); f.run.state = state; const w = wire(f), session = await preparedSession(f, w.transport);
  await session.advance(runId, new AbortController().signal); f.assertFacts(); assert.equal(f.read().outbox.status, "acked");
  assert.deepEqual(w.requests.map(r => r.action), ["run_get", "operation_result", "operation_start_read",
    ...(["cancel_requested", "awaiting_quiescence"].includes(state) ? ["run_reconcile"] : [])]);
});

test("lost fact ACK does not block the production stop coordinator", async t => {
  const f = await fixture(t); f.run.state = "cancel_requested";
  const w = wire(f, async () => { throw Error("result ACK lost"); }), session = await preparedSession(f, w.transport);
  await assert.rejects(session.advance(runId, new AbortController().signal), /fact_recovery_incomplete/);
  assert.equal(w.requests.at(-1)!.action, "run_reconcile"); assert.equal(f.read().outbox.status, "pending"); f.assertFacts();
});

test("two production recovery consumers acknowledge the same immutable outbox without a second side effect", async t => {
  const f = await fixture(t); const w = wire(f), executor = f.executor(w.transport);
  await Promise.all([executor.recoverOperationFacts(f.run, new AbortController().signal), executor.recoverOperationFacts(f.run, new AbortController().signal)]);
  f.assertFacts(); assert.equal(f.read().outbox.status, "acked");
  const bodies = w.requests.filter(r => r.action === "operation_result").map(r => Buffer.from(r.body!).toString());
  assert.equal(bodies.length, 2); assert.equal(bodies[0], bodies[1]);
  assert.ok(w.requests.every(r => ["operation_result", "operation_start_read"].includes(r.action)));
});

for (const route of ["role-executor", "workspace-registry"] as const) test("capture " + route + " retries failed native observation after result ACK and original started fact, then stops I/O", async t => {
  const f = await fixture(t, "capture_runtime_page"), capture = f.capture!;
  if (route === "workspace-registry") await f.restart();
  const w = wire(f), executor = f.executor(w.transport);
  const recover = () => route === "workspace-registry" ? f.recover(w.transport)
    : executor.recoverOperationFacts(f.run, new AbortController().signal);
  const execution = { operation_id: operationId, grant_id: grantId, visual_binding_digest: bindingDigest, start_id: "b".repeat(32) };
  const files = [capture.spec.output.png_path, capture.spec.output.evidence_path].map((path: string, index: number) => {
    const sha = String(index + 1).repeat(64), artifactId = teamBytesDigest(operationKey + "/" + path).slice(0, 32);
    return { path, expected_sha256: sha, expected_size_bytes: 32, state: index ? "unconfirmed" : "verified",
      fact: index ? null : { artifactId, commitId: "image-" + artifactId, path, sha256: sha, sizeBytes: 32, mimeType: "image/png" } };
  });
  const publication = { schema: "team-runtime-page-capture-publication/v1", operation_key: operationKey, binding_digest: capture.digest,
    execution, state: route === "role-executor" ? "partial" : "no_plan", files: route === "role-executor" ? files : [] };
  let observations = 0;
  t.mock.method(TeamNativeRuntimeCapture.prototype, "reconcile", function(this: TeamNativeRuntimeCapture,
    ...args: Parameters<TeamNativeRuntimeCapture["reconcile"]>) {
    const [selected, key, originalExecution, roots, check] = args; check(); observations++;
    const native = this as unknown as { worker: string; proofDirectory: string; physical: typeof f.physical };
    assert.equal(native.worker, f.captureWorker); assert.equal(native.proofDirectory, f.captureProofDirectory);
    assert.deepEqual(native.physical, f.physical);
    assert.deepEqual(selected, { body: capture.body, digest: capture.digest, binding: capture.binding, candidateBody: capture.candidateBody });
    assert.equal(key, operationKey); assert.deepEqual(originalExecution, execution); assert.deepEqual(roots, f.canonicalPaths);
    if (observations === 1) throw Error("synthetic original native publication read failed");
    return publication;
  });
  await assert.rejects(recover(), /fact_recovery_incomplete/);
  assert.equal(observations, 1); assert.equal(f.read().outbox.status, "acked"); f.assertFacts();
  const firstStart = JSON.parse(String(f.read().start!.raw)), originalStart = JSON.parse(String(f.frozen.start!.raw));
  assert.equal(firstStart.state, "dispatch_claimed"); assert.deepEqual(firstStart.authorization, originalStart.authorization);
  assert.equal(firstStart.observation.state, "started"); assert.equal(firstStart.observation.may_execute, false);
  assert.equal(firstStart.publication, undefined);
  const firstRequests = w.requests.length;
  await recover(); assert.equal(observations, 2, "acked result and started Begin must not hide an unread publication"); f.assertFacts();
  assert.deepEqual(w.requests.slice(firstRequests).map(r => r.action), route === "workspace-registry" ? ["run_get"] : []);
  const recoveredStart = JSON.parse(String(f.read().start!.raw));
  assert.deepEqual(recoveredStart.authorization, originalStart.authorization); assert.deepEqual(recoveredStart.observation, firstStart.observation);
  assert.equal(recoveredStart.state, "dispatch_claimed"); assert.equal(recoveredStart.publication.captureDigest, capture.digest);
  assert.equal(recoveredStart.publication.raw, canonicalJSON(publication));
  assert.equal(recoveredStart.publication.sha256, teamBytesDigest(recoveredStart.publication.raw));
  const requests = w.requests.length, frozenObservation = String(f.read().start!.raw);
  await recover(); assert.equal(observations, 2); assert.equal(w.requests.length, requests, "recorded partial/no_plan observations must not poll again");
  assert.equal(String(f.read().start!.raw), frozenObservation); f.assertFacts();
  assert.deepEqual(w.requests.map(r => r.action), route === "workspace-registry"
    ? ["run_get", "operation_result", "operation_start_read", "run_get"] : ["operation_result", "operation_start_read"]);
});

for (const route of ["role-executor", "workspace-registry"] as const) test("capture " + route + " without native recovery configuration remains explicitly incomplete and selectable", async t => {
  const f = await fixture(t, "capture_runtime_page", "unknown", false);
  if (route === "workspace-registry") await f.restart();
  const w = wire(f), executor = f.executor(w.transport);
  const recover = () => route === "workspace-registry" ? f.recover(w.transport)
    : executor.recoverOperationFacts(f.run, new AbortController().signal);
  t.mock.method(TeamNativeRuntimeCapture.prototype, "reconcile", () => assert.fail("missing native recovery configuration must not invoke a worker"));
  await assert.rejects(recover(), /fact_recovery_incomplete/);
  assert.equal(f.read().outbox.status, "acked"); assert.equal(JSON.parse(String(f.read().start!.raw)).observation.state, "started");
  const requests = w.requests.length;
  await assert.rejects(recover(), /fact_recovery_incomplete/);
  assert.deepEqual(w.requests.slice(requests).map(r => r.action), route === "workspace-registry" ? ["run_get"] : []);
  assert.equal(JSON.parse(String(f.read().start!.raw)).publication, undefined); f.assertFacts();
});

for (const tool of ["verify_task_files", "verify_image_assets"]) test("generic recovery leaves " + tool + " receipts to its specialized path", async t => {
  const f = await fixture(t, tool), w = wire(f); await f.executor(w.transport).recoverOperationFacts(f.run, new AbortController().signal);
  assert.equal(w.requests.length, 0); assert.equal(f.read().outbox.status, "pending"); f.assertFacts();
});

test("result selector removal preserves original ordering and rejects changed envelopes", () => {
  const raw = '{"run_id":"' + runId + '","state":"unknown","result": { "z":2,"a":1 },"operation_id":"' + operationId + '","client_instance_id":"original"}';
  assert.equal(teamOperationResultBody(raw, runId).toString(), '{"state":"unknown","result": { "z":2,"a":1 },"operation_id":"' + operationId + '","client_instance_id":"original"}');
  for (const changed of [raw.replace(runId, "e".repeat(32)), raw.replace('"state":', '"run_id":"' + runId + '","state":'), raw.replace('"state":', '"extra":1,"state":')])
    assert.throws(() => teamOperationResultBody(changed, runId));
});


for (const failure of [false,true]) test("desktop saved-result entry uses real runtime and SQLite without execution"+(failure?" after lost ACK":""),async t=>{
  const f=await fixture(t,"write_file","completed");preserveOldOperationGrant(f);const frozen=f.read();await f.restart();
  const forbidden=():never=>assert.fail("desktop result recovery must not prepare or execute a task");
  let generation="current-login",fail=failure;
  const w=wire(f,async()=>{if(fail){fail=false;throw Error("lost_ack");}});
  // Exercise the complete saved-result path with no full-context capability.
  // The typed transport inside durable outbox delivery must accept recovery.
  w.transport.teamContextCapabilities=async()=>["team-result-recovery/v1"];
  const runtime=new TeamPublicRuntime({bindings:undefined as never,localAppData:f.root,openDatabase:forbidden,
    workerExecutable:forbidden,ownedExecutable:forbidden,nodeExecutable:forbidden,transport:()=>w.transport,
    readCapabilities:forbidden,forward:forbidden,authGeneration:()=>generation,assertScope:s=>{assert.equal(s,f.owner);f.check();},
    createWorkspaceRegistry:()=>f.registry});
  const entry=(selected=threadId,nativeIdle=true)=>recoverVisibleTeamResults({assertCurrent:f.check,ownerScope:async()=>f.owner,assertScope:f.check,
    readThread:async id=>({id,sessionId:id,cwd:f.project,status:{type:nativeIdle?"idle":"active"}}),
    recover:input=>runtime.recoverSavedToolResults({...input,physical:resolvePhysicalWorkspace(input.cwd)})
  },{threadId:selected},new AbortController().signal);
  assert.equal(await entry("ordinary-thread",false),null);assert.equal(w.requests.length,0);
  await assert.rejects(entry(threadId,false),/primary_turn_active/);assert.equal(w.requests.length,0);
  if(failure){await assert.rejects(entry(),/fact_recovery_incomplete/);assert.equal(f.read().outbox.status,"pending");}
  assert.deepEqual(await entry(),{threadId,state:"checked"});
  assert.equal(f.read().outbox.status,"acked");assert.equal(f.read().role,frozen.role);assert.deepEqual(f.read().operation,frozen.operation);
  assert.equal(f.read().outbox.payload,frozen.outbox.payload);
  assert.ok(w.requests.every(r=>["run_get","operation_result"].includes(r.action)));
  const sent=w.requests.length;await entry();assert.equal(w.requests.length,sent,"opening confirmed result does no network I/O");
  generation="";await assert.rejects(entry(),/authority_expired/);assert.equal(w.requests.length,sent);
});

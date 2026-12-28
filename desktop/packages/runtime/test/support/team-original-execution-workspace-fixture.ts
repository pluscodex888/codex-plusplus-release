import { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../../src/team/team-public-workspace";
import { TeamContextStore, type TeamPublicRunSourceIdentity } from "../../src/team/team-context-store";
import { preparePublicTeamContext } from "../../src/team/team-public-context";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../../src/team/team-workspace-lock";
import { TeamRoleAttemptStore } from "../../src/team/team-role-attempt-store";
import { TeamProtectedGrantStore } from "../../src/team/team-protected-grant";
import type { PublicTeamBinding } from "../../src/team/team-public-binding";
import { teamOwnerAccountScope } from "../../src/team/team-owner-scope";

export const runId = "1".repeat(32), projectId = "2".repeat(32), commitId = "3".repeat(32), candidateId = "4".repeat(32);
export const historyRaw = '[ {"type":"function_call","call_id":"old-call","name":"read_file","arguments":"{}"}, {"type":"function_call_output","call_id":"old-call","output":"already done","opaque":1.0} ]';

export function originalExecutionWorkspaceFixture(t: TestContext, toolsCapabilities: Record<string, unknown> = {}) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^[DG]:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(temp, "original-execution-")), project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), owner = { authority: "https://fixture.invalid", answerUserId: "fixture-owner", relayUserId: "1" };
  const accountScope = teamOwnerAccountScope(owner), ownerScope = { owner, accountScope, generation: 7 };
  let raw: string | null = null, writes = 0; const proofs = new Set<string>();
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: true, read: () => raw,
    inspectCommit: id => proofs.has(id) ? "durably_applied" : "not_started",
    createIfAbsent(id, next) { if (raw !== null) return "conflict"; raw = next; proofs.add(id); writes++; return "applied"; },
    compareAndReplace(input) { if (raw !== input.expectedRaw) return "conflict"; raw = input.candidateRaw; proofs.add(input.commitId); writes++; return "applied"; } };
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const options = { localAppData: root, accountScope, openDatabase, createFile: () => file };
  let registry = new TeamPublicWorkspaceRegistry(options), workspace = registry.open(physical, "business-turn", () => {}, false, "thread");
  const registration = workspace.store.registration, path = teamContextPaths(root, accountScope, registration.workspaceId);
  const db = new DatabaseSync(path.databasePath), locks = new DatabaseSync(path.physicalIndexPath);
  t.after(() => { registry.close(); db.close(); locks.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const binding: PublicTeamBinding = { requestId: "original-request", threadId: "thread", nativeTurnId: "original-native", clientTurnId: "business-turn", model: "team:1",
    input: [{ type: "text", text: "original user request" }], ownerScope, physical, rolloutPath: join(root, "unused") };
  const identity: TeamPublicRunSourceIdentity = { accountScope, workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch,
    clientInstanceId: workspace.clientInstanceId, threadId: binding.threadId, nativeTurnId: binding.nativeTurnId, clientTurnId: binding.clientTurnId, teamId: "1" };
  let revision = 0;
  function context(key: string, baseHandoffRaw?: string) {
    const request = preparePublicTeamContext({ binding, store: workspace.store, clientInstanceId: workspace.clientInstanceId,
      toolsCapabilities, handoffRaw: raw!, historyRaw, idempotencyKey: key, baseHandoffRaw });
    const parsed = validateTeamContext(Buffer.from(request.body!).toString(), request.action === "project_adopt" ? "adopt" : "submit");
    const receiptId = "receipt-" + ++revision;
    const receipt = { project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId, context_revision: revision,
      digest: parsed.digest, workspace_epoch: registration.workspaceEpoch, history_bytes: Buffer.byteLength(historyRaw) };
    workspace.store.acceptContextReceipt(key, receipt); return receipt;
  }
  workspace.store.preparePublicRunSource(identity, () => ({ nativeBaselineRaw: "[]", initialHistoryRaw: historyRaw, inputRaw: JSON.stringify(binding.input) }));
  const initial = context("original-context");
  const startRaw = workspace.store.preparePublicRunStart(identity, "original-context", () => JSON.stringify({ model: binding.model,
    context_receipt_id: initial.context_receipt_id, client_turn_id: identity.clientTurnId, idempotency_key: identity.clientTurnId, input: binding.input,
    max_model_steps: 12, max_cost_quota: 50123, budget_policy_version: "original-policy" }));
  workspace.store.bindPublicRunSource(identity, runId, "original-context");
  workspace.store.savePublicRunHistory(runId, "thread", historyRaw);
  const baseRaw = raw!, next = { ...JSON.parse(raw!), revision: 1, last_commit_id: commitId, parent_digest: JSON.parse(raw!).payload_digest }; delete next.payload_digest;
  const candidateRaw = JSON.stringify({ ...next, payload_digest: teamHandoffDigest(JSON.stringify(next)) });
  workspace.store.prepareHandoff(commitId, baseRaw, candidateRaw); workspace.store.applyHandoff(commitId, workspace.assertWriteOwnership);
  const accepted = context("handoff:" + commitId, baseRaw);
  const journal = workspace.store.handoffAckRecoveryJournal(workspace.clientInstanceId, "thread");
  journal.stage({ runId, candidateId, commitId, contextReceiptId: accepted.context_receipt_id, baseReceiptId: initial.context_receipt_id,
    runVersion: 1, workerEpoch: 1, candidateRaw, fileDigest: teamBytesDigest(candidateRaw), payloadDigest: teamHandoffDigest(candidateRaw),
    ownerInstanceId: "original-owner", authGeneration: "7", candidateKind: "role_result" });
  journal.ack(commitId);
  // A real durable role journal proves that the old native process stopped;
  // acquiring a new controller lease alone would not prove child exit.
  const scope = { accountScope, authGeneration: 7, workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch,
    physicalWorkspaceId: physical.physicalId, projectKey: registration.projectKey, clientInstanceId: workspace.clientInstanceId };
  const grants = new TeamProtectedGrantStore(db as unknown as TeamSqliteDatabase, { dpapiTransform: (_mode, value) => Buffer.from(value) });
  const attempts = new TeamRoleAttemptStore(db as unknown as TeamSqliteDatabase, scope, grants);
  const bundle = { ready: true, run_id: runId, task_id: "5".repeat(32), role_snapshot: { effective_model: "fixture-model", reasoning_effort: "high" } };
  const bundleDigest = teamBytesDigest(canonicalJSON(bundle));
  const attempt = attempts.begin({ runId, taskId: bundle.task_id, runVersion: 1, workerEpoch: 1, role: "implementer", historyRaw,
    bundleRaw: JSON.stringify({ ...bundle, bundle_digest: bundleDigest }) }).attempt;
  const grantBinding = { ...scope, runId, taskId: bundle.task_id, grantId: "fixture-grant", runVersion: 1, workerEpoch: 1,
    role: "implementer", model: "fixture-model", reasoningEffort: "high", bundleDigest, capabilitiesDigest: teamBytesDigest("fixture-capabilities"),
    threadGeneration: attempt.threadGeneration, allowedTools: ["read_file"], writePaths: [] };
  const expiresAtMs = (Math.floor(Date.now() / 1000) + 60) * 1000, reference = grants.protect(grantBinding, { token: "synthetic-fixture-only-credential", expiresAtMs });
  attempts.attachGrant(attempt.id, { reference, binding: grantBinding, grantSnapshot: { run_id: runId, task_id: bundle.task_id, grant_id: grantBinding.grantId,
    client_instance_id: workspace.clientInstanceId, workspace_id: registration.workspaceId, workspace_epoch: registration.workspaceEpoch,
    run_version: 1, worker_epoch: 1, model: grantBinding.model, reasoning_effort: grantBinding.reasoningEffort, bundle_digest: bundleDigest,
    capabilities_digest: grantBinding.capabilitiesDigest, allowed_tools: grantBinding.allowedTools, write_paths: [], expires_at: expiresAtMs / 1000 } });
  const runtime = { runtimeInstanceId: "stopped-runtime", nativeThreadId: "stopped-role-thread", nativeTurnId: "stopped-role-turn" };
  attempts.startIntent(attempt.id, runtime.runtimeInstanceId); attempts.markRunning(attempt.id, runtime);
  const resultRaw = '{"schema_version":1,"outcome":"delivered","summary":"original completed result"}';
  const output = { type: "message", id: "original-role-result", role: "assistant", content: [{ type: "output_text", text: resultRaw }] };
  attempts.recordTerminal(attempt.id, { ...runtime, modelStepId: "6".repeat(32), resultRaw,
    historyRaw: historyRaw.trim().slice(0, -1) + "," + JSON.stringify(output) + "]",
    responseRaw: JSON.stringify({ id: "original-role-response", status: "completed", output: [output] }) });
  attempts.recordRuntimeStopped(attempt.id, { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: runtime.nativeThreadId,
    exitCode: 0, signal: null, observedAtMs: Date.now() });
  const report = attempts.stageResult(attempt.id); attempts.ackReport(attempt.id, report.digest, '{"success":true}');
  const target = { threadId: "thread", runId, teamId: "1" };
  return { root, physical, accountScope, identity, db, locks, file, path, target, startRaw, journal, binding, attemptId: attempt.id,
    run: { id: runId, project_id: projectId, session_id: "thread", client_instance_id: workspace.clientInstanceId,
      workspace_id: registration.workspaceId, workspace_epoch: registration.workspaceEpoch, version: 1, worker_epoch: 1, state: "running",
      budget: { max_model_steps: 12, max_cost_quota: 50123, started_model_steps: 1, settled_quota: 10 },
      tasks: [{ id: "5".repeat(32), role_key: "implementer", state: "completed" }],
      handoffs: [{ id: candidateId, kind: "role_result", run_version: 1, commit_id: commitId, content: candidateRaw,
        context_receipt_id: accepted.context_receipt_id, base_receipt_id: initial.context_receipt_id,
        base_file_digest: teamBytesDigest(baseRaw), file_digest: teamBytesDigest(candidateRaw), payload_digest: teamHandoffDigest(candidateRaw) }] },
    get workspace() { return workspace; },
    get registry() { return registry; }, get writes() { return writes; }, options,
    reopen() { workspace.close(false); registry.close(); registry = new TeamPublicWorkspaceRegistry(options); },
    attach(assertCurrent = () => {}) { const opened = registry.openForOriginalRunResume(physical, target, assertCurrent); workspace = opened.workspace; return opened; } };
}

import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { TeamContextStore, type TeamPublicRunSourceIdentity } from "../src/team/team-context-store";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamRoleAttemptStore } from "../src/team/team-role-attempt-store";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

import { originalExecutionWorkspaceFixture as fixture, runId, projectId, commitId, candidateId, historyRaw } from "./support/team-original-execution-workspace-fixture";

test("original execution adopts only a stopped OS owner, retaining the logical token, source, budget and exact tool history", t => {
  const f = fixture(t), sourceBefore = f.db.prepare("SELECT * FROM team_public_run_sources").all(), writes = f.writes;
  const lockBefore = f.locks.prepare("SELECT * FROM team_physical_locks").get()!, proofBefore = f.locks.prepare("SELECT * FROM team_physical_controller_proof").get()!;
  f.reopen();
  const target = f.registry.originalRunResumeTarget(f.physical, "thread", undefined, () => {});
  assert.equal(target?.runId, runId); assert.deepEqual(target?.identity, f.identity);
  const opened = f.attach(); opened.workspace.assertWriteOwnership(); assert.equal(opened.ackCommitId, commitId);
  const after = f.locks.prepare("SELECT * FROM team_physical_locks").get()!, proofAfter = f.locks.prepare("SELECT * FROM team_physical_controller_proof").get()!;
  for (const key of ["physical_id", "owner_hash", "execution_hash", "token"]) assert.equal(after[key], lockBefore[key]);
  assert.notEqual(after.controller_instance, lockBefore.controller_instance); assert.notEqual(proofAfter.lease_instance, proofBefore.lease_instance);
  assert.equal(proofAfter.token, proofBefore.token); assert.equal(after.status, "held");
  assert.equal(opened.source.startBodyRaw, f.startRaw); assert.equal(opened.source.initialHistoryRaw, historyRaw);
  assert.equal(opened.workspace.store.publicRunHistory(runId, "thread"), historyRaw);
  assert.deepEqual(f.db.prepare("SELECT * FROM team_public_run_sources").all(), sourceBefore); assert.equal(f.writes, writes);
  const input = { requestId: "resume-request", nativeTurnId: "resume-native", clientTurnId: "resume-client", inputRaw: '[ {"type":"text","text":"explicit resume"} ]' };
  const consumer = opened.workspace.store.preparePublicRunConsumer(f.identity, input);
  assert.deepEqual(opened.workspace.store.preparePublicRunConsumer(f.identity, input), consumer);
  assert.equal(consumer.runId, runId); assert.equal(consumer.sourceIdentity.clientTurnId, "business-turn");
  assert.throws(() => opened.workspace.store.preparePublicRunConsumer(f.identity, { ...input, inputRaw: "[]" }), /consumer_identity_conflict/);
  assert.throws(() => opened.workspace.store.preparePublicRunConsumer(f.identity, { ...input, clientTurnId: "business-turn" }), /consumer_identity_conflict/);
  assert.deepEqual(f.db.prepare("SELECT * FROM team_public_run_sources").all(), sourceBefore);
  f.reopen(); const again = f.attach();
  assert.deepEqual(again.workspace.store.preparePublicRunConsumer(f.identity, input), consumer);
  assert.equal(f.db.prepare("SELECT COUNT(*) AS n FROM team_public_run_consumers").get()!.n, 1);
});

test("source discovery is a SELECT-only read and rejects ambiguous original runs", t => {
  const f = fixture(t); f.reopen();
  const readonly = new DatabaseSync(f.path.databasePath, { readOnly: true });
  try { assert.equal(TeamContextStore.originalRunResumeSource(readonly as unknown as TeamSqliteDatabase, f.workspace.store.registration,
    f.identity.clientInstanceId, "thread")?.runId, runId); } finally { readonly.close(); }
  f.db.prepare(`INSERT INTO team_public_run_sources SELECT 'another-turn',thread_id,team_id,identity_json,native_baseline_raw,
    initial_history_raw,input_raw,?,initial_context_key,completed_json FROM team_public_run_sources WHERE client_turn_id=?`).run("5".repeat(32), f.identity.clientTurnId);
  assert.throws(() => f.registry.originalRunResumeTarget(f.physical, "thread", undefined, () => {}), /source_ambiguous/);
  assert.equal(f.registry.originalRunResumeTarget(f.physical, "thread", runId, () => {})?.runId, runId);
  assert.equal(f.registry.originalRunResumeTarget(f.physical, "other-thread", runId, () => {}), undefined);
});

test("original ACK coordination retries retain the original identity, first attempt and capped due across process changes", t => {
  const f = fixture(t); f.reopen(); const first = f.attach(), store = first.workspace.store;
  assert.equal(store.originalAckCoordination(f.identity, commitId), undefined);
  assert.throws(() => store.confirmOriginalAckCoordination(f.identity, commitId), /unclaimed/);
  assert.equal(store.claimOriginalAckCoordination(f.identity, commitId, 1000), true);
  assert.deepEqual(store.originalAckCoordination(f.identity, commitId), { state: "unknown", attemptCount: 1, firstAttemptAt: 1000, nextCheckAt: 6000, protocolConflict: false });
  assert.equal(store.claimOriginalAckCoordination(f.identity, commitId, 5999), false);
  f.reopen(); const second = f.attach().workspace.store;
  assert.equal(second.originalAckCoordination(f.identity, commitId)?.state, "unknown");
  assert.equal(second.claimOriginalAckCoordination(f.identity, commitId, 5999), false);
  assert.equal(second.claimOriginalAckCoordination(f.identity, commitId, 6000), true);
  assert.deepEqual(second.originalAckCoordination(f.identity, commitId), { state: "unknown", attemptCount: 2, firstAttemptAt: 1000, nextCheckAt: 16000, protocolConflict: false });
  for (let i = 0; i < 20; i++) { const before = second.originalAckCoordination(f.identity, commitId)!;
    assert.equal(second.claimOriginalAckCoordination(f.identity, commitId, before.nextCheckAt), true);
    const after = second.originalAckCoordination(f.identity, commitId)!;
    assert.equal(after.firstAttemptAt, 1000); assert.ok(after.nextCheckAt - before.nextCheckAt <= 3600000);
  }
  second.confirmOriginalAckCoordination(f.identity, commitId);
  assert.equal(second.originalAckCoordination(f.identity, commitId)?.state, "confirmed");
  assert.equal(second.claimOriginalAckCoordination(f.identity, commitId), false);
  assert.throws(() => second.claimOriginalAckCoordination(f.identity, "unknown-commit"), /unproven/);
  f.db.prepare("UPDATE team_original_ack_coordination SET body_raw='{}'").run();
  assert.throws(() => second.originalAckCoordination(f.identity, commitId), /conflict/);
});

test("original ACK coordination failure observations persist sanitized causes and deterministic rejections never resend", t => {
  const f = fixture(t); f.reopen(); let store = f.attach().workspace.store;
  assert.equal(store.claimOriginalAckCoordination(f.identity, commitId, 1000), true);
  store.failOriginalAckCoordination(f.identity, commitId, { status: 503, code: "backend_unavailable" }, 2000);
  assert.deepEqual(store.originalAckCoordination(f.identity, commitId)?.lastFailure,
    { status: 503, code: "backend_unavailable", at: 2000, attemptCount: 1 });
  store.failOriginalAckCoordination(f.identity, commitId, { code: "https://private.example/token?secret=value" }, 2001);
  assert.equal(store.originalAckCoordination(f.identity, commitId)?.lastFailure?.code, "transport_unconfirmed");
  assert.equal(store.claimOriginalAckCoordination(f.identity, commitId, 6000), true);
  store.failOriginalAckCoordination(f.identity, commitId, { status: 422, code: "team_design_document_invalid" }, 6001);
  f.reopen(); store = f.attach().workspace.store;
  const saved = store.originalAckCoordination(f.identity, commitId)!;
  assert.equal(saved.protocolConflict, true); assert.equal(saved.attemptCount, 2); assert.equal(saved.firstAttemptAt, 1000);
  assert.equal(saved.lastFailure?.status, 422);
  assert.equal(store.claimOriginalAckCoordination(f.identity, commitId, saved.nextCheckAt), false);
  const deferred = store.originalAckCoordination(f.identity, commitId)!;
  assert.equal(deferred.attemptCount, 2); assert.equal(deferred.firstAttemptAt, 1000);
  assert.equal(deferred.nextCheckAt - saved.nextCheckAt, 3600000);
  assert.equal(f.db.prepare("SELECT COUNT(*) AS n FROM team_original_ack_coordination_failures").get()!.n, 3);
  assert.equal(store.claimOriginalAckCoordination(f.identity, commitId, deferred.nextCheckAt), false);
});

for (const mode of ["active-owner", "owner", "execution", "lease-proof", "workspace-epoch", "source-client", "wrong-team", "wrong-run",
  "ack-pending", "ack-stopped", "revoked", "unknown-operation", "unknown-role", "authority-changed", "file-changed"] as const)
test("original execution cannot replace unresolved or mismatched ownership: " + mode, t => {
  const f = fixture(t);
  if (mode === "active-owner") {
    const other = new TeamPublicWorkspaceRegistry(f.options);
    try { assert.throws(() => other.openForOriginalRunResume(f.physical, f.target, () => {}), { code: "team_workspace_occupied" }); }
    finally { other.close(); }
    f.workspace.assertWriteOwnership(); return;
  }
  if (mode === "ack-stopped") f.journal.stop(runId, "cancel");
  if (mode === "revoked") f.workspace.store.freezeAuth("7", "authorization-changed");
  if (mode === "ack-pending") {
    const checkpoint = JSON.parse(String(f.db.prepare("SELECT state_json FROM team_handoff_ack_recovery").get()!.state_json)); checkpoint.state = "pending";
    f.db.prepare("UPDATE team_handoff_ack_recovery SET state_json=?").run(JSON.stringify(checkpoint));
  }
  if (mode === "unknown-operation") f.db.prepare("INSERT INTO team_operations VALUES('unknown-op','digest','business-turn','{}','unknown',NULL,0)").run();
  if (mode === "unknown-role") {
    const r = f.workspace.store.registration;
    const attempts = new TeamRoleAttemptStore(f.db as unknown as TeamSqliteDatabase, { accountScope: r.accountScope, authGeneration: 7,
      workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch, physicalWorkspaceId: r.physical.physicalId, projectKey: r.projectKey,
      clientInstanceId: f.identity.clientInstanceId }, { restore() { assert.fail("no grant restoration during stopped-fact proof"); } });
    const bundle = { ready: true, run_id: runId, task_id: "task", role_snapshot: { effective_model: "model", reasoning_effort: "high" }, remaining_model_steps: 3 };
    const attempt = attempts.begin({ runId, taskId: "task", runVersion: 1, workerEpoch: 1, role: "implementer", historyRaw,
      bundleRaw: JSON.stringify({ ...bundle, bundle_digest: teamBytesDigest(canonicalJSON(bundle)) }) }).attempt;
    attempts.markUnknown(attempt.id);
  }
  f.reopen();
  if (mode === "owner") f.locks.prepare("UPDATE team_physical_locks SET owner_hash=?").run("b".repeat(64));
  if (mode === "execution") f.locks.prepare("UPDATE team_physical_locks SET execution_hash=?").run(teamBytesDigest("different"));
  if (mode === "lease-proof") f.locks.prepare("DELETE FROM team_physical_controller_proof").run();
  if (mode === "workspace-epoch") f.db.prepare("UPDATE team_workspace SET workspace_epoch='different'").run();
  if (mode === "source-client") { const identity = { ...f.identity, clientInstanceId: "another-client" };
    f.db.prepare("UPDATE team_public_run_sources SET identity_json=?").run(JSON.stringify(identity)); }
  if (mode === "file-changed") f.file.read = () => "externally edited";
  const before = f.locks.prepare("SELECT * FROM team_physical_locks").all(), source = f.db.prepare("SELECT * FROM team_public_run_sources").all(), writes = f.writes;
  const target = { ...f.target, ...(mode === "wrong-team" ? { teamId: "2" } : {}), ...(mode === "wrong-run" ? { runId: "9".repeat(32) } : {}) };
  assert.throws(() => f.registry.openForOriginalRunResume(f.physical, target, () => { if (mode === "authority-changed") throw Error("authority changed"); }));
  assert.deepEqual(f.locks.prepare("SELECT * FROM team_physical_locks").all(), before);
  assert.deepEqual(f.db.prepare("SELECT * FROM team_public_run_sources").all(), source); assert.equal(f.writes, writes);
});

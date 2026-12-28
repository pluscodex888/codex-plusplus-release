import assert from "node:assert/strict";
import test from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { prepareTeamDecompositionBaseline } from "../src/team/team-decomposition-baseline";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { WindowsNativeTeamHandoffFile } from "../src/team/team-native-handoff-file";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

// Only transport/candidate production are fixtures. The complete original
// blueprint crosses production session/context/SQLite/Windows TxF CAS unchanged.
// This does not certify server dispatch, independent semantic review or a model.
test("Windows native CAS preserves full blueprint and batch progress across reopen without completing project", { timeout: 30000 }, async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "decomposition-progress-")), project = join(root, "project"); mkdirSync(project);
  t.diagnostic("Retained native fixture: " + root);
  const worker = process.env.TEAM_NATIVE_WORKER!; assert.ok(worker);
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64), runId = "1".repeat(32), projectId = "2".repeat(32);
  const fixture = JSON.parse(readFileSync(new URL("./fixtures/team-decomposition-prepare-v1.json", import.meta.url), "utf8"))[0].request;
  fixture.candidate.project_id = projectId;
  fixture.candidate.tasks = Array.from({ length: 35 }, (_, i) => ({ ...fixture.candidate.tasks[0], task_id: "task-" + (i + 1),
    dependencies: i ? ["task-" + i] : [], acceptance_ids: ["accept-" + (i + 1)] }));
  const baseline = prepareTeamDecompositionBaseline(fixture, projectId).decomposition_baseline as any;
  const baselineRaw = JSON.stringify(baseline), calls: Array<{ action: string; body: any }> = [];
  const evidence: Record<string, unknown> = { fixtureRoot: root, worker, paidCalls: 0, cleanup: false,
    scope: "actual Windows worker CAS, SQLite reopen and production public session; local candidate/control fixture; no server or CLI/model acceptance", calls };
  const options = { localAppData: root, accountScope, openDatabase: (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: (reg: any, check: () => void) => new WindowsNativeTeamHandoffFile(worker, root, accountScope, reg.workspaceId, reg.physical, check) };
  let registry = new TeamPublicWorkspaceRegistry(options), workspace = registry.open(physical, "batch-1", () => {});
  t.after(() => { registry.close(); writeFileSync(join(root, "result.json"), JSON.stringify(evidence, null, 2) + "\n"); });
  const registration = workspace.store.registration, clientId = workspace.clientInstanceId;
  const rolloutPath = join(root, "rollout.jsonl");
  writeFileSync(rolloutPath, JSON.stringify({ type: "session_meta", payload: { id: "progress-thread" } }) + "\n"
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const binding = { ownerScope: { accountScope, generation: 1, owner: { authority: "https://fixture.invalid/v1", answerUserId: "fixture-answer", relayUserId: "1" } }, threadId: "progress-thread", nativeTurnId: "native-turn", clientTurnId: "progress-turn",
    requestId: "fixture-rpc", model: "team:1", input: [{ type: "text", text: "Continue the original blueprint." }], physical, rolloutPath } as PublicTeamBinding;
  let revision = 0, receiptId = "", contextDigest = "", version = 2, candidate: any, expectedProgress: any, pending = false, initialReceipt: any;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const raw = request.body ? Buffer.from(request.body).toString("utf8") : "", body = raw ? JSON.parse(raw) : {};
    calls.push({ action: request.action, body }); let data: any = {};
    if (request.action === "project_adopt" || request.action === "project_context") {
      const parsed = validateTeamContext(raw, request.action === "project_adopt" ? "adopt" : "submit");
      if (revision) {
        assert.equal(parsed.envelope.base_context_receipt_id, receiptId); assert.equal(parsed.envelope.base_digest, contextDigest);
        assert.equal(workspace.file.read(), candidate.content); assert.equal(workspace.file.inspectCommit(candidate.commit_id), "durably_applied");
        const handoff = JSON.parse(body.handoff.content);
        assert.equal(JSON.stringify(handoff.decomposition_baseline), baselineRaw); assert.deepEqual(handoff.decomposition_progress, expectedProgress);
      }
      revision++; receiptId = String(revision + 5).repeat(32); contextDigest = parsed.digest;
      data = { project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId, context_revision: revision,
        digest: contextDigest, workspace_epoch: registration.workspaceEpoch, history_bytes: 2 };
      if (revision === 1) initialReceipt = structuredClone(data);
    } else if (request.action === "run_get") data = { id: runId, project_id: projectId, session_id: binding.threadId, client_instance_id: clientId,
      workspace_id: registration.workspaceId, workspace_epoch: registration.workspaceEpoch, state: "running", version, tasks: [], handoffs: pending ? [candidate] : [] };
    else if (request.action === "handoff_ack") {
      assert.equal(request.candidateId, candidate.id); assert.equal(body.commit_id, candidate.commit_id);
      assert.equal(body.context_receipt_id, receiptId); assert.equal(workspace.file.inspectCommit(candidate.commit_id), "durably_applied");
      assert.deepEqual(JSON.parse(workspace.file.read()!).decomposition_progress, expectedProgress); pending = false;
    } else assert.fail("unexpected control or model execution: " + request.action);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const makeSession = () => new TeamPublicRunSession({ binding, workspace, transport, toolsCapabilities: { tools: [] },
    budget: { maxModelSteps: 1, maxCostQuota: 1 }, assertScope() {}, initialHistoryRaw: "[]",
    roleExecutor: { execute: async () => assert.fail("compatibility test must not execute a model") } });
  let session = makeSession(), prepared = session.prepare();
  await transport.teamControl(prepared.context); prepared.acceptReceipt!(initialReceipt); prepared.startBody(initialReceipt); prepared.runAccepted!({ run_id: runId });
  const propose = (remainingIds: string[]) => {
    const previousRaw = workspace.file.read()!, previous = JSON.parse(previousRaw), id = String(version + 1).repeat(32), commitId = String(version + 3).repeat(32);
    expectedProgress = { source_task_id: "b".repeat(32), blueprint_id: baseline.blueprint_id, blueprint_revision: baseline.revision,
      blueprint_digest: baseline.digest, plan_version: version, total_tasks: 35, remaining_tasks: remainingIds.length,
      remaining_digest: teamBytesDigest(JSON.stringify(remainingIds)), coordinator_role: "assistant",
      next_action: remainingIds.length ? "continue_original_blueprint" : "whole_project_acceptance", project_complete: false };
    const next = { ...previous, revision: previous.revision + 1, last_commit_id: commitId, parent_digest: previous.payload_digest,
      decomposition_baseline: baseline, decomposition_progress: expectedProgress }; delete next.payload_digest;
    const content = JSON.stringify({ ...next, payload_digest: teamHandoffDigest(JSON.stringify(next)) });
    candidate = { id, kind: "plan", run_version: version, base_receipt_id: receiptId, base_file_digest: teamBytesDigest(previousRaw), commit_id: commitId,
      content, file_digest: teamBytesDigest(content), payload_digest: teamHandoffDigest(content) }; pending = true;
  };
  propose(baseline.tasks.slice(1).map((task: any) => task.task_id));
  await session.advance(runId, new AbortController().signal);
  assert.equal(pending, false); assert.equal(workspace.store.pendingOutbox().length, 0);
  const first = structuredClone(candidate), firstProgress = structuredClone(expectedProgress);
  assert.equal(workspace.store.handoffIntent(first.commit_id)?.state, "committed");
  workspace.close(true); registry.close(); registry = new TeamPublicWorkspaceRegistry(options);
  workspace = registry.open(physical, "batch-2", () => {}, true);
  assert.equal(workspace.clientInstanceId, clientId); assert.equal(workspace.store.registration.workspaceId, registration.workspaceId);
  assert.equal(workspace.file.read(), first.content); assert.equal(workspace.file.inspectCommit(first.commit_id), "durably_applied");
  assert.equal(workspace.store.handoffIntent(first.commit_id)?.state, "committed");
  assert.equal(JSON.stringify(JSON.parse(workspace.file.read()!).decomposition_baseline), baselineRaw);
  assert.deepEqual(JSON.parse(workspace.file.read()!).decomposition_progress, firstProgress);
  assert.equal(workspace.store.acceptedContext("handoff:" + first.commit_id)!.receipt.context_receipt_id, receiptId);
  session = makeSession(); prepared = session.prepare(); prepared.acceptReceipt!(initialReceipt); prepared.startBody(initialReceipt); prepared.runAccepted!({ run_id: runId });
  version++; propose([]);
  const goodContent = candidate.content, before = workspace.file.read(), beforeCalls = calls.length;
  candidate.content = goodContent.replace('"remaining_tasks":0', '"remaining_tasks":1');
  await assert.rejects(session.advance(runId, new AbortController().signal), { code: "team_context_invalid" });
  assert.equal(workspace.file.read(), before); assert.deepEqual(calls.slice(beforeCalls).map(c => c.action), ["run_get"]);
  candidate.content = goodContent;
  await session.advance(runId, new AbortController().signal);
  assert.equal(pending, false); assert.equal(revision, 3); assert.equal(workspace.store.pendingOutbox().length, 0);
  const finalRaw = readFileSync(join(project, ".aiopentool", "HANDOFF.json"), "utf8"), final = JSON.parse(finalRaw);
  assert.equal(finalRaw, candidate.content); assert.equal(JSON.stringify(final.decomposition_baseline), baselineRaw);
  assert.equal(final.decomposition_baseline.tasks.length, 35); assert.equal(final.decomposition_baseline.state, "candidate");
  assert.deepEqual(final.decomposition_progress, expectedProgress); assert.equal(final.project_outcome, undefined);
  assert.equal(prepared.projectEvents!(runId, []).terminal, false); assert.equal(calls.filter(c => c.action === "handoff_ack").length, 2);
  evidence.finalHandoff = final; evidence.firstProgress = firstProgress; evidence.passed = true;
  evidence.assertions = ["35-task blueprint is never trimmed", "native CAS precedes exact context ACK", "SQLite/native proof survives reopen",
    "stale progress digest rejects before write or ACK", "remaining-zero stays project_complete=false", "no semantic approval or model execution"];
  workspace.close(true);
});

import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { TeamPublicRunSession, type TeamPublicRunSessionOptions } from "../src/team/team-public-run-session";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "../src/team/public-team-turn-adapter";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamHandoffDigest, teamBytesDigest, validateTeamContext } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import { TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL, type TeamControlRequest, type TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamDispatchTransport } from "../src/team/team-dispatch-protocol";
import { appendPreCreateRepairSuccessor } from "./team-precreate-repair-fixture";
import { TEAM_FLOW_CHECK_LANE } from "../src/team/team-flow-runtime";

for (const enabled of [true, false]) test("resident lane recovery retains frozen capability: " + enabled, async t => {
  const f = await fixture(t, false, enabled), prior = f.options.transport;
  let polls = 0, forwards = 0;
  f.options.flowForward = async () => { forwards++; assert.fail("no model without a server job/grant"); };
  f.options.transport = { ...prior, teamControl: async (request, signal) => {
    if (request.action !== "run_flow_checks_get") return prior.teamControl(request, signal);
    polls++;
    const r = f.options.workspace.store.registration;
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: {
      schema: "team-flow-check/v1", run_id: f.runId, items: [],
      run: { id: f.runId, project_id: f.source.projectId, session_id: f.options.binding.threadId,
        client_instance_id: f.options.workspace.clientInstanceId, workspace_id: r.workspaceId,
        workspace_epoch: r.workspaceEpoch, version: 1, worker_epoch: 1, state: "running" },
    } })) };
  } };
  const session = new TeamPublicRunSession(f.options), prepared = session.prepareAcceptedRun();
  assert.equal(polls, 0, "preparation/certification must not run background work");
  const canceled = new AbortController(); canceled.abort();
  assert.throws(() => prepared.start!(f.runId, canceled.signal));
  assert.equal(polls, 0);
  assert.throws(() => prepared.start!("9".repeat(32), new AbortController().signal));
  assert.equal(polls, 0);
  try {
    const signal = new AbortController().signal;
    prepared.start!(f.runId, signal); prepared.start!(f.runId, signal);
    await new Promise<void>(resolve => setImmediate(resolve));
    assert.equal(polls, enabled ? 1 : 0, "one consumer only; old contexts cannot acquire a lane");
    assert.equal(forwards, 0);
    assert.equal(f.counts().roleExecutions, 0);
    assert.equal(f.counts().dispatches, 0);
  } finally { await prepared.close?.(); }
});

async function fixture(t: TestContext, reportCorrection = false, flowLane = false) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-accepted-run-")), project = join(root, "project"); mkdirSync(project);
  t.diagnostic("Retained accepted-run fixture: " + root);
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64), scope = { accountScope, generation: 7 } as TeamOwnerScopeSnapshot;
  const runId = "1".repeat(32), projectId = "2".repeat(32), candidateId = "3".repeat(32), commitId = "4".repeat(32);
  let raw: string | null = null; const proofs = new Set<string>();
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: true, read: () => raw,
    createIfAbsent(id, next) { if (raw !== null) return "conflict"; raw = next; proofs.add(id); return "applied"; },
    compareAndReplace({ commitId, expectedRaw, candidateRaw }) { if (raw !== expectedRaw) return "conflict"; raw = candidateRaw; proofs.add(commitId); return "applied"; },
    inspectCommit: id => proofs.has(id) ? "durably_applied" : "not_started" };
  const registryOptions = { localAppData: root, accountScope, openDatabase: (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => file, createHandoffRecoveryFile: () => file };
  let registry = new TeamPublicWorkspaceRegistry(registryOptions);
  t.after(() => { registry.close(); }); // Preserve isolated state for failure review.
  const workspace = registry.open(physical, "business-turn", () => {}, false, "thread"), r = workspace.store.registration;
  const binding: PublicTeamBinding = { requestId: "rpc", threadId: "thread", nativeTurnId: "original-native-turn", clientTurnId: "business-turn",
    model: "team:1", input: [{ type: "text", text: "original task" }], ownerScope: scope, physical, rolloutPath: join(root, "rollout.jsonl") };
  writeFileSync(binding.rolloutPath, JSON.stringify({ type: "session_meta", payload: { id: "thread" } }) + "\n"
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: binding.nativeTurnId } }) + "\n");
  const budget = { maxModelSteps: 12, maxCostQuota: 50000, policyVersion: "b".repeat(64) };
  let revision = 0, receiptId = "", cold = false, generation = "7", accepted = false, state = "running";
  let candidate: Record<string, unknown>, changeRun: (run: Record<string, unknown>) => void = () => {};
  let afterGet: () => void = () => {}, reconcileStatus = 200, gets = 0, reconciles = 0, roleExecutions = 0, dispatches = 0;
  const calls: TeamControlRequest[] = [];
  const receipt = (body: Uint8Array, action: "project_adopt" | "project_context") => {
    const parsed = validateTeamContext(Buffer.from(body).toString(), action === "project_adopt" ? "adopt" : "submit");
    receiptId = String(++revision + 5).repeat(32);
    return { project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId, context_revision: revision,
      digest: parsed.digest, workspace_epoch: r.workspaceEpoch, history_bytes: 2 };
  };
  const transport: TeamControlTransport & TeamDispatchTransport = {
    teamContextCapabilities: async () => ["team-context/v1"],
    teamDispatch: async () => { dispatches++; assert.fail("a completed task cannot request another grant"); },
    teamControl: async request => {
      calls.push(request); let data: unknown = {};
      if (request.action === "project_context") { assert.equal(cold, false); data = receipt(request.body!, "project_context"); }
      else if (request.action === "handoff_ack") { assert.equal(cold, false); accepted = true; }
      else if (request.action === "run_get") {
        gets++;
        const run: Record<string, unknown> = { id: runId, project_id: projectId, session_id: "thread", client_instance_id: workspace.clientInstanceId,
          workspace_id: r.workspaceId, workspace_epoch: r.workspaceEpoch, version: 1, worker_epoch: 1, state,
          budget: { max_model_steps: 12, max_cost_quota: 50000, started_model_steps: 1, settled_quota: 10 },
          tasks: [{ id: "5".repeat(32), role_key: "implementer", state: "completed" }],
          handoffs: [{ ...candidate, ...(accepted ? { state: "accepted", committed_receipt_id: receiptId } : {}) }] };
        if (cold) { changeRun(run); afterGet(); } data = run;
      } else if (request.action === "run_reconcile") {
        reconciles++; assert.equal(cold, true); assert.equal(request.runId, runId);
        assert.deepEqual(JSON.parse(Buffer.from(request.body!).toString()), { client_instance_id: workspace.clientInstanceId });
        if (reconcileStatus !== 200) return { status: reconcileStatus, body: Buffer.from("<html>forbidden</html>") };
        state = "completed";
      } else if (request.action === "run_events") {
        assert.equal(request.runId, runId); data = { events: [], cursor: Number(request.afterSequence) };
      } else if (request.action === "run_cancel") state = "canceled";
      else assert.fail("existing run must not admit new input or start another run: " + request.action);
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
    },
  };
  const baseOptions: TeamPublicRunSessionOptions = { binding, workspace, transport, toolsCapabilities: { tools: [], ...(flowLane ? { flow_check_lane: TEAM_FLOW_CHECK_LANE } : {}) }, budget,
    initialHistoryRaw: "[]", assertScope() {}, authGeneration: () => generation,
    roleExecutor: { execute: async () => { roleExecutions++; assert.fail("completed model/tool replay"); } } };
  const original = new TeamPublicRunSession(baseOptions), prepared = original.prepare();
  const initialReceipt = receipt(prepared.context.body!, "project_adopt"); prepared.acceptReceipt?.(initialReceipt);
  const startBody = Buffer.from(prepared.startBody(initialReceipt)).toString(); prepared.runAccepted?.({ run_id: runId });
  const before = JSON.parse(raw!), next = { ...before, revision: 1, last_commit_id: commitId, parent_digest: before.payload_digest };
  delete next.payload_digest;
  const content = JSON.stringify({ ...next, payload_digest: teamHandoffDigest(JSON.stringify(next)) });
  candidate = { id: candidateId, kind: reportCorrection ? "plan" : "role_result", run_version: 1, base_receipt_id: receiptId, base_file_digest: teamBytesDigest(raw!),
    commit_id: commitId, content, file_digest: teamBytesDigest(content), payload_digest: teamHandoffDigest(content) };
  await original.advance(runId, new AbortController().signal);
  workspace.store.savePublicRunHistory(runId, "thread", '[{"role":"assistant","content":"completed role retained"}]');
  const oldAck = workspace.store.handoffAckRecoveryJournal(workspace.clientInstanceId, "thread").get(commitId)!;
  assert.equal(oldAck.state, "acked");
  let attached;
  if (reportCorrection) attached = { workspace, source: registry.originalRunResumeTarget(physical, "thread", runId, () => {})!, ackCommitId: commitId };
  else { await prepared.close?.(); registry.close(); registry = new TeamPublicWorkspaceRegistry(registryOptions);
    attached = registry.openForOriginalRunResume(physical, { threadId: "thread", runId, teamId: "1" }, () => {}); }
  assert.equal(attached.ackCommitId, commitId); assert.equal(attached.source.startBodyRaw, startBody);
  cold = true; calls.length = 0; gets = 0;
  const options: TeamPublicRunSessionOptions = { ...baseOptions, workspace: attached.workspace,
    acceptedRun: { source: attached.source, reconcileAfterAck: { commitId }, consumptionClientTurnId: "new-consumer-turn",
      ...(reportCorrection ? { reportCorrectionAttemptId: "original-attempt" } : {}) } };
  return { options, scope, calls, runId, commitId, oldAck, source: attached.source,
    setState(value: string) { state = value; }, setGeneration(value: string) { generation = value; },
    changeRun(value: typeof changeRun) { changeRun = value; }, afterGet(value: typeof afterGet) { afterGet = value; },
    setReconcileStatus(value: number) { reconcileStatus = value; },
    counts: () => ({ gets, reconciles, roleExecutions, dispatches }),
  };
}


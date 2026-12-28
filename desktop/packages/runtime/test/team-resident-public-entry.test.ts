import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { TeamPublicBindingRegistry, type PublicTeamBinding } from "../src/team/team-public-binding";
import { TeamPublicWorkspaceRegistry, readTeamVisualDecisionProject, type InitialTeamHandoffFile, type PublicTeamWorkspace } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { PreparedPublicTeamTurn, AnyPreparedPublicTeamTurn } from "../src/team/public-team-turn-adapter";
import { TeamNativeSideCoordinator } from "../src/team/team-native-side-coordinator";
import { committedTeamSideHistory, TEAM_SIDE_CONTEXT_NOTE, type CommittedTeamSidePair } from "../src/team/team-side-context-history";
import { createPrivateKey } from "node:crypto";
import { existingTeamCommandRuntimeIdentity } from "../src/team/team-command-runtime-proof";
import { provideWindowsTeamCommandRuntime, type TeamCommandRuntimeExecutionTarget } from "../src/team/team-command-runtime-provider";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { syncBuiltinESMExports } from "node:module";
import { TeamFlowObservationController } from "../src/preload/team-flow-observation-controller";
import { readTeamFlowObservations } from "../src/team/team-flow-observation-read";
import { assertTeamCommandTestCapability, prepareTeamCommandTestCapability, TEAM_COMMAND_TEST_TOOL, type TeamCommandTestCapability, type TeamCommandTestLocalScope } from "../src/team/team-command-test-capability";
import { TeamCommandRuntimeRegistrationJournal } from "../src/team/team-command-runtime-registration";
import { TEAM_COMMAND_TEST_BUDGET } from "../src/team/team-command-test-contract";
import { teamOwnedToolsForWorker, TEAM_OWNED_VERIFIED_TOOLS } from "../src/team/team-owned-tools";
import type { TeamFlowObservationsPage } from "../src/team/team-flow-observation-contract";
import { TEAM_FLOW_CHECK_LANE } from "../src/team/team-flow-runtime";

test("resident lane is advertised only for new authorized primary contexts, without starting work", async t => {
  const f = fixture(t), primary = await f.parent();
  try {
    assert.deepEqual(JSON.parse(Buffer.from(primary.context.body!).toString()).tools_capabilities.flow_check_lane, TEAM_FLOW_CHECK_LANE);
    const { runId } = await f.begin(primary);
    assert.equal(f.calls.filter(c => c.action === "run_flow_checks_get").length, 0);
    const side = await f.side(runId, "resident-side", "supplement only");
    try {
      assert.notEqual(side.kind, "acceptedRun");
      if (side.kind === "acceptedRun") throw Error("unexpected accepted side");
      assert.equal(JSON.parse(Buffer.from(side.context.body!).toString()).tools_capabilities.flow_check_lane, undefined);
    } finally { await side.close?.(); }
  } finally { await primary.close?.(); }
});

test("resident lane is absent when host has no authorization generation", async t => {
  const f = fixture(t); f.runtimePorts.authGeneration = undefined;
  const primary = await f.parent();
  try { assert.equal(JSON.parse(Buffer.from(primary.context.body!).toString()).tools_capabilities.flow_check_lane, undefined); }
  finally { await primary.close?.(); }
});

test("resident lane starts on the new task lifecycle and never invents server jobs", async t => {
  const f = fixture(t); let polls = 0;
  f.runtimePorts.transport = () => ({ ...f.transport, teamControl: async (request, signal) => {
    if (request.action !== "run_flow_checks_get") return f.transport.teamControl(request, signal);
    polls++;
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: {
      schema: "team-flow-check/v1", run_id: request.runId, run: f.runs.get(request.runId!), items: [],
    } })) };
  } });
  const primary = await f.parent();
  try {
    const { runId } = await f.begin(primary); assert.equal(polls, 0);
    f.complete(runId); // authoritative completed task has no work to manufacture
    primary.start!(runId, f.signal); primary.start!(runId, f.signal);
    await new Promise<void>(resolve => setImmediate(resolve));
    assert.equal(polls, 1);
    assert.equal(f.calls.filter(c => c.action === "run_start").length, 1);
  } finally { await primary.close?.(); }
});

function fixture(t: TestContext, account = "a") {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-side-runtime-")), project = join(root, "project"); mkdirSync(project);
  const physical = resolvePhysicalWorkspace(project), accountScope = account.repeat(64);
  const scope = { accountScope, generation: 1 } as TeamOwnerScopeSnapshot;
  let currentScope = scope, raw: string | null = null, fileAllowed = true, reads = 0;
  const commits = new Set<string>();
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: true,
    read: () => { assert.ok(fileAllowed, "side intake must not read the primary HANDOFF"); reads++; return raw; },
    createIfAbsent: (id, next) => { assert.ok(fileAllowed); if (raw !== null) return "conflict"; raw = next; commits.add(id); return "applied"; },
    compareAndReplace: ({ commitId, expectedRaw, candidateRaw }) => { assert.ok(fileAllowed); if (raw !== expectedRaw) return "conflict"; raw = candidateRaw; commits.add(commitId); return "applied"; },
    inspectCommit: id => { assert.ok(fileAllowed); return commits.has(id) ? "durably_applied" : "not_started"; } };
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const registries: TeamPublicWorkspaceRegistry[] = [];
  const registry = () => {
    const value = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope, openDatabase, createFile: () => file });
    registries.push(value); return value;
  };
  t.after(() => {
    for (const value of registries) value.close();
    assert.ok(root.startsWith(temp + "\\"));
    if (process.env.TEAM_TEST_RETAIN_TMP === "1") t.diagnostic("retained side runtime fixture=" + root);
    else rmSync(root, { recursive: true, force: true });
  });
  const rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "thread", cwd: project } }) + "\n"
    + '{"type":"response_item","payload":{"type":"message","role":"assistant","content":"previous public answer","opaque":1.0}}\n'
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const bridgeIdentity = {}, assertScope = (value: TeamOwnerScopeSnapshot) => { if (value !== currentScope) throw new Error("team_owner_scope_stale"); };
  const bindings = new TeamPublicBindingRegistry({ nativeHome: root,
    currentBridge: () => ({ identity: bridgeIdentity, scope: async () => currentScope, assertScope }), resolveRollout: async () => rollout });
  bindings.capture({ requestId: "native-request", threadId: "thread", model: "team:1", input: [{ type: "text", text: "Primary project goal" }] });
  bindings.acceptStarted("thread", "native-request", "native-turn");
  const projectId = "e".repeat(32), contexts = new Map<string, { raw: string; data: Record<string, unknown> }>();
  const branches = new Map<string, number>(), runs = new Map<string, Record<string, unknown>>(), starts = new Map<string, { body: string; accepted: Record<string, unknown> }>();
  const commandRegistrations = new Map<string, { raw: string; data: Record<string, unknown> }>();
  const calls: Array<{ action: string; runId?: string }> = []; let serial = 0;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    calls.push({ action: request.action, runId: request.runId });
    const body = request.body ? Buffer.from(request.body).toString() : "", value = body ? JSON.parse(body) : {};
    let data: Record<string, unknown>;
    if (request.action === "command_runtime_register") {
      assert.deepEqual(Object.keys(request).sort(), ["action", "body"]);
      const old = commandRegistrations.get(value.idempotency_key);
      if (old) { assert.equal(body, old.raw); data = old.data; }
      else { data = { schema: "team-command-runtime-registration/v1", registration_id: (++serial).toString(16).padStart(32, "0"),
        scope: value.scope, runtime: value.runtime, runner_profile: "node-json-function/v1", created_at_ms: Date.now(),
        valid_until_ms: value.proof_expires_at_ms, candidate_file_sha256: "c".repeat(64) };
        commandRegistrations.set(value.idempotency_key, { raw: body, data }); }
    } else if (request.action === "project_adopt" || request.action === "project_context") {
      const parsed = validateTeamContext(body, request.action === "project_adopt" ? "adopt" : "submit"), envelope = parsed.envelope;
      const key = String(envelope.idempotency_key), old = contexts.get(key);
      if (old) { assert.equal(body, old.raw); data = old.data; }
      else {
        const branch = String(envelope.branch_id), revision = (branches.get(branch) ?? 0) + 1;
        if (branch !== "native") { assert.equal(request.action, "project_context"); assert.equal(request.projectId, projectId); assert.equal(envelope.base_context_receipt_id, ""); }
        branches.set(branch, revision);
        const receiptId = (++serial).toString(16).padStart(32, "0");
        data = { project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId, context_revision: revision,
          digest: parsed.digest, workspace_epoch: envelope.workspace_epoch, history_bytes: Buffer.byteLength(parsed.originalHistoryJson) };
        contexts.set(key, { raw: body, data });
      }
    } else if (request.action === "run_start") {
      const old = starts.get(value.idempotency_key);
      if (old) { assert.equal(body, old.body); data = old.accepted; }
      else {
        const runId = (++serial).toString(16).padStart(32, "0");
        data = { run_id: runId };
        const envelope = JSON.parse(contexts.get(value.idempotency_key)?.raw ?? [...contexts.values()].find(entry => entry.data.context_receipt_id === value.context_receipt_id)!.raw);
        const run: Record<string, unknown> = { id: runId, project_id: projectId, session_id: "thread", client_instance_id: envelope.client_instance_id,
          workspace_id: envelope.workspace_id, workspace_epoch: envelope.workspace_epoch, state: "running", version: 1, worker_epoch: 1, tasks: [], handoffs: [] };
        if (value.parent_run_id) {
          assert.equal(value.workstream_protocol, "team-workstream/v1"); assert.ok(runs.has(value.parent_run_id));
          Object.assign(data, { parent_run_id: value.parent_run_id, workstream_id: runId, workstream_kind: "intake" });
          Object.assign(run, { parent_run_id: value.parent_run_id, workstream_id: runId, workstream_kind: "intake" });
        } else assert.equal(value.workstream_protocol, undefined);
        runs.set(runId, run); starts.set(value.idempotency_key, { body, accepted: data });
      }
    } else if (request.action === "run_get") data = runs.get(request.runId!)!;
    else if (request.action === "run_cancel") { runs.get(request.runId!)!.state = "cancel_requested"; data = {}; }
    else if (request.action === "handoff_ack") { runs.get(request.runId!)!.handoffs = []; data = {}; }
    else throw new Error("unexpected action " + request.action);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const runtimePorts: ConstructorParameters<typeof TeamPublicRuntime>[0] = { bindings, localAppData: root, openDatabase, createWorkspaceRegistry: registry,
    workerExecutable: () => "unused-worker", ownedExecutable: () => "unused-role", nodeExecutable: () => process.execPath,
    transport: () => transport, assertScope, authGeneration: () => String(currentScope.generation), forward: async () => { throw new Error("no model should execute in this fixture"); },
    readCapabilities: async () => ({ status: 200, body: JSON.stringify({ success: true, data: { execution_enabled: false, context_execution: { protocol: "team-context/v1", enabled: true },
      default_budget: { configured: true, source: "server_default", policy_version: "b".repeat(64), max_model_steps: 10, max_cost_quota: 100 } } }) }) };
  const runtime = new TeamPublicRuntime(runtimePorts);
  const signal = new AbortController().signal;
  const begin = async (prepared: AnyPreparedPublicTeamTurn, observer?: { onRunStartPrepared(raw: string): void; onRunAccepted(id: string): void }) => {
    assert.notEqual(prepared.kind,"acceptedRun");if(prepared.kind==="acceptedRun")throw Error("unexpected recovery in ordinary admission fixture");
    const receipt = JSON.parse(Buffer.from((await transport.teamControl(prepared.context)).body).toString()).data;
    prepared.acceptReceipt!(receipt);
    const startBody = prepared.startBody(receipt);
    observer?.onRunStartPrepared(Buffer.from(startBody).toString());
    const accepted = JSON.parse(Buffer.from((await transport.teamControl({ action: "run_start", body: startBody })).body).toString()).data;
    prepared.runAccepted!(accepted); observer?.onRunAccepted(accepted.run_id); return { runId: accepted.run_id as string, startBody: Buffer.from(startBody).toString() };
  };
  return { runtime, runtimePorts, root, rollout, bindings, transport, scope, physical, registry, runs, contexts, starts, calls, signal, begin, commandRegistrations,
    parent: () => runtime.prepare({ ownerScope: scope, request: { model: "team:1", parent_run_id: "untrusted-http-value" }, headers: { "x-codex-thread-id": "thread" }, rawBody: "{}", compact: false, signal }).then(prepared=>{
      assert.notEqual(prepared.kind,"acceptedRun");if(prepared.kind==="acceptedRun")throw Error("unexpected recovery in ordinary admission fixture");return prepared;
    }),
    side: (parentRunId: string, messageId: string, text = "Explain the separate report", sideSignal = signal) => runtime.prepareSideTurn({ ownerScope: currentScope, threadId: "thread", parentRunId, messageId, input: [{ type: "text", text }], signal: sideSignal }),
    guardFile: (allowed: boolean) => { fileAllowed = allowed; }, reads: () => reads,
    changeOwner: () => { currentScope = { ...scope, generation: 2 }; },
    complete: (runId: string) => { const run = runs.get(runId)!; Object.assign(run, { state: "completed", ...(run.parent_run_id ? {
      completion_scope: "turn", assistant_action: "respond", assistant_reply: "Actual separate answer", assistant_reply_digest: teamBytesDigest("Actual separate answer") } : {}) }); },
    advancePrimaryHandoff: async (prepared: PreparedPublicTeamTurn, runId: string) => {
      fileAllowed = true;
      const previous = JSON.parse(raw!), commitId = "d".repeat(32), next = { ...previous, revision: previous.revision + 1, last_commit_id: commitId, parent_digest: previous.payload_digest, project_outcome: { state: "running" } };
      delete next.payload_digest;
      const content = JSON.stringify({ ...next, payload_digest: teamHandoffDigest(JSON.stringify(next)) });
      const primary = [...contexts.values()].filter(value => JSON.parse(value.raw).branch_id === "native").at(-1)!;
      runs.get(runId)!.handoffs = [{ id: "c".repeat(32), kind: "role_result", run_version: 1, commit_id: commitId,
        base_receipt_id: primary.data.context_receipt_id, base_file_digest: teamBytesDigest(raw!), content, file_digest: teamBytesDigest(content), payload_digest: teamHandoffDigest(content) }];
      await prepared.beforeEvents!(runId, signal); fileAllowed = false;
    } };
}


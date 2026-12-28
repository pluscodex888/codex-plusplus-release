import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamRuntimeCapturePolicy, TeamNativeRuntimeCapture, teamRuntimeCaptureAvailable } from "../src/team/team-native-runtime-capture";
import { captureResult, TEAM_RUNTIME_CAPTURE_CAPABILITY } from "../src/team/team-runtime-capture-contract";
import { TeamContextStore } from "../src/team/team-context-store";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TeamOwnedToolDispatcher, type OwnedTeamToolCall } from "../src/team/team-owned-tool-dispatcher";
import { TeamOwnedTools } from "../src/team/team-owned-tools";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TEAM_CONTEXT_PROTOCOL, type TeamControlRequest } from "../src/team/team-control-protocol";

const worker = "D:/team-scratch/team-runtime-capture-integration-20261007/capture-worker.exe";
const ex = JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/runtime-candidate-collection-v1/examples.json"), "utf8"));
const descriptor = { schema: "team-visual-operation-begin/v1" as const, binding_digest: "4".repeat(64), begin_required: true as const };
const operationId = "e".repeat(32), startId = "f".repeat(32);
function frozen() {
  const b = JSON.parse(ex.binding_raw), result = { schema_version: 1, outcome: "delivered", summary: "Static resource delivery" };
  b.source.result_digest = teamBytesDigest(canonicalJSON(result));
  const candidateBody = canonicalJSON(b), candidateDigest = teamBytesDigest(candidateBody);
  const capture = { schema: "team-runtime-page-capture-binding/v1", authority: "delegated_plan", mode: "fixed_page", scope: b.scope,
    candidate_binding_sha256: candidateDigest, spec: b.spec, manifest: b.manifest };
  const body = canonicalJSON(capture), digest = teamBytesDigest(body), input = (prefix: string, raw: string) => {
    const sha = teamBytesDigest(raw); return { key: prefix + sha, source: b.spec_origin.input_ref, state: "loaded", version: sha, digest: sha, body: raw }; };
  const content: any = { ready: true, run_id: b.scope.run_id, task_id: b.scope.task_id, project_id: b.scope.project_id, workspace_epoch: b.scope.workspace_epoch,
    input_snapshot_id: b.scope.input_snapshot_id, role_snapshot: { role_key: b.scope.role_key, effective_model: "gpt-5.6-sol", reasoning_effort: "high" }, allowed_tools: ["capture_runtime_page"],
    inputs: [input("runtime_candidate_binding_", candidateBody), input("runtime_page_capture_binding_", body),
      ...[[b.spec, b.spec_origin], [b.manifest, b.manifest_origin]].map(([d, o]) => ({ key: o.input_key, source: o.input_ref, state: "loaded", body: d.body, digest: d.sha256, version: d.sha256 })),
      { key: "candidate_assets", source: b.source.input_ref, state: "loaded", body: "", digest: "", version: "" }],
    review_targets: b.source.access === "assigned_review" ? [{ task_id: b.source.task_id, role_key: b.source.role_key, submission_id: b.source.submission_id,
      result_digest: b.source.result_digest, result, acceptance_ids: [], evidence: [] }] : [] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) }, grant = { run_id: b.scope.run_id, task_id: b.scope.task_id, grant_id: "c".repeat(32),
    grant_token: "local-control-test-no-model", client_instance_id: b.scope.client_instance_id, model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest, visual_execution: descriptor };
  const context = { receipt: { context_receipt_id: b.scope.input_snapshot_id, digest: b.spec_origin.context_digest }, envelope: { constraints: [],
    file_context: [b.spec, b.manifest].map(d => ({ path: d.path, state: "loaded", body: d.body, digest: d.sha256 })),
    tools_capabilities: { tools: ["capture_runtime_page"], runtime_page_capture: TEAM_RUNTIME_CAPTURE_CAPABILITY,
      visual_operation_begin: { schema: "team-visual-operation-begin/v1", tools: ["write_file", "capture_runtime_page"] } } } };
  return { b, capture, body, candidateBody, digest, bundle, grant, context, args: { binding_digest: digest }, spec: JSON.parse(b.spec.body) };
}
function fixture(t: TestContext) {
  assert.match(resolve(process.env.TEMP!), /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(process.env.TEMP!, "capture-control-")), project = join(root, "project"); mkdirSync(project);
  const f = frozen();
  for (const file of [{ path: f.b.spec.path, bytes: Buffer.from(f.b.spec.body) }, { path: f.b.manifest.path, bytes: Buffer.from(f.b.manifest.body) },
    ...ex.fixture_files.map((r: any) => ({ path: r.path, bytes: Buffer.from(r.raw_hex, "hex") }))]) {
    const path = join(project, file.path); mkdirSync(dirname(path), { recursive: true }); writeFileSync(path, file.bytes);
  }
  for (const path of Object.values(f.spec.output)) mkdirSync(dirname(join(project, String(path))), { recursive: true });
  const physical = resolvePhysicalWorkspace(project), db = new DatabaseSync(join(root, "journal.sqlite"));
  const store = new TeamContextStore(db as unknown as TeamSqliteDatabase, { accountScope: "1".repeat(64), workspaceId: f.b.scope.workspace_id,
    workspaceEpoch: f.b.scope.workspace_epoch, projectKey: "capture-control", physical },
    { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => assert.fail("HANDOFF not involved"), inspectCommit: () => "not_started" });
  const authority: TeamToolAuthority = { ownerScope: "1".repeat(64), authGeneration: "scope-1", executionId: f.grant.run_id, workspaceEpoch: f.b.scope.workspace_epoch,
    grantId: f.grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false,
    allowedTools: ["capture_runtime_page"], allowedEffects: ["read", "write"], canonicalWriteRoots: [join(project, f.spec.output.png_path), join(project, f.spec.output.evidence_path)],
    allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const capturePolicy = new TeamRuntimeCapturePolicy(f.bundle, f.grant, f.b.scope, f.context), gate = new TeamPreToolGate(() => authority, store, () => {});
  const signal = new AbortController().signal, proofDirectory = join(root, "proofs");
  const tools = new TeamOwnedTools(project, () => authority, () => assert.fail("no generic shell"), signal, process.execPath, worker,
    op => gate.assertAuthorized(op), { physical, proofDirectory, capturePolicy, assertReplyBudget() {} });
  const requests: TeamControlRequest[] = [], behavior = { loseBegin: false, loseResult: false }, reply = (data: unknown) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
  let executions = 0;
  const transport = { teamContextCapabilities: async () => [TEAM_CONTEXT_PROTOCOL], teamControl: async (r: TeamControlRequest) => {
    requests.push({ ...r, body: r.body && Buffer.from(r.body) }); const body = r.body && JSON.parse(Buffer.from(r.body).toString());
    if (r.action === "operation_admit") return reply({ operation_key: body.operation_key, operation_id: operationId, state: "admitted", visual_execution: descriptor });
    if (r.action === "operation_begin") { assert.equal(body.binding_digest, descriptor.binding_digest); assert.notEqual(body.binding_digest, f.digest);
      if (behavior.loseBegin) throw Error("Begin ACK lost"); return reply({ operation_id: operationId, start_id: startId, started_at_ms: 1791000000000, may_execute: true }); }
    if (r.action === "operation_start_read") return reply({ operation_id: operationId, start_id: startId, started_at_ms: 1791000000000, state: "started", may_execute: false });
    assert.equal(r.action, "operation_result"); if (behavior.loseResult) throw Error("result ACK lost"); return reply({});
  } };
  const make = () => new TeamOwnedToolDispatcher({ grant: f.grant, transport, gate, visualStarts: store.visualOperationStartJournal(), signal,
    assertOwnerScope() {}, journal: store, toolAliases: { team_capture_runtime_page: "capture_runtime_page" }, operation: (call, key) => tools.operation(call, key),
    execute: async (call, execution) => { executions++; return tools.execute(call, execution); } });
  const call: OwnedTeamToolCall = { threadId: "capture-thread", turnId: "capture-turn", callId: "capture-call", tool: "team_capture_runtime_page", args: f.args };
  const key = teamBytesDigest(canonicalJSON([f.grant.run_id, f.grant.task_id, call.threadId, call.turnId, call.callId]));
  t.after(async () => { await tools.stopNativeFileBrokers(); db.close(); }); // Retain isolated scratch; no cleanup required for this task.
  return { ...f, root, project, physical, proofDirectory, db, store, authority, capturePolicy, requests, behavior, make, call, key, executions: () => executions };
}

test("capture policy freezes the original accepted candidate and requires the separate Begin capability", () => {
  const f = frozen(); assert.equal(new TeamRuntimeCapturePolicy(f.bundle, f.grant, f.b.scope, f.context).select(f.args).candidateBody, f.candidateBody);
  const bad = structuredClone(f.context); bad.envelope.tools_capabilities.visual_operation_begin.tools = ["write_file"];
  assert.throws(() => new TeamRuntimeCapturePolicy(f.bundle, f.grant, f.b.scope, bad));
  assert.throws(() => new TeamRuntimeCapturePolicy(f.bundle, { ...f.grant, visual_execution: undefined }, f.b.scope, f.context));
  assert.throws(() => new TeamRuntimeCapturePolicy(f.bundle, f.grant, f.b.scope, f.context).select({ ...f.args, url: "https://example.invalid/" }));
});
test("actual private Worker is wired through original policy/tools/dispatcher and remains unavailable", async t => {
  const f = fixture(t); assert.equal(teamRuntimeCaptureAvailable(worker), false);
  const result = await f.make().execute(f.call); assert.equal(result.success, false);
  assert.equal(JSON.parse(Buffer.from(f.requests.at(-1)!.body!).toString()).result.facts.reason_code, "browser_unavailable");
  assert.deepEqual(f.requests.map(r => r.action), ["operation_admit", "operation_begin", "operation_result"]); assert.equal(f.executions(), 1);
  assert.equal(existsSync(join(f.project, f.spec.output.png_path)), false); assert.equal(existsSync(join(f.project, f.spec.output.evidence_path)), false);
  assert.equal(f.store.visualOperationStartJournal().read(f.key)?.state, "dispatch_claimed");
  await assert.rejects(f.make().execute(f.call), /reconcil/); assert.equal(f.executions(), 1);
  const native = new TeamNativeRuntimeCapture(worker, f.physical, f.proofDirectory);
  const observation = native.reconcile(f.capturePolicy.select(f.args), f.key, { operation_id: operationId, grant_id: f.grant.grant_id,
    visual_binding_digest: descriptor.binding_digest, start_id: startId }, f.authority.canonicalWriteRoots, () => {});
  f.store.visualOperationStartJournal().observeCapturePublication(f.key, f.digest, observation);
  assert.equal(JSON.parse(f.store.visualOperationStartJournal().read(f.key)!.publication!.raw).state, "no_plan");
});
test("Begin ACK loss and missing second write path keep native invocation at zero", async t => {
  for (const scenario of ["begin", "scope"]) await t.test(scenario, async t => {
    const f = fixture(t); if (scenario === "begin") f.behavior.loseBegin = true; else f.authority.canonicalWriteRoots = [f.authority.canonicalWriteRoots[0]];
    await assert.rejects(f.make().execute(f.call)); assert.equal(f.executions(), 0);
    if (scenario === "begin") { const observed = await f.make().reconcileVisualOperation(f.call); assert.equal(observed.may_execute, false);
      await assert.rejects(f.make().execute(f.call), /reconcil/); assert.equal(f.executions(), 0); }
    else assert.equal(f.requests.length, 0);
  });
});
test("result ACK loss only resends the identical durable outbox; it never restarts native capture", async t => {
  const f = fixture(t); f.behavior.loseResult = true; await assert.rejects(f.make().execute(f.call), /ACK lost/);
  const before = f.store.pendingOutbox().find(r => r.kind === "tool_result")!; assert.ok(before);
  const firstBody = Buffer.from(f.requests.at(-1)!.body!); f.behavior.loseResult = false;
  await f.make().deliverResult(before.eventId, before.payload);
  assert.deepEqual(Buffer.from(f.requests.at(-1)!.body!), firstBody); assert.equal(f.executions(), 1); assert.equal(f.store.pendingOutbox().length, 0);
});
test("blocked capture accepts no fabricated environment or completed coverage", () => {
  const f = frozen(), execution = { operation_id: operationId, grant_id: f.grant.grant_id, visual_binding_digest: descriptor.binding_digest, start_id: startId };
  const result = { success: false, artifacts: [], facts: { schema: "team-runtime-page-capture/v1", binding_digest: f.digest, scope: f.b.scope, execution,
    environment: null, status: "blocked", reason_code: "browser_unavailable", screenshot: null, evidence: null,
    coverage: { capture: "not_run", layout: "not_run", contrast: "inconclusive", function: "not_run" } } };
  assert.doesNotThrow(() => captureResult(result, f.capture, f.digest, execution));
  assert.throws(() => captureResult({ ...result, facts: { ...result.facts, coverage: { ...result.facts.coverage, capture: "complete" } } }, f.capture, f.digest, execution));
});

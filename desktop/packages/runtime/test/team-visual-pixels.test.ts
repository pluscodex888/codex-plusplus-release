import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync, rmSync, rmdirSync, existsSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamNativeVisualPixels, TeamVisualPixelPolicy, TEAM_VISUAL_PIXEL_TOOL, teamVisualPixelsAvailable, teamVisualPixelCapabilities, teamVisualPixelScopeKeys } from "../src/team/team-native-visual-pixels";
import { pixelBinding, pixelJSON, pixelResult, pixelShape, TEAM_VISUAL_PIXEL_CAPABILITY } from "../src/team/team-visual-pixels-contract";
import { TeamOwnedTools, teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, TeamToolExecutionUnknown, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamContextStore } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

const worker = "D:/team-scratch/team-windows-visual-pixels-20261003/visual-pixels-worker.exe";
const oldWorker = "D:/team-scratch/team-windows-operation-begin-control-20261002/operation-begin-worker.exe";
const goldenRoot = resolve("packages/installer/assets/windows-multinode-proxy/testdata/visual-pixels");
const read = (name: string) => readFileSync(join(goldenRoot, name));
const example = () => JSON.parse(read("contract-example.json").toString());
const manifest = JSON.parse(read("manifest.json").toString());
function frozen(binding = example().binding) {
  const b = structuredClone(binding), body = canonicalJSON(b), digest = teamBytesDigest(body);
  const content: any = { ready: true, run_id: b.scope.run_id, task_id: b.scope.task_id, project_id: b.scope.project_id, workspace_epoch: b.scope.workspace_epoch,
    input_snapshot_id: b.scope.input_snapshot_id, role_snapshot: { role_key: b.scope.role_key, effective_model: "gpt-5.6-sol", reasoning_effort: "high" },
    inputs: [{ key: "visual_pixel_binding_" + digest, source: b.spec_origin.input_ref, state: "loaded", version: digest, digest, body }],
    review_targets: b.review_target ? [{ ...b.review_target, acceptance_ids: b.acceptance_rules.map((r: any) => r.acceptance_id) }] : [] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) }, grant = { run_id: b.scope.run_id, task_id: b.scope.task_id,
    grant_id: "c".repeat(32), grant_token: "synthetic-pixel-secret", client_instance_id: b.scope.client_instance_id, model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest };
  return { b, body, bundle, grant, args: { binding_digest: digest } };
}
const policy = (f = frozen()) => new TeamVisualPixelPolicy(f.bundle, f.grant, f.b.scope);
function fixture(t: TestContext, goldenCase = manifest.cases[0]) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "pixels-")), project = join(root, "project"); mkdirSync(join(project, "assets"), { recursive: true });
  const b = example().binding, ref = read(goldenCase.reference), actual = read(goldenCase.actual);
  Object.assign(b.reference, { sha256: goldenCase.binding.reference_sha256, size_bytes: ref.length, width: goldenCase.binding.width, height: goldenCase.binding.height });
  Object.assign(b.actual, { sha256: goldenCase.binding.actual_sha256, size_bytes: actual.length });
  writeFileSync(join(project, b.reference.path), ref); writeFileSync(join(project, b.actual.path), actual);
  const f = frozen(b), physical = resolvePhysicalWorkspace(project), port = new TeamNativeVisualPixels(worker, physical), signal = new AbortController().signal;
  t.after(async () => { await port.stop(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { ...f, root, project, ref, actual, physical, port, signal, policy: policy(f) };
}
test("pixel policy exact origin, current identity, nullable one-layer replay and narrow rule", () => {
  const f = frozen(), p = policy(f), selected = p.select(f.args); selected.binding.actual.path = "evil.png"; assert.equal(p.select(f.args).binding.actual.path, f.b.actual.path);
  const changes = [ (b: any) => b.spec_origin.context_receipt_id = "f".repeat(32), (b: any) => b.scope.binding_id = "a".repeat(32),
    (b: any) => b.actual.role_key = b.scope.role_key, (b: any) => b.actual.access = "accepted_dependency", (b: any) => b.review_target = null,
    (b: any) => b.actual.path = "assets/a\u0080.png", (b: any) => b.scope.workspace_id += "\n", (b: any) => b.reference.sha256 += "\n",
    (b: any) => b.acceptance_rules.push(b.acceptance_rules[0]) ];
  for (const alter of changes) { const b = structuredClone(f.b); alter(b); assert.throws(() => policy(frozen(b))); }
  const wrong = frozen(); wrong.bundle.review_targets[0].role_key = "developer"; const { bundle_digest: _old, ...content } = wrong.bundle;
  wrong.bundle.bundle_digest = wrong.grant.bundle_digest = teamBytesDigest(canonicalJSON(content)); assert.throws(() => policy(wrong));
  for (const key of Object.keys(f.b.scope)) { const scope = { ...f.b.scope, [key]: typeof f.b.scope[key] === "number" ? f.b.scope[key] + 1 : "changed" };
    assert.throws(() => new TeamVisualPixelPolicy(f.bundle, f.grant, scope)); }
  const lead = structuredClone(f.b); lead.scope.role_key = "lead_art"; lead.actual.access = "accepted_dependency"; lead.review_target = lead.replay_origin = null; lead.acceptance_rules = [];
  assert.equal(policy(frozen(lead)).select(frozen(lead).args).binding.actual.role_key, "art");
  const replay = structuredClone(f.b); replay.review_target = { task_id: "e".repeat(32), role_key: "lead_art", submission_id: "f".repeat(32), result_digest: "e".repeat(64), source_bundle_digest: "f".repeat(64) };
  replay.replay_origin = { operation_id: "e".repeat(32), binding_digest: "e".repeat(64), result_digest: "f".repeat(64) };
  assert.equal(policy(frozen(replay)).select(frozen(replay).args).binding.actual.task_id, f.b.actual.task_id);
  assert.throws(() => p.select({ ...f.args, path: "assets/arbitrary.png" }));
});
test("pixel strict raw integers, duplicate keys and unicode stay aligned with Go", () => {
  for (const token of ["1.0000000000000001", "9007199254740993", "0e100"]) assert.throws(() => pixelJSON('{"n":' + token + '}', 100));
  for (const raw of ['{"a":1,"a":2}', '{"a":"\\ud800"}']) assert.throws(() => pixelJSON(raw, 100));
  assert.deepEqual(pixelJSON('{"n":1e0}', 100), { n: 1 });
  for (const value of [null, "a\n", "a\r\n"]) assert.throws(() => pixelShape(value, "identifier"));
  assert.throws(() => pixelBinding(JSON.stringify(example().binding)));
});
test("NA owner and workspace binding use original integer/Go JSON domains", () => {
  const owner = { relayUserId: "9007199254740993", answerUserId: "user<&>\u2028" };
  const k = teamVisualPixelScopeKeys(owner, "9223372036854775807", "client", "workspace", "project", "session", "native");
  const raw = '[9007199254740993,"user\\u003c\\u0026\\u003e\\u2028"]'; assert.equal(k.owner_key, teamBytesDigest(raw));
  assert.equal(k.binding_id, teamBytesDigest('["' + k.owner_key + '",9223372036854775807,"client","workspace","project","session","native"]'));
  assert.throws(() => teamVisualPixelScopeKeys(owner, "9223372036854775808", "c", "w", "p", "s", "n"));
  assert.throws(() => teamVisualPixelScopeKeys(owner, "1\n", "c", "w", "p", "s", "n"));
  assert.throws(() => teamVisualPixelScopeKeys({ ...owner, relayUserId: "1\n" }, "1", "c", "w", "p", "s", "n"));
});
test("fixed worker probe is required; old worker and forged descriptor do not advertise", () => {
  assert.equal(teamVisualPixelsAvailable(worker), true); assert.equal(teamVisualPixelsAvailable(oldWorker), false); assert.equal(teamVisualPixelsAvailable(), false);
  assert.deepEqual(teamVisualPixelCapabilities([TEAM_VISUAL_PIXEL_TOOL]), { visual_pixel_comparison: TEAM_VISUAL_PIXEL_CAPABILITY });
  assert.deepEqual(teamVisualPixelCapabilities([{ ...TEAM_VISUAL_PIXEL_TOOL }]), {});
  assert.equal(teamOwnedToolsForWorker(oldWorker).some(t => t.logicalName === "compare_image_pixels"), false);
  assert.equal(teamOwnedToolsForWorker(worker).some(t => t.logicalName === "compare_image_pixels"), true);
});
test("real worker full-frame golden results preserve alpha, seams, encoding and errors", async t => {
  for (const tc of manifest.cases) await t.test(tc.name, async t => {
    const f = fixture(t, tc), selected = f.policy.select(f.args); const result = await f.port.execute(selected, f.args, "a".repeat(64), f.signal, () => {}, Date.now() + 25000);
    const facts = result.operationFacts as any; pixelResult({ success: true, facts }, f.b, f.args.binding_digest);
    if (!tc.expected_error) assert.deepEqual(facts.comparison, tc.expected); else { assert.equal(facts.comparison, null); assert.ok(["blocked", "inconclusive"].includes(facts.status)); }
    assert.deepEqual(readFileSync(join(f.project, f.b.actual.path)), f.actual); assert.equal(result.artifacts, undefined); assert.equal(result.contentItems.length, 1);
  });
});
test("strict result rejects partial scan, false equal, false location and foreign facts", () => {
  const e = example(); const f = frozen(e.binding); assert.doesNotThrow(() => pixelResult(e.result, f.b, f.args.binding_digest));
  for (const change of [(r: any) => r.facts.comparison.row_diff_pixels = [], (r: any) => r.facts.comparison.max_delta = 1,
    (r: any) => r.facts.binding_digest = "f".repeat(64), (r: any) => r.test_outcome = "pass", (r: any) => r.facts.reference.observed = null,
    (r: any) => r.facts.comparison.spans_truncated = true]) { const r = structuredClone(e.result); change(r); assert.throws(() => pixelResult(r, f.b, f.args.binding_digest)); }
});
test("missing leaf is completed blocked; ancestor/owner/cancel never become equal", async t => {
  const f = fixture(t);
  await assert.rejects(f.port.execute(f.policy.select(f.args), f.args, "a".repeat(64) + "\n", f.signal, () => {}, Date.now() + 25000), /input_invalid/);
  rmSync(join(f.project, f.b.reference.path));
  const result = await f.port.execute(f.policy.select(f.args), f.args, "b".repeat(64), f.signal, () => {}, Date.now() + 25000);
  assert.equal((result.operationFacts as any).reason_code, "asset_missing"); assert.equal((result.operationFacts as any).actual.status, "ready");
  rmSync(join(f.project, f.b.actual.path)); rmdirSync(join(f.project, "assets"));
  await assert.rejects(f.port.execute(f.policy.select(f.args), f.args, "c".repeat(64), f.signal, () => {}, Date.now() + 25000));
  const canceled = new AbortController(); canceled.abort(Error("test cancel")); await assert.rejects(f.port.execute(f.policy.select(f.args), f.args, "d".repeat(64), canceled.signal, () => {}, Date.now() + 25000), /test cancel/);
  const other = fixture(t); let count = 0;
  await assert.rejects(other.port.execute(other.policy.select(other.args), other.args, "e".repeat(64), other.signal, () => { if (++count === 3) throw Error("owner changed"); }, Date.now() + 25000), error => {
    assert.ok(error instanceof TeamToolExecutionUnknown); assert.equal((error.result as any).operationFacts.status, "equal"); return true;
  });
});
function storeFor(f: ReturnType<typeof fixture>) { return new TeamContextStore(new DatabaseSync(join(f.root, "sync.sqlite")) as unknown as TeamSqliteDatabase,
  { accountScope: "a".repeat(64), workspaceId: f.b.scope.workspace_id, workspaceEpoch: f.b.scope.workspace_epoch, projectKey: "project", physical: f.physical },
  { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" }); }
test("real SQLite admission/result lost ACK restarts without another read or new operation", async t => {
  const f = fixture(t); let store = storeFor(f), lost = true, executions = 0; const reports: string[] = [], handlers: TeamOwnedTools[] = [];
  const authority: TeamToolAuthority = { ownerScope: "a".repeat(64), authGeneration: "test", executionId: f.grant.run_id, workspaceEpoch: f.b.scope.workspace_epoch,
    grantId: f.grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["compare_image_pixels"], allowedEffects: ["read"],
    canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const make = () => { const gate = new TeamPreToolGate(() => authority, store, () => { throw Error("no write gate"); });
    const handler = new TeamOwnedTools(f.project, () => authority, () => { throw Error("no arbitrary process"); }, f.signal, process.execPath, worker, op => gate.assertAuthorized(op),
      { physical: f.physical, proofDirectory: join(f.root, "unused"), assertReplyBudget() { throw Error("not an image reply"); }, pixelPolicy: f.policy }); handlers.push(handler);
    return new TeamOwnedToolDispatcher({ grant: f.grant, gate, journal: store, assertOwnerScope() {}, toolAliases: { team_compare_image_pixels: "compare_image_pixels" },
      operation: (c, key) => handler.operation(c, key), execute: c => { executions++; return handler.execute(c); }, transport: {
        teamContextCapabilities: async () => ["team-context/v1"], teamControl: async req => { const raw = Buffer.from(req.body!).toString(), body = JSON.parse(raw);
          assert.ok(["operation_admit", "operation_result"].includes(req.action));
          if (req.action === "operation_result") { reports.push(raw); assert.ok(!raw.includes(f.grant.grant_token)); if (lost) return { status: 503, body: Buffer.from('{"success":false}') }; }
          return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(req.action === "operation_admit" ? { data: { operation_key: body.operation_key, operation_id: "e".repeat(32), state: "admitted" } } : {}) })) };
        } } }); };
  const call = { threadId: "thread", turnId: "turn", callId: "pixels", tool: "team_compare_image_pixels", args: f.args };
  try {
    await assert.rejects(make().execute(call), /result_pending/); assert.equal(executions, 1); const pending = store.pendingOutbox()[0]; assert.equal(JSON.parse(pending.payload).result.facts.status, "equal");
    store.close(); store = storeFor(f); lost = false; writeFileSync(join(f.project, f.b.actual.path), "new file cannot be remeasured");
    const next = make(); await next.deliverResult(pending.eventId, pending.payload); assert.equal(store.pendingOutbox().length, 0); assert.equal(reports[0], reports[1]);
    await assert.rejects(next.execute(call), /existing operation must be reconciled/); assert.equal(executions, 1); assert.equal(existsSync(join(f.root, "unused")), false);
  } finally { await Promise.all(handlers.map(h => h.stopNativeFileBrokers())); store.close(); }
});
test("post-handler revocation retains exact completed pixel facts as unknown", async () => {
  let revoked = false; let saved: any;
  const operation: any = { operationId: "a".repeat(64), executionId: "run", ownerScope: "o", authGeneration: "g", workspaceEpoch: "e", grantId: "grant", grantRevision: "1", assignmentRevision: "1", tool: "compare_image_pixels", effect: "read", canonicalPaths: [], args: { binding_digest: "b".repeat(64) } };
  const gate = new TeamPreToolGate(() => ({ ...operation, frozen: revoked, executionBoundaryVerified: true, expiresAtMs: Date.now() + 1000, allowedTools: [operation.tool], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [], stdinBoundaryVerified: false }),
    { prepareOperation: () => "new", authRevoked: () => false, finishOperation: (_id, state, raw) => { saved = { state, raw }; } }, () => {});
  const result = { success: true, operationFacts: example().result.facts, contentItems: [] };
  await assert.rejects(gate.run(operation, async () => { revoked = true; return result; }, v => v), TeamToolExecutionUnknown);
  assert.equal(saved.state, "unknown"); assert.deepEqual(JSON.parse(saved.raw).result, result);
});

test("production role executor uses accepted SQLite scope and actual native CLI/Worker", { timeout: 30000 }, async t => {
  const f = fixture(t), accountScope = "a".repeat(64); let handoff: string | null = null;
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: f.root, accountScope, openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => ({ externalWriterCASVerified: false, read: () => handoff, compareAndReplace: () => "unknown", inspectCommit: () => "durably_applied",
      createIfAbsent: (_id, raw) => { if (handoff !== null) return "conflict"; handoff = raw; return "applied"; } }) });
  let closed = false;
  const close = () => { if (!closed) { closed = true; registry.close(); } };
  t.after(close);
  const workspace = registry.open(f.physical, "pixel-role", () => {}), reg = workspace.store.registration;
  const owner = { authority: "https://synthetic.invalid", relayUserId: "1", answerUserId: "test-pixels" };
  const binding: PublicTeamBinding = { ownerScope: { accountScope, generation: 1, owner }, physical: f.physical, threadId: "pixel-thread", model: "team:1",
    requestId: "pixel-request", input: [{ type: "text", text: "Independently compare the frozen pair" }], clientTurnId: "pixel-turn", nativeTurnId: "native-pixel", rolloutPath: join(f.root, "unused.jsonl") };
  const caps = { protocol: "team-context/v1", tools: ["compare_image_pixels"], ...teamVisualPixelCapabilities([TEAM_VISUAL_PIXEL_TOOL]) }, capability = teamBytesDigest(canonicalJSON(caps));
  const context = preparePublicTeamContext({ binding, store: workspace.store, clientInstanceId: workspace.clientInstanceId, toolsCapabilities: caps, handoffRaw: handoff!, historyRaw: "[]", idempotencyKey: "pixel-context" });
  const b = structuredClone(f.b), snapshot = b.scope.input_snapshot_id;
  workspace.store.acceptContextReceipt("pixel-context", { project_id: b.scope.project_id, context_receipt_id: snapshot, snapshot_id: snapshot,
    context_revision: 1, digest: teamBytesDigest(Buffer.from(context.body!)), workspace_epoch: reg.workspaceEpoch, history_bytes: 2 });
  assert.equal(workspace.store.acceptedSnapshotBranch(snapshot, workspace.clientInstanceId, "1", binding.threadId, b.scope.project_id), "native");
  assert.throws(() => workspace.store.acceptedSnapshotBranch(snapshot, workspace.clientInstanceId, "2", binding.threadId, b.scope.project_id));
  Object.assign(b.scope, teamVisualPixelScopeKeys(owner, "1", workspace.clientInstanceId, reg.workspaceId, b.scope.project_id, binding.threadId, "native"),
    { workspace_id: reg.workspaceId, workspace_epoch: reg.workspaceEpoch, client_instance_id: workspace.clientInstanceId, session_id: binding.threadId });
  const source = frozen(b), requests: any[] = [], controls: any[] = [];
  const grant = { run_id: b.scope.run_id, task_id: b.scope.task_id, grant_id: "c".repeat(32), token: "synthetic-local-pixel", client_instance_id: workspace.clientInstanceId,
    model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: source.bundle.bundle_digest, workspace_id: reg.workspaceId, workspace_epoch: reg.workspaceEpoch,
    capabilities_digest: capability, worker_epoch: 1, run_version: 1, expires_at: Math.floor(Date.now() / 1000) + 120, allowed_tools: ["compare_image_pixels"], write_paths: [] };
  const executor = new TeamOwnedRoleExecutor({ executable: "D:/test/9117940/app/resources/codexpp-codex-original.exe", nodeExecutable: process.execPath, workerExecutable: worker,
    accountHome: join(f.root, "role-home"), workspace, binding, capabilitiesDigest: capability, assertScope() {}, transport: {
      teamContextCapabilities: async () => ["team-context/v1"], teamControl: async r => { const body = JSON.parse(Buffer.from(r.body!).toString()); controls.push({ action: r.action, body });
        return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(r.action === "operation_admit" ? { data: { operation_id: "e".repeat(32), operation_key: body.operation_key, state: "admitted" } } : {}) })) }; } },
    forward: async raw => { const request = JSON.parse(raw); requests.push(request); assert.deepEqual(request.tools.map((v: any) => v.name), ["team_compare_image_pixels"]);
      const item = requests.length === 1 ? { type: "function_call", id: "pixel-fc", call_id: "pixel-call", name: "team_compare_image_pixels", arguments: JSON.stringify(source.args) }
        : { type: "message", id: "pixel-final", role: "assistant", content: [{ type: "output_text", text: '{"schema_version":1,"outcome":"delivered","summary":"Full pair measurement; remaining acceptance is independent."}', annotations: [] }] };
      const events = [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } }, { type: "response.output_item.added", output_index: 0, item },
        { type: "response.output_item.done", output_index: 0, item }, { type: "response.completed", response: { id: "r", status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }];
      return new Response(events.map(e => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join(""), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": String(requests.length).repeat(32) } }); } });
  try {
    const result = await executor.execute({ run: { id: b.scope.run_id, project_id: b.scope.project_id, session_id: binding.threadId, client_instance_id: workspace.clientInstanceId,
      workspace_id: reg.workspaceId, workspace_epoch: reg.workspaceEpoch, version: 1, worker_epoch: 1 }, task: { id: b.scope.task_id, role_key: "regression_testing" }, bundle: source.bundle, grant, historyRaw: "[]", signal: f.signal });
    assert.equal(requests.length, 2); assert.ok(result.historyRaw.includes("pixel-call")); assert.ok(result.historyRaw.includes("team-visual-pixel-comparison/v1"));
    assert.deepEqual(controls.map(c => c.action), ["operation_admit", "operation_result"]); assert.equal(controls[1].body.result.facts.status, "equal");
    assert.equal(controls[1].body.result.acceptance_ids, undefined); assert.equal(workspace.store.pendingOutbox().length, 0);
  } finally { close(); }
});

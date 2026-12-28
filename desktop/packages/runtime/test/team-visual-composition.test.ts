import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, rmdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest } from "../src/team/team-context-protocol";
import { compositionBinding, compositionRecipe, compositionResult, compositionShape, TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION } from "../src/team/team-visual-composition-contract";
import { TeamNativeVisualComposition, TeamVisualCompositionPolicy, TEAM_VISUAL_COMPOSITION_TOOL, teamVisualCompositionAvailable, teamVisualCompositionCapabilities } from "../src/team/team-native-visual-composition";
import { TeamOwnedTools, teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { TeamOwnedToolDispatcher, type OwnedTeamToolCall } from "../src/team/team-owned-tool-dispatcher";
import { TeamPreToolGate, TeamToolExecutionUnknown, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TeamContextStore } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { parseTeamDocumentRegistry, readTeamDeclaredContextFiles } from "../src/team/team-context-document-registry";
import { TEAM_CONTEXT_PROTOCOL, type TeamControlRequest, type TeamControlResponse } from "../src/team/team-control-protocol";

const worker = "D:/team-scratch/team-windows-composition-20261003/composition-worker.exe";
const oldWorker = "D:/team-scratch/team-windows-visual-pixels-20261003/visual-pixels-worker.exe";
const fixtures = resolve("packages/installer/assets/windows-multinode-proxy/testdata/visual-composition");
const read = (name: string) => readFileSync(join(fixtures, name));
const example = () => JSON.parse(read("examples.json").toString());
const manifest = JSON.parse(read("manifest.json").toString());
const visual = { schema: "team-visual-operation-begin/v1" as const, binding_digest: "4".repeat(64), begin_required: true as const };
const execution = { operation_id: "e".repeat(32), grant_id: "c".repeat(32), visual_binding_digest: visual.binding_digest, start_id: "f".repeat(32) };
function frozen(binding = example().binding) {
  const b = structuredClone(binding), body = canonicalJSON(b), digest = teamBytesDigest(body);
  const content: any = { ready: true, run_id: b.scope.run_id, task_id: b.scope.task_id, project_id: b.scope.project_id, workspace_epoch: b.scope.workspace_epoch,
    input_snapshot_id: b.scope.input_snapshot_id, role_snapshot: { role_key: "lead_art", effective_model: "fixture", reasoning_effort: "high" }, allowed_tools: ["compose_image_assets"],
    inputs: [{ key: "visual_composition_binding_" + digest, source: b.recipe_origin.input_ref, state: "loaded", version: digest, digest, body }],
    review_targets: [...new Map<string, any>(b.layers.filter((l: any) => l.source.origin.access === "assigned_review").map((l: any) => {
      const o = l.source.origin; return [o.task_id, { task_id: o.task_id, role_key: o.role_key, submission_id: o.submission_id, result_digest: o.result_digest, source_bundle_digest: o.source_bundle_digest }];
    })).values()] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) }, grant = { run_id: b.scope.run_id, task_id: b.scope.task_id,
    grant_id: execution.grant_id, grant_token: "synthetic-memory-secret", client_instance_id: b.scope.client_instance_id, model: "fixture", reasoning_effort: "high", bundle_digest: bundle.bundle_digest, visual_execution: visual };
  return { b, body, bundle, grant, args: { binding_digest: digest }, policy: new TeamVisualCompositionPolicy(bundle, grant, b.scope) };
}
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "compose-")), project = join(root, "project"); mkdirSync(join(project, "assets"), { recursive: true });
  const b = example().binding, recipe = JSON.parse(b.recipe.body), origin = b.layers[0].source.origin;
  b.canvas = recipe.canvas = manifest.canvas;
  Object.assign(b.reference, { ...manifest.files["reference.png"] }); delete b.reference.rgba_sha256; delete b.reference.rgba_hex;
  b.layers = manifest.layers.map((l: any, i: number) => { const file = manifest.files[l.file]; writeFileSync(join(project, "assets", l.file), read(l.file));
    return { index: i, layer_id: "layer-" + i, source: { path: "assets/" + l.file, sha256: file.sha256, size_bytes: file.size_bytes, mime_type: "image/png", width: file.width, height: file.height, origin: structuredClone(origin) },
      x: l.x, y: l.y, opacity: l.opacity, clip: l.clip }; });
  recipe.layers = b.layers.map((l: any) => ({ layer_id: l.layer_id, source_task_key: l.source.origin.task_key, path: l.source.path, x: l.x, y: l.y, opacity: l.opacity, clip: l.clip }));
  b.recipe.body = canonicalJSON(recipe); b.recipe.sha256 = teamBytesDigest(b.recipe.body);
  const f = frozen(b), physical = resolvePhysicalWorkspace(project), native = new TeamNativeVisualComposition(worker, physical, join(root, "proofs"));
  const abort = new AbortController(), cleanup: (() => void | Promise<void>)[] = [];
  t.after(async () => { await native.stop(); for (const close of cleanup) await close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { ...f, root, project, physical, native, abort, cleanup, output: join(project, b.output_path), run: (key = "a".repeat(64), check = () => {}, budget = (_r: unknown) => {}) =>
    native.execute(f.policy.select(f.args), f.args, key, execution, [join(project, b.output_path)], abort.signal, check, budget, Date.now() + 25000) };
}
test("composition strict bindings preserve raw recipe, A dimensions, historical source facts and source unions", () => {
  const f = frozen(); assert.equal(f.policy.select(f.args).body, f.body);
  for (const mutate of [ (b: any) => b.reference.width++, (b: any) => b.recipe.body += " ", (b: any) => b.layers[0].source.origin.task_id = b.scope.task_id,
    (b: any) => b.layers[0].source.origin.producer = { kind: "image_operation" }, (b: any) => b.layers[0].source.origin.producer.extra = 1,
    (b: any) => b.layers[0].source.path = "assets/\u0080.png", (b: any) => b.recipe_origin.context_receipt_id = "f".repeat(32),
    (b: any) => b.recipe.body = " ".repeat(32768) + b.recipe.body ]) { const b = structuredClone(f.b); mutate(b); assert.throws(() => frozen(b)); }
  const historic = structuredClone(f.b); historic.layers[0].source.origin.access = "accepted_dependency"; historic.layers[0].source.origin.plan_version = 8;
  historic.layers[0].source.origin.worker_epoch = 9; historic.layers[0].source.origin.run_id = "9".repeat(32);
  assert.equal(frozen(historic).policy.select(frozen(historic).args).binding.layers[0].source.origin.worker_epoch, 9);
  assert.throws(() => f.policy.select({ ...f.args, output_path: "elsewhere.png" }));
  assert.throws(() => new TeamVisualCompositionPolicy(f.bundle, { ...f.grant, visual_execution: undefined }, f.b.scope));
  const bad = structuredClone(f.bundle); bad.review_targets[0].result_digest = "0".repeat(64); const { bundle_digest: _old, ...content } = bad;
  bad.bundle_digest = teamBytesDigest(canonicalJSON(content)); assert.throws(() => new TeamVisualCompositionPolicy(bad, { ...f.grant, bundle_digest: bad.bundle_digest }, f.b.scope));
  const selected = f.policy.select(f.args); selected.binding.output_path = "injected.png"; assert.equal(f.policy.select(f.args).binding.output_path, f.b.output_path);
});
test("recipe raw 32768-byte limit and independent exact registration capability", () => {
  compositionShape(TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION, "registrationCapability");
  const r = example().recipe_raw, exact = r + " ".repeat(32768 - Buffer.byteLength(r)); assert.doesNotThrow(() => compositionRecipe(exact));
  assert.throws(() => compositionRecipe(exact + " "));
  assert.throws(() => compositionShape({ ...TEAM_VISUAL_COMPOSITION_RECIPE_REGISTRATION, max_spec_bytes: 65536 }, "registrationCapability"));
});
test("composition recipe registry preserves old prefix and captures exact fresh bytes", t => {
  const f = fixture(t), raw = example().recipe_raw + "\r\n"; mkdirSync(join(f.project, "docs")); writeFileSync(join(f.project, "docs", "composition.json"), raw);
  const entry = { path: "docs/composition.json", kind: "visual_composition_recipe", sha256: teamBytesDigest(raw), source: { run_id: "1".repeat(32), task_id: "2".repeat(32), plan_version: 1,
    grant_id: "3".repeat(32), worker_epoch: 1, operation_id: "4".repeat(32), operation_result_digest: "5".repeat(64), role_result_digest: "6".repeat(64), bundle_digest: "7".repeat(64) } };
  const handoff = (entries: unknown[]) => { const h = { project_key: "project", state_epoch: "state", revision: 0, document_registry: { schema: "document_registry/v1", entries } };
    return JSON.stringify({ ...h, payload_digest: teamHandoffDigest(JSON.stringify(h)) }); };
  const h = handoff([entry]); assert.equal(parseTeamDocumentRegistry(h)!.entries[0].kind, "visual_composition_recipe");
  assert.equal(readTeamDeclaredContextFiles(f.physical, h, [], [], handoff([]))[0].body, raw);
  writeFileSync(join(f.project, entry.path), "changed"); assert.throws(() => readTeamDeclaredContextFiles(f.physical, h, [], [], handoff([])));
  assert.equal(readTeamDeclaredContextFiles(f.physical, h, [], [], h)[0].body, "changed");
});
test("actual fixed producer probe required; copied descriptors and old worker remain unavailable", () => {
  assert.equal(teamVisualCompositionAvailable(worker), true); assert.equal(teamVisualCompositionAvailable(oldWorker), false);
  assert.equal(teamOwnedToolsForWorker(worker).includes(TEAM_VISUAL_COMPOSITION_TOOL), true);
  assert.deepEqual(teamVisualCompositionCapabilities([{ ...TEAM_VISUAL_COMPOSITION_TOOL }]), {});
});
test("real Worker composes both PNGs into independent six-pixel A result without reading A", async t => {
  const f = fixture(t), r = await f.run(); assert.equal(r.success, true); const facts = r.operationFacts as any;
  compositionResult({ success: r.success, facts, artifacts: r.artifacts }, f.b, f.args.binding_digest, execution);
  assert.equal(facts.composition.rgba_sha256, manifest.files["reference.png"].rgba_sha256);
  assert.equal(teamBytesDigest(readFileSync(f.output)), facts.composition.png_sha256);
  assert.equal(existsSync(join(f.project, f.b.reference.path)), false); assert.deepEqual(facts.execution, execution);
  for (const l of manifest.layers) assert.deepEqual(readFileSync(join(f.project, "assets", l.file)), read(l.file));
});
test("known missing/changed sources remain blocked; ancestor, conflict and cancellation are unknown", async t => {
  for (const mode of ["missing", "changed", "ancestor", "conflict", "withdrawal"]) await t.test(mode, async t => {
    const f = fixture(t), source = join(f.project, "assets", manifest.layers[0].file);
    if (mode === "missing") rmSync(source); if (mode === "changed") writeFileSync(source, "changed");
    if (mode === "ancestor") { rmSync(source); rmSync(join(f.project, "assets", manifest.layers[1].file)); rmdirSync(join(f.project, "assets")); }
    if (mode === "conflict") writeFileSync(f.output, "original");
    if (mode === "missing" || mode === "changed") { const r = await f.run(); assert.equal(r.success, false); assert.equal((r.operationFacts as any).status, "blocked"); assert.deepEqual(r.artifacts, []); }
    else await assert.rejects(f.run("a".repeat(64), () => {}, () => { if (mode === "withdrawal") throw Error("withdrawn before commit"); }));
    if (mode === "conflict") assert.equal(readFileSync(f.output, "utf8"), "original"); else assert.equal(existsSync(f.output), false);
  });
});
function dispatcherFixture(t: TestContext) {
  const f = fixture(t), db = new DatabaseSync(join(f.root, "context.sqlite"));
  f.cleanup.push(() => db.close());
  const store = new TeamContextStore(db as unknown as TeamSqliteDatabase, { accountScope: "1".repeat(64), workspaceId: f.b.scope.workspace_id,
    workspaceEpoch: f.b.scope.workspace_epoch, projectKey: "project", physical: f.physical }, { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "not_started" });
  const authority: TeamToolAuthority = { ownerScope: "1".repeat(64), authGeneration: "scope-1", executionId: f.grant.run_id, workspaceEpoch: f.b.scope.workspace_epoch,
    grantId: f.grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["compose_image_assets"],
    allowedEffects: ["read", "write"], canonicalWriteRoots: [f.output], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const gate = new TeamPreToolGate(() => authority, store, () => {}), requests: TeamControlRequest[] = [];
  const behavior = { loseResult: false, begin: "allow", after: () => {} }; let executions = 0;
  const response = (data: unknown, status = 200): TeamControlResponse => ({ status, body: Buffer.from(JSON.stringify({ success: status === 200, data })) });
  const tools = new TeamOwnedTools(f.project, () => authority, () => assert.fail("no shell"), f.abort.signal, process.execPath, worker,
    op => gate.assertAuthorized(op), { physical: f.physical, proofDirectory: join(f.root, "dispatch-proofs"), assertReplyBudget: () => {}, compositionPolicy: f.policy });
  f.cleanup.unshift(() => tools.stopNativeFileBrokers());
  const dispatcher = new TeamOwnedToolDispatcher({ grant: f.grant, gate, journal: store, visualStarts: store.visualOperationStartJournal(), signal: f.abort.signal,
    assertOwnerScope() {}, toolAliases: { team_compose_image_assets: "compose_image_assets" }, operation: (c, k) => tools.operation(c, k), execute: async (c, x) => {
      assert.deepEqual(x, execution); executions++; const r = await tools.execute(c, x); behavior.after(); return r; },
    transport: { teamContextCapabilities: async () => [TEAM_CONTEXT_PROTOCOL], teamControl: async request => {
      requests.push(request); const body = request.body && JSON.parse(Buffer.from(request.body).toString());
      if (request.action === "operation_admit") { assert.deepEqual(body.arguments, f.args); return response({ operation_key: body.operation_key, operation_id: execution.operation_id, state: "admitted", visual_execution: visual }); }
      if (request.action === "operation_begin") { assert.equal(body.binding_digest, visual.binding_digest); assert.equal(body.request_digest, teamBytesDigest(canonicalJSON(f.args)));
        assert.equal(existsSync(f.output), false); if (behavior.begin === "lost") throw Error("begin ACK lost"); if (behavior.begin === "denied") return response({}, 409);
        return response({ operation_id: execution.operation_id, may_execute: true, start_id: execution.start_id, started_at_ms: 1790985600000 }); }
      assert.equal(request.action, "operation_result"); if (behavior.loseResult) throw Error("result ACK lost"); return response({});
    } } });
  const call: OwnedTeamToolCall = { threadId: "thread", turnId: "turn", callId: "compose", tool: "team_compose_image_assets", args: f.args };
  return { ...f, store, db, authority, requests, behavior, dispatcher, tools, call, executions: () => executions };
}
test("real SQLite dispatcher binds Begin tuple, output-only grant and retries only durable outbox facts", async t => {
  const f = dispatcherFixture(t); const op = f.tools.operation({ ...f.call, tool: "compose_image_assets" }, "1".repeat(64)); assert.deepEqual(op.canonicalPaths, [f.output]);
  f.behavior.loseResult = true; await assert.rejects(f.dispatcher.execute(f.call), /result ACK lost/);
  assert.equal(f.executions(), 1); assert.equal(existsSync(f.output), true);
  const pending = f.store.pendingOutbox(); assert.equal(pending.length, 1); const raw = pending[0].payload, parsed = JSON.parse(raw);
  assert.deepEqual(parsed.result.facts.execution, execution); assert.equal(parsed.result.success, true); assert.equal(raw.includes(f.grant.grant_token), false);
  const count = f.requests.length; f.behavior.loseResult = false; await f.dispatcher.deliverResult(pending[0].eventId, raw);
  assert.deepEqual(f.requests.slice(count).map(r => r.action), ["operation_result"]); assert.equal(f.executions(), 1); assert.equal(f.store.pendingOutbox().length, 0);
  await assert.rejects(f.dispatcher.execute(f.call), /reconciled/); assert.equal(f.executions(), 1);
});
test("Begin denial/lost ACK cannot spawn or forge blocked composition facts", async t => {
  for (const mode of ["denied", "lost"]) await t.test(mode, async t => { const f = dispatcherFixture(t); f.behavior.begin = mode;
    await assert.rejects(f.dispatcher.execute(f.call)); assert.equal(f.executions(), 0); assert.equal(existsSync(f.output), false);
    const report = JSON.parse(Buffer.from(f.requests.at(-1)!.body!).toString()); assert.equal(report.state, "canceled"); assert.deepEqual(report.result, { dispatch: "not_started" });
  });
});
test("post-publication withdrawal preserves completed evidence as unknown", async t => {
  const f = dispatcherFixture(t); f.behavior.after = () => { f.authority.frozen = true; };
  await assert.rejects(f.dispatcher.execute(f.call), e => { assert.ok(e instanceof TeamToolExecutionUnknown); assert.equal((e.result as any).operationFacts.status, "completed"); return true; });
  assert.equal(existsSync(f.output), true); const report = JSON.parse(Buffer.from(f.requests.at(-1)!.body!).toString()); assert.equal(report.state, "unknown");
  assert.deepEqual(report.result.result.operationFacts.execution, execution);
});

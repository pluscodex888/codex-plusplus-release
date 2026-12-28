import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync, rmSync, renameSync, linkSync, existsSync } from "node:fs";
import { join, dirname, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { candidateArgs, candidateBinding, candidateJSON, candidateResult, candidateShape, TEAM_RUNTIME_CANDIDATE_CAPABILITY } from "../src/team/team-runtime-candidate-contract";
import { TeamRuntimeCandidatePolicy, TeamNativeRuntimeCandidate, TEAM_RUNTIME_CANDIDATE_TOOL, teamRuntimeCandidateAvailable, teamRuntimeCandidateCapabilities } from "../src/team/team-native-runtime-candidate";
import { TeamNativeFixedWrite } from "../src/team/team-native-fixed-write";
import { TeamContextStore } from "../src/team/team-context-store";
import { TeamPreToolGate, TeamToolExecutionUnknown, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { TeamOwnedTools, teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import { teamVisualPixelScopeKeys } from "../src/team/team-native-visual-pixels";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

const worker = "D:/team-scratch/team-runtime-candidate-windows-20261003/runtime-candidate-worker.exe";
const oldWorker = "D:/team-scratch/team-windows-visual-pixels-20261003/visual-pixels-worker.exe";
const ex = JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/runtime-candidate-collection-v1/examples.json"), "utf8"));
function frozen(binding = JSON.parse(ex.binding_raw)) {
  const b = structuredClone(binding), sourceResult = { schema_version: 1, outcome: "delivered", summary: "Static resource delivery" };
  b.source.result_digest = teamBytesDigest(canonicalJSON(sourceResult));
  const body = canonicalJSON(b), digest = teamBytesDigest(body);
  const inputs = [{ key: "runtime_candidate_binding_" + digest, source: b.spec_origin.input_ref, state: "loaded", version: digest, digest, body },
    ...[[b.spec, b.spec_origin], [b.manifest, b.manifest_origin]].map(([d, o]) => ({ key: o.input_key, source: o.input_ref, state: "loaded", body: d.body, digest: d.sha256, version: d.sha256 })),
    { key: "candidate_assets", source: b.source.input_ref, state: "loaded", body: "", digest: "", version: "" }];
  const content: any = { ready: true, run_id: b.scope.run_id, task_id: b.scope.task_id, project_id: b.scope.project_id, workspace_epoch: b.scope.workspace_epoch,
    input_snapshot_id: b.scope.input_snapshot_id, role_snapshot: { role_key: b.scope.role_key, effective_model: "gpt-5.6-sol", reasoning_effort: "high" },
    allowed_tools: ["collect_runtime_candidate"], inputs, review_targets: b.source.access === "assigned_review" ? [{ task_id: b.source.task_id, role_key: b.source.role_key,
      submission_id: b.source.submission_id, result_digest: b.source.result_digest, result: sourceResult, acceptance_ids: [], evidence: [] }] : [] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) }, grant = { run_id: b.scope.run_id, task_id: b.scope.task_id, grant_id: "c".repeat(32),
    grant_token: "synthetic-collector-test-only", client_instance_id: b.scope.client_instance_id, model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest };
  const context = { receipt: { context_receipt_id: b.scope.input_snapshot_id, digest: b.spec_origin.context_digest }, envelope: { constraints: [] as any[],
    file_context: [b.spec, b.manifest].map(d => ({ path: d.path, state: "loaded", body: d.body, digest: d.sha256 })),
    tools_capabilities: { tools: ["collect_runtime_candidate"], runtime_candidate_collection: TEAM_RUNTIME_CANDIDATE_CAPABILITY } } };
  return { b, body, bundle, grant, context, args: { binding_digest: digest } };
}
const policy = (f = frozen()) => new TeamRuntimeCandidatePolicy(f.bundle, f.grant, f.b.scope, f.context);
const rehash = (f: ReturnType<typeof frozen>) => { const { bundle_digest: _, ...c } = f.bundle; f.bundle.bundle_digest = f.grant.bundle_digest = teamBytesDigest(canonicalJSON(c)); };
test("runtime candidate shared raw contract retains all 33 original cases", async t => {
  assert.equal(ex.cases.length, 33); const b = candidateBinding(ex.binding_raw), digest = teamBytesDigest(ex.binding_raw);
  for (const v of ex.cases) await t.test(v.name, () => {
    const raw = v.raw_hex ? Buffer.from(v.raw_hex, "hex") : v.raw;
    const read = () => { const parsed = candidateJSON(raw); switch (v.kind) {
      case "binding": return candidateBinding(typeof raw === "string" ? raw : new TextDecoder("utf8", { fatal: true }).decode(raw));
      case "result": return candidateResult(parsed, b, digest);
      case "capability": candidateShape(parsed, "capability"); return parsed;
      case "args": return candidateArgs(parsed);
      default: throw Error("unknown fixture kind"); } };
    if (v.valid) assert.doesNotThrow(read); else assert.throws(read);
  });
});
test("policy consumes real seven-field target and both accepted context groups", async t => {
  const f = frozen(); assert.ok(policy(f).select(f.args));
  if (f.bundle.review_targets.length) assert.equal(Object.hasOwn(f.bundle.review_targets[0], "source_bundle_digest"), false);
  for (const kind of ["constraints", "no_cap", "wrong_result", "missing_source", "wrong_receipt", "cross_group_duplicate", "case_alias", "wrong_file", "wrong_scope", "wrong_bundle", "wrong_args"]) await t.test(kind, () => {
    const f = frozen(); switch (kind) {
      case "constraints": f.context.envelope.constraints = f.context.envelope.file_context.splice(0); break;
      case "no_cap": (f.context.envelope.tools_capabilities as any).runtime_candidate_collection = {}; break;
      case "wrong_result": f.b.source.access = "assigned_review"; f.b.source.acceptance_owner = f.b.scope.role_key; Object.assign(f, frozen(f.b)); f.bundle.review_targets[0].result.summary += " changed"; rehash(f); break;
      case "missing_source": f.bundle.inputs.pop(); rehash(f); break;
      case "wrong_receipt": f.context.receipt.context_receipt_id = "f".repeat(32); break;
      case "cross_group_duplicate": f.context.envelope.constraints.push(f.context.envelope.file_context[0]); break;
      case "case_alias": f.context.envelope.constraints.push({ ...f.context.envelope.file_context[0], path: f.b.spec.path.toUpperCase() }); break;
      case "wrong_file": f.context.envelope.file_context[0].body += " "; break;
      case "wrong_scope": f.b.scope.workspace_epoch += "-old"; break;
      case "wrong_bundle": f.bundle.allowed_tools = []; break;
      case "wrong_args": assert.throws(() => policy(f).select({ ...f.args, path: "site/arbitrary" })); return;
    }
    if (kind === "constraints") assert.doesNotThrow(() => policy(f)); else assert.throws(() => policy(f));
  });
});
function fixture(t: TestContext) {
  const tmp = resolve(process.env.TEMP ?? ""); assert.match(tmp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(tmp, "candidate-")), project = join(root, "project"); mkdirSync(project);
  const f = frozen(), files = [{ path: f.b.spec.path, raw: Buffer.from(f.b.spec.body) }, { path: f.b.manifest.path, raw: Buffer.from(f.b.manifest.body) },
    ...ex.fixture_files.map((r: any) => ({ path: r.path, raw: Buffer.from(r.raw_hex, "hex") }))];
  for (const file of files) { const p = join(project, file.path); mkdirSync(dirname(p), { recursive: true }); writeFileSync(p, file.raw); }
  const physical = resolvePhysicalWorkspace(project), native = new TeamNativeRuntimeCandidate(worker, physical), signal = new AbortController().signal;
  t.after(async () => { await native.stop(); assert.ok(resolve(root).startsWith(tmp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const admission = { operation_id: "e".repeat(32), grant_id: f.grant.grant_id };
  return { ...f, root, project, files, physical, native, signal, admission, policy: policy(f) };
}
test("fixed Worker probe alone publishes exact collector and old Worker stays unchanged", () => {
  assert.equal(teamRuntimeCandidateAvailable(worker), true); assert.equal(teamRuntimeCandidateAvailable(oldWorker), false);
  assert.equal(teamRuntimeCandidateAvailable(), false);
  assert.deepEqual(teamRuntimeCandidateCapabilities([{ ...TEAM_RUNTIME_CANDIDATE_TOOL }]), {});
  assert.deepEqual(teamRuntimeCandidateCapabilities([TEAM_RUNTIME_CANDIDATE_TOOL]), { runtime_candidate_collection: TEAM_RUNTIME_CANDIDATE_CAPABILITY });
  assert.equal(teamOwnedToolsForWorker(worker).some(t => t.logicalName === "collect_runtime_candidate"), true);
  assert.equal(teamOwnedToolsForWorker(oldWorker).some(t => t.logicalName === "collect_runtime_candidate"), false);
});
test("actual Worker collects every original resource and fixed-writer document bytes", async t => {
  const f = fixture(t), writer = new TeamNativeFixedWrite(worker, f.physical, join(f.root, "writer-proofs"));
  try {
    for (const [i, doc] of [f.b.spec, f.b.manifest].entries()) {
      rmSync(join(f.project, doc.path)); const result = await writer.execute({ path: doc.path, content: doc.body }, String(i + 1).repeat(64), [f.project], f.signal, () => {}, Date.now() + 25000);
      assert.equal(result.artifacts?.[0].digest, doc.sha256);
    }
    const result = await f.native.execute(f.policy.select(f.args), f.args, "a".repeat(64), f.admission, f.signal, () => {}, Date.now() + 25000);
    const r = candidateResult({ success: result.success, facts: result.operationFacts, artifacts: result.artifacts }, f.b, f.args.binding_digest, f.admission);
    assert.equal(r.facts.status, "collected"); assert.equal(r.facts.build_status, "not_proven"); assert.equal(r.facts.collection.resources.length, ex.fixture_files.length);
    assert.deepEqual(r.artifacts, []); for (const file of f.files) assert.ok(readFileSync(join(f.project, file.path)).equals(file.raw));
  } finally { await writer.stop(); }
});
test("native leaf errors are blocked but owner, root, alias and cancellation never succeed", async t => {
  for (const kind of ["missing", "changed", "ancestor", "alias", "canceled", "late_owner"]) await t.test(kind, async t => {
    const f = fixture(t), file = f.files.at(-1)!; let signal = f.signal, count = 0;
    if (kind === "missing") rmSync(join(f.project, file.path));
    if (kind === "changed") { const raw = Buffer.from(file.raw); raw[0] ^= 1; writeFileSync(join(f.project, file.path), raw); }
    if (kind === "ancestor") renameSync(join(f.project, "site"), join(f.project, "site-old"));
    if (kind === "alias") linkSync(join(f.project, file.path), join(f.project, "alias.bin"));
    if (kind === "canceled") { const c = new AbortController(); c.abort(Error("test cancel")); signal = c.signal; }
    const run = () => f.native.execute(f.policy.select(f.args), f.args, "b".repeat(64), f.admission, signal, () => { if (kind === "late_owner" && ++count === 3) throw Error("owner changed"); }, Date.now() + 25000);
    if (["missing", "changed"].includes(kind)) { const r = await run(); assert.equal(r.success, false); assert.equal((r.operationFacts as any).collection, null); }
    else await assert.rejects(run, e => { if (kind === "late_owner") { assert.ok(e instanceof TeamToolExecutionUnknown); assert.equal((e.result as any).operationFacts.status, "collected"); } return true; });
  });
});
function storeFor(f: ReturnType<typeof fixture>) { return new TeamContextStore(new DatabaseSync(join(f.root, "sync.sqlite")) as unknown as TeamSqliteDatabase,
  { accountScope: "a".repeat(64), workspaceId: f.b.scope.workspace_id, workspaceEpoch: f.b.scope.workspace_epoch, projectKey: "project", physical: f.physical },
  { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" }); }
test("admission facts persist through SQLite reopen and lost ACK without re-collecting", async t => {
  const f = fixture(t); let store = storeFor(f), lost = true, executions = 0, admits = 0; const reports: string[] = [], handlers: TeamOwnedTools[] = [];
  const authority: TeamToolAuthority = { ownerScope: "a".repeat(64), authGeneration: "test", executionId: f.grant.run_id, workspaceEpoch: f.b.scope.workspace_epoch,
    grantId: f.grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["collect_runtime_candidate"],
    allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const make = () => {
    const gate = new TeamPreToolGate(() => authority, store, () => { throw Error("no write permission"); });
    const handler = new TeamOwnedTools(f.project, () => authority, () => { throw Error("no arbitrary process"); }, f.signal, process.execPath, worker, op => gate.assertAuthorized(op),
      { physical: f.physical, proofDirectory: join(f.root, "unused"), assertReplyBudget() { throw Error("no image bytes"); }, candidatePolicy: f.policy }); handlers.push(handler);
    return new TeamOwnedToolDispatcher({ grant: f.grant, gate, journal: store, assertOwnerScope() {}, toolAliases: { team_collect_runtime_candidate: "collect_runtime_candidate" },
      operation: (c, key) => handler.operation(c, key), execute: (c, execution, admission) => { executions++; return handler.execute(c, execution, admission); }, transport: {
        teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
          const raw = Buffer.from(request.body!).toString(), body = JSON.parse(raw); assert.ok(["operation_admit", "operation_result"].includes(request.action));
          if (request.action === "operation_admit") admits++;
          else { reports.push(raw); assert.ok(!raw.includes(f.grant.grant_token)); assert.equal(body.result.facts.operation_id, f.admission.operation_id);
            if (lost) return { status: 503, body: Buffer.from('{"success":false}') }; }
          return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(request.action === "operation_admit" ? { data: { operation_key: body.operation_key, operation_id: f.admission.operation_id, state: "admitted" } } : {}) })) };
        } } });
  };
  const call = { threadId: "thread", turnId: "turn", callId: "collect", tool: "team_collect_runtime_candidate", args: f.args };
  try {
    await assert.rejects(make().execute(call), /result_pending/); assert.equal(executions, 1); const pending = store.pendingOutbox()[0]; assert.equal(JSON.parse(pending.payload).result.facts.status, "collected");
    store.close(); store = storeFor(f); lost = false; rmSync(join(f.project, f.files.at(-1)!.path)); authority.frozen = true;
    const next = make(); await next.deliverResult(pending.eventId, pending.payload); assert.equal(store.pendingOutbox().length, 0); assert.equal(reports[0], reports[1]);
    authority.frozen = false; await assert.rejects(next.execute(call), /existing operation must be reconciled/);
    assert.equal(executions, 1); assert.equal(admits, 1); assert.equal(existsSync(join(f.root, "unused")), false);
  } finally { await Promise.all(handlers.map(h => h.stopNativeFileBrokers())); store.close(); }
});
test("post-handler authority loss retains exact collected facts as unknown", async () => {
  let revoked = false, saved: any; const f = frozen();
  const op: any = { operationId: "a".repeat(64), executionId: "run", ownerScope: "o", authGeneration: "g", workspaceEpoch: "e", grantId: "grant", grantRevision: "1", assignmentRevision: "1", tool: "collect_runtime_candidate", effect: "read", canonicalPaths: [], args: f.args };
  const gate = new TeamPreToolGate(() => ({ ...op, frozen: revoked, executionBoundaryVerified: true, expiresAtMs: Date.now() + 1000, allowedTools: [op.tool], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [], stdinBoundaryVerified: false }),
    { prepareOperation: () => "new", authRevoked: () => false, finishOperation: (_id, state, raw) => { saved = { state, raw }; } }, () => {});
  const result = { success: true, operationFacts: candidateJSON(ex.cases.find((c: any) => c.kind === "result" && c.valid && JSON.parse(c.raw).success).raw).facts, contentItems: [] };
  await assert.rejects(gate.run(op, async () => { revoked = true; return result; }, v => v), TeamToolExecutionUnknown);
  assert.equal(saved.state, "unknown"); assert.deepEqual(JSON.parse(saved.raw).result, result);
});
test("collector context comes from the real accepted SQLite snapshot after reopen", async t => {
  const f = fixture(t); let handoff: string | null = null;
  const openRegistry = () => new TeamPublicWorkspaceRegistry({ localAppData: f.root, accountScope: "a".repeat(64), openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => ({ externalWriterCASVerified: false, read: () => handoff, compareAndReplace: () => "unknown", inspectCommit: () => "durably_applied", createIfAbsent: (_id, raw) => { if (handoff !== null) return "conflict"; handoff = raw; return "applied"; } }) });
  let registry = openRegistry(), ws = registry.open(f.physical, "candidate-role", () => {}); const reg = ws.store.registration;
  const owner = { authority: "https://synthetic.invalid", relayUserId: "1", answerUserId: "candidate-fixture" };
  const binding: PublicTeamBinding = { ownerScope: { accountScope: "a".repeat(64), generation: 1, owner }, physical: f.physical, threadId: "candidate-thread", model: "team:1", requestId: "candidate-request", input: [{ type: "text", text: "Collect only frozen resources" }], clientTurnId: "candidate-turn", nativeTurnId: "native-candidate", rolloutPath: join(f.root, "unused.jsonl") };
  const caps = { protocol: "team-context/v1", tools: ["collect_runtime_candidate"], ...teamRuntimeCandidateCapabilities([TEAM_RUNTIME_CANDIDATE_TOOL]) };
  try {
    const request = preparePublicTeamContext({ binding, store: ws.store, clientInstanceId: ws.clientInstanceId, toolsCapabilities: caps, handoffRaw: handoff!, historyRaw: "[]", idempotencyKey: "empty-initial-context" });
    const initialRaw = Buffer.from(request.body!).toString(), initialDigest = teamBytesDigest(initialRaw), initialId = "d".repeat(32);
    ws.store.acceptContextReceipt("empty-initial-context", { project_id: f.b.scope.project_id, context_receipt_id: initialId, snapshot_id: initialId,
      context_revision: 1, digest: initialDigest, workspace_epoch: reg.workspaceEpoch, history_bytes: 2 });
    const envelope = JSON.parse(initialRaw); envelope.idempotency_key = "candidate-context"; envelope.file_context = f.context.envelope.file_context;
    envelope.project_id = f.b.scope.project_id; envelope.base_context_receipt_id = initialId; envelope.base_digest = initialDigest;
    const raw = JSON.stringify(envelope); ws.store.queueContext(raw, "submit"); const digest = teamBytesDigest(raw), snapshot = f.b.scope.input_snapshot_id;
    ws.store.acceptContextReceipt("candidate-context", { project_id: f.b.scope.project_id, context_receipt_id: snapshot, snapshot_id: snapshot, context_revision: 2, digest, workspace_epoch: reg.workspaceEpoch, history_bytes: 2 });
    assert.deepEqual(ws.store.pendingContexts(), []);
    const originalClient = ws.clientInstanceId; ws.close(true); registry.close(); registry = openRegistry(); ws = registry.open(f.physical, "candidate-role", () => {});
    assert.equal(ws.clientInstanceId, originalClient);
    const context = ws.store.acceptedRuntimeCandidateContext(snapshot, ws.clientInstanceId, "1", binding.threadId, f.b.scope.project_id);
    assert.deepEqual(context.envelope.file_context, f.context.envelope.file_context);
    assert.throws(() => ws.store.acceptedRuntimeCandidateContext(snapshot, ws.clientInstanceId, "2", binding.threadId, f.b.scope.project_id));
    Object.assign(f.b.scope, teamVisualPixelScopeKeys(owner, "1", ws.clientInstanceId, reg.workspaceId, f.b.scope.project_id, binding.threadId, "native"),
      { workspace_id: reg.workspaceId, workspace_epoch: reg.workspaceEpoch, client_instance_id: ws.clientInstanceId, session_id: binding.threadId });
    f.b.spec_origin.context_digest = f.b.manifest_origin.context_digest = digest;
    const source = frozen(f.b); assert.doesNotThrow(() => new TeamRuntimeCandidatePolicy(source.bundle, source.grant, source.b.scope, context));
  } finally { registry.close(); }
});

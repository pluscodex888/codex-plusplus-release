import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync, rmSync, existsSync } from "node:fs";
import { join, resolve } from "node:path";
import { randomUUID } from "node:crypto";
import { DatabaseSync } from "node:sqlite";
import { TeamImageVerificationPolicy, TeamNativeImageVerification, TEAM_IMAGE_VERIFICATION_TOOL, teamImageVerificationAvailable } from "../src/team/team-native-image-verification";
import { TeamOwnedTools, teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { TeamContextStore } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamBytesDigest, canonicalJSON } from "../src/team/team-context-protocol";
import { TeamPreToolGate, type TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";
import { TeamProviderHistory } from "../src/team/team-provider-history";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

const worker = "D:\\team-scratch\\pc-image-verification-20261001\\verify-worker.exe";
const golden = (name: string) => readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/image-verification", name + ".json"), "utf8");
function frozen(body = golden("binding"), inputs?: any[]) {
  const b = JSON.parse(body), content: any = { ready: true, run_id: b.run_id, task_id: b.task_id, workspace_epoch: b.workspace_epoch, input_snapshot_id: b.input_snapshot_id,
    role_snapshot: { role_key: "regression_testing", effective_model: "gpt-5.6-sol", reasoning_effort: "high" },
    inputs: inputs ?? [{ key: "image_verification_golden", state: "loaded", body, digest: teamBytesDigest(body) }],
    review_targets: [{ ...b.target, acceptance_ids: b.coverage_ids }] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) }, grant = { run_id: b.run_id, task_id: b.task_id, grant_id: "c".repeat(32), grant_token: "synthetic-only", client_instance_id: "client", model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest };
  const args = { spec_path: b.spec.path, spec_sha256: b.spec.sha256, submission_id: b.target.submission_id };
  return { bundle, grant, b, args };
}
function policy(f = frozen()) { return new TeamImageVerificationPolicy(f.bundle, f.grant, f.b.workspace_epoch, 1); }
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i); const root = mkdtempSync(join(temp, "verify-ts-")), project = join(root, "project");
  mkdirSync(join(project, "docs"), { recursive: true }); mkdirSync(join(project, "assets")); const f = frozen();
  writeFileSync(join(project, f.b.spec.path), f.b.spec.body); const image = Buffer.from(JSON.parse(golden("asset")).base64, "base64"); writeFileSync(join(project, "assets/slice.png"), image);
  const physical = resolvePhysicalWorkspace(project), port = new TeamNativeImageVerification(worker, physical), signal = new AbortController().signal;
  t.after(async () => { await port.stop(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { ...f, root, project, physical, port, signal, policy: policy(f), image };
}
test("trusted policy selects original binding bytes, never local rules, self or another review", () => {
  const f = frozen(), p = policy(f), selected = p.select(f.args); assert.equal(selected.body, golden("binding"));
  selected.binding.spec.body = "changed"; assert.equal(p.select(f.args).binding.spec.body, f.b.spec.body);
  for (const args of [{ ...f.args, spec_path: "other" }, { ...f.args, submission_id: "f".repeat(32) }, { ...f.args, rules: [] }]) assert.throws(() => p.select(args));
  for (const alter of [(b: any) => b.mode = "self", (b: any) => b.run_id = "f".repeat(32), (b: any) => b.spec_origin.input_key = "notes", (b: any) => b.artifacts[0].path = "../escape", (b: any) => b.coverage_ids = []]) {
    const b = structuredClone(f.b); alter(b); const body = JSON.stringify(b), wrong = frozen(); wrong.bundle.inputs[0] = { key: "image_verification_bad", state: "loaded", body, digest: teamBytesDigest(body) };
    const { bundle_digest: _d, ...content } = wrong.bundle; wrong.bundle.bundle_digest = wrong.grant.bundle_digest = teamBytesDigest(canonicalJSON(content)); assert.throws(() => policy(wrong));
  }
  f.bundle.inputs[0].body += " "; assert.throws(() => policy(f));
});
test("equal spec bytes at different safe paths stay distinct; downstream evidence is not executable authority", () => {
  const a = frozen(), b = structuredClone(a.b); b.spec.path = "other-spec"; b.spec_origin.input_ref = "file:other-spec"; b.spec_origin.context_receipt_id = "9".repeat(32); const body = JSON.stringify(b);
  const f = frozen(golden("binding"), [...a.bundle.inputs, { key: "image_verification_second", state: "loaded", body, digest: teamBytesDigest(body) }, { key: "image_verification_evidence_task", state: "loaded", body: '{"schema":"team-image-verification-evidence/v1"}' }]);
  const p = policy(f); assert.equal(p.select(f.args).body, golden("binding")); assert.equal(p.select({ ...f.args, spec_path: "other-spec" }).body, body);
  assert.throws(() => policy(frozen(golden("binding"), [f.bundle.inputs[2]])));
});
test("raw exact numeric validation retains source SHA and rejects rounded fractions, huge exponents and pixel products", () => {
  for (const number of ["3.0", "3e0", "3.0000000000000001", "0e999999999", "16384"]) {
    const f = frozen(), b = structuredClone(f.b); b.spec.body = b.spec.body.replace(/"width"\s*:\s*3/, '"width":' + number).replace(/"height"\s*:\s*2/, '"height":' + (number === "16384" ? "16384" : "2")); assert.ok(b.spec.body.includes('"width":' + number)); b.spec.sha256 = teamBytesDigest(b.spec.body);
    const candidate = frozen(JSON.stringify(b)); if (["3.0", "3e0"].includes(number)) assert.equal(policy(candidate).select(candidate.args).binding.spec.body, b.spec.body); else assert.throws(() => policy(candidate), number);
  }
});
test("verification plan version must equal independently authenticated run version", () => {
  const b = JSON.parse(golden("binding")); b.plan_version = 2;
  const changed = frozen(JSON.stringify(b));
  assert.throws(() => new TeamImageVerificationPolicy(changed.bundle, changed.grant, b.workspace_epoch, 1), /input_invalid/);
  assert.doesNotThrow(() => new TeamImageVerificationPolicy(changed.bundle, changed.grant, b.workspace_epoch, 2));
  for (const version of [0, -1, 1.5, Number.MAX_SAFE_INTEGER + 1, Number.NaN, "2" as unknown as number]) assert.throws(() => new TeamImageVerificationPolicy(changed.bundle, changed.grant, b.workspace_epoch, version));
});
test("actual fixed Worker returns exact server golden text facts without write or preview", async t => {
  const f = fixture(t); assert.equal(teamImageVerificationAvailable(worker), true); assert.equal(teamImageVerificationAvailable(), false);
  assert.equal(teamImageVerificationAvailable("D:\\team-scratch\\pc-image-tools-20261001\\image-tools-worker.exe"), false);
  const result = await f.port.execute(f.policy.select(f.args), f.args, "a".repeat(64), f.signal, () => {}, Date.now() + 25000);
  assert.deepEqual(JSON.parse((result.contentItems[0] as any).text), JSON.parse(golden("result"))); assert.equal(result.contentItems.length, 1); assert.equal(result.artifacts, undefined);
  assert.deepEqual(readFileSync(join(f.project, "assets/slice.png")), f.image); assert.equal(readFileSync(join(f.project, f.b.spec.path), "utf8"), f.b.spec.body); assert.equal(existsSync(join(f.root, "proof")), false);
});
test("new verified capability is probe-specific; old helpers and arbitrary shell stay unavailable", () => {
  const tools = teamOwnedToolsForWorker(worker); assert.ok(tools.some(t => t.logicalName === "verify_image_assets")); assert.equal(tools.some(t => t.logicalName === "exec_command"), false);
  for (const w of [undefined, "D:\\team-scratch\\pc-image-tools-20261001\\image-tools-worker.exe"]) assert.equal(teamOwnedToolsForWorker(w).some(t => t.logicalName === "verify_image_assets"), false);
});
test("real blocked measurement is completed facts; authority loss and cancellation cannot become pass", async t => {
  const f = fixture(t); writeFileSync(join(f.project, "assets/slice.png"), "changed");
  const result = await f.port.execute(f.policy.select(f.args), f.args, "b".repeat(64), f.signal, () => {}, Date.now() + 25000);
  assert.equal(result.success, true); assert.equal((result.operationFacts as any).status, "blocked");
  const cancel = new AbortController(); cancel.abort(Error("canceled")); await assert.rejects(f.port.execute(f.policy.select(f.args), f.args, "c".repeat(64), cancel.signal, () => {}, Date.now() + 25000), /canceled/);
  let checks = 0; await assert.rejects(f.port.execute(f.policy.select(f.args), f.args, "d".repeat(64), f.signal, () => { if (++checks === 2) throw Error("owner changed"); }, Date.now() + 25000), /owner changed/);
});
function openStore(f: ReturnType<typeof fixture>) { return new TeamContextStore(new DatabaseSync(join(f.root, "operations.sqlite")) as unknown as TeamSqliteDatabase,
  { accountScope: "a".repeat(64), workspaceId: "workspace", workspaceEpoch: f.b.workspace_epoch, projectKey: "project", physical: f.physical }, { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "unknown" }); }
function auth(f: ReturnType<typeof fixture>): TeamToolAuthority { return { ownerScope: "a".repeat(64), authGeneration: "login", executionId: f.grant.run_id, workspaceEpoch: f.b.workspace_epoch, grantId: f.grant.grant_id, grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000, frozen: false, allowedTools: ["verify_image_assets"], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false }; }
test("SQLite lost verification ACK recovers original facts without remeasurement or a second native dispatch", async t => {
  const f = fixture(t), authority = auth(f), reports: string[] = []; let store = openStore(f), lost = true, executions = 0;
  const handlers: TeamOwnedTools[] = [];
  const make = () => { const gate = new TeamPreToolGate(() => authority, store, () => {}), handler = new TeamOwnedTools(f.project, () => authority, () => { throw Error("no shell"); }, f.signal, process.execPath, worker, op => gate.assertAuthorized(op), { physical: f.physical, proofDirectory: join(f.root, "proof"), assertReplyBudget() { throw Error("no image reply"); }, verificationPolicy: f.policy }); handlers.push(handler);
    return new TeamOwnedToolDispatcher({ grant: f.grant, gate, journal: store, assertOwnerScope() {}, toolAliases: { team_verify_image_assets: "verify_image_assets" }, operation: (call, key) => handler.operation(call, key), execute: call => { executions++; return handler.execute(call); },
      transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async r => { const raw = Buffer.from(r.body!).toString(), body = JSON.parse(raw);
        if (r.action === "operation_result") { reports.push(raw); if (lost) return { status: 503, body: Buffer.from('{"success":false}') }; }
        return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(r.action === "operation_admit" ? { data: { operation_id: "e".repeat(32), operation_key: body.operation_key, state: "admitted" } } : {}) })) }; } } }); };
  const call = { threadId: "thread", turnId: "turn", callId: "verify", tool: "team_verify_image_assets", args: f.args };
  try { await assert.rejects(make().execute(call), /result_pending/); assert.equal(executions, 1); assert.equal(store.pendingOutbox().length, 1); store.close(); store = openStore(f); lost = false;
    writeFileSync(join(f.project, "assets/slice.png"), "changed after completed operation"); const next = make(), pending = store.pendingOutbox()[0]; await next.deliverResult(pending.eventId, pending.payload);
    assert.equal(store.pendingOutbox().length, 0); assert.equal(reports[0], reports[1]); const report = JSON.parse(reports[0]); assert.equal(report.state, "completed"); assert.deepEqual(report.result, JSON.parse(golden("result"))); assert.equal(report.result.artifacts, undefined);
    await assert.rejects(next.execute(call), /existing operation must be reconciled/); assert.equal(executions, 1);
  } finally { await Promise.all(handlers.map(v => v.stopNativeFileBrokers())); store.close(); }
});
function sse(item: any) { return [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } }, { type: "response.output_item.added", output_index: 0, item }, { type: "response.output_item.done", output_index: 0, item }, { type: "response.completed", response: { id: "r", status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }].map(e => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join(""); }
test("actual pinned CLI calls verify and receives the complete text-only result with the same call ID", { timeout: 30000 }, async t => {
  const f = fixture(t), store = openStore(f), authority = auth(f), gate = new TeamPreToolGate(() => authority, store, () => {}), requests: any[] = [], controls: any[] = [];
  let runtime!: OwnedTeamAppServer; const history = new TeamProviderHistory({ run: f.grant.run_id, task: f.grant.task_id, generation: "verification" }, "[]", store);
  const handler = new TeamOwnedTools(f.project, () => authority, () => runtime, f.signal, process.execPath, worker, op => gate.assertAuthorized(op), { physical: f.physical, proofDirectory: join(f.root, "proof"), assertReplyBudget() { throw Error("no image reply"); }, verificationPolicy: f.policy });
  const dispatcher = new TeamOwnedToolDispatcher({ grant: f.grant, gate, journal: store, assertOwnerScope() {}, toolAliases: { team_verify_image_assets: "verify_image_assets" }, operation: (c, key) => handler.operation(c, key), execute: c => handler.execute(c), transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async r => {
    const body = JSON.parse(Buffer.from(r.body!).toString()); controls.push({ action: r.action, body }); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(r.action === "operation_admit" ? { data: { operation_id: "e".repeat(32), operation_key: body.operation_key, state: "admitted" } } : {}) })) }; } } });
  let done!: () => void, fail!: (e: unknown) => void; const terminal = new Promise<void>((r, j) => { done = r; fail = j; });
  runtime = new OwnedTeamAppServer({ executable: "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe", accountHome: join(f.root, "home"), cwd: f.project, assertOwnerScope() {}, historyJournal: store, toolDispatcher: dispatcher,
    provider: { grant: f.grant, tools: [TEAM_IMAGE_VERIFICATION_TOOL], history, assertAuthority() {}, nextStepIdempotencyKey: randomUUID, forward: async raw => {
      const request = JSON.parse(raw); requests.push(request); assert.deepEqual(request.tools.map((v: any) => v.name), ["team_verify_image_assets"]);
      const item = requests.length === 1 ? { type: "function_call", id: "fc_verify", call_id: "call_verify", name: "team_verify_image_assets", arguments: JSON.stringify(f.args) } : { type: "message", id: "msg_done", role: "assistant", content: [{ type: "output_text", text: "VERIFICATION_COMPLETE", annotations: [] }] };
      return new Response(sse(item), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": String(requests.length).repeat(32) } });
    } }, onFailure: fail, onNotification: (method, p) => { if (method === "turn/completed") (p.turn as any).status === "completed" ? done() : fail(Error("native failed")); } });
  try { await runtime.start(); const thread = await runtime.createRoleThread(f.bundle, "[]"); await runtime.startTurn(thread, "Verify the frozen image specification once and finish."); await terminal;
    assert.equal(requests.length, 2); const output = requests[1].input.filter((v: any) => v.type === "function_call_output" && v.call_id === "call_verify"); assert.equal(output.length, 1);
    const text = typeof output[0].output === "string" ? output[0].output : output[0].output.find((v: any) => v.type === "input_text").text;
    assert.deepEqual(JSON.parse(text), JSON.parse(golden("result"))); assert.equal(JSON.stringify(output).includes("input_image"), false); assert.ok(history.markNativeTerminal().includes("call_verify"));
    assert.equal(controls.filter(v => v.action === "operation_admit").length, 1); assert.equal(controls.filter(v => v.action === "operation_result").length, 1);
  } finally { await handler.stopNativeFileBrokers(); const exit = await runtime.stop(); store.close(); writeFileSync(join(resolve(process.env.TEMP!), "verification-native-loop.json"), JSON.stringify({ requests, controls, exit, paidModelCalls: 0 }, null, 2)); }
});

test("production role executor selects authenticated review binding and dispatches actual Worker through native CLI", { timeout: 30000 }, async t => {
  const f = fixture(t), accountScope = "a".repeat(64); let handoff: string | null = null;
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: f.root, accountScope, openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => ({ externalWriterCASVerified: false, read: () => handoff, compareAndReplace: () => "unknown", inspectCommit: () => "durably_applied", createIfAbsent: (_id, raw) => { if (handoff !== null) return "conflict"; handoff = raw; return "applied"; } }) });
  const workspace = registry.open(f.physical, "verify-execution", () => {}), reg = workspace.store.registration, b = structuredClone(f.b); b.workspace_epoch = reg.workspaceEpoch;
  const source = frozen(JSON.stringify(b)), capability = teamBytesDigest("verification-capability"), binding = { ownerScope: { accountScope, generation: 1 }, physical: f.physical, threadId: "public-thread" } as PublicTeamBinding;
  const grant = { run_id: b.run_id, task_id: b.task_id, grant_id: "c".repeat(32), token: "synthetic-local", client_instance_id: workspace.clientInstanceId, model: "gpt-5.6-sol", reasoning_effort: "high", bundle_digest: source.bundle.bundle_digest,
    workspace_id: reg.workspaceId, workspace_epoch: reg.workspaceEpoch, capabilities_digest: capability, worker_epoch: 1, run_version: 1, expires_at: Math.floor(Date.now() / 1000) + 120, allowed_tools: ["verify_image_assets"], write_paths: [] };
  const requests: any[] = [], controls: any[] = [];
  const executor = new TeamOwnedRoleExecutor({ executable: "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe", nodeExecutable: process.execPath, workerExecutable: worker, accountHome: join(f.root, "role-home"), workspace, binding, capabilitiesDigest: capability, assertScope() {},
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async r => { const body = JSON.parse(Buffer.from(r.body!).toString()); controls.push({ action: r.action, body });
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, ...(r.action === "operation_admit" ? { data: { operation_id: "e".repeat(32), operation_key: body.operation_key, state: "admitted" } } : {}) })) }; } },
    forward: async raw => { const request = JSON.parse(raw); requests.push(request); assert.deepEqual(request.tools.map((v: any) => v.name), ["team_verify_image_assets"]);
      const item = requests.length === 1 ? { type: "function_call", id: "fc_production_verify", call_id: "call_production_verify", name: "team_verify_image_assets", arguments: JSON.stringify(source.args) }
        : { type: "message", id: "msg_result", role: "assistant", content: [{ type: "output_text", text: '{"schema_version":1,"outcome":"delivered","summary":"Measurement only; semantic acceptance still requires review."}', annotations: [] }] };
      return new Response(sse(item), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": String(requests.length).repeat(32) } }); } });
  try {
    const result = await executor.execute({ run: { id: b.run_id, version: 1, worker_epoch: 1 }, task: { id: b.task_id, role_key: "regression_testing" }, bundle: source.bundle, grant, historyRaw: "[]", signal: f.signal });
    assert.equal(requests.length, 2); assert.ok(result.historyRaw.includes("call_production_verify")); assert.ok(result.historyRaw.includes("team-image-verification/v1")); assert.equal(workspace.store.pendingOutbox().length, 0);
    assert.deepEqual(controls.map(v => v.action), ["operation_admit", "operation_result"]); assert.equal(controls[0].body.tool_name, "verify_image_assets"); assert.equal(controls[1].body.result.facts.status, "pass"); assert.equal(controls[1].body.result.artifacts, undefined);
    assert.ok(result.attemptId); assert.equal(workspace.store.roleExecutionJournal(1, workspace.clientInstanceId).attempts.read(result.attemptId!)?.state, "complete");
  } finally { registry.close(); writeFileSync(join(resolve(process.env.TEMP!), "verification-role-executor-loop.json"), JSON.stringify({ requests, controls, paidModelCalls: 0 }, null, 2)); }
});

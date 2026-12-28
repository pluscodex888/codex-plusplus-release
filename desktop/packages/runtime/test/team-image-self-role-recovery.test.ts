import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamOwnedTools, teamOwnedVerificationTool } from "../src/team/team-owned-tools";
import { TEAM_IMAGE_VERIFICATION_TOOL } from "../src/team/team-native-image-verification";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamToolAuthority } from "../src/team/team-pre-tool-gate";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
const executable = "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe";
const golden = (name: string) => JSON.parse(readFileSync(resolve("packages/runtime/test/fixtures/team-image-self-v1", name + ".json"), "utf8"));

function fixture(t: TestContext, mixed = false) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "self-factory-")), project = join(root, "project");
  mkdirSync(join(project, "docs"), { recursive: true }); mkdirSync(join(project, "assets"));
  const p = golden("policy"), b = golden("binding"), accountScope = "a".repeat(64);
  writeFileSync(join(project, p.spec.path), p.spec.body);
  writeFileSync(join(project, b.artifacts[0].path), Buffer.from(JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/image-verification/asset.json"), "utf8")).base64, "base64"));
  const physical = resolvePhysicalWorkspace(project); let handoff: string | null = null;
  const registryOptions = { localAppData: root, accountScope,
    openDatabase: (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => ({ externalWriterCASVerified: false, read: () => handoff, compareAndReplace: () => "unknown", inspectCommit: () => "durably_applied",
      createIfAbsent: (_id: string, raw: string) => { if (handoff !== null) return "conflict"; handoff = raw; return "applied"; } }) };
  let registry = new TeamPublicWorkspaceRegistry(registryOptions as ConstructorParameters<typeof TeamPublicWorkspaceRegistry>[0]);
  const workspace = registry.open(physical, "self-execution", () => {}), reg = workspace.store.registration;
  p.workspace_epoch = b.workspace_epoch = reg.workspaceEpoch; b.workspace_id = reg.workspaceId; b.client_instance_id = workspace.clientInstanceId;
  const body = JSON.stringify(p), digest = teamBytesDigest(body);
  const reviewBinding = JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/image-verification/binding.json"), "utf8"));
  reviewBinding.workspace_epoch = p.workspace_epoch;
  const reviewBody = JSON.stringify(reviewBinding);
  const reviewArgs = { spec_path: reviewBinding.spec.path, spec_sha256: reviewBinding.spec.sha256, submission_id: reviewBinding.target.submission_id };
  const content = { ready: true, project_id: b.project_id, run_id: p.run_id, task_id: p.task_id, workspace_epoch: p.workspace_epoch,
    input_snapshot_id: p.input_snapshot_id, input_digest: "a".repeat(64), acceptance_ids: p.coverage_ids, allowed_tools: ["verify_image_assets"],
    role_snapshot: { role_key: "lead_art", effective_model: "gpt-6.1-sol", reasoning_effort: "high" },
    review_targets: mixed ? [{ ...reviewBinding.target, acceptance_ids: reviewBinding.coverage_ids }] : [], inputs: [
      { key: p.spec_origin.input_key, source: p.spec_origin.input_ref, version: "a".repeat(64), state: "loaded", body: p.spec.body, digest: p.spec.sha256 },
      { key: "image_self_policy_" + teamBytesDigest(p.task_id + "\0" + p.spec.path + "\0" + p.spec.sha256), source: p.spec_origin.input_ref,
        version: digest, digest, state: "loaded", body },
      { key: "image_verification_evidence_source", source: "task:source", version: "v1", digest: teamBytesDigest('{"schema":"team-image-verification-evidence/v1"}'),
        state: "loaded", body: '{"schema":"team-image-verification-evidence/v1"}' },
      ...(mixed ? [{ key: "image_verification_review", source: "task:source", version: "v1", state: "loaded", body: reviewBody, digest: teamBytesDigest(reviewBody) }] : []),
    ] };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) };
  b.policy_digest = digest; b.bundle_digest = bundle.bundle_digest;
  const args = { mode: "self", spec_path: p.spec.path, spec_sha256: p.spec.sha256, policy_digest: digest };
  const capability = teamBytesDigest("self-factory-capability"), binding = { ownerScope: { accountScope, generation: 1 }, physical, threadId: "public-thread" } as PublicTeamBinding;
  const grant = { run_id: b.run_id, task_id: b.task_id, grant_id: b.grant_id, token: "synthetic-local", client_instance_id: workspace.clientInstanceId,
    model: "gpt-6.1-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest, workspace_id: reg.workspaceId,
    workspace_epoch: reg.workspaceEpoch, capabilities_digest: capability, worker_epoch: 1, run_version: 1, expires_at: Math.floor(Date.now() / 1000) + 120,
    allowed_tools: ["verify_image_assets"], write_paths: [] };
  t.after(() => { registry.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { root, project, physical, workspace, bundle, grant, binding, capability, b, args, reviewArgs, get registry() { return registry; }, reopen() { registry.close(); registry = new TeamPublicWorkspaceRegistry(registryOptions as ConstructorParameters<typeof TeamPublicWorkspaceRegistry>[0]); } };
}

function sse(item: any): string {
  return [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } },
    { type: "response.output_item.added", output_index: 0, item }, { type: "response.output_item.done", output_index: 0, item },
    { type: "response.completed", response: { id: "r", status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }]
    .map(value => `event: ${value.type}\ndata: ${JSON.stringify(value)}\n\n`).join("");
}

for (const scenario of ["admission-cold", "result-cold", "result-active", "result-cold-new-generation"] as const) test("actual factory " + scenario + " recovery only reconciles the original self tool and preserves an uncertain role", { timeout: 25000 }, async t => {
  const f = fixture(t), controller = new AbortController(), actions: string[] = [], reports: string[] = [];
  const run = { id: f.b.run_id, project_id: f.b.project_id, session_id: "public-thread", client_instance_id: f.grant.client_instance_id,
    workspace_id: f.grant.workspace_id, workspace_epoch: f.grant.workspace_epoch, version: 1, worker_epoch: 1, state: "running",
    tasks: [{ id: f.b.task_id, role_key: "lead_art", state: "running" }] };
  f.workspace.store.savePublicRunHistory(run.id, "public-thread", "[]");
  let recovered = false, calls = 0, bindingBody = "", operationKey = "", remoteState = "admitted";
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    actions.push(request.action);
    const body = request.body ? JSON.parse(Buffer.from(request.body).toString()) : {};
    if (request.action === "run_get") return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: run })) };
    if (request.action === "run_reconcile") return { status: 200, body: Buffer.from('{"success":true,"coordinator":{"state":"running"}}') };
    if (request.action === "operation_admit") {
      assert.equal(body.grant_id, f.grant.grant_id); assert.equal(body.grant_token, f.grant.token); assert.deepEqual(body.arguments, f.args);
      if (!operationKey) { operationKey = body.operation_key; bindingBody = JSON.stringify({ ...f.b, operation_key: operationKey }); }
      assert.equal(body.operation_key, operationKey, "history recovery cannot mint another operation key");
      if (!recovered && scenario.startsWith("admission")) throw Error("fixture admission ACK lost after commit");
      if (recovered) assert.ok(f.grant.expires_at * 1000 < Date.now(), "original grant is expired under the advanced fixture clock");
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { operation_id: f.b.operation_id, operation_key: operationKey, state: remoteState,
        self_admission: { schema: "team-image-self-admission/v1", binding_json: bindingBody, binding_sha256: teamBytesDigest(bindingBody) } } })) };
    }
    assert.equal(request.action, "operation_result");
    const raw = canonicalJSON(body); if (reports.length) assert.equal(raw, reports[0]); reports.push(raw); remoteState = body.state;
    if (!recovered) throw Error("fixture result ACK lost after commit");
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, self_receipt: { schema: "team-image-self-receipt/v1",
      operation_id: f.b.operation_id, operation_key: operationKey, binding_digest: teamBytesDigest(bindingBody), result_digest: teamBytesDigest(canonicalJSON(body.result)), state: body.state } })) };
  } };
  const executor = new TeamOwnedRoleExecutor({ executable, nodeExecutable: process.execPath, workerExecutable: worker,
    accountHome: join(f.root, "role-home"), workspace: f.workspace, binding: f.binding, capabilitiesDigest: f.capability, assertScope() {}, transport,
    forward: async () => {
      calls++;
      if (calls !== 1) { controller.abort(Error("fixture stop after uncertain tool receipt")); throw Error("fixture stop after uncertain tool receipt"); }
      return new Response(sse({ type: "function_call", id: "fc_self", call_id: "call_self", name: "team_verify_image_assets", arguments: JSON.stringify(f.args) }),
        { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": "1".repeat(32) } });
    } });
  await assert.rejects(executor.execute({ run, task: run.tasks[0], bundle: f.bundle, grant: f.grant, historyRaw: "[]", signal: controller.signal }));
  assert.equal(calls, 2); assert.ok(operationKey);
  const attempt = f.workspace.store.roleExecutionJournal(1, f.workspace.clientInstanceId).attempts.listRun(run.id)[0];
  assert.equal(attempt.state, "unknown");
  const frozenRole = canonicalJSON(attempt), originalBinding = bindingBody;
  const dbPath = teamContextPaths(f.root, f.binding.ownerScope.accountScope, f.grant.workspace_id).databasePath;
  const read = () => { const db = new DatabaseSync(dbPath); try { return {
    operation: db.prepare("SELECT state,self_started,result_json FROM team_operations WHERE operation_id=?").get(operationKey)!,
    admission: db.prepare("SELECT self_binding_json,self_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(operationKey),
    role: JSON.parse(String(db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(attempt.id)!.state_json)),
    pending: db.prepare("SELECT event_id FROM team_outbox WHERE kind='tool_result' AND status!='acked'").all(),
  }; } finally { db.close(); } };
  const before = read(); assert.equal(before.operation.state, scenario.startsWith("admission") ? "prepared" : "completed");
  assert.equal(before.operation.self_started, scenario.startsWith("admission") ? 0 : 1);
  writeFileSync(join(f.project, f.args.spec_path), "changed spec must never be read during recovery");
  writeFileSync(join(f.project, f.b.artifacts[0].path), "changed image must never be measured during recovery");
  const advanced = Date.now() + 180000; t.mock.method(Date, "now", () => advanced); recovered = true;
  const beforeActions = actions.length;
  if (scenario.includes("cold")) {
    f.reopen();
    await assert.rejects(f.registry.recoverCompletedReports(f.physical, "public-thread", transport, () => {}, new AbortController().signal, "self-execution", scenario.endsWith("new-generation") ? 2 : 1), /team_image_self_role_recovery_required/);
  } else await assert.rejects(executor.recoverCompleted(run, new AbortController().signal), /team_image_self_role_recovery_required/);
  const after = read();
  assert.equal(calls, 2); assert.equal(bindingBody, originalBinding); assert.equal(after.admission!.self_binding_json, originalBinding);
  assert.deepEqual(after.operation, before.operation); assert.equal(canonicalJSON(after.role), frozenRole);
  if (scenario.endsWith("new-generation")) {
    assert.equal(actions.length, beforeActions, "a different login generation cannot decrypt or reconcile old tool credentials");
    assert.equal(after.pending.length, 1); assert.equal(after.admission!.self_receipt_json, null); return;
  }
  assert.equal(after.pending.length, 0); assert.ok(actions.includes("run_reconcile"));
  if (scenario.startsWith("result")) { assert.equal(reports.length, 2); assert.ok(after.admission!.self_receipt_json); }
  else { assert.equal(reports.length, 0); assert.equal(after.admission!.self_receipt_json, null); }
});

for (const failure of ["receipt", "local-digest", "attempt-scope"] as const) test("cold recovery retains a failing self " + failure + " while acknowledging the next independent operation", { timeout: 25000 }, async t => {
  const f = fixture(t), controller = new AbortController();
  const run = { id: f.b.run_id, project_id: f.b.project_id, session_id: "public-thread", client_instance_id: f.grant.client_instance_id,
    workspace_id: f.grant.workspace_id, workspace_epoch: f.grant.workspace_epoch, version: 1, worker_epoch: 1, state: "running",
    tasks: [{ id: f.b.task_id, role_key: "lead_art", state: "running" }] };
  f.workspace.store.savePublicRunHistory(run.id, "public-thread", "[]");
  const remote = new Map<string, { id: string; binding: string; state: string; result?: string; sends: number }>();
  let recovering = false, calls = 0, runReads = 0;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const body = request.body ? JSON.parse(Buffer.from(request.body).toString()) : {};
    if (request.action === "run_get") { runReads++; return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: run })) }; }
    if (request.action === "run_reconcile") return { status: 200, body: Buffer.from('{"success":true}') };
    if (request.action === "operation_admit") {
      let value = remote.get(body.operation_key);
      if (!value) {
        assert.equal(recovering, false, "recovery must never create another key");
        const id = String(remote.size + 1).repeat(32);
        value = { id, binding: JSON.stringify({ ...f.b, operation_id: id, operation_key: body.operation_key }), state: "admitted", sends: 0 };
        remote.set(body.operation_key, value);
      }
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { operation_id: value.id, operation_key: body.operation_key, state: value.state,
        self_admission: { schema: "team-image-self-admission/v1", binding_json: value.binding, binding_sha256: teamBytesDigest(value.binding) } } })) };
    }
    assert.equal(request.action, "operation_result");
    const [key, value] = [...remote].find(([, value]) => value.id === body.operation_id)!;
    const raw = canonicalJSON(body); if (value.result) assert.equal(raw, value.result); value.result = raw; value.state = body.state; value.sends++;
    assert.equal(body.result.facts.status, "pass");
    if (!recovering) throw Error("fixture committed result ACK lost");
    if (failure === "receipt" && key === [...remote.keys()][0]) return { status: 503, body: Buffer.from('{"success":false}') };
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, self_receipt: { schema: "team-image-self-receipt/v1",
      operation_id: value.id, operation_key: key, binding_digest: teamBytesDigest(value.binding), result_digest: teamBytesDigest(canonicalJSON(body.result)), state: body.state } })) };
  } };
  const executor = new TeamOwnedRoleExecutor({ executable, nodeExecutable: process.execPath, workerExecutable: worker,
    accountHome: join(f.root, "role-home"), workspace: f.workspace, binding: f.binding, capabilitiesDigest: f.capability, assertScope() {}, transport,
    forward: async () => {
      calls++; if (calls > 2) { controller.abort(Error("fixture role stops after two uncertain receipts")); throw Error("fixture stopped"); }
      return new Response(sse({ type: "function_call", id: "fc_" + calls, call_id: "call_" + calls, name: "team_verify_image_assets", arguments: JSON.stringify(f.args) }),
        { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": String(calls).repeat(32) } });
    } });
  await assert.rejects(executor.execute({ run, task: run.tasks[0], bundle: f.bundle, grant: f.grant, historyRaw: "[]", signal: controller.signal }));
  assert.equal(calls, 3); assert.equal(remote.size, 2);
  const before = f.workspace.store.roleExecutionJournal(1, f.workspace.clientInstanceId).attempts.listRun(run.id)[0];
  assert.equal(before.state, "unknown");
  if (failure === "local-digest") {
    const changed = new DatabaseSync(teamContextPaths(f.root, f.binding.ownerScope.accountScope, f.grant.workspace_id).databasePath);
    try { changed.prepare("UPDATE team_operations SET input_digest=? WHERE operation_id=?").run("0".repeat(64), [...remote.keys()][0]); }
    finally { changed.close(); }
  }
  let damagedAttemptRaw: string | undefined;
  if (failure === "attempt-scope") {
    // Seed a corrupt historical row ahead of the actual CLI attempt. It still
    // references that original grant, but its client scope must fail before I/O.
    const changed = new DatabaseSync(teamContextPaths(f.root, f.binding.ownerScope.accountScope, f.grant.workspace_id).databasePath);
    damagedAttemptRaw = JSON.stringify({ ...before, id: "damaged-older-attempt", scope: { ...before.scope, clientInstanceId: "obsolete-client" } });
    try {
      changed.prepare("UPDATE team_role_attempts SET rowid=2 WHERE attempt_id=?").run(before.id);
      changed.prepare(`INSERT INTO team_role_attempts(rowid,attempt_id,slot_key,scope_digest,seed_digest,state_json)
        SELECT 1,?,?,scope_digest,seed_digest,? FROM team_role_attempts WHERE attempt_id=?`)
        .run("damaged-older-attempt", "damaged-older-slot", damagedAttemptRaw, before.id);
    } finally { changed.close(); }
  }
  f.reopen(); recovering = true;
  writeFileSync(join(f.project, f.b.artifacts[0].path), "must not remeasure");
  await assert.rejects(f.registry.recoverCompletedReports(f.physical, "public-thread", transport, () => {}, new AbortController().signal, "self-execution", 1), /team_image_self_role_recovery_required/);
  const db = new DatabaseSync(teamContextPaths(f.root, f.binding.ownerScope.accountScope, f.grant.workspace_id).databasePath);
  try {
    const keys = [...remote.keys()];
    assert.equal(db.prepare("SELECT status FROM team_outbox WHERE event_id=?").get(keys[0])!.status, failure === "attempt-scope" ? "acked" : "pending");
    assert.equal(db.prepare("SELECT status FROM team_outbox WHERE event_id=?").get(keys[1])!.status, "acked");
    assert.equal(canonicalJSON(JSON.parse(String(db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(before.id)!.state_json))), canonicalJSON(before));
    if (damagedAttemptRaw) assert.equal(db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get("damaged-older-attempt")!.state_json, damagedAttemptRaw);
  } finally { db.close(); }
  assert.equal(calls, 3); assert.equal(runReads, 1, "the invalid old scope must not make its own network request");
  assert.deepEqual([...remote.values()].map(value => value.sends), failure === "local-digest" ? [1, 2] : [2, 2]);
});

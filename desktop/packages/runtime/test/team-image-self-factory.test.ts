import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamOwnedTools, teamOwnedVerificationTool } from "../src/team/team-owned-tools";
import { TEAM_IMAGE_VERIFICATION_TOOL } from "../src/team/team-native-image-verification";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamToolAuthority } from "../src/team/team-pre-tool-gate";

const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
const executable = "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe";
const golden = (name: string) => JSON.parse(readFileSync(resolve("packages/runtime/test/fixtures/team-image-self-v1", name + ".json"), "utf8"));

test("frozen role tool declaration preserves old review and distinguishes self-only and mixed contracts", () => {
  assert.equal(teamOwnedVerificationTool(false, true), TEAM_IMAGE_VERIFICATION_TOOL);
  const self = teamOwnedVerificationTool(true, false).inputSchema as any;
  assert.deepEqual(self.required, ["mode", "spec_path", "spec_sha256", "policy_digest"]);
  assert.equal(self.properties.submission_id, undefined);
  const both = teamOwnedVerificationTool(true, true).inputSchema as any;
  assert.deepEqual(both.required, ["spec_path", "spec_sha256"]);
  assert.deepEqual(both.properties.mode.enum, ["self"]);
  assert.ok(both.properties.submission_id);
  assert.equal(both.additionalProperties, false);
});

test("self arguments never fall through to an ordinary or review handler without the self backend", () => {
  const authority: TeamToolAuthority = { ownerScope: "a".repeat(64), authGeneration: "scope-1", executionId: "1".repeat(32),
    workspaceEpoch: "epoch", grantId: "7".repeat(32), grantRevision: "1", assignmentRevision: "1", expiresAtMs: Date.now() + 60000,
    frozen: false, allowedTools: ["verify_image_assets"], allowedEffects: ["read"], canonicalWriteRoots: [], allowedProcessHandles: [],
    executionBoundaryVerified: true, stdinBoundaryVerified: false };
  const handler = new TeamOwnedTools("D:\\team-scratch", () => authority, () => { throw Error("ordinary runtime must not execute"); }, new AbortController().signal, process.execPath);
  const args = golden("request"), call = { threadId: "thread", turnId: "turn", callId: "call", tool: "verify_image_assets", args };
  assert.throws(() => handler.operation(call, "8".repeat(64)), /backend_unavailable/);
  for (const invalid of [{ ...args, submission_id: "3".repeat(32) }, { ...args, mode: "review" }, { ...args, policy_digest: undefined }]) {
    assert.throws(() => handler.operation({ ...call, args: invalid }, "8".repeat(64)));
  }
});

function fixture(t: TestContext, mixed = false) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "self-factory-")), project = join(root, "project");
  mkdirSync(join(project, "docs"), { recursive: true }); mkdirSync(join(project, "assets"));
  const p = golden("policy"), b = golden("binding"), accountScope = "a".repeat(64);
  writeFileSync(join(project, p.spec.path), p.spec.body);
  writeFileSync(join(project, b.artifacts[0].path), Buffer.from(JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/image-verification/asset.json"), "utf8")).base64, "base64"));
  const physical = resolvePhysicalWorkspace(project); let handoff: string | null = null;
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope,
    openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => ({ externalWriterCASVerified: false, read: () => handoff, compareAndReplace: () => "unknown", inspectCommit: () => "durably_applied",
      createIfAbsent: (_id, raw) => { if (handoff !== null) return "conflict"; handoff = raw; return "applied"; } }) });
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
  return { root, project, physical, workspace, bundle, grant, binding, capability, b, args, reviewArgs };
}

function sse(item: any): string {
  return [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } },
    { type: "response.output_item.added", output_index: 0, item }, { type: "response.output_item.done", output_index: 0, item },
    { type: "response.completed", response: { id: "r", status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }]
    .map(value => `event: ${value.type}\ndata: ${JSON.stringify(value)}\n\n`).join("");
}

for (const mixed of [false, true]) test("production role factory runs " + (mixed ? "mixed self and independent review" : "self") + " through pinned CLI, durable claim, real Worker and receipt", { timeout: 30000 }, async t => {
  const f = fixture(t, mixed), requests: any[] = [], controls: any[] = []; let bindingBody = "";
  const executor = new TeamOwnedRoleExecutor({ executable, nodeExecutable: process.execPath, workerExecutable: worker,
    accountHome: join(f.root, "role-home"), workspace: f.workspace, binding: f.binding, capabilitiesDigest: f.capability, assertScope() {},
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
      const body = JSON.parse(Buffer.from(request.body!).toString()); controls.push({ action: request.action, body });
      if (request.action === "operation_admit") {
        if (mixed && body.arguments.mode !== "self") {
          assert.deepEqual(body.arguments, f.reviewArgs);
          return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { operation_id: "6".repeat(32), operation_key: body.operation_key, state: "admitted" } })) };
        }
        assert.deepEqual(body.arguments, f.args); assert.equal(body.tool_name, "verify_image_assets");
        f.b.operation_key = body.operation_key; bindingBody = JSON.stringify(f.b);
        return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { operation_id: f.b.operation_id,
          operation_key: f.b.operation_key, state: "admitted", self_admission: { schema: "team-image-self-admission/v1", binding_json: bindingBody, binding_sha256: teamBytesDigest(bindingBody) } } })) };
      }
      assert.equal(request.action, "operation_result");
      if (body.operation_id === "6".repeat(32)) {
        assert.equal(mixed, true); assert.equal(body.result.facts.schema, "team-image-verification/v1");
        assert.equal(body.result.facts.submission_id, f.reviewArgs.submission_id);
        return { status: 200, body: Buffer.from('{"success":true}') };
      }
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, self_receipt: { schema: "team-image-self-receipt/v1",
        operation_id: f.b.operation_id, operation_key: f.b.operation_key, binding_digest: teamBytesDigest(bindingBody),
        result_digest: teamBytesDigest(canonicalJSON(body.result)), state: body.state } })) };
    } }, forward: async raw => {
      const request = JSON.parse(raw); requests.push(request);
      assert.deepEqual(request.tools.map((value: any) => value.name), ["team_verify_image_assets"]);
      assert.deepEqual(request.tools[0].parameters.required, mixed ? ["spec_path", "spec_sha256"] : ["mode", "spec_path", "spec_sha256", "policy_digest"]);
      const item = requests.length === 1 ? { type: "function_call", id: "fc_self", call_id: "call_self", name: "team_verify_image_assets", arguments: JSON.stringify(f.args) }
        : mixed && requests.length === 2 ? { type: "function_call", id: "fc_review", call_id: "call_review", name: "team_verify_image_assets", arguments: JSON.stringify(f.reviewArgs) }
        : { type: "message", id: "msg_result", role: "assistant", content: [{ type: "output_text", text: '{"schema_version":1,"outcome":"delivered","summary":"Self measurements complete; independent review remains required."}', annotations: [] }] };
      return new Response(sse(item), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": String(requests.length).repeat(32) } });
    } });
  try {
    const result = await executor.execute({ run: { id: f.b.run_id, project_id: f.b.project_id, version: 1, worker_epoch: 1 },
      task: { id: f.b.task_id, role_key: "lead_art" }, bundle: f.bundle, grant: f.grant, historyRaw: "[]", signal: new AbortController().signal });
    assert.equal(requests.length, mixed ? 3 : 2);
    const outputs = requests[1].input.filter((value: any) => value.type === "function_call_output" && value.call_id === "call_self");
    assert.equal(outputs.length, 1); assert.equal(JSON.stringify(outputs).includes("input_image"), false);
    const text = typeof outputs[0].output === "string" ? outputs[0].output : outputs[0].output.find((value: any) => value.type === "input_text").text;
    const measured = JSON.parse(text); assert.equal(measured.facts.schema, "team-image-self-verification/v1"); assert.equal(measured.facts.status, "pass");
    assert.equal(measured.facts.operation_id, f.b.operation_id); assert.equal(measured.artifacts, undefined);
    assert.ok(result.historyRaw.includes("call_self")); assert.equal(result.review, false);
    assert.deepEqual(controls.map(value => value.action), mixed ? ["operation_admit", "operation_result", "operation_admit", "operation_result"] : ["operation_admit", "operation_result"]);
    if (mixed) {
      const reviewOutput = requests[2].input.filter((value: any) => value.type === "function_call_output" && value.call_id === "call_review");
      assert.equal(reviewOutput.length, 1); assert.ok(result.historyRaw.includes("team-image-verification/v1"));
    }
    assert.equal(f.workspace.store.pendingOutbox().length, 0);
    assert.equal(f.workspace.store.roleExecutionJournal(1, f.workspace.clientInstanceId).attempts.read(result.attemptId!)?.state, "complete");
  } finally {
    writeFileSync(join(resolve(process.env.TEMP!), mixed ? "self-factory-mixed-native-loop.json" : "self-factory-native-loop.json"), JSON.stringify({ requests, controls, paidModelCalls: 0 }, null, 2));
  }
});

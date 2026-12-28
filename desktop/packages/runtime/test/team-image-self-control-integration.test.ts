import assert from "node:assert/strict";
import test from "node:test";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { WindowsNativeTeamHandoffFile } from "../src/team/team-native-handoff-file";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { readPublicTeamConstraints } from "../src/team/team-public-context";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest, validateTeamHandoff } from "../src/team/team-context-protocol";
import { teamOwnedToolsForWorker } from "../src/team/team-owned-tools";
import { teamImageSelfCapabilitiesForWorker } from "../src/team/team-image-self-capability";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "../src/team/codex-team-agent-adapter";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

// Explicit local integration only. The Go fixture uses real controllers and an
// isolated DB. Only model text is scripted; image facts come from the Worker.
test("real New API controllers accept native self, durable handoff and independent image review", {
  skip: !process.env.TEAM_IMAGE_SELF_CONTROL_READY, timeout: 90000,
}, async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const readyPath = resolve(process.env.TEAM_IMAGE_SELF_CONTROL_READY!);
  assert.ok(readyPath.startsWith("D:\\team-scratch\\"));
  const ready = JSON.parse(readFileSync(readyPath, "utf8").replace(/^\uFEFF/, ""));
  const url = new URL(ready.url); assert.equal(url.hostname, "127.0.0.1"); assert.equal(url.protocol, "http:");
  assert.equal(typeof ready.nonce, "string"); assert.ok(ready.nonce.length >= 32);
  const root = mkdtempSync(join(temp, "self-control-")), project = join(root, "project");
  mkdirSync(join(project, "docs"), { recursive: true }); mkdirSync(join(project, "assets"));
  const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
  const executable = "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe";
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64);
  let file!: WindowsNativeTeamHandoffFile;
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope,
    openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: (registration, check) => file = new WindowsNativeTeamHandoffFile(worker, root, accountScope, registration.workspaceId, physical, check) });
  t.after(() => registry.close()); // retain this bounded test directory for diagnosis
  const workspace = registry.open(physical, "self-control", () => {}), reg = workspace.store.registration;
  // Use real, loaded project constraints in both bootstrap and handoff. Missing
  // constraints intentionally require discovery instead of dispatching this role.
  writeFileSync(join(project, "AGENTS.md"), "Only use this isolated test workspace and the assigned role grant.\n");
  writeFileSync(join(project, ".aiopentool", "CONSTRAINTS.md"), "Retain the original image and record actual crop and independent verification results.\n");
  const tools = teamOwnedToolsForWorker(worker);
  const caps = { protocol: "team-context/v1", tools: tools.map(v => v.logicalName), runtime_fingerprint: WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId,
    pre_tool_gate: "dynamic-dispatch/v1", sandbox: "windows-unelevated/v1", history_mode: "full", ...teamImageSelfCapabilitiesForWorker(worker, tools) };
  assert.ok(caps.image_self_verification);
  const capDigest = teamBytesDigest(canonicalJSON(caps));
  const evidence: any = { paid_model_calls: 0, worker, executable, root, controls: [], model_steps: [], stages: [] };
  t.after(() => writeFileSync(join(root, "result.json"), JSON.stringify(evidence, null, 2)));
  console.log("Native controller evidence: " + join(root, "result.json"));
  async function wire(path: string, body?: unknown, method = "POST") {
    const response = await fetch(new URL(path, url), { method, headers: { "X-Fixture-Nonce": ready.nonce, "Content-Type": "application/json" },
      ...(body === undefined ? {} : { body: typeof body === "string" ? body : JSON.stringify(body) }), signal: AbortSignal.timeout(10000) });
    return { status: response.status, body: Buffer.from(await response.arrayBuffer()) };
  }
  t.after(async () => {
    if (evidence.final) return;
    const aborted = await wire("/fixture/abort", {});
    assert.equal(aborted.status, 200, "abort only this nonce-bound local fixture after a failed client");
  });
  async function fixture(path: string, body: unknown) {
    const response = await wire(path, body), value = JSON.parse(response.body.toString());
    assert.equal(response.status, 200, path + ": " + response.body.toString()); assert.equal(value.success, true, response.body.toString());
    return value.data;
  }
  const bootstrap = await fixture("/fixture/bootstrap", { client_instance_id: workspace.clientInstanceId, workspace_id: reg.workspaceId,
    workspace_epoch: reg.workspaceEpoch, project_key: reg.projectKey, session_id: "self-control-thread", branch_id: "native",
    handoff_json: file.read(), constraints: readPublicTeamConstraints(physical), tools_capabilities: caps, capabilities_digest: capDigest });
  assert.ok(Array.isArray(bootstrap.contexts) && bootstrap.contexts.length >= 2);
  evidence.contexts = bootstrap.contexts;
  for (const context of bootstrap.contexts) {
    const raw = typeof context.envelope === "string" ? context.envelope : JSON.stringify(context.envelope), e = JSON.parse(raw);
    const key = workspace.store.queueContext(raw, e.project_id === "" ? "adopt" : "submit");
    workspace.store.acceptContextReceipt(key, context.receipt);
    if (file.read() !== e.handoff.content) {
      const commit = validateTeamHandoff(e.handoff.content).lastCommitId;
      assert.equal(typeof commit, "string"); if (!commit) throw Error("bootstrap plan has no commit identity");
      workspace.store.prepareHandoff(commit, file.read()!, e.handoff.content);
      assert.equal(workspace.store.applyHandoff(commit, workspace.assertWriteOwnership), "committed");
      assert.equal(file.inspectCommit(commit), "durably_applied");
    }
  }
  writeFileSync(join(project, bootstrap.spec_path), bootstrap.spec_body);
  mkdirSync(dirname(join(project, bootstrap.crop_arguments.path)), { recursive: true });
  writeFileSync(join(project, bootstrap.crop_arguments.path), Buffer.from(bootstrap.source_asset_base64, "base64"));
  const binding: PublicTeamBinding = { ownerScope: { accountScope, generation: 1, owner: { authority: url.origin, answerUserId: "local-fixture", relayUserId: "1" } }, physical, threadId: "self-control-thread",
    requestId: "self-control-request", nativeTurnId: "self-control-native", clientTurnId: "self-control-turn", model: "team:" + bootstrap.team_id,
    input: [{ type: "text", text: bootstrap.context_envelope.current_goal }], rolloutPath: join(root, "not-read.jsonl") };
  const operationReports: any[] = [];
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const paths: Record<string, string> = { operation_admit: `/runs/${request.runId}/operation_admit`, operation_result: `/runs/${request.runId}/operation_result`,
      role_result: `/runs/${request.runId}/role_result`, run_get: `/runs/${request.runId}`, grant_issue: `/runs/${request.runId}/grant_issue`,
      project_context: `/projects/${request.projectId}/context`, handoff_ack: `/runs/${request.runId}/handoffs/${request.candidateId}/accept` };
    assert.ok(paths[request.action], "unexpected control action " + request.action);
    const body = request.body ? Buffer.from(request.body).toString() : undefined;
    const response = await wire(paths[request.action], body, request.action === "run_get" ? "GET" : "POST");
    evidence.controls.push({ action: request.action, request_sha256: body ? teamBytesDigest(body) : null, status: response.status,
      ...(request.action === "project_context" || request.action === "handoff_ack" ? { request: JSON.parse(body!) } : {}),
      response: request.action === "grant_issue" ? { credential_response_not_archived: true } : JSON.parse(response.body.toString()) });
    if (request.action === "operation_result" && response.status === 200) operationReports.push(JSON.parse(body!));
    return response;
  } };
  const signal = new AbortController().signal;
  let phase: "source" | "review" = "source", assignment = { bundle: bootstrap.source_bundle, grant: bootstrap.source_grant };
  let phaseCalls = 0;
  function roleResult(bundle: any, report: any, crop?: any) {
    const result: any = { schema_version: 1, task_id: bundle.task_id, role_key: bundle.role_snapshot.role_key, contract_version: bundle.contract.contract_version,
      input_snapshot_id: bundle.input_snapshot_id, activity_kind: bundle.activity_kind, outcome: "delivered", summary: "Actual native measurements recorded; independent acceptance remains server-owned.",
      deliverables: [], evidence: [], gaps: [], decisions: [], assumptions: [], remaining_work: [], next_recipient: crop ? "regression_testing" : "assistant", test_results: [] };
    for (const op of [crop, report].filter(Boolean)) result.evidence.push({ source: "tool_journal", version: teamBytesDigest(canonicalJSON(op.result)), actual_result_ref: "operation:" + op.operation_id });
    if (crop) result.deliverables.push({ artifact_ref: "artifact:" + crop.operation_id + ":" + crop.result.facts.output.path,
      digest: crop.result.facts.output.sha256, status: "draft", acceptance_ids: bundle.acceptance_ids });
    result.test_results = (bundle.acceptance_ids ?? []).map((id: string) => ({ acceptance_id: id, status: "pass", evidence_ref: "operation:" + report.operation_id, reason: "Actual fixed image checks" }));
    return result;
  }
  const executor = new TeamOwnedRoleExecutor({ executable, nodeExecutable: process.execPath, workerExecutable: worker, accountHome: join(root, "roles"),
    workspace, binding, capabilitiesDigest: capDigest, assertScope() {}, transport, forward: async raw => {
      const request = JSON.parse(raw); phaseCalls++;
      const bundle = assignment.bundle;
      let item: any;
      const call = (name: string, args: any) => ({ type: "function_call", id: `fc_${phase}_${phaseCalls}`, call_id: `call_${phase}_${phaseCalls}`, name, arguments: JSON.stringify(args) });
      const message = (result: any) => ({ type: "message", id: `msg_${phase}_${phaseCalls}`, role: "assistant", content: [{ type: "output_text", text: JSON.stringify(result), annotations: [] }] });
      if (phase === "source") {
        if (phaseCalls === 1) item = call("team_crop_image", bootstrap.crop_arguments);
        else if (phaseCalls === 2) {
          const input = bundle.inputs.find((v: any) => v.key.startsWith("image_self_policy_")), policy = JSON.parse(input.body);
          item = call("team_verify_image_assets", { mode: "self", spec_path: policy.spec.path, spec_sha256: policy.spec.sha256, policy_digest: input.digest });
        } else {
          assert.equal(phaseCalls, 3); const crop = operationReports.find(v => v.result.facts?.tool === "crop_image" || v.result.facts?.output);
          const self = operationReports.find(v => v.result.facts?.schema === "team-image-self-verification/v1");
          assert.ok(crop && self); assert.equal(self.result.facts.status, "pass"); item = message(roleResult(bundle, self, crop));
        }
      } else {
        const input = bundle.inputs.find((v: any) => v.key.startsWith("image_verification_") && JSON.parse(v.body).schema === "team-image-verification-binding/v1");
        assert.ok(input); const reviewBinding = JSON.parse(input.body);
        if (phaseCalls === 1) item = call("team_verify_image_assets", { spec_path: reviewBinding.spec.path, spec_sha256: reviewBinding.spec.sha256, submission_id: reviewBinding.target.submission_id });
        else {
          const report = operationReports.find(v => v.result.facts?.schema === "team-image-verification/v1"); assert.ok(report);
          item = message(phaseCalls === 2 ? { submission_id: reviewBinding.target.submission_id, result_digest: reviewBinding.target.result_digest,
            decision: "accept", evidence_refs: ["operation:" + report.operation_id], reason: "Independent native checks of the acknowledged source artifacts" } : roleResult(bundle, report));
          assert.ok(phaseCalls <= 3);
        }
      }
      const completed = { id: `fixture_${phase}_${phaseCalls}`, status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } };
      const step = await fixture("/fixture/model-step", { grant_id: assignment.grant.grant_id, grant_token: assignment.grant.token,
        client_instance_id: workspace.clientInstanceId, idempotency_key: JSON.parse(request.metadata.aiopentool_team).model_step_idempotency_key, request, response: completed });
      evidence.model_steps.push({ phase, step_id: step.model_step_id, response: completed });
      const events = [{ type: "response.created", response: { ...completed, status: "in_progress", output: [] } },
        { type: "response.output_item.added", output_index: 0, item }, { type: "response.output_item.done", output_index: 0, item }, { type: "response.completed", response: completed }];
      return new Response(events.map(e => `event: ${e.type}\ndata: ${JSON.stringify(e)}\n\n`).join(""), { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": step.model_step_id } });
    } });
  async function getRun() { const response = await transport.teamControl({ action: "run_get", runId: bootstrap.run_id }); assert.equal(response.status, 200); return JSON.parse(response.body.toString()).data; }
  let run = await getRun();
  const initialEnvelope = typeof bootstrap.contexts[0].envelope === "string" ? JSON.parse(bootstrap.contexts[0].envelope) : bootstrap.contexts[0].envelope;
  const source = await executor.execute({ run, task: run.tasks.find((v: any) => v.id === assignment.grant.task_id), ...assignment, historyRaw: JSON.stringify(initialEnvelope.history.items), signal });
  assert.equal(source.review, false); assert.equal(phaseCalls, 3);
  await executor.submitCompleted(source.attemptId!, run, signal);
  run = await getRun(); assert.notEqual(run.tasks.find((v: any) => v.id === bootstrap.source_task_id).state, "succeeded");
  const session = new TeamPublicRunSession({ binding, workspace, transport, toolsCapabilities: caps, budget: { maxModelSteps: 20, maxCostQuota: 10000 }, assertScope() {}, roleExecutor: executor, initialHistoryRaw: source.historyRaw });
  (session as unknown as { runId: string }).runId = bootstrap.run_id;
  assert.ok(run.handoffs.length > 0); await session.advance(bootstrap.run_id, signal);
  run = await getRun(); assert.equal(run.tasks.find((v: any) => v.id === bootstrap.source_task_id).state, "handed_off");
  evidence.stages.push("source-self-is-not-acceptance", "actual-native-handoff-cas-and-server-ack");
  const reviewer = await fixture("/fixture/reviewer", {}); assignment = reviewer; phase = "review"; phaseCalls = 0;
  run = await getRun();
  const reviewed = await executor.execute({ run, task: run.tasks.find((v: any) => v.id === reviewer.grant.task_id), bundle: reviewer.bundle, grant: reviewer.grant,
    historyRaw: source.historyRaw, signal });
  if (!reviewed.submitted) await executor.submitCompleted(reviewed.attemptId!, run, signal);
  run = await getRun(); assert.equal(run.tasks.find((v: any) => v.id === bootstrap.source_task_id).state, "succeeded"); assert.notEqual(run.state, "completed");
  evidence.stages.push("independent-real-controller-review-accepted", "project-not-falsely-completed");
  evidence.operations = operationReports; evidence.final = await fixture("/fixture/finish", {});
});

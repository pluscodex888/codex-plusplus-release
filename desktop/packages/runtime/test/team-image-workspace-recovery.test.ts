import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, rmdirSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { WindowsNativeTeamImageArtifactFile } from "../src/team/team-native-image-artifact-file";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamImageArtifactFilePort } from "../src/team/team-image-role-executor";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamWorkspaceRegistration } from "../src/team/team-context-store";

const worker = "D:\\team-scratch\\pc-image-role-20261001\\image-test-worker.exe";
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aB90AAAAASUVORK5CYII=", "base64");
const runId = "1".repeat(32), taskId = "2".repeat(32), stepId = "3".repeat(32), artifactId = "4".repeat(32), grantId = "5".repeat(32);
const history = '[ {"type":"message","role":"user","content":"original image requirement","opaque":1.0} ]';

for (const fault of ["commit_lost", "report_lost", "generation_lost", "missing_parent", "invalid_path"] as const) test("owned art dispatcher and durable workspace recovery: " + fault, { skip: process.platform !== "win32" }, async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "image-workspace-")), project = join(root, "project"); mkdirSync(project); mkdirSync(join(project, "assets"));
  const physical = resolvePhysicalWorkspace(project), accountScope = "a".repeat(64), threadId = "image-thread";
  const counts = { image: 0, text: 0, commit: 0, ack: 0, report: 0, recoveryCommit: 0 };
  let handoff: string | null = null;
  const file = { externalWriterCASVerified: false, read: () => handoff, compareAndReplace: () => "unknown" as const,
    inspectCommit: () => "durably_applied" as const, createIfAbsent: (_id: string, raw: string) => { handoff = raw; return "applied" as const; } };
  const port = (registration: TeamWorkspaceRegistration) => new WindowsNativeTeamImageArtifactFile(worker, physical,
    join(teamContextPaths(root, accountScope, registration.workspaceId).workspaceRoot, "image-proofs"));
  const options = { localAppData: root, accountScope, openDatabase: (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => file, createImageRecoveryFile: (registration: TeamWorkspaceRegistration): TeamImageArtifactFilePort => {
      const actual = port(registration);
      return { verify: actual.verify.bind(actual), commit: async () => { counts.recoveryCommit++; throw Error("recovery_must_not_write"); } };
    } };
  let registry = new TeamPublicWorkspaceRegistry(options);
  t.after(() => { registry.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const workspace = registry.open(physical, "art-execution", () => {}), registration = workspace.store.registration, clientId = workspace.clientInstanceId;
  const binding = { ownerScope: { accountScope, generation: 1 }, threadId, physical } as PublicTeamBinding;
  const actual = port(registration), relativePath = "assets/image-" + artifactId + ".png", savedPath = join(project, relativePath);
  const imageFiles: TeamImageArtifactFilePort = { assertAvailable: actual.assertAvailable.bind(actual), plan: actual.plan.bind(actual), verify: actual.verify.bind(actual),
    commit: async (...args) => { counts.commit++; const result = await actual.commit(...args);
      if (fault === "commit_lost") throw Error("native_commit_reply_lost"); return result; } };
  const role = { role_key: "art", effective_model: "gpt-image-2", reasoning_effort: "high" };
  const base = { ready: true, run_id: runId, task_id: taskId, role_snapshot: role, write_paths: ["assets"] };
  const bundle = { ...base, bundle_digest: teamBytesDigest(canonicalJSON(base)) }, capabilitiesDigest = teamBytesDigest("image-workspace-capability");
  const grant = { run_id: runId, task_id: taskId, grant_id: grantId, token: "protected-image-workspace-grant", client_instance_id: clientId,
    workspace_id: registration.workspaceId, workspace_epoch: registration.workspaceEpoch, model: role.effective_model, reasoning_effort: role.reasoning_effort,
    capabilities_digest: capabilitiesDigest, run_version: 1, worker_epoch: 1, bundle_digest: bundle.bundle_digest, allowed_tools: [], write_paths: ["assets"], expires_at: Math.floor(Date.now() / 1000) + 120 };
  if (fault === "missing_parent") rmdirSync(join(project, "assets"));
  if (fault === "invalid_path") grant.write_paths = ["../escape"];
  const imageRaw = JSON.stringify({ data: [{ b64_json: png.toString("base64") }] });
  const result = { schema_version: 1, task_id: taskId, role_key: "art", outcome: "delivered", summary: "Images staged for independent review", deliverables: [{ artifact_ref: "image-artifact:" + artifactId, digest: teamBytesDigest(png), status: "draft" }] };
  const run = () => {
    const artifact = { id: artifactId, run_id: runId, task_id: taskId, model_step_id: stepId, grant_id: grantId, model: role.effective_model, ordinal: 0,
      source_kind: "base64", source_digest: teamBytesDigest(png), response_digest: teamBytesDigest(canonicalJSON(JSON.parse(imageRaw))), state: counts.ack ? "staged" : "terminal_pending",
      ...(counts.ack ? { local_commit_id: "image-" + artifactId, local_path: relativePath, sha256: teamBytesDigest(png), size_bytes: png.length, mime_type: "image/png" } : {}) };
    const item = { id: "image_delivery_" + stepId, type: "message", role: "assistant", content: [{ type: "output_text", text: JSON.stringify({ schema: "team-image-delivery/v1", task_id: taskId, model_step_id: stepId, artifacts: [artifact] }) }] };
    return { id: runId, session_id: threadId, client_instance_id: clientId, workspace_id: registration.workspaceId, workspace_epoch: registration.workspaceEpoch,
      state: "running", version: 1, worker_epoch: 1, tasks: [{ id: taskId, role_key: "art" }], image_artifacts: [artifact],
      image_role_results: counts.ack ? [{ task_id: taskId, model_step_id: stepId, grant_id: grantId, result, history_item: item }] : [] };
  };
  const reply = (data: unknown) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    if (request.action === "run_get") return reply(run());
    const body = JSON.parse(Buffer.from(request.body!).toString());
    if (request.action === "image_artifact_ack") {
      assert.deepEqual(readFileSync(savedPath), png); counts.ack++; assert.equal(body.local_path, relativePath);
      return reply({ id: artifactId, run_id: runId, task_id: taskId, step_id: stepId, ordinal: 0, state: "staged", local_commit_id: body.local_commit_id,
        local_path: body.local_path, sha256: body.sha256, size_bytes: body.size_bytes, mime_type: body.mime_type });
    }
    assert.equal(request.action, "role_result"); counts.report++;
    assert.deepEqual(body.result, result);
    if (fault === "report_lost" && counts.report === 1) throw Error("role_result_reply_lost");
    return reply({ candidate_id: "6".repeat(32) });
  } };
  workspace.store.savePublicRunHistory(runId, threadId, history);
  const executor = new TeamOwnedRoleExecutor({ executable: join(root, "intentionally-missing-text-appserver.exe"), nodeExecutable: process.execPath,
    accountHome: join(root, "home"), workspace, binding, transport, capabilitiesDigest, assertScope() {}, imageFiles,
    forward: async () => { counts.text++; throw Error("art_must_not_call_text"); },
    imageForward: async (_raw, _signal, key) => { counts.image++; assert.ok(key);
      if (fault === "generation_lost") throw Error("image_response_lost");
      return new Response(imageRaw, { headers: { "X-AiOpenTool-Team-Step-Id": stepId } }); } });
  executor.assertTaskCanStart(run(), { id: taskId, role_key: "art" });
  await assert.rejects(executor.execute({ run: run(), task: { id: taskId, role_key: "art" }, bundle, grant, historyRaw: history, signal: new AbortController().signal }), /lost|output_parent_missing|project_path_invalid/);
  if (fault === "missing_parent" || fault === "invalid_path") {
    assert.equal(counts.image, 0); assert.equal(counts.text, 0); assert.equal(counts.commit, 0); assert.equal(counts.ack, 0);
    assert.equal(workspace.store.imageRoleJournal(clientId).pending(runId).length, 0); workspace.close(true); return;
  }
  assert.equal(counts.image, 1); assert.equal(counts.text, 0);
  workspace.close(false); registry.close(); registry = new TeamPublicWorkspaceRegistry(options);
  assert.throws(() => registry.open(physical, "next", () => {}), /workspace requires/);
  const recover = () => registry.recoverCompletedReports(physical, threadId, transport, () => {}, new AbortController().signal, "art-execution");
  if (fault === "generation_lost") {
    await assert.rejects(recover(), /generation_unknown/); assert.throws(() => registry.open(physical, "art-execution", () => {}), /workspace requires/);
    assert.equal(counts.commit, 0); assert.equal(counts.ack, 0);
  } else {
    assert.equal(await recover(), 1);
    const reopened = registry.open(physical, "next", () => {});
    const final = reopened.store.publicRunHistory(runId, threadId)!;
    assert.ok(final.startsWith(history.slice(0, -1))); assert.match(final, /image_delivery_/);
    assert.equal(reopened.store.imageRoleJournal(clientId).pending(runId).length, 0);
    assert.equal(reopened.store.modelResponses(runId).length, 0, "derived image facts never fabricate a Responses completion");
    reopened.close(true); assert.equal(counts.commit, 1);
  }
  assert.equal(counts.image, 1); assert.equal(counts.text, 0); assert.equal(counts.recoveryCommit, 0);
});

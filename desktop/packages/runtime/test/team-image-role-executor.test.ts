import assert from "node:assert/strict";
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamImageRoleJournal } from "../src/team/team-image-role-journal";
import { TeamImageRoleExecutor, appendImageFact, type TeamImageArtifactFilePort } from "../src/team/team-image-role-executor";
import { TeamProtectedGrantStore } from "../src/team/team-protected-grant";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamControlRequest } from "../src/team/team-control-protocol";

const runId = "1".repeat(32), taskId = "2".repeat(32), stepId = "3".repeat(32), artifactId = "4".repeat(32), grantId = "5".repeat(32);
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aB90AAAAASUVORK5CYII=", "base64");
const token = "test-image-grant-never-plain-on-disk";
const scope = { accountScope: teamBytesDigest("owner"), workspaceId: "workspace", workspaceEpoch: "epoch", physicalWorkspaceId: teamBytesDigest("physical"), projectKey: "project", clientInstanceId: "client" };
const prefix = '[ {"type":"message","role":"user","content":"原始上下文","opaque":1.0} ]';
const cap = teamBytesDigest("capability");
const historyItem = (artifact: unknown) => ({ type: "message", id: "image_delivery_" + stepId, role: "assistant", content: [{ type: "output_text", text: JSON.stringify({schema:"team-image-delivery/v1",task_id:taskId,model_step_id:stepId,artifacts:[artifact]}) }] });
const bundleContent = { ready: true, run_id: runId, task_id: taskId, role_snapshot: { role_key: "art", effective_model: "gpt-image-2", reasoning_effort: "high" }, write_paths: ["assets"] };
const bundle = { ...bundleContent, bundle_digest: teamBytesDigest(canonicalJSON(bundleContent)) };

function fixture(t: TestContext) {
  const tmp = resolve(process.env.TEMP ?? ""); assert.match(tmp, /^D:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(tmp, "image-role-")), dbPath = join(root, "sync.sqlite"), filePath = join(root, "result.png"), key = randomBytes(32);
  const databases: TeamSqliteDatabase[] = [];
  const transform = (mode: "protect" | "unprotect", input: Buffer): Buffer => {
    if (mode === "protect") { const iv = randomBytes(12), cipher = createCipheriv("aes-256-gcm", key, iv), bytes = Buffer.concat([cipher.update(input), cipher.final()]); return Buffer.concat([iv, cipher.getAuthTag(), bytes]); }
    const cipher = createDecipheriv("aes-256-gcm", key, input.subarray(0, 12)); cipher.setAuthTag(input.subarray(12, 28)); return Buffer.concat([cipher.update(input.subarray(28)), cipher.final()]);
  };
  const state = { paid: 0, commits: 0, ack: 0, reports: 0, verify: 0, renew: 0, renewedToken: token, waitForward: undefined as Promise<void> | undefined,
    holdACK: false, ackEntered: undefined as (() => void) | undefined, emptyManifestReads: 0, changedEmptyManifest: false, manifestReads: 0,
    loseGeneration: false, loseArtifactACK: false, loseReportACK: false, stopped: false, savedHistory: "", manifestChanges: {} as Record<string, unknown>, deliveryChanges: {} as Record<string, unknown> };
  const grant = { run_id: runId, task_id: taskId, grant_id: grantId, token, client_instance_id: scope.clientInstanceId, workspace_id: scope.workspaceId,
    workspace_epoch: scope.workspaceEpoch, run_version: 4, worker_epoch: 3, model: "gpt-image-2", reasoning_effort: "high", bundle_digest: bundle.bundle_digest,
    allowed_tools: [], write_paths: ["assets"], capabilities_digest: cap, expires_at: Math.floor(Date.now() / 1000) + 600 };
  const result = { schema_version: 1, task_id: taskId, role_key: "art", outcome: "delivered", summary: "Image saved; independent review pending", deliverables: [{ artifact_ref: "image-artifact:" + artifactId, digest: teamBytesDigest(png), status: "draft" }] };
  const responseRaw = JSON.stringify({ created: 123456789, data: [{ b64_json: png.toString("base64") }] });
  const run = () => { const manifest = { id: artifactId, run_id: runId, task_id: taskId, model_step_id: stepId, grant_id: grantId, model: "gpt-image-2", ordinal: 0,
      response_digest: teamBytesDigest(canonicalJSON(JSON.parse(responseRaw))), source_kind: "base64", source_digest: teamBytesDigest(png), state: state.ack ? "staged" : "terminal_pending",
      ...(state.ack ? { local_commit_id: "image-" + artifactId, local_path: "assets/result.png", sha256: teamBytesDigest(png), size_bytes: png.length, mime_type: "image/png" } : {}), ...state.manifestChanges };
    return { id: runId, session_id: "thread", client_instance_id: scope.clientInstanceId, workspace_id: scope.workspaceId,
    workspace_epoch: scope.workspaceEpoch, state: "running", version: 4, worker_epoch: 3, tasks: [{ id: taskId, role_key: "art" }],
    image_artifacts: [manifest],
    image_role_results: state.ack ? [{ task_id: taskId, model_step_id: stepId, grant_id: grantId, result, history_item: historyItem({ ...manifest, ...state.deliveryChanges }) }] : [] }; };
  const check = () => { if (state.stopped) throw Error("owner_changed"); };
  const reply = (data: unknown) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
  const transport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: TeamControlRequest) => {
    if (request.action === "run_get") {
      state.manifestReads++;
      if (state.emptyManifestReads > 0) { state.emptyManifestReads--; return reply({ ...run(), image_artifacts: [], ...(state.changedEmptyManifest ? { version: 5 } : {}) }); }
      return reply(run());
    }
    const body = JSON.parse(Buffer.from(request.body!).toString());
    if (request.action === "grant_issue") { state.renew++; assert.equal(body.renew_grant_id, grantId);
      return reply({ ...grant, token: state.renewedToken, expires_at: grant.expires_at + 120 }); }
    if (request.action === "image_artifact_ack") {
      assert.equal(state.commits, 1); assert.deepEqual(readFileSync(filePath), png); assert.equal(request.artifactId, artifactId);
      assert.equal(body.sha256, teamBytesDigest(png)); assert.equal(body.grant_token, token); state.ack++;
      if (state.holdACK) { state.ackEntered?.(); return new Promise<never>(() => {}); }
      if (state.loseArtifactACK) { state.loseArtifactACK = false; throw Error("lost-artifact-ack"); }
      return reply({ id: artifactId, run_id: runId, task_id: taskId, step_id: stepId, ordinal: 0, state: "staged", local_commit_id: body.local_commit_id,
        local_path: body.local_path, sha256: body.sha256, size_bytes: body.size_bytes, mime_type: body.mime_type });
    }
    assert.equal(request.action, "role_result"); assert.deepEqual(body.result, result); assert.equal(body.model_step_id, stepId); state.reports++;
    if (state.loseReportACK) { state.loseReportACK = false; throw Error("lost-role-ack"); }
    return reply({ id: "6".repeat(32), kind: "role_result" });
  } };
  const files: TeamImageArtifactFilePort = {
    async commit(input, signal, assertAuthority) { signal.throwIfAborted(); assertAuthority(); state.commits++; assert.deepEqual(input.writePaths, ["assets"]);
      writeFileSync(filePath, input.bytes, { flag: "wx" }); return { artifactId, commitId: input.commitId, path: "assets/result.png", sha256: teamBytesDigest(readFileSync(filePath)), sizeBytes: input.bytes.length, mimeType: "image/png" }; },
    async verify(fact, signal, assertAuthority) { signal.throwIfAborted(); assertAuthority(); state.verify++; assert.equal(teamBytesDigest(readFileSync(filePath)), fact.sha256); },
  };
  const open = (owner = scope) => {
    const db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase; databases.push(db);
    const journal = new TeamImageRoleJournal(db, owner), grants = new TeamProtectedGrantStore(db, { dpapiTransform: transform });
    const executor = new TeamImageRoleExecutor({ journal, grants, authGeneration: 1, threadId: "thread", capabilitiesDigest: cap, transport, files,
      assertAuthority: check, saveHistory: (_run, raw) => { state.savedHistory = raw; },
      forward: async (raw, signal, requestKey) => { state.paid++; const request = JSON.parse(raw), meta = JSON.parse(request.metadata.aiopentool_team);
        assert.equal(request.model, "gpt-image-2"); assert.equal(request.n, 1); assert.equal(request.stream, false); assert.equal(request.tools, undefined);
        assert.equal(meta.model_step_idempotency_key, requestKey); assert.equal(meta.grant_token, token);
        if (state.loseGeneration) throw Error("lost-generation-response");
        if (state.waitForward) await Promise.race([state.waitForward, new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }))]);
        return new Response(responseRaw, { status: 200, headers: { "X-AiOpenTool-Team-Step-Id": stepId } }); },
    });
    return { db, journal, executor, grants };
  };
  t.after(() => { for (const db of databases) try { db.close(); } catch {} assert.ok(resolve(root).startsWith(tmp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { open, state, run, filePath, dbPath, input: () => ({ run: run(), task: { id: taskId, role_key: "art" }, bundle, grant, historyRaw: prefix, signal: new AbortController().signal }) };
}

test("art uses one Images request, complete bytes precede ACK, server facts enter full history", async t => {
  const f = fixture(t), h = f.open(), result = await h.executor.execute(f.input());
  assert.equal(f.state.paid, 1); assert.equal(f.state.commits, 1); assert.equal(f.state.ack, 1); assert.equal(f.state.reports, 1);
  assert.equal(result.submitted, true); assert.ok(result.historyRaw.startsWith(prefix.trimEnd().slice(0, -1)));
  assert.deepEqual(JSON.parse(result.historyRaw).at(-1), f.run().image_role_results[0].history_item); assert.equal(h.journal.pending(runId).length, 0);
  assert.equal((h.db.prepare("SELECT state_json FROM team_image_role_attempts").all()[0].state_json as string).includes(token), false);
});
test("lost artifact ACK and lost role ACK reopen without another generation or local overwrite", async t => {
  for (const field of ["loseArtifactACK", "loseReportACK"] as const) await t.test(field, async t => {
    const f = fixture(t), h = f.open(); f.state[field] = true;
    await assert.rejects(h.executor.execute(f.input()), /lost-.*ack/); h.db.close();
    const next = f.open(), result = await next.executor.recover(f.run(), f.input().signal);
    assert.equal(result?.submitted, true); assert.equal(f.state.paid, 1); assert.equal(f.state.commits, 1); assert.equal(next.journal.pending(runId).length, 0);
  });
});
test("unknown generation has durable single-send claim across reopen", async t => {
  const f = fixture(t), h = f.open(); f.state.loseGeneration = true;
  await assert.rejects(h.executor.execute(f.input()), /lost-generation/); h.db.close();
  const next = f.open(); await assert.rejects(next.executor.recover(f.run(), f.input().signal), /generation_unknown/);
  assert.equal(f.state.paid, 1); assert.equal(f.state.commits, 0); assert.equal(f.state.ack, 0);
});
test("recovery refuses locally changed files and mismatched manifest identities", async t => {
  await t.test("local file", async t => { const f = fixture(t), h = f.open(); f.state.loseArtifactACK = true;
    await assert.rejects(h.executor.execute(f.input())); writeFileSync(f.filePath, Buffer.from("changed"));
    await assert.rejects(h.executor.recover(f.run(), f.input().signal)); assert.equal(f.state.ack, 1); assert.equal(f.state.paid, 1); });
  await t.test("source digest", async t => { const f = fixture(t), h = f.open(); f.state.manifestChanges.source_digest = "f".repeat(64);
    await assert.rejects(h.executor.execute(f.input()), /source_digest_changed/); assert.equal(f.state.commits, 0); assert.equal(f.state.ack, 0); });
  await t.test("wrong grant", async t => { const f = fixture(t), h = f.open(); f.state.manifestChanges.grant_id = "f".repeat(32);
    await assert.rejects(h.executor.execute(f.input()), /manifest_invalid/); assert.equal(f.state.commits, 0); });
});
test("owner change and art general tools are rejected before paid calls", async t => {
  const f = fixture(t), h = f.open(); const input = f.input(); input.grant.allowed_tools = ["exec"] as never[];
  await assert.rejects(h.executor.execute(input), /grant_invalid/); assert.equal(f.state.paid, 0);
  f.state.stopped = true; await assert.rejects(h.executor.execute(f.input()), /owner_changed/); assert.equal(f.state.paid, 0);
});
test("history fact preserves raw prefix and rejects full serialized overflow", () => {
  assert.ok(appendImageFact(prefix, historyItem({})).includes('"opaque":1.0'));
  assert.throws(() => appendImageFact(JSON.stringify([{ text: "x".repeat(2 * 1024 * 1024) }]), historyItem({})), /history_too_large/);
});

test("image lease renews the same protected grant while the paid response is pending", async t => {
  t.mock.timers.enable({ apis: ["setInterval"] });
  const f = fixture(t), h = f.open(); let release!: () => void;
  f.state.waitForward = new Promise<void>(resolve => { release = resolve; });
  const input = f.input(), work = h.executor.execute(input);
  t.mock.timers.tick(30_000); await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.state.renew, 1);
  const attempt = h.journal.pending(runId)[0], binding = attempt.grant!.binding;
  assert.equal(h.grants.restore(attempt.grant!.reference.ref, binding)!.expiresAtMs, (input.grant.expires_at + 120) * 1000);
  release(); assert.equal((await work).submitted, true); assert.equal(f.state.paid, 1);
});
test("changed renewal authority aborts an in-flight image without a file or ACK", async t => {
  t.mock.timers.enable({ apis: ["setInterval"] });
  const f = fixture(t), h = f.open(); f.state.waitForward = new Promise(() => {}); f.state.renewedToken = "different-protected-token";
  const work = assert.rejects(h.executor.execute(f.input()), /grant_renewal_changed/);
  t.mock.timers.tick(30_000); await work;
  assert.equal(f.state.commits, 0); assert.equal(f.state.ack, 0); assert.equal(f.state.paid, 1);
});
test("server derived delivery must match each actual staged local artifact", async t => {
  const f = fixture(t), h = f.open(); f.state.deliveryChanges.sha256 = "a".repeat(64);
  await assert.rejects(h.executor.execute(f.input()), /result_invalid/);
  assert.equal(f.state.reports, 0); assert.equal(f.state.commits, 1); assert.equal(f.state.paid, 1);
});

for (const action of ["cancel", "timeout"] as const) test("unresponsive artifact ACK is bounded: " + action, async t => {
  if (action === "timeout") t.mock.timers.enable({ apis: ["setTimeout"] });
  const f = fixture(t), h = f.open(), controller = new AbortController();
  const entered = new Promise<void>(resolve => { f.state.ackEntered = resolve; }); f.state.holdACK = true;
  const work = assert.rejects(h.executor.execute({ ...f.input(), signal: controller.signal }), action === "timeout" ? /control_timeout/ : /user_canceled/);
  await entered;
  if (action === "timeout") t.mock.timers.tick(5000); else controller.abort(new Error("user_canceled"));
  await work; assert.equal(h.journal.pending(runId).length, 1); assert.equal(f.state.reports, 0); assert.equal(f.state.paid, 1);
});

test("deferred server image manifest is read consistently without repeating generation", async t => {
  const f = fixture(t), h = f.open(); f.state.emptyManifestReads = 2;
  assert.equal((await h.executor.execute(f.input())).submitted, true);
  assert.equal(f.state.paid, 1); assert.equal(f.state.commits, 1); assert.equal(f.state.manifestReads, 4);
});
test("missing manifest at a changed run fence stops without waiting or committing", async t => {
  const f = fixture(t), h = f.open(); f.state.emptyManifestReads = 2; f.state.changedEmptyManifest = true;
  await assert.rejects(h.executor.execute(f.input()), /manifest_unconfirmed/);
  assert.equal(f.state.paid, 1); assert.equal(f.state.commits, 0); assert.equal(f.state.manifestReads, 1);
});

for (const stop of ["deadline", "cancel"] as const) test("manifest consistency observation has a total bound: " + stop, async t => {
  if (stop === "deadline") t.mock.timers.enable({ apis: ["setTimeout"] });
  const f = fixture(t), h = f.open(), signal = new AbortController(); f.state.emptyManifestReads = 100;
  const work = assert.rejects(h.executor.execute({ ...f.input(), signal: signal.signal }), stop === "deadline" ? /manifest_unconfirmed/ : /user_canceled/);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.state.manifestReads, 1);
  if (stop === "deadline") t.mock.timers.tick(5000); else signal.abort(new Error("user_canceled"));
  await work; assert.equal(f.state.paid, 1); assert.equal(f.state.commits, 0);
});

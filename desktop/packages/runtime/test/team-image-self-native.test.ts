import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamContextStore, ReadOnlyTeamHandoffFile } from "../src/team/team-context-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { parseTeamImageSelfAdmission, type TeamImageSelfAdmissionContext } from "../src/team/team-image-self-journal";
import { TeamImageSelfPolicy, parseTeamImageSelfPolicy } from "../src/team/team-image-self-policy";
import { TeamNativeImageSelfVerification, parseTeamImageSelfWorkerFrame, teamImageSelfVerificationAvailable } from "../src/team/team-native-image-self";

const golden = (name: string) => readFileSync(resolve("packages/runtime/test/fixtures/team-image-self-v1", name + ".json"), "utf8");
const worker = "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
function frozen(alter?: (value: any) => void) {
  const body = golden("policy"), p = JSON.parse(body), b = JSON.parse(golden("binding")), digest = teamBytesDigest(body);
  const content: any = { ready: true, project_id: b.project_id, run_id: p.run_id, task_id: p.task_id, workspace_epoch: p.workspace_epoch,
    input_snapshot_id: p.input_snapshot_id, input_digest: "a".repeat(64), acceptance_ids: p.coverage_ids, allowed_tools: ["verify_image_assets"],
    role_snapshot: { role_key: "lead_artist", effective_model: "gpt-6.1-sol", reasoning_effort: "high" },
    history: [{ relevance: 0.25 }], review_targets: [], inputs: [
      { key: p.spec_origin.input_key, source: p.spec_origin.input_ref, version: "a".repeat(64), state: "loaded", body: p.spec.body, digest: p.spec.sha256 },
      { key: "image_self_policy_" + teamBytesDigest(p.task_id + "\0" + p.spec.path + "\0" + p.spec.sha256), source: p.spec_origin.input_ref,
        version: digest, digest, state: "loaded", body },
    ] };
  alter?.(content);
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) };
  const grant = { run_id: b.run_id, task_id: b.task_id, grant_id: b.grant_id, grant_token: "synthetic-only", client_instance_id: b.client_instance_id,
    model: "gpt-6.1-sol", reasoning_effort: "high", bundle_digest: bundle.bundle_digest };
  return { bundle, grant, args: JSON.parse(golden("request")), p, b };
}
function policy(f = frozen()) { return new TeamImageSelfPolicy(f.bundle, f.grant, f.p.workspace_epoch, f.p.plan_version); }
function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "self-native-")), project = join(root, "project");
  mkdirSync(join(project, "docs"), { recursive: true }); mkdirSync(join(project, "assets"));
  const f = frozen(), selected = policy(f).select(f.args), physical = resolvePhysicalWorkspace(project);
  writeFileSync(join(project, f.p.spec.path), f.p.spec.body);
  const image = Buffer.from(JSON.parse(readFileSync(resolve("packages/installer/assets/windows-multinode-proxy/testdata/image-verification/asset.json"), "utf8")).base64, "base64");
  writeFileSync(join(project, f.b.artifacts[0].path), image);
  const db = new DatabaseSync(join(root, "journal.sqlite")) as unknown as TeamSqliteDatabase;
  const registration = { accountScope: teamBytesDigest("self-native-account"), workspaceId: f.b.workspace_id, workspaceEpoch: f.b.workspace_epoch,
    projectKey: "self-native-project", physical };
  const store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json")));
  const c: TeamImageSelfAdmissionContext = { operationKey: f.b.operation_key, authGeneration: "self-native-generation", projectId: f.b.project_id,
    runId: f.b.run_id, taskId: f.b.task_id, grantId: f.b.grant_id, clientInstanceId: f.b.client_instance_id, workspaceId: f.b.workspace_id,
    workspaceEpoch: f.b.workspace_epoch, planVersion: f.b.plan_version, workerEpoch: f.b.worker_epoch, inputSnapshotId: f.b.input_snapshot_id,
    bundleDigest: f.bundle.bundle_digest, policyDigest: selected.digest, specPath: f.args.spec_path, specSHA256: f.args.spec_sha256,
    assets: f.b.artifacts.map((a: any) => ({ assetId: a.asset_id, path: a.path })) };
  const operation = { operationId: c.operationKey, ownerScope: registration.accountScope, authGeneration: c.authGeneration, executionId: c.runId,
    workspaceEpoch: c.workspaceEpoch, grantId: c.grantId, grantRevision: String(c.workerEpoch), assignmentRevision: String(c.planVersion),
    tool: "verify_image_assets", effect: "read", canonicalPaths: [join(project, c.specPath)], args: f.args };
  store.prepareOperation(c.operationKey, c.runId, canonicalJSON(operation));
  const binding = { ...f.b, bundle_digest: c.bundleDigest }, bindingRaw = JSON.stringify(binding);
  function admit() { return store.recordImageSelfAdmission(c, JSON.stringify({ success: true, data: { operation_id: f.b.operation_id,
    operation_key: c.operationKey, state: "admitted", self_admission: { schema: "team-image-self-admission/v1", binding_json: bindingRaw, binding_sha256: teamBytesDigest(bindingRaw) } } })); }
  const port = new TeamNativeImageSelfVerification(worker, physical, store);
  t.after(async () => { await port.stop(); store.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { ...f, selected, physical, store, c, port, project, image, admit };
}

test("self policy authenticates original policy and spec while preserving fractional bundle history", () => {
  const f = frozen(), p = policy(f), selected = p.select(f.args);
  assert.equal(selected.body, golden("policy")); assert.equal(f.bundle.history[0].relevance, 0.25);
  selected.policy.spec.body = "changed"; selected.spec.coverage = [];
  assert.equal(p.select(f.args).policy.spec.body, f.p.spec.body);
  for (const args of [{ ...f.args, submission_id: "a".repeat(32) }, { ...f.args, mode: "review" }, { ...f.args, policy_digest: "f".repeat(64) }]) assert.throws(() => p.select(args));
  const both = frozen(v => { v.review_targets = [{ task_id: "f".repeat(32), submission_id: "d".repeat(32) }];
    v.inputs.push({ key: "image_verification_existing", state: "loaded", body: '{"schema":"team-image-verification-binding/v1"}' }); });
  assert.equal(policy(both).select(both.args).body, golden("policy"), "review inputs remain independent");
});

test("self policy refuses altered rules, incomplete coverage, wrong receipt and unauthorized role inputs", () => {
  for (const alter of [(v: any) => v.role_snapshot.role_key = "art", (v: any) => v.allowed_tools = [], (v: any) => v.acceptance_ids = [],
    (v: any) => v.inputs[0].body += " ", (v: any) => v.inputs[0].version = "f".repeat(64), (v: any) => v.inputs[1].source = "file:other.json",
    (v: any) => v.inputs[1].key += "bad", (v: any) => v.inputs[1].version = "f".repeat(64), (v: any) => v.inputs.push(v.inputs[1])]) assert.throws(() => policy(frozen(alter)));
  const f = frozen(); assert.throws(() => new TeamImageSelfPolicy(f.bundle, f.grant, f.p.workspace_epoch, 2));
  for (const alter of [(p: any) => p.coverage_ids = [], (p: any) => p.machine_rules[0].check_ids.pop(),
    (p: any) => p.spec_origin.context_receipt_id = "f".repeat(32), (p: any) => p.spec.body += " ", (p: any) => p.target = {}]) {
    const p = JSON.parse(golden("policy")); alter(p); const body = JSON.stringify(p);
    assert.throws(() => parseTeamImageSelfPolicy(body, teamBytesDigest(body)));
  }
  const fractional = golden("policy").replace('"plan_version": 1', '"plan_version": 1.000000000000001');
  assert.throws(() => parseTeamImageSelfPolicy(fractional, teamBytesDigest(fractional)));
});

test("self frame checks identity and rederives measurements without a review submission", () => {
  const f = frozen(), selected = policy(f).select(f.args), c = { operationKey: f.b.operation_key, authGeneration: "fixture", projectId: f.b.project_id,
    runId: f.b.run_id, taskId: f.b.task_id, grantId: f.b.grant_id, clientInstanceId: f.b.client_instance_id, workspaceId: f.b.workspace_id,
    workspaceEpoch: f.b.workspace_epoch, planVersion: 1, workerEpoch: 1, inputSnapshotId: f.b.input_snapshot_id, bundleDigest: f.b.bundle_digest,
    policyDigest: f.b.policy_digest, specPath: f.args.spec_path, specSHA256: f.args.spec_sha256,
    assets: f.b.artifacts.map((a: any) => ({ assetId: a.asset_id, path: a.path })) };
  const admission = parseTeamImageSelfAdmission(JSON.stringify({ success: true, data: { operation_id: f.b.operation_id, operation_key: c.operationKey,
    state: "admitted", self_admission: JSON.parse(golden("admission")) } }), c);
  const frame = { version: 1, primitive: "windows-team-image-self-verification/v1", operation_key: c.operationKey, state: "completed", result: JSON.parse(golden("result")) };
  const reply = parseTeamImageSelfWorkerFrame(JSON.stringify(frame), selected, admission);
  assert.deepEqual(reply.operationFacts, frame.result.facts); assert.equal(reply.contentItems.length, 1);
  for (const alter of [(v: any) => v.result.facts.operation_id = "f".repeat(32), (v: any) => v.result.facts.submission_id = "f".repeat(32),
    (v: any) => v.result.facts.policy_digest = "f".repeat(64), (v: any) => v.result.facts.files[0].observed.width++,
    (v: any) => v.result.facts.checks[0].expected.width++, (v: any) => v.result.facts.files.pop(),
    (v: any) => v.result.facts.checks[0].reason_code = "not_checked", (v: any) => v.result.facts.status = "blocked"]) {
    const changed = structuredClone(frame); alter(changed); assert.throws(() => parseTeamImageSelfWorkerFrame(JSON.stringify(changed), selected, admission));
  }
  const rounded = JSON.stringify(frame).replace('"width":3', '"width":3.00000000000000001');
  assert.throws(() => parseTeamImageSelfWorkerFrame(rounded, selected, admission));
});

test("self wrapper refuses absent durable admission, cancellation and changed authority before spawning", async t => {
  const f = fixture(t), signal = new AbortController().signal;
  await assert.rejects(f.port.execute(f.selected, f.args, f.c, signal, () => {}, Date.now() + 10000), /immutable evidence/);
  f.admit();
  await assert.rejects(f.port.execute(f.selected, f.args, { ...f.c, authGeneration: "another-generation" }, signal, () => {}, Date.now() + 10000));
  const canceled = new AbortController(); canceled.abort(Error("canceled before execution"));
  await assert.rejects(f.port.execute(f.selected, f.args, f.c, canceled.signal, () => {}, Date.now() + 10000), /canceled before/);
  await assert.rejects(f.port.execute(f.selected, f.args, f.c, signal, () => { throw Error("owner changed"); }, Date.now() + 10000), /owner changed/);
  assert.equal(readFileSync(join(f.project, f.args.spec_path), "utf8"), f.p.spec.body);
  assert.deepEqual(readFileSync(join(f.project, f.b.artifacts[0].path)), f.image);
});

test("actual self Worker consumes persisted binding and emits exact measured self facts", async t => {
  const f = fixture(t), admission = f.admit();
  assert.equal(teamImageSelfVerificationAvailable(worker), true);
  const reply = await f.port.execute(f.selected, f.args, f.c, new AbortController().signal, () => {}, Date.now() + 15000);
  const expected = JSON.parse(golden("result")); expected.facts.binding_digest = admission.bindingSHA256;
  assert.deepEqual(JSON.parse((reply.contentItems[0] as any).text), expected);
  assert.deepEqual(reply.operationFacts, expected.facts); assert.equal(reply.artifacts, undefined);
  assert.deepEqual(readFileSync(join(f.project, f.b.artifacts[0].path)), f.image);
  assert.equal(readFileSync(join(f.project, f.args.spec_path), "utf8"), f.p.spec.body);
});

test("actual changed asset stays blocked against the original persisted SHA", async t => {
  const f = fixture(t), admission = f.admit();
  writeFileSync(join(f.project, f.b.artifacts[0].path), "changed after admission");
  const reply = await f.port.execute(f.selected, f.args, f.c, new AbortController().signal, () => {}, Date.now() + 15000);
  const facts = reply.operationFacts as any;
  assert.equal(facts.status, "blocked"); assert.equal(facts.files[0].reason_code, "asset_changed");
  assert.ok(facts.checks.every((v: any) => v.status === "blocked" && v.actual === null));
  assert.equal(f.store.imageSelfAdmission(f.c)!.bindingJSON, admission.bindingJSON);
  assert.equal(readFileSync(join(f.project, f.b.artifacts[0].path), "utf8"), "changed after admission");
});

test("actual completed measurement cannot escape a post-read authority rejection", async t => {
  const f = fixture(t); f.admit(); let checks = 0;
  await assert.rejects(f.port.execute(f.selected, f.args, f.c, new AbortController().signal, () => {
    if (++checks === 3) throw Error("authority changed after measurement");
  }, Date.now() + 15000), /authority changed after measurement/);
  assert.equal(checks, 3); assert.deepEqual(f.store.pendingOutbox(), []);
  assert.deepEqual(readFileSync(join(f.project, f.b.artifacts[0].path)), f.image);
});

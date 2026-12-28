import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest, teamJSONDigest } from "../src/team/team-context-protocol";
import { ReadOnlyTeamHandoffFile, TeamContextStore } from "../src/team/team-context-store";
import { parseTeamImageSelfAdmission, parseTeamImageSelfBinding, parseTeamImageSelfReceipt,
  type TeamImageSelfAdmissionContext } from "../src/team/team-image-self-journal";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";

// Exact copies of NA docs/team-image-self-contract-20261002. These synthetic
// identities reuse measured image fixtures; no test claims a new native run.
const golden = (name: string): string => readFileSync(resolve("packages/runtime/test/fixtures/team-image-self-v1", name + ".json"), "utf8");
function context(): TeamImageSelfAdmissionContext {
  const b = JSON.parse(golden("binding")), a = JSON.parse(golden("request"));
  return { operationKey: b.operation_key, authGeneration: "scope-fixture-generation", projectId: b.project_id, runId: b.run_id,
    taskId: b.task_id, grantId: b.grant_id, clientInstanceId: b.client_instance_id, workspaceId: b.workspace_id,
    workspaceEpoch: b.workspace_epoch, planVersion: b.plan_version, workerEpoch: b.worker_epoch, inputSnapshotId: b.input_snapshot_id,
    bundleDigest: b.bundle_digest, policyDigest: b.policy_digest, specPath: a.spec_path, specSHA256: b.spec_sha256,
    assets: b.artifacts.map((asset: any) => ({ assetId: asset.asset_id, path: asset.path })) };
}
function admissionResponse(binding = golden("binding")): string {
  const b = JSON.parse(binding);
  return JSON.stringify({ success: true, data: { operation_id: b.operation_id, operation_key: b.operation_key, state: "admitted",
    self_admission: { schema: "team-image-self-admission/v1", binding_json: binding, binding_sha256: teamBytesDigest(binding) } } });
}
function receiptResponse(receipt = JSON.parse(golden("receipt"))): string {
  return JSON.stringify({ success: true, issue_observation: null, issue_observation_deferred: false, self_receipt: receipt });
}
function fixture(t: TestContext, legacy = false) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "self-journal-")), project = join(root, "project"), dbPath = join(root, "journal.sqlite");
  mkdirSync(project);
  const c = context(), registration = { accountScope: teamBytesDigest("fixture-account"), workspaceId: c.workspaceId,
    workspaceEpoch: c.workspaceEpoch, projectKey: "fixture-project", physical: resolvePhysicalWorkspace(project) };
  let db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
  if (legacy) {
    db.exec("CREATE TABLE team_operation_admissions(operation_key TEXT PRIMARY KEY, remote_id TEXT NOT NULL UNIQUE)");
    db.prepare("INSERT INTO team_operation_admissions VALUES(?,?)").run("old-exec", "e".repeat(32));
  }
  let store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json")));
  const operation = { operationId: c.operationKey, ownerScope: registration.accountScope, authGeneration: c.authGeneration, executionId: c.runId,
    workspaceEpoch: c.workspaceEpoch, grantId: c.grantId, grantRevision: String(c.workerEpoch), assignmentRevision: String(c.planVersion),
    tool: "verify_image_assets", effect: "read", canonicalPaths: [join(project, c.specPath), ...c.assets.map(a => join(project, a.path))], args: JSON.parse(golden("request")) };
  function prepare() { return store.prepareOperation(c.operationKey, c.runId, canonicalJSON(operation)); }
  function reopen() {
    db.close(); db = new DatabaseSync(dbPath) as unknown as TeamSqliteDatabase;
    store = new TeamContextStore(db, registration, new ReadOnlyTeamHandoffFile(join(project, "HANDOFF.json")));
    return store;
  }
  t.after(() => { db.close(); assert.ok(resolve(root).startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { c, registration, operation, prepare, reopen, dbPath, project, get store() { return store; }, get db() { return db; } };
}

test("self journal consumes unchanged shared golden byte and JCS digests", () => {
  const manifest = JSON.parse(golden("manifest"));
  assert.equal(manifest.synthetic_identity, true); assert.equal(manifest.new_native_execution, false);
  for (const file of manifest.files) {
    const body = golden(file.path.replace(/\.json$/, ""));
    assert.equal(Buffer.byteLength(body), file.bytes); assert.equal(teamBytesDigest(body), file.sha256); assert.equal(teamJSONDigest(body), file.jcs_sha256);
  }
  const a = parseTeamImageSelfAdmission(admissionResponse(), context());
  assert.equal(a.bindingJSON, golden("binding")); assert.notEqual(a.bindingSHA256, teamJSONDigest(a.bindingJSON));
  const receipt = parseTeamImageSelfReceipt(receiptResponse(), a, teamJSONDigest(golden("result")), "completed");
  assert.equal(receipt.receipt.binding_digest, a.bindingSHA256);
});

test("self binding rejects scope, digest, numeric, producer and complete asset mutations", () => {
  const raw = golden("binding"), c = context(), b = JSON.parse(raw);
  for (const key of ["run_id", "task_id", "grant_id", "client_instance_id", "workspace_id", "workspace_epoch", "input_snapshot_id", "bundle_digest", "policy_digest", "spec_sha256"]) {
    const changed = { ...b, [key]: key.endsWith("digest") || key.endsWith("sha256") ? "f".repeat(64) : "f".repeat(32) };
    const next = JSON.stringify(changed); assert.throws(() => parseTeamImageSelfBinding(next, teamBytesDigest(next), c, b.operation_id), key);
  }
  for (const change of [
    (v: any) => { v.artifacts = []; }, (v: any) => { v.artifacts[0].path = "assets/other.png"; },
    (v: any) => { v.artifacts[0].producer.artifact_id = null; }, (v: any) => { delete v.artifacts[0].producer.result_digest; },
    (v: any) => { v.artifacts[0].evidence_ref = "operation:" + "a".repeat(32); },
    (v: any) => { v.artifacts[0].producer.task_id = v.task_id; v.artifacts[0].producer.grant_id = "f".repeat(32); },
  ]) { const v = JSON.parse(raw); change(v); const next = JSON.stringify(v); assert.throws(() => parseTeamImageSelfBinding(next, teamBytesDigest(next), c, b.operation_id)); }
  for (const next of [raw + " ", raw.replace('"plan_version": 1', '"plan_version": 1.000000000000000001'),
    raw.replace('"plan_version": 1', '"plan_version": 1e65'), raw.replace('"mode": "self"', '"mode": "self", "mode":"self"')]) {
    assert.throws(() => parseTeamImageSelfBinding(next, next === raw + " " ? teamBytesDigest(raw) : teamBytesDigest(next), c, b.operation_id));
  }
  const integral = raw.replace('"plan_version": 1', '"plan_version": 1e0');
  assert.equal(parseTeamImageSelfBinding(integral, teamBytesDigest(integral), c, b.operation_id).plan_version, 1);
  assert.throws(() => parseTeamImageSelfAdmission(JSON.stringify({ success: true, data: { operation_id: b.operation_id, operation_key: b.operation_key, state: "admitted" } }), c));
  const dependency = JSON.parse(raw);
  dependency.artifacts[0].producer.task_id = "f".repeat(32); dependency.artifacts[0].producer.grant_id = "e".repeat(32);
  const dependencyRaw = JSON.stringify(dependency);
  assert.doesNotThrow(() => parseTeamImageSelfBinding(dependencyRaw, teamBytesDigest(dependencyRaw), c, b.operation_id), "a frozen dependency retains its own source grant");
  dependency.artifacts[0].producer = { kind: "image_artifact", task_id: b.task_id, artifact_id: "d".repeat(32), model_step_id: "e".repeat(32), source_digest: "f".repeat(64), local_commit_id: "image-local-commit" };
  dependency.artifacts[0].evidence_ref = "image-artifact:" + "d".repeat(32);
  let imageRaw = JSON.stringify(dependency);
  assert.throws(() => parseTeamImageSelfBinding(imageRaw, teamBytesDigest(imageRaw), c, b.operation_id), "self task cannot authorize its own staged Images producer");
  dependency.artifacts[0].producer.task_id = "f".repeat(32); imageRaw = JSON.stringify(dependency);
  assert.doesNotThrow(() => parseTeamImageSelfBinding(imageRaw, teamBytesDigest(imageRaw), c, b.operation_id), "frozen dependency may use the staged Images producer");
});

test("self column migration holds the SQLite writer lock and rolls back incomplete extensions", t => {
  const f = fixture(t, true);
  for (const column of ["self_binding_json", "self_binding_sha256", "self_receipt_json"]) f.db.exec(`ALTER TABLE team_operation_admissions DROP COLUMN ${column}`);
  const beforeColumns = f.db.prepare("PRAGMA table_info(team_operation_admissions)").all();
  const concurrent = new DatabaseSync(f.dbPath) as unknown as TeamSqliteDatabase;
  try {
  concurrent.exec("PRAGMA busy_timeout=0");
  let lockChecks = 0, injectFailure = true;
  const wrapped: TeamSqliteDatabase = {
    close() {},
    exec(sql) {
      if (injectFailure && sql === "ALTER TABLE team_operation_admissions ADD COLUMN self_binding_sha256 TEXT") throw new Error("injected migration failure");
      f.db.exec(sql);
    },
    prepare(sql) {
      const statement = f.db.prepare(sql);
      if (sql !== "PRAGMA table_info(team_operation_admissions)") return statement;
      return { get: (...args) => statement.get(...args), run: (...args) => statement.run(...args), all: (...args) => {
        let acquired = false;
        try { concurrent.exec("BEGIN IMMEDIATE"); acquired = true; }
        catch (error) { assert.match(String(error), /database is locked/); }
        finally { if (acquired) concurrent.exec("ROLLBACK"); }
        assert.equal(acquired, false, "another connection cannot inspect then alter from a stale schema"); lockChecks++;
        return statement.all(...args);
      } };
    },
  };
  const open = () => new TeamContextStore(wrapped, f.registration, new ReadOnlyTeamHandoffFile(join(f.project, "HANDOFF.json")));
  assert.throws(open, /injected migration failure/);
  assert.deepEqual(f.db.prepare("PRAGMA table_info(team_operation_admissions)").all(), beforeColumns, "all three additions roll back without changing existing columns");
  injectFailure = false; open();
  assert.equal(lockChecks, 2);
  new TeamContextStore(concurrent, f.registration, new ReadOnlyTeamHandoffFile(join(f.project, "HANDOFF.json")));
  const columns = concurrent.prepare("PRAGMA table_info(team_operation_admissions)").all();
  assert.deepEqual(columns.map(column => column.name).sort(), [...beforeColumns.map(column => column.name), "self_binding_json", "self_binding_sha256", "self_receipt_json"].sort());
  assert.equal(concurrent.prepare("SELECT self_binding_json FROM team_operation_admissions WHERE operation_key='old-exec'").get()!.self_binding_json, null);
  } finally { concurrent.close(); }
});

test("admission migration preserves legacy rows and freezes exact binding in existing journal", t => {
  const f = fixture(t, true);
  assert.equal(f.prepare(), "new");
  f.store.recordOperationAdmission("new-exec", "d".repeat(32));
  for (const key of ["old-exec", "new-exec"]) {
    const row = f.db.prepare("SELECT * FROM team_operation_admissions WHERE operation_key=?").get(key)!;
    assert.equal(row.self_binding_json, null); assert.equal(row.self_binding_sha256, null); assert.equal(row.self_receipt_json, null);
  }
  const a = f.store.recordImageSelfAdmission(f.c, admissionResponse());
  assert.equal(a.bindingJSON, golden("binding"));
  assert.equal(f.db.prepare("SELECT state FROM team_operations WHERE operation_id=?").get(f.c.operationKey)!.state, "prepared");
  f.reopen();
  assert.equal(f.store.imageSelfAdmission(f.c)!.bindingJSON, golden("binding"));
  assert.deepEqual(f.store.recordImageSelfAdmission(f.c, admissionResponse()), a);
  assert.throws(() => f.store.recordImageSelfAdmission(f.c, admissionResponse(JSON.stringify(JSON.parse(golden("binding"))))), /team_image_self|immutable evidence/);
  assert.throws(() => f.store.imageSelfAdmission({ ...f.c, authGeneration: "scope-other-generation" }));
  assert.equal(f.prepare(), "existing", "binding readback does not clear the original no-replay execution claim");
  assert.deepEqual(f.store.pendingOutbox(), []);
});

test("binding persistence rollback leaves no half-admission and an intent can be filled after reopen", t => {
  const f = fixture(t); f.prepare();
  assert.equal(f.store.imageSelfAdmission(f.c), undefined);
  f.reopen(); // Represents an intent whose server admission reply never arrived.
  assert.equal(f.store.imageSelfAdmission(f.c), undefined, "local recovery does not invent remote authority");
  f.db.exec("CREATE TRIGGER fail_self_binding BEFORE UPDATE OF self_binding_json ON team_operation_admissions BEGIN SELECT RAISE(ABORT,'injected persistence failure'); END");
  assert.throws(() => f.store.recordImageSelfAdmission(f.c, admissionResponse()), /injected persistence failure/);
  assert.equal(f.db.prepare("SELECT * FROM team_operation_admissions WHERE operation_key=?").get(f.c.operationKey), undefined);
  f.db.exec("DROP TRIGGER fail_self_binding");
  f.store.recordImageSelfAdmission(f.c, admissionResponse());
  f.store.finishOperation(f.c.operationKey, "unknown", '{"dispatch":"may_have_started"}');
  f.reopen();
  assert.equal(f.store.imageSelfAdmission(f.c)!.bindingJSON, golden("binding"));
  assert.equal(f.db.prepare("SELECT state FROM team_operations WHERE operation_id=?").get(f.c.operationKey)!.state, "unknown", "readback never rewinds unknown execution");
});

test("self receipt validates exact queued result then atomically acknowledges the existing outbox", t => {
  const f = fixture(t); f.prepare(); f.store.recordImageSelfAdmission(f.c, admissionResponse());
  const result = JSON.parse(golden("result"));
  const payload = JSON.stringify({ run_id: f.c.runId, operation_id: JSON.parse(golden("binding")).operation_id, client_instance_id: f.c.clientInstanceId, state: "completed", result });
  f.store.finishOperation(f.c.operationKey, "completed", canonicalJSON({ success: true, contentItems: [{ type: "inputText", text: golden("result") }], operationFacts: result.facts }));
  f.store.queueToolResult(f.c.operationKey, payload);
  f.reopen();
  for (const key of ["operation_id", "operation_key", "binding_digest", "result_digest", "state"]) {
    const bad = { ...JSON.parse(golden("receipt")), [key]: key === "state" ? "failed" : "f".repeat(64) };
    assert.throws(() => f.store.acknowledgeImageSelfReceipt(f.c, receiptResponse(bad)), key);
    assert.equal(f.store.pendingOutbox().length, 1);
  }
  const byteSHA = { ...JSON.parse(golden("receipt")), result_digest: teamBytesDigest(golden("result")) };
  assert.throws(() => f.store.acknowledgeImageSelfReceipt(f.c, receiptResponse(byteSHA)), "result uses JCS, not file SHA");
  f.db.exec("CREATE TRIGGER fail_self_ack BEFORE UPDATE OF status ON team_outbox BEGIN SELECT RAISE(ABORT,'injected ACK failure'); END");
  assert.throws(() => f.store.acknowledgeImageSelfReceipt(f.c, receiptResponse()), /injected ACK failure/);
  assert.equal(f.db.prepare("SELECT self_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(f.c.operationKey)!.self_receipt_json, null);
  f.db.exec("DROP TRIGGER fail_self_ack");
  const receipt = f.store.acknowledgeImageSelfReceipt(f.c, receiptResponse());
  assert.equal(receipt.result_digest, teamJSONDigest(golden("result"))); assert.equal(f.store.pendingOutbox().length, 0);
  f.reopen();
  assert.deepEqual(f.store.acknowledgeImageSelfReceipt(f.c, receiptResponse()), receipt);
  assert.equal(f.db.prepare("SELECT payload FROM team_outbox WHERE event_id=?").get(f.c.operationKey)!.payload, payload);
});

test("self receipt cannot promote prepared or uncertain execution or replace frozen native facts", async t => {
  const result = JSON.parse(golden("result"));
  const reply = { success: true, contentItems: [], operationFacts: result.facts };
  const cases: Array<{ name: string; state?: "completed" | "failed" | "unknown"; reply?: unknown }> = [
    { name: "prepared without a durable result" },
    { name: "unknown dispatch", state: "unknown", reply: { dispatch: "may_have_started" } },
    { name: "unknown with a success-shaped result", state: "unknown", reply },
    { name: "failed dispatch", state: "failed", reply: { dispatch: "not_started" } },
    { name: "different finalized native facts", state: "completed", reply: { ...reply, operationFacts: { ...result.facts, status: "fail" } } },
    { name: "native failure cannot become completed", state: "completed", reply: { ...reply, success: false } },
  ];
  for (const candidate of cases) await t.test(candidate.name, sub => {
    const f = fixture(sub); f.prepare(); f.store.recordImageSelfAdmission(f.c, admissionResponse());
    if (candidate.state) f.store.finishOperation(f.c.operationKey, candidate.state, canonicalJSON(candidate.reply));
    const payload = JSON.stringify({ run_id: f.c.runId, operation_id: JSON.parse(golden("binding")).operation_id,
      client_instance_id: f.c.clientInstanceId, state: "completed", result });
    f.store.queueToolResult(f.c.operationKey, payload); f.reopen();
    assert.throws(() => f.store.acknowledgeImageSelfReceipt(f.c, receiptResponse()), /immutable evidence/);
    assert.equal(f.store.pendingOutbox().length, 1);
    assert.equal(f.db.prepare("SELECT self_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(f.c.operationKey)!.self_receipt_json, null);
    assert.equal(f.db.prepare("SELECT state FROM team_operations WHERE operation_id=?").get(f.c.operationKey)!.state, candidate.state ?? "prepared");
  });
});

test("finalized native failure keeps dispatcher projection and failed wire state", t => {
  const f = fixture(t); f.prepare(); f.store.recordImageSelfAdmission(f.c, admissionResponse());
  const facts = JSON.parse(golden("result")).facts;
  const result = { success: false, facts };
  f.store.finishOperation(f.c.operationKey, "completed", canonicalJSON({ success: false, contentItems: [{ type: "inputText", text: "native diagnostic" }], operationFacts: facts }));
  f.store.queueToolResult(f.c.operationKey, JSON.stringify({ run_id: f.c.runId, operation_id: JSON.parse(golden("binding")).operation_id,
    client_instance_id: f.c.clientInstanceId, state: "failed", result }));
  const receipt = { ...JSON.parse(golden("receipt")), result_digest: teamJSONDigest(JSON.stringify(result)), state: "failed" };
  f.reopen(); assert.deepEqual(f.store.acknowledgeImageSelfReceipt(f.c, receiptResponse(receipt)), receipt);
  assert.equal(f.store.pendingOutbox().length, 0);
  assert.equal(f.db.prepare("SELECT state FROM team_operations WHERE operation_id=?").get(f.c.operationKey)!.state, "completed", "gate completion means callback returned, not success=true");
});

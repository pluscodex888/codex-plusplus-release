import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { DatabaseSync } from "node:sqlite";
import childProcess from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TEAM_CONTEXT_PROTOCOL, type TeamControlRequest, type TeamControlResponse, type TeamControlTransport } from "../src/team/team-control-protocol";
import { TeamVisualOperationStartJournal, beginTeamVisualOperation, readTeamVisualOperationStart, recoverTeamVisualOperationStarts, teamVisualExecution,
  type TeamVisualOperationStartContext } from "../src/team/team-visual-operation-start";
import { teamFixedWriteAvailable, teamFixedWriteCapabilities } from "../src/team/team-native-fixed-write";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamContextStore } from "../src/team/team-context-store";
import type { TeamRoleAttempt } from "../src/team/team-role-attempt-store";
import type { TeamProtectedGrantBinding } from "../src/team/team-protected-grant";

const sharedRaw = readFileSync(resolve(__dirname, "../../installer/assets/windows-multinode-proxy/testdata/visual-operation-begin-v1.json"));
const shared = JSON.parse(sharedRaw.toString("utf8"));
const identity = { accountScope: "1".repeat(64), workspaceId: "workspace-original", workspaceEpoch: "epoch-original" };
const original: TeamVisualOperationStartContext = { operationKey: "2".repeat(64), operationId: shared.begin_body.operation_id,
  runId: "a".repeat(32), taskId: "d".repeat(32), grantId: shared.begin_body.grant_id,
  clientInstanceId: shared.begin_body.client_instance_id, bindingDigest: shared.begin_body.binding_digest,
  requestDigest: shared.begin_body.request_digest };
const grantToken = shared.begin_body.grant_token as string;
const response = (body: unknown, status = 200): TeamControlResponse => ({ status, body: Buffer.from(JSON.stringify(body)) });
const first = () => response(shared.first_response);
const started = () => response(shared.read_started_response);
const notStarted = () => response(shared.read_not_started_response);

function fixture(t: TestContext) {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const directory = mkdtempSync(join(temp, "operation-start-")), file = join(directory, "sync.sqlite"), live = new Set<DatabaseSync>();
  const open = () => { const db = new DatabaseSync(file); live.add(db);
    db.exec("PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;"); return db; };
  const close = (db: DatabaseSync) => { if (live.delete(db)) db.close(); };
  const journalFor = (db: DatabaseSync, scope = identity) => new TeamVisualOperationStartJournal(db as unknown as TeamSqliteDatabase, scope);
  const db = open(), journal = journalFor(db);
  t.after(() => { for (const connection of live) connection.close(); live.clear();
    assert.ok(resolve(directory).startsWith(temp + "\\")); rmSync(directory, { recursive: true, force: true }); });
  return { db, file, directory, journal, open, close, journalFor };
}

function recoveryFixture(t: TestContext) {
  const f = fixture(t), registration = { ...identity, projectKey: "project-original", physical: resolvePhysicalWorkspace(f.directory) };
  const store = new TeamContextStore(f.db as unknown as TeamSqliteDatabase, registration, {
    externalWriterCASVerified: false, read: () => null, compareAndReplace: () => assert.fail("recovery cannot publish HANDOFF"),
    inspectCommit: () => assert.fail("start recovery cannot claim file completion"),
  });
  const scope = { ...identity, authGeneration: 1, physicalWorkspaceId: registration.physical.physicalId,
    projectKey: registration.projectKey, clientInstanceId: original.clientInstanceId };
  const binding: TeamProtectedGrantBinding = { ...scope, runId: original.runId, taskId: original.taskId, grantId: original.grantId,
    threadGeneration: "thread-generation-original", runVersion: 1, workerEpoch: 1, role: "developer", model: "fixture-model",
    reasoningEffort: "high", bundleDigest: "5".repeat(64), capabilitiesDigest: "6".repeat(64), allowedTools: ["write_file"], writePaths: ["design.json"] };
  const attempt: TeamRoleAttempt = { id: "attempt-original", threadGeneration: binding.threadGeneration, scope,
    seed: { runId: original.runId, taskId: original.taskId, runVersion: 1, workerEpoch: 1, role: binding.role, bundleRaw: "{}", historyRaw: "[]" },
    state: "unknown", grant: { binding, reference: { ref: "no-live-credential", bindingDigest: teamBytesDigest(canonicalJSON(binding)) },
      grantSnapshot: { visual_execution: shared.descriptor, expires_at: 1 } } };
  const run = { id: original.runId, client_instance_id: original.clientInstanceId, workspace_id: identity.workspaceId,
    workspace_epoch: identity.workspaceEpoch, version: 1, worker_epoch: 1, state: "stopped", tasks: [{ id: original.taskId, role_key: binding.role, state: "canceled" }] };
  const abort = new AbortController();
  return { ...f, store, attempt, run, abort };
}

function transport(handler: (request: TeamControlRequest) => Promise<TeamControlResponse> | TeamControlResponse): TeamControlTransport {
  return { teamContextCapabilities: async () => [TEAM_CONTEXT_PROTOCOL], teamControl: async request => handler(request) };
}
function begin(journal: TeamVisualOperationStartJournal, wire: TeamControlTransport, check = () => {}, signal?: AbortSignal) {
  return beginTeamVisualOperation({ context: original, journal, transport: wire, grantToken, check, signal });
}

test("shared NA/Linux descriptor bytes retain strict shape, duplicate-key rejection and legacy omission", async t => {
  assert.equal(teamBytesDigest(sharedRaw), "eeb5fdd27aa91eea16a727ee88eca1a126fa505847b1d0531008ed328d56dd57");
  assert.equal(teamVisualExecution(undefined), undefined);
  const descriptor = teamVisualExecution(shared.descriptor)!;
  assert.deepEqual(descriptor, shared.descriptor); assert.ok(Object.isFrozen(descriptor)); assert.notEqual(descriptor, shared.descriptor);
  // The public fixture intentionally contains a duplicate property. Preserve
  // each raw descriptor rather than erase that evidence with JSON.parse.
  const source = sharedRaw.toString("utf8"), section = source.split('"invalid_descriptors": [')[1].split("\n  ],")[0];
  const cases = section.split("\n").map(line => line.trim().replace(/,$/, "")).filter(Boolean);
  assert.equal(cases.length, 10);
  for (const [index, raw] of cases.entries()) await t.test(String(index), () => {
    assert.throws(() => teamVisualExecution(parseTeamJSON(raw)));
  });
});

test("SQLite stores request before permission and permits exactly one fresh dispatch claim", t => {
  const f = fixture(t), c = structuredClone(original);
  f.journal.request(c); c.bindingDigest = "f".repeat(64);
  assert.deepEqual(f.journal.read(original.operationKey)?.context, original, "caller mutation cannot change the durable request");
  assert.equal(f.journal.read(original.operationKey)?.state, "start_requested");
  assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
  assert.throws(() => f.journal.request(original), /reconcile_required/);
  assert.throws(() => f.journal.authorize({ ...original, requestDigest: "e".repeat(64) }, first()), /invalid/);
  f.journal.authorize(original, first());
  assert.equal(f.journal.read(original.operationKey)?.state, "start_authorized");
  assert.throws(() => f.journal.authorize(original, first()), /invalid/);
  f.journal.claimDispatch(original);
  assert.equal(f.journal.read(original.operationKey)?.state, "dispatch_claimed");
  assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
  const row = f.db.prepare("SELECT raw,raw_sha256 FROM team_visual_operation_starts").get()!;
  assert.equal(teamBytesDigest(String(row.raw)), row.raw_sha256);
});

test("a second real SQLite connection and reopened journal cannot reconstruct fresh permission", t => {
  const f = fixture(t), secondDB = f.open(), second = f.journalFor(secondDB);
  f.journal.request(original); f.journal.authorize(original, first());
  assert.equal(second.read(original.operationKey)?.state, "start_authorized");
  assert.throws(() => second.claimDispatch(original), /reconcile_required/);
  assert.throws(() => second.request(original), /reconcile_required/);
  assert.throws(() => second.request({ ...original, operationKey: "3".repeat(64) }), /UNIQUE/,
    "a different local key cannot duplicate the original admitted operation");
  f.close(f.db); f.close(secondDB);
  const restarted = f.journalFor(f.open());
  assert.equal(restarted.read(original.operationKey)?.state, "start_authorized");
  assert.throws(() => restarted.claimDispatch(original), /reconcile_required/);
  assert.throws(() => restarted.authorize(original, first()), /invalid/);
  assert.equal(restarted.observe(original.operationKey, started()).may_execute, false);
  assert.throws(() => restarted.claimDispatch(original), /reconcile_required/);
});

test("concurrent Begin callers persist one request and send exactly one POST", async t => {
  const f = fixture(t), peer = f.journalFor(f.open()), requests: TeamControlRequest[] = [];
  let release!: (value: TeamControlResponse) => void, sent!: () => void;
  const posted = new Promise<void>(resolve => { sent = resolve; });
  const wire = transport(request => { requests.push(request);
    assert.equal(peer.read(original.operationKey)?.state, "start_requested");
    sent(); return new Promise<TeamControlResponse>(resolve => { release = resolve; }); });
  const pending = begin(f.journal, wire); await posted;
  await assert.rejects(begin(peer, wire), /reconcile_required/);
  assert.equal(requests.length, 1); release(first()); await pending;
  assert.equal(f.journal.read(original.operationKey)?.state, "dispatch_claimed");
  await assert.rejects(begin(f.journal, wire), /reconcile_required/); assert.equal(requests.length, 1);
});

test("lost Begin ACK survives restart and reads the original start fact without another POST or token on disk", async t => {
  const f = fixture(t), requests: TeamControlRequest[] = [];
  const wire = transport(request => { requests.push(request);
    if (request.action === "operation_begin") {
      assert.equal(f.journal.read(original.operationKey)?.state, "start_requested");
      assert.equal(request.runId, original.runId); assert.equal(request.candidateId, undefined);
      assert.deepEqual(JSON.parse(Buffer.from(request.body!).toString()), shared.begin_body);
      throw Error("synthetic ACK lost after server start");
    }
    assert.equal(request.action, "operation_start_read"); assert.equal(request.runId, original.runId);
    assert.equal(request.candidateId, original.operationId); assert.equal(request.body, undefined);
    return started();
  });
  await assert.rejects(begin(f.journal, wire), /ACK lost/);
  await assert.rejects(begin(f.journal, wire), /reconcile_required/);
  f.close(f.db); const db = f.open(), restarted = f.journalFor(db);
  const fact = await readTeamVisualOperationStart({ operationKey: original.operationKey, journal: restarted, transport: wire, check: () => {} });
  assert.deepEqual(fact, shared.read_started_response.data); assert.equal(fact.may_execute, false);
  assert.equal(restarted.read(original.operationKey)?.state, "start_requested");
  assert.throws(() => restarted.claimDispatch(original), /reconcile_required/);
  await assert.rejects(begin(restarted, wire), /reconcile_required/);
  assert.deepEqual(requests.map(request => request.action), ["operation_begin", "operation_start_read"]);
  for (const row of db.prepare("SELECT raw FROM team_visual_operation_starts").all()) {
    assert.ok(!String(row.raw).includes(grantToken)); assert.ok(!String(row.raw).includes("grant_token"));
  }
  for (const path of [f.file, f.file + "-wal"]) if (existsSync(path))
    assert.equal(readFileSync(path).includes(Buffer.from(grantToken)), false, "synthetic grant secret must not reach database pages");
});

test("read-only observations may advance from absent to started but cannot erase or replace a known start", t => {
  const f = fixture(t); f.journal.request(original);
  assert.deepEqual(f.journal.observe(original.operationKey, notStarted()), shared.read_not_started_response.data);
  assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
  assert.throws(() => f.journal.authorize(original, first()), /invalid/, "a read result cannot be upgraded to a recovered permission");
  f.journal.observe(original.operationKey, started());
  for (const reply of [notStarted(), response({ success: true, data: { ...shared.read_started_response.data, start_id: "6".repeat(32) } }),
    response({ success: true, data: { ...shared.read_started_response.data, started_at_ms: 1790900000124 } })])
    assert.throws(() => f.journal.observe(original.operationKey, reply), /invalid/);
  assert.deepEqual(f.journal.read(original.operationKey)?.observation, shared.read_started_response.data);
  assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
});

test("Begin response rejects nonexact shape, lossy integer tokens, bad UTF-8 and over-budget bytes", async t => {
  const f = fixture(t); f.journal.request(original);
  const raw = JSON.stringify(shared.first_response), changed = (patch: Record<string, unknown>) => response({ success: true, data: { ...shared.first_response.data, ...patch } });
  const cases: [string, TeamControlResponse][] = [
    ["conflict", response(shared.first_response, 409)], ["empty", { status: 200, body: Buffer.alloc(0) }],
    ["size", { status: 200, body: Buffer.alloc(16385, 32) }], ["utf8", { status: 200, body: Buffer.from([0xff]) }],
    ["null", response({ success: true, data: null })], ["array", response({ success: true, data: [] })],
    ["unknown-envelope", response({ ...shared.first_response, message: "unexpected" })],
    ["unknown-data", changed({ extra: true })], ["wrong-operation", changed({ operation_id: "c".repeat(32) })],
    ["not-permission", changed({ may_execute: false })], ["null-time", changed({ started_at_ms: null })],
    ["zero-time", changed({ started_at_ms: 0 })], ["uppercase-start", changed({ start_id: "A".repeat(32) })],
    ["missing-field", response({ success: true, data: { operation_id: original.operationId, start_id: "7".repeat(32), started_at_ms: 1 } })],
    ["duplicate", { status: 200, body: Buffer.from(raw.replace('"may_execute":true', '"may_execute":true,"may_execute":true')) }],
    ...["1.0000000000000001", "9007199254740993", "1e0", "-1"].map(token => [token,
      { status: 200, body: Buffer.from(raw.replace("1790900000123", token)) }] as [string, TeamControlResponse]),
  ];
  for (const [name, reply] of cases) await t.test(name, () => {
    assert.throws(() => f.journal.authorize(original, reply));
    assert.equal(f.journal.read(original.operationKey)?.state, "start_requested");
    assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
  });
  f.journal.authorize(original, first()); f.journal.claimDispatch(original);
});

test("start read rejects permission-shaped and contradictory absence responses", async t => {
  const f = fixture(t); f.journal.request(original);
  const data = shared.read_not_started_response.data;
  const cases: [string, TeamControlResponse][] = [
    ["permission", first()], ["read-may-execute", response({ success: true, data: { ...data, may_execute: true } })],
    ["absence-start-id", response({ success: true, data: { ...data, start_id: "7".repeat(32) } })],
    ["absence-time", response({ success: true, data: { ...data, started_at_ms: 1 } })],
    ["unknown-state", response({ success: true, data: { ...data, state: "approved" } })],
    ["wrong-operation", response({ success: true, data: { ...data, operation_id: "c".repeat(32) } })],
    ["started-without-fact", response({ success: true, data: { ...data, state: "started" } })],
    ["http-failure", response(shared.read_started_response, 404)],
  ];
  for (const [name, reply] of cases) await t.test(name, () => {
    assert.throws(() => f.journal.observe(original.operationKey, reply));
    assert.equal(f.journal.read(original.operationKey)?.observation, undefined);
  });
});

test("owner, workspace and epoch isolate persisted starts; unrelated registration fields do not alter scope", async t => {
  const f = fixture(t); f.journal.request(original);
  for (const [field, value] of [["accountScope", "4".repeat(64)], ["workspaceId", "workspace-other"], ["workspaceEpoch", "epoch-other"]] as const)
    await t.test(field, () => {
      const other = f.journalFor(f.db, { ...identity, [field]: value });
      assert.equal(other.read(original.operationKey), undefined);
      assert.throws(() => other.observe(original.operationKey, started()), /invalid/);
      assert.throws(() => other.claimDispatch(original), /reconcile_required/);
      other.request(original); assert.equal(other.read(original.operationKey)?.state, "start_requested");
    });
  const fullRegistration = { ...identity, projectKey: "project", physical: { canonicalRoot: "synthetic-only", physicalId: "5".repeat(64) } };
  assert.deepEqual(f.journalFor(f.db, fullRegistration).read(original.operationKey)?.context, original);
});

test("cancellation and owner changes across capability and response awaits never produce fresh permission", async t => {
  for (const timing of ["before", "capability", "response"] as const) await t.test(timing, async t => {
    const f = fixture(t), abort = new AbortController(), requests: TeamControlRequest[] = [];
    let current = true;
    const check = () => { if (!current) throw Error("owner changed"); };
    if (timing === "before") abort.abort(Error("already canceled"));
    const wire: TeamControlTransport = { teamContextCapabilities: async () => {
      if (timing === "capability") current = false; return [TEAM_CONTEXT_PROTOCOL];
    }, teamControl: async request => { requests.push(request); if (timing === "response") abort.abort(Error("canceled after start")); return first(); } };
    await assert.rejects(begin(f.journal, wire, check, abort.signal));
    assert.equal(requests.length, timing === "response" ? 1 : 0);
    assert.equal(f.journal.read(original.operationKey)?.state, timing === "before" ? undefined : "start_requested");
    assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
    if (timing !== "before") await assert.rejects(begin(f.journal, transport(() => { throw Error("must not resend"); })), /reconcile_required/);
  });
});

test("actual role start recovery uses only original read selectors and reuses known facts without a token or attempt upgrade", async t => {
  const f = recoveryFixture(t), requests: TeamControlRequest[] = [], before = canonicalJSON(f.attempt);
  f.journal.request(original);
  f.journal.request({ ...original, operationKey: "3".repeat(64), operationId: "e".repeat(32), grantId: "f".repeat(32) });
  f.journal.request({ ...original, operationKey: "4".repeat(64), operationId: "1".repeat(32), runId: "f".repeat(32) });
  assert.deepEqual(f.journal.forGrant(original.runId, original.grantId).map(row => row.context), [original]);
  t.mock.method(f.store, "roleExecutionJournal", () => assert.fail("readonly recovery must not restore a grant or mutate a role attempt"));
  t.mock.method(childProcess, "spawn", () => assert.fail("readonly recovery must not launch a writer"));
  t.mock.method(childProcess, "spawnSync", () => assert.fail("readonly recovery must not launch or probe a writer"));
  const wire = transport(request => { requests.push(request);
    assert.deepEqual(request, { action: "operation_start_read", runId: original.runId, candidateId: original.operationId, body: undefined });
    return started(); });
  const input = { attempt: f.attempt, run: f.run, store: f.store, authGeneration: 1, transport: wire,
    signal: f.abort.signal, assertScope: () => {} };
  await recoverTeamVisualOperationStarts(input);
  assert.deepEqual(f.store.visualOperationStartJournal().read(original.operationKey)?.observation, shared.read_started_response.data);
  assert.equal(canonicalJSON(f.attempt), before); assert.equal(f.attempt.state, "unknown");
  assert.throws(() => f.store.visualOperationStartJournal().claimDispatch(original), /reconcile_required/);
  await recoverTeamVisualOperationStarts(input);
  assert.equal(requests.length, 1, "an immutable started observation is reused without polling or another Begin");
  assert.equal(canonicalJSON(f.attempt), before);
  assert.equal(f.journal.read("3".repeat(64))?.observation, undefined);
  assert.equal(f.journal.read("4".repeat(64))?.observation, undefined);
});

test("actual role start recovery refuses mismatched frozen owner, workspace, epoch, task and device before I/O", async t => {
  for (const field of ["accountScope", "workspaceId", "workspaceEpoch", "physicalWorkspaceId", "projectKey", "authGeneration",
    "run-workspace", "run-epoch", "run-device", "run-task", "binding-digest", "revoked-owner", "aborted-observer"] as const)
    await t.test(field, async t => {
      const f = recoveryFixture(t); f.journal.request(original);
      const b = f.attempt.grant!.binding;
      if (field === "authGeneration") b.authGeneration = 2;
      else if (field === "run-workspace") f.run.workspace_id = "other-workspace";
      else if (field === "run-epoch") f.run.workspace_epoch = "other-epoch";
      else if (field === "run-device") f.run.client_instance_id = "other-device";
      else if (field === "run-task") f.run.tasks[0].id = "e".repeat(32);
      else if (field === "binding-digest") f.attempt.grant!.grantSnapshot.visual_execution = { ...shared.descriptor, binding_digest: "e".repeat(64) };
      else if (field === "revoked-owner") f.store.freezeAuth("scope-1", "synthetic revocation");
      else if (field === "aborted-observer") f.abort.abort(Error("observer closed"));
      else b[field] = "different";
      let calls = 0;
      await assert.rejects(recoverTeamVisualOperationStarts({ attempt: f.attempt, run: f.run, store: f.store, authGeneration: 1,
        transport: transport(() => { calls++; return started(); }), signal: f.abort.signal,
        assertScope: () => { if (field === "revoked-owner") throw Error("current authenticated owner was revoked"); } }));
      assert.equal(calls, 0); assert.equal(f.journal.read(original.operationKey)?.observation, undefined);
      assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
    });
});

test("read-only role recovery rechecks its observer after await and never persists a stale returned start", async t => {
  const f = recoveryFixture(t); f.journal.request(original); let current = true, calls = 0;
  await assert.rejects(recoverTeamVisualOperationStarts({ attempt: f.attempt, run: f.run, store: f.store, authGeneration: 1,
    transport: transport(() => { calls++; current = false; return started(); }), signal: f.abort.signal,
    assertScope: () => { if (!current) throw Error("owner changed during read"); } }), /owner changed/);
  assert.equal(calls, 1); assert.equal(f.journal.read(original.operationKey)?.observation, undefined);
  assert.equal(f.attempt.state, "unknown"); assert.throws(() => f.journal.claimDispatch(original), /reconcile_required/);
});

test("actual new and old fixed-write Workers distinguish Begin capability without breaking old write capability", () => {
  const current = "D:/team-scratch/team-windows-operation-begin-control-20261002/operation-begin-worker.exe";
  const old = "D:/team-scratch/team-fixed-write-win-20261002/fixed-write-worker.exe";
  assert.deepEqual(teamFixedWriteCapabilities(current), { available: true, visualOperationBegin: true });
  assert.deepEqual(teamFixedWriteCapabilities(old), { available: true, visualOperationBegin: false });
  assert.equal(teamFixedWriteAvailable(old), true);
  assert.deepEqual(teamFixedWriteCapabilities(), { available: false, visualOperationBegin: false });
  assert.deepEqual(teamFixedWriteCapabilities("worker.exe"), { available: false, visualOperationBegin: false });
});

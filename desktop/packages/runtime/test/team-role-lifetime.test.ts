import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamRoleDeadline, bindTeamRoleLifetimeClock, teamRoleLifetime, verifyTeamRoleLifetimeBinding, TEAM_ROLE_LIFETIME_SCHEMA } from "../src/team/team-role-lifetime";
import { typedTeamClient } from "../src/team/team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "../src/team/team-control-protocol";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import { TeamOwnedTools } from "../src/team/team-owned-tools";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { TeamProtectedGrantStore } from "../src/team/team-protected-grant";
import { TeamRoleAttemptStore } from "../src/team/team-role-attempt-store";
import { TeamImageRoleExecutor } from "../src/team/team-image-role-executor";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { parseTeamServerBudget } from "../src/team/team-public-runtime";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import { TeamGrantRequestJournal } from "../src/team/team-grant-request-journal";
import { TeamGrantRequestClient } from "../src/team/team-grant-request-client";
import { decodeDispatchRecord, type TeamDispatchInboxScope } from "../src/team/team-dispatch-inbox-store";

const flush = async () => { for (let i = 0; i < 50; i++) await Promise.resolve(); };
const schema = TEAM_ROLE_LIFETIME_SCHEMA;
const id = (char: string) => char.repeat(32);
const reply = (data: unknown) => ({ status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) });
async function fresh(value: Record<string, unknown>) {
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => reply(value) };
  const response = await typedTeamClient(transport)("grant_issue", Buffer.from("{}"), { runId: String(value.run_id) });
  const grant = decodeTeamControlJSON(response).data as Record<string, unknown>;
  bindTeamRoleLifetimeClock(grant, response); return grant;
}
function clock(t: TestContext) {
  t.mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  let now = 0; t.mock.method(performance, "now", () => now);
  return async (ms: number) => { now += ms; t.mock.timers.tick(ms); await flush(); };
}

test("lifetime strict binding rejects missing changed unsafe or unnegotiated wire", async t => {
  const advance = clock(t), life = { schema, hard_deadline_at: 100 };
  for (const value of [null, {}, { ...life, extra: 1 }, { ...life, schema: "other" }, { ...life, hard_deadline_at: 0 },
    { ...life, hard_deadline_at: Number.MAX_SAFE_INTEGER + 1 }, { ...life, hard_deadline_at: "100" }]) assert.throws(() => teamRoleLifetime(value), /invalid/);
  assert.throws(() => verifyTeamRoleLifetimeBinding({ deadline: 100, execution_lifetime: life }, {}), /binding_changed/);
  assert.throws(() => verifyTeamRoleLifetimeBinding({ deadline: 101, execution_lifetime: life }, { execution_lifetime: life }), /binding_changed/);
  const grant = await fresh({ run_id: id("a"), task_id: id("b"), grant_id: id("c"), bundle_digest: "d".repeat(64), execution_lifetime: life, server_now: 97 });
  assert.throws(() => new TeamRoleDeadline(JSON.parse(JSON.stringify(grant)), new AbortController().signal), /fresh_observation_required/);
  const deadline = new TeamRoleDeadline(grant, new AbortController().signal);
  await advance(2000); assert.throws(() => deadline.check(), /expired/); deadline.dispose();
  delete grant.server_now; assert.throws(() => new TeamRoleDeadline(grant, new AbortController().signal), /invalid/);
});

test("lifetime server capability absent remains old budget and malformed policy fails closed", () => {
  const data = { context_execution: { protocol: "team-context/v1", enabled: true } as Record<string, unknown>, default_budget: {
    configured: true, source: "server_default", policy_version: "a".repeat(64), max_model_steps: 3, max_cost_quota: 10 } };
  const response = () => ({ status: 200, body: JSON.stringify({ success: true, data }) });
  assert.equal(Object.hasOwn(parseTeamServerBudget(response()), "roleLifetime"), false);
  data.context_execution.role_lifetime = { schema, enabled: true }; assert.equal(parseTeamServerBudget(response()).roleLifetime, true);
  data.context_execution.role_lifetime = { schema, enabled: false }; assert.throws(() => parseTeamServerBudget(response()), /invalid/);
});

function fixture(t: TestContext, lifetime = true, art = false) {
  const root = mkdtempSync(join(resolve(process.env.TEMP!), "role-life-")); assert.match(root, /^D:\\team-scratch\\/i);
  const project = join(root, "project"); mkdirSync(project); const physical = resolvePhysicalWorkspace(project), account = "a".repeat(64);
  let raw: string | null = null;
  const file = { externalWriterCASVerified: false, read: () => raw, compareAndReplace: () => "unknown" as const,
    inspectCommit: () => "durably_applied" as const, createIfAbsent: (_id: string, next: string) => { raw = next; return "applied" as const; } };
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope: account,
    openDatabase: path => new DatabaseSync(path) as unknown as TeamSqliteDatabase, createFile: () => file });
  const workspace = registry.open(physical, "execution", () => {}), store = workspace.store, r = store.registration;
  const grants = new TeamProtectedGrantStore((store as any).db, { dpapiTransform: (_mode, input) => Buffer.from(input.map(n => n ^ 0x5a)) });
  const attempts = new TeamRoleAttemptStore((store as any).db, { accountScope: account, authGeneration: 1, workspaceId: r.workspaceId,
    workspaceEpoch: r.workspaceEpoch, physicalWorkspaceId: physical.physicalId, projectKey: r.projectKey, clientInstanceId: workspace.clientInstanceId }, grants);
  t.mock.method(store, "roleExecutionJournal", () => ({ grants, attempts }));
  const caps = lifetime ? { role_lifetime: { schema } } : {}, cap = teamBytesDigest(canonicalJSON(caps));
  t.mock.method(store, "acceptedDispatchContext", () => ({ envelope: { tools_capabilities: caps, capabilities_digest: cap }, receipt: {} as never }));
  const now = Math.floor(Date.now() / 1000), runId = id("b"), taskId = id("c"), grantId = id("d"), role = art ? "art" : "programmer";
  const policy = { schema, hard_deadline_at: now + 62 };
  const content = { ready: true, run_id: runId, task_id: taskId, project_id: id("f"), input_snapshot_id: id("e"), deadline: now + 62,
    role_snapshot: { role_key: role, effective_model: "synthetic-model", reasoning_effort: "low" }, ...(lifetime ? { execution_lifetime: policy } : {}) };
  const bundle = { ...content, bundle_digest: teamBytesDigest(canonicalJSON(content)) };
  const source: Record<string, unknown> = { run_id: runId, task_id: taskId, grant_id: grantId, token: "synthetic-credential-original",
    client_instance_id: workspace.clientInstanceId, model: "synthetic-model", reasoning_effort: "low", workspace_id: r.workspaceId,
    workspace_epoch: r.workspaceEpoch, capabilities_digest: cap, worker_epoch: 1, run_version: 1, expires_at: now + 600,
    bundle_digest: bundle.bundle_digest, allowed_tools: [], write_paths: art ? ["assets"] : [], ...(lifetime ? { execution_lifetime: policy, server_now: now } : {}) };
  let renews = 0, starts = 0, stops = 0, forwards = 0, ready!: () => void;
  const entered = new Promise<void>(resolve => { ready = resolve; });
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    if (request.action === "run_get") return reply({ id: runId, session_id: "thread", client_instance_id: workspace.clientInstanceId,
      workspace_id: r.workspaceId, workspace_epoch: r.workspaceEpoch, version: 1, worker_epoch: 1, state: "running", tasks: [{ id: taskId, role_key: role }] });
    assert.equal(request.action, "grant_issue"); renews++; return reply({ ...source, expires_at: now + 1000 });
  } };
  t.mock.method(OwnedTeamAppServer.prototype, "start", async () => { starts++; });
  t.mock.method(OwnedTeamAppServer.prototype, "createRoleThread", async () => "f685c4fe-a8e6-417b-ad17-39e5cf268b91");
  t.mock.method(OwnedTeamAppServer.prototype, "startTurn", async () => { ready(); return "native-turn"; });
  t.mock.method(OwnedTeamAppServer.prototype, "close", () => {});
  t.mock.method(OwnedTeamAppServer.prototype, "interrupt", async () => {});
  t.mock.method(OwnedTeamAppServer.prototype, "stop", async function (this: OwnedTeamAppServer) {
    stops++; return { runtimeInstanceId: this.runtimeInstanceId, exitCode: 0, signal: null, observedAtMs: Date.now() }; });
  t.mock.method(TeamOwnedTools.prototype, "stopNativeFileBrokers", async () => {});
  const signal = new AbortController();
  const executor = new TeamOwnedRoleExecutor({ executable: join(root, "unused.exe"), nodeExecutable: process.execPath, accountHome: join(root, "home"),
    workspace, binding: { ownerScope: { accountScope: account, generation: 1 }, threadId: "thread", physical } as PublicTeamBinding,
    transport, capabilitiesDigest: cap, assertScope() {}, forward: async () => { forwards++; throw Error("unexpected-model"); } });
  const input = { run: { id: runId, version: 1, worker_epoch: 1 }, task: { id: taskId, role_key: role }, bundle, grant: source, historyRaw: "[]", signal: signal.signal };
  t.after(() => registry.close());
  return { root, registry, workspace, store, grants, attempts, source, bundle, input, entered, ready, signal, transport, cap, runId,
    execute: () => executor.execute(input), calls: () => ({ renews, starts, stops, forwards }), now,
    database: teamContextPaths(root, account, r.workspaceId).databasePath };
}

test("lifetime actual text executor stops without terminal despite successful renewals and wall rollback", async t => {
  const advance = clock(t), f = fixture(t); f.input.grant = await fresh(f.source);
  const ended = assert.rejects(f.execute(), /lifetime_expired/); await f.entered; await flush();
  await advance(30000); assert.equal(f.calls().renews, 1);
  t.mock.method(Date, "now", () => (f.now - 3600) * 1000);
  await advance(30000); assert.equal(f.calls().renews, 2);
  await advance(1000); await ended;
  assert.equal(f.calls().stops, 1); assert.equal(f.calls().forwards, 0);
  const attempt = f.attempts.listRun(f.runId)[0]; assert.equal(attempt.state, "unknown"); assert.equal(attempt.cleanup?.state, "complete");
  const observer = new DatabaseSync(f.database);
  try { assert.equal(observer.prepare("SELECT count(*) AS n FROM team_role_attempts").get()!.n, 1); } finally { observer.close(); }
  await assert.rejects(f.execute(), /recovery_required/); assert.equal(f.calls().starts, 1, "unknown original cannot start a new native generation");
});

test("lifetime ordinary legacy executor retains renewable admission deadline semantics", async t => {
  const advance = clock(t), f = fixture(t, false);
  const ended = assert.rejects(f.execute(), /fixture-stop/); await f.entered;
  await advance(90000); assert.ok(f.calls().renews >= 1); assert.equal(f.calls().stops, 0);
  f.signal.abort(Error("fixture-stop")); await ended;
});

test("lifetime text rejects unnegotiated and persisted clocks before native start", async t => {
  clock(t); const f = fixture(t); f.input.grant = await fresh(f.source);
  t.mock.method(f.store, "acceptedDispatchContext", () => ({ envelope: { tools_capabilities: {}, capabilities_digest: f.cap }, receipt: {} as never }));
  await assert.rejects(f.execute(), /not_negotiated/); assert.equal(f.calls().starts, 0);
  t.mock.method(f.store, "acceptedDispatchContext", () => ({ envelope: { tools_capabilities: { role_lifetime: { schema } }, capabilities_digest: f.cap }, receipt: {} as never }));
  f.input.grant = JSON.parse(JSON.stringify(f.input.grant)); await assert.rejects(f.execute(), /fresh_observation_required/); assert.equal(f.calls().starts, 0);
});

test("lifetime image hanging forward keeps SQLite hold until callbacks actually settle then restart never resends", async t => {
  const advance = clock(t), f = fixture(t, true, true); f.input.grant = await fresh(f.source);
  const journal = f.store.imageRoleJournal(f.workspace.clientInstanceId);
  let release!: (response: Response) => void, sends = 0, commits = 0;
  const image = new TeamImageRoleExecutor({ journal, grants: f.grants, authGeneration: 1, threadId: "thread", capabilitiesDigest: f.cap,
    transport: f.transport, assertAuthority() { f.workspace.assertWriteOwnership(); }, assertLifetimeNegotiated() {},
    retainCleanup: () => f.workspace.retainCleanup!(), saveHistory() {}, files: { async commit() { commits++; throw Error("unexpected-write"); }, async verify() {} },
    forward: async () => { sends++; f.ready(); return new Promise<Response>(resolve => { release = resolve; }); } });
  const ended = assert.rejects(image.execute(f.input), /lifetime_expired/); await f.entered;
  await advance(61000); await advance(9000); await ended;
  const attempt = journal.pending(f.runId)[0]; assert.equal(attempt.state, "sent");
  assert.equal(JSON.parse(journal.get(attempt.id, "lifetime-cleanup")!).callbacks_joined, false);
  await assert.rejects(image.execute(f.input), /recovery_required/); assert.equal(sends, 1);
  f.workspace.close(false); f.registry.close(); assert.equal(journal.pending(f.runId).length, 1, "unjoined image owns the original database hold");
  release(new Response(JSON.stringify({ data: [] }), { headers: { "X-AiOpenTool-Team-Step-Id": id("e") } })); await flush();
  assert.equal(commits, 0); assert.equal(sends, 1); assert.throws(() => journal.pending(f.runId), /closed|not open|open database/i);
  const db = new DatabaseSync(f.database);
  try {
    assert.equal(db.prepare("SELECT state FROM team_image_role_attempts WHERE id=?").get(attempt.id)!.state, "sent");
    assert.equal(db.prepare("SELECT count(*) AS n FROM team_image_role_facts WHERE fact_key='response'").get()!.n, 0);
  } finally { db.close(); }
});

test("lifetime recovery SQLite original request restores only through fresh network and claimed unknown never resends", async t => {
  clock(t);
  const root = mkdtempSync(join(resolve(process.env.TEMP!), "lifetime-grant-")), path = join(root, "sync.sqlite");
  const scope: TeamDispatchInboxScope = { accountScope: "a".repeat(64), authGeneration: "1", projectId: id("b"), projectKey: "project",
    physicalWorkspaceId: "c".repeat(64), workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client",
    threadId: "thread", sessionId: "thread", runId: id("d"), runVersion: "1", workerEpoch: "2" };
  const envelope = { protocol_version: 1, run_id: scope.runId, task_id: id("e"), client_instance_id: scope.clientInstanceId,
    session_id: scope.sessionId, workspace_epoch: scope.workspaceEpoch, run_version: 1, worker_epoch: 2, task_revision: 3,
    role_key: "programmer", model: "synthetic-model", reasoning_effort: "low", bundle_id: id("1"), bundle_digest: "2".repeat(64),
    input_snapshot_id: id("3"), config_snapshot_digest: "4".repeat(64), goal_anchor_digest: "5".repeat(64) };
  const raw = JSON.stringify({ ID: id("f"), RunID: scope.runId, TaskID: id("e"), SessionID: scope.sessionId, WorkspaceEpoch: scope.workspaceEpoch,
    RunVersion: 1, WorkerEpoch: 2, TaskRevision: 3, Revision: 1, State: "pending", RequestJSON: JSON.stringify(envelope),
    RequestDigest: "6".repeat(64), ResultJSON: "", CreatedAt: 1, UpdatedAt: 1, EventSequence: 2 });
  const record = decodeDispatchRecord(raw, scope), cap = "7".repeat(64), now = Math.floor(Date.now() / 1000);
  const transform = (_mode: "protect" | "unprotect", input: Buffer) => Buffer.from(input.map(n => n ^ 0x5a));
  let db = new DatabaseSync(path), journal = new TeamGrantRequestJournal(db as unknown as TeamSqliteDatabase, scope, () => {}, { dpapiTransform: transform });
  let original: string | undefined, calls = 0, malformed = false;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    calls++; const sent = JSON.parse(Buffer.from(request.body!).toString());
    if (original) assert.equal(sent.grant_token, original); else original = sent.grant_token;
    return reply({ grant_id: id("8"), dispatch_id: id("f"), token: sent.grant_token, run_id: scope.runId, task_id: id("e"),
      client_instance_id: scope.clientInstanceId, workspace_id: scope.workspaceId, workspace_epoch: scope.workspaceEpoch,
      run_version: 1, worker_epoch: 2, role_key: envelope.role_key, model: envelope.model, reasoning_effort: envelope.reasoning_effort,
      bundle_digest: envelope.bundle_digest, capabilities_digest: cap, expires_at: now + 120, allowed_tools: [], write_paths: [],
      execution_lifetime: { schema, hard_deadline_at: malformed ? String(now + 60) : now + 60 }, server_now: now });
  } };
  try {
    const first = await new TeamGrantRequestClient(journal, transport).acquire(record, cap, new AbortController().signal);
    const deadline = new TeamRoleDeadline(first.grant, new AbortController().signal); deadline.dispose();
    const saved = JSON.parse(String(db.prepare("SELECT grant_json FROM team_grant_requests").get()!.grant_json));
    assert.throws(() => new TeamRoleDeadline(saved, new AbortController().signal), /fresh_observation_required/);
    db.close(); db = new DatabaseSync(path); journal = new TeamGrantRequestJournal(db as unknown as TeamSqliteDatabase, scope, () => {}, { dpapiTransform: transform });
    malformed = true; await assert.rejects(new TeamGrantRequestClient(journal, transport).acquire(record, cap, new AbortController().signal), /invalid/);
    malformed = false; const recovered = await new TeamGrantRequestClient(journal, transport).acquire(record, cap, new AbortController().signal);
    assert.equal(recovered.request.ref, first.request.ref); assert.equal(recovered.grant.grant_id, first.grant.grant_id);
    assert.deepEqual(recovered.grant.execution_lifetime, first.grant.execution_lifetime);
    const freshDeadline = new TeamRoleDeadline(recovered.grant, new AbortController().signal); freshDeadline.dispose();
    journal.claimExecution(recovered.request.ref); const before = calls;
    db.close(); db = new DatabaseSync(path); journal = new TeamGrantRequestJournal(db as unknown as TeamSqliteDatabase, scope, () => {}, { dpapiTransform: transform });
    await assert.rejects(new TeamGrantRequestClient(journal, transport).acquire(record, cap, new AbortController().signal), /recovery_required/);
    assert.equal(calls, before); assert.equal(db.prepare("SELECT count(*) AS n FROM team_grant_requests").get()!.n, 1);
  } finally { db.close(); }
});

test("lifetime native send boundary checks deadline before probing executable", async () => {
  const runtime = new OwnedTeamAppServer({ executable: "must-not-open.exe", accountHome: "must-not-create", cwd: "must-not-open",
    assertOwnerScope() {}, historyJournal: {} as never, toolDispatcher: {} as never,
    provider: { grant: { run_id: id("a"), task_id: id("b"), grant_id: id("c"), client_instance_id: "client", grant_token: "synthetic",
      model: "synthetic", reasoning_effort: "low", bundle_digest: "d".repeat(64), execution_lifetime: { schema, hard_deadline_at: 1 } },
      tools: [], assertAuthority() { throw Error("team_role_lifetime_expired"); }, nextStepIdempotencyKey() { throw Error("unexpected"); },
      async forward() { throw Error("unexpected"); } } });
  await assert.rejects(runtime.start(), /lifetime_expired/);
});

test("lifetime already expired fresh observation never acquires a nonexistent runtime cleanup hold", async t => {
  clock(t); const f = fixture(t);
  f.input.grant = await fresh({ ...f.source, server_now: f.now + 61 });
  await assert.rejects(f.execute(), /lifetime_expired/);
  assert.equal(f.calls().starts, 0); assert.equal(f.calls().stops, 0); assert.equal(f.calls().forwards, 0);
  f.workspace.close(false); f.registry.close();
  assert.throws(() => f.attempts.listRun(f.runId), /closed|not open|open database/i);
});

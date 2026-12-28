import assert from "node:assert/strict";
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { mkdtempSync, mkdirSync, readFileSync, readdirSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { TeamContextStore } from "../src/team/team-context-store";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { TeamGrantRequestJournal, teamGrantPermissionList } from "../src/team/team-grant-request-journal";
import { TeamGrantRequestClient, TeamGrantRequestError } from "../src/team/team-grant-request-client";
import { decodeDispatchRecord, parseDispatchJSON, type TeamDispatchInboxScope } from "../src/team/team-dispatch-inbox-store";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest } from "../src/team/team-context-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamDispatchTransport } from "../src/team/team-dispatch-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { WindowsDpapiTransform } from "../src/platform-credential-storage";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { resolvePhysicalWorkspace, teamContextPaths } from "../src/team/team-workspace-lock";
import ts from "typescript";
import { runInNewContext } from "node:vm";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES, type PreparedPublicTeamTurn } from "../src/team/public-team-turn-adapter";

const id = (n: string) => n.repeat(32), hash = (n: string) => n.repeat(64), toolsCapabilities = { tools: ["read_file"] };
const capabilitiesDigest = teamBytesDigest(canonicalJSON(toolsCapabilities));
const scope: TeamDispatchInboxScope = { accountScope: hash("a"), authGeneration: "7", projectId: id("b"), projectKey: "project", physicalWorkspaceId: hash("c"),
  workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client", threadId: "thread", sessionId: "thread", runId: id("d"), runVersion: "1", workerEpoch: "2" };
const numeric = (value: string) => "exact-number:" + value;
const wire = (value: unknown) => JSON.stringify(value).replace(/"exact-number:([0-9]+)"/g, "$1");
function record(owner = scope, taskRevision = "3") {
  const request = { protocol_version: numeric("1"), run_id: owner.runId, task_id: id("e"), client_instance_id: owner.clientInstanceId,
    session_id: owner.sessionId, workspace_epoch: owner.workspaceEpoch, run_version: numeric(owner.runVersion), worker_epoch: numeric(owner.workerEpoch),
    task_revision: numeric(taskRevision), role_key: "implementer", model: "physical-model", reasoning_effort: "high", bundle_id: id("1"), bundle_digest: hash("2"),
    input_snapshot_id: id("3"), config_snapshot_digest: hash("4"), goal_anchor_digest: hash("5") };
  return { ID: id("f"), TeamID: numeric("1"), RunID: owner.runId, TaskID: id("e"), SessionID: owner.sessionId, WorkspaceEpoch: owner.workspaceEpoch,
    RunVersion: numeric(owner.runVersion), WorkerEpoch: numeric(owner.workerEpoch), TaskRevision: numeric(taskRevision), Revision: numeric("1"), State: "pending",
    RequestJSON: wire(request), RequestDigest: hash("6"), ResultJSON: "", CreatedAt: numeric("1"), UpdatedAt: numeric("1"), EventSequence: numeric("2") };
}
function grant(token: string, owner = scope) {
  return { grant_id: id("7"), dispatch_id: id("f"), token, run_id: owner.runId, task_id: id("e"), client_instance_id: owner.clientInstanceId,
    workspace_id: owner.workspaceId, workspace_epoch: owner.workspaceEpoch, run_version: numeric(owner.runVersion), worker_epoch: numeric(owner.workerEpoch),
    role_key: "implementer", model: "physical-model", reasoning_effort: "high", bundle_digest: hash("2"), capabilities_digest: capabilitiesDigest,
    expires_at: numeric(String(Math.floor(Date.now() / 1000) + 120)), allowed_tools: ["read_file"], write_paths: [] };
}
function descriptor(owner = scope, taskRevision = "3") {
  return { schema: "team-grant-recovery/v1", grant_id: id("7"), dispatch_id: id("f"), run_id: owner.runId, task_id: id("e"), client_instance_id: owner.clientInstanceId,
    session_id: owner.sessionId, workspace_epoch: owner.workspaceEpoch, run_version: numeric(owner.runVersion), worker_epoch: numeric(owner.workerEpoch),
    task_revision: numeric(taskRevision), bundle_digest: hash("2"), expires_at: numeric("1"), execution_authorized: false, renewal_required: true };
}
const reply = (data: unknown) => ({ status: 200, body: Buffer.from(wire({ success: true, data })) });
const denied = () => ({ status: 409, body: Buffer.from('{"success":false,"error":{"code":"team_grant_denied"}}') });
function disk(t: TestContext) {
  const temp = resolve(process.env.TEMP ?? ""); assert.match(temp, /^D:\\team-scratch(?:\\|$)/i);
  const root = mkdtempSync(join(temp, "grant-request-")), path = join(root, "sync.sqlite"), handles: TeamSqliteDatabase[] = [], key = randomBytes(32);
  const transform: WindowsDpapiTransform = (mode, input) => {
    if (mode === "protect") {
      const iv = randomBytes(12), cipher = createCipheriv("aes-256-gcm", key, iv), result = Buffer.concat([cipher.update(input), cipher.final()]);
      return Buffer.concat([iv, cipher.getAuthTag(), result]);
    }
    const cipher = createDecipheriv("aes-256-gcm", key, input.subarray(0, 12)); cipher.setAuthTag(input.subarray(12, 28));
    return Buffer.concat([cipher.update(input.subarray(28)), cipher.final()]);
  };
  const open = (dpapiTransform = transform) => {
    const db = new DatabaseSync(path) as unknown as TeamSqliteDatabase; handles.push(db);
    const store = new TeamContextStore(db, { accountScope: scope.accountScope, workspaceId: scope.workspaceId, workspaceEpoch: scope.workspaceEpoch,
      projectKey: scope.projectKey, physical: { physicalId: scope.physicalWorkspaceId, canonicalRoot: root } },
      { externalWriterCASVerified: false, read: () => null, compareAndReplace: () => "unknown", inspectCommit: () => "not_started" }, { dpapiTransform });
    return { db, store };
  };
  t.after(() => { for (const db of handles) try { db.close(); } catch { /* closed for restart */ }
    assert.ok(resolve(root).toLowerCase().startsWith(temp.toLowerCase() + "\\")); rmSync(root, { recursive: true, force: true }); });
  return { root, path, open, transform };
}
function lifecycle(t: TestContext, mode: "normal" | "lost" | "expired" | "observation" | "claim-failure" | "logout" | "empty" | "reconcile" | "disabled" = "normal", observedTeamId = "1") {
  const f = disk(t); let host = f.open(), originalToken: string | undefined, issued = false, failed = false, executions = 0, generations = "7";
  const actions: string[] = [], bodies: Record<string, unknown>[] = [];
  const transport: TeamControlTransport & TeamDispatchTransport = {
    teamContextCapabilities: async () => ["team-context/v1", "team-dispatch/v1"],
    teamDispatch: async request => {
      actions.push("dispatch:" + request.action);
      const observedRecord = { ...record(), TeamID: numeric(observedTeamId) };
      if (request.action === "ack" || request.action === "status") return reply(observedRecord);
      const events = request.afterEventId === "0" && mode !== "empty" && (mode !== "reconcile" || actions.includes("run_reconcile")) ? [{ ID: numeric("1"), DispatchID: id("f"), Sequence: numeric("1"), State: "pending",
        Payload: JSON.stringify({ dispatch_id: id("f"), state: "pending" }), Digest: hash("8"), CreatedAt: numeric("1") }] : [];
      return reply({ Items: events.length ? [{ Record: observedRecord, Events: events }] : [], Cursor: numeric(events.length ? "1" : request.afterEventId!) });
    },
    teamControl: async request => {
      actions.push(request.action);
      if (request.action === "run_reconcile") return reply({});
      if (request.action === "run_get") return reply({ id: scope.runId, project_id: scope.projectId, session_id: scope.sessionId, client_instance_id: scope.clientInstanceId,
        workspace_id: scope.workspaceId, workspace_epoch: scope.workspaceEpoch, input_snapshot_id: id("3"), version: 1, worker_epoch: 2, state: "running", handoffs: [],
        tasks: [{ id: id("e"), state: issued ? "running" : "ready", version: issued ? 4 : 3, role_key: "implementer", has_role_bundle: true, bundle_digest: hash("2") }] });
      if (request.action === "role_bundle_get") return reply({ bundle_digest: hash("2"), run_id: scope.runId, task_id: id("e"),
        project_id: scope.projectId, workspace_epoch: scope.workspaceEpoch, input_snapshot_id: id("3"), input_digest: hash("6") });
      assert.equal(request.action, "grant_issue");
      const body = parseDispatchJSON(Buffer.from(request.body!).toString()) as Record<string, unknown>; bodies.push(body);
      const observer = new DatabaseSync(f.path);
      try {
        const row = observer.prepare("SELECT * FROM team_grant_requests").get()!;
        assert.ok(row, "another connection sees the committed request before send");
        assert.equal(Buffer.from(row.ciphertext as Uint8Array).includes(Buffer.from(String(body.grant_token))), false);
        assert.equal(String(row.binding_json).includes(String(body.grant_token)), false);
      } finally { observer.close(); }
      assert.match(String(body.grant_token), /^[a-f0-9]{64}$/);
      if (originalToken) assert.equal(body.grant_token, originalToken); else originalToken = String(body.grant_token);
      if (body.recover_grant) { assert.equal(executions, 0); return reply(descriptor()); }
      if (body.renew_grant_id) { assert.deepEqual(Object.keys(body).sort(), ["client_instance_id", "grant_token", "renew_grant_id"]); assert.equal(executions, 0); return reply(grant(originalToken)); }
      if (mode === "observation") return reply(descriptor());
      if (mode === "logout") { host.store.freezeAuth("7", "logout"); generations = "8"; return reply(grant(originalToken)); }
      if (issued && mode === "expired") return denied();
      if (issued && mode === "disabled") return { status: 503, body: Buffer.from('{"error":{"code":"team_execution_disabled","message":"team execution is disabled"}}') };
      issued = true;
      if (!failed && (mode === "lost" || mode === "expired" || mode === "disabled")) { failed = true; throw Error("synthetic lost response"); }
      return reply(grant(originalToken));
    },
  };
  const session = (recoveryFence?: { runId: string; runVersion: string; workerEpoch: string; taskId: string; taskRevision: string }) => {
    const base={schema_version:1,project_key:scope.projectKey,state_epoch:"state",revision:0,goal:"test grant journal"};
    const handoff=JSON.stringify({...base,payload_digest:teamHandoffDigest(JSON.stringify(base))});
    const context={protocol_version:1,client_instance_id:scope.clientInstanceId,workspace_id:scope.workspaceId,workspace_epoch:scope.workspaceEpoch,
      project_id:"",project_key:scope.projectKey,team_id:"1",session_id:scope.sessionId,branch_id:"native",client_turn_id:"turn",idempotency_key:"grant-context",
      base_context_receipt_id:"",base_digest:"",history:{mode:"full",base_snapshot_id:"",items:[]},constraints:[],file_context:[],
      handoff:{epoch:"state",revision:0,content:handoff,payload_digest:JSON.parse(handoff).payload_digest,file_digest:teamBytesDigest(handoff)},
      workspace_manifest:{},tools_capabilities:toolsCapabilities,capabilities_digest:capabilitiesDigest,current_goal:"test grant journal"};
    host.store.queueContext(JSON.stringify(context),"adopt");host.store.acceptContextReceipt("grant-context",{project_id:scope.projectId,context_receipt_id:id("3"),snapshot_id:id("3"),context_revision:1,digest:hash("6"),workspace_epoch:scope.workspaceEpoch,history_bytes:2});
    const instance = new TeamPublicRunSession({ binding: { ownerScope: { accountScope: scope.accountScope }, physical: host.store.registration.physical,
      threadId: scope.threadId, clientTurnId: "turn", model: "team:1" } as PublicTeamBinding,
      workspace: { store: host.store, file: {} as never, clientInstanceId: scope.clientInstanceId, assertWriteOwnership() {}, close() {} },
      transport, toolsCapabilities, recoveryFence, budget: { maxModelSteps: 1, maxCostQuota: 1 }, initialHistoryRaw: "[]", assertScope() {}, authGeneration: () => generations,
      roleExecutor: { execute: async input => {
        assert.equal(host.db.prepare("SELECT state FROM team_grant_requests").get()!.state, "claimed");
        assert.equal(input.grant.token, originalToken); assert.notEqual(input.grant.execution_authorized, false); executions++;
        if (mode === "claim-failure") throw Error("unknown runtime start");
        return { historyRaw: "[]", modelStepId: id("9"), result: {}, review: false, submitted: true };
      } } });
    (instance as any).runId = scope.runId;
    (instance as any).acceptedContext = host.store.acceptedContext("grant-context");
    return instance;
  };
  return { f, get host() { return host; }, actions, bodies, session, executions: () => executions, token: () => originalToken!,
    restart() { host.db.close(); host = f.open(); }, advance: (s: TeamPublicRunSession) => s.advance(scope.runId, new AbortController().signal) };
}

function queuedDispatches(t: TestContext, recovering = false) {
  const h = lifecycle(t), session = h.session(recovering ? { runId: scope.runId, runVersion: "1", workerEpoch: "2", taskId: id("e"), taskRevision: "3" } : undefined), issued: string[] = [], executed: string[] = [], actions: string[] = [];
  const ordinary = record(), patrol = record();
  patrol.ID = id("9"); patrol.TaskID = id("a");
  patrol.RequestJSON = patrol.RequestJSON.replace(id("e"), id("a")).replace('"implementer"', '"technical_expert"');
  const records = [ordinary, patrol];
  const tasks = records.map((r, i) => ({ id: r.TaskID, role_key: i ? "technical_expert" : "implementer", purpose: i ? "goal_patrol" : "",
    state: "ready", version: 3, has_role_bundle: true, bundle_digest: hash("2") }));
  const run = { id: scope.runId, project_id: scope.projectId, session_id: scope.sessionId, client_instance_id: scope.clientInstanceId,
    workspace_id: scope.workspaceId, workspace_epoch: scope.workspaceEpoch, input_snapshot_id: id("3"), version: 1, worker_epoch: 2,
    state: "running", tasks, handoffs: [] };
  const bundle = (taskId: string) => ({ run_id: scope.runId, task_id: taskId, project_id: scope.projectId, workspace_epoch: scope.workspaceEpoch,
    input_snapshot_id: id("3"), input_digest: hash("6"), bundle_digest: hash("2") });
  let changeBundle = (value: ReturnType<typeof bundle>) => value;
  const options = (session as any).options;
  const transport: TeamControlTransport & TeamDispatchTransport = {
    teamContextCapabilities: async () => ["team-context/v1", "team-dispatch/v1"],
    teamDispatch: async request => {
      actions.push("dispatch:" + request.action);
      if (request.action !== "watch") return reply(records.find(r => r.ID === request.dispatchId)!);
      const items = request.afterEventId === "0" ? records.map((r, i) => ({ Record: r, Events: [{ ID: numeric(String(i + 1)), DispatchID: r.ID,
        Sequence: numeric("1"), State: "pending", Payload: JSON.stringify({ dispatch_id: r.ID, state: "pending" }), Digest: hash("8"), CreatedAt: numeric("1") }] })) : [];
      return reply({ Items: items, Cursor: numeric(items.length ? String(items.length) : request.afterEventId!) });
    },
    teamControl: async request => {
      actions.push(request.action);
      if (request.action === "run_get") return reply(run);
      if (request.action === "role_bundle_get") return reply(changeBundle(bundle(request.taskId!)));
      if (request.action === "run_reconcile") return reply({});
      assert.equal(request.action, "grant_issue");
      const body = parseDispatchJSON(Buffer.from(request.body!).toString()) as Record<string, unknown>;
      const r = records.find(r => r.TaskID === body.task_id)!; assert.ok(r); issued.push(r.TaskID);
      return reply({ ...grant(String(body.grant_token)), task_id: r.TaskID, dispatch_id: r.ID, role_key: tasks.find(task => task.id === r.TaskID)!.role_key });
    },
  };
  options.transport = transport;
  options.roleExecutor = { execute: async (input: any) => {
    executed.push(input.task.id); assert.equal(input.run.input_snapshot_id, run.input_snapshot_id, "control projection is never rewritten to the frozen snapshot");
    assert.equal(input.bundle.input_snapshot_id, id("3"));
    return { historyRaw: "[]", modelStepId: id("7"), result: {}, review: false, submitted: true };
  } };
  const journal = h.host.store.grantRequestJournal(scope, () => {});
  function seed(state: "prepared" | "leased" | "claimed") {
    const request = journal.prepare(decodeDispatchRecord(wire(ordinary), scope), capabilitiesDigest);
    if (state !== "prepared") journal.recordGrant(request.ref, parseDispatchJSON(wire(grant(journal.token(request.ref)))) as Record<string, unknown>);
    if (state === "claimed") journal.claimExecution(request.ref);
    return request;
  }
  function advanceReceipt() {
    const previous = h.host.store.acceptedContext("grant-context")!;
    const context = JSON.parse(previous.rawBody);
    Object.assign(context, { project_id: scope.projectId, idempotency_key: "sibling-context", client_turn_id: "sibling-turn",
      base_context_receipt_id: id("3"), base_digest: hash("6") });
    h.host.store.queueContext(JSON.stringify(context), "submit");
    h.host.store.acceptContextReceipt("sibling-context", { ...previous.receipt, context_receipt_id: id("4"), snapshot_id: id("4"), context_revision: 2, digest: hash("5") });
    run.input_snapshot_id = id("4");
  }
  return { h, session, records, tasks, run, journal, seed, issued, executed, actions, advanceReceipt,
    changeBundle(fn: typeof changeBundle) { changeBundle = fn; }, advance: () => h.advance(session) };
}

for (const intent of [false, true]) test("admitted expert patrol precedes idle ordinary finalizer with prepared intent=" + intent, async t => {
  const h = queuedDispatches(t); if (intent) h.seed("prepared");
  await h.advance(); assert.deepEqual(h.issued, [id("a")]); assert.deepEqual(h.executed, [id("a")]);
  if (intent) assert.equal(h.journal.find(id("f"))!.state, "prepared");
});

for (const authority of ["leased", "running"] as const) test("existing " + authority + " grant recovery precedes a newly admitted patrol", async t => {
  const h = queuedDispatches(t); h.seed(authority === "leased" ? "leased" : "prepared");
  if (authority === "running") { h.tasks[0].state = "running"; h.tasks[0].version = 4; }
  await h.advance(); assert.deepEqual(h.issued, [id("e")]); assert.deepEqual(h.executed, [id("e")]);
});

for (const unknown of ["claimed", "sent", "unknown", "unowned running", "changed running revision"] as const)
  test("unsettled execution prevents patrol and ordinary new grants: " + unknown, async t => {
    const h = queuedDispatches(t);
    if (unknown === "claimed") h.seed("claimed");
    else if (unknown === "sent") h.records[0].State = "sent";
    else if (unknown === "unknown") (h.session as any).options.roleExecutor.recoverOperationFacts = async () => { throw Error("team_operation_recovery_required"); };
    else { h.tasks[0].state = "running"; h.tasks[0].version = 4; if (unknown === "changed running revision") { h.seed("prepared"); h.tasks[0].version = 5; } }
    await assert.rejects(h.advance(), /recovery_required/); assert.deepEqual(h.issued, []); assert.deepEqual(h.executed, []);
  });

test("virtual patrol without durable dispatch cannot bypass the admitted ordinary task", async t => {
  const h = queuedDispatches(t); h.records.pop(); await h.advance(); assert.deepEqual(h.executed, [id("e")]);
});

for (const recovering of [false, true]) test("server patrol admission race preserves ordinary intent and re-reads; recovering=" + recovering, async t => {
  const h = queuedDispatches(t, recovering), patrol = h.records.pop()!;
  if (recovering) h.seed("prepared");
  const transport = (h.session as any).options.transport as TeamControlTransport;
  const call = transport.teamControl.bind(transport); let defer = true;
  transport.teamControl = async (request, signal) => request.action === "grant_issue" && defer
    ? { status: 409, body: Buffer.from('{"success":false,"error":{"code":"team_patrol_pending"}}') } : call(request, signal);
  await h.advance(); assert.equal(h.journal.find(id("f"))!.state, "prepared");
  assert.deepEqual(h.executed, []); assert.equal((h.session as any).terminal, false);
  const token = h.journal.token(h.journal.find(id("f"))!.ref);
  // A fresh server page makes the newly admitted patrol visible. The ordinary
  // request survives the deferral with the same sealed secret.
  defer = false; h.records.push(patrol);
  const dispatchTransport = transport as TeamControlTransport & TeamDispatchTransport;
  const watch = dispatchTransport.teamDispatch.bind(dispatchTransport);
  dispatchTransport.teamDispatch = async (request, signal) => request.action === "watch" && request.afterEventId === "1"
    ? reply({ Items: [{ Record: patrol, Events: [{ ID: numeric("2"), DispatchID: patrol.ID, Sequence: numeric("1"), State: "pending",
      Payload: JSON.stringify({ dispatch_id: patrol.ID, state: "pending" }), Digest: hash("8"), CreatedAt: numeric("1") }] }], Cursor: numeric("2") })
    : watch(request, signal);
  await h.advance(); assert.deepEqual(h.executed, [id("a")]);
  assert.equal(h.journal.token(h.journal.find(id("f"))!.ref), token);
  assert.equal(h.actions.filter(action => action === "run_get").length, 2);
});

test("original recovered grant claims once, then later cancel epoch reaches reconciliation", async t => {
  const h=queuedDispatches(t,true);h.seed("leased");await h.advance();assert.deepEqual(h.executed,[id("e")]);
  const transport=(h.session as any).options.transport as TeamControlTransport,call=transport.teamControl.bind(transport);
  let reconciled=0;transport.teamControl=async(request,signal)=>{if(request.action==="run_reconcile"){reconciled++;return reply({});}return call(request,signal);};
  h.run.state="cancel_requested";h.run.version++;h.run.worker_epoch++;
  await h.advance();assert.equal(reconciled,1);assert.deepEqual(h.executed,[id("e")]);
});
for(const changed of ["run", "worker", "original-task"] as const)test("recovered admission rejects changed "+changed+" before another task can start",async t=>{
  const h=queuedDispatches(t,true);h.seed("prepared");
  if(changed==="run")h.run.version++;else if(changed==="worker")h.run.worker_epoch++;else h.tasks[0].state="succeeded";
  await assert.rejects(h.advance(),/team_unstarted_grant_remote_changed/);assert.deepEqual(h.issued,[]);assert.deepEqual(h.executed,[]);
});
test("other soft 409 does not release the original recovered task pin",async t=>{
  const h=queuedDispatches(t,true);h.seed("prepared");
  const transport=(h.session as any).options.transport as TeamControlTransport,call=transport.teamControl.bind(transport);let deferred=true;
  transport.teamControl=async(request,signal)=>request.action==="grant_issue"&&deferred?{status:409,body:Buffer.from('{"success":false,"error":{"code":"team_coordinator_replanned"}}')}:call(request,signal);
  await h.advance();assert.deepEqual(h.executed,[]);deferred=false;await h.advance();assert.deepEqual(h.executed,[id("e")]);
});

for (const authority of ["new", "leased", "lost response"] as const)
test("sibling ACK advances control receipt while frozen ordinary dispatch resumes: " + authority, async t => {
  const h = queuedDispatches(t); h.records.pop();
  if (authority !== "new") h.seed(authority === "leased" ? "leased" : "prepared");
  if (authority === "lost response") { h.tasks[0].state = "running"; h.tasks[0].version = 4; }
  h.advanceReceipt(); await h.advance();
  assert.deepEqual(h.executed, [id("e")]); assert.equal(h.run.input_snapshot_id, id("4"));
  assert.equal(JSON.parse(h.journal.find(id("f"))!.binding.requestRaw).input_snapshot_id, id("3"));
});

for (const mismatch of ["missing frozen receipt", "frozen request digest", "frozen team", "frozen capabilities", "bundle snapshot", "bundle receipt digest", "bundle project", "bundle epoch"] as const)
  test("advanced control receipt does not relax frozen execution binding: " + mismatch, async t => {
    const h = queuedDispatches(t); h.records.pop(); h.advanceReceipt();
    if (mismatch === "missing frozen receipt") h.h.host.db.prepare("DELETE FROM team_context_submissions WHERE idempotency_key='grant-context'").run();
    if (mismatch === "frozen request digest") h.h.host.db.prepare("UPDATE team_context_submissions SET request_digest=? WHERE idempotency_key='grant-context'").run(hash("9"));
    if (mismatch === "frozen team" || mismatch === "frozen capabilities") {
      const field = mismatch === "frozen team" ? "team_id" : "capabilities_digest", value = mismatch === "frozen team" ? "2" : hash("9");
      h.h.host.db.prepare("UPDATE team_context_submissions SET raw_body=json_set(raw_body,?,?) WHERE idempotency_key='grant-context'").run("$." + field, value);
    }
    if (mismatch.startsWith("bundle")) h.changeBundle(value => ({ ...value, [({ "bundle snapshot": "input_snapshot_id", "bundle receipt digest": "input_digest", "bundle project": "project_id", "bundle epoch": "workspace_epoch" } as Record<string, string>)[mismatch]]: id("8") }));
    await assert.rejects(h.advance(), /context|snapshot|team_changed/); assert.deepEqual(h.executed, []);
    if (!mismatch.startsWith("bundle")) { assert.deepEqual(h.issued, []); assert.equal(h.actions.includes("dispatch:ack"), false); }
    else assert.equal(h.journal.find(id("f"))!.state, "leased", "bad bundle is rejected before execution claim");
  });

test("real public run entry journals secret before grant send and claims before role execution", async t => {
  const h = lifecycle(t); await h.advance(h.session());
  assert.equal(h.executions(), 1); assert.equal(h.host.db.prepare("SELECT state FROM team_grant_requests").get()!.state, "finished");
  assert.deepEqual(h.actions.slice(0, 5), ["run_get", "dispatch:watch", "dispatch:ack", "grant_issue", "role_bundle_get"]);
  const token = h.token(); h.host.db.close();
  for (const file of readdirSync(h.f.root)) assert.equal(readFileSync(join(h.f.root, file)).includes(Buffer.from(token)), false, file);
});

test("nil Go permission slices grant no tools or writes; malformed values remain rejected", () => {
  assert.deepEqual(teamGrantPermissionList(null),[]);assert.deepEqual(teamGrantPermissionList([]),[]);
  assert.deepEqual(teamGrantPermissionList(["read_file"]),["read_file"]);
  for(const value of [undefined,"",false,{},[1]])assert.throws(()=>teamGrantPermissionList(value),/grant_invalid/);
});

test("historical zero TeamID is usable only with the same accepted durable context", async t => {
  const h = lifecycle(t, "normal", "0"); await h.advance(h.session()); assert.equal(h.executions(), 1);
});
for (const mismatch of ["missing context", "snapshot", "team", "context digest", "selected team"] as const) test("dispatch cannot issue a grant with changed " + mismatch, async t => {
  const h = lifecycle(t, "normal", mismatch === "team" ? "2" : "0"), s = h.session();
  if (mismatch === "missing context") h.host.db.prepare("DELETE FROM team_context_submissions").run();
  if (mismatch === "snapshot") h.host.db.prepare("UPDATE team_context_submissions SET receipt_json=json_set(receipt_json,'$.snapshot_id',?)").run(id("4"));
  if (mismatch === "context digest") h.host.db.prepare("UPDATE team_context_submissions SET request_digest=?").run(hash("9"));
  if (mismatch === "selected team") (s as any).options.binding.model = "team:2";
  await assert.rejects(h.advance(s), /context|snapshot|team_changed/);
  assert.equal(h.actions.includes("grant_issue"), false); assert.equal(h.actions.includes("dispatch:ack"), false); assert.equal(h.executions(), 0);
});

for (const mode of ["empty", "reconcile"] as const) test("running ready task uses one bounded dispatch reconciliation: " + mode, async t => {
  const h = lifecycle(t, mode); await h.advance(h.session());
  assert.equal(h.actions.filter(action => action === "run_reconcile").length, 1);
  assert.equal(h.actions.filter(action => action === "run_get").length, 2);
  assert.equal(h.actions.filter(action => action === "dispatch:watch").length, 2);
  assert.equal(h.executions(), mode === "empty" ? 0 : 1);
});

for (const mode of ["lost", "expired"] as const) test("restart restores original token after " + mode + " grant response", async t => {
  const h = lifecycle(t, mode); await assert.rejects(h.advance(h.session()), /synthetic lost response/); assert.equal(h.executions(), 0);
  const token = h.token(); h.restart(); await h.advance(h.session());
  assert.equal(h.token(), token); assert.equal(h.executions(), 1);
  if (mode === "expired") {
    assert.equal(h.bodies.length, 4); assert.ok(h.bodies[2].recover_grant); assert.equal(h.bodies[3].renew_grant_id, id("7"));
    assert.equal((h.bodies[2].recover_grant as any).task_revision, "3", "uses admission revision, not running task version 4");
  } else assert.equal(h.bodies.length, 2);
});

test("observation returned as a grant never reaches the role executor", async t => {
  const h = lifecycle(t, "observation"); await assert.rejects(h.advance(h.session()), /grant_binding_changed|grant_invalid/);
  assert.equal(h.executions(), 0); assert.equal(h.host.db.prepare("SELECT state FROM team_grant_requests").get()!.state, "prepared");
});

test("existing lost-response journal remains observable with execution gate closed and cannot renew or execute", async t => {
  const h = lifecycle(t, "disabled"); await assert.rejects(h.advance(h.session()), /synthetic lost response/);
  h.restart(); await assert.rejects(h.advance(h.session()), /team execution is disabled/);
  assert.equal(h.executions(), 0); assert.equal(h.bodies.length, 3);
  assert.ok(h.bodies[2].recover_grant); assert.equal(h.bodies.some(body => body.renew_grant_id), false);
  assert.equal(h.host.db.prepare("SELECT state FROM team_grant_requests").get()!.state, "observed");
});

test("durable unknown execution claim prevents a second role start after reopen", async t => {
  const h = lifecycle(t, "claim-failure"); await assert.rejects(h.advance(h.session()), /unknown runtime start/);
  h.restart(); await assert.rejects(h.advance(h.session()), /recovery_required/);
  assert.equal(h.executions(), 1); assert.equal(h.bodies.length, 1);
});

test("logout erases ciphertext and late grant response cannot restore authorization", async t => {
  const h = lifecycle(t, "logout"); await assert.rejects(h.advance(h.session()), /revoked/);
  const row = h.host.db.prepare("SELECT ciphertext,state FROM team_grant_requests").get()!;
  assert.equal(row.ciphertext, null); assert.equal(row.state, "revoked"); assert.equal(h.executions(), 0);
});

test("failed encryption or SQLite commit cannot send a grant request", async t => {
  for (const fault of ["cipher", "sqlite"]) {
    const f = disk(t), host = f.open(fault === "cipher" ? () => { throw Error("helper failed"); } : f.transform);
    const journal = host.store.grantRequestJournal(scope, () => {});
    if (fault === "sqlite") host.db.exec("CREATE TRIGGER refuse_grant_request BEFORE INSERT ON team_grant_requests BEGIN SELECT RAISE(ABORT,'injected transaction failure'); END;");
    let sent = 0;
    const client = new TeamGrantRequestClient(journal, { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => { sent++; return reply({}); } });
    await assert.rejects(client.acquire(decodeDispatchRecord(wire(record()), scope), capabilitiesDigest, new AbortController().signal));
    assert.equal(sent, 0); assert.equal(host.db.prepare("SELECT COUNT(*) AS n FROM team_grant_requests").get()!.n, 0);
  }
});

test("business denial preserves status, code, request id and redacted server explanation", async t => {
  const f = disk(t), h = f.open(), journal = h.store.grantRequestJournal(scope, () => {});
  const client = new TeamGrantRequestClient(journal, { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const token = (parseDispatchJSON(Buffer.from(request.body!).toString()) as Record<string, unknown>).grant_token;
    return { status: 403, body: Buffer.from(JSON.stringify({ success: false, error: { code: "team_frozen", request_id: "request-1", message: `冻结24小时；凭据 ${token}` } })) };
  } });
  await assert.rejects(client.acquire(decodeDispatchRecord(wire(record()), scope), capabilitiesDigest, new AbortController().signal), error => {
    assert.ok(error instanceof TeamGrantRequestError); assert.equal(error.status, 403); assert.equal(error.code, "team_frozen");
    assert.equal(error.requestId, "request-1"); assert.equal(error.message, "冻结24小时；凭据 [redacted]"); return true;
  });
});

test("a new request does not turn an execution gate denial into recovery or renewal", async t => {
  const f = disk(t), h = f.open(), journal = h.store.grantRequestJournal(scope, () => {}); let calls = 0;
  const client = new TeamGrantRequestClient(journal, { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => {
    calls++; return { status: 503, body: Buffer.from('{"error":{"code":"team_execution_disabled"}}') };
  } });
  await assert.rejects(client.acquire(decodeDispatchRecord(wire(record()), scope), capabilitiesDigest, new AbortController().signal), /team_execution_disabled/);
  assert.equal(calls, 1); assert.equal(journal.find(id("f"))!.state, "prepared");
});

test("upstream credential echoes cannot escape through error code or request id", async t => {
  const f = disk(t), h = f.open(), journal = h.store.grantRequestJournal(scope, () => {});
  const client = new TeamGrantRequestClient(journal, { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const token = (parseDispatchJSON(Buffer.from(request.body!).toString()) as Record<string, unknown>).grant_token;
    return { status: 403, body: Buffer.from(JSON.stringify({ error: { code: token, request_id: token, message: token } })) };
  } });
  await assert.rejects(client.acquire(decodeDispatchRecord(wire(record()), scope), capabilitiesDigest, new AbortController().signal), error => {
    assert.ok(error instanceof TeamGrantRequestError); assert.equal(error.code, "team_grant_response_denied");
    assert.equal(error.requestId, undefined); assert.equal(error.message, "[redacted]"); return true;
  });
});

test("owner/generation/session/run/epoch partition and frozen input changes cannot restore another token", t => {
  const f = disk(t), h = f.open(), r = decodeDispatchRecord(wire(record()), scope), journal = h.store.grantRequestJournal(scope, () => {}), first = journal.prepare(r, capabilitiesDigest);
  const token = journal.token(first.ref); assert.match(token, /^[a-f0-9]{64}$/);
  for (const [key, value] of Object.entries({ accountScope: hash("b"), authGeneration: "8", projectId: id("c"), projectKey: "other", physicalWorkspaceId: hash("d"), workspaceId: "other", workspaceEpoch: "other", clientInstanceId: "other", threadId: "other", sessionId: "other", runId: id("c"), runVersion: "2", workerEpoch: "3" })) {
    const other = new TeamGrantRequestJournal(h.db, { ...scope, [key]: value }, () => {}, { dpapiTransform: f.transform });
    assert.equal(other.find(id("f")), undefined, key); assert.throws(() => other.token(first.ref), /revoked/, key);
  }
  const changed = record(); changed.RequestJSON = changed.RequestJSON.replace("physical-model", "another-model");
  assert.throws(() => journal.prepare(decodeDispatchRecord(wire(changed), scope), capabilitiesDigest), /binding_changed/);
  assert.throws(() => journal.prepare(r, hash("9")), /binding_changed/);
});

test("encrypted request swapping fails closed", t => {
  const f = disk(t), h = f.open(), journal = h.store.grantRequestJournal(scope, () => {}), r = decodeDispatchRecord(wire(record()), scope), first = journal.prepare(r, capabilitiesDigest);
  const otherRecord = record(); otherRecord.ID = id("8"); const other = journal.prepare(decodeDispatchRecord(wire(otherRecord), scope), capabilitiesDigest);
  h.db.prepare("UPDATE team_grant_requests SET ciphertext=(SELECT ciphertext FROM team_grant_requests WHERE ref=?) WHERE ref=?").run(first.ref, other.ref);
  assert.throws(() => journal.token(other.ref), /corrupt/);
});

test("logout clears a registered closed workspace after registry restart", t => {
  const f = disk(t), project = join(f.root, "project"); mkdirSync(project);
  let raw: string | null = null;
  const options = { localAppData: f.root, accountScope: scope.accountScope,
    openDatabase: (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile: () => ({ externalWriterCASVerified: true, read: () => raw,
      createIfAbsent: (_: string, value: string) => { raw = value; return "applied" as const; },
      compareAndReplace: () => "unknown" as const, inspectCommit: () => raw ? "durably_applied" as const : "not_started" as const }) };
  let registry = new TeamPublicWorkspaceRegistry(options);
  try {
    const workspace = registry.open(resolvePhysicalWorkspace(project), "execution", () => {}), r = workspace.store.registration;
    const path = teamContextPaths(f.root, scope.accountScope, r.workspaceId).databasePath;
    const db = new DatabaseSync(path) as unknown as TeamSqliteDatabase;
    try {
      const owner = { ...scope, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch, projectKey: r.projectKey,
        physicalWorkspaceId: r.physical.physicalId, clientInstanceId: workspace.clientInstanceId };
      const journal = new TeamGrantRequestJournal(db, owner, () => {}, { dpapiTransform: f.transform });
      journal.prepare(decodeDispatchRecord(wire(record(owner)), owner), capabilitiesDigest);
    } finally { db.close(); }
    workspace.close(true); registry.close(); registry = new TeamPublicWorkspaceRegistry(options);
    registry.freezeAuthorization("7");
    const observer = new DatabaseSync(path);
    try {
      assert.equal(observer.prepare("SELECT ciphertext FROM team_grant_requests").get()!.ciphertext, null);
      assert.equal(observer.prepare("SELECT state FROM team_grant_requests").get()!.state, "revoked");
      assert.ok(observer.prepare("SELECT 1 FROM team_auth_tombstones WHERE auth_generation='7'").get());
    } finally { observer.close(); }
  } finally { registry.close(); }
});

test("runtime aborts every session before any erasure and attempts all registries after local failure", () => {
  const calls: string[] = [], fake = {
    sessions: new Map([1, 2].map(i => [i, { session: { freezeAuthorization() { calls.push("abort" + i); } } }])),
    registries: new Map([1, 2].map(i => [i, { freezeAuthorization(value: string) { assert.equal(value, "7"); calls.push("erase" + i); if (i === 1) throw Error("local failure"); } }])) };
  assert.throws(() => TeamPublicRuntime.prototype.freezeAuthorization.call(fake, "7"), /freeze_incomplete/);
  assert.deepEqual(calls, ["abort1", "abort2", "erase1", "erase2"]);
});

test("main grant callbacks bind the persisted login generation and captured dispatch client", async () => {
  const path = resolve("packages/runtime/src/main.ts"), text = readFileSync(path, "utf8"), source = ts.createSourceFile(path, text, ts.ScriptTarget.Latest, true);
  const declaration = source.statements.find(node => ts.isFunctionDeclaration(node) && node.name?.text === "currentPublicTeamRuntime")!;
  let ports: ts.ObjectLiteralExpression | undefined;
  const visit = (node: ts.Node) => { if (ts.isNewExpression(node) && node.expression.getText(source) === "TeamPublicRuntime") ports = node.arguments![0] as ts.ObjectLiteralExpression; ts.forEachChild(node, visit); }; visit(declaration);
  assert.ok(ports);
  const callback = (name: string, globals: Record<string, unknown>) => {
    const property = ports!.properties.find(node => ts.isPropertyAssignment(node) && node.name.getText(source) === name) as ts.PropertyAssignment;
    assert.ok(property); return runInNewContext(ts.transpileModule("(" + property.initializer.getText(source) + ")", { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText, globals);
  };
  let current = true, generation = 7, logout = 0, userID = "owner";
  const owner = { owner: { answerUserId: "owner" } };
  const auth = callback("authGeneration", { currentTeamBridgeClient: () => ({ isTeamAccountScopeCurrent: () => current }),
    readState: () => ({ codexPlusPlus: { aiOpenToolAuth: { authGeneration: generation, userID } } }),
    normalizedAiOpenToolAuthGeneration: (n: number) => n, cleanOptionalString: (s: string) => s, effectiveAiOpenToolLogoutGeneration: () => logout });
  assert.equal(auth(owner), "7"); generation = 8; assert.equal(auth(owner), "8");
  logout = 8; assert.throws(() => auth(owner), /authorization_stale/); logout = 0;
  userID = "other"; assert.throws(() => auth(owner), /authorization_stale/); userID = "owner";
  current = false; assert.throws(() => auth(owner), /owner_scope_stale/);
  const calls: string[] = [], client = (name: string) => ({ teamContextCapabilities() {}, teamControl() {}, teamDispatch() { calls.push(name); } });
  let bridge = client("original"); const transport = callback("transport", { currentTeamBridgeClient: () => bridge })();
  bridge = client("replacement"); await transport.teamDispatch({}); assert.deepEqual(calls, ["original"]);
  for (const name of ["saveAiOpenToolAuthState", "applyAiOpenToolAuthLogoutTombstone"]) {
    const node = source.statements.find(node => ts.isFunctionDeclaration(node) && node.name?.text === name)!;
    assert.ok(node.getText(source).includes("publicTeamRuntime?.freezeAuthorization"), name);
  }
});

test("full int64 recovery binding is journaled and sent losslessly; legacy executor fails closed", async t => {
  const f = disk(t), h = f.open(), exactScope = { ...scope, runVersion: "9007199254740993", workerEpoch: "9223372036854775807" }, revision = "9007199254740995";
  const journal = new TeamGrantRequestJournal(h.db, exactScope, () => {}, { dpapiTransform: f.transform });
  journal.prepare(decodeDispatchRecord(wire(record(exactScope, revision)), exactScope), capabilitiesDigest);
  let calls = 0;
  const client = new TeamGrantRequestClient(journal, { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    const body = Buffer.from(request.body!).toString(), parsed = parseDispatchJSON(body) as any; calls++;
    if (calls === 1) return denied();
    if (calls === 2) {
      assert.match(body, /"run_version":9007199254740993/); assert.match(body, /"worker_epoch":9223372036854775807/); assert.match(body, /"task_revision":9007199254740995/);
      return reply(descriptor(exactScope, revision));
    }
    return reply(grant(parsed.grant_token, exactScope));
  } });
  await assert.rejects(client.acquire(decodeDispatchRecord(wire(record(exactScope, revision)), exactScope), capabilitiesDigest, new AbortController().signal), /integer_out_of_range/);
  assert.equal(calls, 3); const fact = journal.find(id("f"))!; assert.equal(fact.binding.taskRevision, revision); assert.equal(fact.state, "leased");
});

// Keep the real SQLite inbox, sealed request journal and grant client. Only the
// already accepted turn wrapper is supplied here, avoiding a second context.
type SessionPumpProbe = {
  startAdvancing(runId: string, signal: AbortSignal): void;
  close(): Promise<void>;
  driverTask?: Promise<void>;
  driverError?: unknown;
};
function pumpProbe(session: TeamPublicRunSession): SessionPumpProbe { return session as unknown as SessionPumpProbe; }
async function waitForPump(check: () => boolean): Promise<void> {
  const deadline = performance.now() + 3000;
  while (!check()) {
    assert.ok(performance.now() < deadline, "independent session pump checkpoint timed out");
    await new Promise(resolve => setTimeout(resolve, 5));
  }
}
function ordinaryPumpFixture(t: TestContext) {
  const h = queuedDispatches(t);
  h.tasks[1].purpose = ""; // Two admitted ordinary roles, not patrol priority.
  const options = (h.session as any).options;
  let closed = false;
  options.workspace.close = () => { closed = true; };
  return { ...h, options, pump: pumpProbe(h.session), closed: () => closed };
}

test("independent session pump finishes two journaled roles while adapter SSE is unread", { timeout: 5000 }, async t => {
  const h = ordinaryPumpFixture(t), signal = new AbortController(), accepted = h.h.host.store.acceptedContext("grant-context")!;
  let acceptedLocally = false, eventReads = 0;
  const execute = h.options.roleExecutor.execute;
  h.options.roleExecutor.execute = async (input: any) => {
    const result = await execute(input);
    h.tasks.find(task => task.id === input.task.id)!.state = "completed";
    return result;
  };
  const prepared: PreparedPublicTeamTurn = {
    context: { action: "project_adopt", body: Buffer.from(accepted.rawBody) },
    acceptReceipt: receipt => assert.deepEqual(receipt, accepted.receipt),
    startBody: () => Buffer.from(JSON.stringify({ model: "team:1", context_receipt_id: accepted.receipt.context_receipt_id })),
    runAccepted: value => { assert.equal(value.run_id, scope.runId); assert.ok(h.h.host.store.acceptedContext("grant-context")); acceptedLocally = true; },
    start: (runId, currentSignal) => { assert.equal(acceptedLocally, true); h.pump.startAdvancing(runId, currentSignal); },
    beforeEvents: async (runId, currentSignal) => h.pump.startAdvancing(runId, currentSignal),
    projectEvents: () => ({ sse: ": bounded observation\n\n", terminal: false }),
    close: () => h.pump.close(),
  };
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1", "team-dispatch/v1"],
    teamControl: async request => {
      if (request.action === "project_adopt") return reply(accepted.receipt);
      if (request.action === "run_start") return reply({ run_id: scope.runId });
      assert.equal(request.action, "run_events"); eventReads++; return reply({ events: [], cursor: 0 });
    } };
  const adapter = new PublicTeamTurnAdapter({
    requiredCapabilities: () => Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key => [key, true])) as never,
    ownerScope: async () => h.options.binding.ownerScope, assertOwnerScope() {}, transport: () => transport, prepare: async () => prepared,
  });
  let response: Response | null = null;
  try {
    response = await adapter.handle({ request: { model: "team:1", stream: true }, rawBody: "{}", signal: signal.signal, compact: false });
    assert.equal(response?.status, 200);
    // Do not acquire a reader or consume text: the stream's one buffered pull
    // cannot drive the second role after backpressure stops observation.
    await waitForPump(() => h.records.every(row => h.journal.find(row.ID)?.state === "finished"));
    assert.deepEqual(h.executed, h.records.map(row => row.TaskID));
    assert.deepEqual(h.issued, h.executed);
    assert.equal(eventReads, 1);
    assert.equal(h.closed(), false);
  } finally { await response?.body?.cancel(); await h.pump.close(); }
  assert.equal(h.closed(), true);
});

test("independent session pump coalesces repeated wakes and direct advance across the whole claim", { timeout: 5000 }, async t => {
  const h = ordinaryPumpFixture(t), controller = new AbortController();
  let release!: () => void, entered = false, active = 0, maximum = 0;
  const blocked = new Promise<void>(resolve => { release = resolve; }), execute = h.options.roleExecutor.execute;
  h.options.roleExecutor.execute = async (input: any) => {
    active++; maximum = Math.max(maximum, active); entered = true;
    try { await blocked; const result = await execute(input); h.tasks.find(task => task.id === input.task.id)!.state = "completed"; return result; }
    finally { active--; }
  };
  try {
    h.pump.startAdvancing(scope.runId, controller.signal);
    await waitForPump(() => entered);
    const first = h.session.advance(scope.runId, controller.signal);
    for (let i = 0; i < 8; i++) {
      h.pump.startAdvancing(scope.runId, controller.signal);
      assert.equal(h.session.advance(scope.runId, controller.signal), first);
    }
    assert.equal(h.actions.filter(action => action === "run_get").length, 1);
    assert.equal(h.issued.length, 1);
    assert.equal(h.journal.find(h.records[0].ID)!.state, "claimed");
    release(); await first;
    await waitForPump(() => h.records.every(row => h.journal.find(row.ID)?.state === "finished"));
    assert.equal(maximum, 1); assert.deepEqual(h.issued, h.records.map(row => row.TaskID));
  } finally { release(); await h.pump.close(); }
});

test("independent session pump close joins deferred executor before closing store or issuing second grant", { timeout: 5000 }, async t => {
  const h = ordinaryPumpFixture(t), controller = new AbortController();
  let release!: () => void, started: AbortSignal | undefined, stopped = false;
  const blocked = new Promise<void>(resolve => { release = resolve; });
  h.options.roleExecutor.execute = async (input: any) => {
    started = input.signal;
    try { await blocked; input.signal.throwIfAborted(); throw Error("must be aborted before release"); }
    finally { stopped = true; }
  };
  try {
    h.pump.startAdvancing(scope.runId, controller.signal);
    await waitForPump(() => started !== undefined);
    let joined = false;
    const closing = h.pump.close().then(() => { joined = true; });
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(started!.aborted, true); assert.equal(joined, false); assert.equal(stopped, false); assert.equal(h.closed(), false);
    assert.equal(h.h.host.db.prepare("SELECT COUNT(*) AS n FROM team_grant_requests").get()!.n, 1);
    assert.equal(h.journal.find(h.records[0].ID)!.state, "claimed");
    assert.equal(h.issued.length, 1);
    release(); await closing;
    assert.equal(stopped, true); assert.equal(h.closed(), true); assert.equal(h.issued.length, 1);
    assert.equal(h.journal.find(h.records[0].ID)!.state, "claimed", "aborted execution stays unknown, never finished");
  } finally { release(); await h.pump.close(); }
});

test("independent session pump observes claimed unknown without new grant or role execution", { timeout: 5000 }, async t => {
  const h = ordinaryPumpFixture(t), controller = new AbortController();
  h.seed("claimed");
  try {
    h.pump.startAdvancing(scope.runId, controller.signal);
    await h.pump.driverTask;
    assert.match(String(h.pump.driverError), /recovery_required/);
    assert.ok(h.actions.includes("run_get")); assert.ok(h.actions.includes("dispatch:watch"));
    assert.deepEqual(h.issued, []); assert.deepEqual(h.executed, []);
    assert.equal(h.actions.includes("role_bundle_get"), false);
    assert.equal(h.journal.find(h.records[0].ID)!.state, "claimed");
    await assert.rejects(h.session.advance(scope.runId, controller.signal), /recovery_required/);
    assert.deepEqual(h.issued, []); assert.deepEqual(h.executed, []);
  } finally { await h.pump.close(); }
});

import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "../src/team/public-team-turn-adapter";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamHandoffDigest, teamBytesDigest, validateTeamContext } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamRoleBudgetWaitObservation } from "../src/team/team-role-attempt-store";

test("budget waiting remains queryable and only observes when due without role or coordinator sends", async t => {
  t.mock.timers.enable({ apis: ["Date"], now: 100_000 });
  const runId = "1".repeat(32), calls: string[] = [];
  const wait: TeamRoleBudgetWaitObservation = { kind: "task_budget_decision", reason: "requires_budget_decision", authorization: "none",
    attemptId: "attempt", runId, taskId: "task", requestKey: "request", historyBindingId: "a".repeat(64), responseSha256: "b".repeat(64),
    firstObservedAt: 100_000, nextCheckAt: 160_000, checkCount: 0, authorityExpiresAtMs: 500_000 };
  const frozenBudget = { max_model_steps: 8, started_model_steps: 3 }, snapshots: unknown[] = [];
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    calls.push(request.action);
    const data = request.action === "run_get" ? { id: runId, session_id: "thread", state: "running", tasks: [{ id: "task", state: "running" }], handoffs: [], budget: frozenBudget }
      : request.action === "run_waits_get" ? { schema: "team-wait-observation/v1", run_id: runId, items: [] } : assert.fail("unexpected control " + request.action);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const session = new TeamPublicRunSession({ binding: { threadId: "thread", clientTurnId: "turn" } as PublicTeamBinding,
    workspace: { clientInstanceId: "client", assertWriteOwnership() {}, store: { authRevoked: () => false,
      handoffAckRecoveryJournal: () => ({ pending: () => [], stopped: () => false, stop() {} }) } } as never,
    transport, toolsCapabilities: {}, budget: { maxModelSteps: 8, maxCostQuota: 50000 }, initialHistoryRaw: "[]", assertScope() {}, authGeneration: () => "1",
    roleExecutor: { execute: async () => assert.fail("budget wait cannot execute"),
      recoverCompleted: async () => assert.fail("budget wait cannot resume a role"), budgetWaits: () => [structuredClone(wait)],
      observeBudgetWaits: (run, snapshot, now) => { assert.deepEqual(run.budget, frozenBudget); snapshots.push(snapshot);
        assert.ok(now >= wait.nextCheckAt, "a fresh durable wait has no lastCheckAt and cannot be observed before due");
        wait.checkCount++; wait.lastCheckAt = now; wait.nextCheckAt = now + Math.min(3_600_000, 60_000 * 2 ** Math.min(wait.checkCount, 6)); } } });
  Object.assign(session, { runId, grantGeneration: "1" });
  const signal = new AbortController().signal;
  assert.equal(session.budgetWaitObservations()[0].requestKey, "request");
  for (let elapsed = 0; elapsed < 60_000; elapsed += 1000) {
    await session.advance(runId, signal); assert.deepEqual(calls, []);
    assert.equal(wait.lastCheckAt, undefined); assert.equal(wait.checkCount, 0); assert.equal(wait.nextCheckAt, 160_000);
    t.mock.timers.tick(1000);
  }
  await session.advance(runId, signal);
  assert.deepEqual(calls, ["run_get", "run_waits_get"]); assert.equal(snapshots.length, 1);
  await session.advance(runId, signal); assert.equal(calls.length, 2);
  assert.equal(session.budgetWaitObservations()[0].firstObservedAt, 100_000);
  const stopped = new AbortController(); stopped.abort(Error("user canceled"));
  await assert.rejects(session.advance(runId, stopped.signal), /user canceled/);
  t.mock.timers.tick(400_000); await assert.rejects(session.advance(runId, signal), /team_role_grant_expired/);
  assert.equal(calls.length, 2); assert.equal((session as any).terminal, false);
});

test("budget waiting bounds an unresponsive run query to five seconds and preserves the wait", async t => {
  t.mock.timers.enable({ apis: ["Date", "setTimeout"], now: 100_000 });
  const runId = "1".repeat(32), calls: string[] = [];
  const wait: TeamRoleBudgetWaitObservation = { kind: "task_budget_decision", reason: "requires_budget_decision", authorization: "none",
    attemptId: "attempt", runId, taskId: "task", requestKey: "request", historyBindingId: "a".repeat(64), responseSha256: "b".repeat(64),
    firstObservedAt: 40_000, nextCheckAt: 100_000, checkCount: 0, authorityExpiresAtMs: 500_000 };
  const before = structuredClone(wait); let querySignal: AbortSignal | undefined;
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request, signal) => {
    calls.push(request.action); assert.equal(request.action, "run_get"); querySignal = signal;
    return new Promise<never>(() => {}); // Transport intentionally ignores cancellation.
  } };
  const session = new TeamPublicRunSession({ binding: { threadId: "thread", clientTurnId: "turn" } as PublicTeamBinding,
    workspace: { clientInstanceId: "client", assertWriteOwnership() {}, store: { authRevoked: () => false,
      handoffAckRecoveryJournal: () => ({ pending: () => [], stopped: () => false, stop() {} }) } } as never,
    transport, toolsCapabilities: {}, budget: { maxModelSteps: 8, maxCostQuota: 50000 }, initialHistoryRaw: "[]", assertScope() {}, authGeneration: () => "1",
    roleExecutor: { execute: async () => assert.fail("failed observation cannot execute"), budgetWaits: () => [structuredClone(wait)],
      observeBudgetWaits: () => assert.fail("an unconfirmed read cannot update wait facts") } });
  Object.assign(session, { runId, grantGeneration: "1" });
  let settled = false;
  const observed = session.advance(runId, new AbortController().signal).then(() => { settled = true; return undefined; }, error => { settled = true; return error; });
  const flush = () => new Promise<void>(resolve => setImmediate(resolve));
  await flush(); assert.deepEqual(calls, ["run_get"]); assert.equal(querySignal?.aborted, false);
  t.mock.timers.tick(4999); await flush(); assert.equal(settled, false);
  t.mock.timers.tick(1); await flush(); assert.equal(settled, true);
  assert.match(String(await observed), /team_budget_wait_observation_timeout/); assert.equal(querySignal?.aborted, true);
  assert.deepEqual(session.budgetWaitObservations(), [before]); assert.equal((session as any).terminal, false);
  assert.deepEqual(calls, ["run_get"], "no waits query, coordination or role dispatch follows the timeout");
});

test("budget waiting does not mask a completed server run", async t => {
  t.mock.timers.enable({ apis: ["Date"], now: 100_000 });
  const runId = "1".repeat(32), calls: string[] = [];
  const wait: TeamRoleBudgetWaitObservation = { kind: "task_budget_decision", reason: "requires_budget_decision", authorization: "none",
    attemptId: "attempt", runId, taskId: "task", requestKey: "request", historyBindingId: "a".repeat(64), responseSha256: "b".repeat(64),
    firstObservedAt: 90_000, nextCheckAt: 100_000, checkCount: 0, authorityExpiresAtMs: 500_000 };
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    calls.push(request.action); assert.equal(request.action, "run_get");
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { id: runId, session_id: "thread", state: "completed", tasks: [], handoffs: [] } })) };
  } };
  const session = new TeamPublicRunSession({ binding: { threadId: "thread", clientTurnId: "turn" } as PublicTeamBinding,
    workspace: { clientInstanceId: "client", assertWriteOwnership() {}, store: { authRevoked: () => false,
      handoffAckRecoveryJournal: () => ({ pending: () => [], stopped: () => false, stop() {}, confirmLegacyCompletedProject:()=>0 }),
      visualHandoffRecoveryJournal: () => ({ pending: () => undefined }) } } as never,
    transport, toolsCapabilities: {}, budget: { maxModelSteps: 8, maxCostQuota: 50000 }, initialHistoryRaw: "[]", assertScope() {}, authGeneration: () => "1",
    roleExecutor: { execute: async () => assert.fail("completed run cannot execute"), budgetWaits: () => [structuredClone(wait)],
      observeBudgetWaits: () => assert.fail("completed run must leave the wait observer") } });
  Object.assign(session, { runId, grantGeneration: "1" });
  await session.advance(runId, new AbortController().signal);
  assert.equal((session as any).terminal, true); assert.deepEqual(calls, ["run_get"]);
  assert.deepEqual(session.budgetWaitObservations(), [wait], "terminal observation retains the historical wait fact");
});

test("completed-report retry never delays cancellation or quiescence reconciliation", async () => {
  for (const state of ["cancel_requested", "awaiting_quiescence", "canceled", "failed"]) {
    const runId="f".repeat(32),calls:string[]=[];
    const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
      calls.push(request.action);return {status:200,body:Buffer.from(JSON.stringify({success:true,data:request.action==="run_get"
        ?{id:runId,session_id:"thread",state,tasks:[],handoffs:[]}:{} }))};
    }};
    const session=new TeamPublicRunSession({binding:{threadId:"thread",clientTurnId:"turn"} as PublicTeamBinding,
      workspace:{clientInstanceId:"client",store:{handoffAckRecoveryJournal:()=>({pending:()=>[],stop(){},stopped:()=>false}),
        visualHandoffRecoveryJournal:()=>({pending:()=>undefined})}} as never,transport,toolsCapabilities:{},budget:{maxModelSteps:1,maxCostQuota:1},
      assertScope(){},initialHistoryRaw:"[]",roleExecutor:{execute:async()=>{throw new Error("must not execute");},
        recoverCompleted:async()=>{throw new Error("must not block cancellation on report retry");}}});
    // Seed only the accepted-run identity to focus on this coordinator transition.
    (session as unknown as {runId:string}).runId=runId;
    await session.advance(runId,new AbortController().signal);
    assert.deepEqual(calls,["run_get",...(["cancel_requested","awaiting_quiescence"].includes(state)?["run_reconcile"]:[])]);
  }
});

for(const crash of ["none","file_before_journal","receipt_before_ack","ack_reply_lost","legacy_ack_reply_lost"] as const)test("public joined context candidate CAS receipt ACK recovers "+crash, async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp,"team-public-run-"));
  t.after(() => { assert.ok(root.startsWith(temp+"\\")); rmSync(root,{recursive:true,force:true}); });
  const cwd = join(root,"project"); mkdirSync(cwd); const physical = resolvePhysicalWorkspace(cwd);
  let raw: string | null = null; const proofs = new Set<string>(); let asserts = 0;
  const file: InitialTeamHandoffFile = { externalWriterCASVerified:true,read:()=>raw,
    createIfAbsent:(id, next)=>{if(raw!==null)return "conflict";raw=next;proofs.add(id);return "applied"},
    compareAndReplace:({commitId,expectedRaw,candidateRaw})=>{if(raw!==expectedRaw)return "conflict";raw=candidateRaw;proofs.add(commitId);return "applied"},
    inspectCommit:id=>proofs.has(id)?"durably_applied":"not_started" };
  const openDatabase=(path:string)=>new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const accountScope="a".repeat(64), registry = new TeamPublicWorkspaceRegistry({ localAppData:root,accountScope,openDatabase,createFile:()=>file });
  const workspace=registry.open(physical,"public-turn",()=>{asserts++});
  const other=new TeamPublicWorkspaceRegistry({localAppData:root,accountScope:"b".repeat(64),openDatabase,createFile:()=>file});
  assert.throws(()=>other.open(physical,"other",()=>{}),/current owner/);other.close();
  const rollout=join(root,"rollout.jsonl");writeFileSync(rollout,JSON.stringify({type:"session_meta",payload:{id:"thread"}})+'\n'+JSON.stringify({type:"event_msg",payload:{type:"task_started",turn_id:"native-turn"}})+'\n');
  const scope={accountScope,generation:0} as TeamOwnerScopeSnapshot;
  const binding: PublicTeamBinding={requestId:"rpc",threadId:"thread",nativeTurnId:"native-turn",clientTurnId:"public-turn",model:"team:1",input:[{type:"text",text:"task"}],ownerScope:scope,physical,rolloutPath:rollout};
  const runId="1".repeat(32),projectId="2".repeat(32),candidateId="3".repeat(32),commitId="4".repeat(32);
  const calls:string[]=[];let revision=0,receiptId="",contextDigest="",candidate:Record<string,unknown>,acked=false,injected=false;
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async (request:any)=>{
    calls.push(request.action);let data:unknown={};
    if(request.action==="project_adopt"||request.action==="project_context"){
      const parsed=validateTeamContext(Buffer.from(request.body).toString(),request.action==="project_adopt"?"adopt":"submit");
      if(revision){assert.equal(parsed.envelope.base_context_receipt_id,receiptId);assert.equal(parsed.envelope.base_digest,contextDigest);assert.ok(proofs.has(commitId));}
      revision++;receiptId=String(revision+5).repeat(32);contextDigest=parsed.digest;
      data={project_id:projectId,context_receipt_id:receiptId,snapshot_id:receiptId,context_revision:revision,digest:contextDigest,workspace_epoch:workspace.store.registration.workspaceEpoch,history_bytes:2};
      if(revision===1){const before=JSON.parse(raw!),next={...before,revision:1,last_commit_id:commitId,parent_digest:before.payload_digest,project_outcome:{state:"accepted",run_id:runId}};delete next.payload_digest;const content=JSON.stringify({...next,payload_digest:teamHandoffDigest(JSON.stringify(next))});candidate={id:candidateId,kind:"project_result",run_version:1,base_receipt_id:receiptId,base_file_digest:teamBytesDigest(raw!),commit_id:commitId,content,file_digest:teamBytesDigest(content),payload_digest:teamHandoffDigest(content)};}
    }else if(request.action==="run_start"){const body=JSON.parse(Buffer.from(request.body).toString());assert.equal(body.context_receipt_id,receiptId);assert.equal(body.max_cost_quota,1);data={run_id:runId};}
    else if(request.action==="run_get"){
      if(!injected&&["file_before_journal","receipt_before_ack","legacy_ack_reply_lost"].includes(crash)){
        injected=true;workspace.store.prepareHandoff(commitId,raw!,String(candidate!.content));raw=String(candidate!.content);proofs.add(commitId);
        if(crash==="receipt_before_ack"||crash==="legacy_ack_reply_lost"){
          workspace.store.recoverHandoff(commitId);
          const context=preparePublicTeamContext({binding,store:workspace.store,clientInstanceId:workspace.clientInstanceId,toolsCapabilities:{tools:[]},handoffRaw:raw,historyRaw:"[]",idempotencyKey:"handoff:"+commitId});
          const accepted=await transport.teamControl(context);workspace.store.acceptContextReceipt("handoff:"+commitId,JSON.parse(Buffer.from(accepted.body).toString()).data);
          if(crash==="legacy_ack_reply_lost")acked=true;
        }
      }
      data={id:runId,project_id:projectId,session_id:"thread",client_instance_id:workspace.clientInstanceId,workspace_id:workspace.store.registration.workspaceId,workspace_epoch:workspace.store.registration.workspaceEpoch,input_snapshot_id:receiptId,worker_epoch:1,version:1,state:acked?"completed":"running",tasks:[],handoffs:acked?[]:[candidate!]};
    }
    else if(request.action==="handoff_ack"){assert.equal(revision,2);assert.equal(request.candidateId,candidateId);assert.equal(JSON.parse(Buffer.from(request.body).toString()).context_receipt_id,receiptId);acked=true;if(crash==="ack_reply_lost")throw Error("actual_project_ack_response_lost");}
    else if(request.action==="run_events")data=acked&&Number(request.afterSequence??0)<1?{events:[{sequence:1,kind:"project.completed",payload:{candidate_id:candidateId,context_receipt_id:receiptId}}],cursor:1}:{events:[],cursor:Number(request.afterSequence??0)};
    else throw new Error(request.action);
    return{status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
  }};
  const session=new TeamPublicRunSession({binding,workspace,transport,toolsCapabilities:{tools:[]},budget:{maxModelSteps:1,maxCostQuota:1},assertScope(){},roleExecutor:{execute:async()=>{throw new Error("no ready role")}}});
  const adapter=new PublicTeamTurnAdapter({requiredCapabilities:()=>Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(k=>[k,true])) as never,
    ownerScope:async()=>scope,assertOwnerScope(){},transport:()=>transport,prepare:async()=>session.prepare()});
  try {const response=await adapter.handle({request:{model:"team:1",stream:true},rawBody:"{}",signal:new AbortController().signal,compact:false});const sse=await response!.text();assert.match(sse,/response.completed/);assert.equal(acked,true);assert.ok(asserts>0);assert.deepEqual(calls.filter(action=>action!=="run_events").slice(0,crash==="legacy_ack_reply_lost"?4:5),crash==="legacy_ack_reply_lost"?["project_adopt","run_start","run_get","project_context"]:["project_adopt","run_start","run_get","project_context","handoff_ack"]);}
  finally{registry.close();}
  if(crash==="ack_reply_lost"){
    const db=new DatabaseSync(teamContextPaths(root,accountScope,workspace.store.registration.workspaceId).databasePath,{readOnly:true});
    try{const row=db.prepare("SELECT state_json FROM team_handoff_ack_recovery WHERE commit_id=?").get(commitId);assert.ok(row,"project ACK must be durable before send");const checkpoint=JSON.parse(String(row.state_json));assert.equal(checkpoint.state,"acked");assert.equal(checkpoint.sendCount,1);assert.equal(checkpoint.failureCount,1);assert.equal(db.prepare("SELECT status FROM team_outbox WHERE event_id=?").get(commitId)!.status,"acked");assert.equal(calls.filter(x=>x==="handoff_ack").length,1);}finally{db.close();}
  }
  if(crash==="legacy_ack_reply_lost"){
    const db=new DatabaseSync(teamContextPaths(root,accountScope,workspace.store.registration.workspaceId).databasePath,{readOnly:true});
    try{assert.equal(db.prepare("SELECT status FROM team_outbox WHERE event_id=?").get(commitId)!.status,"acked");assert.equal(db.prepare("SELECT state_json FROM team_handoff_ack_recovery WHERE commit_id=?").get(commitId),undefined);assert.equal(db.prepare("SELECT COUNT(*) AS n FROM team_handoff_ack_recovery_events WHERE commit_id=? AND kind='legacy-project-completion-confirmed'").get(commitId)!.n,1);assert.equal(calls.filter(x=>x==="handoff_ack").length,0);}finally{db.close();}
  }
  const reopened=new TeamPublicWorkspaceRegistry({localAppData:root,accountScope,openDatabase,createFile:()=>file});
  assert.equal(reopened.clientInstanceId,workspace.clientInstanceId);const again=reopened.open(physical,"next-turn",()=>{});assert.equal(again.store.registration.workspaceId,workspace.store.registration.workspaceId);again.close(true);reopened.close();
});

for (const evaluationMode of [false, true])
test("public turn retry rehydrates the idempotent server run after controller state is lost: " + (evaluationMode ? "evaluation" : "ordinary"), async t => {
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-public-retry-"));
  t.after(() => { assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true }); });
  const cwd = join(root, "project"); mkdirSync(cwd); const physical = resolvePhysicalWorkspace(cwd);
  let raw: string | null = null; const proofs = new Set<string>();
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: true, read: () => raw,
    createIfAbsent: (id, next) => { if (raw !== null) return "conflict"; raw = next; proofs.add(id); return "applied"; },
    compareAndReplace: ({ commitId, expectedRaw, candidateRaw }) => { if (raw !== expectedRaw) return "conflict"; raw = candidateRaw; proofs.add(commitId); return "applied"; },
    inspectCommit: id => proofs.has(id) ? "durably_applied" : "not_started" };
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const accountScope = "a".repeat(64); let registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope, openDatabase, createFile: () => file });
  const workspace = registry.open(physical, "retry-key", () => {});
  const rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "thread" } }) + "\n" + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const scope = { accountScope } as TeamOwnerScopeSnapshot;
  const binding: PublicTeamBinding = { requestId: "rpc", threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "retry-key", model: "team:1", input: [{ type: "text", text: "retry fixture" }], ownerScope: scope, physical, rolloutPath: rollout };
  const runId = "1".repeat(32), projectId = "2".repeat(32), calls: string[] = [];
  let revision = 0, receiptId = "", contextDigest = "", completed = false;
  let firstEvaluation = true, frozenEvaluationBody = "";
  const evaluation = { idempotency_key: "eval", project_definition: "Fixed project", acceptance_criteria: ["Independent check"], models: ["glm-5.3-flash"], weights: { quality:45, cost:40, time:15 } };
  const contextReplies = new Map<string, { raw: string; data: unknown }>();
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: any) => {
    calls.push(request.action); let data: unknown = {};
    if (request.action === "project_adopt" || request.action === "project_context") {
      const parsed = validateTeamContext(Buffer.from(request.body).toString(), request.action === "project_adopt" ? "adopt" : "submit");
      const raw = Buffer.from(request.body).toString(), key = parsed.envelope.idempotency_key as string;
      const replay = contextReplies.get(key);
      if (replay) { assert.equal(raw, replay.raw, "context replay retains original bytes"); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: replay.data })) }; }
      if (revision) { assert.equal(parsed.envelope.base_context_receipt_id, receiptId); assert.equal(parsed.envelope.base_digest, contextDigest); }
      revision++; receiptId = String(revision + 5).repeat(32); contextDigest = parsed.digest;
      data = { project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId, context_revision: revision, digest: contextDigest, workspace_epoch: workspace.store.registration.workspaceEpoch, history_bytes: 2 };
      contextReplies.set(key, { raw, data });
    } else if (request.action === "evaluation_run_start") {
      assert.equal(evaluationMode,true);
      const bytes = Buffer.from(request.body).toString();
      if (frozenEvaluationBody) assert.equal(bytes,frozenEvaluationBody,"restart preserves the exact wrapper");
      frozenEvaluationBody = bytes;
      const body = JSON.parse(bytes); assert.deepEqual(body.evaluation,evaluation);
      assert.equal(body.start.idempotency_key,binding.clientTurnId); assert.equal(body.start.context_receipt_id,receiptId);
      assert.equal(body.start.max_model_steps,1,"new defaults do not increase original budget");
      completed = true;
      const content = JSON.stringify({schema:"team-evaluation-plan/v1",input:{...body.evaluation,run_id:runId},project_id:projectId,max_model_steps:1,max_cost_quota:1});
      data = {run:{run_id:runId},evaluation:{id:"3".repeat(32),document_version_id:"4".repeat(32),sha256:teamBytesDigest(content),content}};
      if (firstEvaluation) { firstEvaluation = false; throw Error("lost evaluation response after server commit"); }
    } else if (request.action === "run_start") {
      const body = JSON.parse(Buffer.from(request.body).toString()); assert.equal(body.idempotency_key, binding.clientTurnId); assert.equal(body.context_receipt_id, receiptId); completed = true; data = { run_id: runId };
    } else if (request.action === "run_get") {
      data = { id: runId, project_id: projectId, session_id: binding.threadId, version: 1, state: completed ? "completed" : "running", tasks: [], handoffs: [] };
    } else if (request.action === "run_events") data = { events: [], cursor: 0 };
    else throw new Error(request.action);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const makeAdapter = (current: typeof workspace, first = false) => {
    const session = new TeamPublicRunSession({ binding, workspace: current, transport, toolsCapabilities: { tools: [] }, budget: { maxModelSteps: first ? 1 : 8, maxCostQuota: first ? 1 : 50000 }, evaluation: evaluationMode && first ? evaluation : undefined, assertScope() {}, roleExecutor: { execute: async () => { throw new Error("no ready role"); } } });
    return new PublicTeamTurnAdapter({ requiredCapabilities: () => Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key => [key, true])) as never,
      ownerScope: async () => scope, assertOwnerScope() {}, transport: () => transport, prepare: async () => session.prepare() });
  };
  try {
    const first = await makeAdapter(workspace,true).handle({ request: { model: "team:1", stream: true }, rawBody: "{}", signal: new AbortController().signal, compact: false });
    assert.equal(first?.status, evaluationMode ? 502 : 200); await first!.text(); workspace.close(true);
    registry.close();
    registry = new TeamPublicWorkspaceRegistry({localAppData:root,accountScope,openDatabase,createFile:()=>file});
    if (evaluationMode) {
      const journalPath=teamContextPaths(root,accountScope,workspace.store.registration.workspaceId).databasePath;
      const inspect=new DatabaseSync(journalPath);
      inspect.prepare("INSERT INTO team_model_transport VALUES(?,?,?)").run("unknown-evaluation","unknown","{}");
      assert.throws(()=>registry.recoverEvaluationStart(binding,"generation-1",()=>{}),/reconciliation_required/);
      assert.ok(inspect.prepare("SELECT 1 FROM team_model_transport WHERE binding_id=?").get("unknown-evaluation"));
      inspect.prepare("DELETE FROM team_model_transport WHERE binding_id=?").run("unknown-evaluation");inspect.close();
      assert.equal(registry.recoverEvaluationStart({...binding,clientTurnId:"another-turn"},"generation-1",()=>{}),false);
      assert.equal(registry.recoverEvaluationStart(binding,"generation-1",()=>{}),true);
    }
    const reopened = registry.open(physical, "retry-key", () => {});
    const retry = await makeAdapter(reopened).handle({ request: { model: "team:1", stream: true }, rawBody: "{}", signal: new AbortController().signal, compact: false });
    assert.equal(retry?.status, 200); const retryBody = await retry!.text(); assert.match(retryBody, /response.completed/);
    assert.equal(revision, 1, "same turn replays original context receipt without revision renewal");
    assert.equal(calls.filter(action => action === (evaluationMode ? "evaluation_run_start" : "run_start")).length, 2, "retry must replay the same idempotency key, not create a third run");
    if (evaluationMode) assert.equal(calls.includes("run_start"),false,"evaluation cannot downgrade to ordinary start");
    reopened.close(true);
  } finally { registry.close(); }
});

for (const interruption of ["recovered", "recovered_503", "ack_while_observer_waits", "deadline", "cancel", "native_cancel", "authorization", "unauthorized", "forbidden", "identity", "unresponsive", "hourly", "no_checkpoint", "first_query_reject", "first_query_cancel", "first_query_timeout"] as const)
test("active public SSE retains original role-result ACK through backend outage: " + interruption, async t => {
  // The real adapter owns the original session and consumes its SSE throughout;
  // recovery is driven by its background pump, never by a test helper replay.
  const temp = resolve(process.env.TEMP!); assert.match(temp, /^D:\\team-scratch\\/i);
  const root = mkdtempSync(join(temp, "team-active-ack-"));
  const cwd = join(root, "project"); mkdirSync(cwd); const physical = resolvePhysicalWorkspace(cwd);
  let raw: string | null = null, fileCommits = 0; const proofs = new Set<string>();
  const file: InitialTeamHandoffFile = { externalWriterCASVerified: true, read: () => raw,
    createIfAbsent: (id, next) => { if (raw !== null) return "conflict"; raw = next; proofs.add(id); return "applied"; },
    compareAndReplace: ({ commitId, expectedRaw, candidateRaw }) => {
      if (raw !== expectedRaw) return "conflict";
      fileCommits++; raw = candidateRaw; proofs.add(commitId); return "applied";
    }, inspectCommit: id => proofs.has(id) ? "durably_applied" : "not_started" };
  const openDatabase = (path: string) => new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const accountScope = "a".repeat(64), scope = { accountScope, generation: 7 } as TeamOwnerScopeSnapshot;
  const registry = new TeamPublicWorkspaceRegistry({ localAppData: root, accountScope, openDatabase, createFile: () => file });
  const workspace = registry.open(physical, "original-turn", () => {}), registration = workspace.store.registration;
  const db = new DatabaseSync(teamContextPaths(root, accountScope, registration.workspaceId).databasePath);
  const rollout = join(root, "rollout.jsonl");
  writeFileSync(rollout, JSON.stringify({ type: "session_meta", payload: { id: "thread" } }) + "\n"
    + JSON.stringify({ type: "event_msg", payload: { type: "task_started", turn_id: "native-turn" } }) + "\n");
  const binding: PublicTeamBinding = { requestId: "rpc", threadId: "thread", nativeTurnId: "native-turn", clientTurnId: "original-turn",
    model: "team:1", input: [{ type: "text", text: "original task" }], ownerScope: scope, physical, rolloutPath: rollout };
  const runId = "1".repeat(32), projectId = "2".repeat(32), candidateId = "3".repeat(32), commitId = "4".repeat(32);
  const budget = Object.freeze({ maxModelSteps: 12, maxCostQuota: 50000, policyVersion: "b".repeat(64) });
  const serverBudget = Object.freeze({ max_model_steps: 12, max_cost_quota: 50000, policy_version: budget.policyVersion,
    started_model_steps: 1, reserved_quota: 0, settled_quota: 10 });
  const calls: string[] = [], ackBodies: string[] = [];
  let revision = 0, receiptId = "", contextDigest = "", candidate: Record<string, unknown>;
  let unavailable = false, acked = false, originalStartRaw = "";
  let releaseRecoveryAck: (() => void) | undefined, interruptedPendingAck = false;
  t.mock.timers.enable({ apis: ["Date", "setTimeout"], now: Date.UTC(2026, 9, 10) });
  const originalDeadlineAt = Date.now() + (interruption === "hourly" ? 12 * 3600000 : 30000), stop = new AbortController();
  const deadlineTimer = setTimeout(() => stop.abort(Error("original-live-deadline")), originalDeadlineAt - Date.now());
  const check = () => { assert.equal(binding.ownerScope, scope); assert.equal(scope.generation, 7); stop.signal.throwIfAborted(); };
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    check(); calls.push(request.action);
    assert.ok(Date.now() < originalDeadlineAt, "no request may renew the original deadline");
    if (request.action === "run_cancel" && ["native_cancel", "first_query_cancel"].includes(interruption)) return { status: 200, body: Buffer.from('{"success":true,"data":{}}') };
    if (unavailable) {
      if (request.action === "run_events") {
        if (interruption === "unauthorized" || interruption === "forbidden")
          return { status: interruption === "unauthorized" ? 401 : 403, body: Buffer.from("{}") };
        if (interruption === "identity") throw Error("team_owner_scope_changed");
        if (interruption === "unresponsive") return new Promise<never>(() => {});
        if (interruption === "recovered_503") return { status: 503, body: Buffer.from("{}") };
      }
      throw Object.assign(Error("backend unavailable"), { code: "ECONNREFUSED" });
    }
    let data: unknown = {};
    if (request.action === "project_adopt" || request.action === "project_context") {
      const parsed = validateTeamContext(Buffer.from(request.body!).toString(), request.action === "project_adopt" ? "adopt" : "submit");
      if (revision) { assert.equal(parsed.envelope.base_context_receipt_id, receiptId); assert.equal(parsed.envelope.base_digest, contextDigest); }
      revision++; receiptId = String(revision + 5).repeat(32); contextDigest = parsed.digest;
      data = { project_id: projectId, context_receipt_id: receiptId, snapshot_id: receiptId, context_revision: revision,
        digest: contextDigest, workspace_epoch: registration.workspaceEpoch, history_bytes: 2 };
      if (revision === 1) {
        const before = JSON.parse(raw!), next = { ...before, revision: 1, last_commit_id: commitId, parent_digest: before.payload_digest };
        delete next.payload_digest;
        const content = JSON.stringify({ ...next, payload_digest: teamHandoffDigest(JSON.stringify(next)) });
        candidate = { id: candidateId, kind: "role_result", run_version: 1, base_receipt_id: receiptId,
          base_file_digest: teamBytesDigest(raw!), commit_id: commitId, content,
          file_digest: teamBytesDigest(content), payload_digest: teamHandoffDigest(content) };
      }
    } else if (request.action === "run_start") {
      assert.equal(originalStartRaw, "", "the initial user turn must only be sent once");
      originalStartRaw = Buffer.from(request.body!).toString();
      const body = JSON.parse(originalStartRaw);
      assert.equal(body.max_model_steps, budget.maxModelSteps); assert.equal(body.max_cost_quota, budget.maxCostQuota);
      assert.equal(body.budget_policy_version, budget.policyVersion); data = { run_id: runId };
    } else if (request.action === "run_get") {
      assert.equal(request.runId, runId);
      if (interruption === "first_query_reject") throw Object.assign(Error("first run query rejected"), { code: "ECONNREFUSED" });
      if (["first_query_cancel", "first_query_timeout"].includes(interruption)) return new Promise<never>(() => {});
      if (interruption === "no_checkpoint") unavailable = true;
      data = { id: runId, project_id: projectId, session_id: binding.threadId, client_instance_id: workspace.clientInstanceId,
        workspace_id: registration.workspaceId, workspace_epoch: registration.workspaceEpoch, version: 1, worker_epoch: 1,
        state: acked ? "completed" : "running", budget: serverBudget, tasks: [{ id: "5".repeat(32), state: "completed", role_key: "implementer" }],
        handoffs: acked || interruption === "no_checkpoint" ? [] : [candidate!] };
    } else if (request.action === "run_events") {
      if (releaseRecoveryAck && !acked && !interruptedPendingAck) {
        interruptedPendingAck = true;
        return { status: 503, body: Buffer.from("{}") };
      }
      assert.equal(request.runId, runId); data = { events: [], cursor: Number(request.afterSequence) };
    } else if (request.action === "handoff_ack") {
      assert.equal(request.runId, runId); assert.equal(request.candidateId, candidateId);
      const body = Buffer.from(request.body!).toString(); ackBodies.push(body);
      assert.equal(body, JSON.stringify({ commit_id: commitId, context_receipt_id: receiptId }));
      if (ackBodies.length === 1) {
        // The backend rejects this ACK before storing it, then becomes unavailable.
        // RoleResult and the original run/candidate remain durable server facts.
        unavailable = true;
        return { status: 503, body: Buffer.from('{"success":false,"error":{"code":"backend_unavailable"}}') };
      }
      assert.equal(ackBodies.length, 2); assert.equal(body, ackBodies[0]);
      if (interruption === "ack_while_observer_waits") return new Promise(resolve => {
        releaseRecoveryAck = () => { acked = true; resolve({ status: 200, body: Buffer.from('{"success":true,"data":{}}') }); };
      });
      acked = true;
    } else assert.fail("no new role, grant, model, tool or run control is allowed: " + request.action);
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data })) };
  } };
  const execute = t.mock.fn(async () => { throw Error("no role/model/tool execution after the original RoleResult"); });
  const forward = t.mock.fn(async () => { throw Error("no independent model request during ACK recovery"); });
  const session = new TeamPublicRunSession({ binding, workspace, transport, toolsCapabilities: { tools: [] }, budget,
    assertScope: check, initialHistoryRaw: "[]", authGeneration: () => "7", roleExecutor: { execute }, flowForward: forward });
  const prepared = session.prepare();
  const adapter = new PublicTeamTurnAdapter({ requiredCapabilities: () => Object.fromEntries(Object.keys(REQUIRED_TEAM_CAPABILITIES).map(key => [key, true])) as never,
    ownerScope: async () => scope, assertOwnerScope: check, transport: () => transport, prepare: async () => prepared });
  const flushPump = () => new Promise<void>(resolve => setImmediate(resolve));
  const outbox = () => db.prepare("SELECT status FROM team_outbox WHERE event_id=?").get(commitId)?.status;
  const checkpoint = () => JSON.parse(String(db.prepare("SELECT state_json FROM team_handoff_ack_recovery WHERE commit_id=?").get(commitId)!.state_json));
  try {
    const response = await adapter.handle({ request: { model: "team:1", stream: true }, rawBody: "{}", compact: false, signal: stop.signal });
    assert.equal(response?.status, 200);
    let settled = false;
    const consumed = response!.text().then(text => { settled = true; return { text, error: undefined }; },
      error => { settled = true; return { text: "", error }; });
    await flushPump();
    if (interruption.startsWith("first_query_")) {
      if (interruption === "first_query_cancel") { assert.equal(settled, false); await session.cancel(); }
      else if (interruption === "first_query_timeout") { assert.equal(settled, false); t.mock.timers.tick(15000); }
      await flushPump(); assert.equal(settled, true);
      const outcome = await consumed; assert.match(String(outcome.error), /first run query rejected|team_stop_requested|team_run_observation_timeout/);
      assert.equal(calls.filter(action => action === "run_get").length, 1);
      assert.equal(calls.filter(action => action === "run_events").length, 0);
      assert.equal(ackBodies.length, 0); assert.equal(fileCommits, 0);
      assert.equal(execute.mock.callCount(), 0); assert.equal(forward.mock.callCount(), 0); return;
    }
    if (interruption === "no_checkpoint") {
      t.mock.timers.tick(500); await flushPump(); assert.equal(settled, true);
      const outcome = await consumed; assert.match(String(outcome.error), /backend unavailable/);
      assert.equal(ackBodies.length, 0); assert.equal(fileCommits, 0);
      assert.equal(calls.filter(action => action === "run_start").length, 1);
      assert.equal(execute.mock.callCount(), 0); assert.equal(forward.mock.callCount(), 0); return;
    }
    const failed = checkpoint();
    assert.equal(failed.state, "pending"); assert.equal(failed.sendCount, 1); assert.equal(failed.failureCount, 1);
    assert.equal(outbox(), "pending"); assert.equal(fileCommits, 1);
    const frozenFile = raw, frozenStart = originalStartRaw, frozenIdentity = structuredClone(failed.identity);
    // Authorization/identity rejection can close the session before this
    // observation. Read the same durable DB through the independent test
    // connection; never keep the product store open to accommodate a test.
    const originalContextRow = db.prepare("SELECT raw_body,receipt_json FROM team_context_submissions WHERE idempotency_key=? AND state='accepted'").get("handoff:" + commitId);
    assert.ok(originalContextRow);
    const frozenContext = { rawBody: String(originalContextRow.raw_body), receipt: JSON.parse(String(originalContextRow.receipt_json)) };
    const recoveryCalls = calls.length;
    t.mock.timers.tick(500); await flushPump();
    if (interruption === "unresponsive") { t.mock.timers.tick(15000); await flushPump(); }
    if (["unauthorized", "forbidden", "identity"].includes(interruption)) {
      assert.equal(settled, true); const outcome = await consumed;
      assert.match(String(outcome.error), interruption === "identity" ? /scope_changed/ : /team_events_http_(401|403)/);
      assert.equal(ackBodies.length, 1); assert.equal(outbox(), "pending");
    } else if (!interruption.startsWith("recovered") && interruption !== "hourly" && interruption !== "ack_while_observer_waits") {
      assert.equal(settled, false, "temporary observation failure keeps this same SSE alive");
      const observation = db.prepare("SELECT detail_json FROM team_handoff_ack_recovery_events WHERE kind='observation-failure' ORDER BY sequence DESC LIMIT 1").get();
      assert.ok(observation); const detail = JSON.parse(String(observation.detail_json));
      assert.equal(detail.ownerInstanceId, failed.identity.ownerInstanceId); assert.equal(detail.nextAction, "query-original-run-and-events");
      if (interruption === "deadline") t.mock.timers.tick(originalDeadlineAt - Date.now());
      else if (interruption === "native_cancel") await session.cancel();
      else if (interruption === "authorization") session.freezeAuthorization();
      else stop.abort(Error("original-user-cancel"));
      await flushPump(); assert.equal(settled, true); const outcome = await consumed; assert.ok(outcome.error);
      assert.match(String(outcome.error), /original-live-deadline|original-user-cancel|team_stop_requested|team_grant_request_revoked|team_handoff_recovery_authority_expired/);
      assert.equal(ackBodies.length, 1); assert.equal(outbox(), "pending");
      if (interruption === "native_cancel") { assert.equal(checkpoint().state, "suppressed"); assert.equal(calls.filter(action => action === "run_cancel").length, 1); }
    } else {
    assert.equal(settled, false, "temporary observation failure must not cleanup the original session");
    const waiting = checkpoint();
    t.mock.timers.tick(waiting.nextAttemptAt - Date.now()); await flushPump();
    const offline = checkpoint();
    assert.ok(offline.checkFailureCount >= 1); assert.equal(offline.sendCount, 1);
    assert.equal(outbox(), "pending"); assert.equal(acked, false);
    if (interruption === "hourly") {
      while (Date.now() < failed.firstUnresolvedAt + 3600000) {
        const before = checkpoint(), delay = before.nextAttemptAt - Date.now();
        assert.ok(delay > 0 && delay <= 3600000);
        t.mock.timers.tick(delay); await flushPump(); assert.equal(settled, false);
        assert.equal(checkpoint().firstUnresolvedAt, failed.firstUnresolvedAt); assert.equal(outbox(), "pending");
      }
      assert.equal(stop.signal.aborted, false, "one hour is a retry interval cap, never a task expiry");
    }
    unavailable = false;
    t.mock.timers.tick(checkpoint().nextAttemptAt - Date.now()); await flushPump();
    let observerDueAt: number | undefined;
    if (interruption === "ack_while_observer_waits") {
      assert.ok(releaseRecoveryAck); t.mock.timers.tick(500); await flushPump();
      assert.equal(interruptedPendingAck, true); assert.equal(settled, false);
      observerDueAt = checkpoint().nextAttemptAt; assert.ok(observerDueAt! > Date.now() + 1000);
      releaseRecoveryAck(); await flushPump();
    }
    for (let n = 0; n < 4 && !settled; n++) { t.mock.timers.tick(500); await flushPump(); }
    assert.equal(settled, true); const outcome = await consumed; assert.equal(outcome.error, undefined);
    if (observerDueAt !== undefined) assert.ok(Date.now() < observerDueAt, "durable ACK must wake SSE before the pending observer backoff expires");
    assert.equal((outcome.text.match(/event: response.completed/g) ?? []).length, 1);
    assert.equal(outcome.text.includes("event: response.failed"), false);
    const recovered = checkpoint();
    assert.equal(recovered.state, "acked"); assert.equal(recovered.sendCount, 2); assert.equal(recovered.failureCount, 1);
    assert.equal(outbox(), "acked"); assert.equal(acked, true); assert.deepEqual(ackBodies, [failed.bodyRaw, failed.bodyRaw]);
    assert.deepEqual(recovered.identity, frozenIdentity); assert.equal(raw, frozenFile); assert.equal(fileCommits, 1);
    const contextRow = db.prepare("SELECT raw_body,receipt_json FROM team_context_submissions WHERE idempotency_key=?").get("handoff:" + commitId)!;
    assert.equal(contextRow.raw_body, frozenContext!.rawBody); assert.deepEqual(JSON.parse(String(contextRow.receipt_json)), frozenContext!.receipt);
    assert.ok(calls.slice(recoveryCalls).every(action => ["run_get", "run_events", "handoff_ack"].includes(action)));
    assert.equal(calls.filter(action => action === "run_start").length, 1); assert.equal(revision, 2);
    assert.equal(originalStartRaw, frozenStart); assert.equal(execute.mock.callCount(), 0); assert.equal(forward.mock.callCount(), 0);
    assert.deepEqual(serverBudget, { max_model_steps: 12, max_cost_quota: 50000, policy_version: budget.policyVersion,
      started_model_steps: 1, reserved_quota: 0, settled_quota: 10 });
    const countAtRecovery = calls.length;
    t.mock.timers.tick(originalDeadlineAt - Date.now()); await flushPump();
    assert.equal(stop.signal.aborted, true); assert.match(String(stop.signal.reason), /original-live-deadline/);
    assert.equal(Date.now(), originalDeadlineAt); assert.equal(calls.length, countAtRecovery);
    t.mock.timers.tick(3600000); await flushPump(); assert.equal(calls.length, countAtRecovery);
    }
    assert.equal(calls.filter(action => action === "run_start").length, 1); assert.equal(originalStartRaw, frozenStart);
    assert.equal(execute.mock.callCount(), 0); assert.equal(forward.mock.callCount(), 0);
    assert.equal(fileCommits, 1); assert.equal(raw, frozenFile); assert.deepEqual(checkpoint().identity, frozenIdentity);
  } finally {
    stop.abort(Error("test cleanup")); clearTimeout(deadlineTimer); await prepared.close!();
    db.close(); registry.close(); assert.ok(root.startsWith(temp + "\\")); rmSync(root, { recursive: true, force: true });
  }
});

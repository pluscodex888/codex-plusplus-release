import test from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import { TeamRoleAttemptStore, TeamRoleBudgetWaitSaved } from "../src/team/team-role-attempt-store";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { teamBudgetTransportAuthority } from "../src/team/team-budget-dispatch";
import { bindTeamRoleActivationClock, bindTeamRoleLifetimeClock, TeamRoleDeadline } from "../src/team/team-role-lifetime";
import { typedTeamClient } from "../src/team/team-control-client";
import { decodeTeamControlJSON } from "../src/team/team-control-protocol";

function fixture() {
  const old: any = { grant_id: "a".repeat(32), run_id: "b".repeat(32), task_id: "c".repeat(32), client_instance_id: "client",
    workspace_id: "workspace", workspace_epoch: "epoch", run_version: 1, worker_epoch: 1, model: "fixture", reasoning_effort: "low",
    bundle_digest: "d".repeat(64), capabilities_digest: "e".repeat(64), allowed_tools: [], write_paths: [] };
  const receipt = { schema: "team-role-verified-failure-reconciliation/v1", step_id: "f".repeat(32), receipt_sequence: 36, evidence_digest: "1".repeat(64) };
  const authority: any = { schema: "team-role-verified-failure-continuation/v1", state: "prepared", id: "2".repeat(64), recovery_key: "2".repeat(64),
    original_grant_id: old.grant_id, original_step_id: receipt.step_id, receipt_sequence: 36, evidence_digest: receipt.evidence_digest,
    original_request_key: "failed-request", client_attempt_id: "attempt", native_thread_id: "native-thread", new_request_key: "first-recovery-request",
    run_version: 1, worker_epoch: 1, task_revision: 2, activation_nonce: "nonce", deadline: 100, new_client_canonical_digest: "" };
  const prepared: any = { ...old, grant_id: "3".repeat(32), server_now: 90, expires_at: 100, transport_recovery: authority, token: "synthetic" };
  const active: any = { ...prepared, server_now: 92, transport_recovery: { ...authority, state: "active", new_client_canonical_digest: "4".repeat(64) } };
  const originalGrant = { binding: { grantId: old.grant_id, bundleDigest: old.bundle_digest }, reference:{ref:"old-fixture"}, grantSnapshot: old };
  const attempt: any = { id: "attempt", seed: { runId: old.run_id, taskId: old.task_id, runVersion: 1, workerEpoch: 1, role: "assistant", bundleRaw: "{}", historyRaw: "[]" },
    scope: { workspaceId: "workspace", workspaceEpoch: "epoch", clientInstanceId: "client" }, runtime: { nativeThreadId: "native-thread" },
    grant: { binding: { grantId: active.grant_id, bundleDigest: old.bundle_digest }, grantSnapshot: active },
    notForwardedResume: { recoveryKey: authority.recovery_key, requestKey: authority.new_request_key, receipt, activatedAtMs: 1000,
      previous: { grant: originalGrant, runtime: { nativeThreadId: "native-thread" } } },
    budgetWait: { requestKey: "followup", historyBindingId: "history", requestEvidence: { clientCanonicalVersion: "team-role-client-request/v1", clientCanonicalDigest: "5".repeat(64) } } };
  return { old, prepared, active, attempt };
}
async function observed(value: any) {
  const transport: any = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async () => ({ status: 200, body: Buffer.from(JSON.stringify({success:true,data:value})) }) };
  const response = await typedTeamClient(transport)("grant_issue", Buffer.from("{}"), {runId:value.run_id});
  return {response, grant:decodeTeamControlJSON(response).data as Record<string,unknown>};
}

test("active recovery authority stays intact for later budget rounds; first request and other recovery kinds are refused", () => {
  const f=fixture(); assert.deepEqual(teamBudgetTransportAuthority(f.active,f.attempt),f.active.transport_recovery);
  for(const change of [ (x:any)=>delete x.attempt.notForwardedResume.activatedAtMs,
    (x:any)=>x.attempt.budgetWait.requestKey=x.attempt.notForwardedResume.requestKey,
    (x:any)=>x.active.transport_recovery.state="prepared", (x:any)=>x.active.transport_recovery.evidence_digest="6".repeat(64),
    (x:any)=>x.active.transport_recovery.schema="team-role-completed-response-continuation/v1", (x:any)=>x.active.grant_id="7".repeat(32)]) {
    const x=fixture(); change(x); assert.throws(()=>teamBudgetTransportAuthority(x.active,x.attempt));
  }
});

test("activation clock cannot extend prepare deadline or reconstruct authority from persisted JSON", async t => {
  t.mock.timers.enable({apis:["setTimeout"]}); let now=0; t.mock.method(performance,"now",()=>now);
  const f=fixture(), first=await observed(f.prepared); bindTeamRoleLifetimeClock(first.grant,first.response);
  now=5000; t.mock.timers.tick(5000);
  const second=await observed(f.active); bindTeamRoleActivationClock(first.grant,second.grant,second.response);
  const deadline=new TeamRoleDeadline(second.grant,new AbortController().signal); deadline.check();
  // Prepare expires at monotonic 9000; activation's own observation would
  // incorrectly extend it to 12000 without the inherited ceiling.
  now=9000;t.mock.timers.tick(4000);assert.throws(()=>deadline.check(),/expired/);deadline.dispose();
  assert.throws(()=>bindTeamRoleActivationClock(JSON.parse(JSON.stringify(first.grant)),second.grant,second.response),/binding_changed/);
  const changed={...second.grant,grant_id:"8".repeat(32)};
  assert.throws(()=>bindTeamRoleActivationClock(first.grant,changed,second.response),/binding_changed/);
});

test("budget stopped proof requires a complete successful first recovery response in SQLite", () => {
  const f=fixture(),db=new DatabaseSync(":memory:");
  db.exec("CREATE TABLE team_model_transport(binding_id TEXT,request_key TEXT,observation_json TEXT)");
  const store:any=Object.create(TeamRoleAttemptStore.prototype);store.db=db;store.read=()=>f.attempt;
  // Original stop/grant/history checks have their own real journal regression;
  // this case isolates the new first-response proof against actual SQLite.
  store.assertBudgetStopped=()=>{};
  try {
    assert.throws(()=>store.assertBudgetResumeStopped("attempt"),/first_request_unconfirmed/);
    const set=(patch:any)=>{
      db.exec("DELETE FROM team_model_transport");
      const value={requestKey:"first-recovery-request",status:200,complete:true,stepId:"9".repeat(32),...patch};
      db.prepare("INSERT INTO team_model_transport VALUES(?,?,?)").run("history","first-recovery-request",JSON.stringify(value));
    };
    for(const patch of [{status:403},{complete:false},{stepId:null},{requestKey:"other"}]){
      set(patch);assert.throws(()=>store.assertBudgetResumeStopped("attempt"),/first_request_unconfirmed/);
    }
    set({});assert.equal(store.assertBudgetResumeStopped("attempt"),f.attempt);
  } finally {db.close();}
});

test("product budget dispatch consumes the activated lease once without another grant request", async () => {
  const f=fixture(); let resumed=0;
  const run:any={id:f.old.run_id,state:"running",version:1,worker_epoch:1,session_id:"thread",workspace_id:"workspace",workspace_epoch:"epoch",
    client_instance_id:"client",event_sequence:9,budget:{max_model_steps:20,started_model_steps:8,max_cost_quota:50000,settled_quota:2100,reserved_quota:0},
    tasks:[{id:f.old.task_id,state:"running",version:2}]};
  const request={schema:"team-role-budget-rejection/v1",rejected_request_key:"followup",client_canonical_version:"team-role-client-request/v1",
    client_canonical_digest:"5".repeat(64),run_id:run.id,task_id:f.old.task_id,grant_id:f.active.grant_id,session_id:"thread",client_instance_id:"client",
    workspace_id:"workspace",workspace_epoch:"epoch",run_version:1,worker_epoch:1,task_revision:2,bundle_digest:f.old.bundle_digest,rejected_step_state:"not_created",authorization:"none"};
  const calls:string[]=[];
  const transport:any={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async (r:any)=>{
    calls.push(r.action);assert.ok(["run_get","run_events"].includes(r.action));
    return {status:200,body:Buffer.from(JSON.stringify({success:true,data:r.action==="run_get"?run:{cursor:9,events:[{id:999,sequence:9,kind:"task.budget_request_rejected",payload:{http_status:409,code:"team_budget_exhausted",request}}]}}))};
  }};
  const executor:any=new TeamOwnedRoleExecutor({
    assertScope(){},transport,binding:{ownerScope:{generation:1}},
    workspace:{clientInstanceId:"client",assertWriteOwnership(){},store:{
      roleExecutionJournal:()=>({attempts:{
        budgetWaits:()=>[{attemptId:"attempt",taskId:f.old.task_id}],assertBudgetResumeStopped:()=>f.attempt,
      }}),
    }},
  } as never);
  const input={run:{...run,event_sequence:8},task:run.tasks[0],grant:f.prepared,bundle:{},historyRaw:"[]",signal:new AbortController().signal};
  executor.activatedBudgetGrants.set(f.prepared,f.active);
  executor.resumeBudget=async (received:any,control:any)=>{resumed++;assert.equal(received.grant,f.active);assert.equal(control.rejectionEventId,999);throw new TeamRoleBudgetWaitSaved();};
  await assert.rejects(executor.executeWithBudgetDispatch(input,async()=>{throw new TeamRoleBudgetWaitSaved();}),TeamRoleBudgetWaitSaved);
  assert.equal(resumed,1);assert.equal(executor.activatedBudgetGrants.has(f.prepared),false);assert.deepEqual(calls,["run_get","run_events"]);
});

test("public failed-role recovery entry actually reaches the shared budget dispatcher", async () => {
  const f=fixture(), original:any={...f.attempt,grant:f.attempt.notForwardedResume.previous.grant,
    notForwardedResume:{...f.attempt.notForwardedResume,activatedAtMs:undefined,previous:undefined}};
  const run:any={id:f.old.run_id,state:"paused",version:1,worker_epoch:1,session_id:"thread",workspace_id:"workspace",workspace_epoch:"epoch",client_instance_id:"client",
    tasks:[{id:f.old.task_id,state:"running",version:2,role_key:"assistant",bundle_digest:f.old.bundle_digest}]};
  const calls:string[]=[], transport:any={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async (r:any)=>{
    calls.push(r.action);let data:any=run;
    if(r.action==="grant_issue") { const body=JSON.parse(Buffer.from(r.body).toString()); assert.equal(body.role_not_forwarded_recovery.phase,"prepare");
      data={...f.prepared,token:body.grant_token}; }
    return {status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
  }};
  const executor:any=new TeamOwnedRoleExecutor({assertScope(){},transport,binding:{threadId:"thread",ownerScope:{generation:1}},
    workspace:{clientInstanceId:"client",assertWriteOwnership(){},store:{roleExecutionJournal:()=>({
      attempts:{beginNotForwardedResume:()=>original},grants:{restore:()=>({token:"synthetic-old"})},
    })}}} as never);
  let dispatched=0;
  executor.executeRole=async (input:any,_budget:any,_report:any,unsent:any)=>{
    assert.equal(unsent.attemptId,"attempt");assert.equal(input.grant.transport_recovery.state,"prepared");return {submitted:true};
  };
  // run_get returns decoded JSON, so compare identity fields rather than object reference.
  executor.executeWithBudgetDispatch=async (input:any,execute:any)=>{dispatched++;assert.equal(input.run.id,run.id);return execute();};
  const result=await executor.resumeNotForwarded({run,task:run.tasks[0],grant:{},bundle:{},historyRaw:"[]",signal:new AbortController().signal},
    {attemptId:"attempt",receipt:original.notForwardedResume.receipt,ackCommitId:"ack"});
  assert.deepEqual(result,{submitted:true});assert.equal(dispatched,1);assert.deepEqual(calls,["run_get","grant_issue"]);
});

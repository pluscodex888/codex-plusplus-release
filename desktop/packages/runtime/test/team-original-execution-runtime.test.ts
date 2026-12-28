import test from "node:test";
import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { originalExecutionWorkspaceFixture, runId, historyRaw } from "./support/team-original-execution-workspace-fixture";
import { TeamPublicBindingRegistry } from "../src/team/team-public-binding";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { PublicTeamTurnAdapter } from "../src/team/public-team-turn-adapter";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import type { TeamDispatchTransport } from "../src/team/team-dispatch-protocol";

for(const mode of ["resumed","continuation_planning","awaiting_plan_commit","budget_adjusted","paused","active_owner","execution_disabled","budget_changed","wrong_session","canceled"] as const)
test("actual trusted binding/runtime/adapter observes the original run: "+mode,async t=>{
  const f=originalExecutionWorkspaceFixture(t,{tools:[]});
  const originalStart=f.startRaw,originalSource=f.db.prepare("SELECT * FROM team_public_run_sources").all();
  const originalResponses=f.db.prepare("SELECT * FROM team_model_responses").all(),originalBudget=structuredClone(f.run.budget);
  const originalLock=f.locks.prepare("SELECT token,execution_hash,owner_hash FROM team_physical_locks").get();
  if(mode!=="active_owner")f.reopen();
  const scope:TeamOwnerScopeSnapshot={...f.binding.ownerScope,generation:8};
  const assertScope=(value:TeamOwnerScopeSnapshot)=>assert.equal(value,scope);
  const rollout=join(f.root,"consumer.jsonl");
  writeFileSync(rollout,JSON.stringify({type:"session_meta",payload:{id:"thread",cwd:f.physical.canonicalRoot}})+"\n"
    +JSON.stringify({type:"event_msg",payload:{type:"task_started",turn_id:"consumer-native"}})+"\n");
  const bridge={identity:{},scope:async()=>scope,assertScope};
  const bindings=new TeamPublicBindingRegistry({nativeHome:f.root,currentBridge:()=>bridge,resolveRollout:async()=>rollout});
  const intent={requestId:"recover-rpc",threadId:"thread",model:"team:1",cwd:f.physical.canonicalRoot,input:[{type:"text",text:"恢复原任务"}]};
  const control=bindings.originalRunResumeControl(intent,runId,scope);
  bindings.capture(intent,undefined,control);bindings.acceptStarted("thread",intent.requestId,"consumer-native");
  const calls:string[]=[],run:Record<string,unknown>={...structuredClone(f.run),handoffs:f.run.handoffs.map(c=>({...c,state:"accepted",committed_receipt_id:c.context_receipt_id}))};
  if(mode==="budget_changed")run.budget={...f.run.budget,max_model_steps:99};
  if(mode==="budget_adjusted"){
    run.event_sequence=18;
    run.budget={...f.run.budget,max_model_steps:20,policy_version:"original-policy"};
    run.budget_adjustment={schema:"team-applied-budget-adjustment/v1",run_id:runId,decision_id:"approved",decision_digest:"a".repeat(64),event_sequence:15,
      previous_max_model_steps:12,max_model_steps:20,max_cost_quota:50123,started_model_steps_at_decision:1};
  }
  if(mode==="wrong_session")run.session_id="different-thread";
  if(mode==="canceled")run.state="canceled";
  if(mode==="paused")run.state="paused";
  if(mode==="continuation_planning"||mode==="awaiting_plan_commit"){
    run.state=mode==="continuation_planning"?"planning":"awaiting_client_commit";
    run.version=2;run.worker_epoch=2;
  }
  const transport:TeamControlTransport&TeamDispatchTransport={teamContextCapabilities:async()=>["team-context/v1","team-handoff-ack-recovery/v1"],
    teamDispatch:async()=>{assert.fail("completed work must not request a grant");},teamControl:async request=>{
      calls.push(request.action);assert.equal(request.runId,runId);
      let data:unknown;
      if(request.action==="run_get")data=run;
      else if(request.action==="run_reconcile"){
        assert.equal(Buffer.from(request.body!).toString(),JSON.stringify({client_instance_id:f.identity.clientInstanceId}));
        run.state="completed";data={coordination_deferred:false};
      } else if(request.action==="run_events")data={events:[],cursor:0};
      else assert.fail("resume cannot admit or replay: "+request.action);
      return {status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
    }};
  const runtime=new TeamPublicRuntime({bindings,localAppData:f.root,openDatabase:f.options.openDatabase,createWorkspaceRegistry:()=>f.registry,
    workerExecutable:()=>"unavailable-native-worker",ownedExecutable:()=>"unavailable-role",nodeExecutable:()=>process.execPath,
    transport:()=>transport,readCapabilities:async()=>({status:200,body:JSON.stringify({success:true,data:{
      context_execution:{protocol:"team-context/v1",enabled:mode!=="execution_disabled"},
      default_budget:{configured:true,source:"server_default",max_model_steps:99,max_cost_quota:999999,policy_version:"new-policy"},
      handoff_ack_recovery:{schema:"team-handoff-ack-recovery/v1",enabled:true}}})}),
    assertScope,authGeneration:()=>"8",forward:async()=>{assert.fail("no repeated model call");}});
  const target=runtime.originalExecutionResumeTarget({ownerScope:scope,physical:f.physical,threadId:"thread"});
  assert.deepEqual(target,{runId,model:"team:1",teamId:"1"});
  const input={request:{model:"team:1"},rawBody:"{}",headers:{"x-codex-thread-id":"thread"},signal:new AbortController().signal,compact:false};
  if(!["resumed","continuation_planning","awaiting_plan_commit","budget_adjusted"].includes(mode)){
    await assert.rejects(runtime.prepare({...input,ownerScope:scope}));
    assert.equal(calls.includes("run_reconcile"),false);
  }else{
    const adapter=new PublicTeamTurnAdapter({requiredCapabilities:()=>({durableContext:true,rawHistory:true,preToolGate:true,roleThreads:true,handoffFileCAS:true,publicEventProjection:true}),
      transport:()=>transport,ownerScope:async()=>scope,assertOwnerScope:assertScope,prepare:i=>runtime.prepare(i)});
    const response=await adapter.handle(input);assert.ok(response);assert.equal(response.status,200,
      response.status===200?undefined:await response.clone().text());
    const body=await response.text();assert.match(body,/event: response.completed/);
    assert.match(body,/msg_team_business-turn/);assert.doesNotMatch(body,/resp_team_business-turn/);
    assert.equal(calls.filter(action=>action==="run_reconcile").length,1);
    assert.equal(f.db.prepare("SELECT COUNT(*) AS n FROM team_public_run_consumers").get()!.n,1);
    assert.equal(f.db.prepare("SELECT history_raw FROM team_public_run_history WHERE run_id=?").get(runId)!.history_raw,historyRaw);
  }
  assert.deepEqual(f.db.prepare("SELECT * FROM team_public_run_sources").all(),originalSource);
  assert.equal(f.db.prepare("SELECT body_raw FROM team_public_run_starts").get()!.body_raw,originalStart);
  assert.deepEqual(f.db.prepare("SELECT * FROM team_model_responses").all(),originalResponses);
  assert.deepEqual(f.run.budget,originalBudget);
  // A clean completed Run can release the lock; any interrupted admission
  // retains the original logical identity for the next explicit recovery.
  const lock=f.locks.prepare("SELECT token,execution_hash,owner_hash FROM team_physical_locks").get();
  if(lock)assert.deepEqual(lock,originalLock);
});

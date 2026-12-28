import test from "node:test";
import assert from "node:assert/strict";
import {mkdtempSync,mkdirSync,writeFileSync} from "node:fs";
import {join,resolve} from "node:path";
import {DatabaseSync} from "node:sqlite";
import {TeamOwnedRoleExecutor} from "../src/team/team-owned-role-executor";
import {TeamOwnedProvider} from "../src/team/team-owned-provider";
import {TeamPublicWorkspaceRegistry} from "../src/team/team-public-workspace";
import {resolvePhysicalWorkspace,type TeamSqliteDatabase} from "../src/team/team-workspace-lock";
import {canonicalJSON,teamBytesDigest,teamJSONDigest} from "../src/team/team-context-protocol";
import {teamBudgetRequestCanonicalDigest} from "../src/team/team-budget-request-evidence";
import {recoveryContextFixture} from "./support/team-recovery-context-fixture";
import {TeamRoleAttemptStore,TeamRoleBudgetWaitSaved} from "../src/team/team-role-attempt-store";

function sse(item:unknown) {return [
  {type:"response.created",response:{id:"response",status:"in_progress",output:[]}},
  {type:"response.output_item.added",output_index:0,item},
  {type:"response.output_item.done",output_index:0,item},
  {type:"response.completed",response:{id:"response",status:"completed",output:[item]}},
].map(event=>`data: ${JSON.stringify(event)}\n\n`).join("");}

// Real CLI processes, HTTP provider, SQLite journal and read_file operation.
// Server control replies and model output are synthetic and never go online.
for (const recovered of [false,true]) for (const ready of [true,false]) test(`native ${recovered?"recovered ":""}budget dispatch: ${ready?"resume original history":"one deferred decision, no resend"}`,{timeout:45000},async()=>{
  assert.ok(process.env.TEAM_CODEX_EXECUTABLE);const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"bd-")),project=join(root,"p");mkdirSync(project);writeFileSync(join(project,"readme.txt"),"budget native read once");
  const physical=resolvePhysicalWorkspace(project),account="a".repeat(64),runId="b".repeat(32),taskId="c".repeat(32),grantId="d".repeat(32),opId="e".repeat(32);
  let db!:DatabaseSync, handoff:string|null=null;
  const file={externalWriterCASVerified:false,read:()=>handoff,compareAndReplace:()=>"unknown" as const,inspectCommit:()=>"durably_applied" as const,
    createIfAbsent:(_id:string,raw:string)=>{if(handoff!==null)return "conflict" as const;handoff=raw;return "applied" as const;}};
  const registry=new TeamPublicWorkspaceRegistry({localAppData:root,accountScope:account,openDatabase:path=>{db=new DatabaseSync(path);return db as unknown as TeamSqliteDatabase;},createFile:()=>file});
  const workspace=registry.open(physical,"budget-native",()=>{}),store=workspace.store,registration=store.registration,client=workspace.clientInstanceId;
  const historyRaw='[{"type":"message","role":"user","content":"preserve budget task","opaque":1.0}]';
  const role={role_key:"programmer",effective_model:"gpt-6-astra",reasoning_effort:"low"},capabilities=teamBytesDigest("native-budget-capability");
  const base={ready:true,run_id:runId,task_id:taskId,input_snapshot_id:"context",activity_kind:"discovery",role_snapshot:role,
    goal:"Read readme.txt once and return a report",acceptance_ids:["read-once"],acceptance_criteria:["Preserve actual read result"],
    allowed_tools:["read_file"],write_paths:[],remaining_model_steps:1,responsibility:{execution_owner:"programmer",next_action:"dispatch_role"}};
  const digest=teamBytesDigest(canonicalJSON(base)),bundle={...base,bundle_digest:digest};
  const grant={run_id:runId,task_id:taskId,grant_id:grantId,token:"synthetic-native-budget",client_instance_id:client,model:role.effective_model,reasoning_effort:role.reasoning_effort,
    workspace_id:registration.workspaceId,workspace_epoch:registration.workspaceEpoch,capabilities_digest:capabilities,worker_epoch:1,run_version:1,
    expires_at:Math.floor(Date.now()/1000)+120,bundle_digest:digest,allowed_tools:["read_file"],write_paths:[]};
  const task={id:taskId,state:"running",version:1,role_key:role.role_key,bundle_digest:digest};
  const run={id:runId,state:"running",version:1,worker_epoch:1,session_id:"thread",client_instance_id:client,workspace_id:registration.workspaceId,
    workspace_epoch:registration.workspaceEpoch,event_sequence:6,tasks:[task],budget:{max_model_steps:20,started_model_steps:6,max_cost_quota:50000,settled_quota:0,reserved_quota:0}};
  const ctx=recoveryContextFixture({sessionId:"thread",clientInstanceId:client,workspaceId:registration.workspaceId,workspaceEpoch:registration.workspaceEpoch});
  db.prepare("INSERT INTO team_public_run_sources VALUES(?,?,?,?,?,?,?,?,?,NULL)").run("source-turn","thread","1",canonicalJSON({accountScope:account,
    clientInstanceId:client,threadId:"thread",workspaceId:registration.workspaceId,workspaceEpoch:registration.workspaceEpoch}),"[]",historyRaw,"[]",runId,"context");
  db.prepare("INSERT INTO team_context_submissions VALUES(?,?,?,?,?,?,?,?,?)").run("context",ctx.digest,ctx.envelope,"[]","binding","","","accepted",JSON.stringify({snapshot_id:"context",context_receipt_id:"context"}));
  const calls:string[]=[],requests:any[]=[],decisions:any[]=[];let toolCount=0,operationKey="",receipt:any,rejected:any;
  const failedBody=JSON.stringify({error:{code:"insufficient_user_quota"}}),failedStep="9".repeat(32),resumedGrantId="8".repeat(32);
  let recoveryGrant:any,recoveryActivated=false,recoveryReceipt:any;
  const currentGrantId=()=>recovered&&recoveryActivated?resumedGrantId:grantId;
  const ok=(data:unknown)=>({status:200,body:Buffer.from(JSON.stringify({success:true,data}))});
  const transport:any={teamContextCapabilities:async()=>["team-context/v1","team-task-budget-recovery/v1"],teamControl:async(r:any)=>{
    calls.push(r.action);const body=r.body?JSON.parse(Buffer.from(r.body).toString()):{};
    if(r.action==="operation_admit") {toolCount++;assert.equal(toolCount,1);operationKey=body.operation_key;return ok({operation_id:opId,operation_key:operationKey,state:"admitted"});}
    if(r.action==="operation_result") {
      assert.equal(body.state,"completed");assert.match(JSON.stringify(body.result),/budget native read once/);
      receipt={schema:"team-tool-result-receipt/v1",operation_id:opId,operation_key:operationKey,run_id:runId,task_id:taskId,grant_id:currentGrantId(),
        client_instance_id:client,tool_name:"read_file",state:"completed",result_digest:teamJSONDigest(JSON.stringify(body.result))};
      return {status:200,body:Buffer.from(JSON.stringify({success:true,operation_receipt:receipt}))};
    }
    if(r.action==="run_get")return ok({...run,state:recovered&&!recoveryActivated?"paused":"running",event_sequence:rejected?8:6,budget:{...run.budget,started_model_steps:rejected?7:6}});
    if(r.action==="run_events") {
      assert.equal(r.afterSequence,"6");assert.ok(rejected);
      return ok({cursor:8,events:[{id:901,sequence:7,kind:"task.budget_deferred",payload:{}},{id:947,sequence:8,kind:"task.budget_request_rejected",payload:{http_status:409,code:"team_budget_exhausted",request:rejected}}]});
    }
    if(r.action==="task_budget_recover") {
      decisions.push(body);assert.equal(decisions.length,1);assert.equal(body.rejection_event_id,947);assert.equal(body.rejected_request_key,rejected.rejected_request_key);
      assert.equal(body.target_remaining_model_steps,2);assert.notEqual(body.new_recovery_key,body.rejected_request_key);
      return ok({...body,schema:"team-task-budget-recovery/v1",decision_id:"native-decision",state:ready?"ready":"deferred",authorization:ready?"one_request":"none",
        reason:ready?"":"allocation_shortfall",expires_at:grant.expires_at,run_id:runId,task_id:taskId,session_id:"thread",workspace_id:registration.workspaceId,
        workspace_epoch:registration.workspaceEpoch,bundle_digest:digest,capabilities_digest:capabilities,context_receipt_id:"context",previous_grant_id:currentGrantId()});
    }
    if(r.action==="grant_issue"){
      if(!recovered)return ok(grant);
      const req=body.role_not_forwarded_recovery;assert.ok(req);
      if(req.phase==="prepare"){
        assert.equal(recoveryGrant,undefined);
        recoveryGrant={...grant,grant_id:resumedGrantId,token:body.grant_token,server_now:Math.floor(Date.now()/1000),transport_recovery:{...req,
          schema:"team-role-verified-failure-continuation/v1",id:req.recovery_key,state:"prepared",claim_id:recoveryReceipt.claim_id,
          activation_nonce:"native-activation",deadline:grant.expires_at,new_client_canonical_digest:""}};
        delete recoveryGrant.transport_recovery.phase;
      } else {
        assert.equal(req.phase,"activate");assert.equal(recoveryActivated,false);assert.equal(body.grant_token,recoveryGrant.token);
        recoveryGrant={...recoveryGrant,server_now:Math.floor(Date.now()/1000),transport_recovery:{...recoveryGrant.transport_recovery,
          state:"active",new_client_canonical_digest:req.new_client_canonical_digest}};recoveryActivated=true;
      }
      return ok(recoveryGrant);
    }
    assert.fail("unexpected control "+r.action);
  }};
  const executor=new TeamOwnedRoleExecutor({executable:process.env.TEAM_CODEX_EXECUTABLE!,nodeExecutable:process.execPath,accountHome:join(root,"h"),workspace,
    binding:{ownerScope:{accountScope:account,generation:1},threadId:"thread",physical} as any,transport,capabilitiesDigest:capabilities,assertScope(){},
    forward:async raw=>{
      const body=JSON.parse(raw),meta=JSON.parse(body.metadata.aiopentool_team),index=requests.length-(recovered?1:0);requests.push(body);assert.ok(requests.length<=(recovered?4:3));
      assert.equal(meta.run_id,runId);assert.equal(meta.task_id,taskId);assert.equal(meta.grant_id,currentGrantId());
      if(index===-1)return new Response(failedBody,{status:403,headers:{"Content-Type":"application/json","X-AiOpenTool-Team-Step-Id":failedStep}});
      if(index===1){
        rejected={schema:"team-role-budget-rejection/v1",rejected_request_key:meta.model_step_idempotency_key,client_canonical_version:"team-role-client-request/v1",
          client_canonical_digest:teamBudgetRequestCanonicalDigest(raw),run_id:runId,task_id:taskId,grant_id:currentGrantId(),session_id:"thread",client_instance_id:client,
          workspace_id:registration.workspaceId,workspace_epoch:registration.workspaceEpoch,run_version:1,worker_epoch:1,task_revision:1,bundle_digest:digest,
          rejected_step_state:"not_created",authorization:"none"};
        return new Response(JSON.stringify({error:{code:"team_budget_exhausted"}}),{status:409,headers:{"Content-Type":"application/json"}});
      }
      if(index===2){assert.equal(ready,true);assert.equal(decisions.length,1);assert.equal(meta.model_step_idempotency_key,decisions[0].new_recovery_key);
        assert.equal(body.input.filter((i:any)=>i.type==="function_call"&&i.call_id==="read-once").length,1);
        assert.equal(body.input.filter((i:any)=>i.type==="function_call_output"&&i.call_id==="read-once").length,1);assert.equal(toolCount,1);}
      const item=index===0?{type:"function_call",id:"call-read",call_id:"read-once",name:"team_read_file",arguments:JSON.stringify({path:"readme.txt"})}
        :{type:"message",id:"final",role:"assistant",content:[{type:"output_text",text:JSON.stringify({schema_version:1,task_id:taskId,outcome:"delivered",summary:"read once",
          evidence:[{source:"tool_journal",version:receipt.result_digest,actual_result_ref:"operation:"+opId}]}),annotations:[]}]};
      return new Response(sse(item),{headers:{"Content-Type":"text/event-stream","X-AiOpenTool-Team-Step-Id":String(index+1).repeat(32)}});
    }});
  const failures:unknown[]=[];
  const prepare=TeamRoleAttemptStore.prototype.prepareBudgetResume;
  TeamRoleAttemptStore.prototype.prepareBudgetResume=function(id,input){
    const before=JSON.parse(input.preview.expectedRaw),after=JSON.parse(input.preview.nextRaw);
    failures.push({previewItemsBefore:before.items.length,previewItemsAfter:after.items.length,
      changedHistoryKeys:Object.keys(before).filter(k=>canonicalJSON(before[k])!==canonicalJSON(after[k])),
      changedShadows:before.shadows.map((v:unknown,i:number)=>v!==after.shadows[i]),
      addedTypes:after.items.slice(before.items.length).map((v:string)=>JSON.parse(v).type)});
    return prepare.call(this,id,input);
  };
  const listen=TeamOwnedProvider.prototype.listen;
  TeamOwnedProvider.prototype.listen=function(){
    const ports=(this as any).ports,previous=ports.onLocalRejection;
    ports.onLocalRejection=(fact:unknown)=>{failures.push(fact);previous?.(fact);};
    const before=ports.beforeForward;
    if(before)ports.beforeForward=async(...args:unknown[])=>{try{return await before(...args);}catch(error){failures.push({beforeForwardError:error instanceof Error?error.message:"unknown"});throw error;}};
    return listen.call(this);
  };
  try {
    const input={run,task,bundle,grant,historyRaw,signal:new AbortController().signal};
    let execute=()=>executor.execute(input),originalId:string|undefined;
    if(recovered){
      await assert.rejects(execute(),/team_role_turn_failed/);
      const original=store.roleExecutionJournal(1,client).attempts.listRun(runId)[0];originalId=original.id;
      assert.equal(original.state,"unknown");assert.equal(original.cleanup?.state,"complete");assert.equal(toolCount,0);
      const firstMeta=JSON.parse(requests[0].metadata.aiopentool_team);
      recoveryReceipt={schema:"team-role-verified-failure-reconciliation/v1",state:"failed",run_state:"paused",task_state:"running",actual_quota:0,
        billing_state:"not_charged",usage_pending:false,http_status:403,original_request_key:firstMeta.model_step_idempotency_key,external_request_id:"synthetic-failure",
        response_digest:teamBytesDigest(failedBody),next_action:"await_explicit_same_task_continuation",released_quota:700,source_event_sequence:5,receipt_sequence:6,
        step_id:failedStep,claim_id:"7".repeat(32),grant_id:grantId,evidence_digest:teamBytesDigest("synthetic reconciliation"),request_digest:teamBytesDigest("request"),
        wire_digest:teamBytesDigest("wire"),run_id:runId,task_id:taskId,run_version:1,worker_epoch:1};
      // Synthetic prior ACK; this test has no local pause marker. It does not
      // claim to cover the independent handoff/pause proof workflow.
      const ack=store.handoffAckRecoveryJournal(client,"thread");
      ack.stage({runId,candidateId:"candidate",commitId:"ack",contextReceiptId:"context",baseReceiptId:"",runVersion:1,workerEpoch:1,
        candidateRaw:"{}",fileDigest:teamBytesDigest("{}"),payloadDigest:teamBytesDigest("{}"),ownerInstanceId:"owner",candidateKind:"plan"});ack.ack("ack");
      execute=()=>executor.resumeNotForwarded(input,{attemptId:originalId!,receipt:recoveryReceipt,ackCommitId:"ack"});
    }
    if(ready){const result=await execute();assert.equal(result.modelStepId,"3".repeat(32));assert.match(result.historyRaw,/budget native read once/);}
    else await assert.rejects(execute(),TeamRoleBudgetWaitSaved);
    assert.equal(toolCount,1);assert.equal(requests.length,(ready?3:2)+(recovered?1:0));assert.equal(decisions.length,1);
    const attempts=store.roleExecutionJournal(1,client).attempts.listRun(runId);assert.equal(attempts.length,1);
    const attempt=attempts[0];assert.ok(attempt.stopped);assert.equal(attempt.cleanup?.state,"complete");
    assert.equal(attempt.budgetResumes?.length,1);assert.equal(Boolean(attempt.budgetResumes?.[0].activatedAtMs),ready);
    assert.equal(attempt.state,ready?"complete":"unknown");
    if(recovered){assert.equal(attempt.id,originalId);assert.ok(attempt.notForwardedResume?.activatedAtMs);assert.equal(attempt.notForwardedResume?.receipt.step_id,failedStep);
      assert.equal(attempt.notForwardedResume?.previous?.grant.binding.grantId,grantId);assert.equal(attempt.grant?.binding.grantId,resumedGrantId);
      assert.equal(calls.filter(v=>v==="grant_issue").length,2);}
    console.log(JSON.stringify({native_budget_result:true,recovered,ready,model_boundary_requests:requests.length,real_model_requests:0,tool_executions:toolCount,
      budget_decisions:decisions.length,original_attempt_preserved:true,cleanup:attempt.cleanup?.state}));
  } catch(error){
    console.log(JSON.stringify({native_budget_failure:true,ready,calls,requests:requests.length,decisions:decisions.length,toolCount,failures}));throw error;
  } finally {TeamRoleAttemptStore.prototype.prepareBudgetResume=prepare;TeamOwnedProvider.prototype.listen=listen;registry.close();}
});

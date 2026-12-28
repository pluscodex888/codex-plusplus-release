import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync,mkdirSync,rmSync,writeFileSync } from "node:fs";
import { join,resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry,type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { TeamPublicRuntime } from "../src/team/team-public-runtime";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { TeamHandoffRecoverySaved } from "../src/team/team-handoff-ack-recovery";
import { resolvePhysicalWorkspace,teamContextPaths,type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamHandoffDigest,teamBytesDigest,validateTeamContext } from "../src/team/team-context-protocol";
import { TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL,type TeamControlTransport } from "../src/team/team-control-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamOwnerScopeSnapshot } from "../src/team/team-owner-scope";

for(const mode of ["recovered","missing_server_capability","missing_gateway_capability","canceled","revoked","original_422",
  "active_owner","wrong_original_turn","auth_changed","bad_ack_receipt","run_query_failure","capability_failure","capability_forbidden"] as const)
test("cold original ACK resumes through the product runtime without a new turn: "+mode,async t=>{
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"team-original-ack-")),project=join(root,"project");mkdirSync(project);
  const physical=resolvePhysicalWorkspace(project),accountScope="a".repeat(64),scope={accountScope,generation:7} as TeamOwnerScopeSnapshot;
  const runId="1".repeat(32),projectId="2".repeat(32),candidateId="3".repeat(32),commitId="4".repeat(32),clientTurnId="original-turn";
  let raw:string|null=null,writes=0;const proofs=new Set<string>();
  const file:InitialTeamHandoffFile={externalWriterCASVerified:true,read:()=>raw,
    createIfAbsent(id,next){if(raw!==null)return "conflict";raw=next;proofs.add(id);return "applied";},
    compareAndReplace({commitId,expectedRaw,candidateRaw}){if(raw!==expectedRaw)return "conflict";writes++;raw=candidateRaw;proofs.add(commitId);return "applied";},
    inspectCommit:id=>proofs.has(id)?"durably_applied":"not_started"};
  const openDatabase=(path:string)=>new DatabaseSync(path) as unknown as TeamSqliteDatabase;
  const options={localAppData:root,accountScope,openDatabase,createFile:()=>file,createHandoffRecoveryFile:()=>file};
  let registry=new TeamPublicWorkspaceRegistry(options);
  const workspace=registry.open(physical,clientTurnId,()=>{},false,"thread"),registration=workspace.store.registration;
  const db=new DatabaseSync(teamContextPaths(root,accountScope,registration.workspaceId).databasePath);
  const locks=new DatabaseSync(teamContextPaths(root,accountScope,registration.workspaceId).physicalIndexPath);
  t.after(()=>{registry.close();db.close();locks.close();assert.ok(resolve(root).startsWith(temp+"\\"));rmSync(root,{recursive:true,force:true});});
  const binding:PublicTeamBinding={requestId:"rpc",threadId:"thread",nativeTurnId:"native-turn",clientTurnId,model:"team:1",
    input:[{type:"text",text:"original request"}],ownerScope:scope,physical,rolloutPath:join(root,"unused-rollout")};
  writeFileSync(binding.rolloutPath,JSON.stringify({type:"session_meta",payload:{id:"thread"}})+"\n"
    +JSON.stringify({type:"event_msg",payload:{type:"task_started",turn_id:"native-turn"}})+"\n");
  const budget={maxModelSteps:12,maxCostQuota:50000,policyVersion:"b".repeat(64)};
  let revision=0,receiptId="",candidate:Record<string,unknown>,cold=false,generation="7",capabilityReads=0;
  const calls:string[]=[],ackBodies:string[]=[];
  const receipt=(body:Uint8Array,action:"project_adopt"|"project_context")=>{
    const parsed=validateTeamContext(Buffer.from(body).toString(),action==="project_adopt"?"adopt":"submit");
    receiptId=String(++revision+5).repeat(32);
    return {project_id:projectId,context_receipt_id:receiptId,snapshot_id:receiptId,context_revision:revision,
      digest:parsed.digest,workspace_epoch:registration.workspaceEpoch,history_bytes:2};
  };
  const run=()=>({id:runId,project_id:projectId,session_id:"thread",client_instance_id:workspace.clientInstanceId,
    workspace_id:registration.workspaceId,workspace_epoch:registration.workspaceEpoch,version:1,worker_epoch:1,state:"running",
    budget:{max_model_steps:12,max_cost_quota:50000,started_model_steps:1,settled_quota:10},
    tasks:[{id:"5".repeat(32),role_key:"implementer",state:"completed"}],handoffs:[candidate]});
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1",
    ...(mode==="missing_gateway_capability"?[]:[TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL])],teamControl:async request=>{
    calls.push(request.action);let data:unknown={};
    if(request.action==="run_get"){
      if(cold&&mode==="run_query_failure")throw Error("team_connection_closed");
      data=run();if(cold&&mode==="auth_changed")generation="8";
    }
    else if(request.action==="run_events")data={events:[],cursor:Number(request.afterSequence)};
    else if(request.action==="project_context"){assert.equal(cold,false);data=receipt(request.body!,"project_context");}
    else if(request.action==="handoff_ack"){
      assert.equal(cold,false);ackBodies.push(Buffer.from(request.body!).toString());
      return {status:mode==="original_422"?422:503,body:Buffer.from('{"success":false,"error":{"code":"team_design_document_invalid"}}')};
    }else if(request.action==="handoff_ack_recover"){
      assert.equal(cold,true);assert.equal(request.runId,runId);assert.equal(request.candidateId,candidateId);
      const body=Buffer.from(request.body!).toString();assert.equal(body,ackBodies[0]);ackBodies.push(body);
      data={ack_only:true,coordination_deferred:mode!=="bad_ack_receipt",semantic_accepted:false,
        run_id:runId,candidate_id:candidateId,commit_id:commitId,context_receipt_id:receiptId};
    }else assert.fail("recovery cannot start a run, grant, model, tool or upload context: "+request.action);
    return {status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
  }};
  const session=new TeamPublicRunSession({binding,workspace,transport,toolsCapabilities:{tools:[]},budget,initialHistoryRaw:"[]",
    assertScope(){},authGeneration:()=>generation,roleExecutor:{execute:async()=>{assert.fail("no original role replay");}}});
  const prepared=session.prepare(),initialReceipt=receipt(prepared.context.body!,"project_adopt");
  prepared.acceptReceipt?.(initialReceipt);const startBody=Buffer.from(prepared.startBody!(initialReceipt)).toString();
  prepared.runAccepted?.({run_id:runId});
  const before=JSON.parse(raw!),next={...before,revision:1,last_commit_id:commitId,parent_digest:before.payload_digest};delete next.payload_digest;
  const content=JSON.stringify({...next,payload_digest:teamHandoffDigest(JSON.stringify(next))});
  candidate={id:candidateId,kind:"role_result",run_version:1,base_receipt_id:receiptId,base_file_digest:teamBytesDigest(raw!),
    commit_id:commitId,content,file_digest:teamBytesDigest(content),payload_digest:teamHandoffDigest(content)};
  await assert.rejects(session.advance(runId,new AbortController().signal),TeamHandoffRecoverySaved);
  const journal=workspace.store.handoffAckRecoveryJournal(workspace.clientInstanceId,"thread"),original=journal.get(commitId)!;
  if(mode==="canceled")journal.stop(runId,"cancel");
  if(mode==="revoked")workspace.store.freezeAuth("7","explicit-test-revocation");
  const frozenFile=raw,frozenWrites=writes,originalSource=db.prepare("SELECT * FROM team_public_run_sources").all();
  if(mode!=="active_owner"){await prepared.close?.();registry.close();registry=new TeamPublicWorkspaceRegistry(options);}
  const originalLock=locks.prepare("SELECT * FROM team_physical_locks").all();
  t.mock.timers.enable({apis:["Date"],now:original.nextAttemptAt});cold=true;const recoveryStart=calls.length;
  // A fresh authenticated connection has a new in-memory owner snapshot. It
  // does not recreate the old transport session key or revive a role grant.
  const currentOwner={...scope,generation:0};
  const runtime=new TeamPublicRuntime({bindings:{} as never,localAppData:root,openDatabase,createWorkspaceRegistry:()=>registry,
    workerExecutable(){assert.fail("no native worker preparation");},ownedExecutable(){assert.fail("no role preparation");},
    nodeExecutable(){assert.fail("no new role runtime");},transport:()=>transport,assertScope:owner=>assert.equal(owner,currentOwner),authGeneration:()=>generation,
    readCapabilities:async()=>{
      capabilityReads++;
      if(mode==="capability_failure")throw Error("team_connection_closed");
      return {status:mode==="capability_forbidden"?403:200,body:JSON.stringify({success:true,data:{handoff_ack_recovery:{schema:TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL,
        enabled:mode!=="missing_server_capability"}}})};},forward:async()=>{assert.fail("no model replay");}});
  const resume=()=>runtime.resumeOriginalHandoffAck({ownerScope:currentOwner,physical,threadId:"thread",runId,
    clientTurnId:mode==="wrong_original_turn"?"different-turn":clientTurnId,signal:new AbortController().signal});
  if(["active_owner","wrong_original_turn","auth_changed","run_query_failure","capability_failure","capability_forbidden"].includes(mode))await assert.rejects(resume());
  else{
    const result=await resume();assert.equal(result.acknowledged,mode==="recovered"?1:0);
    assert.equal(result.observations[0].state,mode==="recovered"?"acked":mode==="canceled"?"suppressed":"pending");
    if(mode==="original_422")assert.equal(result.observations[0].classification,"protocol_conflict");
  }
  if(mode==="active_owner")await prepared.close?.();
  const saved=JSON.parse(String(db.prepare("SELECT state_json FROM team_handoff_ack_recovery WHERE commit_id=?").get(commitId)!.state_json));
  if(["run_query_failure","capability_failure","capability_forbidden"].includes(mode)){
    assert.equal(saved.checkCount,original.checkCount+1);assert.equal(saved.checkFailureCount,original.checkFailureCount+1);
    assert.ok(saved.nextAttemptAt>Date.now()&&saved.nextAttemptAt-Date.now()<=3600000);
    const beforeRetry=calls.length,beforeCapabilities=capabilityReads;const deferred=await resume();assert.equal(deferred.acknowledged,0);
    assert.equal(calls.length,beforeRetry,"reopening before due must not poll the run/capabilities again");
    assert.equal(capabilityReads,beforeCapabilities);
    if(mode==="capability_forbidden")assert.equal(saved.state,"suppressed");
  }
  assert.equal(saved.identity.ownerInstanceId,original.identity.ownerInstanceId);assert.equal(saved.firstUnresolvedAt,original.firstUnresolvedAt);
  assert.equal(saved.bodyRaw,original.bodyRaw);assert.equal(raw,frozenFile);assert.equal(writes,frozenWrites);
  assert.equal(db.prepare("SELECT status FROM team_outbox WHERE event_id=?").get(commitId)!.status,mode==="recovered"?"acked":"pending");
  assert.equal(db.prepare("SELECT body_raw FROM team_public_run_starts").get()!.body_raw,startBody);
  assert.deepEqual(db.prepare("SELECT * FROM team_public_run_sources").all(),originalSource);
  if(mode!=="active_owner")assert.deepEqual(locks.prepare("SELECT * FROM team_physical_locks").all(),originalLock);
  assert.ok(calls.slice(recoveryStart).every(action=>["run_get","run_events","handoff_ack_recover"].includes(action)));
  assert.equal(ackBodies.length,["recovered","bad_ack_receipt"].includes(mode)?2:1);
});

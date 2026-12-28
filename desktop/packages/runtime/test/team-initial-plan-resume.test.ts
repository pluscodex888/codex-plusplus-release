import test from "node:test";
import assert from "node:assert/strict";
import {mkdtempSync,mkdirSync} from "node:fs";
import {join} from "node:path";
import {DatabaseSync} from "node:sqlite";
import {TeamPublicWorkspaceRegistry} from "../src/team/team-public-workspace";
import {TeamPublicRunSession} from "../src/team/team-public-run-session";
import {resolvePhysicalWorkspace,teamContextPaths,type TeamSqliteDatabase} from "../src/team/team-workspace-lock";
import {preparePublicTeamContext} from "../src/team/team-public-context";
import {teamHandoffDigest,teamBytesDigest,validateTeamContext} from "../src/team/team-context-protocol";
import {initialTeamPlan} from "../src/team/team-initial-plan-resume";
import type {PublicTeamBinding} from "../src/team/team-public-binding";

for(const mode of ["first_plan","legacy_proposed_projection","accepted_plan_reopen","cancel","authorization","changed_file","wrong_workspace","missing_source","pending_operation","active_owner"]){
 test("cold first plan uses original context, not an old role ACK: "+mode,async t=>{
  const temp=process.env.TEMP!;assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"first-plan-")),project=join(root,"project");mkdirSync(project);
  const physical=resolvePhysicalWorkspace(project),account="a".repeat(64),runId="1".repeat(32),projectId="2".repeat(32),candidateId="3".repeat(32),commitId="4".repeat(32);
  let raw:string|null=null,writes=0;const proofs=new Set<string>();
  const file={externalWriterCASVerified:true,read:()=>raw,inspectCommit:(id:string)=>proofs.has(id)?"durably_applied" as const:"not_started" as const,
   createIfAbsent(id:string,next:string){if(raw!==null)return "conflict" as const;raw=next;proofs.add(id);return "applied" as const;},
   compareAndReplace(v:{commitId:string;expectedRaw:string;candidateRaw:string}){if(raw!==v.expectedRaw)return "conflict" as const;raw=v.candidateRaw;proofs.add(v.commitId);writes++;return "applied" as const;}};
  const options={localAppData:root,accountScope:account,openDatabase:(path:string)=>new DatabaseSync(path) as unknown as TeamSqliteDatabase,createFile:()=>file};
  let registry=new TeamPublicWorkspaceRegistry(options),workspace=registry.open(physical,"original-turn",()=>{},false,"thread");
  const r=workspace.store.registration,db=new DatabaseSync(teamContextPaths(root,account,r.workspaceId).databasePath);
  t.after(()=>{workspace.close(false);registry.close();db.close();});
  const binding:PublicTeamBinding={requestId:"original-request",threadId:"thread",nativeTurnId:"native-turn",clientTurnId:"original-turn",model:"team:1",input:[{type:"text",text:"deliver original"}],ownerScope:{accountScope:account,generation:7} as any,physical,rolloutPath:join(root,"unused")};
  const identity={accountScope:account,workspaceId:r.workspaceId,workspaceEpoch:r.workspaceEpoch,clientInstanceId:workspace.clientInstanceId,threadId:"thread",nativeTurnId:binding.nativeTurnId,clientTurnId:binding.clientTurnId,teamId:"1"};
  workspace.store.preparePublicRunSource(identity,()=>({nativeBaselineRaw:"[]",initialHistoryRaw:"[]",inputRaw:JSON.stringify(binding.input)}));
  const request=preparePublicTeamContext({binding,store:workspace.store,clientInstanceId:workspace.clientInstanceId,toolsCapabilities:{tools:[]},handoffRaw:raw!,historyRaw:"[]",idempotencyKey:"initial"});
  const envelope=validateTeamContext(Buffer.from(request.body!).toString(),"adopt");
  const receipt={project_id:projectId,context_receipt_id:"5".repeat(32),snapshot_id:"5".repeat(32),context_revision:1,digest:envelope.digest,workspace_epoch:r.workspaceEpoch,history_bytes:2};
  workspace.store.acceptContextReceipt("initial",receipt);
  const start=workspace.store.preparePublicRunStart(identity,"initial",()=>JSON.stringify({model:"team:1",context_receipt_id:receipt.context_receipt_id,client_turn_id:"original-turn",idempotency_key:"original-turn",input:binding.input,max_model_steps:12,max_cost_quota:50000}));
  workspace.store.bindPublicRunSource(identity,runId,"initial");workspace.store.savePublicRunHistory(runId,"thread","[]");
  const source=workspace.store.publicRunSourceSeed(identity)!;
  const base=raw!,next={...JSON.parse(base),revision:1,last_commit_id:commitId,parent_digest:JSON.parse(base).payload_digest};delete next.payload_digest;
  const content=JSON.stringify({...next,payload_digest:teamHandoffDigest(JSON.stringify(next))});
  const candidate:any={id:candidateId,kind:"plan",state:"proposed",run_version:1,base_receipt_id:receipt.context_receipt_id,base_file_digest:teamBytesDigest(base),commit_id:commitId,content,file_digest:teamBytesDigest(content),payload_digest:teamHandoffDigest(content)};
  const run:any={id:runId,project_id:projectId,session_id:"thread",client_instance_id:identity.clientInstanceId,workspace_id:r.workspaceId,workspace_epoch:r.workspaceEpoch,version:1,worker_epoch:1,state:"awaiting_client_commit",event_sequence:18,input_snapshot_id:receipt.context_receipt_id,tasks:[],handoffs:[candidate],budget:{max_model_steps:12,max_cost_quota:50000,started_model_steps:1}};
  if(mode==="legacy_proposed_projection")delete candidate.state;
  workspace.store.handoffAckRecoveryJournal(identity.clientInstanceId,"thread").stop(runId,mode==="cancel"?"cancel":mode==="authorization"?"authorization":"pause");
  if(mode==="changed_file")raw=base+" ";
  if(mode==="wrong_workspace")run.workspace_epoch="different";
  if(mode==="missing_source")run.input_snapshot_id="different";
  if(mode==="pending_operation")db.prepare("INSERT INTO team_outbox(event_id,kind,payload,status) VALUES(?,?,?,?)").run("pending","fixture","{}","pending");
  if(mode!=="active_owner"){workspace.close(false);registry.close();registry=new TeamPublicWorkspaceRegistry(options);}
  const control={run,authGeneration:"7"},target={threadId:"thread",runId,teamId:"1",initialPlanRecovery:control};
  if(!["first_plan","legacy_proposed_projection","accepted_plan_reopen"].includes(mode)){
   assert.throws(()=>registry.openForOriginalRunResume(physical,target,()=>{}));assert.equal(writes,0);return;
  }
  const opened=registry.openForOriginalRunResume(physical,target,()=>{});workspace=opened.workspace;assert.equal(opened.ackCommitId,"");
  const actions:string[]=[];
  const session=new TeamPublicRunSession({binding,workspace,initialHistoryRaw:"[]",toolsCapabilities:{tools:[]},budget:{maxModelSteps:12,maxCostQuota:50000},authGeneration:()=>"7",assertScope:()=>workspace.assertWriteOwnership(),
   acceptedRun:{source:opened.source,reconcileAfterAck:{commitId:""},consumptionClientTurnId:"resume-turn",initialPlanRecovery:control},
   roleExecutor:{execute:async()=>assert.fail("plan commit cannot execute a role")},transport:{teamContextCapabilities:async()=>["team-context/v1"],teamDispatch:async()=>assert.fail("no dispatch before plan acceptance"),teamControl:async q=>{
    actions.push(q.action);let data:unknown;
    if(q.action==="run_get")data=run;
    else if(q.action==="project_context"){
     const v=validateTeamContext(Buffer.from(q.body!).toString(),"submit");data={...receipt,context_receipt_id:"6".repeat(32),snapshot_id:"6".repeat(32),context_revision:2,digest:v.digest};
    }else if(q.action==="handoff_ack"){candidate.state="accepted";candidate.committed_receipt_id="6".repeat(32);run.input_snapshot_id=candidate.committed_receipt_id;run.state="running";run.event_sequence++;data={};}
    else assert.fail("unexpected operation "+q.action);
    return {status:200,body:Buffer.from(JSON.stringify({success:true,data}))};
   }}});
  session.prepareAcceptedRun();await session.advance(runId,new AbortController().signal);
  assert.deepEqual(actions,["run_get","project_context","handoff_ack"]);assert.equal(writes,1);assert.equal(raw,content);
  assert.equal(workspace.store.handoffAckRecoveryJournal(identity.clientInstanceId,"thread").get(commitId)!.state,"acked");
  assert.equal(db.prepare("SELECT body_raw FROM team_public_run_starts").get()!.body_raw,start);
  assert.equal(db.prepare("SELECT COUNT(*) AS n FROM team_handoff_stop_events WHERE kind='initial-plan-resumed'").get()!.n,1);
  session.close();
  if(mode==="accepted_plan_reopen"){
   run.initial_plan=candidate;run.handoffs=[];
   workspace.close(false);registry.close();registry=new TeamPublicWorkspaceRegistry(options);
   const again=registry.openForOriginalRunResume(physical,{...target,initialPlanRecovery:{run,authGeneration:"7"}},()=>{});workspace=again.workspace;
   assert.equal(again.ackCommitId,commitId);assert.equal(writes,1);assert.equal(initialTeamPlan(again.source,run).id,candidateId);
  }
 });
}

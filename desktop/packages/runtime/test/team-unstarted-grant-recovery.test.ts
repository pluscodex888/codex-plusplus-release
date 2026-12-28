import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamContextStore, type TeamPublicRunSourceIdentity } from "../src/team/team-context-store";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { preparePublicTeamContext } from "../src/team/team-public-context";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import { resolvePhysicalWorkspace, TeamWorkspaceLocks, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { TeamPhysicalControllerLease } from "../src/team/team-physical-controller-lease";
import { decodeDispatchRecord, type TeamDispatchInboxScope } from "../src/team/team-dispatch-inbox-store";
import { unstartedTeamGrantProof } from "../src/team/team-unstarted-grant-recovery";

const id = (digit: string) => digit.repeat(32);
function fixture(t: TestContext, nativeProtection = false) {
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch(?:\\|$)/i);
  const root=mkdtempSync(join(temp,"unstarted-")),project=join(root,"project");mkdirSync(project);
  const registration={accountScope:"a".repeat(64),workspaceId:"workspace",workspaceEpoch:"epoch",projectKey:"project",physical:resolvePhysicalWorkspace(project)};
  const identity:TeamPublicRunSourceIdentity={...registration,clientInstanceId:"client",threadId:"thread",nativeTurnId:"native-turn",clientTurnId:"turn",teamId:"1"};
  delete (identity as any).physical;delete (identity as any).projectKey;
  const inputRaw='[{"type":"text","text":"inspect"}]',history="[]",payload={schema_version:1,project_key:"project",state_epoch:"state",revision:0,tasks:[]};
  let handoff=JSON.stringify({...payload,payload_digest:teamHandoffDigest(JSON.stringify(payload))}),current=true;
  const databasePath=teamContextPaths(root,registration.accountScope,registration.workspaceId).databasePath;mkdirSync(dirname(databasePath),{recursive:true});
  const db=new DatabaseSync(databasePath) as unknown as TeamSqliteDatabase,key=randomBytes(32);
  const store=new TeamContextStore(db,registration,{read:()=>handoff,externalWriterCASVerified:false,compareAndReplace:()=>"unknown",inspectCommit:()=>"not_started"},nativeProtection?{}:{dpapiTransform:(mode,input)=>{
    if(mode==="protect"){const iv=randomBytes(12),cipher=createCipheriv("aes-256-gcm",key,iv);const data=Buffer.concat([cipher.update(input),cipher.final()]);return Buffer.concat([iv,cipher.getAuthTag(),data]);}
    const cipher=createDecipheriv("aes-256-gcm",key,input.subarray(0,12));cipher.setAuthTag(input.subarray(12,28));return Buffer.concat([cipher.update(input.subarray(28)),cipher.final()]);
  }});
  t.after(()=>{try{store.close();}catch{}assert.ok(resolve(root).startsWith(temp+"\\"));rmSync(root,{recursive:true,force:true});});
  const binding={...identity,model:"team:1",physical:registration.physical,ownerScope:{accountScope:registration.accountScope},input:JSON.parse(inputRaw)} as unknown as PublicTeamBinding;
  store.preparePublicRunSource(identity,()=>({inputRaw,nativeBaselineRaw:history,initialHistoryRaw:history}));
  const context=preparePublicTeamContext({binding,store,clientInstanceId:identity.clientInstanceId,toolsCapabilities:{},handoffRaw:handoff,historyRaw:history,idempotencyKey:"initial"});
  const contextRaw=Buffer.from(context.body!).toString(),parsed=validateTeamContext(contextRaw,"adopt");
  const receipt={project_id:id("1"),context_receipt_id:id("2"),snapshot_id:id("2"),context_revision:1,digest:parsed.digest,workspace_epoch:"epoch",history_bytes:2};
  store.acceptContextReceipt("initial",receipt);
  const start=JSON.stringify({model:"team:1",context_receipt_id:receipt.context_receipt_id,client_turn_id:"turn",idempotency_key:"turn",input:JSON.parse(inputRaw),max_model_steps:32,max_cost_quota:50000,budget_policy_version:"c".repeat(64)});
  assert.equal(store.preparePublicRunStart(identity,"initial",()=>start),start);store.bindPublicRunSource(identity,id("3"),"initial");
  const scope:TeamDispatchInboxScope={accountScope:registration.accountScope,authGeneration:"7",projectId:id("1"),projectKey:"project",physicalWorkspaceId:registration.physical.physicalId,
    workspaceId:"workspace",workspaceEpoch:"epoch",clientInstanceId:"client",threadId:"thread",sessionId:"thread",runId:id("3"),runVersion:"1",workerEpoch:"1"};
  const request=JSON.stringify({protocol_version:1,run_id:id("3"),task_id:id("4"),client_instance_id:"client",session_id:"thread",workspace_epoch:"epoch",run_version:1,worker_epoch:1,task_revision:1,
    role_key:"assistant",model:"physical-model",reasoning_effort:"high",bundle_id:id("5"),bundle_digest:"d".repeat(64),input_snapshot_id:id("2"),config_snapshot_digest:"e".repeat(64),goal_anchor_digest:"f".repeat(64)});
  const raw=JSON.stringify({ID:id("6"),TeamID:1,RunID:id("3"),TaskID:id("4"),SessionID:"thread",WorkspaceEpoch:"epoch",RunVersion:1,WorkerEpoch:1,TaskRevision:1,Revision:1,State:"pending",RequestJSON:request,RequestDigest:teamBytesDigest(request),ResultJSON:"",CreatedAt:1,UpdatedAt:1,EventSequence:1});
  const inbox=store.dispatchInbox(scope,()=>{if(!current)throw Error("owner_changed");});
  inbox.acceptPage("0",JSON.stringify({success:true,data:{Items:[{Record:JSON.parse(raw),Events:[{ID:1,DispatchID:id("6"),Sequence:1,State:"pending",Digest:"a".repeat(64),CreatedAt:1,Payload:JSON.stringify({dispatch_id:id("6"),state:"pending"})}]}],Cursor:1}}));
  const journal=store.grantRequestJournal(scope,()=>{if(!current)throw Error("owner_changed");});
  const fact=journal.prepare(decodeDispatchRecord(raw,scope),teamBytesDigest(canonicalJSON({})));
  const input={db,store,identity,inputRaw,authGeneration:"7",readHandoff:()=>handoff,assertCurrent(){if(!current)throw Error("owner_changed");}};
  return{db,store,journal,fact,input,start,root,registration,binding,databasePath,setOwnerChanged(){current=false;},setHandoff(value:string){handoff=value;}};
}

test("unclaimed sealed request proves reopening; original Start bytes outlive budget defaults",t=>{
  const f=fixture(t);assert.equal(unstartedTeamGrantProof(f.input).verify(),true);
  assert.equal(f.store.preparePublicRunStart(f.input.identity,"initial",()=>{throw Error("never read new defaults");}),f.start);
  assert.equal(f.store.publicRunSourceSeed(f.input.identity)!.startBodyRaw,f.start);
});
for(const state of ["leased","observed"] as const)test(`unclaimed ${state} keeps the same sealed identity eligible for reconciliation`,t=>{
  const f=fixture(t),scope=f.fact.binding.scope,request=JSON.parse(f.fact.binding.requestRaw);
  const common={grant_id:id("7"),dispatch_id:f.fact.binding.dispatchId,run_id:scope.runId,task_id:f.fact.binding.taskId,client_instance_id:scope.clientInstanceId,
    workspace_epoch:scope.workspaceEpoch,run_version:scope.runVersion,worker_epoch:scope.workerEpoch,bundle_digest:request.bundle_digest,expires_at:"9999999999"};
  if(state==="observed")f.journal.observe(f.fact.ref,{...common,schema:"team-grant-recovery/v1",session_id:scope.sessionId,task_revision:f.fact.binding.taskRevision,execution_authorized:false,renewal_required:true});
  else f.journal.recordGrant(f.fact.ref,{...common,token:f.journal.token(f.fact.ref),workspace_id:scope.workspaceId,capabilities_digest:f.fact.binding.capabilitiesDigest,role_key:request.role_key,model:request.model,reasoning_effort:request.reasoning_effort,allowed_tools:[],write_paths:[]});
  assert.equal(unstartedTeamGrantProof(f.input).verify(),true);
});

for(const change of ["late-auth", "remote-epoch", "live-controller"] as const){
  test(`actual registry keeps its logical lock when ${change} prevents unstarted recovery`,async t=>{
    const f=fixture(t,true),r=f.registration,openDatabase=(path:string)=>new DatabaseSync(path) as unknown as TeamSqliteDatabase;
    mkdirSync(join(r.physical.canonicalRoot,".aiopentool"),{recursive:true});
    writeFileSync(join(r.physical.canonicalRoot,".aiopentool","HANDOFF.json"),f.input.readHandoff()!);
    const paths=teamContextPaths(f.root,r.accountScope,"registry"),accountRoot=dirname(dirname(paths.workspaceRoot));mkdirSync(accountRoot,{recursive:true});
    const identityDB=openDatabase(join(accountRoot,"registry.sqlite"));
    identityDB.exec("CREATE TABLE team_account_identity(singleton INTEGER PRIMARY KEY,client_instance_id TEXT NOT NULL); INSERT INTO team_account_identity VALUES(1,'client')");identityDB.close();
    const registry=new TeamPublicWorkspaceRegistry({localAppData:f.root,accountScope:r.accountScope,openDatabase,createFile(){throw Error("recovery must not initialize files");}});
    const registrationDB=openDatabase(join(accountRoot,"registry.sqlite"));registrationDB.prepare("INSERT INTO team_workspace_registry VALUES(?,?,?,?)").run(r.physical.physicalId,r.workspaceId,r.workspaceEpoch,r.projectKey);registrationDB.close();
    const lockDB=openDatabase(paths.physicalIndexPath),locks=new TeamWorkspaceLocks(lockDB),oldLease=TeamPhysicalControllerLease.acquire({localAppData:f.root,accountScope:r.accountScope,physicalId:r.physical.physicalId,openDatabase});
    const token=locks.acquire(r.physical,r.accountScope,f.input.identity.clientTurnId,oldLease);locks.freeze(r.physical,token);f.store.close();
    if(change!=="live-controller")oldLease.release();
    let current=true,calls=0;
    try{
      await assert.rejects(registry.recoverUnstartedGrant(f.binding,"7",{teamContextCapabilities:async()=>["team-context/v1"],teamControl:async()=>{
        calls++;await Promise.resolve();if(change==="late-auth")current=false;
        return{status:200,body:Buffer.from(JSON.stringify({success:true,data:{id:id("3"),state:"running",project_id:id("1"),client_instance_id:"client",session_id:"thread",workspace_id:"workspace",workspace_epoch:"epoch",version:1,worker_epoch:change==="remote-epoch"?2:1,tasks:[{id:id("4"),state:"running",version:2}]}}))};
      }},()=>{if(!current)throw Error("auth_changed");},new AbortController().signal),change==="late-auth"?/auth_changed/:change==="remote-epoch"?/remote_changed/:/workspace requires/);
      assert.equal(calls,change==="live-controller"?0:1);assert.equal(locks.occupied(r.physical),true);
      const after=openDatabase(f.databasePath);try{assert.equal(after.prepare("SELECT COUNT(*) AS n FROM team_grant_requests").get()!.n,1);assert.equal(after.prepare("SELECT state FROM team_grant_requests").get()!.state,"prepared");}finally{after.close();}
    }finally{oldLease.release();lockDB.close();registry.close();}
  });
}
for(const state of ["claimed","finished","revoked","unknown"]){test(`never release a ${state} grant even without a role row`,t=>{
  const f=fixture(t),proof=unstartedTeamGrantProof(f.input);
  f.db.prepare("UPDATE team_grant_requests SET state=?,ciphertext=CASE WHEN ?='revoked' THEN NULL ELSE ciphertext END").run(state,state);
  assert.equal(proof.verify(),false);
});}
for(const table of ["team_model_transport","team_model_responses","team_role_threads","team_operations","team_operation_admissions"]){test(`execution fact in ${table} blocks release`,t=>{
  const f=fixture(t),proof=unstartedTeamGrantProof(f.input);
  const inserts:Record<string,string>={team_model_transport:"INSERT INTO team_model_transport VALUES('binding','step','{}')",team_model_responses:"INSERT INTO team_model_responses VALUES('step','run','task','{}')",team_role_threads:"INSERT INTO team_role_threads VALUES('role','path','[]')",team_operations:"INSERT INTO team_operations(operation_id,input_digest,execution_id,input_json,state) VALUES('op','digest','run','{}','prepared')",team_operation_admissions:"INSERT INTO team_operation_admissions(operation_key,remote_id) VALUES('key','op')"};
  f.db.exec(inserts[table]);assert.equal(proof.verify(),false);
});}
test("pending HANDOFF/outbox and changed current file block release",t=>{
  const f=fixture(t),proof=unstartedTeamGrantProof(f.input);
  f.db.exec("INSERT INTO team_outbox VALUES('event','handoff_committed','{}','pending')");assert.equal(proof.verify(),false);
  f.db.exec("DELETE FROM team_outbox");f.setHandoff("changed");assert.equal(proof.verify(),false);
});
test("scope, original input, owner/generation, corrupted secret and missing historical Start fail closed",t=>{
  const f=fixture(t);
  assert.throws(()=>unstartedTeamGrantProof({...f.input,authGeneration:"8"}),/recovery_required/);
  for(const key of ["nativeTurnId","clientTurnId","teamId","clientInstanceId","workspaceEpoch","threadId"]){
    let denied=false;try{denied=!unstartedTeamGrantProof({...f.input,identity:{...f.input.identity,[key]:"different"}}).verify();}catch{denied=true;}assert.equal(denied,true,key);
  }
  assert.equal(unstartedTeamGrantProof({...f.input,inputRaw:"[]"}).verify(),false);
  const proof=unstartedTeamGrantProof(f.input);f.db.exec("UPDATE team_grant_requests SET ciphertext=x'00'");assert.throws(()=>proof.verify(),/corrupt/);
  f.db.exec("DELETE FROM team_public_run_starts");assert.equal(proof.verify(),false);
  assert.throws(()=>f.store.preparePublicRunStart(f.input.identity,"initial",()=>f.start),/start_recovery_required/);
  f.setOwnerChanged();assert.throws(()=>proof.verify(),/owner_changed/);
});

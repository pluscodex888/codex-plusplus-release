import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { TeamPublicWorkspaceRegistry, type InitialTeamHandoffFile } from "../src/team/team-public-workspace";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { TeamOwnerScopeSession } from "../src/team/team-owner-scope";
import { WindowsNativeTeamHandoffFile } from "../src/team/team-native-handoff-file";
import { TeamContextStore } from "../src/team/team-context-store";
import { TeamProtectedGrantStore } from "../src/team/team-protected-grant";
import { canonicalJSON, teamBytesDigest, teamHandoffDigest, validateTeamContext } from "../src/team/team-context-protocol";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { recoverTeamVisualHandoff, readTeamVisualHandoffRecovery, type TeamVisualHandoffRecovery } from "../src/team/team-visual-handoff-recovery";
import type { TeamControlRequest, TeamControlTransport } from "../src/team/team-control-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";

const runId="1".repeat(32), projectId="2".repeat(32), candidateId="3".repeat(32), commitId="4".repeat(32), threadId="original-thread";
const worker="D:/team-scratch/team-windows-operation-begin-control-20261002/operation-begin-worker.exe";
const reply=(data:unknown={})=>({status:200,body:Buffer.from(JSON.stringify({success:true,data}))});
const capability=(account="original")=>({status:200,body:JSON.stringify({success:true,data:{protocol:"team-read/v1",read_enabled:true,execution_enabled:false,
  owner_scope:{authority:"https://synthetic.example/v1",answer_user_id:account,relay_user_id:"1"}}})});

async function fixture(t:TestContext,native=false){
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"withdrawn-handoff-")),project=join(root,"project");mkdirSync(project);
  const physical=resolvePhysicalWorkspace(project);let ownerSession=new TeamOwnerScopeSession();ownerSession.invalidate();ownerSession.invalidate();
  let owner=await ownerSession.refresh({teamRead:async()=>capability()});const originalOwner=owner;
  let writes=0,preparing=true,proofAvailable=true,actual:WindowsNativeTeamHandoffFile|undefined;
  const path=join(project,".aiopentool","HANDOFF.json"),proofs=new Set<string>();
  const file:InitialTeamHandoffFile={externalWriterCASVerified:true,read:()=>{try{return readFileSync(path,"utf8");}catch(e){if((e as NodeJS.ErrnoException).code==="ENOENT")return null;throw e;}},
    createIfAbsent:(id,raw)=>{assert.ok(preparing);writes++;if(file.read()!==null)return"conflict";mkdirSync(join(project,".aiopentool"),{recursive:true});writeFileSync(path,raw);proofs.add(id);return"applied";},
    compareAndReplace:({commitId,expectedRaw,candidateRaw})=>{assert.ok(preparing,"recovery never writes");writes++;if(file.read()!==expectedRaw)return"conflict";writeFileSync(path,candidateRaw);proofs.add(commitId);return"applied";},
    inspectCommit:id=>proofAvailable&&proofs.has(id)?"durably_applied":"unknown"};
  const check=()=>{assert.ok(ownerSession.isCurrent(owner)&&owner.accountScope===originalOwner.accountScope,"current account changed");};
  const options={localAppData:root,accountScope:originalOwner.accountScope,openDatabase:(p:string)=>new DatabaseSync(p) as unknown as TeamSqliteDatabase,
    createFile:(r:Parameters<ConstructorParameters<typeof TeamPublicWorkspaceRegistry>[0]["createFile"]>[0],assertOwnership:()=>void)=>{
      if(!native)return file;
      actual=new WindowsNativeTeamHandoffFile(worker,root,r.accountScope,r.workspaceId,physical,()=>{assert.ok(preparing,"recovery cannot write native file");writes++;assertOwnership();});return actual;
    },createHandoffRecoveryFile:()=>({read:()=>actual?actual.read():file.read(),inspectCommit:(id:string)=>actual?actual.inspectCommit(id):file.inspectCommit(id)})};
  let registry=new TeamPublicWorkspaceRegistry(options);const workspace=registry.open(physical,"original-turn",check),r=workspace.store.registration;
  t.after(()=>{registry.close();assert.ok(root.startsWith(temp+"\\"));rmSync(root,{recursive:true,force:true});});
  const dbPath=teamContextPaths(root,originalOwner.accountScope,r.workspaceId).databasePath;
  const rollout=join(root,"rollout.jsonl");writeFileSync(rollout,JSON.stringify({type:"session_meta",payload:{id:threadId}})+"\n"+JSON.stringify({type:"event_msg",payload:{type:"task_started",turn_id:"native-turn"}})+"\n");
  const binding:PublicTeamBinding={requestId:"rpc",threadId,nativeTurnId:"native-turn",clientTurnId:"original-turn",model:"team:1",input:[{type:"text",text:"original goal"}],ownerScope:owner,physical,rolloutPath:rollout};
  const calls:TeamControlRequest[]=[];let candidate:Record<string,unknown>,fact:TeamVisualHandoffRecovery,revision=0,receiptId="",withdrawn=false;
  let serverRecorded=false,hideHint=false,postLost=false,quiescent=true,reconcileLost=false,postReject=false;
  let onCall:((request:TeamControlRequest)=>void|Promise<void>)|undefined;
  const run:Record<string,unknown>={id:runId,project_id:projectId,session_id:threadId,client_instance_id:workspace.clientInstanceId,workspace_id:r.workspaceId,workspace_epoch:r.workspaceEpoch,version:1,state:"running",tasks:[]};
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
    calls.push(structuredClone(request));await onCall?.(request);
    if(request.action==="project_adopt"||request.action==="project_context"){
      assert.ok(preparing,"recovery cannot submit context");const parsed=validateTeamContext(Buffer.from(request.body!).toString(),request.action==="project_adopt"?"adopt":"submit");revision++;receiptId=String(revision+5).repeat(32);
      if(revision===1){const before=JSON.parse(workspace.file.read()!),next={...before,revision:before.revision+1,last_commit_id:commitId,parent_digest:before.payload_digest};delete next.payload_digest;
        const content=JSON.stringify({...next,payload_digest:teamHandoffDigest(JSON.stringify(next))});candidate={id:candidateId,kind:"role_result",run_version:1,base_receipt_id:receiptId,base_file_digest:teamBytesDigest(workspace.file.read()!),commit_id:commitId,content,file_digest:teamBytesDigest(content),payload_digest:teamHandoffDigest(content)};
        fact={schema:"team-visual-handoff-recovery/v1",run_id:runId,candidate_id:candidateId,commit_id:commitId,base_receipt_id:receiptId,file_digest:String(candidate.file_digest),payload_digest:String(candidate.payload_digest),grant_id:"8".repeat(32),revoke_decision_id:"9".repeat(32),disposition:"recovery_required",context_receipt_id:"",semantic_accepted:false,may_execute:false,quiescence_pending:false,reconciliation_deferred:false,replayed:false};}
      return reply({project_id:projectId,context_receipt_id:receiptId,snapshot_id:receiptId,context_revision:revision,digest:parsed.digest,workspace_epoch:r.workspaceEpoch,history_bytes:2});
    }
    if(request.action==="run_get")return reply({...run,handoffs:withdrawn?[]:[candidate!],...(withdrawn?{handoff_recoveries:hideHint?[]:[fact!]}:{})});
    if(request.action==="handoff_ack"){assert.ok(preparing);withdrawn=true;return{status:409,body:Buffer.from('{"success":false,"error":{"code":"team_handoff_recovery_required"}}')};}
    if(request.action==="handoff_visual_recovery_get")return reply({...fact!,...(serverRecorded?{disposition:"withdrawn_local_committed",context_receipt_id:receiptId}:{}),quiescence_pending:!quiescent});
    if(request.action==="handoff_visual_recovery_record"){
      assert.deepEqual(JSON.parse(Buffer.from(request.body!).toString()),{schema:fact!.schema,commit_id:commitId,context_receipt_id:receiptId,file_digest:fact!.file_digest});
      if(postReject)throw Error("unknown whether POST left transport");serverRecorded=true;hideHint=true;if(postLost)throw Error("saved fact ACK lost");
      return reply({...fact!,disposition:"withdrawn_local_committed",context_receipt_id:receiptId,quiescence_pending:!quiescent});
    }
    if(request.action==="run_reconcile"){if(reconcileLost)throw Error("reconcile ACK lost");return reply(run);}
    return assert.fail("unexpected action "+request.action);
  }};
  const session=new TeamPublicRunSession({binding,workspace,transport,toolsCapabilities:{tools:[]},budget:{maxModelSteps:1,maxCostQuota:1},assertScope:check,initialHistoryRaw:"[]",roleExecutor:{execute:async()=>assert.fail("must not execute role")}});
  const prepared=session.prepare(),accepted=await transport.teamControl(prepared.context);prepared.acceptReceipt!(JSON.parse(Buffer.from(accepted.body).toString()).data);prepared.runAccepted!({run_id:runId});
  await assert.rejects(session.advance(runId,new AbortController().signal),{message:"team_control_handoff_ack_failed",code:"team_handoff_recovery_required",status:409});assert.equal(revision,2);preparing=false;
  const frozenWrites=writes,frozenFile=workspace.file.read(),withDB=<T>(fn:(db:DatabaseSync)=>T)=>{const db=new DatabaseSync(dbPath);try{return fn(db);}finally{db.close();}};
  const saved=withDB(db=>db.prepare("SELECT * FROM team_context_submissions WHERE idempotency_key=?").get("handoff:"+commitId));calls.length=0;
  t.mock.method(TeamProtectedGrantStore.prototype,"restore",()=>assert.fail("no grant restore"));
  return{root,project,physical,r,workspace,dbPath,run,session,transport,calls,withDB,get fact(){return fact!;},
    set onCall(fn:typeof onCall){onCall=fn;},set postLost(v:boolean){postLost=v;},set postReject(v:boolean){postReject=v;},set quiescent(v:boolean){quiescent=v;},set reconcileLost(v:boolean){reconcileLost=v;},set proofAvailable(v:boolean){proofAvailable=v;},
    async restart(){registry.close();ownerSession=new TeamOwnerScopeSession();owner=await ownerSession.refresh({teamRead:async()=>capability()});assert.equal(owner.generation,0);assert.equal(originalOwner.generation,2);registry=new TeamPublicWorkspaceRegistry(options);assert.equal(registry.clientInstanceId,workspace.clientInstanceId);},
    async switchAccount(){ownerSession.invalidate();owner=await ownerSession.refresh({teamRead:async()=>capability("changed")});},
    cold(p=physical){return registry.recoverCompletedReports(p,threadId,transport,check,new AbortController().signal,"original-turn",owner.generation);},
    advance(){return session.advance(runId,new AbortController().signal);},
    input(){return{store:workspace.store,file:workspace.file,run:{...run,handoff_recoveries:[fact!]},clientInstanceId:workspace.clientInstanceId,threadId,transport,signal:new AbortController().signal,assertCurrent:check};},
    status(){return withDB(db=>({outbox:db.prepare("SELECT status FROM team_outbox WHERE event_id=?").get(commitId)!.status,
      recovery:db.prepare("SELECT 1 FROM sqlite_master WHERE name='team_visual_handoff_recoveries'").get()?db.prepare("SELECT * FROM team_visual_handoff_recoveries").get():undefined}));},
    assertFacts(){assert.equal(writes,frozenWrites);assert.equal(readFileSync(path,"utf8"),frozenFile);assert.deepEqual(withDB(db=>db.prepare("SELECT * FROM team_context_submissions WHERE idempotency_key=?").get("handoff:"+commitId)),saved);
      assert.ok(calls.every(c=>["run_get","handoff_visual_recovery_get","handoff_visual_recovery_record","run_reconcile"].includes(c.action)));},
  };
}

for(const native of [false,true])test("production saved handoff recovers withdrawal without reapplying "+(native?"actual Worker proof":"SQLite proof fixture"),async t=>{
  const f=await fixture(t,native);await f.advance();f.assertFacts();assert.equal(f.status().outbox,"acked");assert.equal(f.status().recovery!.stage,"resolved");
  assert.deepEqual(f.calls.map(c=>c.action),["run_get","handoff_visual_recovery_get","handoff_visual_recovery_record","run_reconcile"]);assert.equal(f.run.state,"running");
});
test("POST lost ACK survives registry restart and absent candidate with only original GET then reconcile",async t=>{
  const f=await fixture(t);f.postLost=true;await assert.rejects(f.advance(),/ACK lost/);const sent=f.status().recovery!;assert.equal(sent.stage,"sent");
  await f.restart();f.calls.length=0;await f.cold();f.assertFacts();assert.deepEqual(f.calls.map(c=>c.action),["run_get","handoff_visual_recovery_get","run_reconcile"]);
  assert.equal(f.calls[1].candidateId,candidateId);assert.equal(f.status().recovery!.intent_raw,sent.intent_raw);assert.equal(f.status().outbox,"acked");
  await f.restart();f.calls.length=0;await f.cold();assert.equal(f.calls.length,0);
});
test("cold pre-journal discovery follows original context turn instead of unrelated thread history",async t=>{
  const f=await fixture(t);f.withDB(db=>db.prepare("INSERT INTO team_public_run_history VALUES(?,?,?)").run("f".repeat(32),threadId,"[]"));
  await f.restart();await f.cold();f.assertFacts();assert.equal(f.status().outbox,"acked");assert.deepEqual(f.calls.map(c=>c.action),["run_get","handoff_visual_recovery_get","handoff_visual_recovery_record","run_reconcile"]);
  assert.ok(f.calls.every(c=>c.runId===runId));
});
test("sent unknown never retries POST even when GET remains recovery_required",async t=>{
  const f=await fixture(t);f.postReject=true;await assert.rejects(f.advance(),/unknown whether/);await f.restart();f.calls.length=0;
  await assert.rejects(f.cold(),/recovery_incomplete/);f.assertFacts();assert.equal(f.status().outbox,"pending");assert.equal(f.status().recovery!.stage,"sent");assert.deepEqual(f.calls.map(c=>c.action),["run_get","handoff_visual_recovery_get"]);
});
test("recorded pending quiescence and lost reconcile ACK use GET without another record",async t=>{
  const f=await fixture(t);f.quiescent=false;await assert.rejects(f.advance(),/recovery_required/);assert.equal(f.status().recovery!.stage,"recorded");
  f.quiescent=true;f.reconcileLost=true;await assert.rejects(f.advance(),/reconcile ACK lost/);f.reconcileLost=false;await f.advance();f.assertFacts();
  assert.equal(f.calls.filter(c=>c.action==="handoff_visual_recovery_record").length,1);assert.equal(f.status().outbox,"acked");
});
test("two real SQLite connections cannot claim a second record",async t=>{
  const f=await fixture(t),db=new DatabaseSync(f.dbPath),store=new TeamContextStore(db as unknown as TeamSqliteDatabase,f.r,f.workspace.file);
  try{const results=await Promise.allSettled([recoverTeamVisualHandoff(f.input()),recoverTeamVisualHandoff({...f.input(),store})]);assert.ok(results.some(r=>r.status==="fulfilled"));
    assert.equal(f.calls.filter(c=>c.action==="handoff_visual_recovery_record").length,1);f.assertFacts();}finally{db.close();}
});
for(const mode of ["missing_receipt","changed_bytes","unknown_native","changed_project","changed_epoch","changed_head"] as const)test("saved proof rejects "+mode+" without new writes or POST",async t=>{
  const f=await fixture(t);
  if(mode==="missing_receipt")f.withDB(db=>db.prepare("UPDATE team_context_submissions SET state='pending',receipt_json=NULL WHERE idempotency_key=?").run("handoff:"+commitId));
  if(mode==="changed_bytes")writeFileSync(join(f.project,".aiopentool/HANDOFF.json"),"{}");
  if(mode==="unknown_native")f.proofAvailable=false;
  if(mode==="changed_project")f.run.project_id="a".repeat(32);
  if(mode==="changed_epoch")f.run.workspace_epoch="changed-epoch";
  if(mode==="changed_head")f.withDB(db=>db.prepare("UPDATE team_context_receipts SET receipt_id=?").run("b".repeat(32)));
  await assert.rejects(f.advance());assert.equal(f.calls.filter(c=>c.action!=="run_get").length,0);assert.equal(f.status().outbox,"pending");
});
for(const phase of ["before","get","record"] as const)test("current owner change fences saved fact at "+phase,async t=>{
  const f=await fixture(t);await f.restart();if(phase==="before")await f.switchAccount();else f.onCall=async r=>{if(r.action===(phase==="get"?"handoff_visual_recovery_get":"handoff_visual_recovery_record"))await f.switchAccount();};
  await assert.rejects(f.cold());f.assertFacts();assert.equal(f.status().outbox,"pending");assert.equal(f.calls.some(c=>c.action==="run_reconcile"),false);
});
test("registry does not migrate saved facts to another root or epoch",async t=>{
  const f=await fixture(t);await f.restart();const other=join(f.root,"other");mkdirSync(other);assert.equal(await f.cold(resolvePhysicalWorkspace(other)),0);assert.equal(f.calls.length,0);
  f.withDB(db=>db.prepare("UPDATE team_workspace SET workspace_epoch='other-epoch'").run());await assert.rejects(f.cold(),/scope_mismatch/);assert.equal(f.calls.length,0);
});
test("terminal run still reads saved facts without another record",async t=>{
  const f=await fixture(t);f.postLost=true;await assert.rejects(f.advance());f.run.state="canceled";f.calls.length=0;await f.advance();f.assertFacts();assert.equal(f.calls.some(c=>c.action==="handoff_visual_recovery_record"),false);
});
test("saved-fact error does not suppress the existing stop coordinator",async t=>{
  const f=await fixture(t);f.proofAvailable=false;f.run.state="cancel_requested";await assert.rejects(f.advance());
  assert.deepEqual(f.calls.map(c=>c.action),["run_get","run_reconcile"]);assert.equal(f.status().outbox,"pending");
});
test("registered original project document change keeps native saved handoff pending",async t=>{
  const f=await fixture(t,true);writeFileSync(join(f.project,".aiopentool/CONSTRAINTS.md"),"changed since accepted context");
  await assert.rejects(f.advance());assert.deepEqual(f.calls.map(c=>c.action),["run_get"]);assert.equal(f.status().outbox,"pending");
});
test("ordinary run without hint or journal performs no recovery I/O",async t=>{
  const f=await fixture(t),input=f.input(),{handoff_recoveries,...run}=input.run;assert.equal(await recoverTeamVisualHandoff({...input,run}),false);assert.equal(f.calls.length,0);assert.equal(f.status().recovery,undefined);
});
test("recovery response rejects permissions, unknown fields, missing/null IDs and wrong dispositions",async t=>{
  const f=await fixture(t);assert.deepEqual(readTeamVisualHandoffRecovery(f.fact),f.fact);
  for(const patch of [{may_execute:true},{semantic_accepted:true},{extra:0},{candidate_id:null},{run_id:runId+"\n"},{file_digest:"a".repeat(63)},{disposition:"accepted"},{context_receipt_id:"a".repeat(32)},{quiescence_pending:0}])assert.throws(()=>readTeamVisualHandoffRecovery({...f.fact,...patch}));
  f.onCall=r=>{if(r.action==="handoff_visual_recovery_get")f.fact.file_digest="a".repeat(64);};await assert.rejects(f.advance());assert.equal(f.calls.some(c=>c.action==="handoff_visual_recovery_record"),false);
});

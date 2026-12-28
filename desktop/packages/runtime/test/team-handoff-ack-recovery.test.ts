import test,{type TestContext} from "node:test";
import assert from "node:assert/strict";
import {DatabaseSync} from "node:sqlite";
import {mkdtempSync} from "node:fs";
import {join,resolve} from "node:path";
import {TeamHandoffAckRecoveryJournal,recoverTeamHandoffAck,TeamHandoffAckResponseError,handoffRecoveryDelay,untilStopped,type TeamHandoffAckIdentity} from "../src/team/team-handoff-ack-recovery";
import type {TeamContextStore} from "../src/team/team-context-store";
import type {TeamSqliteDatabase} from "../src/team/team-workspace-lock";
import type {TeamControlTransport} from "../src/team/team-control-protocol";
import {teamBytesDigest} from "../src/team/team-context-protocol";

function fixture(t:TestContext,candidateKind="role_result"){
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"handoff-recovery-")),filePath=join(root,"context.sqlite");
  let db=new DatabaseSync(filePath),acked=0,current="original-candidate";
  const identity:TeamHandoffAckIdentity={runId:"1".repeat(32),candidateId:"2".repeat(32),commitId:"3".repeat(32),contextReceiptId:"4".repeat(32),baseReceiptId:"5".repeat(32),
    runVersion:3,workerEpoch:1,candidateRaw:current,fileDigest:"a".repeat(64),payloadDigest:"b".repeat(64),ownerInstanceId:"original-owner",candidateKind:candidateKind as TeamHandoffAckIdentity["candidateKind"]};
  const registration={accountScope:"c".repeat(64),physical:{physicalId:"physical",canonicalRoot:root},workspaceId:"workspace",workspaceEpoch:"epoch",projectKey:"project"};
  const store={registration,acknowledgeOutbox(){acked++;},handoffIntent(){return {state:"committed",candidateRaw:identity.candidateRaw};},acceptedContext(){return {
    receipt:{context_receipt_id:identity.contextReceiptId},rawBody:JSON.stringify({base_context_receipt_id:identity.baseReceiptId,client_instance_id:"client",session_id:"thread",workspace_id:"workspace",workspace_epoch:"epoch",
      handoff:{file_digest:identity.fileDigest,payload_digest:identity.payloadDigest}})};}} as unknown as TeamContextStore;
  const file={read:()=>current,inspectCommit:()=>"durably_applied" as const};
  let journal=new TeamHandoffAckRecoveryJournal(db as unknown as TeamSqliteDatabase,store,"client","thread");
  journal.stage(identity,0);
  const run:Record<string,unknown>={id:identity.runId,session_id:"thread",client_instance_id:"client",workspace_id:"workspace",workspace_epoch:"epoch",version:3,worker_epoch:1,state:"running"};
  const calls:string[]=[];let events:unknown[]=[],status=200,code="",throwPost=false,responseRaw:string|undefined;
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
    calls.push(request.action);
    if(request.action==="run_events")return {status:200,body:Buffer.from(JSON.stringify({success:true,data:{events,cursor:events.length?(events.at(-1) as any).sequence:Number(request.afterSequence)}}))};
    assert.equal(request.action,"handoff_ack");assert.deepEqual(JSON.parse(Buffer.from(request.body!).toString()),{commit_id:identity.commitId,context_receipt_id:identity.contextReceiptId});
    if(throwPost)throw Error("lost-response");return {status,body:Buffer.from(responseRaw??JSON.stringify(status===200?{success:true,data:{}}:{success:false,error:{code}}))};
  }};
  t.after(()=>db.close());
  return {identity,run,file,transport,calls,root,get journal(){return journal;},get acked(){return acked;},
    events:()=>db.prepare("SELECT * FROM team_handoff_ack_recovery_events ORDER BY sequence").all(),
    setCurrent(v:string){current=v;},reject(s:number,c:string,raw?:string){status=s;code=c;responseRaw=raw;},lose(){throwPost=true;},restore(){throwPost=false;},
    confirm(){events=[{sequence:1,kind:"handoff.locally_committed",payload:{candidate_id:identity.candidateId,context_receipt_id:identity.contextReceiptId,semantic_accepted:false}}];},
    projectCompleted(patch:Record<string,unknown>={}){events=[{sequence:1,kind:"project.completed",payload:{candidate_id:identity.candidateId,context_receipt_id:identity.contextReceiptId,...patch}}];run.state="completed";},
    badEvent(){events=[{sequence:1,kind:"handoff.locally_committed",payload:{candidate_id:"9".repeat(32),context_receipt_id:identity.contextReceiptId,semantic_accepted:false}}];},
    reopen(){db.close();db=new DatabaseSync(filePath);journal=new TeamHandoffAckRecoveryJournal(db as unknown as TeamSqliteDatabase,store,"client","thread");},
    async recover(now:number,maySend=true,signal=new AbortController().signal){return recoverTeamHandoffAck({journal,checkpoint:journal.get(identity.commitId)!,run,file,transport,signal,assertCurrent(){},maySend:()=>maySend,now});}};
}

test("coordinator wait does not send old ACK or poison replacement, and cannot clear cancellation",async t=>{
  const f=fixture(t);
  Object.assign(f.run,{state:"awaiting_quiescence",next_action:"reconcile_context_continuation",context_continuation_id:"a".repeat(32)});
  assert.equal(await f.recover(0),false);assert.deepEqual(f.calls,[]);
  assert.equal(f.journal.stopped(f.identity.runId),false);
  assert.equal(f.journal.get(f.identity.commitId)!.state,"pending");
  f.journal.stop(f.identity.runId,"cancel",1);f.reopen();
  assert.equal(await f.recover(2),false);assert.equal(f.journal.stopped(f.identity.runId),true);
  f.run.state="running";
  assert.equal(await f.recover(3),false);assert.ok(!f.calls.includes("handoff_ack"));
  assert.equal(f.journal.stopped(f.identity.runId),true);
});

test("lost committed ACK survives SQLite restart and confirms exact original event without another POST",async t=>{
  const f=fixture(t);f.lose();assert.equal(await f.recover(0),false);const first=f.journal.get(f.identity.commitId)!;
  assert.equal(first.sendCount,1);assert.equal(first.failureCount,1);f.confirm();f.reopen();
  assert.equal(await f.recover(first.nextAttemptAt,false),true);assert.equal(f.calls.filter(x=>x==="handoff_ack").length,1);assert.equal(f.acked,1);
  assert.equal(f.journal.get(f.identity.commitId)!.state,"acked");
});

test("lost project completion ACK reopens and consumes exact completion without another POST or file write",async t=>{
 const f=fixture(t,"project_result");f.lose();assert.equal(await f.recover(0),false);
 const before=f.journal.get(f.identity.commitId)!;assert.equal(before.sendCount,1);
 f.projectCompleted();f.setCurrent("later user edit");f.reopen();
 assert.equal(await f.recover(before.nextAttemptAt,false),true);
 assert.equal(f.calls.filter(x=>x==="handoff_ack").length,1);assert.equal(f.acked,1);
 f.reopen();const after=f.journal.get(f.identity.commitId)!;
 assert.equal(after.state,"acked");assert.equal(after.failureCount,1);assert.equal(after.sendCount,1);
 assert.equal(f.file.read(),"later user edit");assert.match(after.ackEventRaw!,/project.completed/);
});

for(const patch of [{candidate_id:"9".repeat(32)},{context_receipt_id:"9".repeat(32)}])
test("project completion recovery refuses mismatched "+Object.keys(patch)[0],async t=>{
 const f=fixture(t,"project_result");f.lose();await f.recover(0);const before=f.journal.get(f.identity.commitId)!;
 f.projectCompleted(patch);f.reopen();assert.equal(await f.recover(before.nextAttemptAt,false),false);
 assert.equal(f.acked,0);assert.equal(f.journal.get(f.identity.commitId)!.state,"pending");
 assert.equal(f.calls.filter(x=>x==="handoff_ack").length,1);
});

test("project completion event cannot acknowledge a role result",async t=>{
 const f=fixture(t);f.lose();await f.recover(0);const before=f.journal.get(f.identity.commitId)!;
 f.projectCompleted();assert.equal(await f.recover(before.nextAttemptAt,false),false);assert.equal(f.acked,0);
});

function enableValidation(f:ReturnType<typeof fixture>) {
  const original=f.transport.teamControl;
  let status=200,changes:Record<string,unknown>={},hold:Promise<void>|undefined;
  f.transport.teamContextCapabilities=async()=>["team-context/v1","team-handoff-ack-validation/v1"];
  f.transport.teamControl=async(request,signal)=>{
    if(request.action!=="handoff_ack_validate")return original(request,signal);
    f.calls.push(request.action); if(hold)await hold;
    const i=f.identity,p=f.journal.get(i.commitId)!;
    assert.equal(Buffer.from(request.body!).toString(),p.bodyRaw);
    return {status,body:Buffer.from(JSON.stringify(status===200?{success:true,data:{
      schema:"team-handoff-ack-validation/v1",ready:true,run_id:i.runId,candidate_id:i.candidateId,commit_id:i.commitId,
      context_receipt_id:i.contextReceiptId,run_version:i.runVersion,worker_epoch:i.workerEpoch,
      client_instance_id:"client",session_id:"thread",workspace_id:"workspace",workspace_epoch:"epoch",
      body_sha256:teamBytesDigest(p.bodyRaw),validation_policy:"team-design-ack-validation/v1",evidence_digest:"d".repeat(64),...changes,
    }}:{success:false,error:{code:"team_design_document_invalid"}}))};
  };
  return {set(v:Record<string,unknown>){changes=v;},reject(s:number){status=s;},hold(v:Promise<void>){hold=v;}};
}

test("validated original design ACK consumes one repair proof and retains the failed attempt",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);
  const before=f.journal.get(f.identity.commitId)!;enableValidation(f);f.reject(200,"");
  assert.equal(await f.recover(before.nextAttemptAt),true);
  const after=f.journal.get(f.identity.commitId)!;
  assert.equal(after.state,"acked");assert.equal(after.failureCount,1);assert.equal(after.sendCount,2);
  assert.equal(after.firstUnresolvedAt,before.firstUnresolvedAt);assert.deepEqual(after.identity,before.identity);
  assert.equal(after.bodyRaw,before.bodyRaw);assert.equal(f.file.read(),"original-candidate");
  assert.deepEqual(f.calls,["run_events","handoff_ack","run_events","handoff_ack_validate","handoff_ack"]);
  assert.equal(f.events().filter(x=>x.kind==="repair-retry-consumed").length,1);
});

test("same repair evidence cannot repeat a rejected ACK even after restart; changed validated evidence can",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);
  const validator=enableValidation(f);
  await f.recover(f.journal.get(f.identity.commitId)!.nextAttemptAt);f.reopen();
  for(let n=0;n<14;n++)await f.recover(f.journal.get(f.identity.commitId)!.nextAttemptAt);
  const waiting=f.journal.get(f.identity.commitId)!;
  assert.equal(waiting.failureCount,2);assert.equal(waiting.sendCount,2);assert.equal(waiting.firstUnresolvedAt,0);
  assert.equal(waiting.nextAttemptAt-waiting.lastCheckAt!,3_600_000);
  validator.set({evidence_digest:"e".repeat(64)});f.reject(200,"");
  assert.equal(await f.recover(waiting.nextAttemptAt),true);assert.equal(f.journal.get(f.identity.commitId)!.sendCount,3);
  assert.equal(f.events().filter(x=>x.kind==="repair-retry-consumed").length,2);
});

for(const mutation of [
  {run_id:"9".repeat(32)},{candidate_id:"9".repeat(32)},{commit_id:"9".repeat(32)},
  {context_receipt_id:"9".repeat(32)},{body_sha256:"e".repeat(64)},
  {client_instance_id:"other"},{session_id:"other"},{workspace_id:"other"},{workspace_epoch:"other"},
  {run_version:4},{worker_epoch:2},{ready:false},{schema:"other"},{evidence_digest:"not-a-digest"},
])test("repair proof rejects changed "+Object.keys(mutation)[0],async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);
  enableValidation(f).set(mutation);f.reject(200,"");
  assert.equal(await f.recover(5000),false);assert.equal(f.journal.get(f.identity.commitId)!.sendCount,1);assert.equal(f.acked,0);
  assert.equal(f.events().filter(x=>x.kind==="repair-retry-consumed").length,0);
});

test("failed read-only validation is retained without a second ACK or a model restart",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);enableValidation(f).reject(422);
  assert.equal(await f.recover(5000),false);
  const p=f.journal.get(f.identity.commitId)!;assert.equal(p.sendCount,1);assert.equal(p.failureCount,1);
  const evidence=f.events().find(x=>x.kind==="repair-validation-failed")!;
  assert.equal(JSON.parse(String(evidence.detail_json)).code,"team_design_document_invalid");
  assert.ok(f.calls.every(x=>["run_events","handoff_ack","handoff_ack_validate"].includes(x)));
});

test("concurrent repaired checkpoints cannot consume the same proof twice",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);enableValidation(f);f.reject(200,"");
  await Promise.all([f.recover(5000),f.recover(5000)]);
  assert.equal(f.calls.filter(x=>x==="handoff_ack").length,2);assert.equal(f.events().filter(x=>x.kind==="repair-retry-consumed").length,1);
});

test("lost repaired ACK confirms the original event after restart without another POST",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);enableValidation(f);f.lose();
  await f.recover(5000);const lost=f.journal.get(f.identity.commitId)!;assert.equal(lost.classification,"unknown");
  f.reopen();f.confirm();const before=f.calls.length;
  assert.equal(await f.recover(lost.nextAttemptAt),true);
  assert.deepEqual(f.calls.slice(before),["run_events"]);assert.equal(f.journal.get(f.identity.commitId)!.sendCount,2);
});

test("unknown repair delivery retries only the identical ACK after events; a repeated definite 422 stays fenced",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);enableValidation(f);f.lose();
  await f.recover(5000);f.reopen();f.restore();
  const lost=f.journal.get(f.identity.commitId)!,before=f.calls.length;
  assert.equal(await f.recover(lost.nextAttemptAt-1),false);assert.equal(f.calls.length,before);
  assert.equal(await f.recover(lost.nextAttemptAt),false); // Actual redelivery returns the original deterministic 422.
  assert.deepEqual(f.calls.slice(before),["run_events","handoff_ack"]);
  const rejected=f.journal.get(f.identity.commitId)!;assert.equal(rejected.sendCount,3);assert.equal(rejected.failureCount,3);
  assert.equal(rejected.firstUnresolvedAt,0);assert.equal(f.events().filter(x=>x.kind==="repair-retry-consumed").length,1);
  await f.recover(rejected.nextAttemptAt);assert.equal(f.journal.get(f.identity.commitId)!.sendCount,3);
  assert.deepEqual(f.journal.get(f.identity.commitId)!.identity,lost.identity);
});

test("cancel during validation cannot consume proof or send a late ACK",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);
  let release!:()=>void;enableValidation(f).hold(new Promise(r=>{release=r;}));
  const controller=new AbortController(),pending=f.recover(5000,true,controller.signal);
  while(!f.calls.includes("handoff_ack_validate"))await new Promise(r=>setImmediate(r));
  controller.abort(Error("user-cancel"));await assert.rejects(pending,/user-cancel/);release();await new Promise(r=>setImmediate(r));
  assert.equal(f.journal.get(f.identity.commitId)!.sendCount,1);assert.equal(f.events().filter(x=>x.kind==="repair-retry-consumed").length,0);
});

for(const code of ["team_other_invalid","team_handoff_conflict"])test("validation is not a general 422 bypass: "+code,async t=>{
  const f=fixture(t);f.reject(422,code);await f.recover(0);enableValidation(f);f.reject(200,"");
  await f.recover(5000);assert.equal(f.journal.get(f.identity.commitId)!.sendCount,1);assert.ok(!f.calls.includes("handoff_ack_validate"));
});
test("422 polls repair facts without sending identical input or incrementing actual-send failures",async t=>{
  const f=fixture(t);f.reject(422,"team_design_document_invalid");await f.recover(0);
  for(let n=0;n<15;n++){const before=f.journal.get(f.identity.commitId)!;await f.recover(before.nextAttemptAt);}
  const p=f.journal.get(f.identity.commitId)!;assert.equal(p.sendCount,1);assert.equal(p.failureCount,1);assert.equal(p.checkCount,16);assert.equal(p.lastAttemptAt,0);
  assert.equal(p.nextAttemptAt-p.lastCheckAt!,3_600_000);assert.equal(p.classification,"protocol_conflict");
});
test("unrelated event and advanced run version never authorize old ACK",async t=>{
  const f=fixture(t);f.badEvent();f.run.version=4;await f.recover(0);assert.equal(f.acked,0);assert.equal(f.calls.filter(x=>x==="handoff_ack").length,0);
});
test("exact historical ACK event confirms without overwriting a later user file",async t=>{
  const f=fixture(t);f.lose();await f.recover(0);f.setCurrent("later user content");f.confirm();f.reopen();
  assert.equal(await f.recover(5000,false),true);assert.equal(f.file.read(),"later user content");assert.equal(f.acked,1);
  assert.equal(f.calls.filter(x=>x==="handoff_ack").length,1);
});
for(const state of ["paused","canceled","cancel_requested","awaiting_quiescence"])test(state+" keeps stop latch while consuming an already committed exact fact",async t=>{
  const f=fixture(t);f.run.state=state;f.confirm();assert.equal(await f.recover(0),true);assert.equal(f.acked,1);assert.equal(f.journal.stopped(f.identity.runId),true);
  assert.ok(!f.calls.includes("handoff_ack"));f.run.state="running";assert.equal(await f.recover(5000),false);
});
test("expired original authority cannot POST; local edits are never overwritten",async t=>{
  const f=fixture(t);await f.recover(0,false);assert.ok(!f.calls.includes("handoff_ack"));
  f.setCurrent("user edit");await f.recover(5000,true);assert.equal(f.journal.get(f.identity.commitId)!.classification,"local_conflict");assert.equal(f.file.read(),"user edit");
});
test("due ordering uses waiting age and caps intervals without changing original identity",t=>{
  const f=fixture(t);assert.equal(handoffRecoveryDelay(1),5000);assert.equal(handoffRecoveryDelay(100),3_600_000);
  f.journal.stage({...f.identity,commitId:"6".repeat(32),candidateId:"7".repeat(32)},100);
  f.journal.defer(f.identity.commitId,100);const second=f.journal.get("6".repeat(32))!;f.journal.defer(second.identity.commitId,100);
  assert.deepEqual(f.journal.pending().map(p=>p.identity.commitId),[f.identity.commitId,second.identity.commitId]);
  assert.equal(f.journal.stage({...f.identity,ownerInstanceId:"restart"},100).identity.ownerInstanceId,"original-owner");
});
test("concurrent recovery cannot issue two ACK sends from one due checkpoint",async t=>{
  const f=fixture(t);f.lose();await Promise.all([f.recover(0),f.recover(0)]);assert.equal(f.calls.filter(x=>x==="handoff_ack").length,1);
  assert.equal(f.journal.get(f.identity.commitId)!.failureCount,1);
});
test("failed observation cannot make a prior 422 sendable or count as send failure",t=>{
  const f=fixture(t);f.journal.sent(f.identity.commitId,0);f.journal.failed(f.identity.commitId,new TeamHandoffAckResponseError(422,"team_design_document_invalid"),0);
  f.journal.checkFailed(f.identity.commitId,5000);assert.equal(f.journal.get(f.identity.commitId)!.classification,"protocol_conflict");assert.equal(f.journal.get(f.identity.commitId)!.failureCount,1);
});
test("never-return capability negotiation is bounded and late completion cannot send",async t=>{
  const f=fixture(t);let resume!:(v:string[])=>void;f.transport.teamContextCapabilities=()=>new Promise(resolve=>{resume=resolve;});
  const start=Date.now();assert.equal(await f.recover(0),false);assert.ok(Date.now()-start<6500);resume(["team-context/v1"]);await new Promise(r=>setImmediate(r));assert.deepEqual(f.calls,[]);
  assert.equal(f.journal.get(f.identity.commitId)!.sendCount,0);assert.equal(f.journal.get(f.identity.commitId)!.checkFailureCount,1);
});
test("external deadline terminates uncooperative wait without renewing it",async()=>{
  const abort=new AbortController(),pending=untilStopped(new Promise(()=>{}),abort.signal);abort.abort(Error("original-deadline"));await assert.rejects(pending,/original-deadline/);
});

for(const status of [401,403])for(const body of ["","<html>authorization rejected</html>"])
test(`recovery ACK authorization ${status} terminates before decoding ${body?"HTML":"empty"} body`,async t=>{
  const f=fixture(t);f.reject(status,"ignored",body);
  await assert.rejects(f.recover(0),error=>error instanceof TeamHandoffAckResponseError&&error.status===status);
  const saved=f.journal.get(f.identity.commitId)!;
  assert.equal(saved.classification,"protocol_conflict");assert.equal(saved.failureCount,1);assert.equal(f.acked,0);
  assert.equal(await f.recover(saved.nextAttemptAt),false);
  assert.equal(f.calls.filter(action=>action==="handoff_ack").length,1);
});

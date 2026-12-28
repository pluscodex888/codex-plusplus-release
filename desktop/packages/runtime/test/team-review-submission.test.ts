import assert from "node:assert/strict";
import { mkdtempSync, rmSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test, { type TestContext } from "node:test";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TeamProtectedGrantStore, type TeamProtectedGrantBinding } from "../src/team/team-protected-grant";
import { TeamRoleAttemptStore, type TeamRoleAttemptScope } from "../src/team/team-role-attempt-store";
import { submitTeamOwnedReview, deliverStoppedTeamReview } from "../src/team/team-owned-role-executor";
import { teamOrdinaryCompletedResponseHistoryBinding } from "../src/team/team-ordinary-completed-response";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const runId="1".repeat(32),taskId="2".repeat(32),stepId="3".repeat(32);
const scope:TeamRoleAttemptScope={accountScope:teamBytesDigest("account"),authGeneration:1,workspaceId:"workspace",workspaceEpoch:"epoch",
 physicalWorkspaceId:teamBytesDigest("physical"),projectKey:"project",clientInstanceId:"client"};
const runtime={runtimeInstanceId:"runtime",nativeThreadId:"native",nativeTurnId:"turn"};
const token="synthetic-private-review-token-not-for-network";
function setup(t:TestContext){
 const temp=resolve(process.env.TEMP??"");assert.match(temp,/^D:\\team-scratch(?:\\|$)/i);
 const root=mkdtempSync(join(temp,"review-pending-")),db=new DatabaseSync(join(root,"sync.sqlite")) as unknown as TeamSqliteDatabase;
 t.after(()=>{db.close();assert.ok(resolve(root).startsWith(temp+"\\"));rmSync(root,{recursive:true,force:true});});
 const grants=new TeamProtectedGrantStore(db,{dpapiTransform:(_mode,raw)=>Buffer.from(raw)});
 const attempts=new TeamRoleAttemptStore(db,scope,grants),content={ready:true,run_id:runId,task_id:taskId,role_snapshot:{effective_model:"model",reasoning_effort:"high"}};
 const bundleDigest=teamBytesDigest(canonicalJSON(content)),seed={runId,taskId,runVersion:2,workerEpoch:2,role:"reviewer",
 bundleRaw:JSON.stringify({...content,bundle_digest:bundleDigest}),historyRaw:'[{"type":"message","role":"user","content":"synthetic"}]'};
 const attempt=attempts.begin(seed).attempt;
 const binding:TeamProtectedGrantBinding={...scope,runId,taskId,runVersion:2,workerEpoch:2,role:"reviewer",grantId:"grant",model:"model",reasoningEffort:"high",
 bundleDigest,capabilitiesDigest:teamBytesDigest("caps"),threadGeneration:attempt.threadGeneration,allowedTools:[],writePaths:[]};
 const reference=grants.protect(binding,{token,expiresAtMs:2_000_000_000_000});
 const grantSnapshot={run_id:runId,task_id:taskId,grant_id:binding.grantId,client_instance_id:binding.clientInstanceId,
 workspace_id:binding.workspaceId,workspace_epoch:binding.workspaceEpoch,run_version:2,worker_epoch:2,model:binding.model,reasoning_effort:binding.reasoningEffort,
 bundle_digest:bundleDigest,capabilities_digest:binding.capabilitiesDigest,allowed_tools:[],write_paths:[],expires_at:2_000_000_000};
 attempts.attachGrant(attempt.id,{binding,reference,grantSnapshot});attempts.startIntent(attempt.id,runtime.runtimeInstanceId);attempts.markRunning(attempt.id,runtime);
 const resultRaw='{ "submission_id":"source", "decision":"accept", "opaque":1.0 }';
 const output=JSON.stringify({type:"message",role:"assistant",content:[{type:"output_text",text:resultRaw}]});
 const terminal={...runtime,modelStepId:stepId,resultRaw,responseRaw:'{"status":"completed","output":['+output+']}',historyRaw:seed.historyRaw.slice(0,-1)+','+output+']'};
 const restart=()=>new TeamRoleAttemptStore(db,scope,grants);
 return{db,attempts,attempt,terminal,seed,restart,output};
}
function transport(work:TeamControlTransport["teamControl"]):TeamControlTransport{return{teamContextCapabilities:async()=>["team-context/v1"],teamControl:work};}
function input(f:ReturnType<typeof setup>,port:TeamControlTransport){return{attempts:f.attempts,attemptId:f.attempt.id,terminal:f.terminal,transport:port,signal:new AbortController().signal,assertScope(){}};}
function stopped(f:ReturnType<typeof setup>){
 const exit={runtimeInstanceId:runtime.runtimeInstanceId,exitCode:0,signal:null,observedAtMs:10005};
 f.attempts.recordCleanup(f.attempt.id,{schema:"team-role-cleanup/v1",state:"complete",startedAtMs:10000,deadlineAtMs:19000,pending:[],failed:[],reason:"joined",runtimeExit:exit});
 f.attempts.recordRuntimeStopped(f.attempt.id,{...exit,nativeThreadId:runtime.nativeThreadId});f.attempts.markUnknown(f.attempt.id);
 const a=f.attempts.read(f.attempt.id)!,binding=teamOrdinaryCompletedResponseHistoryBinding(a);
 f.db.exec("CREATE TABLE team_provider_history(binding_id TEXT PRIMARY KEY,state_json TEXT); CREATE TABLE team_model_responses(model_step_id TEXT PRIMARY KEY,run_id TEXT,task_id TEXT,response_raw TEXT)");
 f.db.prepare("INSERT INTO team_provider_history VALUES(?,?)").run(binding,JSON.stringify({binding,prefix:teamBytesDigest(f.seed.historyRaw),nativeThread:runtime.nativeThreadId,pending:null,pendingStepId:stepId,terminal:true,items:[f.output],shadows:[]}));
 f.db.prepare("INSERT INTO team_model_responses VALUES(?,?,?,?)").run(stepId,runId,taskId,f.terminal.responseRaw);
}
test("review POST persists exact terminal/body/intent before transport and acceptance CAS",async t=>{
 const f=setup(t);let calls=0;
 await submitTeamOwnedReview(input(f,transport(async request=>{
  calls++;const p=f.restart().read(f.attempt.id)!.reviewSubmissions![0];assert.deepEqual(p.terminal,f.terminal);assert.ok(p.sendIntentAtMs);assert.equal(p.observation,undefined);
  assert.equal(Buffer.from(request.body!).toString(),p.bodyRaw);assert.ok(p.bodyRaw.includes(f.terminal.resultRaw));assert.equal(request.action,"role_result");
  return{status:200,body:Buffer.from('{"success":true,"data":{"accepted":true}}')};
 })));
 const a=f.attempts.read(f.attempt.id)!;assert.equal(a.state,"start-intent");assert.equal(a.reviews?.length,1);assert.equal(a.reviewSubmissions?.[0].observation?.outcome,"accepted");assert.ok(a.reviewSubmissions?.[0].acceptedAtMs);
 await assert.rejects(submitTeamOwnedReview(input(f,transport(async()=>{calls++;throw Error("unexpected")}))),/review_unconfirmed|review_delivery_unknown/);assert.equal(calls,1);
 assert.throws(()=>f.restart().startIntent(f.attempt.id,"new-runtime"),/recovery_required/);
});
test("known422 retains original review and body; no retry, RoleResult or native permission",async t=>{
 const f=setup(t);let calls=0;const port=transport(async()=>{calls++;return{status:422,body:Buffer.from('{"error":{"code":"team_source_acceptance_invalid"}}')}});
 await assert.rejects(submitTeamOwnedReview(input(f,port)),/team_review_submission_denied/);
 const a=f.attempts.read(f.attempt.id)!,s=a.reviewSubmissions![0];assert.equal(s.observation?.outcome,"rejected");assert.equal(s.observation?.code,"team_source_acceptance_invalid");assert.equal(s.terminal.resultRaw,f.terminal.resultRaw);assert.equal(a.terminal,undefined);assert.equal(a.reviews,undefined);assert.equal(s.acceptedAtMs,undefined);
 await assert.rejects(submitTeamOwnedReview(input(f,port)),/review_delivery_unknown/);assert.equal(calls,1);
 stopped(f);const before=JSON.stringify(f.attempts.read(f.attempt.id));assert.deepEqual(f.restart().inspectStoppedReviewCandidate(f.attempt.id),f.terminal);assert.equal(JSON.stringify(f.attempts.read(f.attempt.id)),before);
 assert.throws(()=>f.restart().stageReviewSubmission(f.attempt.id,f.terminal),/recovery_required/);
});
test("lost response and malformed/error5xx replies stay unknown and cannot send twice",async t=>{
 for(const mode of ["throw","empty403","bad200","server500","mixed422"]){
  const f=setup(t);let calls=0;const port=transport(async()=>{calls++;if(mode==="throw")throw Error("synthetic_lost_reply");return{status:mode==="empty403"?403:mode==="server500"?500:mode==="mixed422"?422:200,body:Buffer.from(mode==="mixed422"?'{"data":{"accepted":true},"error":{"code":"ambiguous"}}':mode==="server500"?'{"success":false,"error":{"code":"internal"}}':mode==="bad200"?'not-json':'')}});
  await assert.rejects(submitTeamOwnedReview(input(f,port)));const s=f.attempts.read(f.attempt.id)!.reviewSubmissions![0];assert.ok(s.sendIntentAtMs);assert.equal(s.observation?.outcome,mode==="throw"?undefined:"unknown");
  await assert.rejects(submitTeamOwnedReview(input(f,port)),/review_delivery_unknown/);assert.equal(calls,1);
 }
});
test("review staging rejects changed identities/result/history/grant and preserves first bytes",t=>{
 const f=setup(t),staged=f.attempts.stageReviewSubmission(f.attempt.id,f.terminal,1000);
 assert.deepEqual(f.attempts.stageReviewSubmission(f.attempt.id,f.terminal,2000),staged);
 for(const key of ["modelStepId","nativeTurnId","nativeThreadId","runtimeInstanceId","resultRaw","historyRaw","responseRaw"]){assert.throws(()=>f.attempts.stageReviewSubmission(f.attempt.id,{...f.terminal,[key]:"changed"}),/review|terminal|result|history/);}
 const a=f.attempts.read(f.attempt.id)!;a.grant!.grantSnapshot.task_id="other";f.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify(a),a.id);
 assert.throws(()=>f.attempts.beginReviewSubmission(a.id,staged.digest),/grant_invalid/);
});
test("response observation is immutable and cannot manufacture acceptance or hide credentials",t=>{
 const f=setup(t),s=f.attempts.stageReviewSubmission(f.attempt.id,f.terminal);f.attempts.beginReviewSubmission(f.attempt.id,s.digest);
 assert.throws(()=>f.attempts.recordReviewAccepted(f.attempt.id,{...f.terminal,serverReceiptRaw:'{"success":true}'}),/review_unconfirmed/);
 const raw='{ "success":false,"error":{"code":"denied"} }';f.attempts.recordReviewSubmissionResponse(f.attempt.id,s.digest,422,raw);
 assert.throws(()=>f.attempts.recordReviewSubmissionResponse(f.attempt.id,s.digest,200,'{"success":true}'),/review_response_changed/);
 const secret=setup(t),ss=secret.attempts.stageReviewSubmission(secret.attempt.id,secret.terminal);secret.attempts.beginReviewSubmission(secret.attempt.id,ss.digest);
 const escaped=token.split("").map(c=>"\\u"+c.charCodeAt(0).toString(16).padStart(4,"0")).join("");
 assert.throws(()=>secret.attempts.recordReviewSubmissionResponse(secret.attempt.id,ss.digest,422,'{"success":false,"error":{"code":"denied","message":"'+escaped+'"}}'),/credential_in_fact/);
});
test("legacy stopped review reconstruction is read-only and rejects uncertain or changed sources",t=>{
 const f=setup(t);stopped(f);const before=JSON.stringify(f.attempts.read(f.attempt.id));
 assert.deepEqual(f.restart().inspectStoppedReviewCandidate(f.attempt.id),f.terminal);assert.equal(JSON.stringify(f.attempts.read(f.attempt.id)),before);assert.equal(f.attempts.read(f.attempt.id)?.reviewSubmissions,undefined);
 for(const mutate of [(a:any)=>{a.cleanup.state="unknown"},(a:any)=>{a.stopped.nativeThreadId="other"},(a:any)=>{a.grant.binding.grantId="other"},(a:any)=>{a.state="running"}]){
  const a=JSON.parse(before);mutate(a);f.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify(a),a.id);assert.throws(()=>f.restart().inspectStoppedReviewCandidate(a.id));
 }
 f.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(before,f.attempt.id);
 f.db.prepare("UPDATE team_provider_history SET state_json=json_set(state_json,'$.pending','unknown')").run();assert.throws(()=>f.restart().inspectStoppedReviewCandidate(f.attempt.id),/review_recovery_unverified/);
});

function acceptedReceipt(f:ReturnType<typeof setup>){
 const result=JSON.parse(f.terminal.resultRaw);
 return JSON.stringify({success:true,review_receipt:{id:"4".repeat(32),run_id:runId,review_task_id:taskId,model_step_id:stepId,
  submission_id:result.submission_id,decision:result.decision,decision_digest:teamBytesDigest(canonicalJSON(result))}});
}
async function rejectedStopped(t:TestContext){
 const f=setup(t);
 await assert.rejects(submitTeamOwnedReview(input(f,transport(async()=>({status:409,body:Buffer.from('{"error":{"code":"team_report_correction_denied"}}')})))));
 stopped(f);return f;
}
test("stopped review delivery preserves original rejection and stopped runtime; repeated accepted delivery does not POST again",async t=>{
 const f=await rejectedStopped(t),before=f.restart().read(f.attempt.id)!;let calls=0;
 const port=transport(async req=>{calls++;assert.equal(req.action,"role_result");assert.equal(Buffer.from(req.body!).toString(),before.reviewSubmissions![0].bodyRaw);
  const saved=f.restart().read(f.attempt.id)!;assert.ok(saved.stoppedReviewDeliveries?.[0].sentAtMs);assert.equal(saved.state,"unknown");
  return{status:200,body:Buffer.from(acceptedReceipt(f))};});
 const args={attempts:f.restart(),attemptId:f.attempt.id,transport:port,signal:new AbortController().signal,assertScope(){}};
 assert.deepEqual(await deliverStoppedTeamReview(args),f.terminal);
 const after=f.restart().read(f.attempt.id)!;
 assert.deepEqual(after.reviewSubmissions,before.reviewSubmissions);assert.deepEqual(after.stopped,before.stopped);assert.deepEqual(after.cleanup,before.cleanup);
 assert.equal(after.state,"unknown");assert.equal(after.reviews?.length,1);assert.equal(after.stoppedReviewDeliveries?.[0].observation?.outcome,"accepted");
 assert.deepEqual(await deliverStoppedTeamReview({...args,attempts:f.restart()}),f.terminal);assert.equal(calls,1);
 assert.throws(()=>f.restart().startIntent(f.attempt.id,"forbidden-runtime"),/recovery_required/);
});
test("stopped delivery rejection, lost reply and wrong receipt cannot restart or silently retry",async t=>{
 for(const mode of ["rejected","lost","wrong_receipt","malformed","generic_success"]){
  const f=await rejectedStopped(t);let calls=0;
  const args={attempts:f.restart(),attemptId:f.attempt.id,signal:new AbortController().signal,assertScope(){},transport:transport(async()=>{
   calls++;if(mode==="lost")throw Error("lost");
   return {status:mode==="rejected"?422:200,body:Buffer.from(mode==="rejected"?'{"error":{"code":"denied"}}':mode==="wrong_receipt"?acceptedReceipt(f).replace(stepId,"9".repeat(32)):mode==="generic_success"?'{"success":true}':"invalid")};
  })};
  await assert.rejects(deliverStoppedTeamReview(args));await assert.rejects(deliverStoppedTeamReview({...args,attempts:f.restart()}),/reconciliation_required/);
  assert.equal(calls,1);assert.equal(f.restart().read(f.attempt.id)?.reviews,undefined);assert.equal(f.restart().read(f.attempt.id)?.state,"unknown");
 }
});
test("stopped delivery rejects changed report, grant, scope, cleanup and active owner before POST",async t=>{
 for(const mutate of [(a:any)=>{a.reviewSubmissions[0].bodyRaw+=' '},(a:any)=>{a.grant.grantSnapshot.task_id="other"},
  (a:any)=>{a.cleanup.pending=["process"]},(a:any)=>{a.stopped.nativeThreadId="other"},(a:any)=>{a.state="running"}]){
  const f=await rejectedStopped(t),a=f.restart().read(f.attempt.id)!;mutate(a);
  f.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify(a),a.id);let calls=0;
  await assert.rejects(deliverStoppedTeamReview({attempts:f.restart(),attemptId:a.id,signal:new AbortController().signal,assertScope(){},transport:transport(async()=>{calls++;throw Error("unexpected")})}));
  assert.equal(calls,0);
 }
});

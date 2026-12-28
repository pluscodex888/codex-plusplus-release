import test from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync } from "node:fs";
import { resolve, join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { teamReviewCorrectionPrompt, verifyTeamReviewCorrectionGrant, verifyTeamReviewCorrectionControl, type TeamReviewCorrectionControl } from "../src/team/team-review-correction";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import { teamAcceptedReviewReceipt } from "../src/team/team-review-correction";
import type { TeamAcceptedReviewReportControl } from "../src/team/team-accepted-review-report";

function sse(text: string) {
  const item={type:"message",id:"msg-review",role:"assistant",content:[{type:"output_text",text,annotations:[]}]};
  return [{type:"response.created",response:{id:"response",status:"in_progress",output:[]}},
    {type:"response.output_item.added",output_index:0,item},{type:"response.output_item.done",output_index:0,item},
    {type:"response.completed",response:{id:"response",status:"completed",output:[item]}}].map(value=>`data: ${JSON.stringify(value)}\n\n`).join("");
}

test("actual review correction preserves original rejection and uses one new native request without tools",{timeout:45000},async t=>{
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);
  assert.ok(process.env.TEAM_CODEX_EXECUTABLE,"explicit local CLI required; this fixture has no external model transport");
  const root=mkdtempSync(join(temp,"review-correction-")),project=join(root,"project");mkdirSync(project);
  const physical=resolvePhysicalWorkspace(project),account="a".repeat(64),runId="b".repeat(32),taskId="c".repeat(32);
  let handoff:string|null=null;
  const file={externalWriterCASVerified:false,read:()=>handoff,compareAndReplace:()=>"unknown" as const,
    inspectCommit:()=>"durably_applied" as const,createIfAbsent:(_id:string,raw:string)=>{
      if(handoff!==null)return "conflict" as const;handoff=raw;return "applied" as const;
    }};
  const registry=new TeamPublicWorkspaceRegistry({localAppData:root,accountScope:account,
    openDatabase:path=>new DatabaseSync(path) as unknown as TeamSqliteDatabase,createFile:()=>file});
  const workspace=registry.open(physical,"synthetic-turn",()=>{}),store=workspace.store,r=store.registration;
  t.after(()=>registry.close());
  const binding={ownerScope:{accountScope:account,generation:1},threadId:"public",physical} as PublicTeamBinding;
  const base={ready:true,run_id:runId,task_id:taskId,role_snapshot:{role_key:"reviewer",effective_model:"gpt-6-astra",reasoning_effort:"low"},
    goal:"Review assigned source",allowed_tools:[],write_paths:[],remaining_model_steps:3};
  const bundle={...base,bundle_digest:teamBytesDigest(canonicalJSON(base))},caps=teamBytesDigest("caps");
  const grant={run_id:runId,task_id:taskId,grant_id:"d".repeat(32),token:"synthetic-old-review-token",client_instance_id:workspace.clientInstanceId,
    workspace_id:r.workspaceId,workspace_epoch:r.workspaceEpoch,run_version:2,worker_epoch:2,model:"gpt-6-astra",reasoning_effort:"low",
    bundle_digest:bundle.bundle_digest,capabilities_digest:caps,allowed_tools:[],write_paths:[],expires_at:Math.floor(Date.now()/1000)+120};
  const task={id:taskId,role_key:"reviewer",state:"running",version:2,bundle_digest:bundle.bundle_digest};
  const run={id:runId,session_id:"public",client_instance_id:workspace.clientInstanceId,workspace_id:r.workspaceId,workspace_epoch:r.workspaceEpoch,
    version:2,worker_epoch:2,state:"running",handoffs:[],tasks:[task]};
  const oldReview={submission_id:"e".repeat(32),result_digest:"f".repeat(64),decision:"accept",reason:"synthetic inaccurate design attribution"};
  const corrected={...oldReview,decision:"accept",reason:"synthetic independent assessment; older design is background"};
  const rejection='{"error":{"code":"team_source_acceptance_invalid"}}';
  const actions:string[]=[],bodies:string[]=[];let modelCalls=0;let correctedGrant:any,reportGrant:any,control:TeamReviewCorrectionControl|undefined;
  const ownReport={schema_version:1,outcome:"delivered",summary:"Synthetic own-role report from retained verification"};
  const journal=store.roleExecutionJournal(1,workspace.clientInstanceId);
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
    actions.push(request.action);const body=request.body?JSON.parse(Buffer.from(request.body).toString()):{};
    if(request.action==="run_get")return{status:200,body:Buffer.from(JSON.stringify({success:true,data:run}))};
    if(request.action==="grant_issue"){
      assert.ok(control);const q=body.report_correction;
      if(q.correction_kind==="accepted_review_report"){
        assert.equal(modelCalls,2);assert.equal(q.original_model_step_id,"2".repeat(32));assert.deepEqual(q.original_report,corrected);
        assert.equal(q.original_grant_id,correctedGrant.grant_id);assert.equal(q.original_grant_token,correctedGrant.token);
        assert.equal(q.accepted_review_id,"6".repeat(32));assert.equal(q.rejection_code,"");
        const now=Math.floor(Date.now()/1000);
        reportGrant={...grant,grant_id:"4".repeat(32),token:body.grant_token,expires_at:now+90,server_now:now,
          report_correction:{...correctedGrant.report_correction,schema:"team-accepted-review-report/v1",correction_kind:"accepted_review_report",
            id:"5".repeat(32),original_grant_id:q.original_grant_id,original_model_step_id:q.original_model_step_id,
            report_digest:q.report_digest,rejection_code:"",accepted_review_id:q.accepted_review_id,deadline:now+90}};
        return{status:200,body:Buffer.from(JSON.stringify({success:true,data:reportGrant}))};
      }
      assert.equal(q.correction_kind,"review_decision");assert.equal(q.source_design_policy,"team-source-design-consumption/v2");
      assert.equal(q.original_model_step_id,"1".repeat(32));assert.deepEqual(q.original_report,oldReview);
      assert.equal(q.original_grant_id,grant.grant_id);assert.equal(q.original_grant_token,grant.token);
      assert.equal(q.rejection_code,"team_source_acceptance_invalid");assert.equal(q.phase,undefined);
      const now=Math.floor(Date.now()/1000);
      correctedGrant={...grant,grant_id:"8".repeat(32),token:body.grant_token,expires_at:now+90,server_now:now,
        report_correction:{schema:"team-review-decision-correction/v1",correction_kind:"review_decision",source_design_policy:q.source_design_policy,
          id:"7".repeat(32),original_grant_id:grant.grant_id,original_model_step_id:q.original_model_step_id,report_digest:q.report_digest,
          rejection_code:q.rejection_code,source_submission_id:oldReview.submission_id,source_result_digest:oldReview.result_digest,deadline:now+90,state:"ready"}};
      return{status:200,body:Buffer.from(JSON.stringify({success:true,data:correctedGrant}))};
    }
    assert.equal(request.action,"role_result","tools, ACK and other control actions are not admitted");
    if(modelCalls===3){assert.equal(body.action,undefined);assert.deepEqual(body.result,ownReport);assert.equal(body.model_step_id,"3".repeat(32));
      return{status:200,body:Buffer.from(JSON.stringify({success:true,data:{candidate_id:"9".repeat(32)}}))};}
    const attempt=journal.attempts.listRun(runId)[0],pending=attempt.reviewSubmissions!.at(-1)!;
    assert.ok(pending.sendIntentAtMs);assert.equal(pending.bodyRaw,Buffer.from(request.body!).toString());bodies.push(pending.bodyRaw);
    if(modelCalls===1){assert.equal(body.source_design_policy,undefined);assert.deepEqual(body.result,oldReview);return{status:422,body:Buffer.from(rejection)}}
    assert.equal(modelCalls,2);assert.deepEqual(body.result,corrected);assert.equal(body.source_design_policy,"team-source-design-consumption/v2");
    return{status:200,body:Buffer.from(JSON.stringify({success:true,data:{accepted:true},review_receipt:{id:"6".repeat(32),run_id:runId,
      review_task_id:taskId,model_step_id:"2".repeat(32),submission_id:corrected.submission_id,decision:corrected.decision,
      decision_digest:teamBytesDigest(canonicalJSON(corrected))}}))};
  }};
  const executor=new TeamOwnedRoleExecutor({executable:process.env.TEAM_CODEX_EXECUTABLE!,nodeExecutable:process.execPath,accountHome:join(root,"home"),
    workspace,binding,transport,capabilitiesDigest:caps,assertScope(){},forward:async raw=>{
      modelCalls++;assert.ok(modelCalls<=3,"original fixture + one correction + separately authorized one own report");
      const body=JSON.parse(raw),meta=JSON.parse(body.metadata.aiopentool_team);
      assert.deepEqual(body.tools,[]);
      if(modelCalls===2){
        assert.equal(body.tool_choice,"none");
        const attempt=journal.attempts.listRun(runId)[0],intent=attempt.reviewCorrection!;
        assert.ok(intent.sendIntentAtMs);assert.ok(intent.activatedAtMs);assert.equal(meta.model_step_idempotency_key,intent.requestKey);
        assert.equal(meta.grant_id,correctedGrant.grant_id);assert.equal(intent.previous.terminal.modelStepId,"1".repeat(32));
        assert.ok(raw.includes(JSON.stringify(oldReview).replaceAll('"','\\"')),"the rejected review stays in model history");
        assert.match(raw,/technical-design BODY still describes version 1/);assert.match(raw,/not reading before implementation/);
      }
      if(modelCalls===3){
        const current=journal.attempts.listRun(runId)[0],intent=current.acceptedReviewReport!;
        assert.equal(body.tool_choice,"none");assert.ok(intent.sendIntentAtMs);assert.equal(meta.model_step_idempotency_key,intent.requestKey);
        assert.notEqual(intent.requestKey,current.reviewCorrection!.requestKey);assert.equal(meta.grant_id,reportGrant.grant_id);
        assert.match(raw,/This separate authorization permits exactly one report request/);
      }
      return new Response(sse(JSON.stringify(modelCalls===1?oldReview:modelCalls===2?corrected:ownReport)),{headers:{"Content-Type":"text/event-stream","X-AiOpenTool-Team-Step-Id":String(modelCalls).repeat(32)}});
    }});
  const input={run,task,bundle,grant,historyRaw:'[{"role":"user","content":"Synthetic task; no external services"}]',signal:new AbortController().signal};
  await assert.rejects(executor.execute(input),/team_review_submission_denied/);
  const original=journal.attempts.listRun(runId)[0],terminal=journal.attempts.inspectStoppedReviewCandidate(original.id);
  assert.equal(original.state,"unknown");assert.equal(original.reviewSubmissions![0].observation!.outcome,"rejected");
  control={attemptId:original.id,originalModelStepId:terminal.modelStepId,originalReviewDigest:teamBytesDigest(canonicalJSON(oldReview)),
    sourceSubmissionId:oldReview.submission_id,sourceResultDigest:oldReview.result_digest,responseSHA256:teamBytesDigest(terminal.responseRaw),
    historySHA256:teamBytesDigest(terminal.historyRaw),rejectionResponseRaw:rejection};
  for(const key of ["originalModelStepId","originalReviewDigest","sourceSubmissionId","sourceResultDigest","responseSHA256","historySHA256"])
    assert.throws(()=>verifyTeamReviewCorrectionControl({...control,[key]:"0".repeat(key.endsWith("Id")?32:64)},original,terminal));
  const result=await executor.resumeReviewCorrection(input,control);
  assert.equal(result.review,true);assert.equal(result.submitted,true);assert.equal(result.modelStepId,"2".repeat(32));assert.equal(modelCalls,2);
  const current=journal.attempts.read(original.id)!;
  assert.deepEqual(current.reviewSubmissions![0],original.reviewSubmissions![0]);assert.deepEqual(current.reviewCorrection!.previous.terminal,terminal);
  assert.equal(current.reviews?.length,1);assert.equal(current.reviews![0].modelStepId,result.modelStepId);
  assert.ok(current.reviewCorrection!.reviewAcceptedAtMs);assert.equal(current.cleanup?.state,"complete");assert.ok(current.stopped);
  assert.equal(current.runtime!.nativeThreadId,original.runtime!.nativeThreadId);assert.notEqual(current.runtime!.nativeTurnId,original.runtime!.nativeTurnId);
  assert.equal(current.terminal,undefined);assert.equal(current.report,undefined);assert.equal(current.seed.bundleRaw,original.seed.bundleRaw);
  assert.deepEqual(actions,["role_result","run_get","grant_issue","role_result"]);assert.equal(bodies.length,2);
  assert.notEqual(bodies[0],bodies[1]);assert.ok(bodies[0].includes(JSON.stringify(oldReview)));
  await assert.rejects(executor.resumeReviewCorrection(input,control));assert.equal(modelCalls,2);
  for(const patch of [{allowed_tools:["read_file"]},{write_paths:["delivery.json"]},{grant_id:grant.grant_id},{report_correction:{...correctedGrant.report_correction,source_result_digest:"0".repeat(64)}}])
    assert.throws(()=>verifyTeamReviewCorrectionGrant({...correctedGrant,...patch},current));
  assert.match(teamReviewCorrectionPrompt(current),/do not invent evidence or force acceptance/);
  // A different explicit action is required. Merely receiving an accepted
  // review did not automatically run this next request.
  const accepted=journal.attempts.inspectStoppedAcceptedReview(current.id);
  const receipt=teamAcceptedReviewReceipt(accepted.serverReceiptRaw,accepted,runId,taskId);
  const reportControl:TeamAcceptedReviewReportControl={attemptId:current.id,acceptedReviewId:String(receipt.id),originalModelStepId:accepted.modelStepId,
    originalReviewDigest:teamBytesDigest(canonicalJSON(corrected)),sourceSubmissionId:corrected.submission_id,sourceResultDigest:corrected.result_digest,
    responseSHA256:teamBytesDigest(accepted.responseRaw),historySHA256:teamBytesDigest(accepted.historyRaw)};
  const oldCorrection=canonicalJSON(current.reviewCorrection),oldSubmissions=canonicalJSON(current.reviewSubmissions);
  const reported=await executor.resumeAcceptedReviewReport(input,reportControl);
  assert.equal(reported.review,false);assert.equal(reported.modelStepId,"3".repeat(32));assert.equal(reported.attemptId,current.id);
  const final=journal.attempts.read(current.id)!;
  assert.equal(canonicalJSON(final.reviewCorrection),oldCorrection);assert.equal(canonicalJSON(final.reviewSubmissions),oldSubmissions);
  assert.equal(final.runtime!.nativeThreadId,original.runtime!.nativeThreadId);assert.equal(final.state,"complete");assert.equal(modelCalls,3);
  await executor.submitCompleted(current.id,run,input.signal);journal.attempts.assertStoppedReportAcknowledged(current.id);
  assert.equal(journal.attempts.read(current.id)!.state,"report-acked");
  await assert.rejects(executor.resumeAcceptedReviewReport(input,reportControl));assert.equal(modelCalls,3);
});

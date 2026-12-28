import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { DatabaseSync } from "node:sqlite";
import { mkdtempSync } from "node:fs";
import { join } from "node:path";
import { TeamRoleAttemptStore, teamReportCorrectionPrompt, type TeamRoleAttemptScope } from "../src/team/team-role-attempt-store";
import { TeamProviderHistory, teamReportCorrectionEnvironment } from "../src/team/team-provider-history";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { TEAM_ROLE_CLEANUP_MS } from "../src/team/team-role-cleanup";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { teamReportCorrectionDigest, teamReportCorrectionGrantGeneration, verifyTeamReportCorrectionGrant } from "../src/team/team-report-correction-grant";
import { verifyTeamRoleBundle } from "../src/team/team-owned-provider";
import { bindTeamRoleLifetimeClock, TeamRoleDeadline } from "../src/team/team-role-lifetime";
import { typedTeamClient } from "../src/team/team-control-client";
import { recoveryContextFixture } from "./support/team-recovery-context-fixture";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import { readTeamRetainedReportInput, validateTeamRetainedReportInput } from "../src/team/team-report-preparation-input";
import { TEAM_REPORT_SUCCESSOR_SCHEMA, verifyTeamReportSuccessorReceipt, verifyTeamReportSuccessorGrant, teamReportSuccessorGrantGeneration } from "../src/team/team-report-successor";

const rejection = '{"error":{"code":"team_role_evidence_required","message":"test status requires the matching actual tool result","retryable":false}}';
const runtime = { runtimeInstanceId: "original-runtime", nativeThreadId: "original-thread", nativeTurnId: "original-turn" };
const next = { runtimeInstanceId: "correction-runtime", nativeThreadId: runtime.nativeThreadId, nativeTurnId: "correction-turn" };
const scope: TeamRoleAttemptScope = { accountScope: "a".repeat(64), physicalWorkspaceId: "b".repeat(64), authGeneration: 1,
  workspaceId: "workspace", workspaceEpoch: "epoch", projectKey: "project", clientInstanceId: "client" };
const token = "synthetic-correction-token";
function correctionGrant(attempt: any, grantId: string) {
  const authority = { schema:"team-report-correction/v1" as const,id:"e".repeat(32),original_grant_id:attempt.grant.binding.grantId,
    original_model_step_id:attempt.terminal.modelStepId,report_digest:teamReportCorrectionDigest(attempt),rejection_code:"team_role_evidence_required" as const,
    deadline:2_000_000_000,state:"ready" as const };
  const binding={...attempt.grant.binding,grantId,threadGeneration:teamReportCorrectionGrantGeneration(attempt,authority,grantId),allowedTools:[],writePaths:[]};
  const slot=["team-protected-grant/v1",scope.accountScope,scope.workspaceId,scope.workspaceEpoch,scope.clientInstanceId,attempt.seed.runId,attempt.seed.taskId,binding.threadGeneration];
  return {binding,reference:{ref:"team-grant-v1:"+teamBytesDigest(canonicalJSON(slot)),bindingDigest:teamBytesDigest(canonicalJSON(binding))},
    grantSnapshot:{...attempt.grant.grantSnapshot,grant_id:grantId,allowed_tools:[],write_paths:[],report_correction:authority}};
}
function fixture(t: TestContext, wire = false) {
  const runId = wire ? "1".repeat(32) : "run", taskId = wire ? "2".repeat(32) : "task";
  assert.match(process.env.TEMP!, /^D:\\team-scratch\\/i);
  const path = join(mkdtempSync(join(process.env.TEMP!, "report-correction-")), "sync.sqlite"), handles: DatabaseSync[] = [];
  const grants = { restore: () => ({ token, expiresAtMs: Date.now() + 60_000 }) };
  const open = () => { const native = new DatabaseSync(path); handles.push(native); const db = native as unknown as TeamSqliteDatabase;
    return { db, attempts: new TeamRoleAttemptStore(db, scope, grants) }; };
  t.after(() => { for (const db of handles) try { db.close(); } catch {} });
  const host = open(), db = host.db;
  db.exec(`CREATE TABLE team_provider_history(binding_id TEXT PRIMARY KEY,state_json TEXT);
    CREATE TABLE team_operations(state TEXT); CREATE TABLE team_outbox(status TEXT); CREATE TABLE team_handoff_intents(state TEXT);
    CREATE TABLE team_public_run_sources(run_id TEXT,thread_id TEXT,identity_json TEXT,completed_json TEXT);
    CREATE TABLE team_context_submissions(state TEXT,raw_body TEXT,receipt_json TEXT,request_digest TEXT);`);
  const content = { ready: true, run_id: runId, task_id: taskId, input_snapshot_id: "context", role_snapshot: { effective_model: "model", reasoning_effort: "high" } };
  const digest = teamBytesDigest(canonicalJSON(content)), prefix = '[{"type":"message","role":"user","content":"original public task"}]';
  const seed = { runId, taskId, runVersion: 3, workerEpoch: 2, role: "main_program", bundleRaw: JSON.stringify({ ...content, bundle_digest: digest }), historyRaw: prefix };
  const attempt = host.attempts.begin(seed).attempt;
  const binding = { ...scope, runId, taskId, runVersion: 3, workerEpoch: 2, role: "main_program", threadGeneration: attempt.threadGeneration,
    grantId: "c".repeat(32), model: "model", reasoningEffort: "high", bundleDigest: digest, capabilitiesDigest: "c".repeat(64), allowedTools: ["read_file"], writePaths: [] };
  const slot = ["team-protected-grant/v1", scope.accountScope, scope.workspaceId, scope.workspaceEpoch, scope.clientInstanceId, runId, taskId, attempt.threadGeneration];
  const reference = { ref: "team-grant-v1:" + teamBytesDigest(canonicalJSON(slot)), bindingDigest: teamBytesDigest(canonicalJSON(binding)) };
  host.attempts.attachGrant(attempt.id, { reference, binding, grantSnapshot: { run_id: runId, task_id: taskId, grant_id: binding.grantId, client_instance_id: "client",
    workspace_id: "workspace", workspace_epoch: "epoch", run_version: 3, worker_epoch: 2, model: "model", reasoning_effort: "high", bundle_digest: digest,
    capabilities_digest: binding.capabilitiesDigest, allowed_tools: binding.allowedTools, write_paths: [], expires_at: 2_000_000_000 } });
  host.attempts.startIntent(attempt.id, runtime.runtimeInstanceId); host.attempts.markRunning(attempt.id, runtime);
  const resultRaw = '{"outcome":"delivered","test_results":[{"status":"pass","evidence_ref":"artifact:old:delivery.json"}]}';
  const output = JSON.stringify({ type: "message", role: "assistant", content: [{ type: "output_text", text: resultRaw }] });
  const items = ['{"type":"function_call","call_id":"original-call","name":"team_read_file","arguments":"{}"}',
    '{"type":"function_call_output","call_id":"original-call","output":"original exact bytes"}', output];
  const historyRaw = prefix.slice(0, -1) + "," + items.join(",") + "]";
  const terminal = { ...runtime, modelStepId: "a".repeat(32), responseRaw: '{"status":"completed","output":[' + output + "]}", historyRaw, resultRaw };
  const stop = (identity: typeof runtime, at: number) => {
    const exit = { runtimeInstanceId: identity.runtimeInstanceId, exitCode: 0, signal: null, observedAtMs: at };
    host.attempts.recordCleanup(attempt.id, { schema: "team-role-cleanup/v1", startedAtMs: at - 1, deadlineAtMs: at - 1 + TEAM_ROLE_CLEANUP_MS,
      state: "complete", reason: "joined", pending: [], failed: [], runtimeExit: exit });
    host.attempts.recordRuntimeStopped(attempt.id, { ...exit, nativeThreadId: identity.nativeThreadId });
  };
  host.attempts.recordTerminal(attempt.id, terminal); stop(runtime, 100_000); host.attempts.stageResult(attempt.id);
  db.prepare("INSERT INTO team_public_run_sources VALUES(?,'session',?,NULL)").run(runId,canonicalJSON({ ...scope, threadId: "session" }));
  const context = recoveryContextFixture({ sessionId: "session", clientInstanceId: "client", workspaceId: "workspace", workspaceEpoch: "epoch" });
  assert.notEqual(context.digest, teamBytesDigest(context.envelope));
  db.prepare("INSERT INTO team_context_submissions VALUES('accepted',?,?,?)").run(context.envelope, JSON.stringify({ snapshot_id: "context", context_receipt_id: "context" }), context.digest);
  db.exec("INSERT INTO team_operations VALUES('completed'); INSERT INTO team_outbox VALUES('acked'); INSERT INTO team_handoff_intents VALUES('committed')");
  const historyBinding = { attempt: attempt.id }, id = teamBytesDigest(canonicalJSON(historyBinding));
  const state = { binding: id, prefix: teamBytesDigest(prefix), items, shadows: items.map(teamBytesDigest), pending: null, terminal: true,
    pendingStepId: terminal.modelStepId, nativeThread: runtime.nativeThreadId };
  db.prepare("INSERT INTO team_provider_history VALUES(?,?)").run(id, JSON.stringify(state));
  const journal = { readProviderHistory: (id: string) => db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(id)?.state_json as string | undefined,
    saveProviderHistory: (id: string, before: string | undefined, after: string) => { assert.equal(journal.readProviderHistory(id), before); db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=?").run(after, id); } };
  const history = new TeamProviderHistory(historyBinding, prefix, journal), original = host.attempts.read(attempt.id)!;
  const record = () => host.attempts.recordReportRejected(attempt.id, original.report!.digest, 422, rejection, 100_001);
  const preview = () => history.previewReportCorrection([...items, JSON.stringify({ type: "message", id: "msg_00000000-0000-0000-0000-000000000001", role: "user",
    content: [{ type: "input_text", text: teamReportCorrectionPrompt(host.attempts.read(attempt.id)!) }] })], "correction-key", teamReportCorrectionPrompt(host.attempts.read(attempt.id)!));
  return { ...host, open, attempt, original, history, journal, record, preview, stop, seed, grants, digest };
}

function activatedCorrectionFixture(t:TestContext, wire = false){
  const f=fixture(t, wire);f.record();
  const grant=correctionGrant(f.attempts.read(f.attempt.id)!,"d".repeat(32));
  f.attempts.startReportCorrection(f.attempt.id,next.runtimeInstanceId,100_002,grant);
  const preview=f.preview();f.attempts.activateReportCorrection(f.attempt.id,next,preview);f.history.adoptBudgetRecovery(preview);
  f.stop(next,100_010);f.attempts.markUnknown(f.attempt.id);
  f.db.exec("CREATE TABLE team_model_transport(binding_id TEXT,request_key TEXT,observation_json TEXT)");
  f.db.prepare("INSERT INTO team_model_transport VALUES(?,?,?)").run(f.history.id,preview.recoveryKey,JSON.stringify({requestKey:preview.recoveryKey,stepId:null,status:502,complete:true,body:'{"error":{"code":"live_transport_failure"}}'}));
  const attempt=f.attempts.read(f.attempt.id)!,correction=attempt.reportCorrection!;
  const common={run_id:attempt.seed.runId,task_id:attempt.seed.taskId,run_version:attempt.seed.runVersion,worker_epoch:attempt.seed.workerEpoch,
    grant_id:grant.binding.grantId,report_correction_id:"e".repeat(32),original_report_digest:teamReportCorrectionDigest(attempt),
    original_report_model_step_id:attempt.reportRejections![0].terminal.modelStepId,step_id:"9".repeat(32),claim_id:"8".repeat(32),
    request_digest:"7".repeat(64),wire_digest:"6".repeat(64),source_event_sequence:32};
  const proof=JSON.stringify({...common,schema:"team-report-correction-not-forwarded-evidence/v1",boundary:"provider-report-shape-before-transport/v1",
    rejection_code:"live_w02_report_request_invalid",idempotency_key:correction.requestKey,client_instance_id:attempt.scope.clientInstanceId,
    started_model_steps:7,task_started_model_steps:5,task_version:1,max_model_steps:20,task_max_model_steps:7});
  const receipt={proof,result:{...common,schema:"team-report-correction-not-forwarded-reconciliation/v1",state:"failed",run_state:"paused",task_state:"running",
    actual_quota:0,released_quota:500,receipt_sequence:33,evidence_digest:teamBytesDigest(proof),next_action:"await_explicit_report_only_successor",already_reconciled:false}};
  return{...f,receipt,activated:attempt};
}

function unstartedLeaseFixture(t: TestContext, expired = false) {
  const f = activatedCorrectionFixture(t, true), requests: any[] = [], leases = new Map<string, any>();
  let attempts = f.attempts, nativeEntries = 0, lose: "first" | "renew" | undefined, denyScope = false;
  const run = {id:f.seed.runId,session_id:"session",client_instance_id:"client",workspace_id:"workspace",workspace_epoch:"epoch",
    version:3,worker_epoch:2,state:"paused",tasks:[{id:f.seed.taskId,state:"running",role_key:"main_program",version:1,bundle_digest:f.digest}]};
  const executor = new TeamOwnedRoleExecutor({assertScope(){ if(denyScope)throw Error("scope changed"); },
    binding:{threadId:"session",ownerScope:{generation:1}},workspace:{assertWriteOwnership(){},clientInstanceId:"client",
      store:{roleExecutionJournal:()=>({attempts,grants:f.grants})}},
    transport:{teamContextCapabilities:async()=>["team-context/v1"],teamControl:async(request:any)=>{
      if(request.action==="run_get")return {status:200,body:Buffer.from(JSON.stringify({success:true,data:run}))};
      assert.equal(request.action,"grant_issue");
      const body=JSON.parse(Buffer.from(request.body).toString()), q=body.report_correction_successor;
      requests.push(body);
      let grant=leases.get(body.grant_token);
      if(!grant){
        const attempt=attempts.read(f.attempt.id)!,intent=attempt.reportSuccessor!,now=Math.floor(Date.now()/1000);
        const isRenew=!!q.resume_grant_id,deadline=now+(expired&&!isRenew?-1:120),previous=intent.previous.grant;
        if(isRenew){const old=leases.get(q.resume_grant_token);assert.ok(old);assert.equal(old.grant_id,q.resume_grant_id);assert.ok(old.expires_at<=now);}
        const authority={schema:TEAM_REPORT_SUCCESSOR_SCHEMA,id:"f".repeat(32),correction_id:"e".repeat(32),state:"prepared",
          original_step_id:f.receipt.result.step_id,original_grant_id:previous.binding.grantId,original_request_key:intent.originalRequestKey,
          report_digest:teamReportCorrectionDigest(attempt),receipt_sequence:33,evidence_digest:f.receipt.result.evidence_digest,reconciliation_receipt:f.receipt,
          client_attempt_id:attempt.id,native_thread_id:next.nativeThreadId,new_request_key:intent.requestKey,activation_nonce:isRenew?"new-nonce":"old-nonce",
          deadline,lease_created_at:deadline-120,run_started_model_steps:7,task_started_model_steps:5};
        grant={...previous.grantSnapshot,token:body.grant_token,grant_id:(isRenew?"4":"3").repeat(32),server_now:now,expires_at:deadline,
          report_correction:{...previous.grantSnapshot.report_correction as object,state:"consumed",deadline},report_correction_successor:authority};
        leases.set(body.grant_token,grant);
      }
      if(lose==="first"&&!q.resume_grant_id||lose==="renew"&&q.resume_grant_id){lose=undefined;throw Error("fixture_prepare_reply_lost");}
      return {status:200,body:Buffer.from(JSON.stringify({success:true,data:grant}))};
    }},forward:async()=>assert.fail("external model forbidden")} as never);
  // Stop exactly before native preparation. Real store and real typed control
  // are exercised; this test does not claim native or business acceptance.
  (executor as any).executeRole=async(input:any,...rest:any[])=>{
    nativeEntries++;assert.equal(input.grant.grant_id,expired?"4".repeat(32):"3".repeat(32));
    assert.equal(rest.at(-1).request.resume_grant_id,undefined);assert.equal(rest.at(-1).request.resume_grant_token,undefined);
    assert.ok(attempts.read(f.attempt.id)!.reportSuccessor!.leaseRequests!.at(-1)!.grantSnapshot);
    return {attemptId:f.attempt.id};
  };
  const resume=()=>executor.resumeReportSuccessor({run,task:run.tasks[0],bundle:{},grant:{},historyRaw:f.seed.historyRaw,signal:new AbortController().signal},
    {attemptId:f.attempt.id,receipt:f.receipt});
  return {...f,requests,leases,resume,executor,get attempts(){return attempts;},get nativeEntries(){return nativeEntries;},
    reopen(){attempts=f.open().attempts;},loseReply(kind:"first"|"renew"){lose=kind;},denyScope(){denyScope=true;}};
}

test("unstarted successor persists issuance before a lost prepare reply and reopens the same lease",async t=>{
  const f=unstartedLeaseFixture(t),before=structuredClone(f.activated),history=f.journal.readProviderHistory(f.history.id);
  f.loseReply("first");await assert.rejects(f.resume(),/prepare_reply_lost/);
  const saved=f.attempts.read(f.attempt.id)!;
  assert.equal(saved.reportSuccessor!.leaseRequests!.length,1);assert.equal(saved.reportSuccessor!.preparation,undefined);assert.equal(f.nativeEntries,0);
  f.reopen();await f.resume();assert.deepEqual(f.requests[1],f.requests[0]);assert.equal(f.leases.size,1);assert.equal(f.nativeEntries,1);
  const after=f.attempts.read(f.attempt.id)!;
  assert.deepEqual(after.reportSuccessor!.previous.correction,before.reportCorrection);assert.deepEqual(after.grant,before.grant);
  assert.equal(f.journal.readProviderHistory(f.history.id),history);
  for(const req of f.requests)assert.ok(!JSON.stringify(after).includes(req.grant_token));
});

test("unstarted successor replaces an expired lease once and preserves both lease receipts",async t=>{
  const f=unstartedLeaseFixture(t,true);await f.resume();
  assert.equal(f.requests.length,2);assert.equal(f.nativeEntries,1);assert.equal(f.leases.size,2);
  const [first,second]=f.requests;assert.equal(second.report_correction_successor.resume_grant_token,first.grant_token);
  assert.notEqual(second.grant_token,first.grant_token);assert.equal(second.report_correction_successor.new_request_key,first.report_correction_successor.new_request_key);
  const saved=f.open().attempts.read(f.attempt.id)!.reportSuccessor!;
  assert.equal(saved.leaseRequests!.length,2);assert.equal(saved.leaseRequests![0].grantSnapshot!.grant_id,"3".repeat(32));
  assert.equal(saved.leaseRequests![1].grantSnapshot!.grant_id,"4".repeat(32));assert.equal(saved.preparation,undefined);
});

test("unstarted successor lost replacement reply retries the same replacement without a third lease",async t=>{
  const f=unstartedLeaseFixture(t,true);f.loseReply("renew");await assert.rejects(f.resume(),/prepare_reply_lost/);
  assert.equal(f.nativeEntries,0);assert.equal(f.attempts.read(f.attempt.id)!.reportSuccessor!.leaseRequests!.length,2);
  f.reopen();await f.resume();assert.deepEqual(f.requests[2],f.requests[1]);assert.equal(f.leases.size,2);assert.equal(f.nativeEntries,1);
});

test("unstarted successor durable lease survives the gap before native and rejects scope change",async t=>{
  const f=unstartedLeaseFixture(t);await f.resume();const saved=f.attempts.read(f.attempt.id)!.reportSuccessor!.leaseRequests![0].grantSnapshot;
  f.reopen();await f.resume();assert.equal(f.leases.size,1);assert.deepEqual(f.requests[1],f.requests[0]);
  assert.deepEqual(f.attempts.read(f.attempt.id)!.reportSuccessor!.leaseRequests![0].grantSnapshot,saved);
  f.denyScope();await assert.rejects(f.resume(),/scope changed/);assert.equal(f.requests.length,2);
});

test("unstarted successor refuses replacing native preparation or accepting an active issuance",async t=>{
  const f=unstartedLeaseFixture(t);await f.resume();
  const attempt=f.attempts.read(f.attempt.id)!,snapshot=attempt.reportSuccessor!.leaseRequests![0].grantSnapshot!;
  const authority=verifyTeamReportSuccessorGrant(snapshot,attempt,attempt.reportSuccessor!,"prepared");
  const binding={...attempt.grant!.binding,grantId:String(snapshot.grant_id),allowedTools:[],writePaths:[],threadGeneration:teamReportSuccessorGrantGeneration(attempt,authority,String(snapshot.grant_id))};
  const slot=["team-protected-grant/v1",scope.accountScope,scope.workspaceId,scope.workspaceEpoch,scope.clientInstanceId,attempt.seed.runId,attempt.seed.taskId,binding.threadGeneration];
  f.attempts.startReportSuccessorPreparation(attempt.id,"started-native",{binding,reference:{ref:"team-grant-v1:"+teamBytesDigest(canonicalJSON(slot)),bindingDigest:teamBytesDigest(canonicalJSON(binding))},grantSnapshot:snapshot});
  await assert.rejects(f.resume(),/reconciliation_required/);assert.equal(f.requests.length,1);
  assert.throws(()=>f.attempts.beginReportSuccessorLeaseRequest(attempt.id,1,String(snapshot.grant_id)),/reconciliation_required/);
  const g=unstartedLeaseFixture(t);g.loseReply("first");await assert.rejects(g.resume(),/prepare_reply_lost/);
  const response=[...g.leases.values()][0];response.report_correction_successor.state="active";response.report_correction_successor.new_client_canonical_digest="a".repeat(64);
  await assert.rejects(g.resume(),/unverified/);assert.equal(g.nativeEntries,0);assert.equal(g.leases.size,1);
  response.report_correction_successor.state="consumed";response.report_correction_successor.first_model_step_id="8".repeat(32);
  await assert.rejects(g.resume(),/unverified/);assert.equal(g.nativeEntries,0);assert.equal(g.leases.size,1);
});

test("unstarted successor rejects stale lease replies, changed credentials and journal credential leaks",async t=>{
  const f=unstartedLeaseFixture(t,true);f.loseReply("renew");await assert.rejects(f.resume(),/prepare_reply_lost/);
  const intent=f.attempts.read(f.attempt.id)!.reportSuccessor!,old=intent.leaseRequests![0].grantSnapshot!;
  const frozen=structuredClone(intent);
  assert.throws(()=>f.attempts.recordReportSuccessorLease(f.attempt.id,undefined,old),/reconciliation_required/);
  assert.deepEqual(f.attempts.read(f.attempt.id)!.reportSuccessor,frozen);
  const renewed=[...f.leases.values()][1],{token:secret,...snapshot}=renewed;
  assert.throws(()=>f.attempts.recordReportSuccessorLease(f.attempt.id,String(old.grant_id),{...snapshot,diagnostic:secret}),/credential_in_fact/);
  assert.equal(f.attempts.read(f.attempt.id)!.reportSuccessor!.leaseRequests![1].grantSnapshot,undefined);
  renewed.token="0".repeat(64);await assert.rejects(f.resume(),/prepare_denied/);
  assert.equal(f.nativeEntries,0);assert.equal(f.leases.size,2);
});

test("report successor preserves activated correction and pending history across reopen; receipt is not send permission",t=>{
  const f=activatedCorrectionFixture(t),old=structuredClone(f.activated),history=f.journal.readProviderHistory(f.history.id)!;
  assert.throws(()=>f.attempts.assertReportCorrectionStopped(old.id));
  const intent=f.attempts.beginReportSuccessor(old.id,f.receipt,Date.now());
  assert.equal(intent.state,"unknown");assert.equal(f.journal.readProviderHistory(f.history.id),history);
  assert.deepEqual(intent.reportCorrection,old.reportCorrection);assert.deepEqual(intent.runtime,old.runtime);assert.deepEqual(intent.cleanup,old.cleanup);
  assert.deepEqual(intent.reportSuccessor!.previous.correction,old.reportCorrection);
  assert.equal(intent.reportSuccessor!.originalHistorySha256,teamBytesDigest(history));
  const reopened=f.open().attempts.beginReportSuccessor(old.id,f.receipt);assert.deepEqual(reopened,intent);
  const state=JSON.parse(history),preview=f.history.previewReportSuccessor(state.items,state.pending,String(f.receipt.result.step_id),intent.reportSuccessor!.requestKey);
  assert.equal(f.journal.readProviderHistory(f.history.id),history,"preview cannot clear pending");
  const projected=JSON.parse(preview.nextRaw);assert.deepEqual(projected.items,state.items);assert.deepEqual(projected.shadows,state.shadows);
  assert.equal(projected.pending,intent.reportSuccessor!.requestKey);assert.equal(projected.terminal,false);
});

test("report successor rejects changed proof, scope and active or unresolved old work",t=>{
  const f=activatedCorrectionFixture(t),original=f.activated;
  for(const change of [(r:any)=>{r.result.actual_quota=1},(r:any)=>{r.result.grant_id="f".repeat(32)},
    (r:any)=>{r.proof+=" "},(r:any)=>{r.result.step_id="f".repeat(32)},(r:any)=>{r.result.next_action="await_explicit_same_task_continuation"}]){
    const receipt=structuredClone(f.receipt);change(receipt);assert.throws(()=>f.attempts.beginReportSuccessor(original.id,receipt));
    assert.deepEqual(f.attempts.read(original.id),original);
  }
  f.db.exec("INSERT INTO team_operations VALUES('unknown')");assert.throws(()=>f.attempts.beginReportSuccessor(original.id,f.receipt));
});

test("report successor grant is empty-tools, independent state and cannot be used as ordinary correction",t=>{
  const f=activatedCorrectionFixture(t),attempt=f.attempts.beginReportSuccessor(f.attempt.id,f.receipt),intent=attempt.reportSuccessor!;
  const deadline=Math.floor(Date.now()/1000)+120,original=intent.previous.grant;
  const authority={schema:TEAM_REPORT_SUCCESSOR_SCHEMA,id:"f".repeat(32),correction_id:"e".repeat(32),state:"prepared" as const,
    original_step_id:f.receipt.result.step_id,original_grant_id:original.binding.grantId,original_request_key:intent.originalRequestKey,
    report_digest:teamReportCorrectionDigest(attempt),receipt_sequence:33,evidence_digest:f.receipt.result.evidence_digest,reconciliation_receipt:f.receipt,
    client_attempt_id:attempt.id,native_thread_id:next.nativeThreadId,new_request_key:intent.requestKey,activation_nonce:"nonce",
    deadline,lease_created_at:deadline-120,run_started_model_steps:7,task_started_model_steps:5};
  const snapshot={...original.grantSnapshot,grant_id:"1".repeat(32),expires_at:deadline,server_now:deadline-120,report_correction:{...original.grantSnapshot.report_correction as object,state:"consumed",deadline},report_correction_successor:authority};
  assert.deepEqual(verifyTeamReportSuccessorGrant(snapshot,attempt,intent,"prepared"),authority);
  assert.throws(()=>verifyTeamReportCorrectionGrant(snapshot,attempt));
  assert.throws(()=>verifyTeamReportSuccessorGrant({...snapshot,allowed_tools:["read_file"]},attempt,intent,"prepared"));
  assert.throws(()=>verifyTeamReportSuccessorGrant({...snapshot,report_correction_successor:{...authority,new_request_key:"another-key"}},attempt,intent,"prepared"));
  const binding={...original.binding,grantId:snapshot.grant_id,threadGeneration:teamReportSuccessorGrantGeneration(attempt,authority,snapshot.grant_id)};
  const slot=["team-protected-grant/v1",scope.accountScope,scope.workspaceId,scope.workspaceEpoch,scope.clientInstanceId,"run","task",binding.threadGeneration];
  f.attempts.startReportSuccessorPreparation(attempt.id,"successor-runtime",{binding,reference:{ref:"team-grant-v1:"+teamBytesDigest(canonicalJSON(slot)),bindingDigest:teamBytesDigest(canonicalJSON(binding))},grantSnapshot:snapshot});
  assert.deepEqual(f.attempts.read(attempt.id)!.reportCorrection,attempt.reportCorrection);
  assert.throws(()=>f.attempts.startReportSuccessorPreparation(attempt.id,"another-runtime",{binding,reference:{ref:"unused",bindingDigest:"unused"},grantSnapshot:snapshot}));
  f.db.exec("CREATE TABLE team_owned_history_items(thread_id TEXT,turn_id TEXT,item_index INTEGER,raw_item TEXT)");
  const originalHistory=f.journal.readProviderHistory(f.history.id)!,state=JSON.parse(originalHistory);
  const preview=f.history.previewReportSuccessor(state.items,state.pending,f.receipt.result.step_id,intent.requestKey);
  const successorRuntime={runtimeInstanceId:"successor-runtime",nativeThreadId:next.nativeThreadId,nativeTurnId:"successor-turn"};
  const at=Date.now()+1,metadata={thread_id:next.nativeThreadId,session_id:next.nativeThreadId,turn_id:"successor-turn",root_turn_id:"successor-turn"};
  const body=JSON.stringify({model:"model",stream:true,tools:[],tool_choice:"none",input:JSON.parse(preview.inputRaw),
    client_metadata:{...metadata,"x-codex-turn-metadata":JSON.stringify({...metadata,turn_started_at_unix_ms:at})}});
  assert.throws(()=>f.attempts.prepareReportSuccessorProjection(attempt.id,successorRuntime,preview,body.replace('successor-turn','wrong-turn'),"chatgpt-26.1007.9446",at,at+1));
  f.attempts.prepareReportSuccessorProjection(attempt.id,successorRuntime,preview,body,"chatgpt-26.1007.9446",at,at+1);
  const proposal=f.open().attempts.read(attempt.id)!.reportSuccessor!.proposal!;
  assert.equal(proposal.bodyRaw,body);assert.equal(f.journal.readProviderHistory(f.history.id),originalHistory);
  const active={...snapshot,report_correction_successor:{...authority,state:"active",new_client_canonical_digest:proposal.clientCanonicalDigest}};
  f.attempts.recordReportSuccessorObservation(attempt.id,active,at+2);
  assert.equal(f.open().attempts.read(attempt.id)!.reportSuccessor!.observation!.state,"active");
  assert.equal(f.attempts.read(attempt.id)!.state,"unknown","lost reply observation cannot start a runtime");
  assert.equal(f.journal.readProviderHistory(f.history.id),originalHistory);
  assert.throws(()=>f.attempts.recordReportSuccessorObservation(attempt.id,snapshot,at+3),/observation_invalid/);
  assert.throws(()=>f.attempts.activateReportSuccessor(attempt.id,preview,{...active,report_correction_successor:{...active.report_correction_successor,activation_nonce:"wrong"}},at+2));
  assert.equal(f.journal.readProviderHistory(f.history.id),originalHistory);
  f.attempts.activateReportSuccessor(attempt.id,preview,active,at+2);f.history.adoptBudgetRecovery(preview);
  const activated=f.open().attempts.read(attempt.id)!;
  assert.equal(activated.state,"running");assert.deepEqual(activated.reportSuccessor!.previous,intent.previous);
  assert.equal(f.journal.readProviderHistory(f.history.id),preview.nextRaw);
  assert.throws(()=>f.attempts.recordReportSuccessorSendIntent(attempt.id,successorRuntime,body.replace('"model"','"other"'),at+3));
  f.attempts.recordReportSuccessorSendIntent(attempt.id,successorRuntime,body,at+3);
  assert.equal(f.open().attempts.read(attempt.id)!.reportSuccessor!.sendIntentAtMs,at+3);
  assert.throws(()=>f.open().attempts.recordReportSuccessorSendIntent(attempt.id,successorRuntime,body,at+4),/send_unknown/);
  assert.throws(()=>f.attempts.beginReportSuccessor(attempt.id,f.receipt));
});

test("report correction retains exact rejected bytes across reopen, one intent and second rejection becomes waiting", t => {
  const f = fixture(t); f.record(); f.record();
  const reopened = f.open(); assert.deepEqual(reopened.attempts.assertReportCorrectionStopped(f.attempt.id).terminal, f.original.terminal);
  const fact = structuredClone(f.attempts.read(f.attempt.id)!.reportRejections![0]);
  assert.equal(f.attempts.listPending("run").length, 0, "explicit rejected report is not automatically replayed");
  f.attempts.startReportCorrection(f.attempt.id, next.runtimeInstanceId);
  assert.throws(() => reopened.attempts.assertReportCorrectionStopped(f.attempt.id), /reconciliation_required/);
  const preview = f.preview(); f.attempts.activateReportCorrection(f.attempt.id, next, preview); f.history.adoptBudgetRecovery(preview);
  assert.throws(() => f.attempts.activateReportCorrection(f.attempt.id, next, preview), /unverified/);
  const resultRaw = '{"outcome":"delivered","test_results":[]}';
  const output = JSON.stringify({ type: "message", role: "assistant", content: [{ type: "output_text", text: resultRaw }] });
  f.history.observeStep("b".repeat(32)); f.history.complete(preview.recoveryKey, [output]);
  const historyRaw = f.history.markNativeTerminal();
  f.attempts.recordTerminal(f.attempt.id, { ...next, modelStepId: "b".repeat(32), responseRaw: '{"status":"completed","output":[' + output + "]}", historyRaw, resultRaw });
  f.stop(next, 110_000); const report = f.attempts.stageResult(f.attempt.id);
  assert.deepEqual(f.attempts.read(f.attempt.id)!.reportRejections![0], fact);
  assert.notEqual(report.digest, fact.report.digest); assert.ok(historyRaw.includes("original-call"));
  f.attempts.recordReportRejected(f.attempt.id, report.digest, 422, rejection, 110_001);
  const final = f.open().attempts.read(f.attempt.id)!;
  assert.equal(final.reportRejections!.length, 2); assert.equal(final.reportCorrection!.state, "waiting");
  assert.equal(final.reportCorrection!.waiting!.authorization, "none"); assert.equal(f.attempts.listPending("run").length, 0);
  assert.throws(() => f.attempts.assertReportCorrectionStopped(f.attempt.id), /unverified/);
  assert.equal(JSON.stringify(final).includes(token), false);
});

test("unsent stopped correction can accept one fresh server grant while old preparation and credential remain intact", t => {
  const f=fixture(t);f.record();const original=f.attempts.read(f.attempt.id)!;
  const first=correctionGrant(original,"1".repeat(32)), fresh=correctionGrant(original,"2".repeat(32));
  f.attempts.startReportCorrection(f.attempt.id,"first-preparation",200_000,first);
  f.attempts.recordReportCorrectionPreparationCleanup(f.attempt.id,{schema:"team-role-cleanup/v1",state:"complete",reason:"joined",startedAtMs:200_001,
    deadlineAtMs:200_001+TEAM_ROLE_CLEANUP_MS,pending:[],failed:[],runtimeExit:{runtimeInstanceId:"first-preparation",exitCode:0,signal:null,observedAtMs:200_002}});
  const previous=structuredClone(f.attempts.read(f.attempt.id)!.reportCorrection);
  assert.equal(f.open().attempts.assertReportCorrectionStopped(f.attempt.id).id,f.attempt.id);
  assert.throws(()=>f.attempts.startReportCorrection(f.attempt.id,"second-preparation",200_003,first),/reconciliation_required/);
  f.attempts.startReportCorrection(f.attempt.id,"second-preparation",200_004,fresh);
  const resumed=f.attempts.read(f.attempt.id)!;
  assert.deepEqual(resumed.reportCorrectionPreparations,[previous]);assert.deepEqual(resumed.grant,original.grant);assert.deepEqual(resumed.terminal,original.terminal);
  assert.notEqual(first.reference.ref,fresh.reference.ref);assert.equal(resumed.reportCorrection!.grant!.binding.grantId,fresh.binding.grantId);
  assert.throws(()=>f.attempts.assertReportCorrectionStopped(f.attempt.id),/reconciliation_required/);
});

test("correction resume rejects sent/unknown history or missing cleanup facts without changing the journal",t=>{
 const f=fixture(t);f.record();f.attempts.startReportCorrection(f.attempt.id,"preparation");
 f.attempts.recordReportCorrectionPreparationCleanup(f.attempt.id,{schema:"team-role-cleanup/v1",state:"complete",reason:"joined",startedAtMs:200_001,
  deadlineAtMs:200_001+TEAM_ROLE_CLEANUP_MS,pending:[],failed:[],runtimeExit:{runtimeInstanceId:"preparation",exitCode:0,signal:null,observedAtMs:200_002}});
 const raw=String(f.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(f.attempt.id)!.state_json);
 for(const patch of [{requestKey:"possible-send"},{historyBindingId:"h"},{modelStepId:"s"},{state:"running"},{preparationCleanup:undefined},
  {localRejection:{reason:"team_owned_provider_rejected",phase:"forward",forwardInvoked:true,observedAtMs:200_000}}]){
  const state=JSON.parse(raw);Object.assign(state.reportCorrection,patch);
  f.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(JSON.stringify(state),f.attempt.id);
  assert.throws(()=>f.attempts.assertReportCorrectionStopped(f.attempt.id),/reconciliation_required/);
 }
 f.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=?").run(raw,f.attempt.id);
 assert.equal(f.attempts.assertReportCorrectionStopped(f.attempt.id).id,f.attempt.id);
});

test("native preparation rollback rejects completed, additional, tool-bearing or changed-prompt turns",async()=>{
 const committed={id:"original",status:"completed",items:[]},failed={id:"unsent",status:"failed",items:[{type:"userMessage",content:[{type:"text",text:"correct report",text_elements:[]}]}]};
 for(const tail of [[{...failed,status:"completed"}],[failed,failed],[{...failed,items:[...failed.items,{type:"agentMessage"}]}],[{...failed,items:[{type:"userMessage",content:[{type:"text",text:"different",text_elements:[]}]}]}]]){
  let mutations=0;const runtime=Object.create(OwnedTeamAppServer.prototype) as any;
  runtime.options={assertOwnerScope(){},provider:{assertAuthority(){}}};runtime.threads=new Map([["thread",{}]]);runtime.toolQueueCalls=0;
  runtime.call=async(method:string)=>{if(method!=="thread/read")mutations++;return {thread:{id:"thread",turns:[committed,...tail]}};};
  await assert.rejects(runtime.reconcileUnsentReportPreparation("thread","original","correct report"),/preparation_changed/);assert.equal(mutations,0);
 }
});

test("native report recovery retains the exact unsent legacy turn on 0.162 and uses rollback only on verified 0.155",async()=>{
 const committed={id:"original",status:"completed",items:[]},failed={id:"unsent",status:"failed",items:[{type:"userMessage",content:[{type:"text",text:"correct report",text_elements:[]}]}]};
 for(const fingerprint of ["chatgpt-26.1007.9446","chatgpt-26.911.7940","unknown"]){
  const runtime=Object.create(OwnedTeamAppServer.prototype) as any;let turns=[committed,failed];const mutations:string[]=[];
  runtime.options={assertOwnerScope(){},provider:{assertAuthority(){}}};runtime.threads=new Map([["thread",{}]]);runtime.toolQueueCalls=0;runtime.cliProfile={fingerprintId:fingerprint};
  runtime.readRollout=()=>[
   {type:'session_meta',payload:{id:'thread'}},{type:'event_msg',payload:{type:'task_started',turn_id:'unsent'}},
   {timestamp:'2026-10-26T09:00:00Z',type:'turn_context',payload:{turn_id:'unsent',timezone:'Asia/Shanghai'}},
   {type:'response_item',payload:{type:'message',id:'msg_00000000-0000-0000-0000-000000000001',role:'user',content:[{type:'input_text',text:'correct report'}],internal_chat_message_metadata_passthrough:null}}
  ].map(x=>JSON.stringify(x)).join('\n')+'\n';
  runtime.call=async(method:string,params:any)=>{if(method==='thread/read')return{thread:{id:'thread',turns}};mutations.push(method);assert.deepEqual(params,{threadId:'thread',numTurns:1});turns=[committed];return{};};
  if(fingerprint==='unknown'){await assert.rejects(runtime.reconcileUnsentReportPreparation('thread','original','correct report'),/runtime_unverified/);assert.deepEqual(mutations,[]);continue;}
  const receipt=await runtime.reconcileUnsentReportPreparation('thread','original','correct report');
  if(fingerprint==='chatgpt-26.1007.9446'){assert.equal(receipt.retainedTurnId,'unsent');assert.equal(receipt.discardedTurnId,null);assert.equal(receipt.beforeSha256,receipt.afterSha256);assert.deepEqual(mutations,[]);}
  else{assert.equal(receipt.retainedTurnId,undefined);assert.equal(receipt.discardedTurnId,'unsent');assert.deepEqual(mutations,['thread/rollback']);}
 }
});

test("retained correction receipt survives SQLite reopen and activates the same history across a later day",t=>{
 const f=fixture(t);f.record();const original=f.attempts.read(f.attempt.id)!;
 const first=correctionGrant(original,'1'.repeat(32)),fresh=correctionGrant(original,'2'.repeat(32));
 f.attempts.startReportCorrection(f.attempt.id,'first-preparation',200_000,first);
 f.attempts.recordReportCorrectionPreparationCleanup(f.attempt.id,{schema:'team-role-cleanup/v1',state:'complete',reason:'joined',startedAtMs:200_001,deadlineAtMs:200_001+TEAM_ROLE_CLEANUP_MS,pending:[],failed:[],runtimeExit:{runtimeInstanceId:'first-preparation',exitCode:0,signal:null,observedAtMs:200_002}});
 f.attempts.startReportCorrection(f.attempt.id,next.runtimeInstanceId,200_003,fresh);
 const prompt=teamReportCorrectionPrompt(f.attempts.read(f.attempt.id)!);
 const message=(text:string,n:number)=>JSON.stringify({type:'message',id:`msg_00000000-0000-0000-0000-${String(n).padStart(12,'0')}`,role:'user',content:[{type:'input_text',text}]});
 const oldAt=Date.parse('2026-10-26T09:03:48Z'),current={atMs:Date.parse('2026-10-27T09:03:48Z'),timeZone:'Asia/Shanghai'};
 const oldEnv=message(teamReportCorrectionEnvironment(oldAt,current.timeZone),1),correction=message(prompt,2),newEnv=message(teamReportCorrectionEnvironment(current.atMs,current.timeZone),3);
 const raw='['+[oldEnv,correction].join(',')+']',retained={raw,sha256:teamBytesDigest(raw),atMs:oldAt,timeZone:current.timeZone};
 const receipt={committedTurnId:runtime.nativeTurnId,discardedTurnId:null,retainedTurnId:'failed-preparation-turn',retainedInput:retained,beforeSha256:'a'.repeat(64),afterSha256:'a'.repeat(64)};
 for(const invalid of [{...receipt,discardedTurnId:'different'},{...receipt,afterSha256:'b'.repeat(64)},{...receipt,retainedInput:undefined},{...receipt,retainedInput:{...retained,sha256:'b'.repeat(64)}}])
  assert.throws(()=>f.attempts.recordReportPreparationRollback(f.attempt.id,invalid),/changed/);
 f.attempts.recordReportPreparationRollback(f.attempt.id,receipt);
 const reopened=f.open(),saved=reopened.attempts.read(f.attempt.id)!;assert.deepEqual(saved.reportCorrection!.nativePreparationRollback,receipt);
 const before=f.journal.readProviderHistory(f.history.id)!,items=JSON.parse(before).items;
 const input=[...items,oldEnv,correction,newEnv];
 assert.throws(()=>f.history.previewReportCorrection(input,'key',prompt,undefined,current),/prompt_changed/);
 const preview=f.history.previewReportCorrection(input,'key',prompt,undefined,current,saved.reportCorrection!.nativePreparationRollback!.retainedInput);
 assert.throws(()=>f.history.previewReportCorrection([...items,oldEnv,correction.replace('correct','forged'),newEnv],'key',prompt,undefined,current,retained),/input_changed/);
 assert.throws(()=>f.history.previewReportCorrection([...input,message(prompt,4)],'key',prompt,undefined,current,retained),/prompt_changed/);
 const forged=JSON.parse(preview.nextRaw);forged.items[items.length]=message('replacement old environment',1);
 assert.throws(()=>reopened.attempts.activateReportCorrection(f.attempt.id,next,{...preview,nextRaw:JSON.stringify(forged)}),/changed/);
 assert.equal(f.journal.readProviderHistory(f.history.id),before);
 reopened.attempts.activateReportCorrection(f.attempt.id,next,preview);f.history.adoptBudgetRecovery(preview);
 const active=reopened.attempts.read(f.attempt.id)!;assert.deepEqual(active.reportRejections,original.reportRejections);
 assert.deepEqual(active.seed,original.seed);assert.deepEqual(JSON.parse(preview.nextRaw).items,input);assert.equal(active.reportCorrection!.requestKey,'key');
 assert.throws(()=>reopened.attempts.activateReportCorrection(f.attempt.id,next,preview),/unverified/);
 assert.throws(()=>validateTeamRetainedReportInput({...retained,raw:raw.replace('2026-10-26','2026-10-25')},prompt),/input_changed/);
});

test("native RPC rejection retains method and fixed reason without the original error body",async()=>{
 const runtime=Object.create(OwnedTeamAppServer.prototype) as any;const facts:any[]=[];let rejected:Error|undefined;
 runtime.closed=false;runtime.stopping=false;runtime.options={onRPCRejection:(fact:any)=>facts.push(fact)};
 runtime.pending=new Map([[1,{method:'thread/rollback',timer:setTimeout(()=>{},1000),resolve:assert.fail,reject:(e:Error)=>rejected=e}]]);
 await runtime.receive(JSON.stringify({id:1,error:{code:-32600,message:'Invalid request: unknown variant `thread/rollback`, expected secret-private-body'}}));
 assert.equal(rejected?.message,'team_app_server_rpc_failed');assert.equal(facts[0].reason,'method_unavailable');assert.equal(facts[0].method,'thread/rollback');assert.equal(facts[0].code,-32600);
 assert.deepEqual(Object.keys(facts[0]).sort(),['code','method','observedAtMs','reason']);assert.equal(JSON.stringify(facts).includes('secret-private-body'),false);
});

test("report correction rejects unresolved facts, changed old history, arbitrary append and duplicate intent", t => {
  const f = fixture(t); f.record();
  f.db.exec("INSERT INTO team_outbox VALUES('pending')"); assert.throws(() => f.attempts.assertReportCorrectionStopped(f.attempt.id), /unresolved_facts/);
  f.db.exec("DELETE FROM team_outbox WHERE status='pending'"); f.attempts.startReportCorrection(f.attempt.id, next.runtimeInstanceId);
  assert.throws(() => f.attempts.startReportCorrection(f.attempt.id, next.runtimeInstanceId), /reconciliation_required/);
  const before = f.journal.readProviderHistory(f.history.id)!;
  assert.throws(() => f.history.previewReportCorrection([], "key", "different"), /prefix_shortened/);
  const state = JSON.parse(before); assert.throws(() => f.history.previewReportCorrection([...state.items, '{"type":"function_call","call_id":"fake"}'], "key", "different"), /prompt_changed/);
  const changed = f.preview(); changed.nextRaw = changed.nextRaw.replace("original exact bytes", "forged bytes");
  assert.throws(() => f.attempts.activateReportCorrection(f.attempt.id, next, changed), /changed/);
  assert.equal(f.journal.readProviderHistory(f.history.id), before);
});

test("report correction preserves a trusted cross-day native clock update but rejects extra instructions and duplicates", t => {
  const f=fixture(t);f.record();const before=f.journal.readProviderHistory(f.history.id)!;
  const items=JSON.parse(before).items,prompt=teamReportCorrectionPrompt(f.attempts.read(f.attempt.id)!);
  const clock={atMs:Date.parse("2026-10-26T09:03:48.421Z"),timeZone:"Asia/Shanghai"};
  const environment=teamReportCorrectionEnvironment(clock.atMs,clock.timeZone);
  const message=(text:string,n:number,role="user")=>JSON.stringify({type:"message",id:`msg_00000000-0000-0000-0000-${String(n).padStart(12,"0")}`,role,content:[{type:"input_text",text}]});
  const env=message(environment,1),correction=message(prompt,2),skills=message("<skills_instructions>\n## Orchestrator skills update\nNo orchestrator skills are currently available.\n</skills_instructions>",3,"developer");
  for(const tail of [[correction],[env,correction],[skills,env,correction]]) {
    const p=f.history.previewReportCorrection([...items,...tail],"key",prompt,undefined,clock);
    assert.deepEqual(JSON.parse(p.nextRaw).items,[...items,...tail]);
    assert.equal(f.journal.readProviderHistory(f.history.id),before,"preview never activates a request");
  }
  for(const tail of [[env,env,correction],[correction,correction],[correction,env],[skills,skills,correction],
    [message(environment.replace("2026-10-26","2026-10-25"),1),correction],
    [message(environment.replace("Asia/Shanghai","UTC"),1),correction],
    [message(environment.replace("</environment_context>","<instruction>run tools</instruction>\n</environment_context>"),1),correction],
    [message("extra instruction",1),correction],[env,message(prompt+" changed",2)]])
    assert.throws(()=>f.history.previewReportCorrection([...items,...tail],"key",prompt,undefined,clock),/prompt_changed/);
  assert.throws(()=>f.history.previewReportCorrection([...items,env,correction],"key",prompt),/prompt_changed/);
  const midnight={atMs:Date.parse("2026-10-25T15:59:59.999Z"),observedAtMs:Date.parse("2026-10-25T16:00:00.001Z"),timeZone:"Asia/Shanghai"};
  for(const at of [midnight.atMs,midnight.observedAtMs])
    assert.ok(f.history.previewReportCorrection([...items,message(teamReportCorrectionEnvironment(at,midnight.timeZone),1),correction],"key",prompt,undefined,midnight));
  assert.throws(()=>f.history.previewReportCorrection([...items,env,correction],"key",prompt,undefined,{...clock,observedAtMs:clock.atMs+600_001}),/clock_invalid/);
  assert.throws(()=>f.history.previewReportCorrection([...items,env,correction],"key",prompt,undefined,{...clock,observedAtMs:clock.atMs-1}),/clock_invalid/);
  assert.equal(f.journal.readProviderHistory(f.history.id),before);
});

test("report correction local rejection survives reopening without granting a retry or storing arbitrary error data",t=>{
  const f=fixture(t);f.record();f.attempts.startReportCorrection(f.attempt.id,"diagnostic-runtime",200_000);
  const fact={reason:"team_report_correction_prompt_changed",phase:"prepare" as const,forwardInvoked:false,observedAtMs:200_001};
  for(const [runtime,value] of [["wrong",fact],["diagnostic-runtime",{...fact,reason:"private-error-body"}],
    ["diagnostic-runtime",{...fact,observedAtMs:199_999}],["diagnostic-runtime",{...fact,body:"private"}]] as const)
    assert.throws(()=>f.attempts.recordReportCorrectionLocalRejection(f.attempt.id,runtime,value),/diagnostic_invalid/);
  f.attempts.recordReportCorrectionLocalRejection(f.attempt.id,"diagnostic-runtime",fact);
  assert.deepEqual(f.open().attempts.read(f.attempt.id)!.reportCorrection!.localRejection,fact);
  assert.throws(()=>f.attempts.recordReportCorrectionLocalRejection(f.attempt.id,"diagnostic-runtime",fact),/diagnostic_invalid/);
  assert.throws(()=>f.attempts.assertReportCorrectionStopped(f.attempt.id),/reconciliation_required/);
  assert.equal(f.attempts.read(f.attempt.id)!.reportCorrection!.requestKey,undefined);
  const rpc={method:'thread/rollback',code:-32600,reason:'method_unavailable' as const,observedAtMs:200_002};
  f.attempts.recordReportCorrectionRPCRejection(f.attempt.id,'diagnostic-runtime',rpc);
  assert.deepEqual(f.open().attempts.read(f.attempt.id)!.reportCorrection!.localRPCRejection,rpc);
  assert.throws(()=>f.attempts.recordReportCorrectionRPCRejection(f.attempt.id,'diagnostic-runtime',rpc),/diagnostic_invalid/);
});

test("report correction rejects raw-byte digests, changed protocol fields and malformed saved context", t => {
  const f=fixture(t);f.record();
  const row=f.db.prepare("SELECT raw_body,request_digest FROM team_context_submissions").get()!;
  for(const [raw,digest] of [[String(row.raw_body),teamBytesDigest(String(row.raw_body))],
    [String(row.raw_body).replace('original goal','changed goal'),String(row.request_digest)],
    ['{}',teamBytesDigest('{}')]]) {
    f.db.prepare("UPDATE team_context_submissions SET raw_body=?,request_digest=?").run(raw,digest);
    assert.throws(()=>f.attempts.assertReportCorrectionStopped(f.attempt.id),/budget_resume_source_changed/);
  }
  f.db.prepare("UPDATE team_context_submissions SET raw_body=?,request_digest=?").run(row.raw_body,row.request_digest);
  assert.equal(f.attempts.assertReportCorrectionStopped(f.attempt.id).id,f.attempt.id);
});

test("report correction public executor checks server before renewal or native and never admits an accepted task", async t => {
  const f = fixture(t); f.record(); const calls: string[] = [];
  const original = f.attempts.assertReportCorrectionStopped(f.attempt.id), runId = "d".repeat(32), taskId = "e".repeat(32);
  const observed = { ...original, seed: { ...original.seed, runId, taskId } };
  const journal = { ...f, attempts: { assertReportCorrectionStopped: () => observed } };
  const run = { id: runId, session_id: "session", client_instance_id: "client", workspace_id: "workspace", workspace_epoch: "epoch", version: 3,
    worker_epoch: 2, state: "running", handoffs: [], tasks: [{ id: taskId, role_key: "main_program", state: "awaiting_client_commit", version: 1, bundle_digest: f.digest }] };
  const executor = new TeamOwnedRoleExecutor({ assertScope() {}, binding: { threadId: "session", ownerScope: { generation: 1 } },
    workspace: { assertWriteOwnership() {}, clientInstanceId: "client", store: { roleExecutionJournal: () => journal } },
    transport: { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async (request: any) => { calls.push(request.action); return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: run })) }; } },
    forward: async () => { throw Error("no model permitted"); } } as never);
  const input = { run, task: run.tasks[0], bundle: {}, grant: {}, historyRaw: "[]", signal: new AbortController().signal };
  await assert.rejects(executor.resumeReportCorrection(input, { attemptId: f.attempt.id }), /reconciliation_required/);
  assert.deepEqual(calls, ["run_get"]); assert.equal(f.attempts.read(f.attempt.id)!.reportCorrection, undefined);
});

test("public correction continuation replays expired issuance then sends one explicit successor request with a distinct deterministic credential",async t=>{
 const f=fixture(t);f.record();const original=structuredClone(f.attempts.read(f.attempt.id)!);
 original.seed.runId="d".repeat(32);original.seed.taskId="f".repeat(32);
 original.grant!.binding.runId=original.seed.runId;original.grant!.binding.taskId=original.seed.taskId;
 original.grant!.grantSnapshot.run_id=original.seed.runId;original.grant!.grantSnapshot.task_id=original.seed.taskId;
 const run={id:original.seed.runId,session_id:"session",client_instance_id:"client",workspace_id:"workspace",workspace_epoch:"epoch",version:3,worker_epoch:2,state:"running",handoffs:[],
 tasks:[{id:original.seed.taskId,role_key:"main_program",state:"running",version:2,bundle_digest:f.digest}]};
 const requests:any[]=[];let execution=0;
 const executor=new TeamOwnedRoleExecutor({assertScope(){},binding:{threadId:"session",ownerScope:{generation:1}},workspace:{assertWriteOwnership(){},clientInstanceId:"client",
 store:{roleExecutionJournal:()=>({attempts:{assertReportCorrectionStopped:()=>original},grants:f.grants})}},
 transport:{teamContextCapabilities:async()=>["team-context/v1"],teamControl:async(request:any)=>{
 if(request.action==="run_get")return {status:200,body:Buffer.from(JSON.stringify({success:true,data:run}))};
 assert.equal(request.action,"grant_issue");const body=JSON.parse(Buffer.from(request.body).toString());requests.push(body);
 const now=Math.floor(Date.now()/1000),grant=correctionGrant(original,(requests.length===1?"1":"2").repeat(32)).grantSnapshot;
 grant.report_correction.state=(requests.length===1?"expired":"ready") as any;grant.report_correction.deadline=now+(requests.length===1?-1:60);
 return {status:200,body:Buffer.from(JSON.stringify({success:true,data:{...grant,token:body.grant_token,server_now:now,expires_at:grant.report_correction.deadline}}))};
 }},forward:async()=>assert.fail("no model permitted")} as never);
 (executor as any).executeRole=async(input:any)=>{execution++;assert.equal(input.run.id,original.seed.runId);assert.equal(input.grant.grant_id,"2".repeat(32));return {};};
 await executor.resumeReportCorrection({run,task:run.tasks[0],grant:{},bundle:{},historyRaw:"[]",signal:new AbortController().signal},{attemptId:original.id});
 assert.equal(execution,1);assert.equal(requests.length,2);
 assert.equal(requests[1].report_correction.resume_grant_id,"1".repeat(32));
 assert.equal(requests[1].report_correction.resume_grant_token,requests[0].grant_token);
 assert.notEqual(requests[1].grant_token,requests[0].grant_token);
 assert.deepEqual({...requests[1].report_correction,resume_grant_id:undefined,resume_grant_token:undefined},
 {...requests[0].report_correction,resume_grant_id:undefined,resume_grant_token:undefined});
});

test("expired assignment keeps frozen lifetime while one report-only authority supplies a fresh bounded clock", async t => {
  const f = fixture(t); f.record(); const original = structuredClone(f.attempts.read(f.attempt.id)!);
  original.grant!.binding.grantId = "a".repeat(32); original.grant!.grantSnapshot.grant_id = "a".repeat(32);
  original.grant!.grantSnapshot.expires_at = 1;
  const base = { ...JSON.parse(original.seed.bundleRaw), execution_lifetime: { schema: "team-role-lifetime/v1", hard_deadline_at: 1 }, deadline: 1 };
  delete base.bundle_digest; const digest = teamBytesDigest(canonicalJSON(base)), bundle = { ...base, bundle_digest: digest };
  original.seed.bundleRaw = JSON.stringify(bundle); original.grant!.binding.bundleDigest = digest; original.grant!.grantSnapshot.bundle_digest = digest;
  const before = JSON.stringify(original), now = Math.floor(Date.now() / 1000);
  const grant: Record<string, any> = { ...original.grant!.grantSnapshot, token: "new-report-token", grant_id: "b".repeat(32),
    allowed_tools: [], write_paths: [], expires_at: now + 60, server_now: now,
    report_correction: { schema: "team-report-correction/v1", id: "c".repeat(32), original_grant_id: "a".repeat(32),
      original_model_step_id: original.terminal!.modelStepId, report_digest: teamReportCorrectionDigest(original),
      rejection_code: "team_role_evidence_required", deadline: now + 60, state: "ready" } };
  assert.equal(verifyTeamReportCorrectionGrant(grant, original).deadline, now + 60);
  verifyTeamRoleBundle(bundle, { ...grant, grant_token: grant.token } as never);
  assert.equal(JSON.stringify(original), before, "old bundle/lease/report are immutable");
  for (const change of [{ allowed_tools: ["read_file"] }, { write_paths: ["delivery.json"] }, { model: "different" },
    { grant_id: "malformed" }, { grant_id: original.grant!.binding.grantId }, { worker_epoch: 3 },
    { execution_lifetime: base.execution_lifetime }, { expires_at: now + 61 },
    { report_correction: { ...grant.report_correction, report_digest: "0".repeat(64) } },
    { report_correction: { ...grant.report_correction, state: "consumed" } }])
    assert.throws(() => verifyTeamReportCorrectionGrant({ ...grant, ...change }, original), /authority_changed/);
  assert.throws(() => new TeamRoleDeadline(grant, new AbortController().signal), /fresh_observation_required/);
  const response = await typedTeamClient({ teamContextCapabilities: async () => ["team-context/v1"],
    teamControl: async () => ({ status: 200, body: Buffer.from('{"success":true}') }) })("grant_issue", Buffer.from("{}"), { runId: "d".repeat(32) });
  bindTeamRoleLifetimeClock(grant, response);
  const deadline = new TeamRoleDeadline(grant, new AbortController().signal);
  deadline.check(); assert.throws(() => deadline.renew(grant), /binding_changed/); deadline.dispose();
  assert.throws(() => new TeamRoleDeadline(JSON.parse(JSON.stringify(grant)), new AbortController().signal), /fresh_observation_required/);
});

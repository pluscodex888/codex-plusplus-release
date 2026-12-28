import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { isAbsolute, join, relative, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { resolvePhysicalWorkspace, teamContextPaths, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamControlTransport } from "../src/team/team-control-protocol";

const worker=process.env.TEAM_TASK_FILE_WORKER_EXECUTABLE
  ? resolve(process.env.TEAM_TASK_FILE_WORKER_EXECUTABLE) : "D:\\team-scratch\\team-image-self-worker-20261002\\self-worker.exe";
const executable=process.env.TEAM_TASK_FILE_OWNED_EXECUTABLE
  ? resolve(process.env.TEAM_TASK_FILE_OWNED_EXECUTABLE) : "D:\\test\\9117940\\app\\resources\\codexpp-codex-original.exe";
for (const [path, provided, expected] of [[worker, process.env.TEAM_TASK_FILE_WORKER_EXECUTABLE, process.env.TEAM_TASK_FILE_WORKER_EXECUTABLE_SHA256],
  [executable, process.env.TEAM_TASK_FILE_OWNED_EXECUTABLE, process.env.TEAM_TASK_FILE_OWNED_EXECUTABLE_SHA256]] as const) {
  if (provided) { assert.match(expected ?? "", /^[a-f0-9]{64}$/); assert.equal(teamBytesDigest(readFileSync(path)), expected); }
}
const fixturePath=(name:string)=>resolve("packages/runtime/test/fixtures/team-task-file-v1",name);
const golden=(name:string)=>JSON.parse(readFileSync(fixturePath(name+".json"),"utf8"));
function fixture(t:TestContext){
  const temp=resolve(process.env.TEMP??"");assert.match(temp,/^D:\\team-scratch\\/i);
  const root=mkdtempSync(join(temp,"task-role-")),project=join(root,"project");mkdirSync(join(project,"verification"),{recursive:true});
  const p=golden("policy"),b=golden("binding"),accountScope="a".repeat(64);
  writeFileSync(join(project,p.spec.path),p.spec.body);writeFileSync(join(project,"README.md"),readFileSync(fixturePath("README-input.txt")));
  const physical=resolvePhysicalWorkspace(project);let handoff:string|null=null;
  const registryOptions={localAppData:root,accountScope,openDatabase:(path:string)=>new DatabaseSync(path) as unknown as TeamSqliteDatabase,
    createFile:()=>({externalWriterCASVerified:false,read:()=>handoff,compareAndReplace:()=>"unknown",inspectCommit:()=>"durably_applied",
      createIfAbsent:(_id:string,raw:string)=>{if(handoff!==null)return"conflict";handoff=raw;return"applied";}})};
  let registry=new TeamPublicWorkspaceRegistry(registryOptions as ConstructorParameters<typeof TeamPublicWorkspaceRegistry>[0]);
  const workspace=registry.open(physical,"file-execution",()=>{}),reg=workspace.store.registration;
  p.workspace_epoch=b.workspace_epoch=reg.workspaceEpoch;b.workspace_id=reg.workspaceId;b.client_instance_id=workspace.clientInstanceId;
  const body=JSON.stringify(p),digest=teamBytesDigest(body),content={ready:true,project_id:b.project_id,run_id:p.run_id,task_id:p.task_id,workspace_epoch:p.workspace_epoch,
    input_snapshot_id:p.input_snapshot_id,input_digest:"a".repeat(64),acceptance_ids:p.reviewer_coverage.map((v:any)=>v.acceptance_id),allowed_tools:["verify_task_files"],
    role_snapshot:{role_key:"reviewer",effective_model:"gpt-6.1-sol",reasoning_effort:"high"},review_targets:[p.target],inputs:[
      {key:"task_file_policy_"+teamBytesDigest(p.target.task_id+"\0"+p.spec_origin.input_ref),source:p.spec_origin.input_ref,version:digest,digest,state:"loaded",body}]};
  const bundle={...content,bundle_digest:teamBytesDigest(canonicalJSON(content))};b.policy_digest=digest;b.bundle_digest=bundle.bundle_digest;
  const args={spec_path:p.spec.path,spec_sha256:p.spec.sha256,policy_digest:digest,submission_id:p.target.submission_id};
  const capability=teamBytesDigest("file-factory-capability"),binding={ownerScope:{accountScope,generation:1},physical,threadId:"public-thread"} as PublicTeamBinding;
  const grant={run_id:b.run_id,task_id:b.task_id,grant_id:b.grant_id,token:"synthetic-local",client_instance_id:workspace.clientInstanceId,
    model:"gpt-6.1-sol",reasoning_effort:"high",bundle_digest:bundle.bundle_digest,workspace_id:reg.workspaceId,workspace_epoch:reg.workspaceEpoch,
    capabilities_digest:capability,worker_epoch:1,run_version:1,expires_at:Math.floor(Date.now()/1000)+120,allowed_tools:["verify_task_files"],write_paths:[]};
  // The private runtime is retained for recovery diagnosis under the no-cleanup instruction.
  t.after(()=>{registry.close();assert.ok(resolve(root).startsWith(temp+"\\"));});
  return{root,project,physical,workspace,bundle,grant,binding,capability,b,args,get registry(){return registry;},
    reopen(){registry.close();registry=new TeamPublicWorkspaceRegistry(registryOptions as ConstructorParameters<typeof TeamPublicWorkspaceRegistry>[0]);}};
}

function sse(item: any): string {
  return [{ type: "response.created", response: { id: "r", status: "in_progress", output: [] } },
    { type: "response.output_item.added", output_index: 0, item }, { type: "response.output_item.done", output_index: 0, item },
    { type: "response.completed", response: { id: "r", status: "completed", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }]
    .map(value => `event: ${value.type}\ndata: ${JSON.stringify(value)}\n\n`).join("");
}

for (const scenario of ["admission-cold", "result-cold", "result-active", "result-cold-new-generation"] as const) test("actual factory " + scenario + " recovery only reconciles the original fixed-file tool and preserves an uncertain role", { timeout: 25000 }, async t => {
  const proof: Record<string, any> = { schema: "team-local-task-file-role-recovery/v1", scenario, passed: false,
    modelSource: "scripted local response", productionWrites: 0, externalPaidCalls: 0 };
  const outputRoot=process.env.TEAM_LOCAL_RECOVERY_EVIDENCE_ROOT;
  if (outputRoot) {
    const absolute=resolve(outputRoot), within=relative(resolve("maintenance"),absolute);
    assert.ok(within && within !== ".." && !within.startsWith("..\\") && !isAbsolute(within));
    mkdirSync(absolute,{recursive:true});const output=join(absolute,scenario+".json");assert.equal(existsSync(output),false);
    t.after(()=>writeFileSync(output,JSON.stringify(proof,null,2)+"\n",{flag:"wx"}));
  }
  const f = fixture(t), controller = new AbortController(), actions: string[] = [], reports: string[] = [];
  proof.privateRuntime=f.root;proof.cliSHA256=teamBytesDigest(readFileSync(executable));proof.workerSHA256=teamBytesDigest(readFileSync(worker));
  const run = { id: f.b.run_id, project_id: f.b.project_id, session_id: "public-thread", client_instance_id: f.grant.client_instance_id,
    workspace_id: f.grant.workspace_id, workspace_epoch: f.grant.workspace_epoch, version: 1, worker_epoch: 1, state: "running",
    tasks: [{ id: f.b.task_id, role_key: "reviewer", state: "running" }] };
  f.workspace.store.savePublicRunHistory(run.id, "public-thread", "[]");
  let recovered = false, calls = 0, bindingBody = "", operationKey = "", remoteState = "admitted";
  const transport: TeamControlTransport = { teamContextCapabilities: async () => ["team-context/v1"], teamControl: async request => {
    actions.push(request.action);
    const body = request.body ? JSON.parse(Buffer.from(request.body).toString()) : {};
    if (request.action === "run_get") return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: run })) };
    if (request.action === "run_reconcile") return { status: 200, body: Buffer.from('{"success":true,"coordinator":{"state":"running"}}') };
    if (request.action === "operation_admit") {
      assert.equal(body.grant_id, f.grant.grant_id); assert.equal(body.grant_token, f.grant.token); assert.deepEqual(body.arguments, f.args);
      if (!operationKey) { operationKey = body.operation_key; bindingBody = JSON.stringify({ ...f.b, operation_key: operationKey }); }
      assert.equal(body.operation_key, operationKey, "history recovery cannot mint another operation key");
      if (!recovered && scenario.startsWith("admission")) throw Error("fixture admission ACK lost after commit");
      if (recovered) assert.ok(f.grant.expires_at * 1000 < Date.now(), "original grant is expired under the advanced fixture clock");
      return { status: 200, body: Buffer.from(JSON.stringify({ success: true, data: { operation_id: f.b.operation_id, operation_key: operationKey, state: remoteState,
        task_file_admission: { schema: "team-task-file-admission/v1", binding_json: bindingBody, binding_sha256: teamBytesDigest(bindingBody) } } })) };
    }
    assert.equal(request.action, "operation_result");
    const raw = canonicalJSON(body); if (reports.length) assert.equal(raw, reports[0]); reports.push(raw); remoteState = body.state;
    if (!recovered) throw Error("fixture result ACK lost after commit");
    return { status: 200, body: Buffer.from(JSON.stringify({ success: true, task_file_receipt: { schema: "team-task-file-receipt/v1",
      operation_id: f.b.operation_id, operation_key: operationKey, binding_digest: teamBytesDigest(bindingBody), result_digest: teamBytesDigest(canonicalJSON(body.result)), state: body.state } })) };
  } };
  const executor = new TeamOwnedRoleExecutor({ executable, nodeExecutable: process.execPath, workerExecutable: worker,
    accountHome: join(f.root, "role-home"), workspace: f.workspace, binding: f.binding, capabilitiesDigest: f.capability, assertScope() {}, transport,
    forward: async () => {
      calls++;
      assert.equal(calls,1,"uncertain tool admission/result must stop before another model request");
      return new Response(sse({ type: "function_call", id: "fc_self", call_id: "call_self", name: "team_verify_task_files", arguments: JSON.stringify(f.args) }),
        { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": "1".repeat(32) } });
    } });
  await assert.rejects(executor.execute({ run, task: run.tasks[0], bundle: f.bundle, grant: f.grant, historyRaw: "[]", signal: controller.signal }), error => {
    proof.failureCode=(error as Error).message;assert.equal(proof.failureCode,"team_tool_queue_stopped");t.diagnostic(proof.failureCode);return true;
  });
  assert.equal(calls, 1); assert.ok(operationKey);
  const attempt = f.workspace.store.roleExecutionJournal(1, f.workspace.clientInstanceId).attempts.listRun(run.id)[0];
  assert.equal(attempt.state, "unknown");
  assert.ok(attempt.cleanup);assert.equal(attempt.cleanup.state,"complete");assert.deepEqual(attempt.cleanup.pending,[]);assert.deepEqual(attempt.cleanup.failed,[]);
  assert.ok(attempt.cleanup.runtimeExit);proof.cleanup=attempt.cleanup;
  assert.ok(attempt.runtime);assert.ok(attempt.stopped);
  assert.equal(attempt.runtimeInstanceId,attempt.runtime.runtimeInstanceId);assert.equal(attempt.stopped.runtimeInstanceId,attempt.runtimeInstanceId);
  assert.equal(attempt.cleanup.runtimeExit.runtimeInstanceId,attempt.runtimeInstanceId);
  assert.equal(attempt.stopped.nativeThreadId,attempt.runtime.nativeThreadId);
  const {nativeThreadId:_thread,...stopped}=attempt.stopped;assert.deepEqual(stopped,attempt.cleanup.runtimeExit);
  proof.runtime=attempt.runtime;proof.runtimeInstanceId=attempt.runtimeInstanceId;proof.stopped=attempt.stopped;
  const frozenRole = canonicalJSON(attempt), originalBinding = bindingBody;
  const dbPath = teamContextPaths(f.root, f.binding.ownerScope.accountScope, f.grant.workspace_id).databasePath;
  const read = () => { const db = new DatabaseSync(dbPath); try { return {
    operation: db.prepare("SELECT state,file_started,result_json FROM team_operations WHERE operation_id=?").get(operationKey)!,
    admission: db.prepare("SELECT file_binding_json,file_receipt_json FROM team_operation_admissions WHERE operation_key=?").get(operationKey),
    role: JSON.parse(String(db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(attempt.id)!.state_json)),
    pending: db.prepare("SELECT event_id FROM team_outbox WHERE kind='tool_result' AND status!='acked'").all(),
  }; } finally { db.close(); } };
  const before = read(); assert.equal(before.operation.state, scenario.startsWith("admission") ? "prepared" : "completed");
  assert.equal(before.operation.file_started, scenario.startsWith("admission") ? 0 : 1);
  const snapshot=(v:ReturnType<typeof read>)=>({operationState:v.operation.state,fileStarted:v.operation.file_started,
    resultSHA256:typeof v.operation.result_json === "string"?teamBytesDigest(v.operation.result_json):null,
    roleSHA256:teamBytesDigest(canonicalJSON(v.role)),roleState:v.role.state,pendingOutbox:v.pending.length,
    bindingSHA256:v.admission?.file_binding_json?teamBytesDigest(String(v.admission.file_binding_json)):null,
    receiptSHA256:v.admission?.file_receipt_json?teamBytesDigest(String(v.admission.file_receipt_json)):null});
  proof.before=snapshot(before);
  writeFileSync(join(f.project, f.args.spec_path), "changed spec must never be read during recovery");
  writeFileSync(join(f.project, f.b.files[0].path), "changed image must never be measured during recovery");
  const advanced = Date.now() + 180000; t.mock.method(Date, "now", () => advanced); recovered = true;
  const beforeActions = actions.length;
  if (scenario.includes("cold")) {
    f.reopen();
    await assert.rejects(f.registry.recoverCompletedReports(f.physical, "public-thread", transport, () => {}, new AbortController().signal, "file-execution", scenario.endsWith("new-generation") ? 2 : 1), /team_image_self_role_recovery_required/);
  } else await assert.rejects(executor.recoverCompleted(run, new AbortController().signal), /team_image_self_role_recovery_required/);
  const after = read();
  proof.after=snapshot(after);proof.modelCalls=calls;proof.actions=[...actions];proof.actionsDuringRecovery=actions.slice(beforeActions);
  proof.resultReports=reports.map(raw=>({sha256:teamBytesDigest(raw),bytes:Buffer.byteLength(raw)}));
  assert.equal(calls, 1); assert.equal(bindingBody, originalBinding); assert.equal(after.admission!.file_binding_json, originalBinding);
  assert.deepEqual(after.operation, before.operation); assert.equal(canonicalJSON(after.role), frozenRole);
  if (scenario.endsWith("new-generation")) {
    assert.equal(actions.length, beforeActions, "a different login generation cannot decrypt or reconcile old tool credentials");
    assert.equal(after.pending.length, 1); assert.equal(after.admission!.file_receipt_json, null); proof.passed=true;return;
  }
  assert.equal(after.pending.length, 0); assert.ok(actions.includes("run_reconcile"));
  if (scenario.startsWith("result")) { assert.equal(reports.length, 2); assert.ok(after.admission!.file_receipt_json); }
  else { assert.equal(reports.length, 0); assert.equal(after.admission!.file_receipt_json, null); }
  proof.passed=true;
});

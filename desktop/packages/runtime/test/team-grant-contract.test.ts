import assert from "node:assert/strict";
import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";
import { TeamContextStore } from "../src/team/team-context-store";
import { TeamPublicRunSession } from "../src/team/team-public-run-session";
import { parseDispatchJSON } from "../src/team/team-dispatch-inbox-store";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
import { encodeTeamDispatch, type TeamDispatchTransport } from "../src/team/team-dispatch-protocol";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { WindowsDpapiTransform } from "../src/platform-credential-storage";

test("actual NewAPI controller bytes reach PublicRunSession executor after lost admission and expiry", { skip: !process.env.TEAM_GRANT_CONTRACT_URL }, async t => {
  const output = resolve(process.env.TEAM_GRANT_CONTRACT_OUTPUT!), observedAtUnix = Math.floor(Date.now()/1000); assert.match(output, /^D:\\team-scratch\\/i);
  const base = new URL(process.env.TEAM_GRANT_CONTRACT_URL!); assert.equal(base.hostname, "127.0.0.1"); assert.equal(base.protocol, "http:");
  const meta = JSON.parse(readFileSync(join(output, "metadata.json"), "utf8"));
  const root = mkdtempSync(join(output, "client-")), path = join(root, "sync.sqlite"), key = randomBytes(32);
  const transform: WindowsDpapiTransform = (mode, value) => {
    if (mode === "protect") { const iv=randomBytes(12),cipher=createCipheriv("aes-256-gcm",key,iv),body=Buffer.concat([cipher.update(value),cipher.final()]);return Buffer.concat([iv,cipher.getAuthTag(),body]); }
    const cipher=createDecipheriv("aes-256-gcm",key,value.subarray(0,12));cipher.setAuthTag(value.subarray(12,28));return Buffer.concat([cipher.update(value.subarray(28)),cipher.final()]);
  };
  const accountScope = teamBytesDigest(canonicalJSON(["actual-controller-contract",meta.answerUserId,String(meta.relayUserId)]));
  const registration = { accountScope, workspaceId: meta.workspaceId, workspaceEpoch: meta.workspaceEpoch, projectKey: meta.projectKey,
    physical: { physicalId: teamBytesDigest(root), canonicalRoot: root } };
  const open = () => { const db=new DatabaseSync(path) as unknown as TeamSqliteDatabase;
    const store=new TeamContextStore(db,registration,{externalWriterCASVerified:false,read:()=>null,compareAndReplace:()=>"unknown",inspectCommit:()=>"not_started"},{dpapiTransform:transform});
    const envelope=meta.contextEnvelope,receipt=meta.contextReceipt;
    store.queueContext(JSON.stringify(envelope),envelope.project_id===""?"adopt":"submit");
    store.acceptContextReceipt(envelope.idempotency_key,{project_id:receipt.ProjectID,context_receipt_id:receipt.ID,snapshot_id:receipt.ID,
      context_revision:receipt.ContextRevision,digest:receipt.Digest,workspace_epoch:receipt.WorkspaceEpoch,history_bytes:receipt.HistoryBytes});return{db,store}; };
  let host = open(), executions=0, grantToken: string | undefined, lost=false;
  const captures: Array<{action:string;status:number;body:string}> = [], requests: Array<{action:string;body?:string}> = [];
  const redact = (body: string) => grantToken ? body.split(grantToken).join("__CLIENT_JOURNAL_TOKEN__") : body;
  t.after(() => { host.db.close();writeFileSync(join(output,"responses.json"),JSON.stringify({schema:"actual-newapi-grant-contract/v1",observedAtUnix,captures,requests},null,2)+"\n");
    assert.ok(resolve(root).startsWith(output+"\\"));rmSync(root,{recursive:true,force:true}); });
  const http = async (action:string, route:string, method="GET", body?:Uint8Array, signal?:AbortSignal) => {
    requests.push({action,...(body?{body:redact(Buffer.from(body).toString())}:{})});
    const response = await fetch(new URL(route,base),{method,body:body as BodyInit,signal,headers:{Authorization:"Bearer "+process.env.TEAM_GRANT_CONTRACT_BEARER,"Content-Type":"application/json","X-AiOpenTool-Team-Protocol":"team-context/v1"}});
    const raw=await response.text();captures.push({action,status:response.status,body:redact(raw)});return{status:response.status,body:Buffer.from(raw)};
  };
  const transport:TeamControlTransport & TeamDispatchTransport = {
    teamContextCapabilities:async()=>["team-context/v1","team-dispatch/v1"],
    teamControl:async(request,signal)=>{
      const run="/api/team/runs/"+request.runId;
      if(request.action==="run_get")return http(request.action,run,"GET",undefined,signal);
      if(request.action==="role_bundle_get")return http(request.action,run+"/tasks/"+request.taskId+"/bundle","GET",undefined,signal);
      if(request.action==="grant_issue"){
        const body=JSON.parse(Buffer.from(request.body!).toString());
        if(grantToken)assert.equal(body.grant_token,grantToken);else grantToken=body.grant_token;
        const observer=new DatabaseSync(path);try{const row=observer.prepare("SELECT ciphertext,binding_json FROM team_grant_requests").get()!;
          assert.ok(row);assert.equal(Buffer.from(row.ciphertext as Uint8Array).includes(Buffer.from(grantToken!)),false);
          assert.equal(String(row.binding_json).includes(grantToken!),false);}finally{observer.close();}
        const response=await http(request.action,run+"/grants","POST",request.body,signal);
        if(response.status===200&&!lost){lost=true;throw Error("actual_controller_admission_response_lost");}return response;
      }
      if(request.action==="run_reconcile")return http(request.action,run+"/reconcile","POST",request.body,signal);
      throw Error("unexpected control "+request.action);
    },
    teamDispatch:async(request,signal)=>{
      encodeTeamDispatch(request);
      const run="/api/team/runs/"+request.runId+"/dispatches",bind={session_id:request.sessionId!,workspace_epoch:request.workspaceEpoch!,run_version:request.runVersion!,worker_epoch:request.workerEpoch!};
      if(request.action==="watch")return http("watch",run+"?"+new URLSearchParams({...bind,after_event_id:request.afterEventId!,limit:String(request.limit??100)}),"GET",undefined,signal);
      assert.equal(request.action,"ack");
      const body=Buffer.from(`{"session_id":${JSON.stringify(request.sessionId)},"workspace_epoch":${JSON.stringify(request.workspaceEpoch)},`
        + `"run_version":${request.runVersion},"worker_epoch":${request.workerEpoch},"task_id":${JSON.stringify(request.taskId)},`
        + `"task_revision":${request.taskRevision},"ack_id":${JSON.stringify(request.ackId)},"observed_event_id":${request.observedEventId}}`);
      return http("ack",run+"/"+request.dispatchId+"/ack","POST",body,signal);
    }
  };
  const session = () => {
    const value=new TeamPublicRunSession({binding:{ownerScope:{accountScope},physical:registration.physical,threadId:meta.sessionId,clientTurnId:"contract-turn",model:"team:11"} as PublicTeamBinding,
      workspace:{store:host.store,file:{} as never,clientInstanceId:meta.clientInstanceId,assertWriteOwnership(){},close(){}},transport,
      toolsCapabilities:meta.toolsCapabilities,budget:{maxModelSteps:2,maxCostQuota:50000},assertScope(){},authGeneration:()=>"7",initialHistoryRaw:"[]",
      roleExecutor:{execute:async input=>{
        executions++;assert.equal(host.db.prepare("SELECT state FROM team_grant_requests").get()!.state,"claimed");
        assert.equal(input.grant.token,grantToken);assert.equal(input.bundle.run_id,meta.runId);assert.equal(input.bundle.task_id,meta.taskId);
        assert.equal(input.grant.capabilities_digest,teamBytesDigest(canonicalJSON(meta.toolsCapabilities)));
        assert.deepEqual(input.grant.allowed_tools,[]);assert.deepEqual(input.grant.write_paths,[]);
        return{historyRaw:"[]",modelStepId:"1".repeat(32),result:{},review:false,submitted:true};
      }}});
    (value as any).runId=meta.runId;(value as any).acceptedContext={rawBody:JSON.stringify(meta.contextEnvelope),receipt:{project_id:meta.projectId}};return value;
  };
  await assert.rejects(session().advance(meta.runId,new AbortController().signal),/actual_controller_admission_response_lost/);
  assert.equal(executions,0);host.db.close();host=open();
  await session().advance(meta.runId,new AbortController().signal);assert.equal(executions,1);
  const run = (parseDispatchJSON(captures.find(item=>item.action==="run_get")!.body) as any).data;
  assert.equal(run.capabilities_digest,undefined,"capabilities come from frozen context, not absent run_get field");
  assert.equal(typeof run.tasks[0].specification,"object");assert.equal(run.tasks[0].version,String(meta.admissionTaskRevision));
  const recovered=captures.map(item=>({action:item.action,value:parseDispatchJSON(item.body) as any})).find(item=>item.value.data?.schema==="team-grant-recovery/v1")!.value.data;
  assert.equal(recovered.execution_authorized,false);assert.equal(recovered.task_revision,String(meta.admissionTaskRevision));
  const finalGrant=captures.filter(item=>item.action==="grant_issue"&&item.status===200).at(-1)!;
  const grant=(parseDispatchJSON(finalGrant.body) as any).data;assert.equal(grant.write_paths,null);assert.equal(grant.allowed_tools,null);
  assert.equal(requests.filter(item=>item.action==="grant_issue").length,4);
});

import test, { type TestContext } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync } from "node:fs";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { TeamOwnedRoleExecutor } from "../src/team/team-owned-role-executor";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import { TeamOwnedTools } from "../src/team/team-owned-tools";
import { TeamPublicWorkspaceRegistry } from "../src/team/team-public-workspace";
import { TeamProtectedGrantStore } from "../src/team/team-protected-grant";
import { TeamRoleAttemptStore } from "../src/team/team-role-attempt-store";
import { resolvePhysicalWorkspace, type TeamSqliteDatabase } from "../src/team/team-workspace-lock";
import { canonicalJSON, teamBytesDigest } from "../src/team/team-context-protocol";
import { stopTeamRoleResources, TEAM_ROLE_CLEANUP_MS } from "../src/team/team-role-cleanup";
import type { PublicTeamBinding } from "../src/team/team-public-binding";
import type { TeamControlTransport } from "../src/team/team-control-protocol";
const flush = async () => { for(let n=0;n<30;n++)await Promise.resolve(); };
const never = () => new Promise<never>(()=>{});

function fixture(t:TestContext, options:{terminal?:boolean;broker?:"pending";stop?:"reject"|"missing"|"wrong";renew?:"pending"|"normal"}={}) {
  const root=mkdtempSync(join(resolve(process.env.TEMP!),"role-cleanup-"));assert.match(root,/^D:\\team-scratch\\/i);
  const project=join(root,"project");mkdirSync(project);const physical=resolvePhysicalWorkspace(project),account="a".repeat(64);
  let raw:string|null=null;const file={externalWriterCASVerified:false,read:()=>raw,compareAndReplace:()=>"unknown" as const,inspectCommit:()=>"durably_applied" as const,
    createIfAbsent:(_id:string,next:string)=>{raw=next;return "applied" as const;}};
  const registry=new TeamPublicWorkspaceRegistry({localAppData:root,accountScope:account,openDatabase:p=>new DatabaseSync(p) as unknown as TeamSqliteDatabase,createFile:()=>file});
  let ownerCurrent=true;const assertScope=()=>{if(!ownerCurrent)throw Error("owner-revoked");};
  const workspace=registry.open(physical,"execution",assertScope),store=workspace.store,r=store.registration;
  const grants=new TeamProtectedGrantStore((store as any).db,{dpapiTransform:(_m,input)=>Buffer.from(input.map(n=>n^0x5a))});
  const attempts=new TeamRoleAttemptStore((store as any).db,{accountScope:account,authGeneration:1,workspaceId:r.workspaceId,workspaceEpoch:r.workspaceEpoch,physicalWorkspaceId:physical.physicalId,projectKey:r.projectKey,clientInstanceId:workspace.clientInstanceId},grants);
  t.mock.method(store,"roleExecutionJournal",()=>({grants,attempts}));
  const runId="b".repeat(32),taskId="c".repeat(32),grantId="d".repeat(32),capabilitiesDigest=teamBytesDigest("fixture");
  const base={schema_version:1,policy_version:"team-role/v1",output_contract_version:"role-result/v1",deadline:Math.floor(Date.now()/1000)+60,
    ready:true,run_id:runId,task_id:taskId,activity_kind:"discovery",role_snapshot:{role_key:"programmer",effective_model:"fixture-model",reasoning_effort:"low"}};
  const bundle={...base,bundle_digest:teamBytesDigest(canonicalJSON(base))};
  const grant={run_id:runId,task_id:taskId,grant_id:grantId,token:"synthetic-credential",client_instance_id:workspace.clientInstanceId,model:"fixture-model",reasoning_effort:"low",
    workspace_id:r.workspaceId,workspace_epoch:r.workspaceEpoch,capabilities_digest:capabilitiesDigest,worker_epoch:1,run_version:1,expires_at:Math.floor(Date.now()/1000)+120,bundle_digest:bundle.bundle_digest,allowed_tools:[],write_paths:[]};
  let runtime:OwnedTeamAppServer,stopCalls=0,brokerCalls=0,closeCalls=0,interruptCalls=0,renewCalls=0,protectCalls=0;
  let releaseRenew!:(value:any)=>void,releaseBroker!:()=>void,entered!:()=>void;
  const ready=new Promise<void>(resolve=>{entered=resolve;});
  const protect=grants.protect.bind(grants);t.mock.method(grants,"protect",(...args:Parameters<typeof grants.protect>)=>{protectCalls++;return protect(...args);});
  const transport:TeamControlTransport={teamContextCapabilities:async()=>["team-context/v1"],teamControl:async request=>{
    assert.equal(request.action,"grant_issue");renewCalls++;
    if(options.renew==="pending")return new Promise(resolve=>{releaseRenew=resolve;});
    return {status:200,body:Buffer.from(JSON.stringify({success:true,data:{...grant,expires_at:grant.expires_at+120}}))};
  }};
  t.mock.method(OwnedTeamAppServer.prototype,"start",async function(this:OwnedTeamAppServer){runtime=this;});
  t.mock.method(OwnedTeamAppServer.prototype,"createRoleThread",async()=>"f685c4fe-a8e6-417b-ad17-39e5cf268b91");
  t.mock.method(OwnedTeamAppServer.prototype,"startTurn",async function(this:OwnedTeamAppServer,threadId:string){
    entered();
    if(options.terminal){const p=(this as any).options,history=p.provider.history;
      const resultRaw=JSON.stringify({schema_version:1,outcome:"delivered",summary:"synthetic result"});
      const item={type:"message",id:"message",role:"assistant",content:[{type:"output_text",text:resultRaw}]};
      history.prepare([],"original-step-key");history.observeStep("e".repeat(32));history.complete("original-step-key",[JSON.stringify(item)]);
      p.provider.onCompletedResponse("e".repeat(32),JSON.stringify({status:"completed",output:[item]}),[JSON.stringify(item)]);
      p.onNotification("turn/completed",{threadId,turn:{id:"native-turn",status:"completed"}},"{}");
    }
    return "native-turn";
  });
  t.mock.method(OwnedTeamAppServer.prototype,"stop",async function(this:OwnedTeamAppServer){stopCalls++;
    if(options.stop==="reject")throw Error("team_app_server_exit_unobserved");
    if(options.stop==="missing")return undefined;
    return {runtimeInstanceId:options.stop==="wrong"?"another-runtime":this.runtimeInstanceId,exitCode:0,signal:null,observedAtMs:Date.now()};
  });
  t.mock.method(OwnedTeamAppServer.prototype,"close",()=>{closeCalls++;});
  t.mock.method(OwnedTeamAppServer.prototype,"joinStopped",async function(this:OwnedTeamAppServer){
    if(options.stop==="reject")throw Error("team_app_server_exit_unobserved");
    if(options.stop==="missing")return undefined;
    return {runtimeInstanceId:options.stop==="wrong"?"another-runtime":this.runtimeInstanceId,exitCode:0,signal:null,observedAtMs:Date.now()};
  });
  t.mock.method(OwnedTeamAppServer.prototype,"interrupt",async()=>{interruptCalls++;});
  t.mock.method(TeamOwnedTools.prototype,"stopNativeFileBrokers",async()=>{brokerCalls++;if(options.broker==="pending")await new Promise<void>(resolve=>{releaseBroker=resolve;});});
  const signal=new AbortController(),executor=new TeamOwnedRoleExecutor({executable:join(root,"unused.exe"),nodeExecutable:process.execPath,accountHome:join(root,"home"),workspace,
    binding:{ownerScope:{accountScope:account,generation:1},threadId:"thread",physical} as PublicTeamBinding,transport,capabilitiesDigest,assertScope,forward:async()=>{throw Error("no model transport allowed");}});
  const input={run:{id:runId,version:1,worker_epoch:1},task:{id:taskId,role_key:"programmer"},bundle,grant,historyRaw:"[]",signal:signal.signal};
  const execute=()=>executor.execute(input),attempt=()=>attempts.listRun(runId)[0];
  t.after(()=>{registry.close();});
  return {root,registry,workspace,store,physical,grants,attempts,grant,bundle,runId,execute,attempt,ready,signal,
    calls:()=>({stopCalls,brokerCalls,closeCalls,interruptCalls,renewCalls,protectCalls}),revoke:()=>{ownerCurrent=false;store.freezeAuth("1","fixture-logout");},releaseBroker:()=>releaseBroker(),
    releaseRenew:()=>releaseRenew({status:200,body:Buffer.from(JSON.stringify({success:true,data:{...grant,expires_at:grant.expires_at+120}}))}),
    lateResponse:()=>{const p=(runtime as any).options;p.provider.onResponseObservation({body:"{}"});}};
}

for(const stalled of ["renewal","file_brokers","runtime"] as const)test("cleanup dispatches all owners independently and does not await stalled "+stalled,async t=>{
  t.mock.timers.enable({apis:["setTimeout"]});let clock=0;t.mock.method(performance,"now",()=>clock);const calls:string[]=[];let joined=0,release!:(value:any)=>void;
  const pending=new Promise<any>(r=>{release=r;}),exit={runtimeInstanceId:"runtime",exitCode:7,signal:null,observedAtMs:Date.now()};
  const result=stopTeamRoleResources({runtimeInstanceId:"runtime",renewal:stalled==="renewal"?pending:Promise.resolve(),stopBrokers:()=>{calls.push("brokers");return stalled==="file_brokers"?pending:Promise.resolve();},
    stopRuntime:()=>{calls.push("runtime");return stalled==="runtime"?pending:Promise.resolve(exit);},closeRuntime:()=>{calls.push("close");},onJoined:()=>{joined++;}});
  await flush();assert.deepEqual(calls,["runtime","brokers"]);clock=TEAM_ROLE_CLEANUP_MS+1;t.mock.timers.tick(TEAM_ROLE_CLEANUP_MS);const fact=await result;
  assert.equal(fact.state,"unknown");assert.deepEqual(fact.pending,[stalled]);assert.equal(fact.deadlineAtMs-fact.startedAtMs,9000);assert.equal(joined,0);
  release(stalled==="runtime"?exit:undefined);await flush();assert.equal(joined,1);assert.equal(fact.state,"unknown","late joins cannot change the original timeout fact");
});

test("actual executor normal terminal plus exit proof stages the original result",async t=>{
  const f=fixture(t,{terminal:true});const result=await f.execute();const attempt=f.attempt();
  assert.equal(result.attemptId,attempt.id);assert.equal(attempt.state,"complete");assert.equal(attempt.cleanup?.state,"complete");assert.ok(attempt.stopped);assert.ok(attempt.report);
  await assert.rejects(f.execute(),/recovery_required/);assert.equal(f.calls().stopCalls,1);
});

test("ordinary grant renewal may extend past the bundle admission deadline; cleanup fences its late reply",async t=>{
  t.mock.timers.enable({apis:["setTimeout","setInterval"]});let clock=0;t.mock.method(performance,"now",()=>clock);
  const f=fixture(t,{renew:"pending"});const result=assert.rejects(f.execute(),/fixture-detached/);await f.ready;await flush();
  t.mock.timers.tick(30000);await flush();assert.equal(f.calls().renewCalls,1);f.signal.abort(Error("fixture-detached"));await flush();
  assert.equal(f.calls().stopCalls,1);assert.equal(f.calls().brokerCalls,1);const before=f.calls();
  clock+=9001;t.mock.timers.tick(9000);await result;assert.equal(f.attempt().state,"unknown");assert.deepEqual(f.attempt().cleanup?.pending,["renewal"]);
  f.workspace.close(false);f.registry.close();assert.throws(()=>f.workspace.assertWriteOwnership(),/closed/);assert.equal(f.attempt().state,"unknown","cleanup hold keeps SQLite open");
  assert.throws(()=>f.registry.open(f.physical,"new",()=>{}),/closed/);assert.throws(f.lateResponse,/cleanup_started/);
  f.releaseRenew();await flush();assert.equal(f.calls().protectCalls,before.protectCalls);assert.equal(f.calls().interruptCalls,before.interruptCalls,"late renewal cannot send an interrupt after cleanup");
  assert.throws(()=>f.attempt(),/closed|not open|open database/i);
});

test("a live ordinary lease retains existing renewable semantics",async t=>{
  t.mock.timers.enable({apis:["setTimeout","setInterval"]});const f=fixture(t,{renew:"normal"});const result=assert.rejects(f.execute(),/fixture-stop/);
  await f.ready;await flush();t.mock.timers.tick(30000);await flush();assert.equal(f.calls().protectCalls,2);assert.ok(f.grant.expires_at+120>f.bundle.deadline);
  f.signal.abort(Error("fixture-stop"));await result;assert.equal(f.attempt().cleanup?.state,"complete");assert.equal(f.attempt().state,"unknown","cancellation is not a RoleResult");
});

test("a terminal with a stalled broker stays unknown and cannot release its workspace early",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]});let clock=0;t.mock.method(performance,"now",()=>clock);const f=fixture(t,{terminal:true,broker:"pending"});
  const result=assert.rejects(f.execute(),/cleanup_unknown/);await f.ready;await flush();assert.equal(f.calls().stopCalls,1);clock=9001;t.mock.timers.tick(9000);await result;
  const attempt=f.attempt();assert.equal(attempt.state,"unknown");assert.ok(attempt.terminal);assert.ok(attempt.stopped);assert.equal(attempt.report,undefined);
  f.workspace.close(false);assert.equal(f.attempt().state,"unknown");assert.throws(()=>f.registry.open(f.physical,"new",()=>{}),/session_active/);
  f.releaseBroker();await flush();assert.throws(()=>f.attempt(),/closed|not open|open database/i);
});

for(const stop of ["reject","missing","wrong"] as const)test("terminal cannot stage a result without real stop evidence: "+stop,async t=>{
  const f=fixture(t,{terminal:true,stop});await assert.rejects(f.execute(),/cleanup_unknown/);const attempt=f.attempt();
  assert.equal(attempt.state,"unknown");assert.equal(attempt.stopped,undefined);assert.equal(attempt.report,undefined);assert.equal(attempt.cleanup?.reason,stop==="reject"?"failed":"exit_unobserved");
});


test("logout retains only the old cleanup owner, records original facts and releases after a genuine join",async t=>{
  t.mock.timers.enable({apis:["setTimeout"]});let clock=0;t.mock.method(performance,"now",()=>clock);
  const f=fixture(t,{terminal:true,broker:"pending"}),result=assert.rejects(f.execute(),/cleanup_unknown|owner[_-]revoked/);
  await f.ready;await flush();f.revoke();f.workspace.close(false);f.registry.close();
  clock=9001;t.mock.timers.tick(9000);await result;
  const original=f.attempt();assert.equal(original.state,"unknown");assert.equal(original.cleanup?.state,"unknown");assert.ok(original.cleanup?.runtimeExit);assert.equal(original.report,undefined);
  assert.throws(()=>f.workspace.assertWriteOwnership(),/closed/);assert.throws(f.lateResponse,/cleanup_started/);
  f.releaseBroker();await flush();assert.throws(()=>f.attempt(),/closed|not open|open database/i);
});

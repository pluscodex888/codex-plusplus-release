import test from "node:test";
import assert from "node:assert/strict";
import {EventEmitter} from "node:events";
import {readFileSync} from "node:fs";
import ts from "typescript";
import {recoverVisibleTeamResults} from "../src/team/team-saved-result-entry";
import {TEAM_SAVED_RESULTS_RECOVER,TEAM_SAVED_RESULTS_BINDING} from "../src/team/team-saved-result-contract";
import {TEAM_PROJECT_ENTRY_BINDING,TEAM_PROJECT_ENTRY_OPEN} from "../src/team/team-project-entry-contract";
import {TEAM_SIDE_HISTORY_BINDING} from "../src/team/team-side-history-contract";
import {CURRENT_TEAM_RELEASE_GATES} from "../src/team/team-release-policy";
const source=readFileSync("packages/runtime/src/main.ts","utf8");
// Execute the actual registered handler, without booting unrelated Electron services.
const handlerSource=source.slice(source.indexOf("function teamSavedResultBindingFor("),source.indexOf("ipcMain.handle(TEAM_FLOW_OBSERVATIONS_READ,"));
const waitSource=source.slice(source.indexOf("function teamOriginalResumeUntilStopped<T>"),source.indexOf("async function resumeCurrentOriginalTeamTask()"));
assert.ok(handlerSource.length>1000&&waitSource.length>100);
const compiled=ts.transpileModule(waitSource+handlerSource,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText;
const tick=()=>new Promise<void>(resolve=>setImmediate(resolve));
function fixture(){
  let handler:any,visible="thread",sourceIdentity="account-one",owner={generation:1},trusted=true,calls=0;
  let recover=async(input:any)=>{input.assertCurrent();calls++;return true;};
  const timeout=new AbortController();
  const contents=Object.assign(new EventEmitter(),{id:42,mainFrame:{},getURL:()=>"app://-/index.html",isDestroyed:()=>false});
  const connection={connection:{},readThread:async(id:string)=>({id,sessionId:id,cwd:"D:/fixture",status:{type:"idle"}})};
  const client={teamAccountScope:async()=>owner,isTeamAccountScopeCurrent:(s:any)=>s===owner};
  const handlers=new Map<string,any>();
  const ports={ipcMain:{handle:(channel:string,fn:any)=>{handlers.set(channel,fn);if(channel===TEAM_SAVED_RESULTS_RECOVER)handler=fn;}},
    TEAM_SAVED_RESULTS_RECOVER,TEAM_SAVED_RESULTS_BINDING,TEAM_SIDE_HISTORY_BINDING,recoverVisibleTeamResults,
    TEAM_PROJECT_ENTRY_BINDING,TEAM_PROJECT_ENTRY_OPEN,
    TEAM_CONTEXT_TRANSPORT_ENABLED:CURRENT_TEAM_RELEASE_GATES.context,TEAM_NATIVE_SIDE_ENABLED:CURRENT_TEAM_RELEASE_GATES.nativeSide,teamNativeSideHost:undefined,
    currentTeamActiveSourceGuard:()=>({isActive:()=>trusted}),BrowserWindow:{fromWebContents:(c:any)=>c===contents?{}:undefined},
    WINDOWS_TEAM_SCHEMA_FINGERPRINT:{fingerprintId:"chatgpt-26.911.7940"},
    currentOfficialClientRuntimeFingerprintSelection:()=>({mode:"exact",rule:{id:"chatgpt-26.911.7940",composerInteraction:{dom:{editorSelector:".editor"}}}}),
    asRecord:(x:unknown)=>x&&typeof x==="object"&&!Array.isArray(x)?x:null,
    officialVisibleThreadIDByWebContents:{get:()=>visible},currentTeamBridgeClient:()=>client,
    composerModelSelectionScope:()=>sourceIdentity,teamNativeConnectionForWindow:()=>connection,
    getActiveAgentProvider:()=>"relay",isAiOpenToolBenefitRelayConfig:()=>true,getAgentProviderConfigForBridge:()=>({}),
    installTeamNativeFenceForWindow:()=>assert.fail("receipt delivery must not enable native history mutation"),
    isAbsolute:(path:string)=>path.startsWith("D:/"),resolvePhysicalWorkspace:(cwd:string)=>({canonicalRoot:cwd}),
    currentPublicTeamRuntime:()=>({recoverSavedToolResults:(input:any)=>recover(input)}),diagnostic:()=>{},
    AbortController,AbortSignal:{any:AbortSignal.any,timeout:()=>timeout.signal}};
  new Function(...Object.keys(ports),compiled)(...Object.values(ports));
  const event={sender:contents,senderFrame:contents.mainFrame};
  return {invoke:(value:unknown={threadId:"thread"})=>handler(event,value),binding:(channel:string)=>handlers.get(channel)(event),contents,connection,timeout,
    get calls(){return calls;},setRecover(fn:typeof recover){recover=fn;},navigate(){visible="other";},
    switchAccount(){owner={generation:owner.generation+1};sourceIdentity="account-two";},untrust(){trusted=false;}};
}
test("actual desktop IPC connects native thread to recovery and returns display status",async()=>{
  assert.equal(CURRENT_TEAM_RELEASE_GATES.context,false);assert.equal(CURRENT_TEAM_RELEASE_GATES.dispatch,false);assert.equal(CURRENT_TEAM_RELEASE_GATES.nativeSide,false);assert.equal(CURRENT_TEAM_RELEASE_GATES.execution,false);
  const f=fixture();assert.equal(f.binding(TEAM_SIDE_HISTORY_BINDING),null);assert.ok(f.binding(TEAM_SAVED_RESULTS_BINDING));
  assert.deepEqual(await f.invoke(),{threadId:"thread",state:"checked"});assert.equal(f.calls,1);assert.equal(f.contents.listenerCount("destroyed"),0);
});
test("actual IPC rejects forged arguments and non-visible thread",async()=>{
  const f=fixture();for(const input of [{threadId:"other"},{threadId:"thread",cwd:"D:/attack"},null])assert.equal(await f.invoke(input),null);
  f.untrust();assert.equal(await f.invoke(),null);assert.equal(f.calls,0);
});
test("actual IPC shares concurrent request but never shares a former account result",async()=>{
  const f=fixture(),releases:Array<()=>void>=[];let deliveries=0;
  f.setRecover(async input=>{deliveries++;await new Promise<void>(r=>releases.push(r));input.assertCurrent();return true;});
  const first=f.invoke(),same=f.invoke();await tick();assert.equal(deliveries,1);
  f.switchAccount();const next=f.invoke();await tick();assert.equal(deliveries,2);
  releases[0]();releases[1]();assert.equal(await first,null);assert.equal(await same,null);assert.deepEqual(await next,{threadId:"thread",state:"checked"});
});
test("actual IPC timeout is visible and late native read cannot deliver results",async()=>{
  const f=fixture();let release!:(v:any)=>void;f.connection.readThread=()=>new Promise(r=>release=r);
  const pending=f.invoke();await tick();f.timeout.abort();assert.deepEqual(await pending,{threadId:"thread",state:"needs_recovery",reason:"timeout"});
  release({id:"thread",sessionId:"thread",cwd:"D:/fixture",status:{type:"idle"}});await tick();assert.equal(f.calls,0);
});
test("actual IPC navigation drops completion; task busy has a useful bounded status",async()=>{
  const f=fixture();f.setRecover(async()=>{throw Error("team_workspace_session_active");});
  assert.deepEqual(await f.invoke(),{threadId:"thread",state:"needs_recovery",reason:"busy"});
  f.setRecover(async()=>{f.navigate();return true;});assert.equal(await f.invoke(),null);
});

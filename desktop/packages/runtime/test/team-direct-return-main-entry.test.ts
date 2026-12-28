import test from "node:test";
import assert from "node:assert/strict";
import {readFileSync,existsSync,mkdtempSync,rmSync} from "node:fs";
import {isAbsolute,join,resolve} from "node:path";
import vm from "node:vm";
import ts from "typescript";
import {readTeamDirectReturnHint} from "../src/team/team-public-workspace";
const source=readFileSync(resolve(__dirname,"../src/main.ts"),"utf8");
function entry(start:string,end:string,globals:Record<string,unknown>,name:string) {
  const begin=source.indexOf(start),stop=source.indexOf(end,begin+start.length);assert.ok(begin>=0&&stop>begin);
  const js=ts.transpileModule(source.slice(begin,stop)+`\nglobalThis.entry=${name};`,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS}}).outputText;
  const context=vm.createContext(globals);vm.runInContext(js,context);return context.entry as (...args:any[])=>Promise<any>;
}
test("actual main preparation function passes ordinary direct without owner I/O or local journal creation",async t=>{
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch(?:\\|$)/i);
  const dir=mkdtempSync(join(temp,"direct-entry-"));t.after(()=>rmSync(dir,{recursive:true,force:true}));
  let network=0,db=0,runtime=0;
  const run=entry("async function withCurrentTeamDirectReturn<","function wrapOfficialAppServerInvokeListener(",{
    TEAM_CONTEXT_TRANSPORT_ENABLED:true,isPublicTeamModel:()=>false,process:{env:{LOCALAPPDATA:dir}},isAbsolute,
    currentTeamActiveSourceGuard:()=>({isActive:()=>true}),
    readTeamDirectReturnHint,optionalRequire(){db++;throw new Error("unexpected database")},
    currentAiOpenToolBridgeClient(){network++;throw new Error("unexpected network")},currentPublicTeamRuntime(){runtime++;throw new Error("unexpected runtime")},
  },"withCurrentTeamDirectReturn");
  const result={exact:true};assert.equal(await run({threadId:"ordinary",targetModel:"selected"},async()=>result),result);
  assert.equal(network,0);assert.equal(db,0);assert.equal(runtime,0);assert.equal(existsSync(join(dir,"AiOpenTool")),false);
  const failure=new Error("original direct error");await assert.rejects(run({threadId:"ordinary",targetModel:"selected"},async()=>{throw failure}),error=>error===failure);
});
function wrapper(prepare:(input:any,dispatch:()=>Promise<unknown>)=>Promise<unknown>) {
  return entry("function wrapOfficialAppServerInvokeListener(","function normalizeOfficialAppServerPermissionDefaults(",{
    officialAppServerWrappedInvokeListeners:new WeakSet(),wrapOfficialLocalConnectionThreadList(){},installTeamNativeFenceForWindow(){},
    normalizeOfficialAppServerDynamicToolSchemas:()=>({changed:false}),enrichOfficialThreadReadForQuotaRecovery:()=>({changed:false}),
    normalizeOfficialAppServerPermissionDefaults:()=>({changed:false,decision:"unchanged"}),asRecord:(v:unknown)=>v,
    composerModelSelections:{resolve:()=>"chosen"},composerModelSelectionScope:()=>"scope",cleanOptionalString:(v:unknown)=>v,
    bindOfficialAppServerRequestToActiveModelSource:()=>({changed:false}),TEAM_NATIVE_SIDE_ENABLED:false,
    captureDesktopPermissionFinalRequestBoundaryV1(){},currentOfficialClientRuntimeFingerprintSelection(){},
    isLocalOfficialAppServerRequestEnvelope:()=>true,currentUserRoutingRuntime:()=>({beforeRequest:()=>Promise.resolve()}),
    BrowserWindow:{fromWebContents:()=>null},rememberOfficialAppServerRequest(){},maybeRespondToOfficialApiAuthStatusRequest:()=>false,
    diagnostic(){},withCurrentTeamDirectReturn:prepare,DESKTOP_MESSAGE_FOR_VIEW_CHANNEL:"response-channel",OFFICIAL_APP_SERVER_RESPONSE_TYPE:"mcp-response",
    Error,
  },"wrapOfficialAppServerInvokeListener");
}
test("actual desktop wrapper sends the exact request failure before listener enqueue, without raw diagnostics",async()=>{
  let dispatched=0;const replies:any[]=[];
  const wrap=wrapper(async input=>{input.onPrepare();throw new Error("private history and internal diagnostic")});
  const wrapped=wrap(async()=>{dispatched++}) as any;
  await wrapped({sender:{id:7,send:(...args:any[])=>replies.push(args)}},{type:"mcp-request",hostId:"local",request:{id:"exact-id",method:"turn/start",params:{threadId:"known",model:"selected"}}});
  assert.equal(dispatched,0);assert.equal(replies.length,1);assert.equal(replies[0][1].message.id,"exact-id");
  assert.equal(replies[0][1].type,"mcp-response");assert.equal(replies[0][1].message.error.message,"team_direct_return_failed");
  assert.doesNotMatch(JSON.stringify(replies),/private history/);
});
test("actual desktop wrapper leaves no-hint direct exceptions unchanged and does not duplicate native failure",async()=>{
  const failure=new Error("original direct error"),replies:any[]=[];
  const message={type:"mcp-request",hostId:"local",request:{id:"id",method:"turn/start",params:{threadId:"thread",model:"selected"}}};
  const event={sender:{id:7,send:(...args:any[])=>replies.push(args)}};
  const direct=wrapper(async(_input,dispatch)=>dispatch())(async()=>{throw failure}) as any;
  await assert.rejects(direct(event,message),error=>error===failure);assert.equal(replies.length,0);
  const reported=wrapper(async input=>{input.onPrepare();throw Object.assign(new Error("native failed"),{nativeResponseReported:true})})(async()=>{}) as any;
  await reported(event,message);assert.equal(replies.length,0);
});

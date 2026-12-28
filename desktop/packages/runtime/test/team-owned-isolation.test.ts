import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtempSync,mkdirSync,writeFileSync,readFileSync,existsSync,unlinkSync,rmSync } from "node:fs";
import { join,resolve } from "node:path";
import { OwnedTeamAppServer,teamOwnedEnvironment } from "../src/team/team-owned-app-server";
import { canonicalJSON,teamBytesDigest } from "../src/team/team-context-protocol";
import type { TeamOwnedToolDispatcher } from "../src/team/team-owned-tool-dispatcher";

async function rawProbe(home:string){
  const child=spawn(process.env.TEAM_CODEX_EXECUTABLE!,["app-server","--stdio","--strict-config","--enable","hooks","-c",'model_provider="fixture"',"-c",'model_providers.fixture.name="fixture"',"-c",'model_providers.fixture.base_url="http://127.0.0.1:1/v1"',"-c",'model_providers.fixture.wire_api="responses"',"-c",'model_providers.fixture.requires_openai_auth=false',"-c",'model_providers.fixture.request_max_retries=0',"-c",'model_providers.fixture.stream_max_retries=0'],{cwd:home,windowsHide:true,stdio:"pipe",env:{...teamOwnedEnvironment(process.env),CODEX_HOME:home}});
  let buffer="",next=0;const events:any[]=[],pending=new Map<number,{resolve:(v:any)=>void,reject:(e:unknown)=>void,timer:ReturnType<typeof setTimeout>}>();
  child.stdout.setEncoding("utf8");child.stderr.resume();child.stdout.on("data",chunk=>{buffer+=chunk;for(;;){const at=buffer.indexOf("\n");if(at<0)break;const line=buffer.slice(0,at);buffer=buffer.slice(at+1);const m=JSON.parse(line),p=pending.get(m.id);if(p){clearTimeout(p.timer);pending.delete(m.id);m.error?p.reject(new Error(JSON.stringify(m.error))):p.resolve(m.result);}else events.push(m);}});
  const call=(method:string,params:unknown)=>new Promise<any>((resolve,reject)=>{const id=++next,timer=setTimeout(()=>reject(new Error("probe RPC timeout")),10000);pending.set(id,{resolve,reject,timer});child.stdin.write(JSON.stringify({id,method,params})+"\n");});
  const close=async()=>{for(const p of pending.values())clearTimeout(p.timer);await new Promise<void>(resolve=>{const timer=setTimeout(()=>{child.kill();resolve();},2000);child.once("exit",()=>{clearTimeout(timer);resolve();});child.stdin.end();});};
  try{await call("initialize",{clientInfo:{name:"team-isolation-probe",version:"1"},capabilities:{experimentalApi:true}});child.stdin.write('{"method":"initialized"}\n');return{call,close,events};}catch(e){await close();throw e;}
}

test("actual trusted SessionStart hook fires in positive control and owned runtime disables it",{timeout:30000},async t=>{
  const temp=resolve(process.env.TEMP!);assert.match(temp,/^D:\\team-scratch\\/i);const root=mkdtempSync(join(temp,"team-hooks-"));
  t.after(()=>{assert.ok(root.startsWith(temp+"\\"));rmSync(root,{recursive:true,force:true});});
  const home=join(root,"home"),project=join(root,"project");mkdirSync(home);mkdirSync(project);
  const sentinel=join(root,"sentinel.txt"),script=join(root,"sentinel.cjs");writeFileSync(script,`require('node:fs').writeFileSync(${JSON.stringify(sentinel)},'fired');process.stdout.write('{}');`);
  writeFileSync(join(home,"hooks.json"),JSON.stringify({hooks:{SessionStart:[{hooks:[{type:"command",command:`"${process.execPath}" "${script}"`}]}]}}));
  let probe=await rawProbe(home);let hooks:any[];
  try{const listing=await probe.call("hooks/list",{cwds:[home]});hooks=listing.data.flatMap((row:any)=>row.hooks);assert.ok(hooks.length>0);}
  finally{await probe.close();}
  writeFileSync(join(home,"config.toml"),'[features]\nhooks=true\n'+hooks!.map(h=>`[hooks.state.${JSON.stringify(h.key)}]\ntrusted_hash=${JSON.stringify(h.currentHash)}\n`).join(""));
  probe=await rawProbe(home);
  try{const trusted=await probe.call("hooks/list",{cwds:[home]});assert.ok(trusted.data.flatMap((row:any)=>row.hooks).every((hook:any)=>hook.trustStatus==="trusted"),JSON.stringify(trusted));
    const started=await probe.call("thread/start",{cwd:home,model:"gpt-6-astra",approvalPolicy:"never",sandbox:"read-only",environments:[]});
    await probe.call("turn/start",{threadId:started.thread.id,model:"gpt-6-astra",input:[{type:"text",text:"Local hook isolation fixture"}],approvalPolicy:"never",sandboxPolicy:{type:"readOnly"},environments:[]});
    for(let count=0;count<100&&!existsSync(sentinel);count++)await new Promise(resolve=>setTimeout(resolve,50));
    assert.ok(existsSync(sentinel),JSON.stringify(probe.events));assert.equal(readFileSync(sentinel,"utf8"),"fired");}
  finally{await probe.close();}
  unlinkSync(sentinel);
  const base={ready:true,run_id:"a".repeat(32),task_id:"b".repeat(32),role_snapshot:{effective_model:"gpt-6-astra",reasoning_effort:"low"}},digest=teamBytesDigest(canonicalJSON(base));
  let owned:{path:string,historyRaw:string}|undefined,modelCalls=0;
  let complete!:()=>void,rejectComplete!:(e:Error)=>void;
  const completed=new Promise<void>((resolve,reject)=>{complete=resolve;rejectComplete=reject;});void completed.catch(()=>{});
  const item={type:"message",id:"fixture-result",role:"assistant",content:[{type:"output_text",text:"local fixture done",annotations:[]}]};
  const sse=[{type:"response.created",response:{id:"fixture",status:"in_progress",output:[]}},{type:"response.output_item.added",output_index:0,item},{type:"response.output_item.done",output_index:0,item},{type:"response.completed",response:{id:"fixture",status:"completed",output:[item]}}].map(event=>`data: ${JSON.stringify(event)}\n\n`).join("");
  const runtime=new OwnedTeamAppServer({executable:process.env.TEAM_CODEX_EXECUTABLE!,accountHome:home,cwd:project,assertOwnerScope(){},toolDispatcher:{} as TeamOwnedToolDispatcher,
    historyJournal:{registerOwnedThread(_id,path,historyRaw){owned={path,historyRaw};},ownedThread:()=>owned,appendOwnedHistory(){},appendOwnedTurnHistory(){}},
    onNotification(method,params){if(method==="turn/completed"){const turn=params.turn as {status:string};turn.status==="completed"?complete():rejectComplete(new Error("fixture turn "+turn.status));}},
    onFailure:code=>rejectComplete(new Error(code)),
    provider:{grant:{run_id:base.run_id,task_id:base.task_id,grant_id:"c".repeat(32),grant_token:"fixture",client_instance_id:"client",model:"gpt-6-astra",reasoning_effort:"low",bundle_digest:digest},tools:[],assertAuthority(){},nextStepIdempotencyKey:()=>"fixture-step",forward:async()=>{modelCalls++;return new Response(sse,{headers:{"Content-Type":"text/event-stream","X-AiOpenTool-Team-Step-Id":"d".repeat(32)}});}}});
  try{await runtime.start();const thread=await runtime.createRoleThread({...base,bundle_digest:digest},"[]");await runtime.startTurn(thread,"Local hook isolation fixture");await completed;assert.equal(modelCalls,1);assert.equal(existsSync(sentinel),false,"trusted hook must remain disabled");}
  finally{await runtime.stop();}
});

import test from "node:test";
import assert from "node:assert/strict";
import {recoverVisibleTeamResults,type TeamSavedResultEntryPorts} from "../src/team/team-saved-result-entry";
import {TeamSavedResultController} from "../src/preload/team-saved-result-controller";
import type {TeamSavedResultStatus} from "../src/team/team-saved-result-contract";
const owner={accountScope:"a".repeat(64),generation:1,owner:{authority:"https://fixture.invalid",answerUserId:"test",relayUserId:"1"}};
const tick=()=>new Promise<void>(resolve=>setImmediate(resolve));
function fixture(){
  let active=true,requests=0;
  const p:TeamSavedResultEntryPorts={assertCurrent(){assert.ok(active,"view changed");},ownerScope:async()=>owner,
    assertScope:scope=>assert.equal(scope,owner),readThread:async id=>({id,sessionId:id,cwd:"D:/fixture",status:{type:"idle"}}),
    recover:async input=>{input.assertCurrent();requests++;return true;}};
  return {p,get requests(){return requests;},leave(){active=false;}};
}
test("visible entry passes only host-owned identity and physical root to recovery",async()=>{
  const f=fixture();assert.deepEqual(await recoverVisibleTeamResults(f.p,{threadId:"thread"},new AbortController().signal),{threadId:"thread",state:"checked"});assert.equal(f.requests,1);
});
for(const value of [null,{},[],{threadId:"thread",cwd:"D:/injected"},{threadId:"thread",runId:"injected"},{threadId:"../other"}])
  test("entry rejects renderer-supplied identities: "+JSON.stringify(value),async()=>{const f=fixture();await assert.rejects(recoverVisibleTeamResults(f.p,value,new AbortController().signal));assert.equal(f.requests,0);});
for(const point of ["owner","native","recovery"])test("navigation at "+point+" cannot show old result",async()=>{
  const f=fixture();if(point==="owner")f.p.ownerScope=async()=>{f.leave();return owner;};
  if(point==="native"){const read=f.p.readThread;f.p.readThread=async(...args)=>{const result=await read(...args);f.leave();return result;};}
  if(point==="recovery")f.p.recover=async()=>{f.leave();return true;};
  await assert.rejects(recoverVisibleTeamResults(f.p,{threadId:"thread"},new AbortController().signal),/view changed/);
});
test("wrong native identity never enters recovery",async()=>{
  for(const delta of [{id:"other"},{sessionId:"other"}]){const f=fixture(),read=f.p.readThread;f.p.readThread=async(...args)=>({...await read(...args),...delta});await assert.rejects(recoverVisibleTeamResults(f.p,{threadId:"thread"},new AbortController().signal),/thread_unavailable/);assert.equal(f.requests,0);}
});
test("cancellation after native read prevents result delivery",async()=>{
  const f=fixture(),abort=new AbortController(),read=f.p.readThread;f.p.readThread=async(...args)=>{const r=await read(...args);abort.abort();return r;};
  await assert.rejects(recoverVisibleTeamResults(f.p,{threadId:"thread"},abort.signal));assert.equal(f.requests,0);
});
test("ordinary unregistered thread stays invisible even while busy",async()=>{const f=fixture();f.p.readThread=async id=>({id,sessionId:id,cwd:"D:/fixture",status:{type:"active"}});f.p.recover=async input=>{assert.equal(input.nativeIdle,false);return false;};assert.equal(await recoverVisibleTeamResults(f.p,{threadId:"thread"},new AbortController().signal),null);});
test("same visit and concurrent retry send once; failure waits for explicit retry",async()=>{
  let calls=0,reject!:()=>void;const pages:Array<TeamSavedResultStatus|null>=[];
  const c=new TeamSavedResultController(()=>{calls++;return new Promise((_r,j)=>{reject=()=>j(Error("disconnected"));});},p=>pages.push(p));
  c.select("thread");c.select("thread");void c.retry();assert.equal(calls,1);reject();await tick();
  assert.deepEqual(pages.at(-1),{threadId:"thread",state:"needs_recovery"});c.select("thread");await tick();assert.equal(calls,1);
  void c.retry();assert.equal(calls,2);reject();await tick();c.reset();
});
test("switch account or thread discards in-flight private result",async()=>{
  const pending:Array<(p:TeamSavedResultStatus)=>void>=[],pages:Array<TeamSavedResultStatus|null>=[];
  const c=new TeamSavedResultController(()=>new Promise(r=>pending.push(r)),p=>pages.push(p));
  c.select("old");c.reset();c.select("new");pending[0]({threadId:"old",state:"checked"});await tick();assert.equal(pages.at(-1),null);
  pending[1]({threadId:"new",state:"checked"});await tick();assert.deepEqual(pages.at(-1),{threadId:"new",state:"checked"});
});

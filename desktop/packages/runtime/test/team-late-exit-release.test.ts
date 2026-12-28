import test from "node:test";
import assert from "node:assert/strict";
import { stopTeamRoleResources } from "../src/team/team-role-cleanup";
import { TeamOwnedProcessLifecycle } from "../src/team/team-owned-process-lifecycle";
import { OwnedTeamAppServer } from "../src/team/team-owned-app-server";
import { EventEmitter, once } from "node:events";
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";

function deferred<T>() { let resolve!: (value:T)=>void;const promise=new Promise<T>(r=>{resolve=r;});return {promise,resolve}; }
async function flush() { for(let n=0;n<30;n++)await Promise.resolve(); }

test("late genuine exit releases cleanup ownership without rewriting the original stop failure",async()=>{
  const late=deferred<any>();let joined=0,stops=0,closes=0;
  const ports={runtimeInstanceId:"owned",stopRuntime:async()=>{stops++;throw Error("team_app_server_exit_unobserved");},
    joinRuntime:()=>late.promise,stopBrokers:async()=>{},closeRuntime:()=>{closes++;},onJoined:()=>{joined++;}};
  const fact=await stopTeamRoleResources(ports),original=JSON.stringify(fact);
  assert.equal(fact.state,"unknown");assert.equal(fact.reason,"failed");assert.equal(joined,0);
  late.resolve({runtimeInstanceId:"owned",exitCode:0,signal:null,observedAtMs:Date.now()});await flush();
  assert.equal(joined,1,"actual exit must release the original cleanup owner despite the cached stop rejection");
  assert.equal(JSON.stringify(fact),original);assert.equal(stops,1);assert.equal(closes,1);
});

test("late exit cannot release another runtime or bypass an unfinished broker",async()=>{
  for(const wrong of [false,true]){
    const late=deferred<any>(),broker=deferred<void>();let joined=0;
    const work=stopTeamRoleResources({runtimeInstanceId:"owned",stopRuntime:async()=>{throw Error("exit_unobserved");},
      joinRuntime:()=>late.promise,stopBrokers:()=>broker.promise,closeRuntime:()=>{},onJoined:()=>{joined++;}});
    late.resolve({runtimeInstanceId:wrong?"other":"owned",exitCode:0,signal:null,observedAtMs:Date.now()});await flush();assert.equal(joined,0);
    broker.resolve();await work;await flush();assert.equal(joined,wrong?0:1);
  }
});

test("actual runtime join observes late child exit and original callbacks while stop remains rejected",async()=>{
  const child=new EventEmitter() as ChildProcessWithoutNullStreams;
  Object.assign(child,{pid:123,stdin:{end(){}},kill(){return true;}});
  const lifecycle=new TeamOwnedProcessLifecycle(child,"original");
  // Prototype construction avoids unrelated provider setup; stop/join/close
  // and lifecycle are production methods, child and callback ports synthetic.
  const runtime=Object.create(OwnedTeamAppServer.prototype) as any;
  const callbacks=deferred<void>();let closed=0;
  Object.assign(runtime,{runtimeInstanceId:"original",lifecycle,threads:new Map(),toolQueue:[],toolDrains:new Set([callbacks.promise]),
    pending:new Map(),provider:{close(){closed++;},join:async()=>{}},options:{}});
  await assert.rejects(lifecycle.stop(0,1),/exit_unobserved/);
  const stopped=runtime.stop();let joined=false;
  const joinedResult=runtime.joinStopped().then((exit:any)=>{joined=true;return exit;});
  child.emit("exit",7,null);await flush();assert.equal(joined,false,"child exit cannot discard original callbacks");
  callbacks.resolve();await assert.rejects(stopped,/exit_unobserved/);
  const exit=await joinedResult;assert.equal(exit.exitCode,7);assert.equal(exit.runtimeInstanceId,"original");
  await assert.rejects(runtime.stop(),/exit_unobserved/);assert.equal(closed,2);
});

test("stopping one real child leaves a second real child alive",{timeout:10000},async()=>{
  const make=()=>spawn(process.execPath,["-e","process.stdin.resume();process.stdout.write('READY');"],{stdio:"pipe",windowsHide:true});
  const owned=make(),other=make();
  const ownedLife=new TeamOwnedProcessLifecycle(owned,"owned"),otherLife=new TeamOwnedProcessLifecycle(other,"unrelated");
  try{
    await Promise.all([once(owned.stdout,"data"),once(other.stdout,"data")]);
    const observed=await ownedLife.stop();assert.equal((await ownedLife.join()).runtimeInstanceId,observed.runtimeInstanceId);
    assert.equal(otherLife.observedExit(),undefined);assert.equal(other.exitCode,null);assert.equal(other.killed,false);
  }finally{await Promise.all([ownedLife.stop(),otherLife.stop()]);}
});

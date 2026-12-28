import test from "node:test";
import assert from "node:assert/strict";
import {TeamPublicRuntime} from "../src/team/team-public-runtime";
import type {TeamOwnerScopeSnapshot} from "../src/team/team-owner-scope";

function fixture(){
  const events:string[]=[],scope={accountScope:"a".repeat(64)} as TeamOwnerScopeSnapshot;
  const runtime=Object.create(TeamPublicRuntime.prototype) as TeamPublicRuntime;
  const session=(name:string,fail=false)=>({binding:{ownerScope:scope,threadId:"thread"},session:{
    cancel:async()=>{events.push("cancel-"+name);if(fail)throw Error("save-failed");},
    freezeAuthorization:()=>{events.push("freeze-"+name);if(fail)throw Error("save-failed");}}});
  Object.assign(runtime,{ports:{assertScope(){}},sideQueues:new Map(),sessions:new Map([["first",session("first",true)],["second",session("second")]]),
    registries:new Map([[scope.accountScope,{suppressHandoffRecovery(){events.push("persist-stop");throw Error("db-busy");},freezeAuthorization(){events.push("registry-freeze");}}]])});
  return{runtime,scope,events};
}
test("cancel propagation survives stop persistence failure and reaches every session",async()=>{
  const f=fixture();await assert.rejects(f.runtime.cancelNativeThread(f.scope,"thread"),/team_stop_incomplete/);
  assert.deepEqual(f.events,["persist-stop","cancel-first","cancel-second"]);
});
test("authorization freeze propagation survives one journal failure and reaches every registry",()=>{
  const f=fixture();assert.throws(()=>f.runtime.freezeAuthorization("1"),/team_grant_request_freeze_incomplete/);
  assert.deepEqual(f.events,["freeze-first","freeze-second","registry-freeze"]);
});

import test from "node:test";
import assert from "node:assert/strict";
import { TeamProjectRoleResidents } from "../src/team/team-project-role-residents";
import type { TeamDispatchInboxScope } from "../src/team/team-dispatch-inbox-store";

const scope = {accountScope:"account",projectId:"project",physicalWorkspaceId:"directory",workspaceId:"workspace",workspaceEpoch:"epoch",authGeneration:"auth",runId:"run",sessionId:"session",threadId:"thread"} as TeamDispatchInboxScope;
const tick=()=>new Promise<void>(resolve=>setImmediate(resolve));
test("two resident roles serialize their own cross-session inbox and retain independent execution",async()=>{
 const actors=new TeamProjectRoleResidents(),signal=new AbortController().signal,events:string[]=[];
 let release!:()=>void;
 const first=actors.deliver(scope,"assistant","first",signal,()=>{},async()=>{events.push("first-start");await new Promise<void>(r=>release=r);events.push("first-end");});
 const duplicate=actors.deliver(scope,"assistant","first",signal,()=>{},async()=>{throw Error("duplicate executed");});
 assert.equal(first,duplicate);
 const second=actors.deliver({...scope,runId:"another-run",sessionId:"another-session"},"assistant","second",signal,()=>{},async()=>{events.push("second");});
 const expert=actors.deliver(scope,"technical_expert","review",signal,()=>{},async()=>{events.push("expert");});
 await expert;assert.deepEqual(events,["first-start","expert"]);
 assert.equal(actors.observations(scope)[0].pending,2);
 release();await Promise.all([first,second]);await tick();assert.deepEqual(events,["first-start","expert","first-end","second"]);
 assert.deepEqual(actors.observations(scope).map(x=>x.pending),[0,0]);
});
test("queued work rechecks revocation and failed role work does not poison other messages",async()=>{
 const actors=new TeamProjectRoleResidents(),active=new AbortController(),queued=new AbortController();let release!:()=>void,executed=false;
 const first=actors.deliver(scope,"assistant","1",active.signal,()=>{},()=>new Promise<void>(r=>release=r));await tick();
 const next=actors.deliver(scope,"assistant","2",queued.signal,()=>{},async()=>{executed=true;});
 const rejected=assert.rejects(next,/paused/);queued.abort(Error("paused"));release();await first;await rejected;assert.equal(executed,false);
 await actors.deliver(scope,"assistant","3",active.signal,()=>{},async()=>{executed=true;});assert.equal(executed,true);
});
test("different projects do not share a role mailbox",async()=>{
 const actors=new TeamProjectRoleResidents(),signal=new AbortController().signal;let release!:()=>void;
 const held=actors.deliver(scope,"assistant","same-id",signal,()=>{},()=>new Promise<void>(r=>release=r));await tick();
 let other=false;await actors.deliver({...scope,projectId:"other"},"assistant","same-id",signal,()=>{},async()=>{other=true;});assert.equal(other,true);release();await held;
});

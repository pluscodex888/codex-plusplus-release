import { test } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { parseVerifiedTeamOwnerScope, teamOwnerAccountScope, TeamOwnerScopeSession } from "../src/team/team-owner-scope";
import { TeamReadMultiplexer } from "../src/team/team-read-client";
import { encodeTeamReadRequest, type TeamReadResponse } from "../src/team/team-read-protocol";
import { AiOpenToolBridgeSidecarClient } from "../src/aiopentool-bridge-sidecar";

function capability(owner:unknown={authority:"https://relay.example/v1",answer_user_id:"answer-user",relay_user_id:"9223372036854775807"}):TeamReadResponse{return {status:200,body:JSON.stringify({success:true,data:{protocol:"team-read/v1",read_enabled:true,execution_enabled:false,owner_scope:owner}})};}

test("verified owner scope preserves exact relay ID and excludes credentials",()=>{
 const owner=parseVerifiedTeamOwnerScope(capability());assert.equal(owner.relayUserId,"9223372036854775807");assert.equal(owner.answerUserId,"answer-user");
 for(const scope of [undefined,{}, {authority:"https://sample:invalid@relay.example/v1",answer_user_id:"answer-user",relay_user_id:"1"},{authority:"https://relay.example/v1?key=x",answer_user_id:"answer-user",relay_user_id:"1"},{authority:"https://relay.example/v1",answer_user_id:"answer-user",relay_user_id:1}])assert.throws(()=>parseVerifiedTeamOwnerScope(capability(scope??{})));
 const partition=teamOwnerAccountScope(owner);assert.match(partition,/^[a-f0-9]{64}$/);assert.notEqual(partition,teamOwnerAccountScope({...owner,relayUserId:"1"}));assert.notEqual(partition,teamOwnerAccountScope({...owner,answerUserId:"other"}));assert.notEqual(partition,teamOwnerAccountScope({...owner,authority:"https://other.example/v1"}));
});

test("owner scope coalesces reads, survives relogin in same durable directory, and rejects stale identity",async()=>{
 const session=new TeamOwnerScopeSession();let calls=0;const transport={teamRead:async()=>{calls++;return capability();}};
 const [first,second]=await Promise.all([session.refresh(transport),session.refresh(transport)]);assert.equal(first,second);assert.equal(calls,1);assert.equal(session.isCurrent(first),true);
 session.invalidate();assert.equal(session.isCurrent(first),false);const relogin=await session.refresh(transport);assert.equal(relogin.accountScope,first.accountScope);assert.notEqual(relogin.generation,first.generation);
 let complete!:(response:TeamReadResponse)=>void;session.invalidate();const pending=session.refresh({teamRead:()=>new Promise(resolve=>{complete=resolve;})});session.invalidate();complete(capability());await assert.rejects(pending,/stale/);assert.equal(session.snapshot(),undefined);
});

test("method80 discovery has independent slots, exact collector, and method81 abort",async()=>{
 const sent:{id:string;method:number}[]=[];const mux=new TeamReadMultiplexer((id,method)=>sent.push({id,method}));const abort=new AbortController();
 const pending=mux.request("capabilities",undefined,abort.signal);const rejected=assert.rejects(pending);abort.abort();await rejected;assert.equal(sent.at(-1)?.method,81);
 const complete=mux.request("capabilities");const id=sent.at(-1)!.id;
 mux.accept({requestId:id,method:82,eventType:"json",upstreamStatus:200,data:Buffer.from("ignored"),final:true});
 mux.accept({requestId:id,method:80,eventType:"json",upstreamStatus:200,data:Buffer.from(capability().body),final:true});assert.equal(parseVerifiedTeamOwnerScope(await complete).answerUserId,"answer-user");mux.close();
});

test("Windows scope reaches method80 worker endpoint and reset invalidates the authenticated snapshot",async()=>{
 const requests:string[]=[];let fixtureError:unknown;
 const server=createServer(async(req,res)=>{try{
  requests.push(req.url!);assert.equal(req.headers["x-codexpp-bridge-local-token"],"fixture-local");res.setHeader("Content-Type","application/json");
  if(req.url==="/_codexpp/team/capabilities"){assert.equal(req.method,"GET");res.end(JSON.stringify({capabilities:[]}));return;}
  assert.equal(req.url,"/_codexpp/team/read");const chunks:Buffer[]=[];for await(const chunk of req)chunks.push(Buffer.from(chunk));
  assert.deepEqual(Buffer.concat(chunks),Buffer.from(encodeTeamReadRequest("capabilities")));res.end(capability().body);
 }catch(error){fixtureError=error;res.statusCode=500;res.end("fixture failed");}});
 await new Promise<void>(resolve=>server.listen(0,"127.0.0.1",resolve));const address=server.address();assert.ok(address&&typeof address==="object");
 const client=new AiOpenToolBridgeSidecarClient({teamContextEnabled:true,sidecar:{bridgeLocalEndpoint:async()=>({host:"127.0.0.1",port:address.port,localToken:"fixture-local"})} as never,baseURL:"https://relay.example/v1",statePath:"fixture-state",keyFile:"fixture-key",deviceID:"fixture",clientVersion:"test",platform:"windows",route:()=>({route:"direct"})});
 try{const snapshot=await client.teamAccountScope(AbortSignal.timeout(3000));assert.equal(fixtureError,undefined);assert.deepEqual(requests,["/_codexpp/team/capabilities","/_codexpp/team/read"]);assert.equal(snapshot.owner.relayUserId,"9223372036854775807");assert.equal(client.isTeamAccountScopeCurrent(snapshot),true);client.clear();assert.equal(client.isTeamAccountScopeCurrent(snapshot),false);}finally{server.closeAllConnections();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});

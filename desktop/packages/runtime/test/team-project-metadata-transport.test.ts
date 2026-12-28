import test from "node:test";
import assert from "node:assert/strict";
import {createServer} from "node:http";
import {AiOpenToolBridgeClient} from "../src/aiopentool-bridge-client";
import {AiOpenToolBridgeSidecarClient} from "../src/aiopentool-bridge-sidecar";
import {TEAM_PROJECT_METADATA_PROTOCOL,encodeTeamControl,type TeamControlRequest} from "../src/team/team-control-protocol";
import {typedTeamClient} from "../src/team/team-control-client";
import {parseTeamProjectOwnerScope} from "../src/team/team-owner-scope";

const identity=JSON.stringify({success:true,data:{protocol:TEAM_PROJECT_METADATA_PROTOCOL,project_metadata_enabled:true,owner_scope:{authority:"https://relay.test/v1",answer_user_id:"owner",relay_user_id:"101"}}});
const expected:TeamControlRequest[]=[{action:"project_capabilities"},{action:"project_list",body:Buffer.from('{"limit":1}')},{action:"project_workspace_bind",projectId:"1".repeat(32),body:Buffer.from('{"confirm_binding":true}')},{action:"project_resident_setting",projectId:"1".repeat(32),body:Buffer.from('{"enabled":false}')}];

test("metadata identity is strict and has no selectors/body",()=>{
 assert.equal(parseTeamProjectOwnerScope({status:200,body:Buffer.from(identity)}).answerUserId,"owner");
 for(const body of [identity.replace(TEAM_PROJECT_METADATA_PROTOCOL,"team-read/v1"),identity.replace('"project_metadata_enabled":true','"project_metadata_enabled":false')]) assert.throws(()=>parseTeamProjectOwnerScope({status:200,body:Buffer.from(body)}));
 for(const extra of [{body:Buffer.from("{}")},{runId:"1".repeat(32)},{projectId:"1".repeat(32)},{taskId:"1".repeat(32)},{afterSequence:"1"}]) assert.throws(()=>encodeTeamControl({action:"project_capabilities",...extra}));
});

async function exercise(client:AiOpenToolBridgeClient|AiOpenToolBridgeSidecarClient){
 const scope=await client.teamAccountScope();assert.equal(scope.owner.answerUserId,"owner");await client.teamAccountScope();
 assert.deepEqual(await client.teamContextCapabilities(),[TEAM_PROJECT_METADATA_PROTOCOL]);
 for(const req of expected.slice(1)) await typedTeamClient(client)(req.action,req.body,req.projectId ? {projectId:req.projectId} : {});
 for(const action of ["run_start","project_adopt","grant_issue","operation_admit","run_get","operation_result"] as const) await assert.rejects(client.teamControl({action,body:Buffer.from("{}")}),/disabled/);
 await assert.rejects(client.teamRead("capabilities"),/disabled/);
 await assert.rejects(typedTeamClient(client)("run_start",Buffer.from("{}")),/not_negotiated/);
}

test("Linux public client supports metadata with all work switches closed",async()=>{
 const client=new AiOpenToolBridgeClient({teamContextEnabled:false,teamResultRecoveryEnabled:false,baseURL:"https://unused.test",deviceID:"device",clientVersion:"test",platform:"linux"});
 const seen:TeamControlRequest[]=[];
 const connection={teamProjectMetadataNegotiated:true,teamContextNegotiated:false,teamResultRecoveryNegotiated:false,teamControls:{request:async(req:TeamControlRequest)=>{seen.push(req);return {status:200,body:Buffer.from(identity)};}}};
 client["ensureConnection"]=(async()=>connection) as never;
 await exercise(client);assert.deepEqual(seen,expected);
 connection.teamProjectMetadataNegotiated=false;
 await assert.rejects(client.teamControl(expected[0]),/metadata_not_negotiated/);assert.equal(seen.length,4);
});

test("Windows sidecar public client supports metadata with all work switches closed",async()=>{
 let received=0;
 const server=createServer(async(req,res)=>{
  try {
   assert.equal(req.headers["x-codexpp-bridge-local-token"],"fixture-local");
   if(req.url==="/_codexpp/team/capabilities"){res.end(JSON.stringify({capabilities:[TEAM_PROJECT_METADATA_PROTOCOL]}));return;}
   assert.equal(req.url,"/_codexpp/team/control");
   const config=JSON.parse(Buffer.from(String(req.headers["x-codexpp-bridge-config"]),"base64url").toString());
   assert.ok(!config.team_context_enabled&&!config.team_result_recovery_enabled);
   const chunks:Buffer[]=[];for await(const chunk of req) chunks.push(Buffer.from(chunk));
   assert.deepEqual(Buffer.concat(chunks),Buffer.from(encodeTeamControl(expected[received++])));res.end(identity);
  }catch(error){res.statusCode=500;res.end(String(error));}
 });
 await new Promise<void>(resolve=>server.listen(0,"127.0.0.1",resolve));const address=server.address();assert.ok(address&&typeof address==="object");
 const client=new AiOpenToolBridgeSidecarClient({teamContextEnabled:false,teamResultRecoveryEnabled:false,sidecar:{bridgeLocalEndpoint:async()=>({host:"127.0.0.1",port:address.port,localToken:"fixture-local"})} as never,baseURL:"https://unused.test",statePath:"fixture-state",keyFile:"fixture-key",deviceID:"device",clientVersion:"test",platform:"windows",route:()=>({route:"direct"})});
 try {await exercise(client);assert.equal(received,4);}finally{server.closeAllConnections();await new Promise<void>((resolve,reject)=>server.close(e=>e?reject(e):resolve()));}
});

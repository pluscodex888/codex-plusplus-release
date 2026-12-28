import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { AiOpenToolBridgeClient } from "../src/aiopentool-bridge-client";
import { AiOpenToolBridgeSidecarClient } from "../src/aiopentool-bridge-sidecar";
import { encodeTeamControl, type TeamControlRequest } from "../src/team/team-control-protocol";
import { parseTeamRecoveryOwnerScope } from "../src/team/team-owner-scope";
import { typedTeamClient } from "../src/team/team-control-client";

const runId = "1".repeat(32);
const owner = { authority:"https://relay.test/v1", answer_user_id:"account", relay_user_id:"101" };
const identity = JSON.stringify({success:true,data:{protocol:"team-result-recovery/v1",result_recovery_enabled:true,owner_scope:owner}});

test("recovery identity rejects a discovery response and unavailable identity", () => {
  assert.equal(parseTeamRecoveryOwnerScope({status:200,body:Buffer.from(identity)}).answerUserId,"account");
  for (const body of [identity.replace("team-result-recovery/v1","team-read/v1"), identity.replace('"result_recovery_enabled":true','"result_recovery_enabled":false')]) {
    assert.throws(()=>parseTeamRecoveryOwnerScope({status:200,body:Buffer.from(body)}));
  }
  assert.throws(()=>parseTeamRecoveryOwnerScope({status:403,body:Buffer.from(identity)}));
  assert.throws(()=>encodeTeamControl({action:"recovery_capabilities",runId}));
  assert.throws(()=>encodeTeamControl({action:"recovery_capabilities",body:Buffer.from("{}")}));
});

test("direct client uses only negotiated recovery controls while full context is closed",async()=>{
  const client=new AiOpenToolBridgeClient({teamResultRecoveryEnabled:true,teamContextEnabled:false,baseURL:"https://unused.test",deviceID:"device",clientVersion:"test",platform:"linux"});
  const seen:TeamControlRequest[]=[];
  // Explicit transport substitute; exercises actual public selection, identity
  // cache and permission checks. Real encrypted handshake is tested at gateway.
  const connection={teamContextNegotiated:false,teamResultRecoveryNegotiated:true,teamControls:{request:async(request:TeamControlRequest)=>{seen.push(request);return {status:200,body:Buffer.from(identity)};}}};
  client["ensureConnection"]=(async()=>connection) as never;
  const scope=await client.teamAccountScope();assert.equal(scope.owner.answerUserId,"account");
  await client.teamAccountScope();assert.equal(seen.length,1);
  await typedTeamClient(client)("run_get",undefined,{runId});
  const body=Buffer.from('{\n"unchanged":true}');
  await typedTeamClient(client)("operation_result",body,{runId});assert.equal(seen[2].body,body);
  assert.deepEqual(await client.teamContextCapabilities(),["team-result-recovery/v1"]);
  await assert.rejects(typedTeamClient(client)("run_start",body),/not_negotiated/);
  await assert.rejects(client.teamRead("capabilities"),/disabled/);
  for(const action of ["run_start","grant_issue","operation_admit","project_adopt"] as const) await assert.rejects(client.teamControl({action,runId,body}),/disabled/);
  assert.equal(seen.length,3);
  connection.teamResultRecoveryNegotiated=false;
  await assert.rejects(client.teamControl({action:"run_get",runId}),/recovery_only/);
  assert.equal(seen.length,3);
});

test("Windows consumer config and owner query use recovery-only authenticated local transport",async()=>{
  let requests=0;let config:Record<string,unknown>|undefined;
  const expected=[{action:"recovery_capabilities"},{action:"run_get",runId},{action:"operation_result",runId,body:Buffer.from("{}")}] as TeamControlRequest[];
  const server=createServer(async(req,res)=>{
    if (req.url === "/_codexpp/reset") {res.end("{}");return;}
    if (req.url === "/_codexpp/team/capabilities") {res.setHeader("Content-Type","application/json");res.end(JSON.stringify({capabilities:["team-result-recovery/v1"]}));return;}
    try {
    assert.equal(req.url,"/_codexpp/team/control");
    assert.equal(req.headers["x-codexpp-bridge-local-token"], "test-local-only");
    config=JSON.parse(Buffer.from(String(req.headers["x-codexpp-bridge-config"]),"base64url").toString());
    const chunks:Buffer[]=[];for await(const chunk of req)chunks.push(Buffer.from(chunk));
    assert.deepEqual(Buffer.concat(chunks),Buffer.from(encodeTeamControl(expected[requests++])));
    res.setHeader("Content-Type","application/json");res.end(identity);
    } catch (error) {res.statusCode=500;res.end(String(error));}
  });
  await new Promise<void>(resolve=>server.listen(0,"127.0.0.1",resolve));const address=server.address();assert.ok(address&&typeof address==="object");
  const client=new AiOpenToolBridgeSidecarClient({teamResultRecoveryEnabled:true,teamContextEnabled:false,sidecar:{bridgeLocalEndpoint:async()=>{
    return {host:"127.0.0.1",port:address.port,localToken:"test-local-only"};
  }} as never,baseURL:"https://unused.test",statePath:"fixture-state",keyFile:"fixture-key",deviceID:"device",clientVersion:"test",platform:"windows",route:()=>({route:"direct"})});
  try {
    const scope=await client.teamAccountScope();assert.equal(scope.owner.answerUserId,"account");
    assert.equal(config?.team_result_recovery_enabled,true);assert.equal(config?.team_context_enabled,undefined);
    await typedTeamClient(client)("run_get",undefined,{runId});await typedTeamClient(client)("operation_result",expected[2].body,{runId});
    await assert.rejects(typedTeamClient(client)("run_start",Buffer.from("{}")),/not_negotiated/);
    await assert.rejects(client.teamRead("capabilities"),/disabled/);
    await assert.rejects(client.teamControl({action:"run_start",body:Buffer.from("{}")}),/disabled/);
    assert.equal(requests,3);client.clear();assert.equal(client.isTeamAccountScopeCurrent(scope),false);
  }finally{server.closeAllConnections();await new Promise<void>((resolve,reject)=>server.close(e=>e?reject(e):resolve()));}
});

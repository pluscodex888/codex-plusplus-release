import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { AiOpenToolBridgeSidecarClient } from "../src/aiopentool-bridge-sidecar";
import { PublicTeamTurnAdapter, REQUIRED_TEAM_CAPABILITIES } from "../src/team/public-team-turn-adapter";

test("same client ordinary HTTP survives old or closed team service without reset", async t => {
 for (const status of [404,503,200]) for (const enabled of [false,true]) {
  await t.test(`team status ${status}, local enabled ${enabled}`,async()=>{
   const input=JSON.stringify({model:"gpt-6.1-sol",input:[{role:"user",content:"same session input"}],stream:true});
   const reply='data: {"type":"response.output_text.delta","delta":"fixture response"}\n\ndata: [DONE]\n\n';
   const requests:{url:string;body:string}[]=[];
   const server=createServer((req,res)=>{
    const chunks:Buffer[]=[];req.on("data",c=>chunks.push(Buffer.from(c)));req.on("end",()=>{
     const body=Buffer.concat(chunks).toString();requests.push({url:req.url!,body});
     if(req.url==="/v1/responses") {res.writeHead(200,{"Content-Type":"text/event-stream"});res.end(reply);return}
     if(req.url==="/_codexpp/team/capabilities") {res.writeHead(status,{"Content-Type":"application/json"});res.end(JSON.stringify({capabilities:["team-context/v999"]}));return}
     res.writeHead(404);res.end("fixture unsupported");
    });
   });
   await new Promise<void>(resolve=>server.listen(0,"127.0.0.1",resolve));const address=server.address();assert.ok(address&&typeof address!=="string");
   const client=new AiOpenToolBridgeSidecarClient({sidecar:{bridgeLocalEndpoint:async()=>({host:"127.0.0.1",port:address.port,localToken:"a".repeat(64)})} as any,
    baseURL:"https://fixture.invalid",statePath:"D:/team-scratch/fixture-unused-config.json",keyFile:"D:/team-scratch/fixture-unused-key",
    deviceID:"compatibility-fixture",clientVersion:"2.10.3",platform:"windows",teamContextEnabled:enabled,route:()=>({route:"direct"})});
   const adapter=new PublicTeamTurnAdapter({requiredCapabilities:()=>REQUIRED_TEAM_CAPABILITIES,allowTrustedPreparation:()=>true,
    transport:()=>client,ownerScope:async()=>assert.fail("unsupported team should not read account scope"),assertOwnerScope:()=>{},prepare:async()=>assert.fail("unsupported team must not prepare task")});
   try {
    const ordinary=async()=>{const response=await client.fetch("/v1/responses",{method:"POST",body:input});assert.equal(response.status,200);assert.equal(await response.text(),reply)};
    await ordinary();
    if(status===200) assert.deepEqual(await client.teamContextCapabilities(),[]);
    else await assert.rejects(client.teamContextCapabilities(),/team_protocol_not_negotiated/);
    if(!enabled) await assert.rejects(client.teamRead("instances"),/team_context_disabled/);
    const team=await adapter.handle({request:{model:"team:fixture",stream:true},rawBody:"{}",compact:false,signal:new AbortController().signal});
    assert.ok(team&&team.status>=400);assert.equal(client.hasActiveRequests(),false);
    await ordinary();
    assert.deepEqual(requests.filter(r=>r.url==="/v1/responses").map(r=>r.body),[input,input]);
    assert.equal(requests.filter(r=>r.url==="/_codexpp/team/control").length,0);
    assert.equal(await adapter.handle({request:{model:"gpt-6.1-sol"},rawBody:input,compact:false,signal:new AbortController().signal}),null);
   } finally {client.clear();server.closeAllConnections();await new Promise<void>((resolve,reject)=>server.close(err=>err?reject(err):resolve()))}
  });
 }
});

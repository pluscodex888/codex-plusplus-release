import test from "node:test";
import assert from "node:assert/strict";
import { parse } from "protobufjs";
import { encodeTeamControl, validateTeamControl, type TeamControlRequest } from "../src/team/team-control-protocol";
import { typedTeamClient, TeamControlMultiplexer } from "../src/team/team-control-client";

const runId="a".repeat(32),candidateId="b".repeat(32),body=Buffer.from('{\n"schema":"team-visual-handoff-recovery/v1","commit_id":"'+"c".repeat(32)+'","context_receipt_id":"'+"d".repeat(32)+'","file_digest":"'+"e".repeat(64)+'"}\n');
const requests:TeamControlRequest[]=[{action:"handoff_visual_recovery_get",runId,candidateId},{action:"handoff_visual_recovery_record",runId,candidateId,body}];
test("withdrawn saved-fact actions preserve existing eleven protobuf fields and exact request bytes",()=>{
  const type=parse('syntax="proto3";message C {uint32 version=1;string action=2;string project=3;string run=4;string candidate=5;bytes body=6;uint64 after=7;string task=8;string artifact=9;string bridge=10;string receipt=11;}').root.lookupType("C");
  for(const request of requests){const decoded=type.toObject(type.decode(encodeTeamControl(request)),{defaults:true,longs:String});assert.equal(decoded.version,1);assert.equal(decoded.action,request.action);assert.equal(decoded.run,runId);assert.equal(decoded.candidate,candidateId);assert.equal(decoded.after,"0");
    for(const field of ["project","task","artifact","bridge","receipt"])assert.equal(decoded[field],"");assert.deepEqual(Buffer.from(decoded.body),request.body??Buffer.alloc(0));}
});
test("saved-fact fixed selectors and 4096-byte record limit do not widen ordinary ACK",()=>{
  for(const request of requests){for(const key of ["projectId","taskId","artifactId","bridgeId","contextReceiptId"])assert.throws(()=>validateTeamControl({...request,[key]:runId}));
    for(const key of ["runId","candidateId"])for(const value of [undefined,"",runId+"\n","A".repeat(32),"../else?x=1"])assert.throws(()=>validateTeamControl({...request,[key]:value}));
    assert.throws(()=>validateTeamControl({...request,afterSequence:"1"}));}
  for(const length of [1,4096])validateTeamControl({...requests[1],body:Buffer.alloc(length)});
  for(const length of [0,4097])assert.throws(()=>validateTeamControl({...requests[1],body:Buffer.alloc(length)}));
  assert.throws(()=>validateTeamControl({...requests[1],body:undefined}));validateTeamControl({...requests[0],body:Buffer.alloc(0)});assert.throws(()=>validateTeamControl({...requests[0],body:Buffer.from(" ")}));
  validateTeamControl({action:"handoff_ack",runId,candidateId,body:Buffer.alloc(4097)});
});
test("negotiation, conflict and lost ACK never auto-repeat record",async()=>{
  let calls=0;const disabled=typedTeamClient({teamContextCapabilities:async()=>[],teamControl:async()=>{calls++;throw Error("unexpected");}});
  for(const {action,body,...selectors}of requests)await assert.rejects(disabled(action,body,selectors),/not_negotiated/);assert.equal(calls,0);
  const raw=Buffer.from('{\n"success":false,"error":{"code":"team_handoff_recovery_required"}}\n');const client=typedTeamClient({teamContextCapabilities:async()=>["team-context/v1"],teamControl:async r=>{calls++;assert.deepEqual(r.body,body);return{status:409,body:raw};}});
  const response=await client(requests[1].action,body,{runId,candidateId});assert.equal(response.status,409);assert.deepEqual(response.body,raw);assert.equal(calls,1);
  const sent:unknown[]=[];const mux=new TeamControlMultiplexer((...args)=>sent.push(args));const pending=mux.request(requests[1]);mux.close(Error("lost ACK"));await assert.rejects(pending,/lost ACK/);assert.equal(sent.length,1);
});

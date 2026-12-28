import test from "node:test";
import assert from "node:assert/strict";
import {verifyTeamNotForwardedObservation} from "../src/team/team-not-forwarded-recovery";
import type {TeamRoleAttempt} from "../src/team/team-role-attempt-store";
const attempt={seed:{runId:"run",taskId:"task",runVersion:2,workerEpoch:2},grant:{binding:{grantId:"a".repeat(32)}}} as TeamRoleAttempt;
const receipt={schema:"team-role-not-forwarded-reconciliation/v1",state:"failed",run_state:"paused",task_state:"running",actual_quota:0,
 next_action:"await_explicit_same_task_continuation",released_quota:500,source_event_sequence:91,receipt_sequence:92,
 step_id:"b".repeat(32),claim_id:"c".repeat(32),grant_id:"a".repeat(32),evidence_digest:"d".repeat(64),request_digest:"e".repeat(64),wire_digest:"f".repeat(64),
 run_id:"run",task_id:"task",run_version:2,worker_epoch:2};
const observation={requestKey:"request",status:500,complete:true,stepId:null,body:JSON.stringify({error:{code:"upstream_error",message:"do request failed"}})};
for(const status of [403,500])test(`verified no-forward receipt accepts original HTTP ${status} without importing server internals`,()=>{
 assert.doesNotThrow(()=>verifyTeamNotForwardedObservation(receipt,attempt,{...observation,status},"request"));
});
for(const [name,change] of Object.entries({incomplete:{complete:false},success:{status:200},unknownStatus:{status:0},stepObserved:{stepId:"b".repeat(32)},wrongRequest:{requestKey:"other"},missingError:{body:"{}"}}))
 test(`no-forward rejects ${name}`,()=>assert.throws(()=>verifyTeamNotForwardedObservation(receipt,attempt,{...observation,...change},"request")));
test("an HTTP failure without the exact server receipt never permits continuation",()=>{
 assert.throws(()=>verifyTeamNotForwardedObservation({},attempt,observation,"request"));
 assert.throws(()=>verifyTeamNotForwardedObservation({...receipt,task_id:"other"},attempt,observation,"request"));
 assert.throws(()=>verifyTeamNotForwardedObservation({...receipt,actual_quota:1},attempt,observation,"request"));
});

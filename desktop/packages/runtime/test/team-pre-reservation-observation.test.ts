import test from "node:test";
import assert from "node:assert/strict";
import {teamBytesDigest} from "../src/team/team-context-protocol";
import {verifyTeamNotForwardedObservation,teamTransportRecoveryAuthority} from "../src/team/team-not-forwarded-recovery";
import type {TeamRoleAttempt} from "../src/team/team-role-attempt-store";
const attempt={seed:{runId:"run",taskId:"task",runVersion:1,workerEpoch:1},grant:{binding:{grantId:"a".repeat(32)}}} as TeamRoleAttempt;
const observation={requestKey:"original-request",status:503,complete:true,stepId:null,body:JSON.stringify({error:{code:"session_creation_admission_unavailable"}})};
const receipt={schema:"team-role-pre-reservation-reconciliation/v1",state:"not_created",run_state:"paused",task_state:"running",actual_quota:0,released_quota:0,
 next_action:"await_explicit_same_task_continuation",source_event_sequence:21,receipt_sequence:22,
 step_id:"",claim_id:"",grant_id:"a".repeat(32),evidence_digest:"b".repeat(64),request_digest:"c".repeat(64),wire_digest:"c".repeat(64),
 original_request_key:"original-request",response_digest:teamBytesDigest(observation.body),run_id:"run",task_id:"task",run_version:1,worker_epoch:1};
test("pre-reservation failure uses an explicit empty step, exact old request and response",()=>{
 assert.doesNotThrow(()=>verifyTeamNotForwardedObservation(receipt,attempt,observation,"original-request"));
});
for(const [name,change] of Object.entries({fakeStep:{step_id:"f".repeat(32)},fakeClaim:{claim_id:"f".repeat(32)},claimedRelease:{released_quota:1},wrongKey:{original_request_key:"other"},wrongResponse:{response_digest:"f".repeat(64)},otherTask:{task_id:"other"},legacySchema:{schema:"team-role-not-forwarded-reconciliation/v1"}}))
 test(`pre-reservation rejects ${name}`,()=>assert.throws(()=>verifyTeamNotForwardedObservation({...receipt,...change},attempt,observation,"original-request")));
test("pre-reservation rejects incomplete and changed local failure bytes",()=>{
 for(const change of [{complete:false},{body:observation.body+" "},{stepId:"f".repeat(32)},{status:200}])
  assert.throws(()=>verifyTeamNotForwardedObservation(receipt,attempt,{...observation,...change},"original-request"));
});
test("empty model step is allowed only for the explicit pre-reservation grant schema",()=>{
 const a={schema:"team-role-pre-reservation-continuation/v1",state:"prepared",original_step_id:"",original_grant_id:"a".repeat(32),evidence_digest:"b".repeat(64),recovery_key:"c".repeat(64),id:"c".repeat(64),
  original_request_key:"old",new_request_key:"new",client_attempt_id:"attempt",native_thread_id:"thread",activation_nonce:"nonce",receipt_sequence:22,run_version:1,worker_epoch:1,task_revision:1,deadline:123};
 assert.ok(teamTransportRecoveryAuthority(a));
 assert.throws(()=>teamTransportRecoveryAuthority({...a,schema:"team-role-not-forwarded-continuation/v1"}));
 assert.throws(()=>teamTransportRecoveryAuthority({...a,original_step_id:"f".repeat(32)}));
});

import test from 'node:test';
import assert from 'node:assert/strict';
import {canonicalJSON,teamBytesDigest} from '../src/team/team-context-protocol';
import {verifyTeamNotForwardedObservation} from '../src/team/team-not-forwarded-recovery';
import type {TeamRoleAttempt} from '../src/team/team-role-attempt-store';
const history='{"pending":"original-request","items":[]}';
const attempt={id:'attempt',seed:{runId:'run',taskId:'task',runVersion:1,workerEpoch:1},
 grant:{binding:{grantId:'a'.repeat(32)}},runtime:{runtimeInstanceId:'runtime',nativeThreadId:'thread'},
 stopped:{exitCode:0},cleanup:{state:'complete'}} as TeamRoleAttempt;
const local={schema:'closed-local-adapter-before-send/v1',client_attempt_id:'attempt',runtime_instance_id:'runtime',native_thread_id:'thread',
 history_sha256:teamBytesDigest(history),stopped_sha256:teamBytesDigest(canonicalJSON({runtime:attempt.runtime,stopped:attempt.stopped,cleanup:attempt.cleanup})),
 adapter_sha256:'a'.repeat(64),failure_evidence_sha256:'b'.repeat(64)};
const receipt={schema:'team-role-pre-reservation-reconciliation/v1',state:'not_created',run_state:'paused',task_state:'running',actual_quota:0,released_quota:0,
 next_action:'await_explicit_same_task_continuation',source_event_sequence:7,receipt_sequence:8,step_id:'',claim_id:'',grant_id:'a'.repeat(32),
 evidence_digest:'c'.repeat(64),request_digest:'',wire_digest:'',original_request_key:'original-request',run_id:'run',task_id:'task',run_version:1,worker_epoch:1,local_rejection:local};
test('closed local rejection verifies original history and exit without inventing HTTP evidence',()=>{
 assert.doesNotThrow(()=>verifyTeamNotForwardedObservation(receipt,attempt,undefined,'original-request',history));
});
test('rejects changed identity, missing proof, invented HTTP, changed history and executor',()=>{
 for(const change of [{local_rejection:undefined},{local_rejection:{...local,client_attempt_id:'other'}},
  {local_rejection:{...local,native_thread_id:'other'}},{local_rejection:{...local,adapter_sha256:''}},
  {response_digest:'d'.repeat(64)},{wire_digest:'d'.repeat(64)},{step_id:'e'.repeat(32)},{original_request_key:'other'}])
  assert.throws(()=>verifyTeamNotForwardedObservation({...receipt,...change},attempt,undefined,'original-request',history));
 assert.throws(()=>verifyTeamNotForwardedObservation(receipt,attempt,{},'original-request',history));
 assert.throws(()=>verifyTeamNotForwardedObservation(receipt,attempt,undefined,'original-request',history+' '));
 assert.throws(()=>verifyTeamNotForwardedObservation(receipt,{...attempt,stopped:{...attempt.stopped!,exitCode:1}},undefined,'original-request',history));
});

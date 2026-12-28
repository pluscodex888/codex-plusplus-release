import {generateKeyPairSync,sign} from 'node:crypto';
import {canonicalJSON,teamBytesDigest,teamHandoffDigest} from '../src/team/team-context-protocol';
import {completedSourceIDsAuthorizationBytes,completedSourceIDsReceiptBytes,completedSourceIDsPauseBinding} from '../src/team/team-completed-source-ids-recovery';
import type {TeamSystemPauseResumeProof} from '../src/team/team-handoff-ack-recovery';

/** New synthetic signed recovery, never the spent R75 request or local DB. */
export function completedSourceIDsFixture(now=Date.now()){
 const at=Math.floor(now/1000)-2,h=(v:string)=>teamBytesDigest(v);
 const runId='1'.repeat(32),attemptId='2'.repeat(32),candidateId='3'.repeat(32),commitId='4'.repeat(32),baseReceiptId='5'.repeat(32);
 const keys=generateKeyPairSync('ed25519'),pub=keys.publicKey.export({format:'der',type:'spki'}).subarray(-32).toString('base64');
 const authorization={schema:'team-planner-completed-source-ids-authorization/v1',recovery_id:'recovery',owner_key:'owner',run_id:runId,attempt_id:attemptId,
  request_digest:h('request'),response_digest:h('response'),attempt_digest:h('attempt'),step_digest:h('step'),rejection_sequence:66,rejection_sha256:h('original rejection bytes'),scope_digest:h('scope'),
  projection_schema:'team-plan-source-acceptance-ids/v1',closure:{closure_digest:h('closure'),ledger_digest:h('ledger'),snapshot_digest:h('snapshot'),authority_digest:h('authority'),
   closed_at:at-1,owner_exited:true,authority_revoked:true,ledger_closed:true,consumed_intents:10},issued_at:at,expires_at:at+600};
 const authDigest=h(completedSourceIDsAuthorizationBytes(authorization));
 const receipt={schema:'team-planner-completed-source-ids-receipt/v1',authorization,authorization_digest:authDigest,key_id:'new-key',
  signature:sign(null,Buffer.from(authorization.schema+'\0'+completedSourceIDsAuthorizationBytes(authorization)),keys.privateKey).toString('base64'),
  historical_authority:{PublicKey:pub,OwnerKey:'owner',RunID:runId,AttemptID:attemptId,AllowedProofDigest:authorization.closure.closure_digest,AllowedClaimsDigest:authDigest,NotBefore:at-1,ExpiresAt:at+600},
  applied_at:at+1,event_sequence:67,base_receipt_id:baseReceiptId,raw_plan_digest:h('raw plan'),normalized_plan_digest:h('normalized plan')};
 const audit={schema:'team-plan-normalization/v3',attempt_id:attemptId,request_digest:authorization.request_digest,response_digest:authorization.response_digest,
  raw_plan_digest:receipt.raw_plan_digest,normalized_plan_digest:receipt.normalized_plan_digest,added_edges:[],
  source_acceptance_ids:{schema:'team-plan-source-acceptance-ids/v1',raw_plan_digest:receipt.raw_plan_digest,normalized_plan_digest:receipt.normalized_plan_digest,
   adjustments:[{task_index:0,task_key:'review',rule_index:0,source_ref:'continuation:source',acceptance_id:'original-criterion'}]},completed_source_ids_recovery_digest:authDigest};
 const payload={state_epoch:'state',revision:2,last_commit_id:commitId,parent_digest:h('parent')};
 const content=JSON.stringify({...payload,payload_digest:teamHandoffDigest(JSON.stringify(payload))});
 const candidate={id:candidateId,kind:'plan',run_version:2,base_receipt_id:baseReceiptId,base_file_digest:h('old file'),commit_id:commitId,content,file_digest:h(content),payload_digest:teamHandoffDigest(content)};
 const finalReceipt={schema:'team-planner-completed-source-ids-candidate/v1',run_id:runId,attempt_id:attemptId,authorization_digest:authDigest,authorization_event_sequence:67,
  authorization_receipt_digest:h(completedSourceIDsReceiptBytes(receipt)),candidate_id:candidateId,commit_id:commitId,run_version:2,worker_epoch:2,base_receipt_id:baseReceiptId,
  file_digest:candidate.file_digest,payload_digest:candidate.payload_digest,normalized_plan_digest:receipt.normalized_plan_digest,normalization_audit_digest:h(canonicalJSON(audit)),event_sequence:70};
 const events:any[]=Array.from({length:65},(_,i)=>({sequence:i+1,kind:'historical',payload:{}}));
 events.push({sequence:66,kind:'planner.rejected',payload:{attempt_id:attemptId,code:'team_source_acceptance_invalid',next_action:'review_planner_result'}},
  {sequence:67,kind:'planner.completed_source_ids_authorized',payload:receipt},{sequence:68,kind:'planner.plan_normalized',payload:{candidate_id:candidateId,normalization:audit}},
  {sequence:69,kind:'handoff.proposed',payload:{candidate_id:candidateId,kind:'plan'}},{sequence:70,kind:'planner.completed_source_ids_recovered',payload:finalReceipt});
 const run:any={id:runId,version:2,worker_epoch:2,event_sequence:70,input_snapshot_id:baseReceiptId,state:'awaiting_client_commit',handoffs:[candidate]};
 const stopRaw=canonicalJSON({run_id:runId,thread_id:'thread',reason:'pause',at_ms:now-1000});
 const proof:TeamSystemPauseResumeProof={schema:'team-system-pause-resume/v1',runId,threadId:'thread',commitId:'6'.repeat(32),contextReceiptId:baseReceiptId,
  stopRaw,stopDigest:h(stopRaw),stopEventSequence:6,evidenceDigest:h('closure evidence'),runVersion:2,workerEpoch:2,authorizedEventSequence:70,
  completedSourceIDsBindingRaw:completedSourceIDsPauseBinding(receipt,finalReceipt)};
 return{now,keys,authorization,receipt,audit,finalReceipt,candidate,run,events,proof};
}

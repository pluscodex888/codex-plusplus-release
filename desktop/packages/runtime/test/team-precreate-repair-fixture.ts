import {canonicalJSON,teamBytesDigest} from '../src/team/team-context-protocol';

/** Synthetic event history uses the service's public receipt schemas. No
 * persisted Run, model intent or provider request is created by this helper. */
export function appendPreCreateRepairSuccessor(base:any[],issuedAt?:number):any[] {
  const events=structuredClone(base),prior=events.filter(e=>e.kind==='planner.rejected_recovery_authorized').at(-1);
  const old=prior.payload,prepared=events.filter(e=>e.kind==='planner.repair_prepared').at(-1).payload;
  const sequence=events.at(-1).sequence,at=issuedAt??old.created_at+400;
  const recovery={...old.authorization,recovery_id:'precreate-successor-recovery',closed_at:at-1,
    issued_at:at,expires_at:at+300,closure_digest:'3'.repeat(64),ledger_digest:'4'.repeat(64)};
  const identity={run_id:recovery.run_id,attempt_id:old.attempt_id,owner_key:'retained-owner',claim_id:'retained-claim',
    run_version:2,worker_epoch:2,request_digest:old.request_digest,wire_digest:'5'.repeat(64),wire_protocol:'responses',sent_at:at-3};
  const proof={schema:'team-planner-bridge-precreate/v1',...identity,closed_at:at-1,terminal_at:at-2,
    local_intent_digest:'6'.repeat(64),provider_wire_digest:'7'.repeat(64),ledger_digest:recovery.ledger_digest,
    closure_digest:recovery.closure_digest,observer_digest:'8'.repeat(64),runtime_digest:'9'.repeat(64),terminal_digest:'a'.repeat(64),
    consumed_intents_before:5,consumed_intents_after:6,owner_exited:true,authority_revoked:true,
    stage:'forward_failed',origin_phase:'hello',request_created:false,socket_send_observed:false,socket_send_count:0,
    first_status_observed:false,response_bytes_observed:0};
  const evidence={source:'verified_historical_bridge_precreate',evidence_digest:teamBytesDigest(JSON.stringify(proof)),
    boundary_digest:proof.observer_digest,rejection_code:'bridge_request_not_created',observed_at:at,provenance:JSON.stringify(proof)};
  const receipt={schema:'team-planner-unsent-receipt/v1',...identity,historical_import:true,evidence};
  const authorization={recovery,attempt_id:old.attempt_id,attempt_digest:'b'.repeat(64),prior_authorization_digest:old.authorization_digest,
    expected_event_sequence:sequence+4,receipt_sequence:sequence+3,reconciliation_sequence:sequence+4,evidence_digest:evidence.evidence_digest};
  const next={...old,attempt_id:'precreate-successor-attempt',request_digest:'c'.repeat(64),created_at:at,
    authorization:recovery,authorization_digest:teamBytesDigest(canonicalJSON(recovery))};
  events.push(
    {sequence:sequence+1,kind:'planner.reserved',payload:{attempt_id:old.attempt_id}},
    {sequence:sequence+2,kind:'planner.finished',payload:{attempt_id:old.attempt_id,state:'unknown',actual_quota:0,pause_owned_by_planner:true}},
    {sequence:sequence+3,kind:'planner.transport_rejected',payload:receipt},
    {sequence:sequence+4,kind:'planner.unsent_reconciled',payload:{run_id:recovery.run_id,attempt_id:old.attempt_id,state:'failed',
      released_quota:500,receipt_sequence:sequence+3,already_reconciled:false}},
    {sequence:sequence+5,kind:'planner.precreate_repair_recovered',payload:{schema:'team-planner-precreate-repair-receipt/v1',
      attempt_id:next.attempt_id,request_digest:next.request_digest,authorization,authorization_digest:teamBytesDigest(canonicalJSON(authorization))}},
    {sequence:sequence+6,kind:'planner.rejected_recovery_authorized',payload:next},
    {sequence:sequence+7,kind:'planner.repair_prepared',payload:{...prepared,attempt_id:next.attempt_id}},
  );
  return events;
}

import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamRoleAttempt } from "./team-role-attempt-store";
import { teamCompletedResponseDescriptor } from "./team-completed-response-delivery";
import { teamTransportRecoveryAuthority, type TeamTransportRecoveryAuthority } from "./team-not-forwarded-recovery";

export const TEAM_DELIVERED_REJECTION_SCHEMA="team-role-delivered-rejection-continuation/v1";
export interface TeamDeliveredRejectionDescriptor extends Record<string,unknown>{
  schema:"team-role-delivered-rejection/v1";predecessor_event_sequence:number;delivery_turn_id:string;delivery_proposal_digest:string;delivery_input_digest:string;
  tool_call_id:string;tool_name:"team_verify_task_files";arguments_sha256:string;rejection_output_sha256:string;evidence_digest:string;
}
export interface TeamDeliveredRejectionPreparedPredecessor {
  grant_id:string;permit_digest:string;deadline:number;event_sequence:number;
}
const fail=():never=>{throw Error("team_delivered_rejection_unverified");};
export function teamDeliveredRejectionPreparedPredecessor(value:unknown):TeamDeliveredRejectionPreparedPredecessor{
  if(!value||typeof value!=="object"||Array.isArray(value))return fail();const v=value as Record<string,unknown>;
  if(Object.keys(v).sort().join(",")!=="deadline,event_sequence,grant_id,permit_digest"||typeof v.grant_id!=="string"||!/^[a-f0-9]{32}$/.test(v.grant_id)
    ||typeof v.permit_digest!=="string"||!/^[a-f0-9]{64}$/.test(v.permit_digest)
    ||![v.deadline,v.event_sequence].every(n=>Number.isSafeInteger(n)&&Number(n)>0))return fail();
  return v as unknown as TeamDeliveredRejectionPreparedPredecessor;
}
export function teamDeliveredRejectionPreparation(attempt:TeamRoleAttempt){
  const intent=attempt.deliveredRejectionResume;
  return intent?.successorPreparations?.at(-1)??{preparation:intent?.preparation,cleanup:intent?.preparationCleanup};
}
export function teamDeliveredRejectionDescriptor(value:unknown):TeamDeliveredRejectionDescriptor{
  if(!value||typeof value!=="object"||Array.isArray(value))return fail();const v=value as Record<string,unknown>;
  if(Object.keys(v).sort().join(",")!=="arguments_sha256,delivery_input_digest,delivery_proposal_digest,delivery_turn_id,evidence_digest,predecessor_event_sequence,rejection_output_sha256,schema,tool_call_id,tool_name"
    ||v.schema!=="team-role-delivered-rejection/v1"||v.tool_name!=="team_verify_task_files"||!Number.isSafeInteger(v.predecessor_event_sequence)||Number(v.predecessor_event_sequence)<=0
    ||!["delivery_turn_id","tool_call_id"].every(k=>typeof v[k]==="string"&&/^[a-zA-Z0-9:_-]{1,128}$/.test(String(v[k])))
    ||!["delivery_proposal_digest","delivery_input_digest","arguments_sha256","rejection_output_sha256","evidence_digest"].every(k=>typeof v[k]==="string"&&/^[a-f0-9]{64}$/.test(String(v[k]))))fail();
  return v as TeamDeliveredRejectionDescriptor;
}
export function verifyTeamDeliveredRejectionGrant(grant:Record<string,unknown>,attempt:TeamRoleAttempt,state:"prepared"|"active",expectedPredecessor?:TeamDeliveredRejectionPreparedPredecessor):TeamTransportRecoveryAuthority{
  const intent=attempt.deliveredRejectionResume,delivery=attempt.completedResponseDelivery,root=attempt.notForwardedResume,authority=teamTransportRecoveryAuthority(grant.transport_recovery);
  if(!intent||!delivery||!root||!authority||authority.schema!==TEAM_DELIVERED_REJECTION_SCHEMA||authority.state!==state
    ||canonicalJSON(teamCompletedResponseDescriptor(authority.completed_response))!==canonicalJSON(delivery.descriptor)
    ||canonicalJSON(teamDeliveredRejectionDescriptor(authority.delivered_rejection))!==canonicalJSON(intent.descriptor)
    ||authority.id!==root.recoveryKey||authority.recovery_key!==root.recoveryKey||authority.original_step_id!==root.receipt.step_id
    ||authority.original_grant_id!==root.receipt.grant_id||authority.original_request_key!==root.originalRequestKey||authority.new_request_key!==delivery.descriptor.request_key
    ||authority.receipt_sequence!==root.receipt.receipt_sequence||authority.evidence_digest!==root.receipt.evidence_digest||authority.claim_id!==root.receipt.claim_id
    ||authority.client_attempt_id!==attempt.id||authority.native_thread_id!==intent.previous.runtime.nativeThreadId
    ||authority.run_version!==attempt.seed.runVersion||authority.worker_epoch!==attempt.seed.workerEpoch||!Number.isSafeInteger(authority.task_revision)
    ||grant.execution_lifetime!==undefined||grant.report_correction!==undefined||typeof grant.grant_id!=="string"||!/^[a-f0-9]{32}$/.test(grant.grant_id)
    ||grant.grant_id===intent.previous.grant.binding.grantId||grant.grant_id===delivery.descriptor.source_grant_id
    ||!Number.isSafeInteger(grant.expires_at)||Number(grant.expires_at)<=0||Number(grant.expires_at)>authority.deadline||!Number.isSafeInteger(grant.server_now))return fail();
  for(const key of ["run_id","task_id","client_instance_id","workspace_id","workspace_epoch","run_version","worker_epoch","model","reasoning_effort","bundle_digest","capabilities_digest","allowed_tools","write_paths"])
    if(canonicalJSON(grant[key])!==canonicalJSON(intent.previous.grant.grantSnapshot[key]))fail();
  const predecessor=expectedPredecessor??intent.successorPreparations?.at(-1)?.predecessor;
  if(predecessor){teamDeliveredRejectionPreparedPredecessor(predecessor);
    if(authority.predecessor_grant_id!==predecessor.grant_id||authority.predecessor_deadline!==predecessor.deadline
      ||authority.predecessor_event_sequence!==predecessor.event_sequence||grant.grant_id===predecessor.grant_id)return fail();
  }
  if(["delivery_turn_id","delivery_proposal_digest","delivery_input_digest"].some(k=>authority[k]!==undefined&&authority[k]!==""))fail();
  const fields=["resume_turn_id","resume_proposal_digest","resume_input_digest","resume_request_key","new_client_canonical_digest"];
  if(state==="prepared"&&fields.some(k=>authority[k]!==undefined&&authority[k]!==""))fail();
  if(state==="active"&&(!intent.proposal||authority.resume_turn_id!==intent.proposal.runtime.nativeTurnId||authority.resume_proposal_digest!==intent.proposal.digest
    ||authority.resume_input_digest!==intent.proposal.inputDigest||authority.resume_request_key!==intent.requestKey||authority.new_client_canonical_digest!==intent.proposal.clientCanonicalDigest))fail();
  return authority;
}
export function teamDeliveredRejectionProposalDigest(attemptId:string,descriptor:TeamDeliveredRejectionDescriptor,proposal:unknown):string{
  return teamBytesDigest(canonicalJSON(["team-delivered-rejection-proposal/v1",attemptId,descriptor,proposal]));
}

/** Verified current CLI cold-resume shape. The old response, denial and abort
 * remain exact. The native-owned skills notification is optional: the same
 * home need not emit an update when its skills are unchanged. */
export function validateTeamDeliveredRejectionProjection(input:{before:Record<string,unknown>;next:Record<string,unknown>;
  descriptor:TeamDeliveredRejectionDescriptor;requestKey:string;oldTurnItems:string[];newTurnItems:string[];
  turnId:string;startedAtMs:number;observedAtMs:number;oldStartedAtMs:number;oldStoppedAtMs:number}):void{
  const {before,next,descriptor:d}=input;
  const invalid=():never=>{throw Error("team_delivered_rejection_projection_changed");};
  if(!Array.isArray(before.items)||!Array.isArray(before.shadows)||!Array.isArray(next.items)||!Array.isArray(next.shadows))return invalid();
  const old=before.items as string[],items=next.items as string[],shadows=before.shadows as (string|null)[],nextShadows=next.shadows;
  if(next.pending!==input.requestKey||next.pendingStepId!==undefined||next.terminal!==false||input.newTurnItems.length>1
    ||items.length!==old.length+2+input.newTurnItems.length||next.shadows.length!==items.length
    ||canonicalJSON({...next,pending:before.pending,pendingStepId:before.pendingStepId,items:old,shadows})!==canonicalJSON(before)
    ||old.some((raw,i)=>raw!==items[i]||shadows[i]!==null&&shadows[i]!==nextShadows[i])
    ||input.oldTurnItems.length!==4)return invalid();
  const saved=input.oldTurnItems.map(raw=>parseTeamJSON(raw) as Record<string,any>);
  const projected=saved.map(item=>{const{internal_chat_message_metadata_passthrough:_meta,...rest}=item;return rest;});
  const [reasoning,call,denial,aborted]=projected;
  if(reasoning.type!=="reasoning"||call.type!=="function_call"||call.name!==d.tool_name||call.call_id!==d.tool_call_id
    ||typeof call.arguments!=="string"||teamBytesDigest(call.arguments)!==d.arguments_sha256
    ||denial.type!=="function_call_output"||denial.call_id!==d.tool_call_id||teamBytesDigest(canonicalJSON(denial.output))!==d.rejection_output_sha256
    ||aborted.type!=="message"||aborted.role!=="user"||!Array.isArray(aborted.content)||aborted.content.length!==1
    ||aborted.content[0].type!=="input_text"||teamBytesDigest(aborted.content[0].text)!=="cfcc65d48ba8a671b116ec6da4e4f14e31f7dc0166c3dbad754f034b651f8942")return invalid();
  for(let i=0;i<saved.length;i++){
    const m=saved[i].internal_chat_message_metadata_passthrough;
    if(!m||m.turn_id!==d.delivery_turn_id)return invalid();
    if(i>=2&&(typeof m.create_time!=="number"||m.create_time*1000<input.oldStartedAtMs||m.create_time*1000>input.oldStoppedAtMs))return invalid();
  }
  if(canonicalJSON(saved[3].internal_chat_message_metadata_passthrough.content_item_kinds)!=='["generic.turn_aborted"]'
    ||canonicalJSON(parseTeamJSON(items[old.length]))!==canonicalJSON(denial)||canonicalJSON(parseTeamJSON(items[old.length+1]))!==canonicalJSON(aborted))return invalid();
  for(let i=old.length;i<items.length;i++)if(next.shadows[i]!==teamBytesDigest(items[i]))return invalid();
  if(input.newTurnItems.length===0)return;
  const owned=parseTeamJSON(input.newTurnItems[0]) as Record<string,any>,meta=owned.internal_chat_message_metadata_passthrough;
  const{internal_chat_message_metadata_passthrough:_meta,...skills}=owned;
  if(!meta||Object.keys(meta).sort().join(",")!=="content_item_kinds,create_time,turn_id"||meta.turn_id!==input.turnId
    ||canonicalJSON(meta.content_item_kinds)!=='["host_skills.instructions"]'||typeof meta.create_time!=="number"
    ||meta.create_time*1000<input.startedAtMs||meta.create_time*1000>input.observedAtMs
    ||Object.keys(skills).sort().join(",")!=="content,id,role,type"||skills.type!=="message"||skills.role!=="developer"
    ||!Array.isArray(skills.content)||skills.content.length!==1||skills.content[0].type!=="input_text"
    ||teamBytesDigest(skills.content[0].text)!=="28fc21a368169c347bc739fff10c899c41e915c585dab295936e24ed7658a4f8"
    ||canonicalJSON(parseTeamJSON(items[old.length+2]))!==canonicalJSON(skills))return invalid();
}

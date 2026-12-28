import {createPublicKey, verify} from 'node:crypto';
import {canonicalJSON, parseTeamJSON, teamBytesDigest, validateTeamHandoff} from './team-context-protocol';
import type {TeamSystemPauseResumeProof} from './team-handoff-ack-recovery';

const authorizationSchema='team-planner-completed-source-ids-authorization/v1';
const bindingSchema='team-system-pause-completed-source-ids/v1';
const authorizationFields='schema recovery_id owner_key run_id attempt_id request_digest response_digest attempt_digest step_digest rejection_sequence rejection_sha256 scope_digest projection_schema closure issued_at expires_at'.split(' ');
const closureFields='closure_digest ledger_digest snapshot_digest authority_digest closed_at owner_exited authority_revoked ledger_closed consumed_intents'.split(' ');
const authorityFields='PublicKey OwnerKey RunID AttemptID AllowedProofDigest AllowedClaimsDigest NotBefore ExpiresAt'.split(' ');
const receiptFields='schema authorization authorization_digest key_id signature historical_authority applied_at event_sequence base_receipt_id raw_plan_digest normalized_plan_digest'.split(' ');
const candidateFields='schema run_id attempt_id authorization_digest authorization_event_sequence authorization_receipt_digest candidate_id commit_id run_version worker_epoch base_receipt_id file_digest payload_digest normalized_plan_digest normalization_audit_digest event_sequence'.split(' ');
const bindingFields='schema authorization_digest authorization_receipt_digest candidate_receipt_digest recovery_id attempt_id candidate_id commit_id'.split(' ');
const invalid=():never=>{throw Error('team_completed_source_ids_recovery_unconfirmed');};
const id=(v:unknown):v is string=>typeof v==='string'&&/^[A-Za-z0-9_.:-]{1,128}$/.test(v);
const digest=(v:unknown):v is string=>typeof v==='string'&&/^[a-f0-9]{64}$/.test(v);
const positive=(v:unknown):v is number=>Number.isSafeInteger(v)&&Number(v)>0;
const ordered=(value:any,fields:string[],replace:Record<string,unknown>={}):Record<string,any>=>{
  if(!value||typeof value!=='object'||Array.isArray(value)||Object.keys(value).sort().join(',')!==[...fields].sort().join(','))return invalid();
  return Object.fromEntries(fields.map(k=>[k,Object.hasOwn(replace,k)?replace[k]:value[k]]));
};
const goJSON=(v:unknown)=>JSON.stringify(v).replace(/[<>&\u2028\u2029]/g,ch=>'\\u'+ch.charCodeAt(0).toString(16).padStart(4,'0'));
export function completedSourceIDsAuthorizationBytes(value:any):string{
  return goJSON(ordered(value,authorizationFields,{closure:ordered(value?.closure,closureFields)}));
}
export function completedSourceIDsReceiptBytes(value:any):string{
  const authorization=JSON.parse(completedSourceIDsAuthorizationBytes(value?.authorization));
  return goJSON(ordered(value,receiptFields,{authorization,historical_authority:ordered(value?.historical_authority,authorityFields)}));
}
/** A local control binds expected public identities, not execution authority. */
export function completedSourceIDsPauseBinding(receipt:any,candidate:any):string{
  ordered(candidate,candidateFields);
  const raw=canonicalJSON({schema:bindingSchema,authorization_digest:receipt.authorization_digest,
    authorization_receipt_digest:teamBytesDigest(completedSourceIDsReceiptBytes(receipt)),candidate_receipt_digest:teamBytesDigest(canonicalJSON(candidate)),
    recovery_id:receipt.authorization.recovery_id,attempt_id:candidate.attempt_id,candidate_id:candidate.candidate_id,commit_id:candidate.commit_id});
  readCompletedSourceIDsPauseBinding(raw);return raw;
}
export function readCompletedSourceIDsPauseBinding(raw:unknown):Record<string,any>{
  if(typeof raw!=='string'||Buffer.byteLength(raw)>4096)return invalid();
  let value:any;try{value=parseTeamJSON(raw);}catch{return invalid();}
  const b=ordered(value,bindingFields);
  if(canonicalJSON(b)!==raw||b.schema!==bindingSchema||!['authorization_digest','authorization_receipt_digest','candidate_receipt_digest'].every(k=>digest(b[k]))
    ||!['recovery_id','attempt_id','candidate_id','commit_id'].every(k=>id(b[k])))return invalid();
  return b;
}
export interface TeamCompletedSourceIDsCandidate {
  readonly runId:string; readonly candidateId:string; readonly commitId:string; readonly runVersion:number; readonly workerEpoch:number;
  readonly baseReceiptId:string; readonly fileDigest:string; readonly payloadDigest:string; readonly eventSequence:number;
  readonly authorizationDigest:string; readonly candidateReceiptDigest:string;
}
/** Recheck the same pending candidate immediately before the existing HANDOFF CAS. */
export function assertCompletedSourceIDsCandidate(value:TeamCompletedSourceIDsCandidate,run:Record<string,unknown>):Record<string,unknown>{
  if(run.id!==value.runId||run.version!==value.runVersion||run.worker_epoch!==value.workerEpoch||run.event_sequence!==value.eventSequence
    ||run.input_snapshot_id!==value.baseReceiptId||run.state!=='awaiting_client_commit'||!Array.isArray(run.handoffs)||run.handoffs.length!==1)return invalid();
  const c=run.handoffs[0];
  // The public projection omits state and exposes only pending candidates.
  if(!c||c.id!==value.candidateId||c.commit_id!==value.commitId||c.kind!=='plan'||c.state!==undefined&&c.state!=='proposed'
    ||c.run_version!==value.runVersion||c.base_receipt_id!==value.baseReceiptId||c.file_digest!==value.fileDigest||c.payload_digest!==value.payloadDigest
    ||typeof c.content!=='string')return invalid();
  const handoff=validateTeamHandoff(c.content);
  if(handoff.fileDigest!==value.fileDigest||handoff.payloadDigest!==value.payloadDigest||handoff.lastCommitId!==value.commitId)return invalid();
  return c;
}
/** The original raw rejection SHA is proved by the service against stored bytes
 * and bound by this signature. Parsed public events do not reproduce raw bytes.
 * This receipt proves a completed historical transformation, not current
 * execution permission. Its application must be inside the original window;
 * resuming its pending candidate still requires the runtime's current account,
 * capability, authentication generation and one-use native resume control. */
export function verifyCompletedSourceIDsRecovery(proof:TeamSystemPauseResumeProof,run:Record<string,unknown>,history:Record<string,unknown>,now=Date.now()):TeamCompletedSourceIDsCandidate{
  if(proof.schema!=='team-system-pause-resume/v1'||proof.completedSourceIDsBindingRaw===undefined||proof.ingressRepairBindingRaw!==undefined
    ||run.session_id!==undefined&&run.session_id!==proof.threadId)return invalid();
  const b=readCompletedSourceIDsPauseBinding(proof.completedSourceIDsBindingRaw);
  if(run.id!==proof.runId||run.version!==proof.runVersion||run.worker_epoch!==proof.workerEpoch||run.input_snapshot_id!==proof.contextReceiptId
    ||run.event_sequence!==proof.authorizedEventSequence||!positive(run.event_sequence)||history.cursor!==run.event_sequence
    ||!Array.isArray(history.events)||!history.events.length||history.events.length>4000)return invalid();
  const rows=history.events;let sequence=0;
  for(const row of rows){if(row?.sequence!==++sequence||row.run_id!==undefined&&row.run_id!==proof.runId)return invalid();}
  if(sequence!==history.cursor)return invalid();
  const authEvents=rows.filter(e=>e.kind==='planner.completed_source_ids_authorized'),finalEvents=rows.filter(e=>e.kind==='planner.completed_source_ids_recovered');
  if(authEvents.length!==1||finalEvents.length!==1)return invalid();
  const receipt=ordered(authEvents[0].payload,receiptFields),a=ordered(receipt.authorization,authorizationFields),c=ordered(a.closure,closureFields);
  const k=ordered(receipt.historical_authority,authorityFields),final=ordered(finalEvents[0].payload,candidateFields);
  const raw=completedSourceIDsAuthorizationBytes(a),authorizationDigest=teamBytesDigest(raw),receiptDigest=teamBytesDigest(completedSourceIDsReceiptBytes(receipt));
  if(a.schema!==authorizationSchema||a.projection_schema!=='team-plan-source-acceptance-ids/v1'||receipt.schema!=='team-planner-completed-source-ids-receipt/v1'
    ||final.schema!=='team-planner-completed-source-ids-candidate/v1'||a.run_id!==proof.runId||final.run_id!==proof.runId||a.attempt_id!==final.attempt_id
    ||!['recovery_id','owner_key','run_id','attempt_id'].every(key=>id(a[key]))||!id(receipt.key_id)||!id(receipt.base_receipt_id)
    ||!['request_digest','response_digest','attempt_digest','step_digest','rejection_sha256','scope_digest'].every(key=>digest(a[key]))
    ||!['closure_digest','ledger_digest','snapshot_digest','authority_digest'].every(key=>digest(c[key]))
    ||!['raw_plan_digest','normalized_plan_digest'].every(key=>digest(receipt[key]))||!digest(final.normalization_audit_digest)
    ||!['issued_at','expires_at','rejection_sequence'].every(key=>positive(a[key]))||!positive(c.closed_at)||!positive(c.consumed_intents)
    ||!positive(receipt.applied_at)||!positive(k.NotBefore)||!positive(k.ExpiresAt)||c.closed_at>a.issued_at||a.issued_at>receipt.applied_at
    ||receipt.applied_at>=a.expires_at||a.expires_at<=a.issued_at||a.expires_at-a.issued_at>600||!Number.isSafeInteger(now)||now<receipt.applied_at*1000
    ||c.owner_exited!==true||c.authority_revoked!==true||c.ledger_closed!==true
    ||receipt.event_sequence!==a.rejection_sequence+1||authEvents[0].sequence!==receipt.event_sequence||final.event_sequence!==receipt.event_sequence+3
    ||finalEvents[0].sequence!==final.event_sequence||final.event_sequence!==proof.authorizedEventSequence
    ||receipt.authorization_digest!==authorizationDigest||final.authorization_digest!==authorizationDigest||final.authorization_receipt_digest!==receiptDigest
    ||final.authorization_event_sequence!==receipt.event_sequence||final.normalized_plan_digest!==receipt.normalized_plan_digest||final.base_receipt_id!==receipt.base_receipt_id
    ||k.OwnerKey!==a.owner_key||k.RunID!==a.run_id||k.AttemptID!==a.attempt_id||k.AllowedProofDigest!==c.closure_digest||k.AllowedClaimsDigest!==authorizationDigest
    ||a.issued_at<k.NotBefore||a.expires_at>k.ExpiresAt||typeof k.PublicKey!=='string'||typeof receipt.signature!=='string'
    ||b.authorization_digest!==authorizationDigest||b.authorization_receipt_digest!==receiptDigest||b.candidate_receipt_digest!==teamBytesDigest(canonicalJSON(final))
    ||b.recovery_id!==a.recovery_id||b.attempt_id!==a.attempt_id||b.candidate_id!==final.candidate_id||b.commit_id!==final.commit_id)return invalid();
  const pub=Buffer.from(k.PublicKey,'base64'),sig=Buffer.from(receipt.signature,'base64');
  if(pub.length!==32||sig.length!==64||pub.toString('base64')!==k.PublicKey||sig.toString('base64')!==receipt.signature)return invalid();
  try{const key=createPublicKey({key:Buffer.concat([Buffer.from('302a300506032b6570032100','hex'),pub]),format:'der',type:'spki'});
    if(!verify(null,Buffer.from(authorizationSchema+'\0'+raw),key,sig))return invalid();}catch{return invalid();}
  const rejection=rows[a.rejection_sequence-1],normal=rows[receipt.event_sequence],proposed=rows[receipt.event_sequence+1];
  const audit=normal?.payload?.normalization,ids=audit?.source_acceptance_ids;
  if(rejection?.kind!=='planner.rejected'||rejection.payload?.attempt_id!==a.attempt_id||rejection.payload?.code!=='team_source_acceptance_invalid'
    ||rejection.payload?.next_action!=='review_planner_result'||normal?.kind!=='planner.plan_normalized'||normal.payload?.candidate_id!==final.candidate_id
    ||proposed?.kind!=='handoff.proposed'||proposed.payload?.candidate_id!==final.candidate_id||proposed.payload?.kind!=='plan'
    ||audit?.schema!=='team-plan-normalization/v3'||audit.attempt_id!==a.attempt_id||audit.request_digest!==a.request_digest||audit.response_digest!==a.response_digest
    ||audit.raw_plan_digest!==receipt.raw_plan_digest||audit.normalized_plan_digest!==receipt.normalized_plan_digest||audit.completed_source_ids_recovery_digest!==authorizationDigest
    ||ids?.schema!=='team-plan-source-acceptance-ids/v1'||ids.raw_plan_digest!==receipt.raw_plan_digest||!digest(ids.normalized_plan_digest)
    ||!Array.isArray(ids.adjustments)||!ids.adjustments.length||teamBytesDigest(canonicalJSON(audit))!==final.normalization_audit_digest)return invalid();
  const value=Object.freeze({runId:a.run_id,candidateId:final.candidate_id,commitId:final.commit_id,runVersion:final.run_version,workerEpoch:final.worker_epoch,
    baseReceiptId:final.base_receipt_id,fileDigest:final.file_digest,payloadDigest:final.payload_digest,eventSequence:final.event_sequence,
    authorizationDigest,candidateReceiptDigest:b.candidate_receipt_digest}) as TeamCompletedSourceIDsCandidate;
  if(!id(value.candidateId)||!id(value.commitId)||!positive(value.runVersion)||!positive(value.workerEpoch)||!digest(value.fileDigest)||!digest(value.payloadDigest))return invalid();
  assertCompletedSourceIDsCandidate(value,run);return value;
}
export async function readCompletedSourceIDsRecovery(proof:TeamSystemPauseResumeProof,run:Record<string,unknown>,read:(cursor:number)=>Promise<Record<string,unknown>>):Promise<TeamCompletedSourceIDsCandidate>{
  let cursor=0;const events:any[]=[];
  for(let page=0;cursor!==run.event_sequence&&page<20;page++){
    const part=await read(cursor);
    if(!Array.isArray(part.events)||!part.events.length||part.events.length>200)return invalid();
    for(const e of part.events){if(e?.sequence!==cursor+1||e.sequence>Number(run.event_sequence))return invalid();cursor=e.sequence;events.push(e);}
    if(part.cursor!==cursor)return invalid();
  }
  if(cursor!==run.event_sequence)return invalid();
  return verifyCompletedSourceIDsRecovery(proof,run,{cursor,events});
}

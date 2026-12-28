import {createPublicKey,verify} from 'node:crypto';
import {teamBytesDigest} from './team-context-protocol';

const authFields='schema recovery_id owner_key run_id attempt_id request_digest step_digest birth_authorization_digest expected_event_sequence issued_at expires_at evidence'.split(' ');
const evidenceFields='schema source closure_digest ledger_digest snapshot_digest authority_digest attempt_digest scope_digest closed_at owner_exited authority_revoked ledger_closed never_reserved never_sent ledger_requests_before ledger_requests_after'.split(' ');
const authorityFields='PublicKey OwnerKey RunID AttemptID AllowedProofDigest AllowedClaimsDigest NotBefore ExpiresAt'.split(' ');
const invalid=():never=>{throw Error('team_prepared_ingress_window_unconfirmed');};
const digest=(v:unknown):v is string=>typeof v==='string'&&/^[a-f0-9]{64}$/.test(v);
const id=(v:unknown):v is string=>typeof v==='string'&&/^[A-Za-z0-9_-]{1,128}$/.test(v);
const positive=(v:unknown):v is number=>Number.isSafeInteger(v)&&Number(v)>0;
const ordered=(v:any,fields:string[],replace:Record<string,unknown>={})=>{
 if(!v||typeof v!=='object'||Array.isArray(v)||Object.keys(v).sort().join(',')!==[...fields].sort().join(','))return invalid();
 return Object.fromEntries(fields.map(k=>[k,Object.hasOwn(replace,k)?replace[k]:v[k]]));
};
const goJSON=(v:unknown)=>JSON.stringify(v).replace(/[<>&\u2028\u2029]/g,ch=>'\\u'+ch.charCodeAt(0).toString(16).padStart(4,'0'));

/** Exact Go struct order, distinct from a canonical map or an archive SHA. */
export function preparedIngressAuthorizationBytes(value:any):string{
 const evidence=ordered(value?.evidence,evidenceFields);
 return goJSON(ordered(value,authFields,{evidence}));
}
export function preparedIngressAuthorizationDigest(value:any):string{
 return teamBytesDigest(preparedIngressAuthorizationBytes(value));
}

/** Validate a new window over the already verified immutable ingress birth.
 * Never claims that the public event contains the private full DB snapshots:
 * the signed evidence is issued only after the service checks those snapshots. */
export function preparedIngressWindowMarker(run:Record<string,unknown>,event:any,birth:any,base:Record<string,unknown>):Record<string,unknown>{
 const w=ordered(event?.payload,'schema authorization authorization_digest key_id signature historical_authority applied_at event_sequence'.split(' '));
 const a=w.authorization as any,e=a?.evidence,k=ordered(w.historical_authority,authorityFields),p=base.payload as any;
 const authRaw=preparedIngressAuthorizationBytes(a),authDigest=teamBytesDigest(authRaw);
 if(event.kind!=='planner.prepared_ingress_reauthorized'||w.schema!=='team-planner-prepared-ingress-window/v1'||a.schema!=='team-planner-prepared-ingress-authorization/v1'
  ||!id(a.recovery_id)||!id(a.owner_key)||!id(a.run_id)||!id(a.attempt_id)||!id(w.key_id)
  ||a.run_id!==run.id||a.attempt_id!==p.attempt_id||a.attempt_id!==birth.attempt_id||a.owner_key!==birth.authorization?.owner_key
  ||a.request_digest!==p.request_digest||a.request_digest!==birth.request_digest||a.birth_authorization_digest!==birth.authorization_digest
  ||!positive(a.expected_event_sequence)||a.expected_event_sequence!==base.sequence||event.sequence!==a.expected_event_sequence+1||w.event_sequence!==event.sequence
  ||!positive(a.issued_at)||!positive(a.expires_at)||a.expires_at-a.issued_at!==360||!positive(w.applied_at)||w.applied_at<a.issued_at||w.applied_at>=a.expires_at
  ||a.recovery_id===birth.authorization?.recovery?.recovery_id||w.key_id===birth.key_id||k.PublicKey===birth.historical_authority?.PublicKey
  ||![a.request_digest,a.step_digest,a.birth_authorization_digest,e?.closure_digest,e?.ledger_digest,e?.snapshot_digest,e?.authority_digest,e?.attempt_digest,e?.scope_digest].every(digest)
  ||e.schema!=='team-planner-prepared-expiry-evidence/v1'||e.source!=='verified_closed_execution'
  ||e.scope_digest!==birth.authorization.recovery.scope_digest||!positive(e.closed_at)||e.closed_at<birth.created_at||e.closed_at>a.issued_at
  ||['owner_exited','authority_revoked','ledger_closed','never_reserved','never_sent'].some(field=>e[field]!==true)
  ||!Number.isSafeInteger(e.ledger_requests_before)||e.ledger_requests_before<0||e.ledger_requests_before!==e.ledger_requests_after
  ||e.ledger_requests_before!==birth.proof?.claims?.consumed_intents||w.authorization_digest!==authDigest
  ||k.OwnerKey!==a.owner_key||k.RunID!==a.run_id||k.AttemptID!==a.attempt_id||k.AllowedProofDigest!==e.closure_digest||k.AllowedClaimsDigest!==authDigest
  ||!positive(k.NotBefore)||!positive(k.ExpiresAt)||a.issued_at<k.NotBefore||a.expires_at>k.ExpiresAt
  ||typeof k.PublicKey!=='string'||typeof w.signature!=='string')return invalid();
 const pub=Buffer.from(k.PublicKey,'base64'),sig=Buffer.from(w.signature,'base64');
 if(pub.length!==32||pub.toString('base64')!==k.PublicKey||sig.length!==64||sig.toString('base64')!==w.signature)return invalid();
 try{
  const key=createPublicKey({key:Buffer.concat([Buffer.from('302a300506032b6570032100','hex'),pub]),format:'der',type:'spki'});
  if(!verify(null,Buffer.from('team-planner-prepared-ingress-authorization/v1\0'+authRaw),key,sig))return invalid();
 }catch{return invalid();}
 return {sequence:event.sequence,payload:{...p,recovery_id:a.recovery_id,receipt_sequence:event.sequence,
  birth_sequence:p.receipt_sequence,birth_authorization_sequence:p.authorization_sequence,
  key:`prepared-ingress:${a.attempt_id}:${event.sequence}`,authorization_sequence:event.sequence,
  authorization_digest:authDigest,deadline_at:a.expires_at*1000}};
}

export interface PreparedIngressPauseWindow {authorization:Record<string,any>;key_id:string;signature:string}
/** Local caller binding is not server proof; runtime independently verifies its
 * signature and event before consuming the original stop. */
export function preparedIngressPauseBinding(value:PreparedIngressPauseWindow,birthAuthorizationDigest:string):Record<string,unknown>{
 ordered(value,['authorization','key_id','signature']);
 const a=value.authorization,raw=preparedIngressAuthorizationBytes(a),sig=Buffer.from(value.signature??'','base64');
 if(a.schema!=='team-planner-prepared-ingress-authorization/v1'||a.birth_authorization_digest!==birthAuthorizationDigest||!id(a.attempt_id)||!id(a.recovery_id)||!id(value.key_id)
  ||!positive(a.expected_event_sequence)||!positive(a.expires_at)||sig.length!==64||sig.toString('base64')!==value.signature)return invalid();
 return {authorization_digest:teamBytesDigest(raw),authorization_signature:value.signature,key_id:value.key_id,
  attempt_id:a.attempt_id,recovery_id:a.recovery_id,expected_event_sequence:a.expected_event_sequence,deadline_at:a.expires_at*1000};
}

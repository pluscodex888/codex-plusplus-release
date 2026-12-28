import {canonicalJSON} from './team-context-protocol';
import {originalResumeMarker} from './team-original-resume-coordination';
import type {TeamSystemPauseResumeProof} from './team-handoff-ack-recovery';

/** Additional read-before-consume fence. Existing pause proofs keep their
 * original path. The server's authenticated, signed historical checkpoint
 * supplies the actual new attempt identity; callers never predict it. */
export function verifySystemPauseIngressMarker(proof:TeamSystemPauseResumeProof,run:Record<string,unknown>,events:Record<string,unknown>):void {
 if(proof.ingressRepairBindingRaw===undefined)return;
 const invalid=():never=>{throw Error('team_system_pause_ingress_marker_unconfirmed');};
 const raw=proof.ingressRepairBindingRaw;
 if(typeof raw!=='string'||Buffer.byteLength(raw)>4096)return invalid();
 let b:any;try{b=JSON.parse(raw);}catch{return invalid();}
 if(canonicalJSON(b)!==raw||Object.keys(b).sort().join(',')!==['schema','authorization_digest','authorization_signature','recovery_id','previous_attempt_id','proof_digest','claims_digest',...(b.prepared_window===undefined?[]:['prepared_window'])].sort().join(',')
  ||b.schema!=='team-system-pause-ingress-marker/v1'||!['authorization_digest','proof_digest','claims_digest'].every(k=>/^[a-f0-9]{64}$/.test(b[k]??''))
  ||!['recovery_id','previous_attempt_id'].every(k=>/^[A-Za-z0-9_-]{1,128}$/.test(b[k]??'')))return invalid();
 const signature=Buffer.from(b.authorization_signature??'','base64');
 if(signature.length!==64||signature.toString('base64')!==b.authorization_signature)return invalid();
 if(run.id!==proof.runId||run.version!==proof.runVersion||run.worker_epoch!==proof.workerEpoch||run.event_sequence!==proof.authorizedEventSequence)return invalid();
 const marker=originalResumeMarker(run,events),p=marker.payload as any;
 const rows=events.events as any[],birth=rows.find(e=>e.sequence===(p.birth_sequence??p.receipt_sequence)&&e.kind==='planner.ingress_repair_recovered')?.payload;
 if(marker.sequence!==proof.authorizedEventSequence||!birth||birth.authorization?.recovery?.recovery_id!==b.recovery_id||birth.previous_attempt_id!==b.previous_attempt_id
  ||birth.authorization_digest!==b.authorization_digest||birth.signature!==b.authorization_signature
  ||birth.proof?.claims_digest!==b.claims_digest||birth.proof?.claims?.proof_digest!==b.proof_digest
  ||birth.attempt_id!==p.attempt_id||birth.authorization?.recovery?.run_id!==proof.runId)return invalid();
 const w=b.prepared_window;
 if(w===undefined){if(p.birth_sequence!==undefined||p.recovery_id!==b.recovery_id)return invalid();return;}
 if(!w||typeof w!=='object'||Object.keys(w).sort().join(',')!==['authorization_digest','authorization_signature','key_id','attempt_id','recovery_id','expected_event_sequence','deadline_at'].sort().join(','))return invalid();
 const event=rows.find(e=>e.sequence===proof.authorizedEventSequence&&e.kind==='planner.prepared_ingress_reauthorized')?.payload;
 if(!event||w.authorization_digest!==event.authorization_digest||w.authorization_signature!==event.signature||w.key_id!==event.key_id
  ||w.attempt_id!==birth.attempt_id||w.attempt_id!==p.attempt_id||w.recovery_id!==p.recovery_id
  ||w.expected_event_sequence!==event.authorization?.expected_event_sequence||w.expected_event_sequence+1!==proof.authorizedEventSequence
  ||w.deadline_at!==p.deadline_at||w.deadline_at<=Date.now()||event.authorization?.birth_authorization_digest!==b.authorization_digest)return invalid();
}

/** All reads share a finite deadline supplied by prepareOriginalRun. A later
 * server snapshot or a missing marker fails closed before any local write. */
export async function readSystemPauseIngressMarker(proof:TeamSystemPauseResumeProof,run:Record<string,unknown>,read:(cursor:number)=>Promise<Record<string,unknown>>):Promise<void>{
 if(proof.ingressRepairBindingRaw===undefined)return;
 let cursor=0;const events:any[]=[];
 for(let page=0;cursor!==run.event_sequence&&page<20;page++){
  const part=await read(cursor);
  if(!Array.isArray(part.events)||!part.events.length||part.events.length>200)throw Error('team_system_pause_ingress_history_invalid');
  for(const e of part.events){if(!Number.isSafeInteger(e?.sequence)||e.sequence!==cursor+1||e.sequence>Number(run.event_sequence))throw Error('team_system_pause_ingress_history_invalid');cursor=e.sequence;events.push(e);}
  if(part.cursor!==cursor)throw Error('team_system_pause_ingress_history_invalid');
 }
 if(cursor!==run.event_sequence)throw Error('team_system_pause_ingress_history_limit');
 verifySystemPauseIngressMarker(proof,run,{cursor,events});
}

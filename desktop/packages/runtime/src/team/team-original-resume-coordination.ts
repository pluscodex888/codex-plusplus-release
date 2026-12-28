import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { createPublicKey, verify } from "node:crypto";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import {preparedIngressWindowMarker} from './team-prepared-ingress-window';

/** A server-authorized recovery is separate from the immutable original ACK.
 * HTTP acceptance is not completion; only an idempotent coordinator wake can
 * be retried. No model-send fact or old ACK is reset. */
export interface TeamOriginalResumeObservation {
  key: string; bindingRaw: string; markerRaw: string; state: "unknown" | "accepted" | "advanced";
  startedAt: number; nextCheckAt: number; deadlineAt: number; attemptCount:number; observationRaw: string; failureRaw: string;
}
export function originalResumeMarker(run: Record<string, unknown>, events: Record<string, unknown>): Record<string, unknown> {
  const invalid = () => { throw Error("team_original_resume_marker_unconfirmed"); };
  if (run.state !== "planning" || !Number.isSafeInteger(run.event_sequence) || Number(run.event_sequence) < 1
    || events.cursor !== run.event_sequence || !Array.isArray(events.events) || !events.events.length || events.events.length>4000) return invalid();
  let sequence=0;
  for(const e of events.events){if(!Number.isSafeInteger(e?.sequence)||e.sequence<=sequence||e.sequence>Number(run.event_sequence))return invalid();sequence=e.sequence;}
  if(sequence!==events.cursor)return invalid();
  const event=events.events.filter(e=>["planner.unsent_resume_authorized","planner.rejected_recovery_authorized","planner.prepared_ingress_reauthorized"].includes(e.kind)).at(-1);
  if(event?.kind==='planner.prepared_ingress_reauthorized'){
    const prior=events.events.filter(e=>e.kind==='planner.rejected_recovery_authorized'&&e.sequence<event.sequence).at(-1);
    if(!prior)return invalid();
    const base=rejectedRepairMarker(run,events.events,prior),p=base.payload as any;
    const birth=events.events.find(e=>e.kind==='planner.ingress_repair_recovered'&&e.sequence===p.receipt_sequence)?.payload;
    if(!birth||events.events.filter(e=>e.kind==='planner.prepared_ingress_reauthorized').length!==1)return invalid();
    return preparedIngressWindowMarker(run,event,birth,base);
  }
  if(event?.kind==="planner.rejected_recovery_authorized")return rejectedRepairMarker(run,events.events,event);
  const p=event?.payload;
  if (!event || !p || typeof p !== "object"
    || p.run_id !== run.id || p.run_version !== run.version || p.worker_epoch !== run.worker_epoch
    || p.input_snapshot_id !== run.input_snapshot_id || p.turn_id !== run.latest_turn_id
    || ![p.attempt_id,p.recovery_id,p.continuation_id,p.input_snapshot_id,p.turn_id].every(v => typeof v === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(v))
    || ![p.run_version,p.worker_epoch,p.receipt_sequence].every(v => Number.isSafeInteger(v) && v > 0)
    || p.receipt_sequence >= event.sequence || p.key !== `resume:${p.attempt_id}:${p.receipt_sequence}` || p.already_resumed !== false) return invalid();
  return { sequence: event.sequence, payload: p };
}
/** The repair has its own persisted server authorization. Selecting the older
 * unsent marker here reuses an expired observation lease and strands the Run. */
function rejectedRepairMarker(run:Record<string,unknown>,events:any[],event:any):Record<string,unknown>{
  const invalid=()=>{throw Error("team_original_resume_marker_unconfirmed");};
  const p=event.payload,a=p?.authorization;
  const id=(v:unknown)=>typeof v==="string"&&/^[A-Za-z0-9_-]{1,128}$/.test(v);
  const digest=(v:unknown)=>typeof v==="string"&&/^[a-f0-9]{64}$/.test(v);
  const repair=events.filter(e=>e.kind==="planner.repair_prepared"&&e.sequence>event.sequence).at(-1),r=repair?.payload;
  if(p?.schema!=="team-planner-rejected-recovery-receipt/v1"||a?.schema!=="team-planner-rejected-recovery/v1"
    ||!id(p.attempt_id)||!id(a.parent_attempt_id)||p.attempt_id===a.parent_attempt_id||!id(a.recovery_id)||a.run_id!==run.id
    ||![p.request_digest,p.authorization_digest,a.request_digest,a.response_digest,a.scope_digest,a.closure_digest,a.ledger_digest,a.authority_digest,a.snapshot_digest].every(digest)
    ||p.authorization_digest!==teamBytesDigest(canonicalJSON(a))
    ||![a.rejection_sequence,a.closed_at,a.issued_at,a.expires_at,p.created_at].every(v=>Number.isSafeInteger(v)&&v>0)
    ||a.closed_at>a.issued_at||a.issued_at>p.created_at||p.created_at>=a.expires_at||a.expires_at-a.issued_at>3600
    ||a.owner_exited!==true||a.authority_revoked!==true||a.ledger_closed!==true||a.rejection_sequence>=event.sequence
    ||!repair||repair.sequence!==event.sequence+1||r?.attempt_id!==p.attempt_id||r.generation!==1||r.parent_attempt_id!==a.parent_attempt_id
    ||r.rejection_sequence!==a.rejection_sequence||r.response_digest!==a.response_digest
    ||![run.version,run.worker_epoch].every(v=>Number.isSafeInteger(v)&&Number(v)>0)
    ||!id(run.input_snapshot_id)||!id(run.latest_turn_id))return invalid();
  return {sequence:repair.sequence,payload:{run_id:run.id,run_version:run.version,worker_epoch:run.worker_epoch,
    input_snapshot_id:run.input_snapshot_id,turn_id:run.latest_turn_id,attempt_id:p.attempt_id,recovery_id:a.recovery_id,
    receipt_sequence:repairReceiptSequence(events,event,run),key:`repair:${p.attempt_id}:${event.sequence}`,already_resumed:false,
    authorization_sequence:event.sequence,authorization_digest:p.authorization_digest,request_digest:p.request_digest,
    parent_attempt_id:a.parent_attempt_id,deadline_at:a.expires_at*1000}};
}
/** An expired, never-sent repair keeps its old rejection sequence. Its new
 * receipt provides monotonic recovery identity without rewriting old markers. */
function repairReceiptSequence(events:any[],event:any,run:Record<string,unknown>):number {
  const p=event.payload,a=p.authorization;
  const prior=events.filter(e=>e.kind==="planner.rejected_recovery_authorized"&&e.sequence<event.sequence
    &&e.payload?.authorization?.parent_attempt_id===a.parent_attempt_id).at(-1);
  const ingress=events.find(e=>e.sequence===event.sequence-1&&e.kind==="planner.ingress_repair_recovered");
  if(ingress)return ingressRepairReceiptSequence(run,events,event,ingress,prior);
  const precreate=events.find(e=>e.sequence===event.sequence-1&&e.kind==="planner.precreate_repair_recovered");
  if(precreate)return preCreateRepairReceiptSequence(events,event,precreate,prior);
  const closure=events.find(e=>e.sequence===event.sequence-1&&e.kind==="planner.unsent_repair_recovered");
  if(!closure&&!prior){
    // The first repair follows its rejection directly. A truncated successor
    // prefix cannot be mistaken for that first authorization.
    if(event.sequence!==a.rejection_sequence+1)throw Error("team_original_resume_marker_unconfirmed");
    return a.rejection_sequence;
  }
  const c=closure?.payload,auth=c?.authorization,e=auth?.evidence;
  const digest=(v:unknown)=>typeof v==="string"&&/^[a-f0-9]{64}$/.test(v);
  const invalid=()=>{throw Error("team_original_resume_marker_unconfirmed");};
  if(!closure||c?.schema!=="team-planner-unsent-repair-receipt/v1"||c.attempt_id!==p.attempt_id
    ||c.request_digest!==p.request_digest||!digest(c.authorization_digest)
    ||c.authorization_digest!==teamBytesDigest(canonicalJSON(auth))||canonicalJSON(auth?.recovery)!==canonicalJSON(a)
    ||typeof auth?.attempt_id!=="string"||auth.attempt_id===p.attempt_id||!digest(auth.prior_authorization_digest)
    ||auth.expected_event_sequence!==closure.sequence-1||e?.schema!=="team-planner-prepared-expiry-evidence/v1"
    ||e.source!=="verified_closed_execution"||!digest(e.attempt_digest)||e.never_reserved!==true||e.never_sent!==true
    ||e.owner_exited!==true||e.authority_revoked!==true||e.ledger_closed!==true
    ||!Number.isSafeInteger(e.ledger_requests_before)||e.ledger_requests_before<0||e.ledger_requests_before!==e.ledger_requests_after
    ||["scope_digest","closure_digest","ledger_digest","authority_digest","snapshot_digest","closed_at"].some(k=>e[k]!==a[k])
    ||prior&&(prior.payload.attempt_id!==auth.attempt_id||prior.payload.authorization_digest!==auth.prior_authorization_digest))return invalid();
  return closure.sequence;
}

/** Authenticated same-Run server events are the source of this historical
 * checkpoint. A sent request is never treated as precreate/unsent. Signature
 * checks bind the archived scoped authorities; they do not register a key,
 * renew expired authority, authorize tools, or turn a local JSON file into a
 * recovery permission. The existing journal still bounds the current wake. */
function ingressRepairReceiptSequence(run:Record<string,unknown>,events:any[],event:any,birthEvent:any,prior:any):number {
  const invalid=():never=>{throw Error("team_original_resume_marker_unconfirmed");};
  const digest=(v:unknown)=>typeof v==="string"&&/^[a-f0-9]{64}$/.test(v);
  const id=(v:unknown)=>typeof v==="string"&&/^[A-Za-z0-9_.:-]{1,128}$/.test(v);
  const positive=(v:unknown)=>Number.isSafeInteger(v)&&Number(v)>0;
  // encoding/json marshals typed structs in declaration order, unlike the JCS
  // digest used by older recovery receipts. Rebuild only these exact public
  // v1 shapes so transport object-key ordering cannot alter signed bytes.
  const ordered=(v:any,fields:string[],nested:Record<string,any>={}):any=>{
    if(!v||typeof v!=="object"||Array.isArray(v)||Object.keys(v).length!==fields.length||fields.some(k=>!Object.hasOwn(v,k)))return invalid();
    return Object.fromEntries(fields.map(k=>[k,Object.hasOwn(nested,k)?nested[k]:v[k]]));
  };
  const fields=(s:string)=>s.split(" ");
  const recovery=(v:any)=>ordered(v,fields("schema recovery_id run_id parent_attempt_id request_digest response_digest scope_digest rejection_sequence closure_digest ledger_digest authority_digest snapshot_digest closed_at issued_at expires_at owner_exited authority_revoked ledger_closed"));
  const billing=(v:any)=>ordered(v,fields("local_outcome local_actual_quota wallet_request_id wallet_debited_quota wallet_refunded_quota wallet_receipt_digest token_adjustment"));
  const receiver=(v:any)=>ordered(v,fields("canonical_planner_wire_digest planner_request_file_sha proof_template_body_sha proof_step_id proof_run_id proof_binding_digest bridge_request_id bridge_wire_sha newapi_ingress_sha newapi_request_id newapi_upstream_sha cpa_ingress_sha cpa_downstream_sha newapi_response_sha bridge_response_sha bridge_http_status archive_digest runtime_digest receiver_source receiver_binary_sha branch code http_status provider_not_executed"));
  const claims=(v:any)=>ordered(v,fields("schema proof_digest run_id attempt_id owner_key claim_id run_version worker_epoch request_digest wire_digest wire_protocol attempt_snapshot_digest step_snapshot_digest step_before_billing_confirmed step_before_updated_at finished_sequence finished_payload_digest started_model_steps run_reserved_quota step_reserved_quota settled_quota sent_at observed_at closed_at owner_exited live_authority_revoked closure_digest bridge_ledger_digest local_intent_digest consumed_intents bridge_sent receiver billing"),{receiver:receiver(v?.receiver),billing:billing(v?.billing)});
  const authority=(v:any)=>ordered(v,fields("PublicKey OwnerKey RunID AttemptID AllowedProofDigest AllowedClaimsDigest NotBefore ExpiresAt"));
  const reconciled=(v:any)=>ordered(v,fields("run_id attempt_id proof_digest claims_digest state released_quota receipt_sequence billing already_reconciled"),{billing:billing(v?.billing)});
  const goJSON=(v:any)=>JSON.stringify(v).replace(/[<>&\u2028\u2029]/g,ch=>"\\u"+ch.charCodeAt(0).toString(16).padStart(4,"0"));
  const sha=(v:any)=>teamBytesDigest(goJSON(v));
  const same=(a:any,b:any)=>canonicalJSON(a)===canonicalJSON(b);
  const signed=(key:any,keyID:any,signature:any,body:any,proofDigest:any,owner:any,runID:any,attemptID:any,at:any,domain:string)=>{
    if(!id(keyID)||!positive(at)||!id(owner)||!id(attemptID)||!id(runID)||!digest(proofDigest)||
      key.OwnerKey!==owner||key.RunID!==runID||key.AttemptID!==attemptID||key.AllowedProofDigest!==proofDigest||key.AllowedClaimsDigest!==sha(body)||
      !positive(key.NotBefore)||!positive(key.ExpiresAt)||key.NotBefore>at||at>=key.ExpiresAt||typeof key.PublicKey!=="string"||typeof signature!=="string")return invalid();
    const pub=Buffer.from(key.PublicKey,"base64"),sig=Buffer.from(signature,"base64");
    if(pub.length!==32||sig.length!==64||pub.toString("base64")!==key.PublicKey||sig.toString("base64")!==signature)return invalid();
    try {
      const publicKey=createPublicKey({key:Buffer.concat([Buffer.from("302a300506032b6570032100","hex"),pub]),format:"der",type:"spki"});
      if(!verify(null,Buffer.from(domain+"\0"+goJSON(body)),publicKey,sig))return invalid();
    }catch{return invalid();}
    return pub;
  };
  const b=birthEvent.payload,p=event.payload,a=p.authorization;
  const auth=ordered(b?.authorization,fields("schema owner_key attempt_id recovery fix_source_commit fix_evidence_digest prior_authorization_digest proof_digest claims_digest observed_payload_digest reconciled_payload_digest"),{recovery:recovery(b?.authorization?.recovery)});
  const proof=b?.proof,c=claims(proof?.claims),r=c.receiver,local=c.billing;
  const done=reconciled(proof?.reconciliation);
  const projected=ordered(proof,fields("claims reconciliation key_id claims_digest observed_sequence reconciled_sequence observed_payload_digest reconciled_payload_digest"),{claims:c,reconciliation:done});
  const key=authority(b?.historical_authority);
  ordered(b,fields("schema attempt_id previous_attempt_id request_digest created_at authorization_digest authorization key_id signature historical_authority proof"));
  if(b.schema!=="team-planner-ingress-repair-birth/v1"||auth.schema!=="team-planner-ingress-repair-authorization/v1"||
    b.attempt_id!==p.attempt_id||b.previous_attempt_id!==auth.attempt_id||b.request_digest!==p.request_digest||b.created_at!==p.created_at||
    !same(auth.recovery,a)||!digest(b.authorization_digest)||b.authorization_digest!==sha(auth)||
    typeof auth.fix_source_commit!=="string"||!/^[a-f0-9]{40}$/i.test(auth.fix_source_commit)||!digest(auth.fix_evidence_digest)||
    auth.owner_key!==c.owner_key||auth.attempt_id!==c.attempt_id||auth.proof_digest!==c.proof_digest||auth.claims_digest!==proof.claims_digest||
    auth.observed_payload_digest!==proof.observed_payload_digest||auth.reconciled_payload_digest!==proof.reconciled_payload_digest||
    !prior||prior.payload?.schema!=="team-planner-rejected-recovery-receipt/v1"||prior.payload.attempt_id!==c.attempt_id||
    prior.payload.authorization_digest!==auth.prior_authorization_digest||prior.payload.authorization_digest!==teamBytesDigest(canonicalJSON(prior.payload.authorization))||
    prior.payload.authorization.parent_attempt_id!==a.parent_attempt_id||prior.payload.authorization.run_id!==a.run_id||prior.payload.authorization.recovery_id===a.recovery_id)return invalid();
  signed(key,b.key_id,b.signature,auth,c.proof_digest,c.owner_key,c.run_id,c.attempt_id,b.created_at,"team-planner-ingress-repair-authorization/v1");
  if(a.issued_at<key.NotBefore||a.expires_at>key.ExpiresAt)return invalid();
  if(c.schema!=="team-planner-sent-ingress-rejection/v1"||c.run_id!==run.id||c.run_version!==run.version||c.worker_epoch!==run.worker_epoch||
    ![c.attempt_id,c.owner_key,c.claim_id].every(id)||c.attempt_id===b.attempt_id||c.request_digest!==prior.payload.request_digest||c.wire_protocol!=="responses"||
    ![c.proof_digest,c.request_digest,c.wire_digest,c.attempt_snapshot_digest,c.step_snapshot_digest,c.finished_payload_digest,c.closure_digest,c.bridge_ledger_digest,c.local_intent_digest].every(digest)||
    ![c.run_version,c.worker_epoch,c.finished_sequence,c.started_model_steps,c.step_reserved_quota,c.sent_at,c.observed_at,c.closed_at,c.step_before_updated_at,c.consumed_intents].every(positive)||
    !Number.isSafeInteger(c.run_reserved_quota)||c.run_reserved_quota<c.step_reserved_quota||!Number.isSafeInteger(c.settled_quota)||c.settled_quota<0||
    c.step_before_billing_confirmed!==true||c.bridge_sent!==true||c.owner_exited!==true||c.live_authority_revoked!==true||c.closed_at<c.sent_at||c.observed_at<c.closed_at||
    c.closed_at!==a.closed_at||c.closure_digest!==a.closure_digest||c.bridge_ledger_digest!==a.ledger_digest||
    r.canonical_planner_wire_digest!==c.wire_digest||r.proof_step_id!==c.attempt_id||r.proof_run_id!==c.run_id||
    !id(r.bridge_request_id)||!id(r.newapi_request_id)||typeof r.receiver_source!=="string"||!/^[a-f0-9]{40}$/i.test(r.receiver_source)||
    ![r.canonical_planner_wire_digest,r.planner_request_file_sha,r.proof_template_body_sha,r.proof_binding_digest,r.bridge_wire_sha,r.newapi_ingress_sha,r.newapi_upstream_sha,r.cpa_ingress_sha,r.cpa_downstream_sha,r.newapi_response_sha,r.bridge_response_sha,r.archive_digest,r.runtime_digest,r.receiver_binary_sha].every(digest)||
    r.bridge_wire_sha!==r.newapi_ingress_sha||r.newapi_upstream_sha!==r.cpa_ingress_sha||r.cpa_downstream_sha!==r.newapi_response_sha||
    r.branch!=="poolExecution/typed-billing-context-required"||r.code!=="pool_billing_context_required"||r.http_status!==409||r.provider_not_executed!==true||
    !Number.isSafeInteger(r.bridge_http_status)||r.bridge_http_status<100||r.bridge_http_status>599||
    local.local_outcome!=="known_zero_provider_execution"||local.local_actual_quota!==0||local.wallet_request_id!==r.newapi_request_id||
    !Number.isSafeInteger(local.wallet_debited_quota)||local.wallet_debited_quota<0||local.wallet_refunded_quota!==local.wallet_debited_quota||!digest(local.wallet_receipt_digest)||local.token_adjustment!=="unproven")return invalid();
  const observedEvent=events.find(e=>e.sequence===proof.observed_sequence&&e.kind==="planner.ingress_rejection_observed");
  const doneEvent=events.find(e=>e.sequence===proof.reconciled_sequence&&e.kind==="planner.ingress_rejection_reconciled");
  const finished=events.find(e=>e.sequence===c.finished_sequence&&e.kind==="planner.finished");
  if(!observedEvent||!doneEvent||!finished||prior.sequence>=finished.sequence||observedEvent.sequence!==finished.sequence+1||doneEvent.sequence!==observedEvent.sequence+1||birthEvent.sequence!==doneEvent.sequence+1||
    ![proof.observed_payload_digest,proof.reconciled_payload_digest,proof.claims_digest].every(digest)||proof.claims_digest!==sha(c)||
    !same(finished.payload,{actual_quota:0,attempt_id:c.attempt_id,pause_owned_by_planner:true,state:"unknown"})||
    sha(ordered(finished.payload,fields("actual_quota attempt_id pause_owned_by_planner state")))!==c.finished_payload_digest)return invalid();
  const o=observedEvent.payload,sourceKey=authority(o?.historical_authority);
  const observed=ordered(o,fields("attempt_id key_id key_digest claims_digest signature claims historical_authority"),{claims:claims(o?.claims),historical_authority:sourceKey});
  if(observed.attempt_id!==c.attempt_id||observed.key_id!==proof.key_id||observed.claims_digest!==proof.claims_digest||!same(observed.claims,c)||
    sha(observed)!==proof.observed_payload_digest||!same(reconciled(doneEvent.payload),done)||sha(done)!==proof.reconciled_payload_digest||
    done.run_id!==c.run_id||done.attempt_id!==c.attempt_id||done.proof_digest!==c.proof_digest||done.claims_digest!==proof.claims_digest||
    done.state!=="failed"||done.released_quota!==c.step_reserved_quota||done.receipt_sequence!==observedEvent.sequence||done.already_reconciled!==false||!same(done.billing,local)||
    !positive(observedEvent.created_at)||!positive(doneEvent.created_at)||observedEvent.created_at<finished.created_at||doneEvent.created_at<observedEvent.created_at||c.observed_at>observedEvent.created_at+5)return invalid();
  const pub=signed(sourceKey,observed.key_id,observed.signature,c,c.proof_digest,c.owner_key,c.run_id,c.attempt_id,observedEvent.created_at,"team-planner-sent-ingress-rejection/v1");
  if(teamBytesDigest(pub)!==observed.key_digest)return invalid();
  // The birth projection itself contains both original receipt hashes; it is
  // not a precreate receipt and never replaces the retained sent/intent facts.
  if(projected.reconciliation.receipt_sequence!==observedEvent.sequence)return invalid();
  return birthEvent.sequence;
}
/** A consumed local intent is not an unsent repair. The server's separate
 * receipt must reference both its positive pre-create proof and reconciliation;
 * the original intent, rejection and observation remain immutable. */
function preCreateRepairReceiptSequence(events:any[],event:any,closure:any,prior:any):number {
  const invalid=()=>{throw Error("team_original_resume_marker_unconfirmed");};
  const digest=(v:unknown)=>typeof v==="string"&&/^[a-f0-9]{64}$/.test(v);
  const id=(v:unknown)=>typeof v==="string"&&/^[A-Za-z0-9_-]{1,128}$/.test(v);
  const positive=(v:unknown)=>Number.isSafeInteger(v)&&Number(v)>0;
  const p=event.payload,a=p.authorization,c=closure.payload,auth=c?.authorization;
  if(c?.schema!=="team-planner-precreate-repair-receipt/v1"||c.attempt_id!==p.attempt_id||c.request_digest!==p.request_digest
    ||!auth||typeof auth!=="object"||Array.isArray(auth)
    ||!digest(c.authorization_digest)||c.authorization_digest!==teamBytesDigest(canonicalJSON(auth))
    ||canonicalJSON(auth?.recovery)!==canonicalJSON(a)||!id(auth?.attempt_id)||auth.attempt_id===p.attempt_id
    ||![auth.attempt_digest,auth.prior_authorization_digest,auth.evidence_digest].every(digest)
    ||auth.expected_event_sequence!==closure.sequence-1||auth.reconciliation_sequence!==auth.expected_event_sequence
    ||!positive(auth.receipt_sequence)||auth.receipt_sequence>=auth.reconciliation_sequence
    ||!prior||prior.payload.schema!=="team-planner-rejected-recovery-receipt/v1"
    ||prior.payload.attempt_id!==auth.attempt_id||prior.payload.authorization_digest!==auth.prior_authorization_digest
    ||prior.payload.authorization_digest!==teamBytesDigest(canonicalJSON(prior.payload.authorization))
    ||prior.payload.authorization.run_id!==a.run_id||prior.payload.authorization.rejection_sequence!==a.rejection_sequence
    ||prior.payload.authorization.recovery_id===a.recovery_id||prior.sequence>=auth.receipt_sequence)return invalid();
  const receipt=events.find(e=>e.sequence===auth.receipt_sequence&&e.kind==="planner.transport_rejected")?.payload;
  const done=events.find(e=>e.sequence===auth.reconciliation_sequence&&e.kind==="planner.unsent_reconciled")?.payload;
  const evidence=receipt?.evidence,provenance=evidence?.provenance;
  // TeamDocument is a JSON string on the Go wire, not an embedded object.
  // Its digest covers the original bytes, including ordering and whitespace.
  if(typeof provenance!=="string"||teamBytesDigest(provenance)!==evidence.evidence_digest)return invalid();
  let proof:any;
  try{proof=JSON.parse(provenance);}catch{return invalid();}
  if(!proof||typeof proof!=="object"||Array.isArray(proof))return invalid();
  if(receipt?.schema!=="team-planner-unsent-receipt/v1"||receipt.run_id!==a.run_id||receipt.attempt_id!==auth.attempt_id
    ||receipt.request_digest!==prior.payload.request_digest||receipt.historical_import!==true
    ||!id(receipt.owner_key)||!id(receipt.claim_id)||![receipt.request_digest,receipt.wire_digest].every(digest)
    ||typeof receipt.wire_protocol!=="string"||!receipt.wire_protocol
    ||![receipt.run_version,receipt.worker_epoch,receipt.sent_at].every(positive)
    ||done?.run_id!==a.run_id||done.attempt_id!==auth.attempt_id||done.state!=="failed"||done.already_reconciled!==false
    ||!Number.isSafeInteger(done.released_quota)||done.released_quota<0||done.receipt_sequence!==auth.receipt_sequence
    ||evidence?.source!=="verified_historical_bridge_precreate"||evidence.rejection_code!=="bridge_request_not_created"
    ||evidence.evidence_digest!==auth.evidence_digest||!digest(evidence.boundary_digest)
    ||proof?.schema!=="team-planner-bridge-precreate/v1"||proof.stage!=="forward_failed"
    ||!["session","ticket","websocket","hello"].includes(proof.origin_phase)
    ||proof.owner_exited!==true||proof.authority_revoked!==true||proof.request_created!==false
    ||proof.socket_send_observed!==false||proof.socket_send_count!==0||proof.first_status_observed!==false||proof.response_bytes_observed!==0
    ||![proof.terminal_at,proof.closed_at,evidence.observed_at].every(positive)
    ||proof.terminal_at<proof.sent_at||proof.closed_at<proof.terminal_at||evidence.observed_at<proof.closed_at
    ||!Number.isSafeInteger(proof.consumed_intents_before)||proof.consumed_intents_before<0
    ||!Number.isSafeInteger(proof.consumed_intents_after)||proof.consumed_intents_after-proof.consumed_intents_before!==1
    ||![proof.local_intent_digest,proof.provider_wire_digest,proof.ledger_digest,proof.closure_digest,proof.observer_digest,proof.runtime_digest,proof.terminal_digest].every(digest)
    ||proof.observer_digest!==evidence.boundary_digest
    ||["run_id","attempt_id","owner_key","claim_id","run_version","worker_epoch","request_digest","wire_digest","wire_protocol","sent_at"].some(k=>proof[k]!==receipt[k])
    ||["closed_at","closure_digest","ledger_digest"].some(k=>proof[k]!==a[k]))return invalid();
  return closure.sequence;
}
export class TeamOriginalResumeCoordinationJournal {
  constructor(private readonly db: TeamSqliteDatabase) {
    db.exec(`CREATE TABLE IF NOT EXISTS team_original_resume_coordination(
      recovery_key TEXT PRIMARY KEY,binding_raw TEXT NOT NULL,marker_raw TEXT NOT NULL,state TEXT NOT NULL,
      started_at INTEGER NOT NULL,next_check_at INTEGER NOT NULL,deadline_at INTEGER NOT NULL,
      observation_raw TEXT NOT NULL,failure_raw TEXT NOT NULL,attempt_count INTEGER NOT NULL);`);
    db.exec(`CREATE TABLE IF NOT EXISTS team_original_resume_coordination_events(
      sequence INTEGER PRIMARY KEY AUTOINCREMENT,recovery_key TEXT NOT NULL,at_ms INTEGER NOT NULL,kind TEXT NOT NULL,detail_raw TEXT NOT NULL);`);
  }
  private event(key:string,kind:string,detail:unknown,now=Date.now()):void {
    this.db.prepare("INSERT INTO team_original_resume_coordination_events(recovery_key,at_ms,kind,detail_raw) VALUES(?,?,?,?)")
      .run(key,now,kind,canonicalJSON(detail));
  }
  readDiagnostic(bindingRaw:string,detail:Record<string,unknown>):void {
    this.event(teamBytesDigest(bindingRaw),"pre-wake-read-diagnostic",{bindingRaw,...detail});
  }
  private decode(row: Record<string, unknown>): TeamOriginalResumeObservation {
    if (row.recovery_key !== teamBytesDigest(canonicalJSON({ bindingRaw: row.binding_raw, markerRaw: row.marker_raw }))
      || !["unknown","accepted","advanced"].includes(String(row.state))
      || ![row.started_at,row.next_check_at,row.deadline_at,row.attempt_count].every(Number.isSafeInteger) || Number(row.attempt_count)<1
      || Number(row.next_check_at) < Number(row.started_at) || Number(row.deadline_at) < Number(row.started_at))
      throw Error("team_original_resume_coordination_corrupt");
    return { key: String(row.recovery_key), bindingRaw: String(row.binding_raw), markerRaw: String(row.marker_raw),
      state: row.state as TeamOriginalResumeObservation["state"],startedAt:Number(row.started_at),nextCheckAt:Number(row.next_check_at),
      deadlineAt:Number(row.deadline_at),attemptCount:Number(row.attempt_count),observationRaw:String(row.observation_raw),failureRaw:String(row.failure_raw) };
  }
  latest(bindingRaw: string): TeamOriginalResumeObservation | undefined {
    const row=this.db.prepare("SELECT * FROM team_original_resume_coordination WHERE binding_raw=? ORDER BY started_at DESC,rowid DESC LIMIT 1").get(bindingRaw);
    return row && this.decode(row);
  }
  claim(bindingRaw: string, marker: Record<string,unknown>, now=Date.now()): TeamOriginalResumeObservation | undefined {
    const markerRaw=canonicalJSON(marker),key=teamBytesDigest(canonicalJSON({bindingRaw,markerRaw}));
    return sqliteTransaction(this.db,()=>{
      const same=this.db.prepare("SELECT * FROM team_original_resume_coordination WHERE recovery_key=?").get(key);
      if(same){
        if(this.latest(bindingRaw)?.key!==key)throw Error("team_original_resume_coordination_marker_regressed");
        const old=this.decode(same),failure=JSON.parse(old.failureRaw);
        if(old.state==="advanced" || now<old.nextCheckAt)return;
        if(now>=old.deadlineAt)throw Error("team_original_resume_coordination_observation_timeout");
        if(failure.code==="team_planner_disabled" || failure.status>=400 && failure.status<500 && ![408,429].includes(failure.status))
          throw Error("team_original_resume_coordination_protocol_conflict");
        const count=old.attemptCount+1,next=Math.min(old.deadlineAt,now+Math.min(3600000,5000*2**Math.min(20,count-1)));
        this.db.prepare("UPDATE team_original_resume_coordination SET state='unknown',attempt_count=?,next_check_at=? WHERE recovery_key=?").run(count,next,key);
        this.event(key,"wake-claimed",{attemptCount:count,nextCheckAt:next,deadlineAt:old.deadlineAt},now);
        return this.latest(bindingRaw)!;
      }
      const prior=this.latest(bindingRaw);
      if(prior){
        const previous=JSON.parse(prior.markerRaw),current=marker.payload as Record<string,unknown>;
        if(Number(marker.sequence)<=previous.sequence || Number(current.receipt_sequence)<=previous.payload.receipt_sequence)
          throw Error("team_original_resume_coordination_marker_regressed");
        this.event(prior.key,"superseded-by-server-marker-response-fact-retained",{successorKey:key},now);
      }
      // Covers the server's longest ordinary planner lifetime (360 seconds).
      // Expiry is a diagnostic fence, never permission to send again.
      const serverDeadline=(marker.payload as Record<string,unknown>).deadline_at;
      if(serverDeadline!==undefined&&(!Number.isSafeInteger(serverDeadline)||Number(serverDeadline)<=now))
        throw Error("team_original_resume_coordination_observation_timeout");
      const deadline=serverDeadline===undefined?now+360000:Math.min(now+360000,Number(serverDeadline));
      const next=Math.min(now+5000,deadline);
      this.db.prepare("INSERT INTO team_original_resume_coordination VALUES(?,?,?,'unknown',?,?,?,'{}','{}',1)")
        .run(key,bindingRaw,markerRaw,now,next,deadline);
      this.event(key,"wake-claimed",{attemptCount:1,nextCheckAt:next,deadlineAt:deadline},now);
      return this.latest(bindingRaw)!;
    });
  }
  accepted(key:string):void {sqliteTransaction(this.db,()=>{
    this.db.prepare("UPDATE team_original_resume_coordination SET state='accepted',failure_raw='{}' WHERE recovery_key=? AND state='unknown'").run(key);
    this.event(key,"wake-accepted-not-completed",{});
  });}
  failed(key:string,failure:{status?:number;code:string}):void {
    failure={...(Number.isSafeInteger(failure.status)?{status:failure.status}:{}),
      code:/^[A-Za-z][A-Za-z0-9_]{0,127}$/.test(failure.code)?failure.code:"transport_unconfirmed"};
    sqliteTransaction(this.db,()=>{
      this.db.prepare("UPDATE team_original_resume_coordination SET failure_raw=? WHERE recovery_key=? AND state='unknown'").run(canonicalJSON(failure),key);
      this.event(key,"wake-unconfirmed",failure);
    });
  }
  observe(value:TeamOriginalResumeObservation,run:Record<string,unknown>,now=Date.now()): boolean {
    const marker=JSON.parse(value.markerRaw).payload;
    const advanced=run.state!=="planning" || run.version!==marker.run_version || run.worker_epoch!==marker.worker_epoch;
    this.db.prepare("UPDATE team_original_resume_coordination SET observation_raw=?,next_check_at=?,state=? WHERE recovery_key=?")
      .run(canonicalJSON({at:now,state:run.state,version:run.version,workerEpoch:run.worker_epoch,eventSequence:run.event_sequence,
        reason:advanced?"server_progress_observed":"awaiting_server_progress_same_marker_only"}),Math.max(value.nextCheckAt,Math.min(now+5000,value.deadlineAt)),advanced?"advanced":value.state,value.key);
    if(!advanced && now>=value.deadlineAt){
      this.db.prepare("UPDATE team_original_resume_coordination SET next_check_at=? WHERE recovery_key=?").run(now+3600000,value.key);
      this.event(value.key,"observation-deadline",{nextAction:"query-original-server-attempt-or-explicit-unsent-reconciliation",nextCheckAt:now+3600000},now);
      throw Error("team_original_resume_coordination_observation_timeout");
    }
    return advanced;
  }
}

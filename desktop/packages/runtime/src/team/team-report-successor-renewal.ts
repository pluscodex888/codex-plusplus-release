import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import { parseTeamJSON,canonicalJSON,teamBytesDigest } from "./team-context-protocol";
import { teamReportSuccessorLeaseToken, teamReportSuccessorGrantGeneration, verifyTeamReportSuccessorGrant, isTeamReviewSuccessor,
  TEAM_REPORT_SUCCESSOR_SCHEMA, TEAM_REVIEW_SUCCESSOR_SCHEMA, teamReportSuccessorAuthority } from "./team-report-successor";
import type { TeamRoleAttemptStore } from "./team-role-attempt-store";
import type { TeamProtectedGrantStore } from "./team-protected-grant";
import { bindTeamRoleLifetimeClock } from "./team-role-lifetime";
import { teamBudgetRequestPayload } from "./team-budget-request-evidence";

/** An event locates a candidate only. Absence of a sent event is NOT authority
 * to replay; the server's retry transaction proves the exact failed boundary. */
export async function observeFailedSuccessorStep(p:{runId:string;taskId:string;after:number;through:number;
  transport:TeamControlTransport;signal:AbortSignal;assertScope():void}):Promise<string>{
  if(!Number.isSafeInteger(p.after)||!Number.isSafeInteger(p.through)||p.after<0||p.through<=p.after)
    throw Error("team_report_successor_failure_unobserved");
  let cursor=p.after,candidate:string|undefined;
  for(let page=0;page<4&&cursor<p.through;page++){
    p.assertScope();p.signal.throwIfAborted();
    const response=await typedTeamClient(p.transport)("run_events",undefined,{runId:p.runId,afterSequence:String(cursor)},p.signal);
    p.assertScope();p.signal.throwIfAborted();
    const payload=decodeTeamControlJSON(response),data=payload.data as Record<string,any>;
    if(response.status!==200||payload.success!==true||!Array.isArray(data?.events)||!data.events.length||data.events.length>200)
      throw Error("team_report_successor_failure_unobserved");
    for(const event of data.events){
      if(!Number.isSafeInteger(event.sequence)||event.sequence!==cursor+1)throw Error("team_report_successor_event_gap");
      if(event.sequence>p.through)break;
      cursor=event.sequence;
      if(event.payload?.task_id!==p.taskId)continue;
      if(event.kind==="model_step.reserved"||event.kind==="model_step.sent")candidate=undefined;
      if(event.kind==="model_step.finished")candidate=event.payload.outcome==="failed"
        &&/^[a-f0-9]{32}$/.test(event.payload.step_id)?event.payload.step_id:undefined;
    }
    if(!Number.isSafeInteger(data.cursor)||data.cursor<cursor)throw Error("team_report_successor_event_gap");
  }
  if(cursor!==p.through||!candidate)throw Error("team_report_successor_failure_unobserved");
  return candidate;
}

export async function retryUnsentTeamReportSuccessor(p:{attemptId:string;taskRevision:number;failedStepId:string;
  attempts:TeamRoleAttemptStore;grants:Pick<TeamProtectedGrantStore,"restore"|"protect">;
  transport:TeamControlTransport;signal:AbortSignal;assertScope():void}):Promise<Record<string,unknown>>{
  const check=()=>{p.assertScope();p.signal.throwIfAborted();};check();
  const attempt=p.attempts.beginUnsentReportSuccessorRetry(p.attemptId,p.taskRevision,p.failedStepId);
  const intent=attempt.reportSuccessor!,retry=intent.unsentRetry!,prior=attempt.grant!;
  const authority=verifyTeamReportSuccessorGrant(prior.grantSnapshot,attempt,intent,"active");
  const original=p.grants.restore(intent.previous.grant.reference.ref,intent.previous.grant.binding);
  const predecessor=p.grants.restore(prior.reference.ref,prior.binding);
  if(!original||!predecessor)throw Error("team_report_successor_credential_unavailable");
  const token=teamReportSuccessorLeaseToken(original.token,attempt.id,retry.newRequestKey,retry.predecessorGrantId);
  const receipt=intent.receipt.result as Record<string,unknown>;
  const request={schema:isTeamReviewSuccessor(intent.receipt)?TEAM_REVIEW_SUCCESSOR_SCHEMA:TEAM_REPORT_SUCCESSOR_SCHEMA,
    ...(isTeamReviewSuccessor(intent.receipt)?{correction_kind:"review_decision"}:{}),phase:"retry_unsent",
    correction_id:receipt.report_correction_id,original_step_id:receipt.step_id,original_grant_id:receipt.grant_id,
    original_grant_token:original.token,original_request_key:intent.originalRequestKey,
    report_digest:receipt.original_report_digest,receipt_sequence:receipt.receipt_sequence,evidence_digest:receipt.evidence_digest,
    client_attempt_id:attempt.id,native_thread_id:intent.previous.runtime.nativeThreadId,
    run_version:attempt.seed.runVersion,worker_epoch:attempt.seed.workerEpoch,task_revision:retry.taskRevision,
    new_request_key:retry.newRequestKey,previous_request_key:retry.previousRequestKey,failed_step_id:retry.failedStepId,
    activation_nonce:authority.activation_nonce,new_client_canonical_digest:intent.proposal!.clientCanonicalDigest,
    new_client_request:parseTeamJSON(intent.proposal!.bodyRaw),resume_grant_id:retry.predecessorGrantId,resume_grant_token:predecessor.token};
  const response=await typedTeamClient(p.transport)("grant_issue",Buffer.from(JSON.stringify({task_id:attempt.seed.taskId,
    client_instance_id:attempt.scope.clientInstanceId,grant_token:token,report_correction_successor:request})),{runId:attempt.seed.runId},p.signal);
  check();const payload=decodeTeamControlJSON(response),grant=payload.data as Record<string,unknown>;
  if(response.status!==200||payload.success!==true||!grant||grant.token!==token||typeof grant.grant_id!=="string"
    ||!/^[a-f0-9]{32}$/.test(grant.grant_id))throw Error("team_report_successor_retry_unconfirmed");
  const next=teamReportSuccessorAuthority(grant.report_correction_successor);
  if(!next||next.state!=="active"||next.new_request_key!==retry.newRequestKey)throw Error("team_report_successor_retry_unconfirmed");
  const binding={...prior.binding,grantId:grant.grant_id,threadGeneration:teamReportSuccessorGrantGeneration(attempt,next,grant.grant_id)};
  const {token:_secret,...snapshot}=grant;
  const reference=p.grants.protect(binding,{token,expiresAtMs:Number(grant.expires_at)*1000});
  // All receipt, counter, predecessor, history and scope checks occur in this
  // transaction before either the new capability or history becomes active.
  p.attempts.confirmUnsentReportSuccessorRetry(attempt.id,{binding,reference,grantSnapshot:snapshot});
  if(Number(grant.expires_at)<=Number(grant.server_now))return renewUnreservedTeamReportSuccessor(p);
  bindTeamRoleLifetimeClock(grant,response);return grant;
}

/** Preserve raw values (including number spelling and history bytes); replace
 * only the transport capability. The old credential is never copied. */
export function bindRetainedSuccessorRequest(savedPayload: string, prepared: string): string {
  if (teamBudgetRequestPayload(savedPayload) !== savedPayload) throw Error("team_report_successor_unverified");
  const current = parseTeamJSON(prepared) as Record<string, any>;
  if (typeof current.metadata?.aiopentool_team !== "string") throw Error("team_model_grant_mismatch");
  const fields: Array<[string,string]> = [], metadata: Array<[string,string]> = [];
  parseTeamJSON(savedPayload,(path,raw)=>{
    if(path.length===1)fields.push([path[0],raw]);
    if(path.length===2&&path[0]==="metadata")metadata.push([path[1],raw]);
  });
  const field=([key,raw]:[string,string])=>JSON.stringify(key)+":"+raw;
  const auth='"aiopentool_team":'+JSON.stringify(current.metadata.aiopentool_team);
  const meta="{"+[...metadata.map(field),auth].join(",")+"}";
  const result="{"+[...fields.map(([key,raw])=>field([key,key==="metadata"?meta:raw])),
    ...(fields.some(([key])=>key==="metadata")?[]:['"metadata":'+meta])].join(",")+"}";
  if(teamBudgetRequestPayload(result)!==savedPayload)throw Error("team_report_successor_unverified");
  return result;
}

/** Native housekeeping is observed but deliberately NOT added to the saved
 * upstream request/history. Validate its owned rollout provenance separately
 * from the immutable model payload; a changed installed skill is not a new
 * user command and must not force the original task to restart. */
export function validateRetainedSuccessorNativeProjection(p:{before:Record<string,any>;next:Record<string,any>;
  requestKey:string;turnId:string;startedAtMs:number;endedAtMs:number;rawItems:string[]}):void{
  const fail=():never=>{throw Error("team_report_successor_projection_changed");};
  const {before,next}=p;
  if(!Array.isArray(before.items)||!Array.isArray(before.shadows)||!Array.isArray(next.items)||!Array.isArray(next.shadows)
    ||next.pending!==p.requestKey||before.pending!==p.requestKey||next.items.length<before.items.length||next.shadows.length!==next.items.length
    ||canonicalJSON({...next,items:before.items,shadows:before.shadows})!==canonicalJSON(before)
    ||before.items.some((raw:any,i:number)=>raw!==next.items[i]||before.shadows[i]!==next.shadows[i]))fail();
  const added=next.items.slice(before.items.length);if(added.length!==p.rawItems.length||added.length>2)fail();
  const kinds=new Set<string>();
  for(let i=0;i<added.length;i++){
    const saved=parseTeamJSON(p.rawItems[i]) as Record<string,any>,wire=parseTeamJSON(added[i]) as Record<string,any>;
    const {internal_chat_message_metadata_passthrough:meta,...projected}=saved;
    const kind=meta?.content_item_kinds?.[0];
    if(!meta||Object.keys(meta).sort().join(",")!=="content_item_kinds,create_time,turn_id"||meta.turn_id!==p.turnId
      ||!Array.isArray(meta.content_item_kinds)||meta.content_item_kinds.length!==1||kinds.has(kind)
      ||!Number.isFinite(meta.create_time)||meta.create_time*1000<p.startedAtMs||meta.create_time*1000>p.endedAtMs
      ||canonicalJSON(projected)!==canonicalJSON(wire)||next.shadows[before.items.length+i]!==teamBytesDigest(added[i])
      ||wire.type!=="message"||!(kind==="host_skills.instructions"&&wire.role==="developer"||kind==="environments.environment_context"&&wire.role==="user")
      ||!Array.isArray(wire.content)||!wire.content.length||wire.content.some((v:any)=>v.type!=="input_text"||typeof v.text!=="string"))fail();
    kinds.add(kind);
  }
}

/** Only obtains a replacement lease. The server atomically confirms that the
 * activated original request has no model step, revokes the predecessor, and
 * preserves its identity/budget. This never starts native, sends a model,
 * clears a send intent, or treats a timeout as permission to replay. */
export async function renewUnreservedTeamReportSuccessor(p: {
  attemptId: string; taskRevision: number; attempts: TeamRoleAttemptStore;
  grants: Pick<TeamProtectedGrantStore, "restore" | "protect">;
  transport: TeamControlTransport; signal: AbortSignal; assertScope(): void;
}): Promise<Record<string, unknown>> {
  const check = () => { p.assertScope(); p.signal.throwIfAborted(); };
  check();
  const attempt = p.attempts.beginUnreservedReportSuccessorRenewal(p.attemptId, p.taskRevision);
  const intent = attempt.reportSuccessor!, renewal = intent.unreservedRenewal!, prior = attempt.grant!;
  const authority = verifyTeamReportSuccessorGrant(prior.grantSnapshot, attempt, intent, "active");
  const original = p.grants.restore(intent.previous.grant.reference.ref, intent.previous.grant.binding);
  const predecessor = p.grants.restore(prior.reference.ref, prior.binding);
  if (!original || !predecessor) throw Error("team_report_successor_credential_unavailable");
  const token = teamReportSuccessorLeaseToken(original.token, attempt.id, intent.requestKey, renewal.predecessorGrantId);
  const receipt = intent.receipt.result as Record<string, unknown>;
  const request = {
    schema: isTeamReviewSuccessor(intent.receipt) ? TEAM_REVIEW_SUCCESSOR_SCHEMA : TEAM_REPORT_SUCCESSOR_SCHEMA,
    ...(isTeamReviewSuccessor(intent.receipt) ? {correction_kind: "review_decision"} : {}), phase: "resume",
    correction_id: receipt.report_correction_id, original_step_id: receipt.step_id, original_grant_id: receipt.grant_id,
    original_grant_token: original.token, original_request_key: intent.originalRequestKey,
    report_digest: receipt.original_report_digest, receipt_sequence: receipt.receipt_sequence, evidence_digest: receipt.evidence_digest,
    client_attempt_id: attempt.id, native_thread_id: intent.previous.runtime.nativeThreadId,
    run_version: attempt.seed.runVersion, worker_epoch: attempt.seed.workerEpoch, task_revision: renewal.taskRevision,
    new_request_key: intent.requestKey, activation_nonce: authority.activation_nonce,
    new_client_canonical_digest: intent.proposal!.clientCanonicalDigest,
    new_client_request: parseTeamJSON(intent.proposal!.bodyRaw),
    resume_grant_id: renewal.predecessorGrantId, resume_grant_token: predecessor.token,
  };
  const response = await typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
    task_id: attempt.seed.taskId, client_instance_id: attempt.scope.clientInstanceId, grant_token: token,
    report_correction_successor: request,
  })), {runId: attempt.seed.runId}, p.signal);
  check();
  const payload = decodeTeamControlJSON(response), grant = payload.data as Record<string, unknown>;
  if (response.status !== 200 || payload.success !== true || !grant || grant.token !== token)
    throw Error("team_report_successor_renewal_unconfirmed");
  const next = verifyTeamReportSuccessorGrant(grant, attempt, intent, "active");
  if (Number(grant.expires_at) <= Number(grant.server_now)) throw Error("team_report_successor_expired");
  const {token: _secret, ...snapshot} = grant;
  const binding = {...prior.binding, grantId: String(grant.grant_id),
    threadGeneration: teamReportSuccessorGrantGeneration(attempt, next, String(grant.grant_id))};
  const reference = p.grants.protect(binding, {token, expiresAtMs: Number(grant.expires_at) * 1000});
  p.attempts.recordUnreservedReportSuccessorRenewal(attempt.id, {binding, reference, grantSnapshot: snapshot});
  bindTeamRoleLifetimeClock(grant, response);
  return grant;
}

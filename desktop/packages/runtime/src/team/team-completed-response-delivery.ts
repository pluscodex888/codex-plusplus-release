import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import type { TeamRoleAttempt, TeamCompletedResponseDelivery } from "./team-role-attempt-store";
import { teamTransportRecoveryAuthority, type TeamTransportRecoveryAuthority } from "./team-not-forwarded-recovery";
import { TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA, teamOrdinaryCompletedResponseRecoveryKey, verifyTeamOrdinaryCompletedResponse, type TeamOrdinaryCompletedResponse } from "./team-ordinary-completed-response";

export const TEAM_COMPLETED_RESPONSE_SCHEMA = "team-role-completed-response-continuation/v1";
export interface TeamCompletedResponseDescriptor extends Record<string, unknown> {
  schema: "team-role-completed-response/v1"; source_grant_id: string; step_id: string; request_key: string;
  request_digest: string; response_digest: string; transport_sha256: string; delivery_sse_sha256: string; evidence_digest: string;
}
export interface TeamCompletedResponseControl { attemptId: string; completedResponse: TeamCompletedResponseDescriptor;
  activeResume?: boolean;
  activeResumePermit?: string;
  ordinary?: TeamOrdinaryCompletedResponse;
  reconciled?: TeamOrdinaryCompletedResponse;
  deliveredRejection?: import("./team-delivered-rejection-continuation").TeamDeliveredRejectionDescriptor;
  preparedPredecessor?: import("./team-delivered-rejection-continuation").TeamDeliveredRejectionPreparedPredecessor }
const fail = (): never => { throw Error("team_completed_response_unverified"); };
export function teamCompletedResponseDescriptor(value: unknown): TeamCompletedResponseDescriptor {
  if (!value || typeof value !== "object" || Array.isArray(value)) return fail();
  const v = value as Record<string, unknown>;
  if (Object.keys(v).sort().join(",") !== "delivery_sse_sha256,evidence_digest,request_digest,request_key,response_digest,schema,source_grant_id,step_id,transport_sha256"
    || v.schema !== "team-role-completed-response/v1"
    || !["source_grant_id", "step_id"].every(key => typeof v[key] === "string" && /^[a-f0-9]{32}$/.test(String(v[key])))
    || typeof v.request_key !== "string" || !/^[A-Za-z0-9:_-]{1,128}$/.test(v.request_key)
    || !["request_digest", "response_digest", "transport_sha256", "delivery_sse_sha256", "evidence_digest"].every(key => typeof v[key] === "string" && /^[a-f0-9]{64}$/.test(String(v[key])))) fail();
  return v as TeamCompletedResponseDescriptor;
}
/** Select by the complete immutable source binding. Historical deliveries are
 * never a mutable current slot and a changed digest cannot alias an old key. */
export function teamCompletedResponseDelivery(attempt: TeamRoleAttempt, descriptor?: TeamCompletedResponseDescriptor): TeamCompletedResponseDelivery | undefined {
  if (!descriptor) return attempt.completedResponseDelivery;
  teamCompletedResponseDescriptor(descriptor);
  const rows = [attempt.completedResponseDelivery, ...(attempt.completedResponseDeliverySuccessors ?? [])].filter((v): v is TeamCompletedResponseDelivery => !!v);
  const matching = rows.filter(row => row.descriptor.step_id === descriptor.step_id || row.descriptor.request_key === descriptor.request_key);
  if (matching.length > 1 || matching.some(row => canonicalJSON(row.descriptor) !== canonicalJSON(descriptor))) fail();
  return matching[0];
}
export function verifyTeamCompletedResponseGrant(grant: Record<string, unknown>, attempt: TeamRoleAttempt,
  state: "prepared" | "active"): TeamTransportRecoveryAuthority {
  const root = attempt.notForwardedResume, authority = teamTransportRecoveryAuthority(grant.transport_recovery);
  const ordinary = authority?.schema === TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA;
  const intent = authority?.schema === TEAM_COMPLETED_RESPONSE_SCHEMA || ordinary
    ? teamCompletedResponseDelivery(attempt, teamCompletedResponseDescriptor(authority.completed_response)) : undefined;
  if (!intent || !authority || authority.state !== state || (ordinary ? !intent.ordinary || !!root : !root)
    || canonicalJSON(teamCompletedResponseDescriptor(authority.completed_response)) !== canonicalJSON(intent.descriptor)
    || authority.client_attempt_id !== attempt.id
    || authority.native_thread_id !== intent.previous.runtime.nativeThreadId || authority.run_version !== attempt.seed.runVersion
    || authority.worker_epoch !== attempt.seed.workerEpoch || !Number.isSafeInteger(authority.task_revision)
    || grant.execution_lifetime !== undefined || grant.report_correction !== undefined
    || typeof grant.grant_id !== "string" || !/^[a-f0-9]{32}$/.test(grant.grant_id) || grant.grant_id === intent.descriptor.source_grant_id
    || !Number.isSafeInteger(grant.expires_at) || Number(grant.expires_at) <= 0 || Number(grant.expires_at) > authority.deadline
    || !Number.isSafeInteger(grant.server_now)) return fail();
  if (ordinary) {
    verifyTeamOrdinaryCompletedResponse(attempt, intent.descriptor, intent.ordinary!);
    const key = teamOrdinaryCompletedResponseRecoveryKey(attempt, intent.descriptor, intent.ordinary!);
    if (authority.id !== key || authority.recovery_key !== key || authority.original_step_id !== intent.descriptor.step_id
      || authority.original_grant_id !== intent.descriptor.source_grant_id || authority.original_request_key !== intent.descriptor.request_key
      || authority.new_request_key !== intent.descriptor.request_key || authority.receipt_sequence !== intent.ordinary!.receipt.receipt_sequence
      || authority.evidence_digest !== intent.descriptor.evidence_digest || intent !== attempt.completedResponseDelivery
      || authority.reconciliation_receipt === undefined || canonicalJSON(authority.reconciliation_receipt) !== canonicalJSON(intent.ordinary!.receipt)) fail();
  } else if (authority.id !== root!.recoveryKey || authority.recovery_key !== root!.recoveryKey
    || authority.original_step_id !== root!.receipt.step_id || authority.original_grant_id !== root!.receipt.grant_id
    || authority.original_request_key !== root!.originalRequestKey || authority.new_request_key !== root!.requestKey
    || authority.receipt_sequence !== root!.receipt.receipt_sequence || authority.evidence_digest !== root!.receipt.evidence_digest
    || authority.claim_id !== root!.receipt.claim_id) fail();
  if (intent !== attempt.completedResponseDelivery) {
    const previous = intent.previous.grant, priorAuthority = teamTransportRecoveryAuthority(previous.grantSnapshot.transport_recovery);
    if (authority.predecessor_grant_id !== previous.binding.grantId
      || authority.predecessor_deadline !== previous.grantSnapshot.expires_at
      || !Number.isSafeInteger(priorAuthority?.predecessor_event_sequence)
      || !Number.isSafeInteger(authority.predecessor_event_sequence)
      || Number(authority.predecessor_event_sequence) <= Number(priorAuthority!.predecessor_event_sequence)) fail();
    if (state === "active") {
      const prepared = teamTransportRecoveryAuthority(intent.preparation?.grant.grantSnapshot.transport_recovery);
      if (!prepared || ["predecessor_grant_id", "predecessor_deadline", "predecessor_event_sequence"]
        .some(key => authority[key] !== prepared[key])) fail();
    }
  }
  for (const key of ["run_id", "task_id", "client_instance_id", "workspace_id", "workspace_epoch", "run_version", "worker_epoch", "model", "reasoning_effort", "bundle_digest", "capabilities_digest", "allowed_tools", "write_paths"])
    if (canonicalJSON(grant[key]) !== canonicalJSON(intent.previous.grant.grantSnapshot[key])) fail();
  if (state === "active" && (!intent.proposal || authority.delivery_turn_id !== intent.proposal.runtime.nativeTurnId
    || authority.delivery_proposal_digest !== intent.proposal.digest || authority.delivery_input_digest !== intent.proposal.inputDigest)) fail();
  if (state === "prepared" && ["delivery_turn_id", "delivery_proposal_digest", "delivery_input_digest"].some(key => authority[key] !== undefined && authority[key] !== "")) fail();
  return authority;
}
export function teamCompletedResponseProposalDigest(attemptId: string, descriptor: TeamCompletedResponseDescriptor,
  proposal: { runtime: { runtimeInstanceId: string; nativeThreadId: string; nativeTurnId: string }; historyBeforeSha256: string; historyAfterSha256: string; inputDigest: string }): string {
  return teamBytesDigest(canonicalJSON(["team-completed-response-delivery-proposal/v1", attemptId, descriptor, proposal]));
}

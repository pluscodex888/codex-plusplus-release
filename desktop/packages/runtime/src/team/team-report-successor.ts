import { canonicalJSON, parseTeamJSON, teamBytesDigest } from "./team-context-protocol";
import { createHmac } from "node:crypto";
import { teamReportCorrectionAuthority, teamReportCorrectionDigest } from "./team-report-correction-grant";
import type { TeamRoleAttempt, TeamRoleAttemptGrant, TeamRoleAttemptRuntime, TeamRoleAttemptStop, TeamRoleReportCorrection } from "./team-role-attempt-store";
import type { TeamRoleCleanupFact } from "./team-role-cleanup";
import { teamReviewCorrectionAuthority, verifyTeamReviewCorrectionControl, type TeamReviewCorrectionIntent } from "./team-review-correction";

export const TEAM_REPORT_SUCCESSOR_SCHEMA = "team-report-correction-successor/v1";
export const TEAM_REVIEW_SUCCESSOR_SCHEMA = "team-review-correction-successor/v1";
export function isTeamReviewSuccessor(receipt: Record<string, unknown>): boolean {
  const result = object(receipt.result);
  return result.schema === "team-review-correction-not-forwarded-reconciliation/v1" && result.correction_kind === "review_decision";
}
export function teamReportSuccessorLeaseToken(originalToken: string, attemptId: string, requestKey: string, predecessorGrantId?: string): string {
  return createHmac("sha256", originalToken).update(canonicalJSON(
    [TEAM_REPORT_SUCCESSOR_SCHEMA, attemptId, requestKey, ...(predecessorGrantId ? ["lease", predecessorGrantId] : [])])).digest("hex");
}
export interface TeamReportSuccessorControl { attemptId: string; receipt: Record<string, unknown>; resumePreparedGrantId?: string }
export interface TeamSuccessorStoppedExecution {
  grant: TeamRoleAttemptGrant; runtime: TeamRoleAttemptRuntime; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact;
}
export interface TeamSuccessorUnsentRetryReceipt extends Record<string, unknown> {
  schema: "team-report-successor-unsent-retry/v1"; receipt_sequence: number;
  successor_id: string; failed_step_id: string; previous_grant_id: string; previous_request_key: string;
  new_request_key: string; grant_id: string; client_canonical_digest: string;
  run_started_model_steps: number; task_started_model_steps: number;
}
export interface TeamSuccessorUnsentRetry {
  failedStepId: string; previousRequestKey: string; newRequestKey: string; predecessorGrantId: string;
  taskRevision: number; requestedAtMs: number;
}
export interface TeamSuccessorConfirmedUnsentRetry extends TeamSuccessorUnsentRetry {
  receipt: TeamSuccessorUnsentRetryReceipt; confirmedAtMs: number;
  previous: TeamSuccessorStoppedExecution & {historyRaw: string; historyAfterSha256: string};
}
export interface TeamReportSuccessorIntent {
  receipt: Record<string, unknown>; requestKey: string; originalRequestKey: string; historyBindingId: string;
  originalHistorySha256: string; sourceSha256: string; createdAtMs: number;
  previous: { state: "unknown"; correction?: TeamRoleReportCorrection; reviewCorrection?: TeamReviewCorrectionIntent;
    historyRaw?: string; grant: TeamRoleAttemptGrant; runtime: TeamRoleAttemptRuntime; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact };
  // Issuance is durable before native exists. Old leases remain audit facts;
  // tokens are derived from the protected original credential, never stored here.
  leaseRequests?: Array<{ taskRevision: number; predecessorGrantId?: string; requestedAtMs: number;
    grantSnapshot?: Record<string, unknown>; observedServerNow?: number }>;
  preparation?: { runtimeInstanceId: string; startedAtMs: number; grant: TeamRoleAttemptGrant };
  preparationCleanup?: TeamRoleCleanupFact;
  localRejections?: import("./team-owned-provider").TeamOwnedProviderRejection[];
  rpcRejections?: import("./team-owned-app-server").TeamOwnedRPCRejection[];
  observation?: { state: "prepared" | "active" | "consumed"; grantSnapshot: Record<string, unknown>; observedAtMs: number };
  proposal?: { runtime: TeamRoleAttemptRuntime; historyBeforeSha256: string; historyAfterSha256: string;
    clientCanonicalDigest: string; bodyRaw: string; preparedAtMs: number };
  activatedAtMs?: number;
  sendIntentAtMs?: number;
  reviewAcceptedAtMs?: number;
  unsentRetry?: TeamSuccessorUnsentRetry;
  unsentRetries?: TeamSuccessorConfirmedUnsentRetry[];
  /** A server-confirmed replacement lease for an activated request that has
   * no reserved/sent model step. This does not clear the original send intent
   * or authorize a local runtime restart by itself. */
  unreservedRenewal?: { predecessorGrantId: string; taskRevision: number; requestedAtMs: number;
    adoptedUnsentRetry?: true; previousStopped?: TeamSuccessorStoppedExecution;
    grant?: TeamRoleAttemptGrant; observedServerNow?: number;
    execution?: { runtimeInstanceId: string; startedAtMs: number;
      previous: {grant: TeamRoleAttemptGrant; runtime: TeamRoleAttemptRuntime; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact};
      runtime?: TeamRoleAttemptRuntime; nativeProjectionSha256?: string; activatedAtMs?: number; sendIntentAtMs?: number } };
  // Closed executions remain immutable audit facts. A new control request
  // still needs the server's atomic no-reservation confirmation before native
  // can start; retiring a local record alone never authorizes another send.
  unreservedRenewalHistory?: Array<{renewal: NonNullable<TeamReportSuccessorIntent["unreservedRenewal"]>;
    stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact; retiredAtMs: number; requestKey?: string}>;
}
export interface TeamReportSuccessorAuthority extends Record<string, unknown> {
  schema: typeof TEAM_REPORT_SUCCESSOR_SCHEMA | typeof TEAM_REVIEW_SUCCESSOR_SCHEMA; correction_kind?: "review_decision";
  id: string; correction_id: string; state: "prepared" | "active" | "consumed";
  original_step_id: string; original_grant_id: string; original_request_key: string; report_digest: string;
  receipt_sequence: number; evidence_digest: string; reconciliation_receipt: Record<string, unknown>;
  client_attempt_id: string; native_thread_id: string; new_request_key: string; activation_nonce: string;
  deadline: number; lease_created_at: number; run_started_model_steps: number; task_started_model_steps: number;
  new_client_canonical_digest?: string; first_model_step_id?: string;
  unsent_retry?: TeamSuccessorUnsentRetryReceipt;
}
const invalid = (): never => { throw Error("team_report_successor_unverified"); };
const object = (v: unknown): Record<string, unknown> => { if (!v || typeof v !== "object" || Array.isArray(v)) return invalid(); return v as Record<string, unknown>; };
const hex = (v: unknown, n: number) => typeof v === "string" && new RegExp(`^[a-f0-9]{${n}}$`).test(v);
const id = (v: unknown) => typeof v === "string" && /^[a-zA-Z0-9:_-]{1,128}$/.test(v);
const integer = (v: unknown, minimum = 1) => Number.isSafeInteger(v) && Number(v) >= minimum;

/** The saved 502 is diagnostic only. This exact server envelope binds the
 * trusted historical proof to the original activated correction and request. */
export function verifyTeamReportSuccessorReceipt(envelope: Record<string, unknown>, attempt: TeamRoleAttempt): { result: Record<string, unknown>; proof: Record<string, unknown> } {
  const previous = attempt.reportSuccessor?.previous;
  const result = object(envelope.result);
  if (Object.keys(envelope).sort().join(",") !== "proof,result" || typeof envelope.proof !== "string") return invalid();
  const proof = object(parseTeamJSON(envelope.proof));
  const review = isTeamReviewSuccessor(envelope), grant = previous?.grant ?? attempt.grant;
  const reviewIntent = previous?.reviewCorrection ?? attempt.reviewCorrection;
  const correction = review ? reviewIntent : previous?.correction ?? attempt.reportCorrection;
  const authority = review ? teamReviewCorrectionAuthority(grant?.grantSnapshot.report_correction) : teamReportCorrectionAuthority(grant?.grantSnapshot.report_correction);
  if (review) {
    if (!reviewIntent || previous?.correction || previous && !previous.reviewCorrection
      || !reviewIntent.activatedAtMs || !reviewIntent.sendIntentAtMs || !reviewIntent.proposal || reviewIntent.reviewAcceptedAtMs
      || canonicalJSON(reviewIntent) !== canonicalJSON(attempt.reviewCorrection)) return invalid();
    verifyTeamReviewCorrectionControl(reviewIntent.control, attempt, reviewIntent.previous.terminal);
  } else if (result.correction_kind !== undefined || proof.correction_kind !== undefined || previous?.reviewCorrection) return invalid();
  const digest = review ? reviewIntent!.control.originalReviewDigest : teamReportCorrectionDigest(attempt);
  const originalStep = review ? reviewIntent!.control.originalModelStepId : attempt.reportRejections?.[0]?.terminal.modelStepId;
  if (!correction || !grant || !authority || correction.requestKey === undefined || correction.historyBindingId === undefined
    || !review && (correction as TeamRoleReportCorrection).originalReportDigest !== attempt.reportRejections?.[0]?.report.digest
    || result.schema !== (review ? "team-review-correction-not-forwarded-reconciliation/v1" : "team-report-correction-not-forwarded-reconciliation/v1") || result.state !== "failed"
    || result.run_state !== "paused" || result.task_state !== "running" || result.actual_quota !== 0
    || result.next_action !== "await_explicit_report_only_successor" || !integer(result.released_quota, 0)
    || !integer(result.source_event_sequence) || result.receipt_sequence !== Number(result.source_event_sequence) + 1
    || !["step_id", "claim_id", "grant_id", "report_correction_id", "original_report_model_step_id"].every(k => hex(result[k],32))
    || !["evidence_digest", "request_digest", "wire_digest", "original_report_digest"].every(k => hex(result[k],64))
    || teamBytesDigest(envelope.proof) !== result.evidence_digest
    || proof.schema !== (review ? "team-review-correction-not-forwarded-evidence/v1" : "team-report-correction-not-forwarded-evidence/v1")
    || proof.boundary !== (review ? "provider-review-identity-before-transport/v1" : "provider-report-shape-before-transport/v1")
    || proof.rejection_code !== (review ? "live_w02_review_request_identity" : "live_w02_report_request_invalid")
    || review && proof.correction_kind !== "review_decision" || proof.idempotency_key !== correction.requestKey
    || proof.client_instance_id !== attempt.scope.clientInstanceId) return invalid();
  for (const [key,expected] of Object.entries({run_id:attempt.seed.runId,task_id:attempt.seed.taskId,
    run_version:attempt.seed.runVersion,worker_epoch:attempt.seed.workerEpoch,grant_id:grant.binding.grantId,
    report_correction_id:authority.id,original_report_digest:digest, original_report_model_step_id:originalStep}))
    if (result[key] !== expected || proof[key] !== expected) return invalid();
  for (const key of ["step_id","claim_id","request_digest","wire_digest","source_event_sequence"])
    if (proof[key] !== result[key]) return invalid();
  if (!review && (correction as TeamRoleReportCorrection).modelStepId !== undefined && (correction as TeamRoleReportCorrection).modelStepId !== result.step_id
    || !integer(proof.started_model_steps) || !integer(proof.task_started_model_steps)
    || !integer(proof.task_version) || !integer(proof.max_model_steps) || !integer(proof.task_max_model_steps)
    || Number(proof.started_model_steps) > Number(proof.max_model_steps)
    || Number(proof.task_started_model_steps) > Number(proof.task_max_model_steps)) return invalid();
  return {result,proof};
}

export function teamReportSuccessorAuthority(value: unknown): TeamReportSuccessorAuthority | undefined {
  if (value === undefined) return;
  const v = object(value);
  if (!(v.schema === TEAM_REPORT_SUCCESSOR_SCHEMA && v.correction_kind === undefined
      || v.schema === TEAM_REVIEW_SUCCESSOR_SCHEMA && v.correction_kind === "review_decision") || !["prepared","active","consumed"].includes(String(v.state))
    || !["id","correction_id","original_step_id","original_grant_id"].every(k=>hex(v[k],32))
    || !["report_digest","evidence_digest"].every(k=>hex(v[k],64))
    || !["original_request_key","client_attempt_id","native_thread_id","new_request_key","activation_nonce"].every(k=>id(v[k]))
    || v.original_request_key === v.new_request_key
    || !["receipt_sequence","deadline","lease_created_at","run_started_model_steps","task_started_model_steps"].every(k=>integer(v[k]))
    || Number(v.lease_created_at) >= Number(v.deadline)
    || Number(v.deadline)-Number(v.lease_created_at)>600
    || v.state === "prepared" && (v.new_client_canonical_digest !== undefined || v.first_model_step_id !== undefined)
    || v.state !== "prepared" && !hex(v.new_client_canonical_digest,64)
    || v.state === "consumed" && !hex(v.first_model_step_id,32)
    || v.state === "active" && v.first_model_step_id !== undefined) return invalid();
  object(v.reconciliation_receipt);
  if (v.unsent_retry !== undefined) teamSuccessorUnsentRetryReceipt(v.unsent_retry);
  return v as TeamReportSuccessorAuthority;
}

export function teamSuccessorUnsentRetryReceipt(value: unknown): TeamSuccessorUnsentRetryReceipt {
  const v = object(value);
  if (v.schema !== "team-report-successor-unsent-retry/v1"
    || !["successor_id","failed_step_id","previous_grant_id","grant_id"].every(k=>hex(v[k],32))
    || !["previous_request_key","new_request_key"].every(k=>id(v[k])) || v.previous_request_key===v.new_request_key
    || !hex(v.client_canonical_digest,64)
    || !["receipt_sequence","run_started_model_steps","task_started_model_steps"].every(k=>integer(v[k]))) return invalid();
  return v as TeamSuccessorUnsentRetryReceipt;
}

function verifyUnsentRetryChain(authority: TeamReportSuccessorAuthority, intent: TeamReportSuccessorIntent, proof: Record<string,unknown>): void {
  const history=intent.unsentRetries??[];
  let requestKey=history[0]?.previousRequestKey??intent.requestKey, sequence=authority.receipt_sequence;
  const failures=new Set<string>(), keys=new Set<string>([requestKey]);
  for(const [index,row] of history.entries()){
    const r=teamSuccessorUnsentRetryReceipt(row.receipt);
    if(row.previousRequestKey!==requestKey || r.previous_request_key!==requestKey || r.new_request_key!==row.newRequestKey
      || r.failed_step_id!==row.failedStepId || r.previous_grant_id!==row.predecessorGrantId
      || r.previous_grant_id!==row.previous.grant.binding.grantId || r.successor_id!==authority.id
      || r.client_canonical_digest!==intent.proposal?.clientCanonicalDigest || r.receipt_sequence<=sequence
      || r.run_started_model_steps!==Number(proof.started_model_steps)+index+1
      || r.task_started_model_steps!==Number(proof.task_started_model_steps)+index+1
      || failures.has(r.failed_step_id)||keys.has(r.new_request_key)) return invalid();
    failures.add(r.failed_step_id);keys.add(r.new_request_key);requestKey=r.new_request_key;sequence=r.receipt_sequence;
  }
  if(requestKey!==intent.requestKey
    || authority.run_started_model_steps!==Number(proof.started_model_steps)+history.length
    || authority.task_started_model_steps!==Number(proof.task_started_model_steps)+history.length
    || canonicalJSON(authority.unsent_retry??null)!==canonicalJSON(history.at(-1)?.receipt??null)) return invalid();
}

export function verifyTeamReportSuccessorGrant(grant: Record<string, unknown>, attempt: TeamRoleAttempt,
  intent: TeamReportSuccessorIntent, expected: "prepared" | "active" | "consumed"): TeamReportSuccessorAuthority {
  const authority = teamReportSuccessorAuthority(grant.report_correction_successor);
  const review = isTeamReviewSuccessor(intent.receipt);
  const correction = review ? teamReviewCorrectionAuthority(grant.report_correction) : teamReportCorrectionAuthority(grant.report_correction), original = intent.previous.grant;
  const receipt = verifyTeamReportSuccessorReceipt(intent.receipt,attempt), r=receipt.result,p=receipt.proof;
  if (review) {
    const c=teamReviewCorrectionAuthority(grant.report_correction), control=intent.previous.reviewCorrection!.control;
    if(c.source_submission_id!==control.sourceSubmissionId || c.source_result_digest!==control.sourceResultDigest) return invalid();
  }
  if (!authority || !correction || authority.state !== expected || correction.state !== "consumed"
    || authority.schema !== (review ? TEAM_REVIEW_SUCCESSOR_SCHEMA : TEAM_REPORT_SUCCESSOR_SCHEMA)
    || correction.id !== r.report_correction_id || correction.report_digest !== r.original_report_digest
    || correction.original_model_step_id !== r.original_report_model_step_id
    || correction.original_grant_id !== (review ? intent.previous.reviewCorrection?.previous.grant.binding.grantId : intent.previous.correction?.originalGrant?.binding.grantId)
    || authority.correction_id !== correction.id || authority.report_digest !== correction.report_digest
    || authority.original_step_id !== r.step_id || authority.original_grant_id !== original.binding.grantId
    || authority.original_request_key !== intent.originalRequestKey || authority.new_request_key !== intent.requestKey
    || authority.client_attempt_id !== attempt.id || authority.native_thread_id !== intent.previous.runtime.nativeThreadId
    || authority.receipt_sequence !== r.receipt_sequence || authority.evidence_digest !== r.evidence_digest
    || canonicalJSON(authority.reconciliation_receipt) !== canonicalJSON(intent.receipt)
    || grant.execution_lifetime !== undefined || grant.transport_recovery !== undefined
    || !hex(grant.grant_id,32) || grant.grant_id === original.binding.grantId || !integer(grant.server_now)
    || grant.expires_at !== authority.deadline || correction.deadline !== authority.deadline
    || !Array.isArray(grant.allowed_tools) || grant.allowed_tools.length || !Array.isArray(grant.write_paths) || grant.write_paths.length) return invalid();
  for (const key of ["run_id","task_id","client_instance_id","workspace_id","workspace_epoch","run_version","worker_epoch","model","reasoning_effort","bundle_digest","capabilities_digest"])
    if (canonicalJSON(grant[key]) !== canonicalJSON(original.grantSnapshot[key])) return invalid();
  verifyUnsentRetryChain(authority,intent,p);
  return authority;
}

export function teamReportSuccessorGrantGeneration(attempt: TeamRoleAttempt, authority: TeamReportSuccessorAuthority, grantId: string): string {
  return attempt.threadGeneration+":report-successor:"+authority.id+":lease:"+grantId;
}

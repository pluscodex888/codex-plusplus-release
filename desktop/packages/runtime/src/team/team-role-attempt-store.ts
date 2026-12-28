import { randomUUID } from "node:crypto";
import { validateRetainedSuccessorNativeProjection } from "./team-report-successor-renewal";
import { isTeamReviewSuccessor, verifyTeamReportSuccessorReceipt, verifyTeamReportSuccessorGrant, teamReportSuccessorGrantGeneration, teamReportSuccessorLeaseToken, teamSuccessorUnsentRetryReceipt, type TeamSuccessorConfirmedUnsentRetry, type TeamReportSuccessorIntent } from "./team-report-successor";
import {inspectTeamSavedResultAcknowledgement,completeTeamSavedResultHistory,type TeamSavedResultAcknowledgement} from "./team-saved-result-acknowledgement";
import { validTeamOwnedRPCRejection, type TeamOwnedRPCRejection } from "./team-owned-app-server";
import { validateTeamRetainedReportInput, type TeamRetainedReportInput } from "./team-report-preparation-input";
import { redactDiagnosticString } from "../diagnostic-sanitizer";
import { extractTeamRoleReportJSON } from "./team-role-report-text";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, validateTeamContext, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import type { TeamProtectedGrantBinding, TeamProtectedGrantReference, TeamProtectedGrantStore } from "./team-protected-grant";
import { sqliteTransaction, type TeamSqliteDatabase } from "./team-workspace-lock";
import { TEAM_ROLE_CLEANUP_MS, type TeamRoleCleanupFact } from "./team-role-cleanup";
import { TeamBudgetRequestEvidenceStore, teamBudgetRequestPayload, type TeamBudgetRequestEvidence } from "./team-budget-request-evidence";
import type { WindowsDpapiTransform } from "../platform-credential-storage";
import type { TeamBudgetHistoryPreview, TeamResponseDeliveryPreview } from "./team-provider-history";
import { validateTeamBudgetResumeProjection, teamBudgetResumeAppendCount } from "./team-budget-resume-projection";
import { teamReportCorrectionGrantGeneration, verifyTeamReportCorrectionGrant } from "./team-report-correction-grant";
import { TEAM_VERIFIED_FAILURE_RECEIPT, verifyTeamNotForwardedReceipt, verifyTeamNotForwardedObservation, teamNotForwardedRecoveryKey, verifyTeamTransportRecoveryGrant, validateTeamNotForwardedEnvironmentDelta, teamTransportRecoveryGrantGeneration, teamTransportRecoveryAuthority } from "./team-not-forwarded-recovery";
import { teamBudgetRequestCanonicalDigest } from "./team-budget-request-evidence";
import { validateTeamModelSSE, completedTeamModelResponse, validTeamOwnedProviderRejection, type TeamOwnedProviderRejection } from "./team-owned-provider";
import { TEAM_COMPLETED_RESPONSE_SCHEMA, teamCompletedResponseDelivery, teamCompletedResponseDescriptor, verifyTeamCompletedResponseGrant, teamCompletedResponseProposalDigest, type TeamCompletedResponseDescriptor } from "./team-completed-response-delivery";
import { teamDeliveredRejectionDescriptor,teamDeliveredRejectionPreparedPredecessor,teamDeliveredRejectionPreparation,verifyTeamDeliveredRejectionGrant,teamDeliveredRejectionProposalDigest,validateTeamDeliveredRejectionProjection,type TeamDeliveredRejectionDescriptor,type TeamDeliveredRejectionPreparedPredecessor } from "./team-delivered-rejection-continuation";
import { TeamTaskFilePolicy,TeamTaskFilePolicyDigestRejected } from "./team-task-file-policy";
import { TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA, teamOrdinaryCompletedResponseHistoryBinding, verifyTeamOrdinaryCompletedResponse, type TeamOrdinaryCompletedResponse } from "./team-ordinary-completed-response";
import { verifyTeamReviewCorrectionControl, verifyTeamReviewCorrectionGrant, teamReviewCorrectionPrompt, teamAcceptedReviewReceipt, type TeamReviewCorrectionControl, type TeamReviewCorrectionIntent } from "./team-review-correction";
import { TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA, verifyTeamAcceptedReviewReportControl, verifyTeamAcceptedReviewReportGrant, teamAcceptedReviewReportPrompt,
  type TeamAcceptedReviewReportControl, type TeamAcceptedReviewReportIntent } from "./team-accepted-review-report";

export type TeamRoleAttemptScope = Pick<TeamProtectedGrantBinding, "accountScope" | "authGeneration" | "workspaceId" | "workspaceEpoch"
  | "physicalWorkspaceId" | "projectKey" | "clientInstanceId">;
export interface TeamRoleAttemptSeed {
  runId: string; taskId: string; runVersion: number; workerEpoch: number; role: string;
  bundleRaw: string; historyRaw: string;
}
export interface TeamRoleAttemptGrant {
  reference: TeamProtectedGrantReference; binding: TeamProtectedGrantBinding; grantSnapshot: Record<string, unknown>;
}
export interface TeamRoleAttemptRuntime { runtimeInstanceId: string; nativeThreadId: string; nativeTurnId: string }
export interface TeamRoleAttemptTerminal extends TeamRoleAttemptRuntime {
  modelStepId: string; responseRaw: string; historyRaw: string; resultRaw: string;
}
export interface TeamRoleAttemptReview extends TeamRoleAttemptTerminal { serverReceiptRaw: string }
export interface TeamRoleReviewSubmission {
  terminal: TeamRoleAttemptTerminal; bodyRaw: string; digest: string; createdAtMs: number;
  sendIntentAtMs?: number; acceptedAtMs?: number;
  observation?: { status: number; responseRaw: string; responseSHA256: string; observedAtMs: number;
    outcome: "accepted" | "rejected" | "unknown"; code?: string };
}
export function teamReviewSubmissionOutcome(status: number, responseRaw: string): Pick<NonNullable<TeamRoleReviewSubmission["observation"]>, "outcome" | "code"> {
  let payload: Record<string, any> | undefined;
  try { payload = object(boundedJSON(responseRaw)); } catch { /* Empty/malformed replies remain unknown. */ }
  const code = typeof payload?.error?.code === "string" && /^[a-z][a-z0-9_]{0,127}$/.test(payload.error.code) ? payload.error.code : undefined;
  // The standard NewAPI failure envelope is {error:{...}}, without success.
  const explicitError = payload?.success === false || payload?.success === undefined && payload && Object.keys(payload).join(",") === "error";
  const outcome = status === 200 && payload?.success === true ? "accepted"
    : status >= 400 && status < 500 && explicitError && code ? "rejected" : "unknown";
  return { outcome, ...(code ? { code } : {}) };
}
export interface TeamRoleAttemptFormatRejection extends TeamRoleAttemptTerminal {
  schemaDigest: string; issues: Array<{ path: string; code: string }>;
  correctionAllowed: boolean; modelRequests: number; remainingModelSteps: number;
}
export interface TeamRoleAttemptFormatRejectionFact extends TeamRoleAttemptFormatRejection {
  correctionAdmitted: boolean; reviewCount: number;
}
export interface TeamRoleAttemptStop {
  runtimeInstanceId: string; nativeThreadId: string; exitCode: number | null; signal: string | null; observedAtMs: number;
}
export interface TeamNotForwardedPreparation {
  runtimeInstanceId: string; startedAtMs: number; grant: TeamRoleAttemptGrant; localRejection?: TeamOwnedProviderRejection;
}
export interface TeamRoleAttemptReport { kind: "role_result"; bodyRaw: string; digest: string }
export interface TeamRoleReportRejection {
  terminal: TeamRoleAttemptTerminal; report: TeamRoleAttemptReport; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact;
  status: 422; code: "team_role_evidence_required"; responseRaw: string; observedAtMs: number;
}
export interface TeamRoleReportCorrection {
  state: "intent" | "running" | "complete" | "waiting"; runtimeInstanceId: string; originalReportDigest: string;
  startedAtMs: number; sourceSha256: string; requestKey?: string; historyBindingId?: string; modelStepId?: string;
  waiting?: { reason: "report_correction_rejected" | "report_correction_unknown"; authorization: "none"; firstObservedAt: number; nextCheckAt: number };
  preparationCleanup?: TeamRoleCleanupFact;
  localRejection?: TeamOwnedProviderRejection;
  localRPCRejection?: TeamOwnedRPCRejection;
  originalGrant?: TeamRoleAttemptGrant;
  grant?: TeamRoleAttemptGrant;
  nativePreparationRollback?: { committedTurnId: string; discardedTurnId: string | null; retainedTurnId?: string; retainedInput?: TeamRetainedReportInput; beforeSha256: string; afterSha256: string };
}
export function teamReportCorrectionPrompt(attempt: TeamRoleAttempt): string {
  const rejected = attempt.reportRejections?.[0]; if (!rejected) throw Error("team_report_correction_unverified");
  return "Correct only your previous RoleResult for this same task. The server rejected this report with HTTP 422 team_role_evidence_required. "
    + "Do not plan again, call tools, read/write files, repeat implementation, or invent tool outputs. Preserve the existing delivered artifacts and evidence. "
    + "read_file proves returned file bytes, not an executed test_outcome. Do not claim pass/fail unless the actual tool result records that outcome and acceptance ID. "
    + "Use test_results=[] or truthful not_run/inconclusive with a reason when no matching actual test outcome exists. Independent regression still performs its own verification. "
    + "Return one complete corrected RoleResult JSON object under the same frozen contract; do not issue a review decision. The old report remains an immutable rejected fact.\n"
    + "Actual server response: " + rejected.responseRaw + "\nOriginal model report: " + rejected.terminal.resultRaw;
}
export interface TeamBudgetResumeProposal {
  request: Record<string, unknown>; runtime: TeamRoleAttemptRuntime; historyBeforeSha256: string; historyAfterSha256: string;
  sourceSha256: string; sessionId: string; contextReceiptId: string;
  authorityExpiresAtMs: number;
  payloadSha256: string; appendedItemSha256: string; preparedAtMs: number; activatedAtMs?: number; receiptRaw?: string;
  preparationCleanup?: TeamRoleCleanupFact;
  previous?: { runtime: TeamRoleAttemptRuntime; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact; budgetWait: TeamRoleBudgetWait };
}
export interface TeamRoleBudgetWait {
  kind: "task_budget_decision"; reason: "requires_budget_decision"; authorization: "none";
  requestKey: string; historyBindingId: string; responseSha256: string;
  firstObservedAt: number; nextCheckAt: number; lastCheckAt?: number; checkCount: number;
  requestEvidence?: TeamBudgetRequestEvidence;
  server?: { id: string; evidenceRef: string; startedAt: number; observedAt: number; nextCheckAt?: number; checkCount?: number };
}
export interface TeamRoleBudgetWaitObservation extends TeamRoleBudgetWait { attemptId: string; runId: string; taskId: string; authorityExpiresAtMs: number }
export interface TeamCompletedResponseDelivery {
  descriptor: TeamCompletedResponseDescriptor; createdAtMs: number; historyBindingId: string; sourceHistorySha256: string;
  ordinary?: TeamOrdinaryCompletedResponse; reconciled?: TeamOrdinaryCompletedResponse; originalTransportSha256?: string; recoveredObservationSha256?: string;
  previous: { runtime: TeamRoleAttemptRuntime; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact; grant: TeamRoleAttemptGrant };
  preparation?: TeamNotForwardedPreparation; preparationCleanup?: TeamRoleCleanupFact;
  proposal?: { runtime: TeamRoleAttemptRuntime; historyBeforeSha256: string; historyAfterSha256: string; inputDigest: string; digest: string };
  activatedAtMs?: number; replyIntentAtMs?: number;
  activeReentryHistory?: NonNullable<TeamCompletedResponseDelivery["activeReentry"]>[];
  activeReentry?: { previous: { runtime: TeamRoleAttemptRuntime; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact; grant?: TeamRoleAttemptGrant; budgetWait?: TeamRoleBudgetWait }; runtimeInstanceId: string; startedAtMs: number; localRejection?: TeamOwnedProviderRejection };
}
export class TeamRoleBudgetWaitSaved extends Error {
  constructor() { super("team_role_budget_wait_saved"); }
}
export interface TeamRoleAttempt {
  reportSuccessor?: TeamReportSuccessorIntent;
  id: string; threadGeneration: string; scope: TeamRoleAttemptScope; seed: TeamRoleAttemptSeed;
  state: "intent" | "start-intent" | "running" | "complete" | "unknown" | "report-acked";
  grant?: TeamRoleAttemptGrant; runtimeInstanceId?: string; runtime?: TeamRoleAttemptRuntime;
  terminal?: TeamRoleAttemptTerminal; stopped?: TeamRoleAttemptStop; report?: TeamRoleAttemptReport; serverReceiptRaw?: string;
  reviews?: TeamRoleAttemptReview[];
  /** Append-only delivery facts; a pending review is never a final RoleResult. */
  reviewSubmissions?: TeamRoleReviewSubmission[];
  /** Separate from the original POST; never overwrites a rejection or revives execution. */
  stoppedReviewDeliveries?: Array<{ submissionDigest: string; sentAtMs: number;
    observation?: NonNullable<TeamRoleReviewSubmission["observation"]> }>;
  reviewCorrection?: TeamReviewCorrectionIntent;
  acceptedReviewReport?: TeamAcceptedReviewReportIntent;
  /** Independent accepted submission; never rewrites a failed native turn. */
  savedResultAcknowledgement?: TeamSavedResultAcknowledgement;
  formatRejections?: TeamRoleAttemptFormatRejectionFact[];
  reportRejections?: TeamRoleReportRejection[];
  reportCorrection?: TeamRoleReportCorrection;
  reportCorrectionPreparations?: TeamRoleReportCorrection[];
  cleanup?: TeamRoleCleanupFact;
  budgetWait?: TeamRoleBudgetWait;
  budgetResumes?: TeamBudgetResumeProposal[];
  budgetPreparationCleanups?: TeamRoleCleanupFact[];
  budgetPreparation?: { runtimeInstanceId: string; startedAtMs: number };
  completedResponseDelivery?: TeamCompletedResponseDelivery;
  completedResponseDeliverySuccessors?: TeamCompletedResponseDelivery[];
  deliveredRejectionResume?:{
    descriptor:TeamDeliveredRejectionDescriptor;createdAtMs:number;requestKey:string;historyBindingId:string;sourceHistorySha256:string;
    previous:{runtime:TeamRoleAttemptRuntime;stopped:TeamRoleAttemptStop;cleanup:TeamRoleCleanupFact;grant:TeamRoleAttemptGrant};
    preparation?:TeamNotForwardedPreparation;preparationCleanup?:TeamRoleCleanupFact;
    successorPreparations?:Array<{predecessor:TeamDeliveredRejectionPreparedPredecessor;preparation:TeamNotForwardedPreparation;cleanup?:TeamRoleCleanupFact}>;
    proposal?:{runtime:TeamRoleAttemptRuntime;historyBeforeSha256:string;historyAfterSha256:string;inputDigest:string;clientCanonicalDigest:string;digest:string};
    activatedAtMs?:number;sendIntentAtMs?:number;
  };
  failedRecoveryHistory?: Array<{
    intent: NonNullable<TeamRoleAttempt["notForwardedResume"]>;
    grant: TeamRoleAttemptGrant; runtime: TeamRoleAttemptRuntime;
    stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact;
    supersededByEvidenceDigest: string;
  }>;
  notForwardedResume?: {
    receipt: Record<string, unknown>; recoveryKey: string; requestKey: string; originalRequestKey: string;
    historyBindingId: string; originalHistorySha256: string; sourceSha256: string; createdAtMs: number;
    preparation?: TeamNotForwardedPreparation;
    successorPreparations?: Array<{ predecessorGrantId: string; predecessorEventSequence: number; predecessorNativeTurnId?: string;
      preparation: TeamNotForwardedPreparation; cleanup?: TeamRoleCleanupFact }>;
    proposal?: { runtime: TeamRoleAttemptRuntime; historyBeforeSha256: string; historyAfterSha256: string; clientCanonicalDigest: string };
    preparationCleanup?: TeamRoleCleanupFact; activatedAtMs?: number;
    previous?: { runtime: TeamRoleAttemptRuntime; stopped: TeamRoleAttemptStop; cleanup: TeamRoleCleanupFact; grant: TeamRoleAttemptGrant };
    unreservedPreparations?: Array<{
      preparation: TeamNotForwardedPreparation; cleanup?: TeamRoleCleanupFact;
      predecessorGrantId: string; predecessorEventSequence: number; historyBeforeSha256: string;
      previous: {runtime:TeamRoleAttemptRuntime;stopped:TeamRoleAttemptStop;cleanup:TeamRoleCleanupFact;grant:TeamRoleAttemptGrant;
        proposal:NonNullable<NonNullable<TeamRoleAttempt["notForwardedResume"]>["proposal"]>;activatedAtMs:number};
      proposal?: NonNullable<NonNullable<TeamRoleAttempt["notForwardedResume"]>["proposal"]>; activatedAtMs?:number;
    }>;
  };
}

function supersedesFailedRecovery(attempt: TeamRoleAttempt, receipt: Record<string, unknown>): boolean {
  const previous = attempt.notForwardedResume;
  const snapshot = attempt.grant?.grantSnapshot;
  const lease = snapshot?.transport_recovery as Record<string, unknown> | undefined;
  const retained = snapshot?.unreserved_request as Record<string, unknown> | undefined;
  // Completed-tool reentry can forward the retained follow-up under a new
  // lease. Its original root request key still identifies the earlier response.
  const completedToolRequest = attempt.completedResponseDelivery?.activeReentry?.runtimeInstanceId === attempt.runtimeInstanceId
    && lease?.schema === TEAM_COMPLETED_RESPONSE_SCHEMA && lease.state === "active"
    && typeof retained?.request_key === "string" ? retained.request_key : undefined;
  return receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT && Boolean(previous?.activatedAtMs)
    && receipt.grant_id === attempt.grant?.binding.grantId
    && (receipt.original_request_key === previous?.requestKey || receipt.original_request_key === completedToolRequest)
    && Number(receipt.receipt_sequence) > Number(previous?.receipt.receipt_sequence)
    && canonicalJSON(receipt) !== canonicalJSON(previous?.receipt);
}

/** Persisted grants that can own historical operation receipts. This is a
 * provenance list only: never decrypt it or treat it as execution authority. */
export function teamRoleOperationGrants(a: TeamRoleAttempt): TeamRoleAttemptGrant[] {
  const successor = a.reportSuccessor, unforwarded = a.notForwardedResume;
  const values = [a.grant, a.reportCorrection?.originalGrant, a.reportCorrection?.grant,
    ...(a.reportCorrectionPreparations ?? []).flatMap(v => [v.originalGrant, v.grant]),
    successor?.previous.grant, successor?.previous.correction?.originalGrant, successor?.previous.correction?.grant,
    successor?.previous.reviewCorrection?.previous.grant, successor?.previous.reviewCorrection?.preparation?.grant,
    successor?.preparation?.grant, successor?.unreservedRenewal?.grant, successor?.unreservedRenewal?.previousStopped?.grant,
    successor?.unreservedRenewal?.execution?.previous.grant,
    ...(successor?.unreservedRenewalHistory ?? []).flatMap(v => [v.renewal.grant, v.renewal.previousStopped?.grant, v.renewal.execution?.previous.grant]),
    ...(successor?.unsentRetries ?? []).map(v => v.previous.grant),
    a.reviewCorrection?.previous.grant, a.reviewCorrection?.preparation?.grant,
    a.acceptedReviewReport?.previous.grant, a.acceptedReviewReport?.preparation?.grant,
    a.deliveredRejectionResume?.previous.grant, a.deliveredRejectionResume?.preparation?.grant,
    ...(a.deliveredRejectionResume?.successorPreparations ?? []).map(v => v.preparation.grant),
    unforwarded?.previous?.grant, unforwarded?.preparation?.grant,
    ...(unforwarded?.successorPreparations ?? []).map(v => v.preparation.grant),
    ...(unforwarded?.unreservedPreparations ?? []).flatMap(v => [v.preparation.grant, v.previous.grant]),
    ...(a.failedRecoveryHistory ?? []).flatMap(v => [v.grant, v.intent.previous?.grant, v.intent.preparation?.grant,
      ...(v.intent.successorPreparations ?? []).map(p => p.preparation.grant),
      ...(v.intent.unreservedPreparations ?? []).flatMap(p => [p.preparation.grant, p.previous.grant])])];
  const grants = new Map<string, TeamRoleAttemptGrant>();
  for (const value of values) if (value) {
    const id = value.binding.grantId, old = grants.get(id);
    // Renewal observations may update server_now/recovery receipts. Only the
    // immutable binding and visual start contract identify an operation here.
    if (old && (digest(old.binding) !== digest(value.binding)
      || digest(old.grantSnapshot.visual_execution ?? null) !== digest(value.grantSnapshot.visual_execution ?? null)))
      throw Error("team_operation_recovery_grant_history_conflict");
    if (!old) grants.set(id, value);
  }
  return [...grants.values()];
}

/** Exact facts only. Only begin() in this instance can mint one fresh start
 * permission. Reopening a journal is never permission to relaunch a runtime.
 * The host supplies native terminal/exit facts from its verified event source;
 * these methods are not model tools or a public claim-of-completion endpoint.
 */
export class TeamRoleAttemptStore {
  readonly scope: TeamRoleAttemptScope;
  private readonly scopeDigest: string;
  private readonly fresh = new Set<string>();
  private readonly live = new Set<string>();
  constructor(private readonly db: TeamSqliteDatabase, scope: TeamRoleAttemptScope,
    private readonly protectedGrants: Pick<TeamProtectedGrantStore, "restore">,
    private readonly evidenceOptions: { dpapiTransform?: WindowsDpapiTransform } = {}) {
    this.scope = Object.freeze(validateScope(scope)); this.scopeDigest = digest(this.scope);
    db.exec("PRAGMA busy_timeout=1500; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL;");
    db.exec(`CREATE TABLE IF NOT EXISTS team_role_attempts (
      attempt_id TEXT PRIMARY KEY, slot_key TEXT NOT NULL UNIQUE, scope_digest TEXT NOT NULL,
      seed_digest TEXT NOT NULL, state_json TEXT NOT NULL)`);
  }

  begin(seed: TeamRoleAttemptSeed): { fresh: boolean; attempt: TeamRoleAttempt } {
    const frozen = validateSeed(seed), key = this.slot(frozen), seedDigest = digest(frozen);
    const result = sqliteTransaction(this.db, () => {
      const old = this.db.prepare("SELECT * FROM team_role_attempts WHERE slot_key=?").get(key);
      if (old) {
        const attempt = this.decode(old);
        if (old.seed_digest !== seedDigest) reject("seed_changed");
        return { fresh: false, attempt };
      }
      const attempt: TeamRoleAttempt = { id: randomUUID(), threadGeneration: randomUUID(), scope: this.scope, seed: frozen, state: "intent" };
      this.db.prepare("INSERT INTO team_role_attempts VALUES(?,?,?,?,?)").run(attempt.id, key, this.scopeDigest, seedDigest, JSON.stringify(attempt));
      return { fresh: true, attempt };
    });
    if (result.fresh) this.fresh.add(result.attempt.id);
    return structuredClone(result);
  }
  read(id: string): TeamRoleAttempt | undefined {
    const row = this.db.prepare("SELECT * FROM team_role_attempts WHERE attempt_id=?").get(identifier(id));
    return row ? this.decode(row) : undefined;
  }
  find(key: Pick<TeamRoleAttemptSeed, "runId" | "taskId" | "runVersion" | "workerEpoch">): TeamRoleAttempt | undefined {
    identifier(key.runId); identifier(key.taskId); revision(key.runVersion); revision(key.workerEpoch);
    const row = this.db.prepare("SELECT * FROM team_role_attempts WHERE slot_key=?").get(this.slot(key));
    return row ? this.decode(row) : undefined;
  }
  listPending(runId: string): TeamRoleAttempt[] {
    identifier(runId);
    return this.db.prepare("SELECT * FROM team_role_attempts WHERE scope_digest=? ORDER BY rowid").all(this.scopeDigest)
      .map(row => this.decode(row)).filter(attempt => attempt.seed.runId === runId && attempt.state === "complete"
        && !attempt.reportRejections?.some(item => item.report.digest === attempt.report?.digest));
  }
  listRun(runId: string): TeamRoleAttempt[] {
    identifier(runId);
    return this.db.prepare("SELECT * FROM team_role_attempts WHERE scope_digest=? AND json_extract(state_json,'$.seed.runId')=? ORDER BY rowid")
      .all(this.scopeDigest, runId).map(row => this.decode(row));
  }
  /** A complete server rejection is retained with the immutable model output.
   * It is neither an ACK nor permission to run another model request. */
  recordReportRejected(id: string, reportDigest: string, status: number, responseRaw: string, now = Date.now()): void {
    const response = object(boundedJSON(responseRaw));
    if (status !== 422 || response.success === true || object(response.error).code !== "team_role_evidence_required"
      || !Number.isSafeInteger(now) || now <= 0) reject("report_rejection_invalid");
    this.change(id, attempt => {
      if (attempt.state !== "complete" || attempt.serverReceiptRaw || !attempt.terminal || !attempt.report || !attempt.stopped
        || attempt.cleanup?.state !== "complete" || attempt.report.digest !== reportDigest) reject("report_rejection_invalid");
      const old = attempt.reportRejections?.find(item => item.report.digest === reportDigest);
      if (old) { if (old.responseRaw !== responseRaw) reject("report_rejection_changed"); return; }
      if ((attempt.reportRejections?.length ?? 0) >= 2) reject("report_correction_exhausted");
      const fact: TeamRoleReportRejection = { terminal: clone(attempt.terminal), report: clone(attempt.report), stopped: clone(attempt.stopped),
        cleanup: clone(attempt.cleanup), status: 422, code: "team_role_evidence_required", responseRaw, observedAtMs: now };
      (attempt.reportRejections ??= []).push(fact);
      if (attempt.reportCorrection) { attempt.reportCorrection.state = "waiting";
        attempt.reportCorrection.waiting ??= { reason: "report_correction_rejected", authorization: "none", firstObservedAt: now, nextCheckAt: now + 3600_000 }; }
      this.checkSecrets(attempt);
    });
  }
  assertReportCorrectionStopped(id: string): TeamRoleAttempt {
    const attempt = this.read(id); if (!attempt) reject("report_correction_unverified");
    this.assertReportCorrectionOriginal(attempt);
    if (attempt.reportCorrection) this.assertReportCorrectionUnsent(attempt);
    return attempt;
  }
  /** An activated, stopped correction is distinct from an unsent preparation.
   * The original receipt/history/cleanup stay immutable; an HTTP error alone
   * cannot create this continuation or clear its pending model request. */
  assertReportSuccessorStopped(id: string, receipt: Record<string, unknown>): TeamRoleAttempt {
    const attempt=this.read(id); if(!attempt)reject("report_successor_unverified");
    validateRecoveryGrant(attempt);
    const review = isTeamReviewSuccessor(receipt), correction=review ? attempt.reviewCorrection : attempt.reportCorrection, stop=attempt.stopped, cleanup=attempt.cleanup;
    const {result}=verifyTeamReportSuccessorReceipt(receipt,attempt);
    if(attempt.state!=="unknown"||attempt.terminal||attempt.report||attempt.serverReceiptRaw||!attempt.runtime||!stop||!cleanup
      ||!correction||attempt.runtime.runtimeInstanceId!==attempt.runtimeInstanceId
      ||(review ? !attempt.reviewCorrection?.activatedAtMs || !attempt.reviewCorrection.sendIntentAtMs
        || attempt.reviewCorrection.reviewAcceptedAtMs || !attempt.reviewCorrection.proposal
        || canonicalJSON(attempt.reviewCorrection.proposal.runtime)!==canonicalJSON(attempt.runtime)
        || canonicalJSON(attempt.reviewCorrection.preparation?.grant)!==canonicalJSON(attempt.grant)
        : !attempt.reportCorrection || attempt.reportCorrection.state!=="running"||!attempt.reportCorrection.originalGrant||!attempt.reportCorrection.grant
          ||attempt.reportCorrection.runtimeInstanceId!==attempt.runtimeInstanceId||canonicalJSON(attempt.reportCorrection.grant)!==canonicalJSON(attempt.grant))
      ||stop.runtimeInstanceId!==attempt.runtimeInstanceId||stop.nativeThreadId!==attempt.runtime.nativeThreadId
      ||cleanup.state!=="complete"||cleanup.reason!=="joined"||cleanup.failed.length||cleanup.pending.length
      ||cleanup.runtimeExit?.runtimeInstanceId!==attempt.runtimeInstanceId||cleanup.runtimeExit.exitCode===null&&!cleanup.runtimeExit.signal
      ||!review&&attempt.reportRejections?.length!==1||attempt.reportSuccessor?.activatedAtMs||attempt.reportSuccessor?.sendIntentAtMs)
      reject("report_successor_reconciliation_required");
    const {nativeThreadId:_thread,...exit}=stop;
    if(canonicalJSON(exit)!==canonicalJSON(cleanup.runtimeExit))reject("report_successor_reconciliation_required");
    const raw=this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(correction.historyBindingId)?.state_json;
    if(typeof raw!=="string")reject("report_successor_history_unverified");
    const history=object(parseTeamJSON(raw));
    if(history.binding!==correction.historyBindingId||history.prefix!==teamBytesDigest(attempt.seed.historyRaw)
      ||history.pending!==correction.requestKey||history.terminal||history.nativeThread!==attempt.runtime.nativeThreadId
      ||history.pendingStepId!==undefined&&history.pendingStepId!==result.step_id||!Array.isArray(history.items)||!Array.isArray(history.shadows)
      ||history.items.length!==history.shadows.length)reject("report_successor_history_unverified");
    const prompt=review ? teamReviewCorrectionPrompt(attempt) : teamReportCorrectionPrompt(attempt);
    const prompts=history.items.filter(raw=>{const item=object(parseTeamJSON(String(raw)));return item.type==="message"&&item.role==="user"
      &&canonicalJSON(item.content)===canonicalJSON([{type:"input_text",text:prompt}]);});
    if(prompts.length!==1)reject("report_successor_history_unverified");
    const observed=this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?")
      .get(correction.historyBindingId,correction.requestKey)?.observation_json;
    if(typeof observed!=="string")reject("report_successor_transport_unverified");
    const observation=object(parseTeamJSON(observed));
    if(observation.requestKey!==correction.requestKey||observation.complete!==true||observation.status!==502
      ||observation.stepId!==null&&observation.stepId!==result.step_id)reject("report_successor_transport_unverified");
    for(const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
      "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1","SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if(this.db.prepare(sql).get())reject("report_successor_unresolved_facts");
    const source=this.budgetResumeSource(attempt), intent=attempt.reportSuccessor;
    if(intent&&(canonicalJSON(intent.receipt)!==canonicalJSON(receipt)||intent.originalHistorySha256!==teamBytesDigest(raw)
      ||intent.historyBindingId!==correction.historyBindingId||intent.originalRequestKey!==correction.requestKey||intent.sourceSha256!==source.sourceSha256
      ||canonicalJSON(intent.previous)!==canonicalJSON({state:"unknown",...(review ? {reviewCorrection:correction,historyRaw:raw} : {correction}),grant:attempt.grant,runtime:attempt.runtime,stopped:stop,cleanup})))reject("report_successor_changed");
    return attempt;
  }
  beginReportSuccessor(id:string,receipt:Record<string,unknown>,now=Date.now()):TeamRoleAttempt{
    const original=this.assertReportSuccessorStopped(id,receipt);
    if(original.reportSuccessor)return original;
    this.change(id,attempt=>{
      if(canonicalJSON(attempt)!==canonicalJSON(original)||!Number.isSafeInteger(now)||now<=0)reject("report_successor_changed");
      const review=isTeamReviewSuccessor(receipt), correction=(review ? attempt.reviewCorrection : attempt.reportCorrection)!;
      const raw=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(correction.historyBindingId)!.state_json);
      attempt.reportSuccessor={receipt:clone(receipt),requestKey:randomUUID(),originalRequestKey:correction.requestKey!,historyBindingId:correction.historyBindingId!,
        originalHistorySha256:teamBytesDigest(raw),sourceSha256:this.budgetResumeSource(attempt).sourceSha256,createdAtMs:now,
        previous:{state:"unknown",...(review ? {reviewCorrection:clone(attempt.reviewCorrection!),historyRaw:raw} : {correction:clone(attempt.reportCorrection!)}),grant:clone(attempt.grant!),runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!)}};
      this.checkSecrets(attempt);
    });
    return this.read(id)!;
  }
  assertReportSuccessorReentry(id: string, receipt: Record<string, unknown>): TeamRoleAttempt {
    const attempt = this.read(id), intent = attempt?.reportSuccessor;
    if (!attempt || !intent?.preparation) return this.assertReportSuccessorStopped(id,receipt);
    verifyTeamReportSuccessorReceipt(receipt,attempt);
    if (canonicalJSON(receipt) !== canonicalJSON(intent.receipt) || this.live.has(id))
      reject("report_successor_reconciliation_required");
    if (attempt.state === "complete" || attempt.state === "report-acked") {
      validateRecoveryGrant(attempt);
      const terminal=attempt.terminal, report=attempt.report, runtime=attempt.runtime, stop=attempt.stopped, cleanup=attempt.cleanup;
      if (!intent.activatedAtMs || !intent.sendIntentAtMs || !intent.proposal || !terminal || !report || !runtime || !stop || !cleanup
        || runtime.runtimeInstanceId!==(intent.unreservedRenewal?.execution?.runtimeInstanceId??intent.preparation.runtimeInstanceId)
        || canonicalJSON(runtime)!==canonicalJSON(intent.unreservedRenewal?.execution?.runtime??intent.proposal.runtime)
        || intent.unreservedRenewal?.execution && !intent.unreservedRenewal.execution.sendIntentAtMs
        || runtime.nativeThreadId!==intent.previous.runtime.nativeThreadId
        || terminal.runtimeInstanceId!==runtime.runtimeInstanceId || terminal.nativeThreadId!==runtime.nativeThreadId || terminal.nativeTurnId!==runtime.nativeTurnId
        || stop.runtimeInstanceId!==runtime.runtimeInstanceId || stop.nativeThreadId!==runtime.nativeThreadId
        || cleanup.state!=="complete" || cleanup.reason!=="joined" || cleanup.pending.length || cleanup.failed.length
        || cleanup.runtimeExit?.runtimeInstanceId!==runtime.runtimeInstanceId || cleanup.runtimeExit.exitCode===null&&!cleanup.runtimeExit.signal
        || (attempt.state==="report-acked")!==!!attempt.serverReceiptRaw) reject("report_successor_result_unverified");
      const {nativeThreadId:_thread,...exit}=stop;
      if(canonicalJSON(exit)!==canonicalJSON(cleanup.runtimeExit))reject("report_successor_result_unverified");
      validateRecoveryTerminal(attempt.seed.historyRaw,terminal,false);
      const expected=JSON.stringify({grant_id:attempt.grant!.binding.grantId,client_instance_id:attempt.scope.clientInstanceId,model_step_id:terminal.modelStepId});
      if(report.kind!=="role_result" || report.bodyRaw!==expected.slice(0,-1)+',"result":'+terminal.resultRaw+'}'
        || report.digest!==teamBytesDigest(report.bodyRaw) || attempt.reportRejections?.some(item=>item.report.digest===report.digest))
        reject("report_successor_result_unverified");
      return attempt; // Completed output is delivery-only; never a native restart permission.
    }
    if (attempt.state !== "unknown") reject("report_successor_reconciliation_required");
    if (!intent.activatedAtMs) {
      this.assertReportSuccessorStopped(id,receipt);
      const cleanup = intent.preparationCleanup;
      if (!cleanup || cleanup.state !== "complete" || cleanup.reason !== "joined" || cleanup.pending.length || cleanup.failed.length
        || cleanup.runtimeExit?.runtimeInstanceId !== intent.preparation.runtimeInstanceId
        || cleanup.runtimeExit.exitCode === null && !cleanup.runtimeExit.signal) reject("report_successor_reconciliation_required");
    } else {
      validateRecoveryGrant(attempt);
      const cleanup=attempt.cleanup,stop=attempt.stopped;
      if (!cleanup || !stop || cleanup.state !== "complete" || cleanup.reason !== "joined" || cleanup.pending.length || cleanup.failed.length
        || cleanup.runtimeExit?.runtimeInstanceId !== (intent.unreservedRenewal?.execution?.runtimeInstanceId??intent.unreservedRenewal?.previousStopped?.runtime.runtimeInstanceId??intent.unreservedRenewalHistory?.at(-1)?.renewal.execution?.runtimeInstanceId??intent.unreservedRenewalHistory?.at(-1)?.renewal.previousStopped?.runtime.runtimeInstanceId??intent.preparation.runtimeInstanceId) || stop.nativeThreadId !== intent.previous.runtime.nativeThreadId
        || cleanup.runtimeExit.exitCode === null && !cleanup.runtimeExit.signal) reject("report_successor_reconciliation_required");
      const {nativeThreadId:_thread,...exit}=stop;
      if(canonicalJSON(exit)!==canonicalJSON(cleanup.runtimeExit))reject("report_successor_reconciliation_required");
    }
    return attempt;
  }
  beginReportSuccessorLeaseRequest(id: string, taskRevision: number, predecessorGrantId?: string, now = Date.now()): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor;
      if (!intent || intent.preparation || intent.proposal || intent.preparationCleanup || intent.activatedAtMs || intent.sendIntentAtMs)
        reject("report_successor_reconciliation_required");
      this.assertReportSuccessorStopped(id, intent.receipt);
      const proof = object(parseTeamJSON(String(intent.receipt.proof)));
      if (!Number.isSafeInteger(now) || now <= 0 || taskRevision !== proof.task_version) reject("report_successor_scope_changed");
      const last = intent.leaseRequests?.at(-1);
      if (last && last.predecessorGrantId === predecessorGrantId && last.taskRevision === taskRevision) return;
      if (last) {
        const prior = last.grantSnapshot;
        if (!prior || prior.grant_id !== predecessorGrantId || last.observedServerNow === undefined
          || Number(prior.expires_at) > last.observedServerNow || now < last.requestedAtMs) reject("report_successor_lease_unverified");
        verifyTeamReportSuccessorGrant(prior, attempt, intent, "prepared");
      } else if (predecessorGrantId !== undefined) reject("report_successor_lease_unverified");
      (intent.leaseRequests ??= []).push({ taskRevision, ...(predecessorGrantId ? {predecessorGrantId} : {}), requestedAtMs: now });
      this.checkSecrets(attempt);
    });
  }
  beginUnsentReportSuccessorRetry(id: string, taskRevision: number, failedStepId: string, now=Date.now()): TeamRoleAttempt {
    this.change(id,attempt=>{
      const intent=attempt.reportSuccessor;
      if(!intent?.activatedAtMs||!intent.sendIntentAtMs||!intent.proposal||intent.reviewAcceptedAtMs
        ||attempt.state!=="unknown"||attempt.terminal||attempt.serverReceiptRaw)reject("report_successor_reconciliation_required");
      this.assertReportSuccessorReentry(id,intent.receipt);
      if(!/^[a-f0-9]{32}$/.test(failedStepId)||!Number.isSafeInteger(taskRevision)||taskRevision<1
        ||!Number.isSafeInteger(now)||now<intent.sendIntentAtMs)reject("report_successor_scope_changed");
      if(intent.unsentRetry){
        if(intent.unsentRetry.failedStepId!==failedStepId||intent.unsentRetry.taskRevision!==taskRevision
          ||intent.unsentRetry.predecessorGrantId!==attempt.grant!.binding.grantId
          ||intent.unsentRetry.previousRequestKey!==intent.requestKey)reject("report_successor_lease_changed");
        return;
      }
      const authority=verifyTeamReportSuccessorGrant(attempt.grant!.grantSnapshot,attempt,intent,"active");
      const raw=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json);
      if(authority.new_client_canonical_digest!==intent.proposal.clientCanonicalDigest
        ||teamBudgetRequestCanonicalDigest(intent.proposal.bodyRaw)!==intent.proposal.clientCanonicalDigest
        ||teamBytesDigest(raw)!==intent.proposal.historyAfterSha256
        ||intent.unsentRetries?.some(row=>row.failedStepId===failedStepId))reject("report_successor_history_changed");
      intent.unsentRetry={failedStepId,taskRevision,previousRequestKey:intent.requestKey,newRequestKey:randomUUID(),
        predecessorGrantId:attempt.grant!.binding.grantId,requestedAtMs:now};
      this.checkSecrets(attempt);
    });
    return this.read(id)!;
  }
  confirmUnsentReportSuccessorRetry(id:string,grant:TeamRoleAttemptGrant,now=Date.now()):void{
    this.change(id,attempt=>{
      const intent=attempt.reportSuccessor,retry=intent?.unsentRetry;
      if(!intent?.proposal||!retry||attempt.state!=="unknown"||attempt.terminal||attempt.serverReceiptRaw)
        reject("report_successor_reconciliation_required");
      this.assertReportSuccessorReentry(id,intent.receipt);
      forbidCredentialKeys(grant.grantSnapshot);
      const raw=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json);
      const state=object(parseTeamJSON(raw));
      if(teamBytesDigest(raw)!==intent.proposal.historyAfterSha256||state.pending!==retry.previousRequestKey||state.terminal!==false
        ||state.pendingStepId!==undefined&&state.pendingStepId!==retry.failedStepId
        ||!Number.isSafeInteger(now)||now<retry.requestedAtMs)reject("report_successor_history_changed");
      const receipt=teamSuccessorUnsentRetryReceipt(object(grant.grantSnapshot.report_correction_successor).unsent_retry);
      const row:TeamSuccessorConfirmedUnsentRetry={...clone(retry),receipt:clone(receipt),confirmedAtMs:now,
        previous:{grant:clone(attempt.grant!),runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!),
          historyRaw:raw,historyAfterSha256:intent.proposal.historyAfterSha256}};
      const candidate={...intent,requestKey:retry.newRequestKey,unsentRetries:[...(intent.unsentRetries??[]),row]};
      const next=verifyTeamReportSuccessorGrant(grant.grantSnapshot,attempt,candidate,"active");
      const prior=verifyTeamReportSuccessorGrant(attempt.grant!.grantSnapshot,attempt,intent,"active");
      const {grantId:_old,threadGeneration:_oldGeneration,...oldBinding}=attempt.grant!.binding;
      const {grantId:_new,threadGeneration:_newGeneration,...newBinding}=grant.binding;
      if(canonicalJSON(oldBinding)!==canonicalJSON(newBinding)||retry.predecessorGrantId!==attempt.grant!.binding.grantId
        ||receipt.grant_id!==grant.binding.grantId||grant.binding.grantId===retry.predecessorGrantId
        ||grant.binding.grantId!==grant.grantSnapshot.grant_id
        ||grant.binding.threadGeneration!==teamReportSuccessorGrantGeneration(attempt,next,grant.binding.grantId)
        ||next.activation_nonce!==prior.activation_nonce||next.new_client_canonical_digest!==intent.proposal.clientCanonicalDigest
        ||next.lease_created_at<prior.lease_created_at)reject("report_successor_lease_changed");
      if(intent.unreservedRenewal)(intent.unreservedRenewalHistory??=[]).push({renewal:clone(intent.unreservedRenewal),
        stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!),retiredAtMs:now,requestKey:intent.requestKey});
      const {pendingStepId:_failed,...rest}=state;
      const nextRaw=JSON.stringify({...rest,pending:retry.newRequestKey});
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(nextRaw,intent.historyBindingId,raw);
      if(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json!==nextRaw)reject("conflict");
      intent.requestKey=retry.newRequestKey;intent.proposal.historyAfterSha256=teamBytesDigest(nextRaw);
      (intent.unsentRetries??=[]).push(row);
      intent.unreservedRenewal={predecessorGrantId:retry.predecessorGrantId,taskRevision:retry.taskRevision,requestedAtMs:retry.requestedAtMs,
        grant:clone(grant),observedServerNow:Number(grant.grantSnapshot.server_now),adoptedUnsentRetry:true,
        previousStopped:{grant:clone(attempt.grant!),runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!)}};
      attempt.grant=clone(grant);delete intent.unsentRetry;
      validateRecoveryGrant(attempt);this.checkSecrets(attempt);
    });
  }
  beginUnreservedReportSuccessorRenewal(id: string, taskRevision: number, now = Date.now()): TeamRoleAttempt {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor;
      if (!intent?.activatedAtMs || !intent.sendIntentAtMs || !intent.proposal || intent.reviewAcceptedAtMs || intent.unsentRetry
        || attempt.state !== "unknown" || attempt.terminal || attempt.serverReceiptRaw)
        reject("report_successor_reconciliation_required");
      this.assertReportSuccessorReentry(id, intent.receipt);
      if (!Number.isSafeInteger(taskRevision) || taskRevision < 1 || !Number.isSafeInteger(now) || now < intent.sendIntentAtMs)
        reject("report_successor_scope_changed");
      const authority = verifyTeamReportSuccessorGrant(attempt.grant!.grantSnapshot, attempt, intent, "active");
      if (authority.new_client_canonical_digest !== intent.proposal.clientCanonicalDigest
        || teamBudgetRequestCanonicalDigest(intent.proposal.bodyRaw) !== intent.proposal.clientCanonicalDigest
        || teamBytesDigest(String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json)) !== intent.proposal.historyAfterSha256)
        reject("report_successor_history_changed");
      const renewal = intent.unreservedRenewal;
      if (renewal?.adoptedUnsentRetry && !renewal.execution) {
        if(!renewal.grant||!renewal.previousStopped||canonicalJSON(renewal.grant.binding)!==canonicalJSON(attempt.grant!.binding))reject("report_successor_lease_changed");
        (intent.unreservedRenewalHistory??=[]).push({renewal:clone(renewal),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!),retiredAtMs:now,requestKey:intent.requestKey});
      } else if (renewal?.execution) {
        // The stopped prior runtime may have reached the server. Preserve its
        // complete facts; only the next atomic server resume can establish
        // that no model step was reserved and revoke the old capability.
        // This transition creates a control intent, never a send permission.
        if (!renewal.grant || canonicalJSON(renewal.grant.binding) !== canonicalJSON(attempt.grant!.binding)
          || renewal.execution.runtimeInstanceId !== attempt.runtimeInstanceId
          || attempt.runtime?.runtimeInstanceId !== attempt.runtimeInstanceId
          || now < renewal.execution.startedAtMs || now < attempt.stopped!.observedAtMs)
          reject("report_successor_lease_changed");
        (intent.unreservedRenewalHistory ??= []).push({renewal:clone(renewal),stopped:clone(attempt.stopped!),
          cleanup:clone(attempt.cleanup!),retiredAtMs:now,requestKey:intent.requestKey});
      } else if (renewal) {
        if (renewal.predecessorGrantId !== attempt.grant!.binding.grantId || renewal.taskRevision !== taskRevision)
          reject("report_successor_lease_changed");
        return; // A lost reply keeps the same durable command and token.
      }
      intent.unreservedRenewal = {predecessorGrantId: attempt.grant!.binding.grantId, taskRevision, requestedAtMs: now,
        ...(renewal?.adoptedUnsentRetry&&!renewal.execution?{previousStopped:clone(renewal.previousStopped!)}:{})};
      this.checkSecrets(attempt);
    });
    return this.read(id)!;
  }
  recordUnreservedReportSuccessorRenewal(id: string, grant: TeamRoleAttemptGrant): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor, renewal = intent?.unreservedRenewal;
      if (!intent || !renewal || attempt.state !== "unknown" || intent.reviewAcceptedAtMs || attempt.terminal)
        reject("report_successor_reconciliation_required");
      this.assertReportSuccessorReentry(id, intent.receipt);
      const prior = verifyTeamReportSuccessorGrant(attempt.grant!.grantSnapshot, attempt, intent, "active");
      const next = verifyTeamReportSuccessorGrant(grant.grantSnapshot, attempt, intent, "active");
      forbidCredentialKeys(grant.grantSnapshot);
      const {deadline: _oldDeadline, lease_created_at: _oldStart, ...oldIdentity} = prior;
      const {deadline: _newDeadline, lease_created_at: _newStart, ...newIdentity} = next;
      const {grantId: _oldId, threadGeneration: _oldGeneration, ...oldBinding} = attempt.grant!.binding;
      const {grantId: _newId, threadGeneration: _newGeneration, ...newBinding} = grant.binding;
      if (canonicalJSON(oldIdentity) !== canonicalJSON(newIdentity) || canonicalJSON(oldBinding) !== canonicalJSON(newBinding)
        || renewal.predecessorGrantId !== attempt.grant!.binding.grantId || grant.binding.grantId === renewal.predecessorGrantId
        || grant.binding.grantId !== grant.grantSnapshot.grant_id
        || grant.binding.threadGeneration !== teamReportSuccessorGrantGeneration(attempt, next, grant.binding.grantId)
        || next.lease_created_at < prior.lease_created_at || next.deadline <= Number(grant.grantSnapshot.server_now))
        reject("report_successor_lease_changed");
      if (renewal.grant) {
        const {server_now: _oldNow, ...oldSnapshot} = renewal.grant.grantSnapshot;
        const {server_now: _now, ...newSnapshot} = grant.grantSnapshot;
        if (canonicalJSON(oldSnapshot) !== canonicalJSON(newSnapshot) || canonicalJSON(renewal.grant.binding) !== canonicalJSON(grant.binding)
          || Number(grant.grantSnapshot.server_now) < Number(renewal.observedServerNow)) reject("report_successor_lease_changed");
      } else renewal.grant = clone(grant);
      renewal.observedServerNow = Number(grant.grantSnapshot.server_now);
      this.checkSecrets(attempt);
      // Preserve old grant, runtime, stopped/cleanup, proposal and send intent.
      // Their replacement requires the separate execution-consumer transition.
    });
  }
  startUnreservedReportSuccessorExecution(id: string, runtimeInstanceId: string, grant: TeamRoleAttemptGrant, now=Date.now()): void {
    this.change(id,attempt=>{
      const intent=attempt.reportSuccessor, renewal=intent?.unreservedRenewal;
      if(!intent||!renewal?.grant||renewal.execution||attempt.state!=="unknown")reject("report_successor_reconciliation_required");
      this.assertReportSuccessorReentry(id,intent.receipt);identifier(runtimeInstanceId);
      if(canonicalJSON(grant.binding)!==canonicalJSON(renewal.grant.binding)||canonicalJSON(grant.reference)!==canonicalJSON(renewal.grant.reference)
        ||runtimeInstanceId===attempt.runtimeInstanceId||!Number.isSafeInteger(now)||now<renewal.requestedAtMs
        ||Number(grant.grantSnapshot.expires_at)*1000<=now)reject("report_successor_lease_changed");
      const {server_now:_now,...current}=grant.grantSnapshot,{server_now:_saved,...saved}=renewal.grant.grantSnapshot;
      if(canonicalJSON(current)!==canonicalJSON(saved))reject("report_successor_lease_changed");
      renewal.execution={runtimeInstanceId,startedAtMs:now,previous:renewal.previousStopped?clone(renewal.previousStopped):{grant:clone(attempt.grant!),runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!)}};
      attempt.grant=clone(grant);attempt.runtimeInstanceId=runtimeInstanceId;attempt.state="start-intent";
      delete attempt.stopped;delete attempt.cleanup;
      validateRecoveryGrant(attempt);this.checkSecrets(attempt);
    });
    this.live.add(id);
  }
  activateUnreservedReportSuccessorExecution(id:string,runtime:TeamRoleAttemptRuntime,preview:TeamBudgetHistoryPreview,
    bodyRaw:string,fingerprintId:string,turnStartedAtMs:number,now=Date.now()):void{
    this.change(id,attempt=>{
      const intent=attempt.reportSuccessor, execution=intent?.unreservedRenewal?.execution;
      if(!intent?.proposal||!execution||execution.activatedAtMs||attempt.state!=="start-intent"||!this.live.has(id))reject("report_successor_reconciliation_required");
      validateRuntime(runtime);
      if(fingerprintId!=="chatgpt-26.1007.9446"||runtime.runtimeInstanceId!==execution.runtimeInstanceId
        ||runtime.nativeThreadId!==execution.previous.runtime.nativeThreadId||runtime.nativeTurnId===execution.previous.runtime.nativeTurnId
        ||preview.bindingId!==intent.historyBindingId||preview.rejectedKey!==intent.requestKey||preview.recoveryKey!==intent.requestKey
        ||teamBytesDigest(preview.expectedRaw)!==intent.proposal.historyAfterSha256
        ||this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json!==preview.expectedRaw
        ||teamBudgetRequestPayload(bodyRaw)!==intent.proposal.bodyRaw
        ||!Number.isSafeInteger(now)||!Number.isSafeInteger(turnStartedAtMs)||turnStartedAtMs<execution.startedAtMs||now<turnStartedAtMs)
        reject("report_successor_projection_changed");
      validateRetainedSuccessorNativeProjection({before:object(parseTeamJSON(preview.expectedRaw)),next:object(parseTeamJSON(preview.nextRaw)),requestKey:intent.requestKey,
        turnId:runtime.nativeTurnId,startedAtMs:turnStartedAtMs,endedAtMs:now,rawItems:this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index").all(runtime.nativeThreadId,runtime.nativeTurnId).map(r=>String(r.raw_item))});
      execution.runtime=clone(runtime);execution.nativeProjectionSha256=teamBytesDigest(preview.nextRaw);execution.activatedAtMs=now;
      attempt.runtime=clone(runtime);attempt.state="running";validateRecoveryGrant(attempt);this.checkSecrets(attempt);
      // The preview's local date/environment is not part of the old sent
      // request. Keep authoritative model history exactly as admitted.
    });
  }
  recordUnreservedReportSuccessorSendIntent(id:string,runtime:TeamRoleAttemptRuntime,bodyRaw:string,now=Date.now()):void{
    this.change(id,attempt=>{
      const intent=attempt.reportSuccessor, execution=intent?.unreservedRenewal?.execution;
      if(!intent?.proposal||!execution?.activatedAtMs||execution.sendIntentAtMs||attempt.state!=="running"||attempt.cleanup||attempt.stopped
        ||canonicalJSON(runtime)!==canonicalJSON(execution.runtime)||canonicalJSON(runtime)!==canonicalJSON(attempt.runtime)
        ||teamBudgetRequestPayload(bodyRaw)!==intent.proposal.bodyRaw||teamBudgetRequestCanonicalDigest(bodyRaw)!==intent.proposal.clientCanonicalDigest
        ||!Number.isSafeInteger(now)||now<execution.activatedAtMs)reject("report_successor_send_unknown");
      const authority=verifyTeamReportSuccessorGrant(attempt.grant!.grantSnapshot,attempt,intent,"active");
      if(authority.deadline*1000<=now)reject("report_successor_expired");
      if(teamBytesDigest(String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json))!==intent.proposal.historyAfterSha256)
        reject("report_successor_history_changed");
      execution.sendIntentAtMs=now;
    });
  }
  recordReportSuccessorLease(id: string, predecessorGrantId: string | undefined, grant: Record<string, unknown>): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor, request = intent?.leaseRequests?.at(-1);
      if (!intent || !request || request.predecessorGrantId !== predecessorGrantId || intent.preparation || intent.proposal
        || intent.preparationCleanup || intent.activatedAtMs || intent.sendIntentAtMs) reject("report_successor_reconciliation_required");
      this.assertReportSuccessorStopped(id, intent.receipt);
      forbidCredentialKeys(grant);
      const authority = verifyTeamReportSuccessorGrant(grant, attempt, intent, "prepared");
      const {server_now: serverNow, ...stable} = grant;
      if (request.grantSnapshot) {
        const {server_now: _old, ...previous} = request.grantSnapshot;
        if (canonicalJSON(previous) !== canonicalJSON(stable) || Number(serverNow) < Number(request.observedServerNow))
          reject("report_successor_lease_changed");
      } else if (predecessorGrantId) {
        const previous = intent.leaseRequests!.at(-2)?.grantSnapshot;
        const prior = previous && verifyTeamReportSuccessorGrant(previous, attempt, intent, "prepared");
        if (!prior || previous!.grant_id !== predecessorGrantId || grant.grant_id === predecessorGrantId
          || authority.id !== prior.id || authority.activation_nonce === prior.activation_nonce || authority.lease_created_at < prior.deadline)
          reject("report_successor_lease_changed");
      }
      request.grantSnapshot ??= clone(grant);
      request.observedServerNow = Number(serverNow);
      this.checkSecrets(attempt);
    });
  }
  startReportSuccessorPreparation(id:string,runtimeInstanceId:string,grant:TeamRoleAttemptGrant,now=Date.now()):void{
    this.change(id,attempt=>{
      const intent=attempt.reportSuccessor;if(!intent||intent.preparation||intent.proposal||intent.activatedAtMs)reject("report_successor_reconciliation_required");
      this.assertReportSuccessorStopped(id,intent.receipt);identifier(runtimeInstanceId);
      const authority=verifyTeamReportSuccessorGrant(grant.grantSnapshot,attempt,intent,"prepared");
      if (intent.leaseRequests) {
        const saved = intent.leaseRequests.at(-1)?.grantSnapshot;
        const {server_now: _current, ...currentLease} = grant.grantSnapshot;
        const {server_now: _saved, ...savedLease} = saved ?? {};
        if (!saved || canonicalJSON(currentLease) !== canonicalJSON(savedLease)) reject("report_successor_lease_changed");
      }
      forbidCredentialKeys(grant.grantSnapshot);
      if(runtimeInstanceId===attempt.runtimeInstanceId||grant.binding.threadGeneration!==teamReportSuccessorGrantGeneration(attempt,authority,grant.binding.grantId)
        ||grant.binding.grantId!==grant.grantSnapshot.grant_id||!Number.isSafeInteger(now)||now<=0)reject("report_successor_grant_changed");
      intent.preparation={runtimeInstanceId,startedAtMs:now,grant:clone(grant)};
      this.checkSecrets(attempt);
    });
  }
  prepareReportSuccessorProjection(id: string, runtime: TeamRoleAttemptRuntime, preview: TeamBudgetHistoryPreview,
    bodyRaw: string, fingerprintId: string, startedAtMs: number, observedAtMs: number): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor, prepared = intent?.preparation;
      if (!intent || !prepared || intent.proposal || intent.activatedAtMs || intent.preparationCleanup)
        reject("report_successor_reconciliation_required");
      this.assertReportSuccessorStopped(id, intent.receipt); validateRuntime(runtime);
      if (fingerprintId !== "chatgpt-26.1007.9446" || runtime.runtimeInstanceId !== prepared.runtimeInstanceId
        || runtime.nativeThreadId !== intent.previous.runtime.nativeThreadId || runtime.nativeTurnId === intent.previous.runtime.nativeTurnId
        || preview.bindingId !== intent.historyBindingId || preview.rejectedKey !== intent.originalRequestKey || preview.recoveryKey !== intent.requestKey
        || teamBytesDigest(preview.expectedRaw) !== intent.originalHistorySha256
        || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw)
        reject("report_successor_projection_changed");
      const before = object(parseTeamJSON(preview.expectedRaw)), next = object(parseTeamJSON(preview.nextRaw));
      // The old pending step remains in the immutable previous record. Only the
      // successor projection clears it; no other history field may change.
      if (next.pendingStepId !== undefined) reject("report_successor_projection_changed");
      delete before.pendingStepId;
      validateTeamNotForwardedEnvironmentDelta({ before, next, requestKey: intent.requestKey, retainedReportHistory: true,
        nativeTurns: [{ turnId: runtime.nativeTurnId, startedAtMs, endedAtMs: observedAtMs,
          rawItems: this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index")
            .all(runtime.nativeThreadId, runtime.nativeTurnId).map(row => String(row.raw_item)) }] });
      if (teamBudgetRequestPayload(bodyRaw) !== bodyRaw) reject("report_successor_projection_changed");
      let inputRaw: string | undefined;
      const body = object(parseTeamJSON(bodyRaw, (path, raw) => { if (path.length === 1 && path[0] === "input") inputRaw = raw; }));
      const prefix = attempt.seed.historyRaw.trim().slice(1, -1), items = next.items as string[];
      if (inputRaw !== preview.inputRaw || inputRaw !== "[" + prefix + (prefix.trim() && items.length ? "," : "") + items.join(",") + "]")
        reject("report_successor_projection_changed");
      const metadata = object(body.client_metadata), nested = object(parseTeamJSON(String(metadata["x-codex-turn-metadata"])));
      for (const value of [metadata, nested]) if (value.thread_id !== runtime.nativeThreadId || value.session_id !== runtime.nativeThreadId
        || value.turn_id !== runtime.nativeTurnId || value.root_turn_id !== runtime.nativeTurnId) reject("report_successor_projection_changed");
      if (!Number.isSafeInteger(startedAtMs) || !Number.isSafeInteger(observedAtMs) || startedAtMs < prepared.startedAtMs
        || observedAtMs < startedAtMs || !Number.isSafeInteger(nested.turn_started_at_unix_ms)
        || Number(nested.turn_started_at_unix_ms) < startedAtMs || Number(nested.turn_started_at_unix_ms) > observedAtMs)
        reject("report_successor_projection_changed");
      intent.proposal = { runtime: clone(runtime), historyBeforeSha256: teamBytesDigest(preview.expectedRaw),
        historyAfterSha256: teamBytesDigest(preview.nextRaw), clientCanonicalDigest: teamBudgetRequestCanonicalDigest(bodyRaw), bodyRaw, preparedAtMs: observedAtMs };
      this.checkSecrets(attempt);
    });
  }
  activateReportSuccessor(id: string, preview: TeamBudgetHistoryPreview, grant: Record<string, unknown>, now = Date.now()): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor, proposal = intent?.proposal, prepared = intent?.preparation;
      if (!intent || !proposal || !prepared || intent.activatedAtMs || intent.preparationCleanup) reject("report_successor_reconciliation_required");
      this.assertReportSuccessorStopped(id, intent.receipt);
      const authority = verifyTeamReportSuccessorGrant(grant, attempt, intent, "active");
      const prior = object(prepared.grant.grantSnapshot.report_correction_successor);
      forbidCredentialKeys(grant);
      if (grant.grant_id !== prepared.grant.binding.grantId || authority.id !== prior.id || authority.activation_nonce !== prior.activation_nonce
        || authority.deadline !== prior.deadline || authority.lease_created_at !== prior.lease_created_at
        || authority.new_client_canonical_digest !== proposal.clientCanonicalDigest || Number(grant.expires_at) * 1000 <= now
        || !Number.isSafeInteger(now) || now < proposal.preparedAtMs || preview.bindingId !== intent.historyBindingId
        || preview.rejectedKey !== intent.originalRequestKey || preview.recoveryKey !== intent.requestKey
        || proposal.historyBeforeSha256 !== teamBytesDigest(preview.expectedRaw) || proposal.historyAfterSha256 !== teamBytesDigest(preview.nextRaw)
        || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw)
        reject("report_successor_activation_changed");
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw, preview.bindingId, preview.expectedRaw);
      intent.activatedAtMs = now; attempt.grant = clone(prepared.grant); attempt.grant.grantSnapshot = clone(grant);
      attempt.runtime = clone(proposal.runtime); attempt.runtimeInstanceId = proposal.runtime.runtimeInstanceId; attempt.state = "running";
      delete attempt.stopped; delete attempt.cleanup; validateRecoveryGrant(attempt); this.checkSecrets(attempt);
    });
    this.live.add(id);
  }
  recordReportSuccessorSendIntent(id: string, runtime: TeamRoleAttemptRuntime, bodyRaw: string, now = Date.now()): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor, proposal = intent?.proposal;
      if (!intent?.activatedAtMs || !proposal || intent.sendIntentAtMs || attempt.state !== "running" || attempt.cleanup || attempt.stopped
        || canonicalJSON(runtime) !== canonicalJSON(proposal.runtime) || canonicalJSON(runtime) !== canonicalJSON(attempt.runtime)
        || teamBudgetRequestPayload(bodyRaw) !== proposal.bodyRaw || teamBudgetRequestCanonicalDigest(bodyRaw) !== proposal.clientCanonicalDigest
        || !Number.isSafeInteger(now) || now < intent.activatedAtMs) reject("report_successor_send_unknown");
      const authority = verifyTeamReportSuccessorGrant(attempt.grant!.grantSnapshot, attempt, intent, "active");
      if (authority.deadline * 1000 <= now) reject("report_successor_expired");
      const history = this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json;
      if (typeof history !== "string" || teamBytesDigest(history) !== proposal.historyAfterSha256) reject("report_successor_history_changed");
      intent.sendIntentAtMs = now;
    });
  }
  recordReportSuccessorPreparationCleanup(id: string, fact: TeamRoleCleanupFact): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor;
      if (!intent?.preparation || intent.activatedAtMs || intent.preparationCleanup || fact.schema !== "team-role-cleanup/v1"
        || fact.runtimeExit?.runtimeInstanceId !== intent.preparation.runtimeInstanceId
        || fact.deadlineAtMs - fact.startedAtMs !== TEAM_ROLE_CLEANUP_MS) reject("report_successor_cleanup_invalid");
      intent.preparationCleanup = clone(fact);
    });
  }
  recordReportSuccessorObservation(id: string, grant: Record<string, unknown>, now = Date.now()): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor, prepared = intent?.preparation;
      if (!intent || !prepared || !Number.isSafeInteger(now) || now < prepared.startedAtMs) reject("report_successor_observation_invalid");
      const state = object(grant.report_correction_successor).state;
      if (state !== "prepared" && state !== "active" && state !== "consumed") reject("report_successor_observation_invalid");
      const authority = verifyTeamReportSuccessorGrant(grant, attempt, intent, state), prior = object(prepared.grant.grantSnapshot.report_correction_successor);
      forbidCredentialKeys(grant);
      if (grant.grant_id !== prepared.grant.binding.grantId || authority.id !== prior.id || authority.activation_nonce !== prior.activation_nonce
        || authority.deadline !== prior.deadline || state !== "prepared" && authority.new_client_canonical_digest !== intent.proposal?.clientCanonicalDigest
        || intent.activatedAtMs && state === "prepared" || intent.observation && (now < intent.observation.observedAtMs
          || ["prepared","active","consumed"].indexOf(state) < ["prepared","active","consumed"].indexOf(intent.observation.state)))
        reject("report_successor_observation_invalid");
      intent.observation = {state,grantSnapshot:clone(grant),observedAtMs:now};
      this.checkSecrets(attempt);
      // Observation never clears old pending, activates a local runtime, or
      // authorizes another send after a lost activation/model reply.
    });
  }
  recordReportSuccessorRejection(id: string, runtimeInstanceId: string, fact: TeamOwnedProviderRejection | TeamOwnedRPCRejection, rpc = false): void {
    this.change(id, attempt => {
      const intent = attempt.reportSuccessor, prepared = intent?.unreservedRenewal?.execution ?? intent?.preparation;
      if (!intent || !prepared || prepared.runtimeInstanceId !== runtimeInstanceId || intent.preparationCleanup || attempt.cleanup && intent.activatedAtMs
        || fact.observedAtMs < prepared.startedAtMs || !(rpc ? validTeamOwnedRPCRejection(fact as TeamOwnedRPCRejection) : validTeamOwnedProviderRejection(fact as TeamOwnedProviderRejection)))
        reject("report_successor_diagnostic_invalid");
      if (rpc) (intent.rpcRejections ??= []).push(clone(fact as TeamOwnedRPCRejection));
      else (intent.localRejections ??= []).push(clone(fact as TeamOwnedProviderRejection));
    });
  }
  /** Only a stopped preparation can be offered for fresh server admission.
   * Once history was activated, a send may have occurred: never retry it here. */
  private assertReportCorrectionUnsent(attempt: TeamRoleAttempt): void {
    const correction = attempt.reportCorrection!, cleanup = correction.preparationCleanup;
    if (correction.state !== "waiting" || correction.waiting?.reason !== "report_correction_unknown"
      || correction.waiting.authorization !== "none" || correction.requestKey || correction.historyBindingId || correction.modelStepId
      || correction.originalGrant || correction.localRejection?.forwardInvoked || correction.originalReportDigest !== attempt.report!.digest
      || correction.sourceSha256 !== this.budgetResumeSource(attempt).sourceSha256
      || cleanup?.state !== "complete" || cleanup.pending.length || cleanup.failed.length
      || cleanup.runtimeExit?.runtimeInstanceId !== correction.runtimeInstanceId)
      reject("report_correction_reconciliation_required");
  }
  private assertReportCorrectionOriginal(attempt: TeamRoleAttempt): void {
    validateRecoveryGrant(attempt);
    const rejected = attempt.reportRejections?.[0], terminal = attempt.terminal, stop = attempt.stopped;
    if (attempt.state !== "complete" || attempt.serverReceiptRaw || attempt.reportRejections?.length !== 1 || !rejected || !terminal || !stop
      || canonicalJSON(terminal) !== canonicalJSON(rejected.terminal) || canonicalJSON(attempt.report) !== canonicalJSON(rejected.report)
      || canonicalJSON(stop) !== canonicalJSON(rejected.stopped) || canonicalJSON(attempt.cleanup) !== canonicalJSON(rejected.cleanup)
      || attempt.runtimeInstanceId !== terminal.runtimeInstanceId || !attempt.runtime || !sameRuntime(attempt.runtime, terminal)
      || stop.runtimeInstanceId !== terminal.runtimeInstanceId || stop.nativeThreadId !== terminal.nativeThreadId
      || attempt.cleanup?.state !== "complete" || attempt.cleanup.pending.length || attempt.cleanup.failed.length
      || attempt.reviews?.length || attempt.formatRejections?.length || attempt.budgetResumes?.length)
      reject("report_correction_unverified");
    const { nativeThreadId: _thread, ...exit } = stop;
    if (canonicalJSON(exit) !== canonicalJSON(attempt.cleanup.runtimeExit)) reject("report_correction_unverified");
    validateRecoveryTerminal(attempt.formatRejections?.at(-1)?.historyRaw ?? attempt.reviews?.at(-1)?.historyRaw ?? attempt.seed.historyRaw, terminal, false);
    if (attempt.report!.digest !== teamBytesDigest(attempt.report!.bodyRaw) || object(boundedJSON(attempt.report!.bodyRaw)).model_step_id !== terminal.modelStepId
      || canonicalJSON(object(boundedJSON(attempt.report!.bodyRaw)).result) !== canonicalJSON(boundedJSON(terminal.resultRaw))) reject("report_changed");
    for (const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
      "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1", "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if (this.db.prepare(sql).get()) reject("report_correction_unresolved_facts");
    this.budgetResumeSource(attempt);
  }
  startReportCorrection(id: string, runtimeInstanceId: string, now = Date.now(), grant?: TeamRoleAttemptGrant): void {
    identifier(runtimeInstanceId);
    this.change(id, attempt => {
      this.assertReportCorrectionOriginal(attempt);
      if (runtimeInstanceId === attempt.runtimeInstanceId || !Number.isSafeInteger(now) || now <= 0)
        reject("report_correction_reconciliation_required");
      if (attempt.reportCorrection) {
        this.assertReportCorrectionUnsent(attempt);
        if (!grant || runtimeInstanceId === attempt.reportCorrection.runtimeInstanceId
          || grant.binding.grantId === attempt.reportCorrection.grant?.binding.grantId)
          reject("report_correction_reconciliation_required");
        (attempt.reportCorrectionPreparations ??= []).push(clone(attempt.reportCorrection));
      }
      attempt.reportCorrection = { state: "intent", runtimeInstanceId, originalReportDigest: attempt.report!.digest,
        startedAtMs: now, sourceSha256: this.budgetResumeSource(attempt).sourceSha256 };
      if (grant) {
        verifyTeamReportCorrectionGrant(grant.grantSnapshot, attempt);
        const proposal = { ...attempt.reportCorrection, originalGrant: clone(attempt.grant!), grant: clone(grant) };
        validateRecoveryGrant({ ...attempt, grant, reportCorrection: proposal });
        attempt.reportCorrection.grant = clone(grant);
      }
      this.checkSecrets(attempt);
    });
  }
  activateReportCorrection(id: string, runtime: TeamRoleAttemptRuntime, preview: TeamBudgetHistoryPreview): void {
    const frozen = validateRuntime(runtime);
    this.change(id, attempt => {
      this.assertReportCorrectionOriginal(attempt);
      const correction = attempt.reportCorrection, previous = attempt.reportRejections![0];
      if (!correction || correction.state !== "intent" || correction.runtimeInstanceId !== frozen.runtimeInstanceId
        || frozen.nativeThreadId !== previous.terminal.nativeThreadId || frozen.nativeTurnId === previous.terminal.nativeTurnId
        || correction.sourceSha256 !== this.budgetResumeSource(attempt).sourceSha256
        || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw)
        reject("report_correction_changed");
      const before = object(boundedJSON(preview.expectedRaw)), next = object(boundedJSON(preview.nextRaw));
      const prefix = attempt.seed.historyRaw.trim().slice(1, -1);
      if (!before.terminal || before.pending || before.pendingStepId !== previous.terminal.modelStepId || before.nativeThread !== frozen.nativeThreadId
        || next.terminal || next.pending !== preview.recoveryKey || next.pendingStepId || next.nativeThread !== before.nativeThread
        || !Array.isArray(before.items) || !Array.isArray(next.items) || next.items.length <= before.items.length
        || before.items.some((raw, i) => raw !== next.items[i])
        || "[" + prefix + (prefix.trim() && before.items.length ? "," : "") + before.items.join(",") + "]" !== previous.terminal.historyRaw)
        reject("report_correction_changed");
      const retained = correction.nativePreparationRollback?.retainedInput;
      if (retained && validateTeamRetainedReportInput(retained, teamReportCorrectionPrompt(attempt))
        .some((raw, index) => next.items[before.items.length + index] !== raw)) reject("report_correction_changed");
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw, preview.bindingId, preview.expectedRaw);
      correction.state = "running"; correction.requestKey = preview.recoveryKey; correction.historyBindingId = preview.bindingId;
      if (correction.grant) {
        correction.originalGrant = clone(attempt.grant!);
        attempt.grant = clone(correction.grant);
      }
      attempt.runtime = frozen; attempt.runtimeInstanceId = frozen.runtimeInstanceId; attempt.state = "running";
      // The original values above remain append-only in reportRejections.
      delete attempt.terminal; delete attempt.report; delete attempt.stopped; delete attempt.cleanup;
    });
    this.live.add(id);
  }
  recordReportCorrectionLocalRejection(id: string, runtimeInstanceId: string, fact: TeamOwnedProviderRejection): void {
    this.change(id, attempt => {
      const correction = attempt.reportCorrection;
      if (!correction || correction.runtimeInstanceId !== runtimeInstanceId || correction.localRejection
        || !["intent", "running"].includes(correction.state) || correction.preparationCleanup
        || !validTeamOwnedProviderRejection(fact) || fact.observedAtMs < correction.startedAtMs)
        reject("report_correction_diagnostic_invalid");
      correction.localRejection = clone(fact);
    });
  }
  recordReportCorrectionRPCRejection(id: string, runtimeInstanceId: string, fact: TeamOwnedRPCRejection): void {
    this.change(id, attempt => {
      const correction = attempt.reportCorrection;
      if (!correction || correction.runtimeInstanceId !== runtimeInstanceId || correction.localRPCRejection
        || !["intent", "running"].includes(correction.state) || correction.preparationCleanup
        || !validTeamOwnedRPCRejection(fact) || fact.observedAtMs < correction.startedAtMs)
        reject("report_correction_diagnostic_invalid");
      correction.localRPCRejection = clone(fact);
    });
  }
  recordReportCorrectionPreparationCleanup(id: string, fact: TeamRoleCleanupFact): void {
    this.change(id, attempt => {
      const correction = attempt.reportCorrection;
      if (!correction || correction.state !== "intent" || fact.runtimeExit?.runtimeInstanceId !== correction.runtimeInstanceId)
        reject("report_correction_changed");
      correction.state = "waiting"; correction.waiting = { reason: "report_correction_unknown", authorization: "none",
        firstObservedAt: Date.now(), nextCheckAt: Date.now() + 3600_000 };
      correction.preparationCleanup = clone(fact);
    });
  }
  recordReportPreparationRollback(id: string, receipt: NonNullable<TeamRoleReportCorrection["nativePreparationRollback"]>): void {
    this.change(id, attempt => {
      const current = attempt.reportCorrection, previous = attempt.reportCorrectionPreparations?.at(-1);
      if (current?.state !== "intent" || !previous || current.requestKey || current.historyBindingId
        || receipt.committedTurnId !== attempt.reportRejections?.[0].terminal.nativeTurnId
        || ![receipt.beforeSha256, receipt.afterSha256].every(v => /^[a-f0-9]{64}$/.test(v))
        || receipt.retainedTurnId !== undefined && (typeof receipt.retainedTurnId !== "string" || !receipt.retainedTurnId
          || receipt.retainedTurnId === receipt.committedTurnId || receipt.discardedTurnId !== null || receipt.beforeSha256 !== receipt.afterSha256)
        || Boolean(receipt.retainedTurnId) !== Boolean(receipt.retainedInput)
        || (current.nativePreparationRollback && canonicalJSON(current.nativePreparationRollback) !== canonicalJSON(receipt)))
        reject("report_correction_changed");
      if (receipt.retainedInput) validateTeamRetainedReportInput(receipt.retainedInput, teamReportCorrectionPrompt(attempt));
      current.nativePreparationRollback = clone(receipt);
    });
  }
  budgetWaits(runId: string): TeamRoleBudgetWaitObservation[] {
    return this.listRun(runId).filter(a => a.budgetWait).map(a => ({ ...clone(a.budgetWait!),
      attemptId: a.id, runId: a.seed.runId, taskId: a.seed.taskId, authorityExpiresAtMs: Number(a.grant?.grantSnapshot.expires_at) * 1000 }));
  }
  /** A full, pre-step rejection is an observation, never a completion or restart permit. */
  recordBudgetWait(id: string, historyBindingId: string,
    observation: { requestKey: string; stepId: string | null; status: number; body: string; complete: boolean }, now = Date.now()): boolean {
    if (observation.status !== 409 || observation.stepId !== null || !observation.complete) return false;
    let response: Record<string, unknown>;
    try { response = object(boundedJSON(observation.body)); } catch { return false; }
    if (!response.error || typeof response.error !== "object" || Array.isArray(response.error)
      || (response.error as Record<string, unknown>).code !== "team_budget_exhausted" || response.success === true) return false;
    identifier(observation.requestKey);
    if (!/^[a-f0-9]{64}$/.test(historyBindingId) || !Number.isSafeInteger(now) || now <= 0) reject("budget_wait_invalid");
    this.change(id, attempt => {
      const original = this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(historyBindingId, observation.requestKey);
      const history = this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(historyBindingId);
      if (!original || canonicalJSON(parseTeamJSON(String(original.observation_json))) !== canonicalJSON(observation) || !history) reject("budget_wait_unverified");
      const state = object(parseTeamJSON(String(history.state_json)));
      if (state.pending !== observation.requestKey || state.pendingStepId || state.terminal
        || attempt.runtime && state.nativeThread !== attempt.runtime.nativeThreadId) reject("budget_wait_unverified");
      const fact: TeamRoleBudgetWait = { kind: "task_budget_decision", reason: "requires_budget_decision", authorization: "none",
        requestKey: observation.requestKey, historyBindingId, responseSha256: teamBytesDigest(observation.body),
        firstObservedAt: now, nextCheckAt: now + 60_000, checkCount: 0 };
      if (attempt.budgetWait) {
        if (attempt.budgetWait.requestKey !== fact.requestKey || attempt.budgetWait.historyBindingId !== fact.historyBindingId
          || attempt.budgetWait.responseSha256 !== fact.responseSha256) reject("budget_wait_changed");
        return; // Repeated observation cannot reset first/due time.
      }
      if (!["start-intent", "running"].includes(attempt.state) || !attempt.grant || attempt.terminal || attempt.report) reject("budget_wait_invalid");
      attempt.budgetWait = fact;
    });
    return true;
  }
  recordBudgetRequest(id: string, requestBodyRaw: string): void {
    const original = this.read(id); if (!original) reject("budget_request_unverified");
    const binding = this.budgetRequestBinding(original), grantRaw = canonicalJSON(original.grant);
    // Credential decryption and request-key protection may use synchronous
    // DPAPI helpers. Neither holds the SQLite fact transaction's write lock.
    // Exact repeats were already authenticated; their immutable wire hash is
    // checked by prepare without another credential decrypt or key encrypt.
    if (!original.budgetWait!.requestEvidence) this.validateBudgetRequest(original, requestBodyRaw);
    const payloadRaw = teamBudgetRequestPayload(requestBodyRaw);
    this.validateBudgetRequest(original, payloadRaw, true);
    const evidence = new TeamBudgetRequestEvidenceStore(this.db, this.evidenceOptions);
    const prepared = evidence.prepare(binding, requestBodyRaw);
    this.change(id, attempt => {
      if (canonicalJSON(this.budgetRequestBinding(attempt)) !== canonicalJSON(binding) || canonicalJSON(attempt.grant) !== grantRaw)
        reject("budget_request_unverified");
      this.validateBudgetRequest(attempt, payloadRaw, true);
      attempt.budgetWait!.requestEvidence = evidence.commit(prepared);
    });
  }
  readBudgetRequest(id: string): { evidence: TeamBudgetRequestEvidence; payloadRaw: string } | undefined {
    const attempt = this.read(id); if (!attempt?.budgetWait?.requestEvidence) return undefined;
    const binding = this.budgetRequestBinding(attempt);
    const payloadRaw = new TeamBudgetRequestEvidenceStore(this.db, this.evidenceOptions).read(binding, attempt.budgetWait.requestEvidence);
    if (payloadRaw === undefined) return undefined;
    this.validateBudgetRequest(attempt, payloadRaw, true);
    return { evidence: clone(attempt.budgetWait.requestEvidence), payloadRaw };
  }
  assertBudgetResumeStopped(id: string): TeamRoleAttempt {
    const attempt = this.read(id); if (!attempt) reject("budget_resume_unverified");
    if (attempt.budgetPreparation || attempt.budgetResumes?.length || attempt.budgetPreparationCleanups?.length) reject("budget_resume_reconciliation_required");
    this.assertBudgetStopped(attempt);
    if (attempt.grant?.grantSnapshot.transport_recovery) {
      const intent = attempt.notForwardedResume;
      if (!intent?.activatedAtMs || !intent.previous || intent.requestKey === attempt.budgetWait!.requestKey)
        reject("budget_transport_first_request_unconfirmed");
      const row = this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?")
        .get(attempt.budgetWait!.historyBindingId, intent.requestKey);
      const first = row ? object(parseTeamJSON(String(row.observation_json))) : undefined;
      if (!first || first.requestKey !== intent.requestKey || first.status !== 200 || first.complete !== true
        || typeof first.stepId !== "string" || !/^[a-f0-9]{32}$/.test(first.stepId)) {
        const delivered=attempt.completedResponseDelivery;
        if(!delivered?.reconciled||!delivered.activatedAtMs||!delivered.replyIntentAtMs
          ||delivered.descriptor.request_key!==intent.requestKey||delivered.historyBindingId!==attempt.budgetWait!.historyBindingId)
          reject("budget_transport_first_request_unconfirmed");
        verifyTeamOrdinaryCompletedResponse(attempt,delivered.descriptor,delivered.reconciled);
        this.reconciledContinuationTransport(delivered.historyBindingId,delivered.descriptor,delivered.reconciled,delivered.originalTransportSha256);
      }
    }
    return attempt;
  }
  /** A complete local 403 is not proof of zero upstream work. This entry also
   * requires the separately authenticated server reconciliation receipt. */
  assertNotForwardedStopped(id: string, receipt: Record<string, unknown>, allowPreparedSuccessor = false): TeamRoleAttempt {
    const attempt = this.read(id); if (!attempt) reject("not_forwarded_unverified");
    const supersedes = supersedesFailedRecovery(attempt, receipt);
    if (attempt.notForwardedResume?.activatedAtMs && !supersedes) return this.assertUnreservedNotForwardedStopped(id, receipt);
    verifyTeamNotForwardedReceipt(receipt, attempt); validateRecoveryGrant(attempt);
    const { nativeThreadId: _thread, ...exit } = attempt.stopped ?? {};
    if (attempt.state !== "unknown" || !attempt.runtime || !attempt.stopped || !attempt.grant
      || attempt.reviews?.length || attempt.formatRejections?.length || attempt.reportRejections?.length || attempt.reportCorrection
      || attempt.budgetWait || attempt.budgetPreparation || attempt.budgetResumes?.length || attempt.terminal || attempt.report
      || attempt.runtimeInstanceId !== attempt.runtime.runtimeInstanceId || attempt.stopped.runtimeInstanceId !== attempt.runtime.runtimeInstanceId
      || attempt.stopped.nativeThreadId !== attempt.runtime.nativeThreadId || attempt.stopped.exitCode === null && !attempt.stopped.signal
      || attempt.cleanup?.state !== "complete" || attempt.cleanup.reason !== "joined" || attempt.cleanup.pending.length || attempt.cleanup.failed.length
      || canonicalJSON(attempt.cleanup.runtimeExit) !== canonicalJSON(exit)
      || (attempt.notForwardedResume?.activatedAtMs && !supersedes)
      || (!supersedes && (attempt.notForwardedResume?.successorPreparations?.length ? attempt.notForwardedResume.successorPreparations.at(-1)?.cleanup
        : attempt.notForwardedResume?.preparationCleanup && !allowPreparedSuccessor)))
      reject("not_forwarded_unverified");
    const rows = this.db.prepare("SELECT binding_id,state_json FROM team_provider_history WHERE json_extract(state_json,'$.nativeThread')=?").all(attempt.runtime.nativeThreadId);
    if (rows.length !== 1) reject("not_forwarded_history_unverified");
    const history = object(parseTeamJSON(String(rows[0].state_json)));
    const verifiedFailure = receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT;
    if (!history.pending || (verifiedFailure ? history.pendingStepId !== receipt.step_id : history.pendingStepId) || history.terminal || !Array.isArray(history.items)) reject("not_forwarded_history_unverified");
    const readObservation = (key: string) => this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(rows[0].binding_id, key);
    const row = (verifiedFailure ? readObservation(`lease:${attempt.grant.binding.grantId}:${history.pending}`) : undefined)
      ?? readObservation(String(history.pending));
    const observation = row ? object(parseTeamJSON(String(row.observation_json))) : undefined;
    verifyTeamNotForwardedObservation(receipt, attempt, observation, history.pending, String(rows[0].state_json));
    for (const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
      "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1", "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if (this.db.prepare(sql).get()) reject("not_forwarded_unresolved_facts");
    const source = this.budgetResumeSource(attempt), old = attempt.notForwardedResume;
    if (old && !supersedes && (canonicalJSON(old.receipt) !== canonicalJSON(receipt) || old.sourceSha256 !== source.sourceSha256
      || old.originalRequestKey !== history.pending || old.historyBindingId !== rows[0].binding_id
      || old.originalHistorySha256 !== teamBytesDigest(String(rows[0].state_json)))) reject("not_forwarded_changed");
    return attempt;
  }
  /** Local facts authorize only asking the server about the pending request.
   * Only its locked no-reservation check can issue a new send capability. */
  assertUnreservedNotForwardedStopped(id:string,receipt:Record<string,unknown>):TeamRoleAttempt {
    const attempt=this.read(id),intent=attempt?.notForwardedResume;
    if(!attempt||!intent?.activatedAtMs||!intent.previous||!intent.proposal||!attempt.grant||!attempt.runtime||!attempt.stopped)
      reject("not_forwarded_unverified");
    verifyTeamNotForwardedReceipt(receipt,{...attempt,grant:intent.previous.grant});
    validateRecoveryGrant(attempt);
    const {nativeThreadId:_thread,...exit}=attempt.stopped;
    if(canonicalJSON(receipt)!==canonicalJSON(intent.receipt)||attempt.state!=="unknown"||attempt.terminal||attempt.report||attempt.serverReceiptRaw
      ||attempt.reviews?.length||attempt.reviewSubmissions?.length||attempt.formatRejections?.length||attempt.reportRejections?.length||attempt.reportCorrection
      ||attempt.budgetWait||attempt.budgetPreparation||attempt.budgetResumes?.length
      ||attempt.runtimeInstanceId!==attempt.runtime.runtimeInstanceId||attempt.stopped.runtimeInstanceId!==attempt.runtimeInstanceId
      ||attempt.stopped.nativeThreadId!==attempt.runtime.nativeThreadId||attempt.stopped.exitCode===null&&!attempt.stopped.signal
      ||attempt.cleanup?.state!=="complete"||attempt.cleanup.reason!=="joined"||attempt.cleanup.failed.length||attempt.cleanup.pending.length
      ||canonicalJSON(attempt.cleanup.runtimeExit)!==canonicalJSON(exit))reject("not_forwarded_unverified");
    const authority=verifyTeamTransportRecoveryGrant(attempt.grant.grantSnapshot,attempt,intent,"active");
    const raw=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json);
    const history=object(parseTeamJSON(raw));
    if(authority.new_client_canonical_digest!==intent.proposal.clientCanonicalDigest||teamBytesDigest(raw)!==intent.proposal.historyAfterSha256
      ||history.pending!==intent.requestKey||history.pendingStepId||history.terminal||history.nativeThread!==attempt.runtime.nativeThreadId)
      reject("not_forwarded_history_unverified");
    const transport=this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(intent.historyBindingId,intent.requestKey);
    if(transport){
      // This permits asking for a lease, never a send. The server's locked
      // unreserved-predecessor check must still prove no model step exists.
      const observation=object(parseTeamJSON(String(transport.observation_json)));
      if(observation.requestKey!==intent.requestKey||observation.complete!==true||observation.stepId!==null
        ||!Number.isInteger(observation.status)||Number(observation.status)<400||Number(observation.status)>599)
        reject("not_forwarded_history_unverified");
      if(intent.receipt.schema!=="team-role-pre-reservation-reconciliation/v1"){
        if(intent.receipt.schema!==TEAM_VERIFIED_FAILURE_RECEIPT||observation.status!==409||typeof observation.body!=="string")
          reject("not_forwarded_history_unverified");
        const error = object(object(parseTeamJSON(observation.body)).error);
        if (error.code!=="team_role_transport_recovery_denied"
          ||error.message!=="role continuation request projection rejected: frozen_request_changed")
          reject("not_forwarded_history_unverified");
      }
    }
    for(const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
      "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1","SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if(this.db.prepare(sql).get())reject("not_forwarded_unresolved_facts");
    return attempt;
  }
  private startUnreservedNotForwardedPreparation(id:string,runtimeInstanceId:string,grant:TeamRoleAttemptGrant,now:number):void {
    this.change(id,attempt=>{
      const intent=attempt.notForwardedResume!;this.assertUnreservedNotForwardedStopped(id,intent.receipt);
      const last=intent.unreservedPreparations?.at(-1),pending=last&&!last.activatedAtMs?last:undefined;
      if(pending&&(!pending.cleanup||pending.cleanup.state!=="complete"||pending.cleanup.reason!=="joined"||pending.cleanup.failed.length||pending.cleanup.pending.length
        ||pending.cleanup.runtimeExit?.runtimeInstanceId!==pending.preparation.runtimeInstanceId
        ||pending.cleanup.runtimeExit.exitCode===null&&!pending.cleanup.runtimeExit.signal
        ||Number(pending.preparation.grant.grantSnapshot.expires_at)*1000>now))reject("not_forwarded_reconciliation_required");
      const predecessor=pending?.preparation.grant??attempt.grant!;
      identifier(runtimeInstanceId);forbidCredentialKeys(grant.grantSnapshot);
      const authority=verifyTeamTransportRecoveryGrant(grant.grantSnapshot,attempt,intent,"prepared");
      if(authority.unreserved_predecessor!==true||authority.predecessor_grant_id!==predecessor.binding.grantId
        ||grant.binding.grantId!==grant.grantSnapshot.grant_id||grant.binding.threadGeneration!==teamTransportRecoveryGrantGeneration(attempt,authority,grant.binding.grantId)
        ||runtimeInstanceId===attempt.runtimeInstanceId||intent.unreservedPreparations?.some(p=>p.preparation.runtimeInstanceId===runtimeInstanceId)
        ||!Number.isSafeInteger(now)||now<attempt.stopped!.observedAtMs||Number(grant.grantSnapshot.expires_at)*1000<=now)reject("not_forwarded_grant_changed");
      (intent.unreservedPreparations??=[]).push({preparation:{runtimeInstanceId,startedAtMs:now,grant:clone(grant)},
        predecessorGrantId:predecessor.binding.grantId,predecessorEventSequence:Number(authority.predecessor_event_sequence),historyBeforeSha256:intent.proposal!.historyAfterSha256,
        previous:{runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!),grant:clone(attempt.grant!),proposal:clone(intent.proposal!),activatedAtMs:intent.activatedAtMs!}});
      this.checkSecrets(attempt);
    });
  }
  private prepareUnreservedNotForwardedProjection(id:string,runtime:TeamRoleAttemptRuntime,preview:TeamBudgetHistoryPreview,
    bodyRaw:string,fingerprintId:string,started:number,observed:number):void {
    this.change(id,attempt=>{
      const intent=attempt.notForwardedResume!,entry=intent.unreservedPreparations?.at(-1);
      this.assertUnreservedNotForwardedStopped(id,intent.receipt);validateRuntime(runtime);
      if(!entry||entry.activatedAtMs||entry.cleanup||entry.proposal||!["chatgpt-26.1007.9446","chatgpt-26.911.7940"].includes(fingerprintId)
        ||runtime.runtimeInstanceId!==entry.preparation.runtimeInstanceId||runtime.nativeThreadId!==attempt.runtime!.nativeThreadId
        ||runtime.nativeTurnId===attempt.runtime!.nativeTurnId||preview.bindingId!==intent.historyBindingId||preview.rejectedKey!==intent.requestKey||preview.recoveryKey!==intent.requestKey
        ||teamBytesDigest(preview.expectedRaw)!==entry.historyBeforeSha256||this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json!==preview.expectedRaw
        ||!Number.isSafeInteger(started)||!Number.isSafeInteger(observed)||started<entry.preparation.startedAtMs||observed<started)reject("not_forwarded_projection_changed");
      const before=object(parseTeamJSON(preview.expectedRaw)),next=object(parseTeamJSON(preview.nextRaw));
      validateTeamNotForwardedEnvironmentDelta({before,next,requestKey:intent.requestKey,retainedReportHistory:true,
        nativeTurns:[{turnId:runtime.nativeTurnId,startedAtMs:started,endedAtMs:observed,
          rawItems:this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index").all(runtime.nativeThreadId,runtime.nativeTurnId).map(r=>String(r.raw_item))}]});
      let inputRaw:string|undefined;
      const body=object(parseTeamJSON(bodyRaw,(path,raw)=>{if(path.length===1&&path[0]==="input")inputRaw=raw;}));
      const prefix=attempt.seed.historyRaw.trim().slice(1,-1),items=next.items as string[];
      if(inputRaw!==preview.inputRaw||inputRaw!=="["+prefix+(prefix.trim()&&items.length?",":"")+items.join(",")+"]")reject("not_forwarded_projection_changed");
      const metadata=object(body.client_metadata),nested=object(parseTeamJSON(String(metadata["x-codex-turn-metadata"])));
      for(const m of [metadata,nested])if(m.thread_id!==runtime.nativeThreadId||m.session_id!==runtime.nativeThreadId||m.turn_id!==runtime.nativeTurnId||m.root_turn_id!==runtime.nativeTurnId)reject("not_forwarded_projection_changed");
      if(!Number.isSafeInteger(nested.turn_started_at_unix_ms)||Number(nested.turn_started_at_unix_ms)<started||Number(nested.turn_started_at_unix_ms)>observed)reject("not_forwarded_projection_changed");
      entry.proposal={runtime:clone(runtime),historyBeforeSha256:teamBytesDigest(preview.expectedRaw),historyAfterSha256:teamBytesDigest(preview.nextRaw),clientCanonicalDigest:teamBudgetRequestCanonicalDigest(bodyRaw)};
      this.checkSecrets(attempt);
    });
  }
  private activateUnreservedNotForwardedResume(id:string,preview:TeamBudgetHistoryPreview,snapshot:Record<string,unknown>,now:number):void {
    this.change(id,attempt=>{
      const intent=attempt.notForwardedResume!,entry=intent.unreservedPreparations?.at(-1),proposal=entry?.proposal;
      this.assertUnreservedNotForwardedStopped(id,intent.receipt);
      if(!entry||!proposal||entry.cleanup||entry.activatedAtMs)reject("not_forwarded_reconciliation_required");
      forbidCredentialKeys(snapshot);
      const active=verifyTeamTransportRecoveryGrant(snapshot,attempt,intent,"active"),prepared=object(entry.preparation.grant.grantSnapshot.transport_recovery);
      if(active.unreserved_predecessor!==true||active.activation_nonce!==prepared.activation_nonce||active.deadline!==prepared.deadline
        ||snapshot.grant_id!==entry.preparation.grant.binding.grantId||active.new_client_canonical_digest!==proposal.clientCanonicalDigest
        ||proposal.historyBeforeSha256!==teamBytesDigest(preview.expectedRaw)||proposal.historyAfterSha256!==teamBytesDigest(preview.nextRaw)
        ||this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json!==preview.expectedRaw
        ||!Number.isSafeInteger(now)||now<entry.preparation.startedAtMs||Number(snapshot.expires_at)*1000<=now)reject("not_forwarded_activation_changed");
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw,preview.bindingId,preview.expectedRaw);
      if(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json!==preview.nextRaw)reject("conflict");
      entry.activatedAtMs=now;intent.proposal=clone(proposal);intent.activatedAtMs=now;
      attempt.grant=clone(entry.preparation.grant);attempt.grant.grantSnapshot=clone(snapshot);attempt.runtime=clone(proposal.runtime);
      attempt.runtimeInstanceId=proposal.runtime.runtimeInstanceId;attempt.state="running";delete attempt.cleanup;delete attempt.stopped;
      validateRecoveryGrant(attempt);this.checkSecrets(attempt);
    });this.live.add(id);
  }
  assertNotForwardedPreparedStopped(id: string, receipt: Record<string, unknown>, predecessorGrantId: string, now = Date.now()): TeamRoleAttempt {
    const attempt = this.assertNotForwardedStopped(id, receipt, true), intent = attempt.notForwardedResume;
    const prior = intent?.preparation, cleanup = intent?.preparationCleanup;
    if (!intent || !prior || !cleanup || intent.successorPreparations?.length || intent.proposal || intent.activatedAtMs
      || prior.grant.binding.grantId !== predecessorGrantId || Number(prior.grant.grantSnapshot.expires_at) >= now / 1000
      || cleanup.state !== "complete" || cleanup.reason !== "joined" || cleanup.failed.length || cleanup.pending.length
      || cleanup.runtimeExit?.runtimeInstanceId !== prior.runtimeInstanceId || cleanup.runtimeExit.exitCode === null && !cleanup.runtimeExit.signal
      || cleanup.startedAtMs < prior.startedAtMs || !Number.isSafeInteger(now)) reject("not_forwarded_reconciliation_required");
    return attempt;
  }
  beginNotForwardedResume(id: string, receipt: Record<string, unknown>, now = Date.now()): TeamRoleAttempt {
    const original = this.assertNotForwardedStopped(id, receipt);
    const supersedes = supersedesFailedRecovery(original, receipt);
    if (original.notForwardedResume && !supersedes) return original;
    this.change(id, attempt => {
      if (canonicalJSON(attempt) !== canonicalJSON(original) || !Number.isSafeInteger(now) || now <= 0) reject("not_forwarded_changed");
      const row = this.db.prepare("SELECT binding_id,state_json FROM team_provider_history WHERE json_extract(state_json,'$.nativeThread')=?").get(attempt.runtime!.nativeThreadId)!;
      const history = object(parseTeamJSON(String(row.state_json)));
      if (supersedes) {
        (attempt.failedRecoveryHistory ??= []).push({ intent: clone(attempt.notForwardedResume!), grant: clone(attempt.grant!),
          runtime: clone(attempt.runtime!), stopped: clone(attempt.stopped!), cleanup: clone(attempt.cleanup!),
          supersededByEvidenceDigest: String(receipt.evidence_digest) });
      }
      attempt.notForwardedResume = { receipt: clone(receipt), recoveryKey: teamNotForwardedRecoveryKey(attempt, receipt), requestKey: randomUUID(),
        originalRequestKey: String(history.pending), historyBindingId: String(row.binding_id), originalHistorySha256: teamBytesDigest(String(row.state_json)),
        sourceSha256: this.budgetResumeSource(attempt).sourceSha256, createdAtMs: now };
    });
    return this.read(id)!;
  }
  startNotForwardedPreparation(id: string, runtimeInstanceId: string, grant: TeamRoleAttemptGrant, now = Date.now(), predecessorGrantId?: string): void {
    if(this.read(id)?.notForwardedResume?.activatedAtMs){this.startUnreservedNotForwardedPreparation(id,runtimeInstanceId,grant,now);return;}
    this.change(id, attempt => {
      const intent = attempt.notForwardedResume; if (!intent || intent.preparation && !predecessorGrantId || runtimeInstanceId === attempt.runtimeInstanceId) reject("not_forwarded_reconciliation_required");
      if (predecessorGrantId) this.assertNotForwardedPreparedStopped(id, intent.receipt, predecessorGrantId, now);
      else this.assertNotForwardedStopped(id, intent.receipt);
      identifier(runtimeInstanceId);
      const authority = verifyTeamTransportRecoveryGrant(grant.grantSnapshot, attempt, intent, "prepared");
      forbidCredentialKeys(grant.grantSnapshot);
      if (authority.original_request_key !== intent.originalRequestKey || authority.claim_id !== intent.receipt.claim_id
        || authority.predecessor_grant_id !== predecessorGrantId
        || grant.binding.threadGeneration !== teamTransportRecoveryGrantGeneration(attempt, authority, grant.binding.grantId)
        || grant.binding.grantId !== grant.grantSnapshot.grant_id || !Number.isSafeInteger(now) || now <= 0) reject("not_forwarded_grant_changed");
      const preparation = { runtimeInstanceId, startedAtMs: now, grant: clone(grant) };
      if (predecessorGrantId) {
        if (runtimeInstanceId === intent.preparation!.runtimeInstanceId) reject("not_forwarded_grant_changed");
        const prior = intent.preparation!, cleanup = intent.preparationCleanup!;
        const rows = this.db.prepare("SELECT turn_id,raw_item FROM team_owned_history_items WHERE thread_id=? ORDER BY turn_id,item_index").all(attempt.runtime!.nativeThreadId);
        const candidates = rows.filter(row => {
          const meta = object(parseTeamJSON(String(row.raw_item))).internal_chat_message_metadata_passthrough as Record<string, unknown> | undefined;
          return meta && typeof meta.create_time === "number" && meta.create_time * 1000 >= prior.startedAtMs && meta.create_time * 1000 <= cleanup.startedAtMs;
        });
        if (candidates.length > 1 || candidates.length && rows.filter(row => row.turn_id === candidates[0].turn_id).length !== 1) reject("not_forwarded_projection_changed");
        intent.successorPreparations = [{ predecessorGrantId, predecessorEventSequence: Number(authority.predecessor_event_sequence),
          ...(candidates.length ? { predecessorNativeTurnId: String(candidates[0].turn_id) } : {}), preparation }];
      } else intent.preparation = preparation;
    });
  }
  prepareNotForwardedProjection(id: string, runtime: TeamRoleAttemptRuntime, preview: TeamBudgetHistoryPreview,
    bodyRaw: string, fingerprintId: string, turnStartedAtMs: number, observedAtMs: number): void {
    if(this.read(id)?.notForwardedResume?.activatedAtMs){this.prepareUnreservedNotForwardedProjection(id,runtime,preview,bodyRaw,fingerprintId,turnStartedAtMs,observedAtMs);return;}
    this.change(id, attempt => {
      const intent = attempt.notForwardedResume, preparation = intent?.successorPreparations?.at(-1)?.preparation ?? intent?.preparation;
      if (!intent || !preparation || intent.proposal) reject("not_forwarded_reconciliation_required");
      this.assertNotForwardedStopped(id, intent.receipt); validateRuntime(runtime);
      if (!["chatgpt-26.1007.9446", "chatgpt-26.911.7940"].includes(fingerprintId) || runtime.runtimeInstanceId !== preparation.runtimeInstanceId
        || runtime.nativeThreadId !== attempt.runtime!.nativeThreadId || runtime.nativeTurnId === attempt.runtime!.nativeTurnId
        || preview.bindingId !== intent.historyBindingId || preview.rejectedKey !== intent.originalRequestKey || preview.recoveryKey !== intent.requestKey
        || teamBytesDigest(preview.expectedRaw) !== intent.originalHistorySha256) reject("not_forwarded_projection_runtime_changed");
      const before = object(parseTeamJSON(preview.expectedRaw)), next = object(parseTeamJSON(preview.nextRaw));
      if (this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw) reject("not_forwarded_projection_history_changed");
      const priorTurn = intent.successorPreparations?.at(-1)?.predecessorNativeTurnId;
      if (priorTurn === runtime.nativeTurnId) reject("not_forwarded_projection_previous_turn_changed");
      const nativeTurns = priorTurn ? [{ turnId: priorTurn, startedAtMs: intent.preparation!.startedAtMs, endedAtMs: intent.preparationCleanup!.startedAtMs,
        rawItems: this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index")
          .all(runtime.nativeThreadId, priorTurn).map(row => String(row.raw_item)) }] : [];
      validateTeamNotForwardedEnvironmentDelta({ before, next, requestKey: intent.requestKey,
        ...(intent.receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT ? { failedStepId: String(intent.receipt.step_id) } : {}), nativeTurns: [...nativeTurns, { turnId: runtime.nativeTurnId,
        startedAtMs: turnStartedAtMs, endedAtMs: observedAtMs,
        rawItems: this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index")
          .all(runtime.nativeThreadId, runtime.nativeTurnId).map(row => String(row.raw_item)) }] });
      let inputRaw: string | undefined;
      const body = object(parseTeamJSON(bodyRaw, (path, raw) => { if (path.length === 1 && path[0] === "input") inputRaw = raw; }));
      const prefix = attempt.seed.historyRaw.trim().slice(1, -1), items = next.items as string[];
      if (inputRaw !== preview.inputRaw || inputRaw !== "[" + prefix + (prefix.trim() && items.length ? "," : "") + items.join(",") + "]") reject("not_forwarded_projection_input_changed");
      const metadata = object(body.client_metadata), nested = object(parseTeamJSON(String(metadata["x-codex-turn-metadata"])));
      for (const value of [metadata, nested]) if (value.thread_id !== runtime.nativeThreadId || value.session_id !== runtime.nativeThreadId
        || value.turn_id !== runtime.nativeTurnId || value.root_turn_id !== runtime.nativeTurnId) reject("not_forwarded_projection_metadata_changed");
      if (!Number.isSafeInteger(turnStartedAtMs) || !Number.isSafeInteger(observedAtMs) || !Number.isSafeInteger(nested.turn_started_at_unix_ms)
        || turnStartedAtMs < preparation.startedAtMs || Number(nested.turn_started_at_unix_ms) < turnStartedAtMs
        || Number(nested.turn_started_at_unix_ms) > observedAtMs) reject("not_forwarded_projection_clock_changed");
      intent.proposal = { runtime: clone(runtime), historyBeforeSha256: teamBytesDigest(preview.expectedRaw),
        historyAfterSha256: teamBytesDigest(preview.nextRaw), clientCanonicalDigest: teamBudgetRequestCanonicalDigest(bodyRaw) };
    });
  }
  activateNotForwardedResume(id: string, preview: TeamBudgetHistoryPreview, activeGrant: Record<string, unknown>, now = Date.now()): void {
    if(this.read(id)?.notForwardedResume?.activatedAtMs){this.activateUnreservedNotForwardedResume(id,preview,activeGrant,now);return;}
    this.change(id, attempt => {
      const intent = attempt.notForwardedResume, proposal = intent?.proposal, prepared = intent?.successorPreparations?.at(-1)?.preparation ?? intent?.preparation;
      if (!intent || !proposal || !prepared || intent.activatedAtMs) reject("not_forwarded_reconciliation_required");
      this.assertNotForwardedStopped(id, intent.receipt);
      const active = verifyTeamTransportRecoveryGrant(activeGrant, attempt, intent, "active"), prior = object(prepared.grant.grantSnapshot.transport_recovery);
      forbidCredentialKeys(activeGrant);
      if (active.new_client_canonical_digest !== proposal.clientCanonicalDigest || active.activation_nonce !== prior.activation_nonce
        || active.id !== prior.id || active.deadline !== prior.deadline || activeGrant.grant_id !== prepared.grant.binding.grantId
        || Number(activeGrant.expires_at) * 1000 <= now || !Number.isSafeInteger(now)
        || proposal.historyBeforeSha256 !== teamBytesDigest(preview.expectedRaw) || proposal.historyAfterSha256 !== teamBytesDigest(preview.nextRaw)
        || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw)
        reject("not_forwarded_activation_changed");
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw, preview.bindingId, preview.expectedRaw);
      intent.previous = { runtime: clone(attempt.runtime!), stopped: clone(attempt.stopped!), cleanup: clone(attempt.cleanup!), grant: clone(attempt.grant!) };
      intent.activatedAtMs = now;
      attempt.grant = clone(prepared.grant); attempt.grant.grantSnapshot = clone(activeGrant);
      attempt.runtime = clone(proposal.runtime); attempt.runtimeInstanceId = proposal.runtime.runtimeInstanceId; attempt.state = "running";
      delete attempt.stopped; delete attempt.cleanup;
      validateRecoveryGrant(attempt);
    });
    this.live.add(id);
  }
  recordNotForwardedPreparationCleanup(id: string, fact: TeamRoleCleanupFact): void {
    this.change(id, attempt => {
      const intent = attempt.notForwardedResume;
      const unreserved=intent?.unreservedPreparations?.at(-1);
      if(unreserved&&!unreserved.activatedAtMs){
        if(unreserved.cleanup||fact.schema!=="team-role-cleanup/v1"||fact.runtimeExit?.runtimeInstanceId!==unreserved.preparation.runtimeInstanceId
          ||fact.deadlineAtMs-fact.startedAtMs!==TEAM_ROLE_CLEANUP_MS)reject("not_forwarded_cleanup_invalid");
        unreserved.cleanup=clone(fact);return;
      }
      const successor = intent?.successorPreparations?.at(-1), preparation = successor?.preparation ?? intent?.preparation;
      if (!intent || !preparation || intent.activatedAtMs || (successor ? successor.cleanup : intent.preparationCleanup) || fact.schema !== "team-role-cleanup/v1"
        || fact.runtimeExit?.runtimeInstanceId !== preparation.runtimeInstanceId
        || fact.deadlineAtMs - fact.startedAtMs !== TEAM_ROLE_CLEANUP_MS) reject("not_forwarded_cleanup_invalid");
      if (successor) successor.cleanup = clone(fact); else intent.preparationCleanup = clone(fact);
    });
  }
  recordNotForwardedLocalRejection(id: string, runtimeInstanceId: string, fact: TeamOwnedProviderRejection): void {
    this.change(id, attempt => {
      const intent = attempt.notForwardedResume, successor = intent?.successorPreparations?.at(-1), preparation = successor?.preparation ?? intent?.preparation;
      const unreserved=intent?.unreservedPreparations?.at(-1);
      if(unreserved){
        if(unreserved.preparation.runtimeInstanceId!==runtimeInstanceId||unreserved.cleanup||unreserved.preparation.localRejection
          ||!validTeamOwnedProviderRejection(fact)||fact.observedAtMs<unreserved.preparation.startedAtMs
          ||unreserved.activatedAtMs&&(attempt.cleanup||attempt.runtimeInstanceId!==runtimeInstanceId))reject("not_forwarded_diagnostic_invalid");
        unreserved.preparation.localRejection=clone(fact);return;
      }
      const afterActivation = !!intent?.activatedAtMs;
      if (!preparation || preparation.runtimeInstanceId !== runtimeInstanceId || (successor ? successor.cleanup : intent?.preparationCleanup)
        || afterActivation && (attempt.runtime?.runtimeInstanceId !== runtimeInstanceId
          || (fact.forwardInvoked ? !["forward", "response", "response_authority", "response_tool_serialization", "validate_response", "commit_response", "reply"].includes(fact.phase) : fact.phase !== "before_forward")
          || fact.observedAtMs < intent!.activatedAtMs! || attempt.cleanup !== undefined)
        || preparation.localRejection || !validTeamOwnedProviderRejection(fact) || fact.observedAtMs < preparation.startedAtMs)
        reject("not_forwarded_diagnostic_invalid");
      preparation.localRejection = clone(fact);
    });
  }
  assertCompletedResponseStopped(id: string, descriptor: TeamCompletedResponseDescriptor, saved?: TeamOrdinaryCompletedResponse, reconciled?: TeamOrdinaryCompletedResponse): TeamRoleAttempt {
    teamCompletedResponseDescriptor(descriptor);
    const attempt = this.read(id), resume = attempt?.notForwardedResume;
    const selected = attempt && teamCompletedResponseDelivery(attempt, descriptor);
    const ordinary = saved ?? selected?.ordinary;
    const recovered = reconciled ?? selected?.reconciled;
    if (ordinary && recovered || reconciled && selected && canonicalJSON(reconciled) !== canonicalJSON(selected.reconciled)) reject("completed_response_changed");
    if (saved && selected && canonicalJSON(saved) !== canonicalJSON(selected.ordinary)) reject("completed_response_changed");
    if (!attempt || attempt.state !== "unknown" || (ordinary ? !!resume || !!attempt.deliveredRejectionResume : !resume?.activatedAtMs) || !attempt.grant || !attempt.runtime || !attempt.stopped
      || selected?.preparation || attempt.terminal || attempt.report || attempt.reviews?.length || attempt.formatRejections?.length
      || attempt.runtimeInstanceId !== attempt.runtime.runtimeInstanceId || attempt.stopped.runtimeInstanceId !== attempt.runtime.runtimeInstanceId
      || attempt.stopped.nativeThreadId !== attempt.runtime.nativeThreadId || attempt.stopped.exitCode === null && !attempt.stopped.signal
      || attempt.cleanup?.state !== "complete" || attempt.cleanup.reason !== "joined" || attempt.cleanup.pending.length || attempt.cleanup.failed.length
      || descriptor.source_grant_id !== attempt.grant.binding.grantId) reject("completed_response_unverified");
    if (!ordinary && descriptor.request_key !== resume!.requestKey) {
      const delivered = attempt.deliveredRejectionResume, preparation = teamDeliveredRejectionPreparation(attempt).preparation;
      if (!attempt.completedResponseDelivery?.replyIntentAtMs || !delivered?.activatedAtMs || !delivered.sendIntentAtMs
        || descriptor.request_key !== delivered.requestKey || delivered.historyBindingId !== resume!.historyBindingId
        || canonicalJSON(delivered.proposal?.runtime) !== canonicalJSON(attempt.runtime)
        || preparation?.grant.binding.grantId !== descriptor.source_grant_id
        || !preparation.localRejection?.forwardInvoked || preparation.localRejection.phase !== "validate_response"
        || preparation.localRejection.observedAtMs < delivered.sendIntentAtMs) reject("completed_response_unverified");
    }
    validateRecoveryGrant(attempt);
    if (ordinary || recovered) verifyTeamOrdinaryCompletedResponse(attempt, descriptor, (ordinary ?? recovered)!);
    const { nativeThreadId: _thread, ...stop } = attempt.stopped;
    if (canonicalJSON(stop) !== canonicalJSON(attempt.cleanup.runtimeExit)) reject("completed_response_unverified");
    const bindingId = ordinary ? teamOrdinaryCompletedResponseHistoryBinding(attempt) : resume!.historyBindingId;
    const historyRaw = this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(bindingId)?.state_json;
    const history = object(parseTeamJSON(String(historyRaw)));
    if (history.pending !== descriptor.request_key || (ordinary || recovered ? history.pendingStepId !== undefined && history.pendingStepId !== descriptor.step_id : history.pendingStepId !== descriptor.step_id) || history.terminal
      || history.nativeThread !== attempt.runtime.nativeThreadId) reject("completed_response_unverified");
    const transport = recovered ? this.reconciledContinuationTransport(bindingId, descriptor, recovered, selected?.originalTransportSha256) : ordinary ? this.ordinaryCompletedResponseTransport(bindingId, descriptor, ordinary, selected?.originalTransportSha256) : this.completedResponseTransport(bindingId, descriptor);
    const allowed = new Set(ordinary ? [] : attempt.grant.binding.allowedTools.map(name => "team_" + name));
    if (teamBytesDigest(validateTeamModelSSE(transport.body, allowed)) !== descriptor.delivery_sse_sha256) reject("completed_response_unverified");
    if ((ordinary || recovered) && teamBytesDigest(canonicalJSON(parseTeamJSON(completedTeamModelResponse(transport.body).responseRaw))) !== descriptor.response_digest)
      reject("completed_response_changed");
    const nativeItems = this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index")
      .all(attempt.runtime.nativeThreadId, attempt.runtime.nativeTurnId);
    if (ordinary || recovered) {
      // A first ordinary turn already saved its developer/user input. Only the
      // exact pre-send shadows are admissible; no output or extra item is safe.
      if (!Array.isArray(history.shadows) || nativeItems.length > history.shadows.length) reject("completed_response_native_delivery_unknown");
      const offset = (history.shadows as unknown[]).length - nativeItems.length;
      nativeItems.forEach((row, index) => {
        const { internal_chat_message_metadata_passthrough: _metadata, ...item } = object(parseTeamJSON(String(row.raw_item)));
        if (item.type !== "message" || !["user", "developer"].includes(String(item.role))
          || teamBytesDigest(JSON.stringify(item)) !== (history.shadows as unknown[])[offset + index]) reject("completed_response_native_delivery_unknown");
      });
    } else if (nativeItems.length) reject("completed_response_native_delivery_unknown");
    for (const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
      "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1", "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if (this.db.prepare(sql).get()) reject("completed_response_unresolved_facts");
    return attempt;
  }
  private completedResponseTransport(bindingId: string, descriptor: TeamCompletedResponseDescriptor): { body: string; status: number; complete: boolean; stepId: string; requestKey: string } {
    const row = this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(bindingId, descriptor.request_key);
    const fact = object(parseTeamJSON(String(row?.observation_json)));
    if (fact.status !== 200 || fact.complete !== true || fact.stepId !== descriptor.step_id || fact.requestKey !== descriptor.request_key
      || typeof fact.body !== "string" || teamBytesDigest(fact.body) !== descriptor.transport_sha256) reject("completed_response_changed");
    return fact as { body: string; status: number; complete: boolean; stepId: string; requestKey: string };
  }
  private ordinaryCompletedResponseTransport(bindingId: string, descriptor: TeamCompletedResponseDescriptor,
    saved: TeamOrdinaryCompletedResponse, expectedOriginal?: string): { body: string; originalSha256: string } {
    const raw = this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(bindingId, descriptor.request_key)?.observation_json;
    const fact = object(parseTeamJSON(String(raw))), originalSha256 = teamBytesDigest(String(raw));
    if (fact.requestKey !== descriptor.request_key || fact.status !== 502 || fact.complete !== true || fact.stepId !== null
      || typeof fact.body !== "string" || expectedOriginal !== undefined && expectedOriginal !== originalSha256
      || teamBytesDigest(saved.transportBody) !== descriptor.transport_sha256) reject("completed_response_changed");
    return { body: saved.transportBody, originalSha256 };
  }
  private reconciledContinuationTransport(bindingId: string, descriptor: TeamCompletedResponseDescriptor,
    saved: TeamOrdinaryCompletedResponse, expectedOriginal?: string): { body: string; originalSha256: string } {
    const row = this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(bindingId, descriptor.request_key);
    // A connection abort before response headers left no transport observation.
    // Preserve that absence; do not overwrite it with an invented HTTP success.
    if (row) reject("completed_response_changed");
    const originalSha256 = teamBytesDigest(canonicalJSON({ bindingId, requestKey: descriptor.request_key, observationAbsent: true }));
    if (expectedOriginal !== undefined && expectedOriginal !== originalSha256 || teamBytesDigest(saved.transportBody) !== descriptor.transport_sha256) reject("completed_response_changed");
    return { body: saved.transportBody, originalSha256 };
  }
  private deliveryTransport(intent: TeamCompletedResponseDelivery): { body: string } {
    return intent.reconciled ? this.reconciledContinuationTransport(intent.historyBindingId, intent.descriptor, intent.reconciled, intent.originalTransportSha256) : intent.ordinary ? this.ordinaryCompletedResponseTransport(intent.historyBindingId, intent.descriptor, intent.ordinary, intent.originalTransportSha256)
      : this.completedResponseTransport(intent.historyBindingId, intent.descriptor);
  }
  beginCompletedResponseDelivery(id: string, descriptor: TeamCompletedResponseDescriptor, now = Date.now(), saved?: TeamOrdinaryCompletedResponse, reconciled?: TeamOrdinaryCompletedResponse): TeamRoleAttempt {
    const original = this.assertCompletedResponseStopped(id, descriptor, saved, reconciled);
    if (teamCompletedResponseDelivery(original, descriptor)) return original;
    this.change(id, attempt => {
      if (canonicalJSON(attempt) !== canonicalJSON(original) || !Number.isSafeInteger(now) || now <= 0) reject("completed_response_changed");
      const bindingId = saved ? teamOrdinaryCompletedResponseHistoryBinding(attempt) : attempt.notForwardedResume!.historyBindingId;
      const history = String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(bindingId)!.state_json);
      const intent = { descriptor: clone(descriptor), createdAtMs: now, historyBindingId: bindingId, sourceHistorySha256: teamBytesDigest(history),
        ...(reconciled ? { reconciled: clone(reconciled), originalTransportSha256: this.reconciledContinuationTransport(bindingId, descriptor, reconciled).originalSha256 } : {}),
        ...(saved ? { ordinary: clone(saved), originalTransportSha256: this.ordinaryCompletedResponseTransport(bindingId, descriptor, saved).originalSha256 } : {}),
        previous: { runtime: clone(attempt.runtime!), stopped: clone(attempt.stopped!), cleanup: clone(attempt.cleanup!), grant: clone(attempt.grant!) } };
      if (attempt.completedResponseDelivery) (attempt.completedResponseDeliverySuccessors ??= []).push(intent);
      else attempt.completedResponseDelivery = intent;
    });
    return this.read(id)!;
  }
  startCompletedResponsePreparation(id: string, runtimeInstanceId: string, grant: TeamRoleAttemptGrant, now = Date.now()): void {
    this.change(id, attempt => {
      const authorityDescriptor = teamCompletedResponseDescriptor(object(grant.grantSnapshot.transport_recovery).completed_response);
      const intent = teamCompletedResponseDelivery(attempt, authorityDescriptor); if (!intent) reject("completed_response_unverified");
      this.assertCompletedResponseStopped(id, intent.descriptor); identifier(runtimeInstanceId);
      const authority = verifyTeamCompletedResponseGrant(grant.grantSnapshot, attempt, "prepared");
      forbidCredentialKeys(grant.grantSnapshot);
      if (runtimeInstanceId === attempt.runtimeInstanceId || !Number.isSafeInteger(now) || now <= 0
        || grant.binding.grantId !== grant.grantSnapshot.grant_id
        || grant.binding.threadGeneration !== teamTransportRecoveryGrantGeneration(attempt, authority, grant.binding.grantId)) reject("completed_response_grant_changed");
      intent.preparation = { runtimeInstanceId, startedAtMs: now, grant: clone(grant) };
    });
  }
  prepareCompletedResponseProjection(id: string, runtime: TeamRoleAttemptRuntime, preview: TeamResponseDeliveryPreview,
    bodyRaw: string, fingerprintId: string, startedAtMs: number, observedAtMs: number, descriptor?: TeamCompletedResponseDescriptor): void {
    this.change(id, attempt => {
      const intent = teamCompletedResponseDelivery(attempt, descriptor), prepared = intent?.preparation;
      if (!intent || !prepared || intent.proposal || intent.activatedAtMs || intent.preparationCleanup) reject("completed_response_reconciliation_required");
      validateRuntime(runtime);
      if (fingerprintId !== "chatgpt-26.1007.9446" || runtime.runtimeInstanceId !== prepared.runtimeInstanceId
        || runtime.nativeThreadId !== intent.previous.runtime.nativeThreadId || runtime.nativeTurnId === intent.previous.runtime.nativeTurnId
        || preview.bindingId !== intent.historyBindingId || preview.requestKey !== intent.descriptor.request_key || preview.modelStepId !== intent.descriptor.step_id
        || teamBytesDigest(preview.expectedRaw) !== intent.sourceHistorySha256
        || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw)
        reject("completed_response_projection_changed");
      const before = object(parseTeamJSON(preview.expectedRaw)), next = object(parseTeamJSON(preview.nextRaw));
      // This is a new, explicitly reconciled projection, never a rewrite of the failed history fact.
      if ((intent.ordinary || intent.reconciled) && before.pendingStepId === undefined) before.pendingStepId = intent.descriptor.step_id;
      validateTeamNotForwardedEnvironmentDelta({ before, next, requestKey: intent.descriptor.request_key, nativeTurns: [{ turnId: runtime.nativeTurnId, startedAtMs, endedAtMs: observedAtMs,
        rawItems: this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index")
          .all(runtime.nativeThreadId, runtime.nativeTurnId).map(row => String(row.raw_item)) }] });
      let inputRaw: string | undefined;
      const body = object(parseTeamJSON(bodyRaw, (path, raw) => { if (path.length === 1 && path[0] === "input") inputRaw = raw; }));
      const prefix = attempt.seed.historyRaw.trim().slice(1, -1), items = next.items as string[];
      if (inputRaw !== preview.inputRaw || inputRaw !== "[" + prefix + (prefix.trim() && items.length ? "," : "") + items.join(",") + "]") reject("completed_response_projection_changed");
      const metadata = object(body.client_metadata), nested = object(parseTeamJSON(String(metadata["x-codex-turn-metadata"])));
      for (const value of [metadata, nested]) if (value.thread_id !== runtime.nativeThreadId || value.session_id !== runtime.nativeThreadId
        || value.turn_id !== runtime.nativeTurnId || value.root_turn_id !== runtime.nativeTurnId) reject("completed_response_projection_changed");
      if (!Number.isSafeInteger(startedAtMs) || !Number.isSafeInteger(observedAtMs) || startedAtMs < prepared.startedAtMs
        || !Number.isSafeInteger(nested.turn_started_at_unix_ms) || Number(nested.turn_started_at_unix_ms) < startedAtMs
        || Number(nested.turn_started_at_unix_ms) > observedAtMs) reject("completed_response_projection_changed");
      const proposal = { runtime: clone(runtime), historyBeforeSha256: teamBytesDigest(preview.expectedRaw), historyAfterSha256: teamBytesDigest(preview.nextRaw),
        inputDigest: teamBytesDigest(canonicalJSON(parseTeamJSON(inputRaw!))) };
      intent.proposal = { ...proposal, digest: teamCompletedResponseProposalDigest(attempt.id, intent.descriptor, proposal) };
    });
  }
  activateCompletedResponseDelivery(id: string, preview: TeamResponseDeliveryPreview, grant: Record<string, unknown>, now = Date.now()): void {
    this.change(id, attempt => {
      const descriptor = teamCompletedResponseDescriptor(object(grant.transport_recovery).completed_response);
      const intent = teamCompletedResponseDelivery(attempt, descriptor), proposal = intent?.proposal, prepared = intent?.preparation;
      if (!intent || !proposal || !prepared || intent.activatedAtMs || intent.preparationCleanup) reject("completed_response_reconciliation_required");
      const authority = verifyTeamCompletedResponseGrant(grant, attempt, "active"), prior = object(prepared.grant.grantSnapshot.transport_recovery);
      forbidCredentialKeys(grant);
      if (grant.grant_id !== prepared.grant.binding.grantId || authority.activation_nonce !== prior.activation_nonce || authority.deadline !== prior.deadline
        || Number(grant.expires_at) * 1000 <= now || !Number.isSafeInteger(now)
        || proposal.historyBeforeSha256 !== teamBytesDigest(preview.expectedRaw) || proposal.historyAfterSha256 !== teamBytesDigest(preview.nextRaw)
        || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw)
        reject("completed_response_activation_changed");
      this.deliveryTransport(intent);
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw, preview.bindingId, preview.expectedRaw);
      intent.activatedAtMs = now; attempt.grant = clone(prepared.grant); attempt.grant.grantSnapshot = clone(grant);
      attempt.runtime = clone(proposal.runtime); attempt.runtimeInstanceId = proposal.runtime.runtimeInstanceId; attempt.state = "running";
      delete attempt.stopped; delete attempt.cleanup; validateRecoveryGrant(attempt);
    });
    this.live.add(id);
  }
  takeCompletedResponseDelivery(id: string, runtime: TeamRoleAttemptRuntime, now = Date.now()): string {
    let raw = "";
    this.change(id, attempt => {
      const descriptor = teamCompletedResponseDescriptor(object(attempt.grant?.grantSnapshot.transport_recovery).completed_response);
      const intent = teamCompletedResponseDelivery(attempt, descriptor);
      if (!intent?.activatedAtMs || intent.replyIntentAtMs || attempt.state !== "running" || attempt.cleanup
        || canonicalJSON(attempt.runtime) !== canonicalJSON(runtime) || canonicalJSON(intent.proposal?.runtime) !== canonicalJSON(runtime)
        || !Number.isSafeInteger(now) || now < intent.activatedAtMs) reject("completed_response_delivery_unknown");
      const history = object(parseTeamJSON(String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json)));
      if (history.pending !== intent.descriptor.request_key || history.pendingStepId !== intent.descriptor.step_id || history.terminal) reject("completed_response_delivery_unknown");
      verifyTeamCompletedResponseGrant(attempt.grant!.grantSnapshot, attempt, "active");
      if (Number(attempt.grant!.grantSnapshot.expires_at) * 1000 <= now) reject("completed_response_delivery_expired");
      raw = this.deliveryTransport(intent).body;
      intent.replyIntentAtMs = now;
    });
    return raw;
  }
  recordOrdinaryCompletedResponseObservation(id: string, observation: { requestKey: string; stepId: string | null; status: number; body: string; complete: boolean }): void {
    this.change(id, attempt => {
      const intent = attempt.completedResponseDelivery;
      if ((!intent?.ordinary && !intent?.reconciled) || !intent.replyIntentAtMs || observation.status !== 200 || observation.complete !== true
        || observation.requestKey !== intent.descriptor.request_key || observation.stepId !== intent.descriptor.step_id
        || teamBytesDigest(observation.body) !== intent.descriptor.transport_sha256) reject("completed_response_changed");
      this.deliveryTransport(intent);
      const sha = teamBytesDigest(canonicalJSON(observation));
      if (intent.recoveredObservationSha256 && intent.recoveredObservationSha256 !== sha) reject("completed_response_changed");
      intent.recoveredObservationSha256 = sha;
    });
  }
  recordCompletedResponsePreparationCleanup(id: string, fact: TeamRoleCleanupFact, descriptor?: TeamCompletedResponseDescriptor): void {
    this.change(id, attempt => {
      const intent = teamCompletedResponseDelivery(attempt, descriptor);
      if (!intent?.preparation || intent.activatedAtMs || intent.preparationCleanup || fact.schema !== "team-role-cleanup/v1"
        || fact.runtimeExit?.runtimeInstanceId !== intent.preparation.runtimeInstanceId || fact.deadlineAtMs - fact.startedAtMs !== TEAM_ROLE_CLEANUP_MS)
        reject("completed_response_cleanup_invalid");
      intent.preparationCleanup = clone(fact);
    });
  }
  recordCompletedResponseLocalRejection(id: string, runtimeInstanceId: string, fact: TeamOwnedProviderRejection, descriptor?: TeamCompletedResponseDescriptor): void {
    this.change(id, attempt => {
      const intent = teamCompletedResponseDelivery(attempt, descriptor), prepared = intent?.preparation;
      if(intent?.activeReentry?.runtimeInstanceId===runtimeInstanceId){
        const entry=intent.activeReentry;
        if(entry.localRejection||!validTeamOwnedProviderRejection(fact)||fact.observedAtMs<entry.startedAtMs)reject("completed_response_diagnostic_invalid");
        entry.localRejection=clone(fact);return;
      }
      if (!intent || !prepared || prepared.runtimeInstanceId !== runtimeInstanceId || prepared.localRejection
        || intent.preparationCleanup || intent.activatedAtMs && attempt.cleanup || !validTeamOwnedProviderRejection(fact)
        || fact.observedAtMs < prepared.startedAtMs || intent.activatedAtMs && fact.observedAtMs < intent.activatedAtMs)
        reject("completed_response_diagnostic_invalid");
      prepared.localRejection = clone(fact);
    });
  }
  assertActiveCompletedResponseStopped(id:string,descriptor:TeamCompletedResponseDescriptor,now=Date.now()):TeamRoleAttempt{
    const attempt=this.read(id),intent=attempt&&teamCompletedResponseDelivery(attempt,descriptor),fact=intent?.activeReentry?.localRejection??intent?.preparation?.localRejection;
    const unreserved=!!attempt?.budgetWait;
    if(unreserved)this.assertBudgetStopped(attempt!);
    if(!attempt||!intent?.activatedAtMs||!intent.replyIntentAtMs||intent.ordinary||!attempt.runtime||!attempt.grant||!attempt.stopped
      ||attempt.state!=="unknown"||attempt.terminal||attempt.report
      ||("pendingRequestKey" in attempt && attempt.pendingRequestKey)||("pendingStepId" in attempt && attempt.pendingStepId)
      ||attempt.runtimeInstanceId!==attempt.runtime.runtimeInstanceId||attempt.stopped.runtimeInstanceId!==attempt.runtimeInstanceId
      ||attempt.stopped.nativeThreadId!==attempt.runtime.nativeThreadId||attempt.stopped.exitCode===null&&!attempt.stopped.signal
      ||attempt.cleanup?.state!=="complete"||attempt.cleanup.reason!=="joined"||attempt.cleanup.failed.length||attempt.cleanup.pending.length
      ||!unreserved&&(!fact||!validTeamOwnedProviderRejection(fact)||fact.phase!=="prepare"||fact.forwardInvoked
      ||fact.observedAtMs<intent.replyIntentAtMs||fact.observedAtMs>attempt.stopped.observedAtMs)
      )reject("completed_response_active_resume_unverified");
    const {nativeThreadId:_thread,...exit}=attempt.stopped;
    if(canonicalJSON(exit)!==canonicalJSON(attempt.cleanup.runtimeExit))reject("completed_response_active_resume_unverified");
    verifyTeamCompletedResponseGrant(attempt.grant.grantSnapshot,attempt,"active");
    const h=object(parseTeamJSON(String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json)));
    if((unreserved?h.pending!==attempt.budgetWait!.requestKey||!!h.pendingStepId:h.pending!==null||h.pendingStepId!==descriptor.step_id)||h.terminal!==false||h.nativeThread!==attempt.runtime.nativeThreadId)reject("completed_response_active_resume_unverified");
    for(const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1","SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1","SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if(this.db.prepare(sql).get())reject("completed_response_unresolved_facts");
    return attempt;
  }
  startActiveCompletedResponseResume(id:string,descriptor:TeamCompletedResponseDescriptor,runtimeInstanceId:string,now=Date.now(),renewed?:NonNullable<TeamRoleAttempt["grant"]>):void{
    const original=this.assertActiveCompletedResponseStopped(id,descriptor,now);identifier(runtimeInstanceId);
    if(original.budgetWait){
      const proof=object(renewed?.grantSnapshot.unreserved_request),saved=this.readBudgetRequest(id);
      if(!saved||proof.request_key!==original.budgetWait.requestKey||proof.client_canonical_digest!==saved.evidence.clientCanonicalDigest||proof.previous_grant_id!==original.grant!.binding.grantId)reject("completed_response_active_resume_unverified");
    }
    if(!renewed&&Number(original.grant!.grantSnapshot.expires_at)*1000<=now)reject("completed_response_active_resume_unverified");
    if(runtimeInstanceId===original.runtimeInstanceId)reject("runtime_changed");
    this.change(id,attempt=>{
      if(canonicalJSON(attempt)!==canonicalJSON(original))reject("runtime_changed");
      const intent=teamCompletedResponseDelivery(attempt,descriptor)!;
      if(intent.activeReentry)(intent.activeReentryHistory??=[]).push(clone(intent.activeReentry));
      if(renewed){
        verifyTeamCompletedResponseGrant(renewed.grantSnapshot,attempt,"active");
        const authority=renewed.grantSnapshot.transport_recovery as Record<string,unknown>;
        if(renewed.binding.grantId===attempt.grant!.binding.grantId||authority.predecessor_grant_id!==attempt.grant!.binding.grantId
          ||authority.predecessor_deadline!==attempt.grant!.grantSnapshot.expires_at||Number(renewed.grantSnapshot.expires_at)*1000<=now)reject("completed_response_active_resume_unverified");
      }
      intent.activeReentry={previous:{runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!),grant:clone(attempt.grant!),...(attempt.budgetWait?{budgetWait:clone(attempt.budgetWait)}:{})},runtimeInstanceId,startedAtMs:now};
      delete attempt.budgetWait;
      if(renewed)attempt.grant=clone(renewed);
      attempt.runtimeInstanceId=runtimeInstanceId;attempt.state="start-intent";delete attempt.stopped;delete attempt.cleanup;
    });this.live.add(id);
  }
  prepareCompletedToolsUnreservedRequest(id:string,descriptor:TeamCompletedResponseDescriptor,preview:TeamBudgetHistoryPreview,bodyRaw:string,turnId:string,startedAtMs:number,now=Date.now()):void{
    this.change(id,attempt=>{
      const intent=teamCompletedResponseDelivery(attempt,descriptor),current=intent?.activeReentry,old=current?.previous.budgetWait;
      const proof=object(attempt.grant?.grantSnapshot.unreserved_request);
      if(!current||!old||!attempt.runtime||attempt.runtimeInstanceId!==current.runtimeInstanceId||preview.bindingId!==old.historyBindingId
        ||preview.recoveryKey!==old.requestKey||proof.request_key!==old.requestKey||teamBudgetRequestCanonicalDigest(bodyRaw)!==proof.client_canonical_digest
        ||this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json!==preview.expectedRaw)reject("completed_response_active_resume_unverified");
      const before=object(parseTeamJSON(preview.expectedRaw)),next=object(parseTeamJSON(preview.nextRaw));
      validateRetainedSuccessorNativeProjection({before,next,requestKey:old.requestKey,turnId,startedAtMs,endedAtMs:now,
        rawItems:this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index").all(attempt.runtime.nativeThreadId,turnId).map(r=>String(r.raw_item))});
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw,preview.bindingId,preview.expectedRaw);
    });
  }
  assertDeliveredRejectionStopped(id:string,completed:TeamCompletedResponseDescriptor,descriptor:TeamDeliveredRejectionDescriptor,predecessor?:TeamDeliveredRejectionPreparedPredecessor,now=Date.now()):TeamRoleAttempt{
    teamCompletedResponseDescriptor(completed);teamDeliveredRejectionDescriptor(descriptor);
    const attempt=this.read(id),delivery=attempt?.completedResponseDelivery;
    if(!attempt||!delivery?.activatedAtMs||!delivery.replyIntentAtMs||!delivery.proposal||!attempt.runtime||!attempt.grant||!attempt.stopped
      ||attempt.state!=="unknown"||attempt.terminal||attempt.report||attempt.reviews?.length||attempt.formatRejections?.length
      ||attempt.reportRejections?.length||attempt.budgetWait||attempt.deliveredRejectionResume?.preparation&&!predecessor
      ||canonicalJSON(delivery.descriptor)!==canonicalJSON(completed)||canonicalJSON(attempt.runtime)!==canonicalJSON(delivery.proposal.runtime)
      ||descriptor.delivery_turn_id!==attempt.runtime.nativeTurnId||descriptor.delivery_proposal_digest!==delivery.proposal.digest||descriptor.delivery_input_digest!==delivery.proposal.inputDigest
      ||attempt.runtimeInstanceId!==attempt.runtime.runtimeInstanceId||attempt.stopped.runtimeInstanceId!==attempt.runtimeInstanceId
      ||attempt.stopped.nativeThreadId!==attempt.runtime.nativeThreadId||attempt.stopped.exitCode===null&&!attempt.stopped.signal
      ||attempt.cleanup?.state!=="complete"||attempt.cleanup.reason!=="joined"||attempt.cleanup.failed.length||attempt.cleanup.pending.length)reject("delivered_rejection_unverified");
    validateRecoveryGrant(attempt);
    const{nativeThreadId:_thread,...exit}=attempt.stopped;
    if(canonicalJSON(exit)!==canonicalJSON(attempt.cleanup.runtimeExit))reject("delivered_rejection_unverified");
    const raw=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(delivery.historyBindingId)?.state_json),history=object(parseTeamJSON(raw));
    if(history.pending!==null||history.pendingStepId!==completed.step_id||history.terminal!==false||history.nativeThread!==attempt.runtime.nativeThreadId||!Array.isArray(history.items))reject("delivered_rejection_history_unverified");
    const calls=history.items.map((v:unknown)=>object(parseTeamJSON(String(v)))).filter((v:Record<string,unknown>)=>v.type==="function_call"&&v.call_id===descriptor.tool_call_id);
    if(calls.length!==1||calls[0].name!==descriptor.tool_name||typeof calls[0].arguments!=="string"||teamBytesDigest(calls[0].arguments)!==descriptor.arguments_sha256)reject("delivered_rejection_call_changed");
    const policy=new TeamTaskFilePolicy(object(parseTeamJSON(attempt.seed.bundleRaw)),attempt.grant.grantSnapshot as any,attempt.scope.workspaceEpoch,attempt.seed.runVersion);
    let rejected=false;try{policy.select(parseTeamJSON(calls[0].arguments));}catch(error){if(error instanceof TeamTaskFilePolicyDigestRejected)rejected=true;else throw error;}
    if(!rejected)reject("delivered_rejection_not_denied");
    const key=teamBytesDigest(canonicalJSON([attempt.seed.runId,attempt.seed.taskId,attempt.runtime.nativeThreadId,attempt.runtime.nativeTurnId,descriptor.tool_call_id]));
    if(this.db.prepare("SELECT 1 FROM team_operations WHERE operation_id=?").get(key))reject("delivered_rejection_operation_exists");
    for(const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1","SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1","SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if(this.db.prepare(sql).get())reject("delivered_rejection_unresolved_facts");
    if(attempt.deliveredRejectionResume&&(canonicalJSON(attempt.deliveredRejectionResume.descriptor)!==canonicalJSON(descriptor)||attempt.deliveredRejectionResume.sourceHistorySha256!==teamBytesDigest(raw)))reject("delivered_rejection_changed");
    if(predecessor){
      teamDeliveredRejectionPreparedPredecessor(predecessor);const intent=attempt.deliveredRejectionResume,current=teamDeliveredRejectionPreparation(attempt),prepared=current.preparation,cleanup=current.cleanup;
      const authority=prepared&&teamTransportRecoveryAuthority(prepared.grant.grantSnapshot.transport_recovery),failure=prepared?.localRejection;
      if(!intent||intent.proposal||intent.activatedAtMs||intent.sendIntentAtMs||!prepared||!authority||authority.state!=="prepared"
        ||prepared.grant.binding.grantId!==predecessor.grant_id||prepared.grant.grantSnapshot.grant_id!==predecessor.grant_id||authority.deadline!==predecessor.deadline
        ||!Number.isSafeInteger(now)||now<predecessor.deadline*1000||!failure||failure.phase!=="before_forward"||failure.forwardInvoked!==false
        ||failure.reason!=="team_delivered_rejection_projection_changed"||!validTeamOwnedProviderRejection(failure)||failure.observedAtMs<prepared.startedAtMs
        ||cleanup?.state!=="complete"||cleanup.reason!=="joined"||cleanup.failed.length||cleanup.pending.length
        ||cleanup.runtimeExit?.runtimeInstanceId!==prepared.runtimeInstanceId||cleanup.runtimeExit.exitCode===null&&!cleanup.runtimeExit.signal
        ||cleanup.startedAtMs<failure.observedAtMs||cleanup.runtimeExit.observedAtMs<cleanup.startedAtMs)reject("delivered_rejection_reconciliation_required");
    }
    return attempt;
  }
  beginDeliveredRejectionResume(id:string,completed:TeamCompletedResponseDescriptor,descriptor:TeamDeliveredRejectionDescriptor,now=Date.now()):TeamRoleAttempt{
    const original=this.assertDeliveredRejectionStopped(id,completed,descriptor);if(original.deliveredRejectionResume)return original;
    this.change(id,attempt=>{
      if(canonicalJSON(attempt)!==canonicalJSON(original)||!Number.isSafeInteger(now)||now<=0)reject("delivered_rejection_changed");
      const binding=attempt.completedResponseDelivery!.historyBindingId,raw=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(binding)!.state_json);
      attempt.deliveredRejectionResume={descriptor:clone(descriptor),createdAtMs:now,requestKey:randomUUID(),historyBindingId:binding,sourceHistorySha256:teamBytesDigest(raw),
        previous:{runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!),grant:clone(attempt.grant!)}};
    });return this.read(id)!;
  }
  startDeliveredRejectionPreparation(id:string,runtimeInstanceId:string,grant:TeamRoleAttemptGrant,now=Date.now(),predecessor?:TeamDeliveredRejectionPreparedPredecessor):void{
    this.change(id,attempt=>{
      const intent=attempt.deliveredRejectionResume;if(!intent)reject("delivered_rejection_unverified");
      this.assertDeliveredRejectionStopped(id,attempt.completedResponseDelivery!.descriptor,intent.descriptor,predecessor,now);identifier(runtimeInstanceId);
      const authority=verifyTeamDeliveredRejectionGrant(grant.grantSnapshot,attempt,"prepared",predecessor);forbidCredentialKeys(grant.grantSnapshot);
      if(runtimeInstanceId===attempt.runtimeInstanceId||!Number.isSafeInteger(now)||now<=0||grant.binding.grantId!==grant.grantSnapshot.grant_id
        ||grant.binding.threadGeneration!==teamTransportRecoveryGrantGeneration(attempt,authority,grant.binding.grantId))reject("delivered_rejection_grant_changed");
      const prior=teamDeliveredRejectionPreparation(attempt).preparation;
      if(predecessor){
        if(runtimeInstanceId===prior?.runtimeInstanceId||intent.successorPreparations?.some(row=>row.preparation.runtimeInstanceId===runtimeInstanceId
          ||row.preparation.grant.binding.grantId===grant.binding.grantId))reject("delivered_rejection_grant_changed");
        (intent.successorPreparations??=[]).push({predecessor:clone(predecessor),preparation:{runtimeInstanceId,startedAtMs:now,grant:clone(grant)}});
      }else intent.preparation={runtimeInstanceId,startedAtMs:now,grant:clone(grant)};
    });
  }
  prepareDeliveredRejectionProjection(id:string,runtime:TeamRoleAttemptRuntime,preview:TeamBudgetHistoryPreview,bodyRaw:string,fingerprintId:string,startedAtMs:number,observedAtMs:number):void{
    this.change(id,attempt=>{
      const intent=attempt.deliveredRejectionResume,current=teamDeliveredRejectionPreparation(attempt),prepared=current.preparation;
      if(!intent||!prepared||intent.proposal||intent.activatedAtMs||current.cleanup)reject("delivered_rejection_reconciliation_required");validateRuntime(runtime);
      if(fingerprintId!=="chatgpt-26.1007.9446"||runtime.runtimeInstanceId!==prepared.runtimeInstanceId||runtime.nativeThreadId!==intent.previous.runtime.nativeThreadId
        ||runtime.nativeTurnId===intent.previous.runtime.nativeTurnId||preview.bindingId!==intent.historyBindingId||preview.recoveryKey!==intent.requestKey
        ||preview.rejectedKey!==attempt.completedResponseDelivery!.descriptor.step_id||teamBytesDigest(preview.expectedRaw)!==intent.sourceHistorySha256
        ||this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json!==preview.expectedRaw)reject("delivered_rejection_projection_changed");
      const before=object(parseTeamJSON(preview.expectedRaw)),next=object(parseTeamJSON(preview.nextRaw));
      const read=(turn:string)=>this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index").all(runtime.nativeThreadId,turn).map(row=>String(row.raw_item));
      validateTeamDeliveredRejectionProjection({before,next,descriptor:intent.descriptor,requestKey:intent.requestKey,
        oldTurnItems:read(intent.previous.runtime.nativeTurnId),newTurnItems:read(runtime.nativeTurnId),turnId:runtime.nativeTurnId,startedAtMs,observedAtMs,
        oldStartedAtMs:attempt.completedResponseDelivery!.activatedAtMs!,oldStoppedAtMs:intent.previous.stopped.observedAtMs});
      let inputRaw:string|undefined;const body=object(parseTeamJSON(bodyRaw,(path,raw)=>{if(path.length===1&&path[0]==="input")inputRaw=raw;}));
      const prefix=attempt.seed.historyRaw.trim().slice(1,-1),items=next.items as string[];
      if(inputRaw!==preview.inputRaw||inputRaw!=="["+prefix+(prefix.trim()&&items.length?",":"")+items.join(",")+"]")reject("delivered_rejection_projection_changed");
      const metadata=object(body.client_metadata),nested=object(parseTeamJSON(String(metadata["x-codex-turn-metadata"])));
      for(const value of[metadata,nested])if(value.thread_id!==runtime.nativeThreadId||value.session_id!==runtime.nativeThreadId||value.turn_id!==runtime.nativeTurnId||value.root_turn_id!==runtime.nativeTurnId)reject("delivered_rejection_projection_changed");
      if(!Number.isSafeInteger(startedAtMs)||!Number.isSafeInteger(observedAtMs)||startedAtMs<prepared.startedAtMs||!Number.isSafeInteger(nested.turn_started_at_unix_ms)
        ||Number(nested.turn_started_at_unix_ms)<startedAtMs||Number(nested.turn_started_at_unix_ms)>observedAtMs)reject("delivered_rejection_projection_changed");
      const proposal={runtime:clone(runtime),historyBeforeSha256:teamBytesDigest(preview.expectedRaw),historyAfterSha256:teamBytesDigest(preview.nextRaw),
        inputDigest:teamBytesDigest(canonicalJSON(parseTeamJSON(inputRaw!))),clientCanonicalDigest:teamBudgetRequestCanonicalDigest(bodyRaw)};
      intent.proposal={...proposal,digest:teamDeliveredRejectionProposalDigest(attempt.id,intent.descriptor,proposal)};
    });
  }
  activateDeliveredRejectionResume(id:string,preview:TeamBudgetHistoryPreview,grant:Record<string,unknown>,now=Date.now()):void{
    this.change(id,attempt=>{
      const intent=attempt.deliveredRejectionResume,proposal=intent?.proposal,current=teamDeliveredRejectionPreparation(attempt),prepared=current.preparation;
      if(!intent||!proposal||!prepared||intent.activatedAtMs||current.cleanup)reject("delivered_rejection_reconciliation_required");
      const authority=verifyTeamDeliveredRejectionGrant(grant,attempt,"active"),prior=object(prepared.grant.grantSnapshot.transport_recovery);forbidCredentialKeys(grant);
      if(grant.grant_id!==prepared.grant.binding.grantId||authority.activation_nonce!==prior.activation_nonce||authority.deadline!==prior.deadline
        ||Number(grant.expires_at)*1000<=now||!Number.isSafeInteger(now)||proposal.historyBeforeSha256!==teamBytesDigest(preview.expectedRaw)
        ||proposal.historyAfterSha256!==teamBytesDigest(preview.nextRaw)||this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json!==preview.expectedRaw)reject("delivered_rejection_activation_changed");
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw,preview.bindingId,preview.expectedRaw);
      intent.activatedAtMs=now;attempt.grant=clone(prepared.grant);attempt.grant.grantSnapshot=clone(grant);attempt.runtime=clone(proposal.runtime);attempt.runtimeInstanceId=proposal.runtime.runtimeInstanceId;
      attempt.state="running";delete attempt.stopped;delete attempt.cleanup;validateRecoveryGrant(attempt);
    });this.live.add(id);
  }
  recordDeliveredRejectionSendIntent(id:string,runtime:TeamRoleAttemptRuntime,bodyRaw:string,now=Date.now()):void{
    this.change(id,attempt=>{const intent=attempt.deliveredRejectionResume;
      if(!intent?.activatedAtMs||intent.sendIntentAtMs||attempt.state!=="running"||attempt.cleanup||canonicalJSON(attempt.runtime)!==canonicalJSON(runtime)
        ||teamBudgetRequestCanonicalDigest(bodyRaw)!==intent.proposal?.clientCanonicalDigest||!Number.isSafeInteger(now)||now<intent.activatedAtMs)reject("delivered_rejection_send_unknown");
      intent.sendIntentAtMs=now;
    });
  }
  recordDeliveredRejectionPreparationCleanup(id:string,fact:TeamRoleCleanupFact):void{
    this.change(id,attempt=>{const intent=attempt.deliveredRejectionResume,current=teamDeliveredRejectionPreparation(attempt);
      if(!intent||!current.preparation||intent.activatedAtMs||current.cleanup||fact.schema!=="team-role-cleanup/v1"||fact.runtimeExit?.runtimeInstanceId!==current.preparation.runtimeInstanceId
        ||fact.deadlineAtMs-fact.startedAtMs!==TEAM_ROLE_CLEANUP_MS)reject("delivered_rejection_cleanup_invalid");
      const successor=intent.successorPreparations?.at(-1);if(successor)successor.cleanup=clone(fact);else intent.preparationCleanup=clone(fact);});
  }
  recordDeliveredRejectionLocalRejection(id:string,runtimeInstanceId:string,fact:TeamOwnedProviderRejection):void{
    this.change(id,attempt=>{const intent=attempt.deliveredRejectionResume,current=teamDeliveredRejectionPreparation(attempt),prepared=current.preparation;
      if(!intent||!prepared||prepared.runtimeInstanceId!==runtimeInstanceId||prepared.localRejection||current.cleanup||intent.activatedAtMs&&attempt.cleanup
        ||!validTeamOwnedProviderRejection(fact)||fact.observedAtMs<prepared.startedAtMs)reject("delivered_rejection_diagnostic_invalid");prepared.localRejection=clone(fact);});
  }
  private assertBudgetStopped(attempt: TeamRoleAttempt): void {
    this.budgetRequestBinding(attempt); validateRecoveryGrant(attempt);
    const { nativeThreadId: _thread, ...exit } = attempt.stopped ?? {};
    const historyRow = this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(attempt.budgetWait!.historyBindingId);
    const history = historyRow ? object(parseTeamJSON(String(historyRow.state_json))) : undefined;
    if (!history || history.pending !== attempt.budgetWait!.requestKey || history.pendingStepId || history.terminal
      || history.nativeThread !== attempt.runtime?.nativeThreadId) reject("budget_request_unverified");
    if (attempt.state !== "unknown" || !attempt.budgetWait?.requestEvidence || !attempt.runtime || !attempt.stopped
      || attempt.reviews?.length || attempt.formatRejections?.length || attempt.terminal || attempt.report
      || attempt.runtimeInstanceId !== attempt.runtime.runtimeInstanceId
      || attempt.stopped.runtimeInstanceId !== attempt.runtime.runtimeInstanceId || attempt.stopped.nativeThreadId !== attempt.runtime.nativeThreadId
      || attempt.stopped.exitCode === null && !attempt.stopped.signal || !Number.isSafeInteger(attempt.stopped.observedAtMs)
      || attempt.cleanup?.state !== "complete" || attempt.cleanup.reason !== "joined" || attempt.cleanup.pending.length || attempt.cleanup.failed.length
      || canonicalJSON(attempt.cleanup.runtimeExit) !== canonicalJSON(exit)) reject("budget_resume_unverified");
    for (const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
      "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1", "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
      if (this.db.prepare(sql).get()) reject("budget_resume_unresolved_facts");
    this.budgetResumeSource(attempt);
  }
  startBudgetResumePreparation(id: string, runtimeInstanceId: string, now = Date.now()): void {
    identifier(runtimeInstanceId);
    this.change(id, attempt => {
      this.assertBudgetStopped(attempt);
      if (attempt.budgetPreparation || attempt.budgetResumes?.length || attempt.budgetPreparationCleanups?.length
        || runtimeInstanceId === attempt.runtimeInstanceId || !Number.isSafeInteger(now) || now <= 0) reject("budget_resume_reconciliation_required");
      attempt.budgetPreparation = { runtimeInstanceId, startedAtMs: now };
    });
  }
  private budgetResumeSource(attempt: TeamRoleAttempt): { sourceSha256: string; sessionId: string; contextReceiptId: string } {
    const rows = this.db.prepare("SELECT * FROM team_public_run_sources WHERE run_id=? AND completed_json IS NULL LIMIT 2").all(attempt.seed.runId);
    if (rows.length !== 1) reject("budget_resume_source_changed");
    const row = rows[0], identity = object(parseTeamJSON(String(row.identity_json))), bundle = object(parseTeamJSON(attempt.seed.bundleRaw));
    if (identity.clientInstanceId !== attempt.scope.clientInstanceId || identity.threadId !== row.thread_id
      || identity.accountScope !== attempt.scope.accountScope || identity.workspaceId !== attempt.scope.workspaceId
      || identity.workspaceEpoch !== attempt.scope.workspaceEpoch || typeof bundle.input_snapshot_id !== "string" || !bundle.input_snapshot_id)
      reject("budget_resume_source_changed");
    const contexts = this.db.prepare("SELECT raw_body,receipt_json,request_digest FROM team_context_submissions WHERE state='accepted' AND json_extract(receipt_json,'$.snapshot_id')=?").all(bundle.input_snapshot_id);
    if (contexts.length !== 1) reject("budget_resume_source_changed");
    const context = contexts[0], raw = String(context.raw_body), envelope = object(parseTeamJSON(raw)), receipt = object(parseTeamJSON(String(context.receipt_json)));
    // queueContext persists the protocol's canonical envelope digest, not a
    // hash of its original wire bytes. Keep those bytes untouched for history.
    let validated;
    try { validated = validateTeamContext(raw, envelope.project_id === "" ? "adopt" : "submit"); }
    catch { reject("budget_resume_source_changed"); }
    if (context.request_digest !== validated.digest || envelope.session_id !== row.thread_id
      || envelope.client_instance_id !== attempt.scope.clientInstanceId || envelope.workspace_id !== attempt.scope.workspaceId
      || envelope.workspace_epoch !== attempt.scope.workspaceEpoch || typeof receipt.context_receipt_id !== "string") reject("budget_resume_source_changed");
    return { sourceSha256: digest([{ ...row }, { ...context }]), sessionId: String(row.thread_id), contextReceiptId: receipt.context_receipt_id };
  }
  /** This is a proposal, not execution permission. Its source is the protected
   * original body plus the owned rollout, never caller-provided history flags. */
  prepareBudgetResume(id: string, input: { runtime: TeamRoleAttemptRuntime; preview: TeamBudgetHistoryPreview; bodyRaw: string;
    request: Record<string, unknown>; turnStartedAtMs: number; observedAtMs: number; fingerprintId: string }): TeamBudgetResumeProposal {
    const attempt = this.read(id); if (!attempt) reject("budget_resume_unverified"); this.assertBudgetStopped(attempt);
    if (attempt.budgetPreparation?.runtimeInstanceId !== input.runtime.runtimeInstanceId || attempt.budgetResumes?.length) reject("budget_resume_reconciliation_required");
    const old = this.readBudgetRequest(id); if (!old) reject("budget_resume_unverified");
    const runtime = validateRuntime(input.runtime), preview = input.preview;
    if (runtime.nativeThreadId !== attempt.runtime!.nativeThreadId || runtime.runtimeInstanceId === attempt.runtime!.runtimeInstanceId
      || runtime.nativeTurnId === attempt.runtime!.nativeTurnId || preview.bindingId !== attempt.budgetWait!.historyBindingId
      || preview.rejectedKey !== attempt.budgetWait!.requestKey) reject("budget_resume_unverified");
    const prior = object(parseTeamJSON(preview.expectedRaw)), next = object(parseTeamJSON(preview.nextRaw));
    const appendCount = teamBudgetResumeAppendCount(input.fingerprintId);
    let inputRaw: string | undefined;
    parseTeamJSON(input.bodyRaw, (path, raw) => { if (path.length === 1 && path[0] === "input") inputRaw = raw; });
    const prefix = attempt.seed.historyRaw.trim().slice(1, -1);
    if (!Array.isArray(next.items) || !Array.isArray(prior.items) || !Array.isArray(next.shadows) || !Array.isArray(prior.shadows)
      || next.items.length !== prior.items.length + appendCount || next.shadows.length !== next.items.length
      || prior.items.some((item, i) => next.items[i] !== item) || prior.shadows.some((item, i) => next.shadows[i] !== item)
      || appendCount === 1 && next.shadows.at(-1) !== teamBytesDigest(String(next.items.at(-1))) || next.pending !== preview.recoveryKey
      || canonicalJSON({ ...next, pending: prior.pending, items: prior.items, shadows: prior.shadows }) !== canonicalJSON(prior)
      || inputRaw !== preview.inputRaw || inputRaw !== "[" + prefix + (prefix.trim() && next.items.length ? "," : "") + next.items.join(",") + "]") reject("budget_resume_changed");
    const rows = this.db.prepare("SELECT raw_item FROM team_owned_history_items WHERE thread_id=? AND turn_id=? ORDER BY item_index")
      .all(runtime.nativeThreadId, runtime.nativeTurnId);
    const projection = validateTeamBudgetResumeProjection({ originalPayloadRaw: old.payloadRaw, resumedBodyRaw: input.bodyRaw,
      nativeThreadId: runtime.nativeThreadId, nativeTurnId: runtime.nativeTurnId, nativeTurnHistoryRaw: "[" + rows.map(row => String(row.raw_item)).join(",") + "]",
      turnStartedAtMs: input.turnStartedAtMs, observedAtMs: input.observedAtMs, fingerprintId: input.fingerprintId });
    const request = clone(input.request);
    for (const [key, expected] of Object.entries({ rejected_request_key: preview.rejectedKey, new_recovery_key: preview.recoveryKey,
      old_client_canonical_digest: old.evidence.clientCanonicalDigest, new_client_canonical_digest: projection.newClientCanonicalDigest,
      client_canonical_version: old.evidence.clientCanonicalVersion, client_instance_id: attempt.scope.clientInstanceId,
      grant_id: attempt.grant!.binding.grantId, run_version: attempt.seed.runVersion, worker_epoch: attempt.seed.workerEpoch })) if (request[key] !== expected) reject("budget_resume_unverified");
    if (Object.keys(request).sort().join(",") !== "client_canonical_version,client_instance_id,decision_key,grant_id,new_client_canonical_digest,new_recovery_key,old_client_canonical_digest,rejected_request_key,rejection_event_id,run_version,target_remaining_model_steps,task_revision,worker_epoch"
      || !Number.isSafeInteger(request.rejection_event_id) || Number(request.rejection_event_id) < 1
      || !Number.isSafeInteger(request.target_remaining_model_steps) || Number(request.target_remaining_model_steps) < 1
      || !Number.isSafeInteger(request.task_revision) || Number(request.task_revision) < 1) reject("budget_resume_unverified");
    identifier(request.decision_key); identifier(request.new_recovery_key);
    const credential = this.protectedGrants.restore(attempt.grant!.reference.ref, attempt.grant!.binding);
    if (!credential || credential.expiresAtMs <= input.observedAtMs) reject("budget_resume_unverified");
    const meta = object(parseTeamJSON(String(object(object(parseTeamJSON(input.bodyRaw)).metadata).aiopentool_team)));
    for (const [key, expected] of Object.entries({ protocol: "team-context/v1", run_id: attempt.seed.runId, task_id: attempt.seed.taskId,
      grant_id: attempt.grant!.binding.grantId, grant_token: credential.token, client_instance_id: attempt.scope.clientInstanceId,
      model_step_idempotency_key: preview.recoveryKey, bundle_digest: attempt.grant!.binding.bundleDigest })) if (meta[key] !== expected) reject("budget_resume_unverified");
    const proposal: TeamBudgetResumeProposal = { request, runtime, ...this.budgetResumeSource(attempt), authorityExpiresAtMs: credential.expiresAtMs,
      historyBeforeSha256: teamBytesDigest(preview.expectedRaw), historyAfterSha256: teamBytesDigest(preview.nextRaw),
      payloadSha256: projection.payloadSha256, appendedItemSha256: projection.appendedItemSha256, preparedAtMs: input.observedAtMs };
    this.change(id, current => {
      this.assertBudgetStopped(current);
      if (canonicalJSON(current) !== canonicalJSON(attempt) || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw)
        reject("budget_resume_changed");
      if (current.budgetResumes?.length) reject("budget_resume_reconciliation_required");
      current.budgetResumes = [proposal];
    });
    return clone(proposal);
  }
  activateBudgetResume(id: string, preview: TeamBudgetHistoryPreview, receiptRaw: string, now = Date.now()): void {
    const receipt = object(boundedJSON(receiptRaw));
    const { authorization: _decisionAuthorization, ...receiptFacts } = receipt;
    forbidCredentialKeys(receiptFacts);
    this.change(id, attempt => {
      this.assertBudgetStopped(attempt);
      const proposal = attempt.budgetResumes?.at(-1), grant = attempt.grant!, snapshot = grant.grantSnapshot;
      if (!proposal || proposal.activatedAtMs || proposal.preparationCleanup || proposal.historyBeforeSha256 !== teamBytesDigest(preview.expectedRaw)
        || proposal.historyAfterSha256 !== teamBytesDigest(preview.nextRaw) || preview.recoveryKey !== proposal.request.new_recovery_key
        || preview.bindingId !== attempt.budgetWait!.historyBindingId || preview.rejectedKey !== attempt.budgetWait!.requestKey
        || receipt.schema !== "team-task-budget-recovery/v1" || receipt.state !== "ready" || receipt.authorization !== "one_request"
        || !Number.isSafeInteger(now) || !Number.isSafeInteger(receipt.expires_at) || Number(receipt.expires_at) * 1000 <= now
        || proposal.authorityExpiresAtMs <= now || proposal.sourceSha256 !== this.budgetResumeSource(attempt).sourceSha256) reject("budget_resume_receipt_invalid");
      identifier(receipt.decision_id);
      for (const [key, expected] of Object.entries({ ...proposal.request, run_id: attempt.seed.runId, task_id: attempt.seed.taskId,
        workspace_id: attempt.scope.workspaceId, workspace_epoch: attempt.scope.workspaceEpoch, session_id: proposal.sessionId,
        bundle_digest: grant.binding.bundleDigest, capabilities_digest: grant.binding.capabilitiesDigest,
        context_receipt_id: proposal.contextReceiptId, previous_grant_id: grant.binding.grantId }))
        if (expected === undefined || receipt[key] !== expected) reject("budget_resume_receipt_invalid");
      if (this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw) reject("budget_resume_changed");
      const before = object(parseTeamJSON(preview.expectedRaw)), next = object(parseTeamJSON(preview.nextRaw));
      if (before.pending !== preview.rejectedKey || before.pendingStepId || before.terminal || next.pending !== preview.recoveryKey
        || next.pendingStepId || next.terminal || next.nativeThread !== attempt.runtime!.nativeThreadId
        // prepareBudgetResume validated the exact native profile; the proposal
        // hashes above bind this unchanged zero- or one-item transition.
        || !Array.isArray(next.items) || !Array.isArray(before.items) || ![0, 1].includes(next.items.length - before.items.length)
        || before.items.some((raw, i) => raw !== next.items[i])) reject("budget_resume_changed");
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw, preview.bindingId, preview.expectedRaw);
      if (this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.nextRaw) reject("budget_resume_changed");
      proposal.previous = { runtime: clone(attempt.runtime!), stopped: clone(attempt.stopped!), cleanup: clone(attempt.cleanup!), budgetWait: clone(attempt.budgetWait!) };
      proposal.activatedAtMs = now; proposal.receiptRaw = receiptRaw;
      attempt.runtime = clone(proposal.runtime); attempt.runtimeInstanceId = proposal.runtime.runtimeInstanceId; attempt.state = "running";
      delete attempt.stopped; delete attempt.cleanup; delete attempt.budgetWait;
    });
    this.live.add(id);
  }
  recordBudgetPreparationCleanup(id: string, fact: TeamRoleCleanupFact): void {
    this.change(id, attempt => {
      this.assertBudgetStopped(attempt);
      if (!attempt.budgetPreparation || fact.schema !== "team-role-cleanup/v1" || fact.runtimeExit && fact.runtimeExit.runtimeInstanceId !== attempt.budgetPreparation.runtimeInstanceId
        || fact.deadlineAtMs - fact.startedAtMs !== TEAM_ROLE_CLEANUP_MS) reject("cleanup_invalid");
      (attempt.budgetPreparationCleanups ??= []).push(clone(fact));
      const proposal = attempt.budgetResumes?.at(-1); if (proposal) proposal.preparationCleanup = clone(fact);
    });
  }
  private budgetRequestBinding(attempt: TeamRoleAttempt): Record<string, unknown> {
    const wait = attempt.budgetWait;
    if (!wait || !attempt.grant || !attempt.runtime || attempt.terminal || attempt.report) reject("budget_request_unverified");
    const row = this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(wait.historyBindingId, wait.requestKey);
    if (!row) reject("budget_request_unverified");
    const observation = object(parseTeamJSON(String(row.observation_json)));
    if (observation.requestKey !== wait.requestKey || observation.status !== 409 || observation.stepId !== null || observation.complete !== true
      || typeof observation.body !== "string" || teamBytesDigest(observation.body) !== wait.responseSha256
      || object(object(parseTeamJSON(observation.body)).error).code !== "team_budget_exhausted") reject("budget_request_unverified");
    return { scope: attempt.scope, attemptId: attempt.id, threadGeneration: attempt.threadGeneration,
      runId: attempt.seed.runId, taskId: attempt.seed.taskId, runVersion: attempt.seed.runVersion, workerEpoch: attempt.seed.workerEpoch,
      historyBindingId: wait.historyBindingId, requestKey: wait.requestKey, responseSha256: wait.responseSha256,
      grantId: attempt.grant.binding.grantId, bundleDigest: attempt.grant.binding.bundleDigest, nativeThreadId: attempt.runtime.nativeThreadId };
  }
  private validateBudgetRequest(attempt: TeamRoleAttempt, raw: string, payloadOnly = false): void {
    if (typeof raw !== "string" || Buffer.byteLength(raw) > 8 * 1024 * 1024) reject("budget_request_unverified");
    const wait = attempt.budgetWait!, grant = attempt.grant!;
    let inputRaw: string | undefined;
    const body = object(parseTeamJSON(raw, (path, value) => { if (path.length === 1 && path[0] === "input") inputRaw = value; }));
    if (payloadOnly) {
      if (body.metadata && Object.hasOwn(object(body.metadata), "aiopentool_team")) reject("budget_request_unverified");
    } else {
      const meta = object(parseTeamJSON(String(object(body.metadata).aiopentool_team)));
      for (const [key, expected] of Object.entries({ protocol: "team-context/v1", run_id: attempt.seed.runId, task_id: attempt.seed.taskId,
        grant_id: grant.binding.grantId, client_instance_id: attempt.scope.clientInstanceId, bundle_digest: grant.binding.bundleDigest,
        model_step_idempotency_key: wait.requestKey })) if (meta[key] !== expected) reject("budget_request_unverified");
      if (meta.grant_token !== this.protectedGrants.restore(grant.reference.ref, grant.binding)?.token) reject("budget_request_unverified");
    }
    if (body.model !== grant.binding.model || object(body.reasoning).effort !== grant.binding.reasoningEffort || body.stream !== true) reject("budget_request_unverified");
    const row = this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(wait.historyBindingId);
    if (!row) reject("budget_request_unverified");
    const history = object(parseTeamJSON(String(row.state_json))), prefix = attempt.seed.historyRaw.trim().slice(1, -1);
    if (history.pending !== wait.requestKey || history.pendingStepId || history.terminal || history.nativeThread !== attempt.runtime!.nativeThreadId
      || !Array.isArray(history.items) || history.items.some(item => typeof item !== "string")) reject("budget_request_unverified");
    if (inputRaw !== "[" + prefix + (prefix.trim() && history.items.length ? "," : "") + history.items.join(",") + "]") reject("budget_request_unverified");
  }
  observeBudgetWait(id: string, item: Record<string, unknown> | undefined, now = Date.now()): void {
    if (!Number.isSafeInteger(now) || now <= 0) reject("budget_wait_invalid");
    this.change(id, attempt => {
      const wait = attempt.budgetWait;
      if (!wait || now < wait.firstObservedAt || now < (wait.lastCheckAt ?? 0)) reject("budget_wait_invalid");
      const seconds = (value: unknown): value is number => Number.isSafeInteger(value) && Number(value) > 0 && Number(value) <= Number.MAX_SAFE_INTEGER / 1000;
      if (item && item.kind === "task_budget_decision" && item.subject_id === attempt.seed.taskId
        && item.current_scope === true && item.run_version === attempt.seed.runVersion && item.worker_epoch === attempt.seed.workerEpoch
        && item.workspace_epoch === attempt.scope.workspaceEpoch && item.authorization === "none"
        && item.reason_code === "requires_budget_decision" && item.next_action === "requires_budget_decision" && item.state === "deferred"
        && typeof item.id === "string" && /^[A-Za-z0-9_.:-]{1,256}$/.test(item.id)
        && typeof item.evidence_ref === "string" && /^team-run-event:[A-Za-z0-9_.:-]{1,128}$/.test(item.evidence_ref)
        && seconds(item.started_at) && seconds(item.observed_at)) {
        wait.server = { id: item.id, evidenceRef: item.evidence_ref, startedAt: item.started_at * 1000, observedAt: item.observed_at * 1000,
          ...(seconds(item.next_check_at) ? { nextCheckAt: item.next_check_at * 1000 } : {}),
          ...(Number.isSafeInteger(item.check_count) && Number(item.check_count) >= 0 ? { checkCount: Number(item.check_count) } : {}) };
      }
      const due = now >= wait.nextCheckAt;
      if (due) { wait.lastCheckAt = now; wait.checkCount++; wait.nextCheckAt = now + Math.min(3_600_000, 60_000 * 2 ** Math.min(wait.checkCount, 6)); }
      else wait.lastCheckAt ??= now; // The initial read discovers an earlier server due without sliding our deadline.
      const serverDue = wait.server?.nextCheckAt;
      if (serverDue && serverDue > now) wait.nextCheckAt = Math.min(wait.nextCheckAt, serverDue, now + 3_600_000);
      // No pending/history/attempt state, quota, report or permission changes.
    });
  }
  attachGrant(id: string, value: TeamRoleAttemptGrant): void {
    this.change(id, attempt => {
      const grant = clone(value), b = grant.binding;
      if (!b || !grant.reference || !grant.grantSnapshot || attempt.state !== "intent") reject("grant_invalid");
      for (const key of Object.keys(this.scope) as (keyof TeamRoleAttemptScope)[]) if (b[key] !== this.scope[key]) reject("scope_changed");
      for (const key of ["runId", "taskId", "runVersion", "workerEpoch", "role"] as const) if (b[key] !== attempt.seed[key]) reject("grant_invalid");
      const bundle = object(boundedJSON(attempt.seed.bundleRaw));
      const role = object(bundle.role_snapshot);
      if (b.threadGeneration !== attempt.threadGeneration || b.bundleDigest !== bundle.bundle_digest
        || b.model !== role.effective_model || b.reasoningEffort !== role.reasoning_effort) reject("grant_invalid");
      const snapshot = grant.grantSnapshot;
      for (const [key, expected] of Object.entries({ run_id: b.runId, task_id: b.taskId, grant_id: b.grantId,
        client_instance_id: b.clientInstanceId, workspace_id: b.workspaceId, workspace_epoch: b.workspaceEpoch,
        run_version: b.runVersion, worker_epoch: b.workerEpoch, model: b.model, reasoning_effort: b.reasoningEffort,
        bundle_digest: b.bundleDigest, capabilities_digest: b.capabilitiesDigest, allowed_tools: b.allowedTools, write_paths: b.writePaths })) {
        if (!Object.hasOwn(snapshot, key) || canonicalJSON(snapshot[key]) !== canonicalJSON(expected)) reject("grant_invalid");
      }
      if (!Number.isSafeInteger(snapshot.expires_at) || Number(snapshot.expires_at) <= 0) reject("grant_invalid");
      forbidCredentialKeys(snapshot);
      if (grant.reference.bindingDigest !== digest(b)) reject("grant_invalid");
      if (attempt.grant && canonicalJSON(attempt.grant) !== canonicalJSON(grant)) reject("grant_changed");
      attempt.grant = grant;
      this.checkSecrets(attempt);
    });
  }
  startIntent(id: string, runtimeInstanceId: string): void {
    identifier(runtimeInstanceId);
    if (!this.fresh.has(id)) reject("recovery_required");
    this.change(id, attempt => {
      if (attempt.state !== "intent" || !attempt.grant) reject("recovery_required");
      this.checkSecrets(attempt); attempt.runtimeInstanceId = runtimeInstanceId; attempt.state = "start-intent";
    });
    this.fresh.delete(id);
    this.live.add(id);
  }
  markRunning(id: string, runtime: TeamRoleAttemptRuntime): void {
    const frozen = validateRuntime(runtime);
    this.change(id, attempt => {
      if (attempt.runtime && canonicalJSON(attempt.runtime) === canonicalJSON(frozen) && attempt.state === "running") return;
      if (!this.live.has(id) || attempt.stopped || attempt.state !== "start-intent" || attempt.runtimeInstanceId !== frozen.runtimeInstanceId
        || attempt.runtime && (attempt.runtime.nativeThreadId !== frozen.nativeThreadId || attempt.runtime.nativeTurnId === frozen.nativeTurnId)) reject("runtime_changed");
      attempt.runtime = frozen; attempt.state = "running";
    });
  }
  recordTerminal(id: string, terminal: TeamRoleAttemptTerminal): void {
    this.change(id, attempt => {
      const frozen = clone(terminal);
      if (attempt.formatRejections?.some(item => !item.correctionAdmitted || item.modelStepId === frozen.modelStepId)) reject("format_result_rejected");
      if (attempt.state !== "running" || !attempt.runtime || !sameRuntime(attempt.runtime, frozen)) reject("terminal_invalid");
      if (!/^[a-f0-9]{32}$/.test(frozen.modelStepId)
        || Object.keys(frozen).sort().join(",") !== "historyRaw,modelStepId,nativeThreadId,nativeTurnId,responseRaw,resultRaw,runtimeInstanceId") reject("terminal_invalid");
      validateTerminal(attempt.reportCorrection ? attempt.reportRejections![0].terminal.historyRaw
        : attempt.formatRejections?.at(-1)?.historyRaw ?? attempt.reviews?.at(-1)?.historyRaw ?? attempt.seed.historyRaw, frozen, false);
      if (attempt.reportCorrection && (attempt.reportCorrection.state !== "running" || frozen.modelStepId === attempt.reportRejections![0].terminal.modelStepId
        || historyItems(frozen.historyRaw).slice(historyItems(attempt.reportRejections![0].terminal.historyRaw).length)
          .some(raw => ["function_call", "function_call_output"].includes(object(parseTeamJSON(raw)).type)))) reject("report_correction_changed");
      if (attempt.terminal && canonicalJSON(attempt.terminal) !== canonicalJSON(frozen)) reject("terminal_changed");
      attempt.terminal = frozen; this.checkSecrets(attempt);
    });
  }
  beginReviewCorrection(id: string, control: TeamReviewCorrectionControl, now = Date.now()): TeamRoleAttempt {
    const candidate = this.inspectStoppedReviewCandidate(id);
    this.change(id, attempt => {
      verifyTeamReviewCorrectionControl(control, attempt, candidate);
      if (attempt.reviewCorrection) {
        if (canonicalJSON(attempt.reviewCorrection.control) !== canonicalJSON(control)) reject("review_correction_changed");
        return;
      }
      if (!Number.isSafeInteger(now) || now <= 0 || attempt.reportCorrection || attempt.reportSuccessor
        || attempt.reviewSubmissions?.some(item => !item.observation || item.observation.outcome !== "rejected"
          || item.observation.code !== "team_source_acceptance_invalid" || item.observation.responseRaw !== control.rejectionResponseRaw)) reject("review_correction_unverified");
      for (const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1",
        "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1", "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"])
        if (this.db.prepare(sql).get()) reject("review_correction_unresolved_facts");
      const historyBindingId = teamOrdinaryCompletedResponseHistoryBinding(attempt);
      const sourceHistoryRaw = String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(historyBindingId)!.state_json);
      attempt.reviewCorrection = { control: clone(control), recoveryKey: digest(["team-review-decision-correction/v1", attempt.id, control.originalReviewDigest]),
        requestKey: randomUUID(), createdAtMs: now, historyBindingId, sourceHistoryRaw,
        previous: { terminal: candidate, grant: clone(attempt.grant!), runtime: clone(attempt.runtime!), stopped: clone(attempt.stopped!), cleanup: clone(attempt.cleanup!) } };
      this.checkSecrets(attempt);
    });
    return this.read(id)!;
  }
  assertReviewCorrectionStopped(id: string): TeamRoleAttempt {
    const candidate = this.inspectStoppedReviewCandidate(id), attempt = this.read(id)!, intent = attempt.reviewCorrection;
    if (!intent || intent.preparation || intent.proposal || intent.activatedAtMs || intent.sendIntentAtMs || intent.reviewAcceptedAtMs
      || canonicalJSON(candidate) !== canonicalJSON(intent.previous.terminal)
      || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json !== intent.sourceHistoryRaw) reject("review_correction_reconciliation_required");
    verifyTeamReviewCorrectionControl(intent.control, attempt, candidate); this.checkSecrets(attempt); return attempt;
  }
  inspectStoppedAcceptedReview(id: string): TeamRoleAttemptReview {
    const attempt = this.read(id), review = attempt?.reviews?.at(-1);
    if (!attempt || !review || !["start-intent", "unknown"].includes(attempt.state) || attempt.terminal || attempt.report || !attempt.runtime
      || !attempt.stopped || !sameRuntime(review, attempt.runtime) || attempt.cleanup?.state !== "complete" || attempt.cleanup.reason !== "joined"
      || attempt.cleanup.pending.length || attempt.cleanup.failed.length || attempt.stopped.nativeThreadId !== review.nativeThreadId
      || attempt.cleanup.runtimeExit?.runtimeInstanceId !== review.runtimeInstanceId || attempt.stopped.runtimeInstanceId !== review.runtimeInstanceId
      || canonicalJSON(attempt.cleanup.runtimeExit) !== canonicalJSON({runtimeInstanceId:attempt.stopped.runtimeInstanceId,exitCode:attempt.stopped.exitCode,signal:attempt.stopped.signal,observedAtMs:attempt.stopped.observedAtMs})) reject("accepted_review_unverified");
    validateRecoveryGrant(attempt);
    const receipt = teamAcceptedReviewReceipt(review.serverReceiptRaw, review, attempt.seed.runId, attempt.seed.taskId);
    const submission = attempt.reviewSubmissions?.at(-1);
    if (!submission || submission.terminal.modelStepId !== review.modelStepId || !receipt.id) reject("accepted_review_unverified");
    if (submission.acceptedAtMs && submission.observation?.outcome === "accepted") {
      if (submission.observation.responseRaw !== review.serverReceiptRaw) reject("accepted_review_unverified");
    } else {
      // Independent stopped delivery retains the original rejected submission.
      // Its separately verified receipt is the accepted fact for this step.
      const saved = this.inspectStoppedReviewSubmission(id);
      const delivered = attempt.stoppedReviewDeliveries?.find(item => item.submissionDigest === saved.digest)?.observation;
      if (delivered?.outcome !== "accepted" || delivered.responseRaw !== review.serverReceiptRaw) reject("accepted_review_unverified");
    }
    const binding = teamOrdinaryCompletedResponseHistoryBinding(attempt);
    const history = object(boundedJSON(String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(binding)?.state_json)));
    const inside = attempt.seed.historyRaw.trim().slice(1,-1);
    if (history.binding !== binding || history.prefix !== teamBytesDigest(attempt.seed.historyRaw) || history.nativeThread !== review.nativeThreadId
      || history.terminal !== true || history.pending !== null || history.pendingStepId !== review.modelStepId || !Array.isArray(history.items)
      || review.historyRaw !== "["+inside+(inside.trim()&&history.items.length?",":"")+history.items.join(",")+"]"
      || this.db.prepare("SELECT response_raw FROM team_model_responses WHERE model_step_id=? AND run_id=? AND task_id=?").get(review.modelStepId,attempt.seed.runId,attempt.seed.taskId)?.response_raw !== review.responseRaw) reject("accepted_review_unverified");
    for (const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1", "SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1",
      "SELECT 1 FROM team_handoff_intents WHERE state!='committed' LIMIT 1"]) if (this.db.prepare(sql).get()) reject("accepted_review_unresolved_facts");
    return clone(review);
  }
  beginAcceptedReviewReport(id: string, control: TeamAcceptedReviewReportControl, now = Date.now()): TeamRoleAttempt {
    const terminal = this.inspectStoppedAcceptedReview(id);
    this.change(id, attempt => {
      verifyTeamAcceptedReviewReportControl(control, attempt, terminal);
      if (attempt.acceptedReviewReport) {
        if (canonicalJSON(attempt.acceptedReviewReport.control) !== canonicalJSON(control)) reject("accepted_review_changed");
        return;
      }
      if (!Number.isSafeInteger(now) || now <= 0 || attempt.reportCorrection) reject("accepted_review_unverified");
      if (attempt.reportSuccessor && (!isTeamReviewSuccessor(attempt.reportSuccessor.receipt)
        || !attempt.reportSuccessor.previous.reviewCorrection || !attempt.reportSuccessor.reviewAcceptedAtMs)) reject("accepted_review_unverified");
      const historyBindingId=teamOrdinaryCompletedResponseHistoryBinding(attempt);
      const sourceHistoryRaw=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(historyBindingId)!.state_json);
      attempt.acceptedReviewReport={control:clone(control),recoveryKey:digest([TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA,attempt.id,control.acceptedReviewId]),
        requestKey:randomUUID(),createdAtMs:now,historyBindingId,sourceHistoryRaw,
        previous:{terminal,grant:clone(attempt.grant!),runtime:clone(attempt.runtime!),stopped:clone(attempt.stopped!),cleanup:clone(attempt.cleanup!)} };
      this.checkSecrets(attempt);
    });
    return this.read(id)!;
  }
  assertAcceptedReviewReportStopped(id: string): TeamRoleAttempt {
    const review=this.inspectStoppedAcceptedReview(id),attempt=this.read(id)!,intent=attempt.acceptedReviewReport;
    if (!intent || intent.preparation || intent.proposal || intent.activatedAtMs || intent.sendIntentAtMs
      || canonicalJSON(review)!==canonicalJSON(intent.previous.terminal)
      || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json!==intent.sourceHistoryRaw) reject("accepted_review_reconciliation_required");
    verifyTeamAcceptedReviewReportControl(intent.control,attempt,review);this.checkSecrets(attempt);return attempt;
  }
  startReviewCorrection(id: string, runtimeInstanceId: string, grant: TeamRoleAttemptGrant, now = Date.now(), acceptedReport = false): void {
    identifier(runtimeInstanceId); if (acceptedReport) this.assertAcceptedReviewReportStopped(id); else this.assertReviewCorrectionStopped(id);
    this.change(id, attempt => {
      const intent = (acceptedReport ? attempt.acceptedReviewReport : attempt.reviewCorrection)!;
      if (intent.preparation || runtimeInstanceId === intent.previous.runtime.runtimeInstanceId || !Number.isSafeInteger(now) || now < intent.createdAtMs) reject("review_correction_reconciliation_required");
      if (acceptedReport) verifyTeamAcceptedReviewReportGrant(grant.grantSnapshot, attempt); else verifyTeamReviewCorrectionGrant(grant.grantSnapshot, attempt);
      validateRecoveryGrant({ ...attempt, grant });
      intent.preparation = { runtimeInstanceId, grant: clone(grant), startedAtMs: now }; this.checkSecrets(attempt);
    });
  }
  activateReviewCorrection(id: string, runtime: TeamRoleAttemptRuntime, preview: TeamBudgetHistoryPreview, now = Date.now(), acceptedReport = false): void {
    const frozen = validateRuntime(runtime);
    this.change(id, attempt => {
      const intent = acceptedReport ? attempt.acceptedReviewReport : attempt.reviewCorrection, preparation = intent?.preparation;
      if (!intent || !preparation || intent.proposal || intent.activatedAtMs || intent.sendIntentAtMs || intent.preparationCleanup
        || preparation.runtimeInstanceId !== frozen.runtimeInstanceId || frozen.nativeThreadId !== intent.previous.runtime.nativeThreadId
        || frozen.nativeTurnId === intent.previous.runtime.nativeTurnId || preview.bindingId !== intent.historyBindingId
        || preview.recoveryKey !== intent.requestKey || preview.rejectedKey !== intent.control.originalModelStepId
        || preview.expectedRaw !== intent.sourceHistoryRaw || !Number.isSafeInteger(now) || now < preparation.startedAtMs
        || this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(preview.bindingId)?.state_json !== preview.expectedRaw) reject("review_correction_changed");
      if (acceptedReport) verifyTeamAcceptedReviewReportGrant(preparation.grant.grantSnapshot, attempt); else verifyTeamReviewCorrectionGrant(preparation.grant.grantSnapshot, attempt);
      const before = object(boundedJSON(preview.expectedRaw)), next = object(boundedJSON(preview.nextRaw));
      if (!before.terminal || before.pending !== null || before.pendingStepId !== intent.control.originalModelStepId
        || next.terminal !== false || next.pending !== intent.requestKey || next.pendingStepId !== undefined
        || next.nativeThread !== before.nativeThread || !Array.isArray(next.items) || !Array.isArray(before.items)
        || next.items.length <= before.items.length || before.items.some((raw, i) => next.items[i] !== raw)) reject("review_correction_changed");
      const inside = attempt.seed.historyRaw.trim().slice(1, -1);
      if (preview.inputRaw !== "[" + inside + (inside.trim() && next.items.length ? "," : "") + next.items.join(",") + "]") reject("review_correction_changed");
      const added = next.items.slice(before.items.length).map((raw: string) => object(parseTeamJSON(raw)));
      const prompt = acceptedReport ? teamAcceptedReviewReportPrompt(attempt) : teamReviewCorrectionPrompt(attempt);
      if (added.filter(item => item.role === "user" && canonicalJSON(item.content) === canonicalJSON([{ type: "input_text", text: prompt }])).length !== 1)
        reject("review_correction_prompt_changed");
      intent.proposal = { runtime: frozen, historyBeforeSHA256: teamBytesDigest(preview.expectedRaw), historyAfterSHA256: teamBytesDigest(preview.nextRaw), inputSHA256: teamBytesDigest(preview.inputRaw) };
      intent.activatedAtMs = now;
      this.db.prepare("UPDATE team_provider_history SET state_json=? WHERE binding_id=? AND state_json=?").run(preview.nextRaw, preview.bindingId, preview.expectedRaw);
      attempt.grant = clone(preparation.grant); attempt.runtime = frozen; attempt.runtimeInstanceId = frozen.runtimeInstanceId; attempt.state = "running";
      delete attempt.stopped; delete attempt.cleanup; this.checkSecrets(attempt);
    });
    this.live.add(id);
  }
  recordReviewCorrectionSendIntent(id: string, runtime: TeamRoleAttemptRuntime, bodyRaw: string, now = Date.now(), acceptedReport = false): void {
    this.change(id, attempt => {
      const intent = acceptedReport ? attempt.acceptedReviewReport : attempt.reviewCorrection, proposal = intent?.proposal;
      if (!intent?.activatedAtMs || !proposal || intent.sendIntentAtMs || !sameRuntime(proposal.runtime, runtime)
        || !Number.isSafeInteger(now) || now < intent.activatedAtMs) reject("review_correction_send_unknown");
      const body = object(boundedJSON(bodyRaw)), meta = object(typeof object(body.metadata).aiopentool_team === "string"
        ? parseTeamJSON(object(body.metadata).aiopentool_team) : object(body.metadata).aiopentool_team);
      if (meta.model_step_idempotency_key !== intent.requestKey || meta.grant_id !== attempt.grant!.binding.grantId
        || !Array.isArray(body.tools) || body.tools.length || body.tool_choice !== "none") reject("review_correction_changed");
      let inputRaw: string | undefined;
      parseTeamJSON(bodyRaw, (path, raw) => { if (path.length === 1 && path[0] === "input") inputRaw = raw; });
      if (!inputRaw || teamBytesDigest(inputRaw) !== proposal.inputSHA256) reject("review_correction_changed");
      intent.sendIntentAtMs = now; this.checkSecrets(attempt);
    });
  }
  recordReviewCorrectionPreparationCleanup(id: string, fact: TeamRoleCleanupFact, acceptedReport = false): void {
    this.change(id, attempt => {
      const intent = acceptedReport ? attempt.acceptedReviewReport : attempt.reviewCorrection;
      if (!intent?.preparation || intent.activatedAtMs || intent.preparationCleanup
        || fact.runtimeExit?.runtimeInstanceId !== intent.preparation.runtimeInstanceId) reject("review_correction_changed");
      intent.preparationCleanup = clone(fact); this.checkSecrets(attempt);
    });
  }
  recordReviewCorrectionRejection(id: string, runtimeInstanceId: string, fact: TeamOwnedProviderRejection | TeamOwnedRPCRejection, rpc = false, acceptedReport = false): void {
    this.change(id, attempt => {
      const intent = acceptedReport ? attempt.acceptedReviewReport : attempt.reviewCorrection;
      if (!intent?.preparation || intent.preparation.runtimeInstanceId !== runtimeInstanceId
        || (rpc ? intent.localRPCRejection : intent.localRejection)
        || !(rpc ? validTeamOwnedRPCRejection(fact as TeamOwnedRPCRejection) : validTeamOwnedProviderRejection(fact as TeamOwnedProviderRejection))) reject("review_correction_changed");
      if (rpc) intent.localRPCRejection = clone(fact as TeamOwnedRPCRejection); else intent.localRejection = clone(fact as TeamOwnedProviderRejection);
      this.checkSecrets(attempt);
    });
  }
  /** Facts-only reconstruction for pre-journal failures. Does not adopt the
   * candidate, grant send permission, or revive a stopped native runtime. */
  inspectStoppedReviewCandidate(id: string): TeamRoleAttemptTerminal {
    const attempt = this.read(id);
    if (!attempt || attempt.state !== "unknown" || attempt.terminal || attempt.report || !attempt.runtime || !attempt.stopped) reject("review_recovery_unverified");
    validateRecoveryGrant(attempt);
    const runtime = validateRuntime(attempt.runtime), stop = attempt.stopped, cleanup = attempt.cleanup;
    if (attempt.runtimeInstanceId !== runtime.runtimeInstanceId || stop.runtimeInstanceId !== runtime.runtimeInstanceId
      || stop.nativeThreadId !== runtime.nativeThreadId || stop.exitCode === null && !stop.signal
      || !cleanup || cleanup.state !== "complete" || cleanup.reason !== "joined" || cleanup.pending.length || cleanup.failed.length
      || cleanup.runtimeExit?.runtimeInstanceId !== runtime.runtimeInstanceId
      || cleanup.runtimeExit.exitCode !== stop.exitCode || cleanup.runtimeExit.signal !== stop.signal
      || cleanup.runtimeExit.observedAtMs !== stop.observedAtMs) reject("review_recovery_unverified");
    const binding = teamOrdinaryCompletedResponseHistoryBinding(attempt);
    const row = this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(binding);
    if (!row) reject("review_recovery_unverified");
    const history = object(boundedJSON(String(row.state_json)));
    if (history.binding !== binding || history.prefix !== teamBytesDigest(attempt.seed.historyRaw)
      || history.nativeThread !== runtime.nativeThreadId || history.pending !== null || history.terminal !== true
      || typeof history.pendingStepId !== "string" || !/^[a-f0-9]{32}$/.test(history.pendingStepId)
      || !Array.isArray(history.items) || history.items.some((item: unknown) => typeof item !== "string")) reject("review_recovery_unverified");
    const response = this.db.prepare("SELECT response_raw FROM team_model_responses WHERE model_step_id=? AND run_id=? AND task_id=?")
      .get(history.pendingStepId, attempt.seed.runId, attempt.seed.taskId);
    if (!response) reject("review_recovery_unverified");
    const responseRaw = String(response.response_raw), parsed = object(boundedJSON(responseRaw));
    if (!Array.isArray(parsed.output)) reject("review_recovery_unverified");
    const text = parsed.output.filter((item: Record<string, unknown>) => item?.type === "message" && item.role === "assistant")
      .flatMap((item: Record<string, any>) => Array.isArray(item.content) ? item.content.filter((part: Record<string, unknown>) => part.type === "output_text").map((part: Record<string, unknown>) => part.text) : []);
    if (text.some((part: unknown) => typeof part !== "string")) reject("review_recovery_unverified");
    const inside = attempt.seed.historyRaw.trim().slice(1, -1);
    const terminal = { ...runtime, modelStepId: history.pendingStepId, responseRaw,
      resultRaw: extractTeamRoleReportJSON(text.join("")), historyRaw: "[" + inside + (inside.trim() && history.items.length ? "," : "") + history.items.join(",") + "]" };
    validateTerminal(attempt.reviews?.at(-1)?.historyRaw ?? attempt.seed.historyRaw, terminal, true);
    const pending = attempt.reviewSubmissions?.at(-1);
    if (pending && (pending.acceptedAtMs || canonicalJSON(pending.terminal) !== canonicalJSON(terminal))) reject("review_changed");
    if (attempt.reviews?.some(item => item.modelStepId === terminal.modelStepId || item.nativeTurnId === terminal.nativeTurnId)) reject("review_changed");
    return terminal;
  }
  /** Delivery-only boundary for a completed review whose native owner has exited. */
  inspectStoppedReviewSubmission(id: string): TeamRoleReviewSubmission {
    const attempt = this.read(id), item = attempt?.reviewSubmissions?.at(-1);
    if (!attempt || !item || this.live.has(id) || attempt.state !== "unknown" || attempt.terminal || attempt.report
      || !attempt.runtime || !attempt.stopped || !item.sendIntentAtMs
      || item.digest !== teamBytesDigest(item.bodyRaw)) reject("review_delivery_unverified");
    validateRecoveryGrant(attempt);
    const runtime = attempt.runtime, stop = attempt.stopped, cleanup = attempt.cleanup;
    const { nativeThreadId: _thread, ...exit } = stop;
    if (!sameRuntime(runtime, item.terminal) || attempt.runtimeInstanceId !== runtime.runtimeInstanceId
      || stop.runtimeInstanceId !== runtime.runtimeInstanceId || stop.nativeThreadId !== runtime.nativeThreadId
      || stop.exitCode === null && !stop.signal || cleanup?.state !== "complete" || cleanup.reason !== "joined"
      || cleanup.pending.length || cleanup.failed.length || canonicalJSON(cleanup.runtimeExit) !== canonicalJSON(exit)) reject("review_delivery_unverified");
    const prefix = JSON.stringify({ action: "review", review_task_id: attempt.seed.taskId,
      client_instance_id: attempt.scope.clientInstanceId, model_step_id: item.terminal.modelStepId,
      ...(attempt.reviewCorrection?.activatedAtMs !== undefined ? { source_design_policy: "team-source-design-consumption/v2" } : {}) });
    if (item.bodyRaw !== prefix.slice(0, -1) + ',"result":' + item.terminal.resultRaw + "}") reject("review_changed");
    const prior = attempt.reviews?.filter(value => value.modelStepId !== item.terminal.modelStepId).at(-1);
    validateTerminal(attempt.reviewCorrection?.previous.terminal.historyRaw ?? prior?.historyRaw ?? attempt.seed.historyRaw, item.terminal, true);
    const delivery = attempt.stoppedReviewDeliveries?.find(value => value.submissionDigest === item.digest);
    const accepted = attempt.reviews?.find(value => value.modelStepId === item.terminal.modelStepId);
    if (delivery?.observation?.outcome === "accepted") {
      const receipt = delivery.observation;
      if (!accepted || receipt.responseSHA256 !== teamBytesDigest(receipt.responseRaw)
        || canonicalJSON(accepted) !== canonicalJSON({ ...item.terminal, serverReceiptRaw: receipt.responseRaw })) reject("review_changed");
      teamAcceptedReviewReceipt(receipt.responseRaw, item.terminal, attempt.seed.runId, attempt.seed.taskId);
    } else if (item.acceptedAtMs || accepted) reject("review_changed");
    return clone(item);
  }
  beginStoppedReviewDelivery(id: string, submissionDigest: string, now = Date.now()): void {
    const item = this.inspectStoppedReviewSubmission(id);
    if (item.digest !== submissionDigest) reject("review_changed");
    this.change(id, attempt => {
      if (attempt.stoppedReviewDeliveries?.some(value => value.submissionDigest === submissionDigest) || !Number.isSafeInteger(now) || now < item.createdAtMs) reject("review_delivery_unknown");
      (attempt.stoppedReviewDeliveries ??= []).push({ submissionDigest, sentAtMs: now }); this.checkSecrets(attempt);
    });
  }
  recordStoppedReviewDelivery(id: string, submissionDigest: string, status: number, responseRaw: string, now = Date.now()): void {
    const item = this.inspectStoppedReviewSubmission(id);
    this.change(id, attempt => {
      const delivery = attempt.stoppedReviewDeliveries?.find(value => value.submissionDigest === submissionDigest);
      if (!delivery || delivery.submissionDigest !== submissionDigest || item.digest !== submissionDigest
        || !Number.isSafeInteger(status) || status < 100 || status > 599 || typeof responseRaw !== "string"
        || Buffer.byteLength(responseRaw) > TEAM_HISTORY_BYTE_BUDGET || !Number.isSafeInteger(now) || now < delivery.sentAtMs) reject("review_unconfirmed");
      if (delivery.observation) {
        if (delivery.observation.status !== status || delivery.observation.responseRaw !== responseRaw) reject("review_response_changed");
        return;
      }
      const observation = { status, responseRaw, responseSHA256: teamBytesDigest(responseRaw), observedAtMs: now, ...teamReviewSubmissionOutcome(status, responseRaw) };
      if (observation.outcome === "accepted") {
        // A generic success envelope is insufficient for stopped delivery.
        teamAcceptedReviewReceipt(responseRaw, item.terminal, attempt.seed.runId, attempt.seed.taskId);
        if (attempt.reviews?.some(value => value.modelStepId === item.terminal.modelStepId || value.nativeTurnId === item.terminal.nativeTurnId)) reject("review_changed");
        (attempt.reviews ??= []).push({ ...item.terminal, serverReceiptRaw: responseRaw });
        if (attempt.reportSuccessor?.previous.reviewCorrection) attempt.reportSuccessor.reviewAcceptedAtMs = now;
        else if (attempt.reviewCorrection) attempt.reviewCorrection.reviewAcceptedAtMs = now;
      }
      delivery.observation = observation; this.checkSecrets(attempt);
      // Keep state=unknown, stopped, old submission and old HTTP response intact.
    });
  }
  /** Freeze the completed native review before its first HTTP submission. */
  stageReviewSubmission(id: string, terminal: TeamRoleAttemptTerminal, now = Date.now()): TeamRoleReviewSubmission {
    if (!this.live.has(id)) reject("recovery_required");
    let saved!: TeamRoleReviewSubmission;
    this.change(id, attempt => {
      validateRecoveryGrant(attempt);
      const frozen = clone(terminal), b = attempt.grant!.binding;
      const correctingReview = attempt.reviewCorrection?.activatedAtMs !== undefined;
      const prefix = JSON.stringify({ action: "review", review_task_id: b.taskId,
        client_instance_id: b.clientInstanceId, model_step_id: frozen.modelStepId,
        ...(correctingReview ? { source_design_policy: "team-source-design-consumption/v2" } : {}) });
      const bodyRaw = prefix.slice(0, -1) + ',"result":' + frozen.resultRaw + "}";
      const old = attempt.reviewSubmissions?.find(item => item.terminal.modelStepId === frozen.modelStepId
        || item.terminal.nativeTurnId === frozen.nativeTurnId);
      if (old) {
        if (canonicalJSON(old.terminal) !== canonicalJSON(frozen) || old.bodyRaw !== bodyRaw) reject("review_changed");
        saved = old; return;
      }
      if (attempt.state !== "running" || attempt.terminal || attempt.stopped || !attempt.runtime
        || !sameRuntime(attempt.runtime, frozen) || attempt.formatRejections?.length
        || attempt.reviewSubmissions?.some(item => !item.acceptedAtMs && item.terminal.modelStepId !== attempt.reviewCorrection?.control.originalModelStepId)
        || attempt.reviews?.some(item => item.modelStepId === frozen.modelStepId || item.nativeTurnId === frozen.nativeTurnId)
        || Object.keys(frozen).sort().join(",") !== "historyRaw,modelStepId,nativeThreadId,nativeTurnId,responseRaw,resultRaw,runtimeInstanceId"
        || !/^[a-f0-9]{32}$/.test(frozen.modelStepId) || !Number.isSafeInteger(now) || now <= 0) reject("review_unconfirmed");
      validateTerminal(attempt.reviewCorrection?.previous.terminal.historyRaw ?? attempt.reviews?.at(-1)?.historyRaw ?? attempt.seed.historyRaw, frozen, true);
      if (correctingReview) {
        const result = object(boundedJSON(frozen.resultRaw)), control = attempt.reviewCorrection!.control;
        if (!(attempt.reportSuccessor?.previous.reviewCorrection ? attempt.reportSuccessor.sendIntentAtMs : attempt.reviewCorrection!.sendIntentAtMs)
          || frozen.modelStepId === control.originalModelStepId
          || frozen.modelStepId === (attempt.reportSuccessor?.receipt.result as Record<string, unknown> | undefined)?.step_id
          || result.submission_id !== control.sourceSubmissionId || result.result_digest !== control.sourceResultDigest) reject("review_correction_changed");
      }
      boundedJSON(bodyRaw);
      saved = { terminal: frozen, bodyRaw, digest: teamBytesDigest(bodyRaw), createdAtMs: now };
      (attempt.reviewSubmissions ??= []).push(saved); this.checkSecrets(attempt);
    });
    return clone(saved);
  }
  /** A second call cannot infer that an unknown HTTP send did not happen. */
  beginReviewSubmission(id: string, submissionDigest: string, now = Date.now()): TeamRoleReviewSubmission {
    if (!this.live.has(id)) reject("recovery_required");
    let saved!: TeamRoleReviewSubmission;
    this.change(id, attempt => {
      validateRecoveryGrant(attempt);
      const item = attempt.reviewSubmissions?.at(-1);
      if (!item || item.digest !== submissionDigest || item.digest !== teamBytesDigest(item.bodyRaw)
        || attempt.state !== "running" || attempt.stopped || !attempt.runtime || !sameRuntime(attempt.runtime, item.terminal)
        || !Number.isSafeInteger(now) || now < item.createdAtMs) reject("review_unconfirmed");
      if (item.sendIntentAtMs || item.observation || item.acceptedAtMs) reject("review_delivery_unknown");
      item.sendIntentAtMs = now; saved = item; this.checkSecrets(attempt);
    });
    return clone(saved);
  }
  recordReviewSubmissionResponse(id: string, submissionDigest: string, status: number, responseRaw: string,
    now = Date.now()): TeamRoleReviewSubmission["observation"] {
    let saved!: NonNullable<TeamRoleReviewSubmission["observation"]>;
    this.change(id, attempt => {
      const item = attempt.reviewSubmissions?.find(value => value.digest === submissionDigest);
      if (!item?.sendIntentAtMs || !Number.isSafeInteger(status) || status < 100 || status > 599
        || typeof responseRaw !== "string" || Buffer.byteLength(responseRaw) > TEAM_HISTORY_BYTE_BUDGET
        || !Number.isSafeInteger(now) || now < item.sendIntentAtMs) reject("review_unconfirmed");
      if (item.observation) {
        if (item.observation.status !== status || item.observation.responseRaw !== responseRaw) reject("review_response_changed");
        saved = item.observation; return;
      }
      saved = { status, responseRaw, responseSHA256: teamBytesDigest(responseRaw), observedAtMs: now, ...teamReviewSubmissionOutcome(status, responseRaw) };
      item.observation = saved; this.checkSecrets(attempt);
    });
    return clone(saved);
  }
  /** Commit a known successful review report BEFORE asking the same live native
   * runtime to start its next turn. A lost next-turn ACK stays start-intent.
   * Reopening the store never grants permission to continue an old runtime.
   */
  recordReviewAccepted(id: string, review: TeamRoleAttemptReview): boolean {
    if (!this.live.has(id)) reject("recovery_required");
    let fresh = false;
    this.change(id, attempt => {
      if (attempt.formatRejections?.length) reject("format_correction_only");
      const frozen = clone(review), last = attempt.reviews?.at(-1);
      if (last && canonicalJSON(last) === canonicalJSON(frozen)) return;
      if (attempt.state !== "running" || attempt.terminal || attempt.stopped || !attempt.runtime
        || !sameRuntime(attempt.runtime, frozen) || !/^[a-f0-9]{32}$/.test(frozen.modelStepId)
        || object(boundedJSON(frozen.serverReceiptRaw)).success !== true) reject("review_unconfirmed");
      if (Object.keys(frozen).sort().join(",") !== "historyRaw,modelStepId,nativeThreadId,nativeTurnId,responseRaw,resultRaw,runtimeInstanceId,serverReceiptRaw") reject("review_unconfirmed");
      const submission = attempt.reviewSubmissions?.find(item => item.terminal.modelStepId === frozen.modelStepId);
      if (attempt.reviewCorrection?.sendIntentAtMs && !submission) reject("review_unconfirmed");
      if (submission) {
        const { serverReceiptRaw, ...terminal } = frozen;
        if (canonicalJSON(submission.terminal) !== canonicalJSON(terminal) || submission.observation?.outcome !== "accepted"
          || submission.observation.responseRaw !== serverReceiptRaw) reject("review_unconfirmed");
        submission.acceptedAtMs = submission.observation.observedAtMs;
      }
      validateTerminal(attempt.reviewCorrection?.previous.terminal.historyRaw ?? last?.historyRaw ?? attempt.seed.historyRaw, frozen, true);
      if (attempt.reviews?.some(item => item.modelStepId === frozen.modelStepId || item.nativeTurnId === frozen.nativeTurnId)) reject("review_changed");
      (attempt.reviews ??= []).push(frozen); attempt.state = "start-intent";
      if (attempt.reviewCorrection?.sendIntentAtMs) {
        teamAcceptedReviewReceipt(frozen.serverReceiptRaw, frozen, attempt.seed.runId, attempt.seed.taskId);
        if (attempt.reportSuccessor?.previous.reviewCorrection) attempt.reportSuccessor.reviewAcceptedAtMs = submission!.acceptedAtMs;
        else attempt.reviewCorrection.reviewAcceptedAtMs = submission!.acceptedAtMs;
      }
      this.checkSecrets(attempt); fresh = true;
    });
    return fresh;
  }
  /** The original rejected report is a fact, not an ACK. Only the current live
   * owner may consume one correction intent; reopening cannot continue it. */
  recordFormatRejected(id: string, rejection: TeamRoleAttemptFormatRejection): boolean {
    if (!this.live.has(id)) reject("recovery_required");
    let admitted = false;
    this.change(id, attempt => {
      const frozen = clone(rejection);
      validateFormatRejection(attempt, frozen);
      frozen.issues = frozen.issues.map(issue => ({ path: redactDiagnosticString(issue.path), code: issue.code }));
      const previous = attempt.formatRejections?.at(-1);
      if (previous) {
        const { correctionAdmitted: _admitted, reviewCount: _reviews, ...original } = previous;
        if (canonicalJSON(original) === canonicalJSON(frozen)) return;
      }
      if (attempt.state !== "running" || attempt.terminal || attempt.stopped || !attempt.runtime || !sameRuntime(attempt.runtime, frozen)
        || (attempt.formatRejections?.length ?? 0) >= 2 || previous && (!previous.correctionAdmitted
          || previous.schemaDigest !== frozen.schemaDigest || previous.modelRequests >= frozen.modelRequests)
        || [...(attempt.reviews ?? []), ...(attempt.formatRejections ?? [])].some(item => item.modelStepId === frozen.modelStepId || item.nativeTurnId === frozen.nativeTurnId)) reject("format_rejection_invalid");
      validateRecoveryTerminal(previous?.historyRaw ?? attempt.reviews?.at(-1)?.historyRaw ?? attempt.seed.historyRaw, formatTerminal(frozen), false, true);
      admitted = !previous && frozen.correctionAllowed && frozen.remainingModelSteps > 0;
      (attempt.formatRejections ??= []).push({ ...frozen, correctionAdmitted: admitted, reviewCount: attempt.reviews?.length ?? 0 });
      if (admitted) attempt.state = "start-intent";
      this.checkSecrets(attempt);
    });
    return admitted;
  }
  recordRuntimeStopped(id: string, stopped: TeamRoleAttemptStop): void {
    this.change(id, attempt => {
      const frozen = clone(stopped);
      if (Object.keys(frozen).sort().join(",") !== "exitCode,nativeThreadId,observedAtMs,runtimeInstanceId,signal"
        || !(attempt.state === "running" || attempt.state === "start-intent" && (attempt.reviews?.length || attempt.formatRejections?.some(item => item.correctionAdmitted)))
        || !attempt.runtime || frozen.runtimeInstanceId !== attempt.runtime.runtimeInstanceId
        || frozen.nativeThreadId !== attempt.runtime.nativeThreadId || !Number.isSafeInteger(frozen.observedAtMs) || frozen.observedAtMs <= 0
        || (frozen.exitCode !== null && !Number.isSafeInteger(frozen.exitCode))
        || (frozen.signal !== null && (typeof frozen.signal !== "string" || !frozen.signal))
        || (frozen.exitCode === null && frozen.signal === null)) reject("stop_unverified");
      if (attempt.stopped && canonicalJSON(attempt.stopped) !== canonicalJSON(frozen)) reject("stop_changed");
      attempt.stopped = frozen; this.checkSecrets(attempt);
    });
    this.live.delete(id);
  }
  /** Final RoleResult only. Review continuation needs a separately indexed chain. */
  stageResult(id: string): TeamRoleAttemptReport {
    let report!: TeamRoleAttemptReport;
    this.change(id, attempt => {
      if ((attempt.state === "complete" || attempt.state === "report-acked") && attempt.report) { report = attempt.report; return; }
      if (attempt.state !== "running" || !attempt.terminal || !attempt.stopped || !attempt.grant) reject("result_unverified");
      this.checkSecrets(attempt);
      const terminal = attempt.terminal, b = attempt.grant.binding;
      const prefix = JSON.stringify({ grant_id: b.grantId, client_instance_id: b.clientInstanceId, model_step_id: terminal.modelStepId });
      const bodyRaw = prefix.slice(0, -1) + ',"result":' + terminal.resultRaw + "}";
      boundedJSON(bodyRaw);
      report = { kind: "role_result", bodyRaw, digest: teamBytesDigest(bodyRaw) };
      attempt.report = report; attempt.state = "complete";
      if (attempt.reportCorrection) { attempt.reportCorrection.state = "complete"; attempt.reportCorrection.modelStepId = terminal.modelStepId; }
    });
    return structuredClone(report);
  }
  ackReport(id: string, reportDigest: string, serverReceiptRaw: string): void {
    boundedJSON(serverReceiptRaw);
    this.change(id, attempt => {
      if (!attempt.report || attempt.report.digest !== reportDigest || !["complete", "report-acked"].includes(attempt.state)) reject("report_changed");
      const receipt = object(parseTeamJSON(serverReceiptRaw));
      if (receipt.success !== true) reject("report_unconfirmed");
      if (attempt.serverReceiptRaw !== undefined && attempt.serverReceiptRaw !== serverReceiptRaw) reject("receipt_changed");
      attempt.serverReceiptRaw = serverReceiptRaw; attempt.state = "report-acked"; this.checkSecrets(attempt);
    });
  }
  inspectStoppedSavedResult(id:string,receiptRaw:string):TeamSavedResultAcknowledgement {
    const attempt=this.read(id),intent=attempt?.acceptedReviewReport;
    if(!attempt||!intent||this.live.has(id))reject("saved_result_unverified");
    const raw=this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(intent.historyBindingId,intent.requestKey)?.observation_json;
    if(typeof raw!=="string")reject("saved_result_unverified");
    const result=inspectTeamSavedResultAcknowledgement(attempt,raw,receiptRaw);
    const history=object(boundedJSON(String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json)));
    if(history.binding!==intent.historyBindingId||history.pending!==intent.requestKey||history.pendingStepId!==result.modelStepId
      ||history.terminal!==false||history.nativeThread!==attempt.runtime?.nativeThreadId)reject("saved_result_changed");
    if(attempt.savedResultAcknowledgement&&canonicalJSON(attempt.savedResultAcknowledgement)!==canonicalJSON(result))reject("saved_result_changed");
    for(const sql of ["SELECT 1 FROM team_operations WHERE state NOT IN ('completed','failed') LIMIT 1","SELECT 1 FROM team_outbox WHERE status!='acked' LIMIT 1"])
      if(this.db.prepare(sql).get())reject("saved_result_unresolved_facts");
    return result;
  }
  adoptStoppedSavedResult(id:string,receiptRaw:string):void {
    const fact=this.inspectStoppedSavedResult(id,receiptRaw);
    this.change(id,attempt=>{attempt.savedResultAcknowledgement=clone(fact);this.checkSecrets(attempt)});
  }
  completeStoppedSavedResultHistory(id:string,historyRaw:string):string {
    const attempt=this.read(id),saved=attempt?.savedResultAcknowledgement;
    if(!attempt||!saved)return historyRaw;
    this.inspectStoppedSavedResult(id,saved.receiptRaw);
    const intent=attempt.acceptedReviewReport!;
    const observation=object(parseTeamJSON(String(this.db.prepare("SELECT observation_json FROM team_model_transport WHERE binding_id=? AND request_key=?").get(intent.historyBindingId,intent.requestKey)?.observation_json)));
    const response=completedTeamModelResponse(String(observation.body));
    if(teamBytesDigest(response.responseRaw)!==saved.responseSHA256)reject("saved_result_changed");
    const provider=String(this.db.prepare("SELECT state_json FROM team_provider_history WHERE binding_id=?").get(intent.historyBindingId)?.state_json);
    const completed=completeTeamSavedResultHistory(attempt.seed.historyRaw,provider,response.responseRaw,historyRaw);
    if(Buffer.byteLength(completed)>TEAM_HISTORY_BYTE_BUDGET)reject("history_too_large");
    return completed;
  }
  /** A delivery receipt may follow ordinary completion or a saved native failure.
   * Select the owner's validator without changing either execution history. */
  inspectStoppedDeliveredResult(id:string,receiptRaw:string):TeamRoleAttempt {
    const attempt=this.read(id);
    if(!attempt||this.live.has(id))reject("report_unconfirmed");
    if(attempt.state!=="complete"&&attempt.state!=="report-acked")
      return {...attempt,savedResultAcknowledgement:this.inspectStoppedSavedResult(id,receiptRaw)};
    if(attempt.cleanup?.state!=="complete"||attempt.cleanup.pending.length||attempt.cleanup.failed.length
      ||attempt.serverReceiptRaw!==undefined&&attempt.serverReceiptRaw!==receiptRaw)reject("report_unconfirmed");
    const acknowledged:TeamRoleAttempt={...attempt,state:"report-acked",serverReceiptRaw:receiptRaw};
    this.validateStoppedReportAcknowledged(acknowledged);
    return acknowledged;
  }
  adoptStoppedDeliveredResult(id:string,receiptRaw:string):void {
    const fact=this.inspectStoppedDeliveredResult(id,receiptRaw);
    if(fact.savedResultAcknowledgement)this.adoptStoppedSavedResult(id,receiptRaw);
    else this.ackReport(id,fact.report!.digest,receiptRaw);
  }
  /** Revalidate persisted completion before a caller considers logical lock
   * reconciliation. This is facts-only: it neither restores credentials nor
   * grants fresh/live permission to repeat an execution. */
  assertStoppedReportAcknowledged(id: string): void {
    const saved=this.read(id)?.savedResultAcknowledgement;
    if(saved){this.inspectStoppedSavedResult(id,saved.receiptRaw);return;}
    const row = this.db.prepare("SELECT * FROM team_role_attempts WHERE attempt_id=?").get(identifier(id));
    if (!row) reject("report_unconfirmed");
    parseTeamJSON(String(row.state_json));
    const attempt = this.decode(row);
    this.validateStoppedReportAcknowledged(attempt);
  }
  private validateStoppedReportAcknowledged(attempt:TeamRoleAttempt):void {
    if (attempt.state !== "report-acked") reject("report_unconfirmed");
    validateScope(attempt.scope); validateSeed(attempt.seed); identifier(attempt.threadGeneration);
    const runtime = validateRuntime(object(attempt.runtime) as TeamRoleAttemptRuntime);
    if (attempt.runtimeInstanceId !== runtime.runtimeInstanceId) reject("runtime_changed");
    const terminal = object(attempt.terminal) as TeamRoleAttemptTerminal;
    if (!sameRuntime(runtime, terminal)) reject("terminal_invalid");
    let prior = attempt.seed.historyRaw;
    if (attempt.reportCorrection) {
      const rejected = attempt.reportRejections?.[0];
      if (attempt.reportCorrection.state !== "complete" || !rejected || attempt.reportRejections?.length !== 1
        || rejected.report.digest !== attempt.reportCorrection.originalReportDigest || attempt.reviews?.length || attempt.formatRejections?.length)
        reject("report_correction_unverified");
      validateRecoveryTerminal(prior, rejected.terminal, false); prior = rejected.terminal.historyRaw;
    }
    const turns = new Set<string>(), steps = new Set<string>();
    const acceptedReport = attempt.acceptedReviewReport;
    if (acceptedReport) {
      verifyTeamAcceptedReviewReportGrant(attempt.grant!.grantSnapshot, attempt);
      if (!acceptedReport.activatedAtMs || !acceptedReport.sendIntentAtMs || !acceptedReport.proposal || !acceptedReport.preparation
        || !sameRuntime(acceptedReport.proposal.runtime, runtime) || acceptedReport.previous.runtime.nativeThreadId !== runtime.nativeThreadId
        || acceptedReport.preparation.grant.binding.grantId !== attempt.grant!.binding.grantId
        || canonicalJSON(acceptedReport.previous.terminal) !== canonicalJSON(attempt.reviews?.at(-1))) reject("accepted_review_unverified");
    }
    if (attempt.reviews !== undefined && !Array.isArray(attempt.reviews)) reject("review_unconfirmed");
    for (const review of attempt.reviews ?? []) {
      validateRecoveryTerminal(prior, review, true);
      if (review.runtimeInstanceId !== (acceptedReport?.previous.runtime.runtimeInstanceId ?? runtime.runtimeInstanceId) || review.nativeThreadId !== runtime.nativeThreadId
        || turns.has(review.nativeTurnId) || steps.has(review.modelStepId)
        || object(boundedJSON(review.serverReceiptRaw)).success !== true) reject("review_unconfirmed");
      turns.add(review.nativeTurnId); steps.add(review.modelStepId); prior = review.historyRaw;
    }
    if (attempt.formatRejections !== undefined && (!Array.isArray(attempt.formatRejections) || attempt.formatRejections.length !== 1)) reject("format_rejection_invalid");
    for (const rejected of attempt.formatRejections ?? []) {
      const { correctionAdmitted, reviewCount, ...input } = rejected;
      validateFormatRejection(attempt, input);
      if (Object.keys(rejected).sort().join(",") !== "correctionAdmitted,correctionAllowed,historyRaw,issues,modelRequests,modelStepId,nativeThreadId,nativeTurnId,remainingModelSteps,responseRaw,resultRaw,reviewCount,runtimeInstanceId,schemaDigest"
        || correctionAdmitted !== true || !input.correctionAllowed || input.remainingModelSteps < 1 || reviewCount !== (attempt.reviews?.length ?? 0)
        || rejected.runtimeInstanceId !== runtime.runtimeInstanceId || rejected.nativeThreadId !== runtime.nativeThreadId
        || turns.has(rejected.nativeTurnId) || steps.has(rejected.modelStepId)) reject("format_rejection_invalid");
      validateRecoveryTerminal(prior, formatTerminal(input), false, true);
      turns.add(rejected.nativeTurnId); steps.add(rejected.modelStepId); prior = rejected.historyRaw;
    }
    validateRecoveryTerminal(prior, terminal, false);
    if (turns.has(terminal.nativeTurnId) || steps.has(terminal.modelStepId)) reject("terminal_invalid");
    const stopped = object(attempt.stopped) as TeamRoleAttemptStop;
    if (Object.keys(stopped).sort().join(",") !== "exitCode,nativeThreadId,observedAtMs,runtimeInstanceId,signal"
      || stopped.runtimeInstanceId !== runtime.runtimeInstanceId || stopped.nativeThreadId !== runtime.nativeThreadId
      || !Number.isSafeInteger(stopped.observedAtMs) || stopped.observedAtMs <= 0
      || (stopped.exitCode !== null && !Number.isSafeInteger(stopped.exitCode))
      || (stopped.signal !== null && (typeof stopped.signal !== "string" || !stopped.signal))
      || (stopped.exitCode === null && stopped.signal === null)) reject("stop_unverified");
    const binding = validateRecoveryGrant(attempt);
    const report = object(attempt.report) as TeamRoleAttemptReport;
    if (Object.keys(report).sort().join(",") !== "bodyRaw,digest,kind" || report.kind !== "role_result") reject("report_changed");
    boundedJSON(report.bodyRaw);
    let resultRaw: string | undefined;
    const body = object(parseTeamJSON(report.bodyRaw, (path, raw) => { if (path.length === 1 && path[0] === "result") resultRaw = raw; }));
    if (Object.keys(body).sort().join(",") !== "client_instance_id,grant_id,model_step_id,result"
      || report.digest !== teamBytesDigest(report.bodyRaw) || body.grant_id !== binding.grantId
      || body.client_instance_id !== binding.clientInstanceId || body.model_step_id !== terminal.modelStepId
      || resultRaw !== extractTeamRoleReportJSON(terminal.resultRaw)) reject("report_changed");
    if (object(boundedJSON(attempt.serverReceiptRaw!)).success !== true) reject("report_unconfirmed");
  }
  markUnknown(id: string): void {
    this.change(id, attempt => {
      if (["complete", "report-acked"].includes(attempt.state)) reject("result_already_complete");
      attempt.state = "unknown";
    });
    this.fresh.delete(id);
    this.live.delete(id);
  }
  recordCleanup(id: string, fact: TeamRoleCleanupFact): void {
    this.change(id, attempt => {
      const value = clone(fact), parts = ["renewal", "file_brokers", "runtime"];
      if (Object.keys(value).sort().join(",") !== (value.runtimeExit ? "deadlineAtMs,failed,pending,reason,runtimeExit,schema,startedAtMs,state" : "deadlineAtMs,failed,pending,reason,schema,startedAtMs,state")
        || value.schema !== "team-role-cleanup/v1" || !["complete", "unknown"].includes(value.state)
        || !Number.isSafeInteger(value.startedAtMs) || value.startedAtMs <= 0 || value.deadlineAtMs - value.startedAtMs !== TEAM_ROLE_CLEANUP_MS
        || !Array.isArray(value.pending) || !Array.isArray(value.failed)
        || [...value.pending, ...value.failed].some(part => !parts.includes(part))
        || new Set([...value.pending, ...value.failed]).size !== value.pending.length + value.failed.length
        || !["joined", "deadline", "failed", "exit_unobserved"].includes(value.reason)
        || (value.state === "complete") !== (value.reason === "joined")
        || value.state === "complete" && (value.pending.length > 0 || value.failed.length > 0 || !value.runtimeExit)
        || value.runtimeExit && (Object.keys(value.runtimeExit).sort().join(",") !== "exitCode,observedAtMs,runtimeInstanceId,signal"
          || value.runtimeExit.runtimeInstanceId !== attempt.runtimeInstanceId || !Number.isSafeInteger(value.runtimeExit.observedAtMs) || value.runtimeExit.observedAtMs <= 0
          || value.runtimeExit.exitCode !== null && !Number.isSafeInteger(value.runtimeExit.exitCode)
          || value.runtimeExit.signal !== null && (typeof value.runtimeExit.signal !== "string" || !value.runtimeExit.signal)
          || value.runtimeExit.exitCode === null && value.runtimeExit.signal === null)) reject("cleanup_invalid");
      if (attempt.cleanup && canonicalJSON(attempt.cleanup) !== canonicalJSON(value)) reject("cleanup_changed");
      // Whitelisted original facts require no decrypted/revived grant after logout.
      attempt.cleanup = value;
    });
  }

  private slot(key: Pick<TeamRoleAttemptSeed, "runId" | "taskId" | "runVersion" | "workerEpoch">): string {
    // Auth connection generations do not create a new execution slot on restart.
    const { authGeneration: _generation, ...stable } = this.scope;
    return digest([stable, key.runId, key.taskId, key.runVersion, key.workerEpoch]);
  }
  private decode(row: Record<string, unknown>): TeamRoleAttempt {
    if (row.scope_digest !== this.scopeDigest) reject("scope_changed");
    const attempt = JSON.parse(String(row.state_json)) as TeamRoleAttempt;
    if (attempt.id !== row.attempt_id || digest(attempt.scope) !== this.scopeDigest
      || digest(attempt.seed) !== row.seed_digest || this.slot(attempt.seed) !== row.slot_key) reject("journal_corrupt");
    return attempt;
  }
  private change(id: string, apply: (attempt: TeamRoleAttempt) => void): void {
    sqliteTransaction(this.db, () => {
      const row = this.db.prepare("SELECT * FROM team_role_attempts WHERE attempt_id=?").get(identifier(id));
      if (!row) reject("not_found");
      const attempt = this.decode(row); apply(attempt);
      const raw = JSON.stringify(attempt);
      this.db.prepare("UPDATE team_role_attempts SET state_json=? WHERE attempt_id=? AND state_json=?").run(raw, id, row.state_json);
      if (this.db.prepare("SELECT state_json FROM team_role_attempts WHERE attempt_id=?").get(id)?.state_json !== raw) reject("conflict");
    });
  }
  private checkSecrets(attempt: TeamRoleAttempt): void {
    if (!attempt.grant) reject("grant_invalid");
    const tokens: string[] = [];
    try {
      for (const grant of [attempt.grant, attempt.reportCorrection?.originalGrant, attempt.reportCorrection?.grant, attempt.notForwardedResume?.previous?.grant,
        ...(attempt.reportSuccessor?.unreservedRenewalHistory ?? []).flatMap(row=>[row.renewal.grant,row.renewal.execution?.previous.grant,row.renewal.previousStopped?.grant]),
        ...(attempt.reportSuccessor?.unsentRetries??[]).map(row=>row.previous.grant),attempt.reportSuccessor?.unreservedRenewal?.previousStopped?.grant,
        attempt.reportSuccessor?.previous.grant, attempt.reportSuccessor?.preparation?.grant, attempt.reportSuccessor?.unreservedRenewal?.grant, attempt.reportSuccessor?.unreservedRenewal?.execution?.previous.grant,
        attempt.reviewCorrection?.previous.grant, attempt.reviewCorrection?.preparation?.grant,
        attempt.acceptedReviewReport?.previous.grant, attempt.acceptedReviewReport?.preparation?.grant]) if (grant) {
        const credential = this.protectedGrants.restore(grant.reference.ref, grant.binding);
        if (!credential?.token) reject("grant_unavailable");
        tokens.push(credential.token);
      }
      if (attempt.reportSuccessor?.leaseRequests?.length || attempt.reportSuccessor?.unreservedRenewal || attempt.reportSuccessor?.unsentRetry) {
        const intent = attempt.reportSuccessor, prior = intent.previous.grant;
        const original = this.protectedGrants.restore(prior.reference.ref, prior.binding);
        if (!original?.token) reject("grant_unavailable");
        const initialKey=intent.unsentRetries?.[0]?.previousRequestKey??intent.requestKey;
        for (const lease of intent.leaseRequests ?? []) tokens.push(teamReportSuccessorLeaseToken(original.token, attempt.id, initialKey, lease.predecessorGrantId));
        if (intent.unreservedRenewal) tokens.push(teamReportSuccessorLeaseToken(original.token, attempt.id, intent.requestKey, intent.unreservedRenewal.predecessorGrantId));
        for (const row of intent.unreservedRenewalHistory ?? []) tokens.push(teamReportSuccessorLeaseToken(original.token, attempt.id, row.requestKey??initialKey, row.renewal.predecessorGrantId));
        for(const retry of [...(intent.unsentRetries??[]),...(intent.unsentRetry?[intent.unsentRetry]:[])])
          tokens.push(teamReportSuccessorLeaseToken(original.token,attempt.id,retry.newRequestKey,retry.predecessorGrantId));
      }
    } catch { return reject("grant_unavailable"); }
    const inspect = (value: unknown): void => {
      if (typeof value === "string") { if (tokens.some(token => value.includes(token))) reject("credential_in_fact"); }
      else if (Array.isArray(value)) value.forEach(inspect);
      else if (value && typeof value === "object") for (const [key, child] of Object.entries(value)) { inspect(key); inspect(child); }
    };
    inspect(attempt);
    // Raw JSON may hide a token behind unicode escapes; inspect parsed values too.
    for (const raw of [attempt.seed.bundleRaw, attempt.seed.historyRaw, attempt.terminal?.responseRaw,
      attempt.terminal?.historyRaw, attempt.terminal?.resultRaw, attempt.report?.bodyRaw, attempt.serverReceiptRaw, attempt.savedResultAcknowledgement?.receiptRaw, attempt.savedResultAcknowledgement?.resultRaw, attempt.reportSuccessor?.proposal?.bodyRaw, attempt.reportSuccessor?.previous.historyRaw,
      ...(attempt.reviews ?? []).flatMap(review => [review.responseRaw, review.historyRaw, review.resultRaw, review.serverReceiptRaw]),
      ...(attempt.reviewSubmissions ?? []).flatMap(item => [item.terminal.responseRaw, item.terminal.historyRaw, item.terminal.resultRaw, item.bodyRaw]),
      ...(attempt.reviewCorrection ? [attempt.reviewCorrection.previous.terminal.responseRaw, attempt.reviewCorrection.previous.terminal.historyRaw,
        attempt.reviewCorrection.previous.terminal.resultRaw, attempt.reviewCorrection.control.rejectionResponseRaw, attempt.reviewCorrection.sourceHistoryRaw] : []),
      ...(attempt.acceptedReviewReport ? [attempt.acceptedReviewReport.previous.terminal.responseRaw, attempt.acceptedReviewReport.previous.terminal.historyRaw,
        attempt.acceptedReviewReport.previous.terminal.resultRaw, attempt.acceptedReviewReport.previous.terminal.serverReceiptRaw, attempt.acceptedReviewReport.sourceHistoryRaw] : []),
      ...(attempt.reportSuccessor?.unsentRetries??[]).map(row=>row.previous.historyRaw),
      ...(attempt.formatRejections ?? []).flatMap(rejected => [rejected.responseRaw, rejected.historyRaw, rejected.resultRaw])]) if (raw) inspect(boundedJSON(raw));
    for (const rejected of attempt.reportRejections ?? []) for (const raw of [rejected.responseRaw, rejected.report.bodyRaw,
      rejected.terminal.historyRaw, rejected.terminal.responseRaw, rejected.terminal.resultRaw]) inspect(boundedJSON(raw));
    for (const submission of [...(attempt.reviewSubmissions ?? []), ...(attempt.stoppedReviewDeliveries ?? [])]) if (submission.observation) {
      let parsed: unknown;
      try { parsed = boundedJSON(submission.observation.responseRaw); } catch { /* Unknown non-JSON response is retained verbatim. */ }
      inspect(parsed);
    }
  }
}

function validateScope(value: TeamRoleAttemptScope): TeamRoleAttemptScope {
  const scope = clone(value);
  const keys = ["accountScope", "authGeneration", "workspaceId", "workspaceEpoch", "physicalWorkspaceId", "projectKey", "clientInstanceId"];
  if (Object.keys(scope).length !== keys.length || keys.some(key => !Object.hasOwn(scope, key))) reject("scope_invalid");
  for (const [key, part] of Object.entries(scope)) {
    if (key === "authGeneration") revision(part);
    else if (key === "accountScope" || key === "physicalWorkspaceId") { if (typeof part !== "string" || !/^[a-f0-9]{64}$/.test(part)) reject("scope_invalid"); }
    else identifier(part);
  }
  return scope;
}
function validateSeed(value: TeamRoleAttemptSeed): TeamRoleAttemptSeed {
  const seed = clone(value);
  identifier(seed.runId); identifier(seed.taskId); identifier(seed.role); revision(seed.runVersion); revision(seed.workerEpoch);
  if (Object.keys(seed).sort().join(",") !== "bundleRaw,historyRaw,role,runId,runVersion,taskId,workerEpoch") reject("seed_invalid");
  historyItems(seed.historyRaw);
  const bundle = object(boundedJSON(seed.bundleRaw)), { bundle_digest: bundleDigest, ...content } = bundle;
  if (bundle.run_id !== seed.runId || bundle.task_id !== seed.taskId || bundle.ready !== true || bundleDigest !== digest(content)) reject("bundle_invalid");
  return seed;
}
function validateRuntime(value: TeamRoleAttemptRuntime): TeamRoleAttemptRuntime {
  if (Object.keys(value).sort().join(",") !== "nativeThreadId,nativeTurnId,runtimeInstanceId") reject("runtime_changed");
  identifier(value.runtimeInstanceId); identifier(value.nativeThreadId); identifier(value.nativeTurnId); return clone(value);
}
function formatTerminal(value: TeamRoleAttemptFormatRejection): TeamRoleAttemptTerminal {
  const { schemaDigest: _schema, issues: _issues, correctionAllowed: _allowed, modelRequests: _requests, remainingModelSteps: _remaining, ...terminal } = value;
  return terminal;
}
function validateFormatRejection(attempt: TeamRoleAttempt, value: TeamRoleAttemptFormatRejection): void {
  const bundle = object(boundedJSON(attempt.seed.bundleRaw));
  if (Object.keys(value).sort().join(",") !== "correctionAllowed,historyRaw,issues,modelRequests,modelStepId,nativeThreadId,nativeTurnId,remainingModelSteps,responseRaw,resultRaw,runtimeInstanceId,schemaDigest"
    || !/^[a-f0-9]{64}$/.test(value.schemaDigest) || !bundle.role_result_json_schema || digest(bundle.role_result_json_schema) !== value.schemaDigest
    || typeof value.correctionAllowed !== "boolean" || !Number.isSafeInteger(value.modelRequests) || value.modelRequests < 1
    || !Number.isSafeInteger(value.remainingModelSteps) || value.remainingModelSteps < 0
    || !Number.isSafeInteger(bundle.remaining_model_steps) || value.modelRequests + value.remainingModelSteps !== bundle.remaining_model_steps
    || !Array.isArray(value.issues) || value.issues.length < 1 || value.issues.length > 32
    || value.issues.some(issue => !issue || Object.keys(issue).sort().join(",") !== "code,path" || typeof issue.path !== "string"
      || issue.path.length > 512 || !/^(?:\/(?:[^~\/]|~[01])*)*$/.test(issue.path)
      || !["type", "const", "enum", "required", "additional_property", "min_items"].includes(issue.code))) reject("format_rejection_invalid");
}
function validateRecoveryTerminal(prefix: string, terminal: TeamRoleAttemptTerminal, review: boolean, formatRejected = false): void {
  const value = object(terminal);
  const keys = "historyRaw,modelStepId,nativeThreadId,nativeTurnId,responseRaw,resultRaw,runtimeInstanceId" + (review ? ",serverReceiptRaw" : "");
  if (Object.keys(value).sort().join(",") !== keys || !/^[a-f0-9]{32}$/.test(value.modelStepId)) reject("terminal_invalid");
  identifier(value.runtimeInstanceId); identifier(value.nativeThreadId); identifier(value.nativeTurnId);
  validateTerminal(prefix, terminal, review, formatRejected);
  const response = object(boundedJSON(terminal.responseRaw));
  const text = response.output.filter((item: Record<string, unknown>) => item?.type === "message" && item.role === "assistant")
    .flatMap((item: Record<string, any>) => Array.isArray(item.content) ? item.content.filter((part: Record<string, unknown>) => part.type === "output_text").map((part: Record<string, unknown>) => part.text) : []);
  // Older pure-JSON reports retained their surrounding ASCII whitespace.
  // validateTerminal already proved the full result is a strict object.
  if (text.join("") !== terminal.resultRaw && extractTeamRoleReportJSON(text.join("")) !== terminal.resultRaw) reject("result_changed");
}
function validateRecoveryGrant(attempt: TeamRoleAttempt): TeamProtectedGrantBinding {
  const grant = object(attempt.grant), binding = object(grant.binding) as TeamProtectedGrantBinding;
  const reference = object(grant.reference), snapshot = object(grant.grantSnapshot);
  for (const key of Object.keys(attempt.scope) as (keyof TeamRoleAttemptScope)[]) if (binding[key] !== attempt.scope[key]) reject("grant_invalid");
  for (const key of ["runId", "taskId", "runVersion", "workerEpoch", "role"] as const) if (binding[key] !== attempt.seed[key]) reject("grant_invalid");
  const bundle = object(boundedJSON(attempt.seed.bundleRaw)), role = object(bundle.role_snapshot);
  // A completed review successor remains immutable history. Its presence does
  // not turn the next accepted-review report grant into a successor grant.
  const acceptedReport = (snapshot.report_correction as Record<string, unknown> | undefined)?.schema === TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA;
  const successor = !acceptedReport && attempt.reportSuccessor?.activatedAtMs ? verifyTeamReportSuccessorGrant(snapshot, attempt, attempt.reportSuccessor, "active") : undefined;
  const correction = !successor && (attempt.reportCorrection?.originalGrant || ["team-review-decision-correction/v1",TEAM_ACCEPTED_REVIEW_REPORT_SCHEMA].includes(String((snapshot.report_correction as Record<string, unknown> | undefined)?.schema)))
    ? verifyTeamReportCorrectionGrant(snapshot, attempt) : undefined;
  const authority = teamTransportRecoveryAuthority(snapshot.transport_recovery);
  let transport;
  if (authority?.schema === TEAM_COMPLETED_RESPONSE_SCHEMA || authority?.schema === TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA) {
    if (!teamCompletedResponseDelivery(attempt, teamCompletedResponseDescriptor(authority.completed_response))?.activatedAtMs) reject("grant_invalid");
    const current = attempt.notForwardedResume;
    // An interrupted successor can retain the preceding completed-tool grant
    // after persisting the new refund intent. Verify that exact saved grant
    // against the history entry it was issued for.
    const archived = authority.schema === TEAM_COMPLETED_RESPONSE_SCHEMA && current && !current.activatedAtMs
      && current.recoveryKey !== authority.recovery_key
      ? (attempt.failedRecoveryHistory ?? []).filter(entry => entry.intent.activatedAtMs
        && entry.intent.recoveryKey === authority.recovery_key
        && entry.supersededByEvidenceDigest === current.receipt.evidence_digest
        && canonicalJSON(entry.grant) === canonicalJSON(grant))
      : [];
    if (archived.length > 1) reject("grant_invalid");
    transport = verifyTeamCompletedResponseGrant(snapshot,
      archived.length === 1 ? { ...attempt, notForwardedResume: archived[0].intent } : attempt, "active");
  } else if (authority?.schema === "team-role-delivered-rejection-continuation/v1") {
    if (!attempt.deliveredRejectionResume?.activatedAtMs) reject("grant_invalid");
    transport = verifyTeamDeliveredRejectionGrant(snapshot, attempt, "active");
  } else if (authority) {
    const intent = [attempt.notForwardedResume, ...(attempt.failedRecoveryHistory ?? []).map(v => v.intent)]
      .find(v => v?.activatedAtMs && v.recoveryKey === authority.recovery_key);
    if (!intent) reject("grant_invalid");
    transport = verifyTeamTransportRecoveryGrant(snapshot, { ...attempt, notForwardedResume: intent }, intent, "active");
  }
  const generation = successor ? teamReportSuccessorGrantGeneration(attempt, successor, binding.grantId)
    : correction ? teamReportCorrectionGrantGeneration(attempt, correction, binding.grantId)
    : transport ? teamTransportRecoveryGrantGeneration(attempt, transport, binding.grantId) : attempt.threadGeneration;
  const legacyGeneration = correction && teamReportCorrectionGrantGeneration(attempt, correction);
  if ((binding.threadGeneration !== generation && binding.threadGeneration !== legacyGeneration) || binding.bundleDigest !== bundle.bundle_digest
    || binding.model !== role.effective_model || binding.reasoningEffort !== role.reasoning_effort
    || reference.bindingDigest !== digest(binding)) reject("grant_invalid");
  identifier(binding.grantId);
  if (typeof binding.capabilitiesDigest !== "string" || !/^[a-f0-9]{64}$/.test(binding.capabilitiesDigest)) reject("grant_invalid");
  for (const values of [binding.allowedTools, binding.writePaths]) if (!Array.isArray(values)
    || values.some(value => typeof value !== "string" || !value) || new Set(values).size !== values.length) reject("grant_invalid");
  const slot = ["team-protected-grant/v1", binding.accountScope, binding.workspaceId, binding.workspaceEpoch,
    binding.clientInstanceId, binding.runId, binding.taskId, binding.threadGeneration];
  if (Object.keys(reference).sort().join(",") !== "bindingDigest,ref" || reference.ref !== "team-grant-v1:" + digest(slot)) reject("grant_invalid");
  for (const [key, expected] of Object.entries({ run_id: binding.runId, task_id: binding.taskId, grant_id: binding.grantId,
    client_instance_id: binding.clientInstanceId, workspace_id: binding.workspaceId, workspace_epoch: binding.workspaceEpoch,
    run_version: binding.runVersion, worker_epoch: binding.workerEpoch, model: binding.model, reasoning_effort: binding.reasoningEffort,
    bundle_digest: binding.bundleDigest, capabilities_digest: binding.capabilitiesDigest, allowed_tools: binding.allowedTools, write_paths: binding.writePaths })) {
    if (!Object.hasOwn(snapshot, key) || canonicalJSON(snapshot[key]) !== canonicalJSON(expected)) reject("grant_invalid");
  }
  if (!Number.isSafeInteger(snapshot.expires_at) || Number(snapshot.expires_at) <= 0) reject("grant_invalid");
  forbidCredentialKeys(snapshot); return binding;
}
function validateTerminal(prefixRaw: string, terminal: TeamRoleAttemptTerminal, review: boolean, formatRejected = false): void {
  const response = object(boundedJSON(terminal.responseRaw)), result = object(boundedJSON(terminal.resultRaw));
  const isReview = typeof result.submission_id === "string" && typeof result.decision === "string";
  // Rejected output may itself have a review shape. Preserve it only as a
  // rejection fact; terminal and accepted-review paths retain their own gate.
  if (!formatRejected && isReview !== review) reject(review ? "review_invalid" : "review_recovery_unsupported");
  if (response.status !== "completed" || !Array.isArray(response.output) || !response.output.length) reject("terminal_invalid");
  const output: Record<string, any>[] = response.output;
  const text = output.filter(item => item?.type === "message" && item.role === "assistant")
    .flatMap(item => Array.isArray(item.content) ? item.content.filter((part: Record<string, unknown>) => part.type === "output_text").map((part: Record<string, unknown>) => part.text) : []);
  if (text.some(part => typeof part !== "string") || canonicalJSON(boundedJSON(extractTeamRoleReportJSON(text.join("")))) !== canonicalJSON(result)) reject("result_changed");
  const prefix = historyItems(prefixRaw), history = historyItems(terminal.historyRaw);
  if (history.length < prefix.length || prefix.some((item, index) => item !== history[index])) reject("history_changed");
  const outputs: string[] = [];
  parseTeamJSON(terminal.responseRaw, (path, raw) => { if (path.length === 2 && path[0] === "output") outputs.push(raw); });
  if (outputs.length > history.length - prefix.length || outputs.some((item, index) => item !== history[history.length - outputs.length + index])) reject("history_changed");
  const calls = new Set<string>(), results = new Set<string>();
  for (const raw of history) {
    const item = object(parseTeamJSON(raw));
    if (item.type === "function_call") { identifier(item.call_id); if (calls.has(item.call_id)) reject("tool_history_invalid"); calls.add(item.call_id); }
    if (item.type === "function_call_output") { identifier(item.call_id); if (!calls.has(item.call_id) || results.has(item.call_id)) reject("tool_history_invalid"); results.add(item.call_id); }
  }
  if (calls.size !== results.size) reject("tool_history_incomplete");
}
function historyItems(raw: string): string[] {
  const items: string[] = [];
  if (typeof raw !== "string" || Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET) reject("raw_too_large");
  const value = parseTeamJSON(raw, (path, value) => { if (path.length === 1) items.push(value); });
  if (!Array.isArray(value)) reject("history_invalid"); return items;
}
function boundedJSON(raw: string): unknown {
  if (typeof raw !== "string" || Buffer.byteLength(raw) > TEAM_HISTORY_BYTE_BUDGET) reject("raw_too_large");
  return parseTeamJSON(raw);
}
function forbidCredentialKeys(value: unknown): void {
  if (Array.isArray(value)) value.forEach(forbidCredentialKeys);
  else if (value && typeof value === "object") for (const [key, child] of Object.entries(value)) {
    if (/^(?:token|grant_token|authorization|access_token|refresh_token)$/i.test(key)) reject("credential_in_fact");
    forbidCredentialKeys(child);
  }
}
function sameRuntime(left: TeamRoleAttemptRuntime, right: TeamRoleAttemptRuntime): boolean {
  return left.runtimeInstanceId === right.runtimeInstanceId && left.nativeThreadId === right.nativeThreadId && left.nativeTurnId === right.nativeTurnId;
}
function object(value: unknown): Record<string, any> {
  if (!value || typeof value !== "object" || Array.isArray(value)) reject("fact_invalid"); return value as Record<string, any>;
}
function identifier(value: unknown): string {
  if (typeof value !== "string" || !/^[A-Za-z0-9_.:-]{1,128}$/.test(value)) reject("identity_invalid");
  return value;
}
function revision(value: unknown): void { if (!Number.isSafeInteger(value) || Number(value) < 0) reject("identity_invalid"); }
function digest(value: unknown): string { return teamBytesDigest(canonicalJSON(value)); }
function clone<T>(value: T): T { return JSON.parse(canonicalJSON(value)) as T; }
function reject(code: string): never { throw new Error("team_role_attempt_" + code); }

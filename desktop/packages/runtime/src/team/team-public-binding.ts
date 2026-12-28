import { readFileSync, statSync } from "node:fs";
import { isAbsolute, relative } from "node:path";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import { isPublicTeamModel } from "./public-team-turn-adapter";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { resolvePhysicalWorkspace, type PhysicalWorkspace } from "./team-workspace-lock";
import type { TeamSystemPauseResumeProof } from "./team-handoff-ack-recovery";
import { readCompletedSourceIDsPauseBinding } from "./team-completed-source-ids-recovery";
import { TEAM_VERIFIED_FAILURE_RECEIPT, type TeamNotForwardedRecoveryControl } from "./team-not-forwarded-recovery";
import { teamCompletedResponseDescriptor, type TeamCompletedResponseControl } from "./team-completed-response-delivery";
import {teamDeliveredRejectionDescriptor,teamDeliveredRejectionPreparedPredecessor} from "./team-delivered-rejection-continuation";
import type { TeamReviewCorrectionControl } from "./team-review-correction";
import type { TeamAcceptedReviewReportControl } from "./team-accepted-review-report";
import { isTeamReviewSuccessor, type TeamReportSuccessorControl } from "./team-report-successor";

export interface PublicTeamNativeIntent {
  requestId: string; threadId: string; model: string; input: readonly unknown[]; cwd?: string;
}
export interface PublicTeamBinding extends PublicTeamNativeIntent {
  readonly originalRunResume?: { readonly runId: string; readonly reviewCorrectionSuccessor?: TeamReportSuccessorControl; readonly reviewCorrection?: TeamReviewCorrectionControl; readonly acceptedReviewReport?: TeamAcceptedReviewReportControl; readonly reportCorrectionAttemptId?: string; readonly reportCorrectionCompletionBoundary?: "source_handoff_ack"; readonly reportSuccessorReceipt?: Record<string, unknown>; readonly reportRejection?: TeamOriginalReportRejection; readonly systemPauseResume?: TeamSystemPauseResumeProof; readonly roleNotForwardedRecovery?: TeamNotForwardedRecoveryControl; readonly roleCompletedResponseRecovery?: TeamCompletedResponseControl };
  readonly ownerScope: TeamOwnerScopeSnapshot;
  readonly physical: PhysicalWorkspace;
  readonly rolloutPath: string;
  readonly clientTurnId: string;
  readonly nativeTurnId: string;
  readonly assertNativeCapability?: () => void;
}
export interface TeamOriginalReportRejection { readonly reportDigest: string; readonly status: 422; readonly bodyRaw: string }
declare const originalRunResumeControlBrand: unique symbol;
/** Opaque process-local permission minted only by the explicit product action. */
export interface PublicTeamOriginalRunResumeControl { readonly [originalRunResumeControlBrand]: true }
interface OriginalRunResumeControl {
  intent: PublicTeamNativeIntent; runId: string; ownerScope: TeamOwnerScopeSnapshot; bridgeIdentity: object; reportCorrectionAttemptId?: string; reportCorrectionCompletionBoundary?: "source_handoff_ack"; reportSuccessorReceipt?: Record<string, unknown>; reportRejection?: TeamOriginalReportRejection; systemPauseResume?: TeamSystemPauseResumeProof;
  roleNotForwardedRecovery?: TeamNotForwardedRecoveryControl;
  roleCompletedResponseRecovery?: TeamCompletedResponseControl;
  reviewCorrection?: TeamReviewCorrectionControl;
  reviewCorrectionSuccessor?: TeamReportSuccessorControl;
  acceptedReviewReport?: TeamAcceptedReviewReportControl;
}
interface PendingIntent { intent: PublicTeamNativeIntent & Pick<PublicTeamBinding, "originalRunResume">; scope: Promise<TeamOwnerScopeSnapshot>; bridgeIdentity: object; nativeTurnId?: string; turnReady: Promise<void>; notifyTurn(): void; assertNativeCapability?: () => void }

/** The trusted local IPC observation is the only admission source. HTTP body
 * workspace fields, selected DOM labels and the latest global thread are not.
 */
export class TeamPublicBindingRegistry {
  private intents = new Map<string, PendingIntent>();
  private originalRunResumeControls = new WeakMap<object, OriginalRunResumeControl>();
  constructor(private readonly ports: {
    nativeHome: string;
    currentBridge(): { identity: object; scope(): Promise<TeamOwnerScopeSnapshot>; assertScope(scope: TeamOwnerScopeSnapshot): void };
    resolveRollout(threadId: string): Promise<string | null>;
  }) {}
  originalRunResumeControl(intent: PublicTeamNativeIntent, runId: string, ownerScope: TeamOwnerScopeSnapshot,
    correction?: { reportCorrectionAttemptId: string; reportRejection?: TeamOriginalReportRejection; reportSuccessorReceipt?: Record<string, unknown>; completionBoundary?: "source_handoff_ack" },
    systemPauseResume?:TeamSystemPauseResumeProof, roleNotForwardedRecovery?: TeamNotForwardedRecoveryControl,
    roleCompletedResponseRecovery?: TeamCompletedResponseControl, reviewCorrection?: TeamReviewCorrectionControl,
    acceptedReviewReport?: TeamAcceptedReviewReportControl, reviewCorrectionSuccessor?: TeamReportSuccessorControl): PublicTeamOriginalRunResumeControl {
    const frozen = nativeIntent(intent);
    if (!isPublicTeamModel(frozen.model) || !/^[a-f0-9]{32}$/.test(runId)) throw new Error("team_original_resume_control_invalid");
    const bridge = this.ports.currentBridge(); bridge.assertScope(ownerScope);
    const control = Object.freeze({}) as PublicTeamOriginalRunResumeControl;
    if (reviewCorrection) {
      teamIdentifier(reviewCorrection.attemptId);
      if (correction || systemPauseResume || roleNotForwardedRecovery || roleCompletedResponseRecovery || acceptedReviewReport
        || Buffer.byteLength(canonicalJSON(reviewCorrection)) > 32768) throw Error("team_review_correction_control_invalid");
    }
    if (reviewCorrectionSuccessor) {
      const receipt=reviewCorrectionSuccessor.receipt,result=receipt.result as Record<string,unknown>;
      if (!reviewCorrection || reviewCorrectionSuccessor.attemptId!==reviewCorrection.attemptId || reviewCorrectionSuccessor.resumePreparedGrantId
        || Object.keys(reviewCorrectionSuccessor).sort().join(',')!=='attemptId,receipt'
        || !isTeamReviewSuccessor(receipt) || result.run_id!==runId || typeof receipt.proof!=='string'
        || result.original_report_model_step_id!==reviewCorrection.originalModelStepId || result.original_report_digest!==reviewCorrection.originalReviewDigest
        || teamBytesDigest(receipt.proof)!==result.evidence_digest || Buffer.byteLength(canonicalJSON(receipt))>65536)
        throw Error('team_review_correction_control_invalid');
    }
    if (acceptedReviewReport) {
      teamIdentifier(acceptedReviewReport.attemptId);
      if (correction || systemPauseResume || roleNotForwardedRecovery || roleCompletedResponseRecovery
        || Buffer.byteLength(canonicalJSON(acceptedReviewReport)) > 32768) throw Error("team_review_correction_control_invalid");
    }
    if (roleCompletedResponseRecovery) {
      teamIdentifier(roleCompletedResponseRecovery.attemptId);
      teamCompletedResponseDescriptor(roleCompletedResponseRecovery.completedResponse);
      if (roleCompletedResponseRecovery.ordinary && (roleCompletedResponseRecovery.deliveredRejection || roleCompletedResponseRecovery.preparedPredecessor
        || roleCompletedResponseRecovery.ordinary.receipt?.schema !== "team-role-historical-completion-reconciliation/v1"
        || roleCompletedResponseRecovery.ordinary.receipt.run_id !== runId || typeof roleCompletedResponseRecovery.ordinary.transportBody !== "string"))
        throw Error("team_completed_response_control_invalid");
      if(roleCompletedResponseRecovery.deliveredRejection)teamDeliveredRejectionDescriptor(roleCompletedResponseRecovery.deliveredRejection);
      if(roleCompletedResponseRecovery.preparedPredecessor){
        if(!roleCompletedResponseRecovery.deliveredRejection)throw Error("team_completed_response_control_invalid");
        teamDeliveredRejectionPreparedPredecessor(roleCompletedResponseRecovery.preparedPredecessor);
      }
      if (correction || systemPauseResume || roleNotForwardedRecovery) throw Error("team_completed_response_control_invalid");
    }
    if (roleNotForwardedRecovery) {
      teamIdentifier(roleNotForwardedRecovery.attemptId);
      if (roleNotForwardedRecovery.resumePreparedGrantId !== undefined && !/^[a-f0-9]{32}$/.test(roleNotForwardedRecovery.resumePreparedGrantId))
        throw Error("team_not_forwarded_control_invalid");
      if (correction || systemPauseResume || roleNotForwardedRecovery.receipt?.run_id !== runId
        || !["team-role-not-forwarded-reconciliation/v1", "team-role-pre-reservation-reconciliation/v1", TEAM_VERIFIED_FAILURE_RECEIPT]
          .includes(String(roleNotForwardedRecovery.receipt?.schema))) throw Error("team_not_forwarded_control_invalid");
    }
    if(systemPauseResume && (systemPauseResume.schema!=="team-system-pause-resume/v1"||systemPauseResume.runId!==runId
      ||systemPauseResume.threadId!==frozen.threadId||!/^[a-f0-9]{64}$/.test(systemPauseResume.evidenceDigest)
      ||![systemPauseResume.runVersion,systemPauseResume.workerEpoch,systemPauseResume.authorizedEventSequence].every(v=>Number.isSafeInteger(v)&&v>0)
      ||!Number.isSafeInteger(systemPauseResume.stopEventSequence)||systemPauseResume.stopEventSequence<0
      ||Buffer.byteLength(systemPauseResume.stopRaw)>4096||teamBytesDigest(systemPauseResume.stopRaw)!==systemPauseResume.stopDigest))
      throw Error("team_system_pause_resume_control_invalid");
    if(systemPauseResume?.completedSourceIDsBindingRaw!==undefined){
      if(systemPauseResume.ingressRepairBindingRaw!==undefined||correction)throw Error("team_system_pause_resume_control_invalid");
      readCompletedSourceIDsPauseBinding(systemPauseResume.completedSourceIDsBindingRaw);
    }
    if (correction) teamIdentifier(correction.reportCorrectionAttemptId);
    if (correction?.completionBoundary !== undefined && (correction.completionBoundary !== "source_handoff_ack" || (!correction.reportRejection && !correction.reportSuccessorReceipt) || systemPauseResume))
      throw Error("team_report_correction_boundary_invalid");
    if (correction?.reportSuccessorReceipt) {
      const receipt = correction.reportSuccessorReceipt, result = receipt.result as Record<string, unknown>;
      if (systemPauseResume || correction.reportRejection || typeof receipt.proof !== "string" || !result
        || result.run_id !== runId || result.schema !== "team-report-correction-not-forwarded-reconciliation/v1"
        || teamBytesDigest(receipt.proof) !== result.evidence_digest || Buffer.byteLength(canonicalJSON(receipt)) > 65536)
        throw Error("team_report_successor_control_invalid");
    }
    if (correction?.reportRejection && (!/^[a-f0-9]{64}$/.test(correction.reportRejection.reportDigest)
      || correction.reportRejection.status !== 422 || typeof correction.reportRejection.bodyRaw !== "string"
      || Buffer.byteLength(correction.reportRejection.bodyRaw) > 16_384)) throw Error("team_report_rejection_invalid");
    this.originalRunResumeControls.set(control, { intent: frozen, runId, ownerScope, bridgeIdentity: bridge.identity,
      ...(reviewCorrectionSuccessor ? { reviewCorrectionSuccessor: structuredClone(reviewCorrectionSuccessor) } : {}),
      ...(reviewCorrection ? { reviewCorrection: structuredClone(reviewCorrection) } : {}),
      ...(acceptedReviewReport ? { acceptedReviewReport: structuredClone(acceptedReviewReport) } : {}),
      ...(roleNotForwardedRecovery ? { roleNotForwardedRecovery: structuredClone(roleNotForwardedRecovery) } : {}),
      ...(roleCompletedResponseRecovery ? { roleCompletedResponseRecovery: structuredClone(roleCompletedResponseRecovery) } : {}),
      ...(systemPauseResume?{systemPauseResume:structuredClone(systemPauseResume)}:{}),
      ...(correction ? { reportCorrectionAttemptId: correction.reportCorrectionAttemptId,
        ...(correction.completionBoundary ? { reportCorrectionCompletionBoundary: correction.completionBoundary } : {}),
        ...(correction.reportSuccessorReceipt ? {reportSuccessorReceipt:structuredClone(correction.reportSuccessorReceipt)} : {}),
        ...(correction.reportRejection ? { reportRejection: structuredClone(correction.reportRejection) } : {}) } : {}) });
    return control;
  }
  discardOriginalRunResumeControl(control: PublicTeamOriginalRunResumeControl): void { this.originalRunResumeControls.delete(control); }
  capture(intent: PublicTeamNativeIntent, assertNativeCapability?: () => void, originalRunResumeControl?: PublicTeamOriginalRunResumeControl): void {
    if (!isPublicTeamModel(intent.model)) return;
    const frozen = nativeIntent(intent), bridge = this.ports.currentBridge();
    let originalRunResume: PublicTeamBinding["originalRunResume"] | undefined, resumeScope: TeamOwnerScopeSnapshot | undefined;
    if (originalRunResumeControl) {
      const control = this.originalRunResumeControls.get(originalRunResumeControl);
      this.originalRunResumeControls.delete(originalRunResumeControl);
      if (!control || control.bridgeIdentity !== bridge.identity || canonicalJSON(control.intent) !== canonicalJSON(frozen)) throw new Error("team_original_resume_control_changed");
      bridge.assertScope(control.ownerScope); resumeScope = control.ownerScope;
      originalRunResume = Object.freeze({ runId: control.runId, ...(control.reviewCorrectionSuccessor ? {reviewCorrectionSuccessor:Object.freeze(structuredClone(control.reviewCorrectionSuccessor))} : {}),...(control.acceptedReviewReport ? { acceptedReviewReport: Object.freeze(control.acceptedReviewReport) } : {}), ...(control.reviewCorrection ? { reviewCorrection: Object.freeze(control.reviewCorrection) } : {}), ...(control.roleNotForwardedRecovery ? { roleNotForwardedRecovery: Object.freeze(control.roleNotForwardedRecovery) } : {}), ...(control.roleCompletedResponseRecovery ? { roleCompletedResponseRecovery: Object.freeze(control.roleCompletedResponseRecovery) } : {}), ...(control.systemPauseResume?{systemPauseResume:Object.freeze(control.systemPauseResume)}:{}), ...(control.reportCorrectionAttemptId ? { reportCorrectionAttemptId: control.reportCorrectionAttemptId,
        ...(control.reportCorrectionCompletionBoundary ? { reportCorrectionCompletionBoundary: control.reportCorrectionCompletionBoundary } : {}),
        ...(control.reportSuccessorReceipt ? {reportSuccessorReceipt:Object.freeze(structuredClone(control.reportSuccessorReceipt))} : {}),
        ...(control.reportRejection ? { reportRejection: Object.freeze(control.reportRejection) } : {}) } : {}) });
    }
    const scope = bridge.scope().then(value => {
      if (resumeScope && value !== resumeScope) throw new Error("team_native_owner_scope_changed");
      return value;
    });
    // Preserve the rejection for the matching public request without creating
    // an unhandled rejection when a native turn is canceled before HTTP starts.
    void scope.catch(() => {});
    this.intents.delete(intent.threadId);
    let notifyTurn!: () => void; const turnReady = new Promise<void>(resolve => notifyTurn = resolve);
    this.intents.set(intent.threadId, { intent: { ...frozen, ...(originalRunResume ? { originalRunResume } : {}) }, scope, bridgeIdentity: bridge.identity, turnReady, notifyTurn, assertNativeCapability });
    if (this.intents.size > 128) this.intents.delete(this.intents.keys().next().value!);
  }
  acceptStarted(threadId: string, requestId: string, nativeTurnId: string): void {
    const pending = this.intents.get(threadId);
    if (!pending || pending.intent.requestId !== requestId) return;
    pending.nativeTurnId = teamIdentifier(nativeTurnId);
    pending.notifyTurn();
  }
  capturedRequestId(threadId: string): string | undefined { return this.intents.get(threadId)?.intent.requestId; }
  discard(threadId: string, requestId?: string): void {
    if (requestId === undefined || this.intents.get(threadId)?.intent.requestId === requestId) this.intents.delete(threadId);
  }
  async resolve(model: unknown, headers: Readonly<Record<string, string | string[] | undefined>>, scope: TeamOwnerScopeSnapshot): Promise<PublicTeamBinding> {
    const values = ["session_id", "session-id", "x-session-id", "x-codex-session-id", "x-codex-thread-id"]
      .map(key => headers[key]).filter((value): value is string => typeof value === "string" && value !== "");
    if (!values.length || values.some(value => value !== values[0])) throw new Error("team_native_thread_header_invalid");
    const threadId = teamIdentifier(values[0]), pending = this.intents.get(threadId), bridge = this.ports.currentBridge();
    if (!pending || pending.bridgeIdentity !== bridge.identity || pending.intent.model !== model) throw new Error("team_native_turn_not_registered");
    if (await pending.scope !== scope) throw new Error("team_native_owner_scope_changed");
    if (!pending.nativeTurnId) {
      let timer: ReturnType<typeof setTimeout> | undefined;
      try { await Promise.race([pending.turnReady, new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new Error("team_native_turn_receipt_missing")), 5000); })]); }
      finally { if (timer) clearTimeout(timer); }
    }
    if (!pending.nativeTurnId || this.intents.get(threadId) !== pending) throw new Error("team_native_turn_changed");
    bridge.assertScope(scope);
    const path = await this.ports.resolveRollout(threadId);
    if (!path || !isAbsolute(path)) throw new Error("team_native_rollout_missing");
    const suffix = relative(this.ports.nativeHome, path);
    if (isAbsolute(suffix) || suffix.startsWith("..") || statSync(path).size > 64 * 1024 * 1024) throw new Error("team_native_rollout_invalid");
    const first = readFileSync(path, "utf8").split("\n", 1)[0];
    const record = parseTeamJSON(first) as Record<string, unknown>, meta = record.payload as Record<string, unknown>;
    if (record.type !== "session_meta" || (meta.id !== threadId && meta.session_id !== threadId) || typeof meta.cwd !== "string") throw new Error("team_native_thread_identity_mismatch");
    const physical = resolvePhysicalWorkspace(pending.intent.cwd ?? meta.cwd);
    // A per-turn cwd override is an explicit trusted native request. Without
    // one, only the exact persisted thread metadata selects the workspace.
    bridge.assertScope(scope);
    return Object.freeze({ ...pending.intent, ownerScope: scope, physical, rolloutPath: path,
      nativeTurnId: pending.nativeTurnId, ...(pending.assertNativeCapability ? { assertNativeCapability: pending.assertNativeCapability } : {}),
      clientTurnId: teamBytesDigest(canonicalJSON([scope.accountScope, threadId, pending.nativeTurnId])) });
  }
}

function nativeIntent(intent: PublicTeamNativeIntent): PublicTeamNativeIntent {
  teamIdentifier(intent.threadId); teamIdentifier(intent.requestId);
  if (!Array.isArray(intent.input) || (intent.cwd !== undefined && !isAbsolute(intent.cwd))) throw new Error("team_native_intent_invalid");
  // Explicit projection discards lookalike control fields supplied by a caller.
  return { requestId: intent.requestId, threadId: intent.threadId, model: intent.model,
    input: structuredClone(intent.input), ...(intent.cwd !== undefined ? { cwd: intent.cwd } : {}) };
}

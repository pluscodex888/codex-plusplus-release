import type { TeamEvaluationInput, TeamEvaluationStartJournal } from "./team-evaluation-start";
import { appliedTeamRunBudget } from "./team-applied-budget";
import {initialTeamPlan,type TeamInitialPlanResume} from "./team-initial-plan-resume";
import { typedTeamClient } from "./team-control-client";
import { randomUUID } from "node:crypto";
import { decodeTeamControlJSON, type TeamControlAction, type TeamControlRequest, type TeamControlTransport } from "./team-control-protocol";
import { canonicalJSON, parseTeamJSON, validateTeamHandoff, teamBytesDigest } from "./team-context-protocol";
import type { TeamContextReceipt, TeamPublicRunSourceIdentity, TeamPublicRunSourceSeed } from "./team-context-store";
import type { PublicTeamBinding } from "./team-public-binding";
import type { PublicTeamWorkspace, TeamUnstartedRunFence } from "./team-public-workspace";
import { preparePublicTeamContext, preparePublicTeamSideContext, readPublicTeamHistory, type PublicTeamSideContext } from "./team-public-context";
import { assertTeamDocumentRegistryTransition } from "./team-context-document-registry";
import type { PreparedNewTeamTurn, PreparedAcceptedTeamTurn, PreparedTeamTurnLifecycle } from "./public-team-turn-adapter";
import { recoverTeamVisualHandoff } from "./team-visual-handoff-recovery";
import type { VisualRegistrationIssue } from "./team-visual-candidate-journal";
import { TeamDispatchInboxClient } from "./team-dispatch-inbox-client";
import { dispatchDecimal, parseDispatchJSON, type TeamDispatchInboxScope } from "./team-dispatch-inbox-store";
import type { TeamDispatchTransport } from "./team-dispatch-protocol";
import { TeamGrantRequestClient, TeamGrantRequestError } from "./team-grant-request-client";
import type { TeamGrantRequestJournal } from "./team-grant-request-journal";
import { TeamFlowRuntime, TEAM_FLOW_CHECK_LANE } from "./team-flow-runtime";
import type { TeamProjectRoleResidents } from "./team-project-role-residents";
import { teamExecutionContextGuard } from "./team-execution-context-guard";
import { recoverTeamHandoffAck, TeamHandoffRecoverySaved, TeamHandoffAckResponseError,untilStopped, isTeamContextContinuationWait } from "./team-handoff-ack-recovery";
import { TeamRoleBudgetWaitSaved, type TeamRoleBudgetWaitObservation } from "./team-role-attempt-store";
import { originalResumeMarker } from "./team-original-resume-coordination";
import { assertCompletedSourceIDsCandidate, type TeamCompletedSourceIDsCandidate } from "./team-completed-source-ids-recovery";
import { assertReportedRoleCandidate, type TeamReportedRoleCandidate } from "./team-reported-role-candidate";
import type { TeamNotForwardedRecoveryControl } from "./team-not-forwarded-recovery";
import type { TeamCompletedResponseControl } from "./team-completed-response-delivery";
import { teamAcceptedReviewReceipt, teamReviewCorrectionAuthority, verifyTeamReviewCorrectionControl, type TeamReviewCorrectionControl } from "./team-review-correction";
import { teamAcceptedReviewReportAuthority, verifyTeamAcceptedReviewReportControl, type TeamAcceptedReviewReportControl } from "./team-accepted-review-report";

export interface TeamPublicRoleExecutor {
  execute(input: { run: Record<string, unknown>; task: Record<string, unknown>; bundle: Record<string, unknown>;
    grant: Record<string, unknown>; historyRaw: string; signal: AbortSignal }): Promise<{ historyRaw: string; modelStepId: string; result: unknown; review: boolean; submitted?: boolean; attemptId?: string }>;
  submitCompleted?(attemptId: string, run: Record<string, unknown>, signal: AbortSignal): Promise<void>;
  assertTaskCanStart?(run: Record<string, unknown>, task: Record<string, unknown>): void;
  recoverOperationFacts?(run: Record<string, unknown>, signal: AbortSignal): Promise<void>;
  recoverCompleted?(run: Record<string, unknown>, signal: AbortSignal): Promise<{ historyRaw: string; modelStepId: string; result: unknown; review: boolean; submitted: boolean } | undefined>;
  budgetWaits?(runId: string): TeamRoleBudgetWaitObservation[];
  observeBudgetWaits?(run: Record<string, unknown>, snapshot: Record<string, unknown>, now: number): void;
  resumeReportCorrection?(input: Parameters<TeamPublicRoleExecutor["execute"]>[0], correction: { attemptId: string }): ReturnType<TeamPublicRoleExecutor["execute"]>;
  resumeReviewCorrection?(input: Parameters<TeamPublicRoleExecutor["execute"]>[0], control: TeamReviewCorrectionControl): ReturnType<TeamPublicRoleExecutor["execute"]>;
  resumeAcceptedReviewReport?(input: Parameters<TeamPublicRoleExecutor["execute"]>[0], control: TeamAcceptedReviewReportControl): ReturnType<TeamPublicRoleExecutor["execute"]>;
  resumeReportSuccessor?(input: Parameters<TeamPublicRoleExecutor["execute"]>[0], control: import("./team-report-successor").TeamReportSuccessorControl & {ackCommitId?: string}): ReturnType<TeamPublicRoleExecutor["execute"]>;
  observeReportSuccessor?(attemptId: string, signal: AbortSignal): Promise<string>;
  resumeNotForwarded?(input: Parameters<TeamPublicRoleExecutor["execute"]>[0], recovery: TeamNotForwardedRecoveryControl & { ackCommitId: string }): ReturnType<TeamPublicRoleExecutor["execute"]>;
  resumeCompletedResponse?(input: Parameters<TeamPublicRoleExecutor["execute"]>[0], recovery: TeamCompletedResponseControl): ReturnType<TeamPublicRoleExecutor["execute"]>;
}
export interface TeamPublicRunSessionOptions {
  residentActors?: TeamProjectRoleResidents;
  binding: PublicTeamBinding; workspace: PublicTeamWorkspace; transport: TeamControlTransport & Partial<TeamDispatchTransport>;
  toolsCapabilities: Record<string, unknown>; budget: { maxModelSteps: number; maxCostQuota: number; policyVersion?: string };
  assertScope(): void; roleExecutor: TeamPublicRoleExecutor;
  side?: PublicTeamSideContext;
  /** Trusted project evaluation configuration, never taken from model input. */
  evaluation?: TeamEvaluationInput;
  initialHistoryRaw?: string;
  authGeneration?(): string;
  originalDeadlineAt?: number;
  recoveryFence?: TeamUnstartedRunFence;
  /** Original business source; a new native consumer never becomes a run start. */
  acceptedRun?: { source: TeamPublicRunSourceSeed; reconcileAfterAck: { commitId: string }; consumptionClientTurnId: string; reportCorrectionAttemptId?: string;
    budgetObservation?: Record<string, unknown>;
    initialPlanRecovery?: TeamInitialPlanResume;
    reportCorrectionCompletionBoundary?: "source_handoff_ack";
    reviewCorrection?: TeamReviewCorrectionControl;
    reviewCorrectionSuccessor?: import("./team-report-successor").TeamReportSuccessorControl;
    acceptedReviewReport?: TeamAcceptedReviewReportControl;
    reportSuccessorReceipt?: Record<string, unknown>;
    roleNotForwardedRecovery?: TeamNotForwardedRecoveryControl;
    roleCompletedResponseRecovery?: TeamCompletedResponseControl;
    reportedRoleResultRecovery?: TeamReportedRoleCandidate;
    completedPlanRecovery?:TeamCompletedSourceIDsCandidate };
  visualCandidates?: { advance(run: Record<string, unknown>, signal: AbortSignal): Promise<void>; issues?(runId: string): VisualRegistrationIssue[] };
  flowForward?(body: string, signal: AbortSignal): Promise<Response>;
}

/** A durable assistant reply completes one side turn, never the parent project. */
export interface TeamWorkstreamTurnReply {
  parent_run_id: string; workstream_id: string; workstream_kind: string;
  completion_scope: "turn"; assistant_action: "respond";
  assistant_reply: string; assistant_reply_digest: string;
}

/** One public native turn owns this coordinator. All decisions (including final
 * completion) follow server state; local file commits only produce receipts. */
export class TeamPublicRunSession {
  private historyRaw: string;
  private runId?: string;
  private context?: TeamControlRequest;
  private latestRun?: Record<string, unknown>;
  private latestRunRaw?: string;
  private grantGeneration?: string;
  private readonly authorizationAbort = new AbortController();
  private acceptedContext?: { rawBody: string; receipt: TeamContextReceipt };
  private recoveryFence?: TeamUnstartedRunFence;
  private recoveryTaskPinned = true;
  private sourceIdentity?: TeamPublicRunSourceIdentity;
  private observedSignal?: AbortSignal;
  private completedTurnReply?: TeamWorkstreamTurnReply;
  private terminal = false;
  // Closing a public observation is not reconciliation of the durable run.
  // A paused run may still own unknown operations and reserved quota.
  private observationStopped = false;
  private sourceHandoffCheckpoint?: Record<string, unknown>;
  private reviewCorrectionCheckpoint?: Record<string, unknown>;
  private stopping = false;
  private emittedTerminal = false;
  private sequence = 0;
  private activeRoleAbort?: AbortController;
  private advanceInFlight?: Promise<void>;
  private driverAbort?: AbortController;
  private driverTask?: Promise<void>;
  private driverError?: unknown;
  private firstRunObserved?: Promise<void>;
  private reportCorrectionAttempted = false;
  private notForwardedAttempted = false;
  private completedResponseAttempted = false;
  private finishFirstRunObservation?: () => void;
  private readonly ackRecoveryOwner = randomUUID();
  private ackRecoveryGeneration?: string;
  private readonly originalDeadlineAt?: number;
  private readonly observationRecoveryAbort = new AbortController();
  private observationRecoveryActive = false;
  private observationRecoveryTimer?: ReturnType<typeof setTimeout>;
  private wakeObservation?: () => void;
  private ackRecoverySignal?: AbortSignal;
  private wakePending = false;
  private wakeDriver?: () => void;
  private closeTask?: Promise<void>;
  private flow?: TeamFlowRuntime;
  private documentTail: Promise<void> = Promise.resolve();
  private readonly responseId: string;
  private acceptedRunReconcileAttempted = false;
  private originalResumeReadNextAt = 0;
  constructor(private readonly options: TeamPublicRunSessionOptions) {
    this.recoveryFence = options.recoveryFence && { ...options.recoveryFence };
    this.originalDeadlineAt = options.originalDeadlineAt;
    if (this.originalDeadlineAt !== undefined && (!Number.isSafeInteger(this.originalDeadlineAt) || this.originalDeadlineAt <= 0))
      throw Error("team_original_deadline_invalid");
    const b = options.budget;
    if (!Number.isInteger(b.maxModelSteps) || b.maxModelSteps < 1 || b.maxModelSteps > 100 || !Number.isInteger(b.maxCostQuota) || b.maxCostQuota < 1 || b.maxCostQuota > 2147483647) throw new Error("team_budget_required");
    this.historyRaw = options.initialHistoryRaw ?? options.side?.historyRaw ?? readPublicTeamHistory(options.binding);
    this.responseId = "resp_team_" + (options.acceptedRun?.consumptionClientTurnId ?? options.binding.clientTurnId);
  }
  visualCandidateIssues(): VisualRegistrationIssue[] {
    this.options.assertScope();
    return this.runId ? this.options.visualCandidates?.issues?.(this.runId) ?? [] : [];
  }
  budgetWaitObservations(): TeamRoleBudgetWaitObservation[] {
    this.options.assertScope();
    return this.runId ? this.options.roleExecutor.budgetWaits?.(this.runId) ?? [] : [];
  }
  prepare(): PreparedNewTeamTurn {
    const p = this.options;
    if (p.acceptedRun) throw Error("team_accepted_run_preparation_required");
    if (p.side && p.evaluation) throw Error("team_evaluation_side_turn_forbidden");
    let evaluation: TeamEvaluationStartJournal | undefined;
    let originalContext: { rawBody: string; receipt: TeamContextReceipt } | undefined;
    if (!p.side) {
      p.assertScope();
      const r = p.workspace.store.registration;
      if (p.binding.ownerScope.accountScope !== r.accountScope || p.binding.physical.physicalId !== r.physical.physicalId) throw new Error("team_public_source_identity_conflict");
      this.sourceIdentity = { accountScope: r.accountScope, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
        clientInstanceId: p.workspace.clientInstanceId, threadId: p.binding.threadId, nativeTurnId: p.binding.nativeTurnId,
        clientTurnId: p.binding.clientTurnId, teamId: p.binding.model.slice(5) };
      const inputRaw = JSON.stringify(p.binding.input);
      const seed = p.workspace.store.preparePublicRunSource(this.sourceIdentity, () => ({
        nativeBaselineRaw: readPublicTeamHistory(p.binding), initialHistoryRaw: this.historyRaw, inputRaw,
      }));
      if (seed.inputRaw !== inputRaw) throw new Error("team_public_source_input_changed");
      evaluation = p.workspace.store.preparePublicEvaluation(this.sourceIdentity, p.evaluation);
      this.historyRaw = seed.initialHistoryRaw;
      if (seed.runId && !seed.startBodyRaw) throw new Error("team_public_source_start_recovery_required");
      originalContext = seed.initialContext;
      // A reopened session receives the durably accepted context as part of
      // the source seed. Restore that exact envelope before runAccepted so a
      // replay can bind to the original project without rereading or
      // regenerating the current HANDOFF.
      if (originalContext) this.acceptedContext = structuredClone(originalContext);
    }
    const originalFields = originalContext && parseTeamJSON(originalContext.rawBody) as Record<string, unknown>;
    this.context = originalContext ? { action: originalFields!.project_id === "" ? "project_adopt" : "project_context",
      ...(originalFields!.project_id === "" ? {} : { projectId: String(originalFields!.project_id) }), body: Buffer.from(originalContext.rawBody) }
      : p.side ? preparePublicTeamSideContext({ binding: p.binding, store: p.workspace.store, clientInstanceId: p.workspace.clientInstanceId, side: p.side,
        toolsCapabilities: p.toolsCapabilities })
      : this.prepareContext(p.workspace.file.read()!, p.binding.clientTurnId);
    return { context: this.context,
      startAction: evaluation ? "evaluation_run_start" : "run_start",
      ...(evaluation ? { acceptStartResponse: (data: Record<string, unknown>) => evaluation!.accept(data) } : {}),
      acceptReceipt: receipt => this.acceptReceipt(this.context!, receipt),
      startBody: receipt => {
        p.assertScope();
        const create = () => JSON.stringify({ model: p.binding.model, context_receipt_id: receipt.context_receipt_id,
        client_turn_id: p.binding.clientTurnId, idempotency_key: p.binding.clientTurnId, input: p.binding.input,
        max_model_steps: p.budget.maxModelSteps, max_cost_quota: p.budget.maxCostQuota,
        ...(p.side ? { workstream_protocol: "team-workstream/v1", parent_run_id: p.side.parentRunId } : {}),
        ...(p.budget.policyVersion ? { budget_policy_version: p.budget.policyVersion } : {}) });
        const raw = this.sourceIdentity ? p.workspace.store.preparePublicRunStart(this.sourceIdentity,
          String((parseTeamJSON(Buffer.from(this.context!.body!).toString()) as Record<string, unknown>).idempotency_key), create) : create();
        return evaluation ? evaluation.start(raw) : Buffer.from(raw);
      },
      runAccepted: accepted => {
        if (p.side && (accepted.run_id === p.side.parentRunId || accepted.parent_run_id !== p.side.parentRunId || accepted.workstream_id !== accepted.run_id || accepted.workstream_kind !== "intake")) throw new Error("team_side_run_identity_mismatch");
        this.runId = exactID(accepted.run_id);
        if (this.sourceIdentity) {
          if (!this.acceptedContext) throw new Error("team_public_source_context_missing");
          const envelope = parseTeamJSON(this.acceptedContext.rawBody) as Record<string, unknown>;
          p.workspace.store.bindPublicRunSource(this.sourceIdentity, this.runId, String(envelope.idempotency_key));
        }
        const history = p.workspace.store.publicRunHistory(this.runId, p.binding.threadId);
        if (history !== undefined) this.historyRaw = history;
        else p.workspace.store.savePublicRunHistory(this.runId, p.binding.threadId, this.historyRaw);
      },
      ...this.lifecycle(),
    };
  }
  prepareAcceptedRun(): PreparedAcceptedTeamTurn {
    const p = this.options, resume = p.acceptedRun;
    p.assertScope(); p.workspace.assertWriteOwnership();
    if (!resume || p.side || !p.authGeneration || !p.transport.teamDispatch
      || !resume.consumptionClientTurnId || resume.consumptionClientTurnId === p.binding.clientTurnId) throw Error("team_accepted_run_preparation_invalid");
    if (resume.reportSuccessorReceipt && !resume.reportCorrectionAttemptId) throw Error("team_accepted_run_preparation_invalid");
    if (resume.reviewCorrectionSuccessor && (!resume.reviewCorrection || resume.reviewCorrectionSuccessor.attemptId !== resume.reviewCorrection.attemptId)) throw Error("team_review_correction_control_invalid");
    if (resume.reviewCorrection && (resume.reportCorrectionAttemptId || resume.completedPlanRecovery || resume.roleNotForwardedRecovery
      || resume.roleCompletedResponseRecovery || resume.reportedRoleResultRecovery || resume.acceptedReviewReport)) throw Error("team_review_correction_control_invalid");
    if (resume.acceptedReviewReport && (resume.reportCorrectionAttemptId || resume.completedPlanRecovery || resume.roleNotForwardedRecovery
      || resume.roleCompletedResponseRecovery || resume.reportedRoleResultRecovery)) throw Error("team_review_correction_control_invalid");
    if (resume.reportCorrectionCompletionBoundary !== undefined && (resume.reportCorrectionCompletionBoundary !== "source_handoff_ack" || !resume.reportCorrectionAttemptId))
      throw Error("team_report_correction_boundary_invalid");
    if(resume.completedPlanRecovery&&(resume.reportCorrectionAttemptId||resume.completedPlanRecovery.runId!==resume.source.runId))
      throw Error("team_accepted_run_preparation_invalid");
    if (resume.roleNotForwardedRecovery && (resume.completedPlanRecovery || resume.reportCorrectionAttemptId)) throw Error("team_accepted_run_preparation_invalid");
    if (resume.roleCompletedResponseRecovery && (resume.completedPlanRecovery || resume.reportCorrectionAttemptId || resume.roleNotForwardedRecovery)) throw Error("team_accepted_run_preparation_invalid");
    if (resume.reportedRoleResultRecovery && (resume.completedPlanRecovery || resume.reportCorrectionAttemptId || resume.roleNotForwardedRecovery || resume.roleCompletedResponseRecovery
      || resume.reportedRoleResultRecovery.runId !== resume.source.runId)) throw Error("team_accepted_run_preparation_invalid");
    const source = p.workspace.store.publicRunSourceSeed(resume.source.identity), r = p.workspace.store.registration;
    if (!source || canonicalJSON(source) !== canonicalJSON(resume.source) || !source.runId || !source.projectId
      || !source.startBodyRaw || !source.initialContext) throw Error("team_accepted_run_source_missing");
    const identity = source.identity;
    if (identity.accountScope !== p.binding.ownerScope.accountScope || identity.workspaceId !== r.workspaceId
      || identity.workspaceEpoch !== r.workspaceEpoch || identity.clientInstanceId !== p.workspace.clientInstanceId
      || identity.threadId !== p.binding.threadId || identity.nativeTurnId !== p.binding.nativeTurnId
      || identity.clientTurnId !== p.binding.clientTurnId || "team:" + identity.teamId !== p.binding.model
      || p.binding.physical.physicalId !== r.physical.physicalId
      || canonicalJSON(parseTeamJSON(source.inputRaw)) !== canonicalJSON(p.binding.input)) throw Error("team_accepted_run_binding_changed");
    const start = asObject(parseTeamJSON(source.startBodyRaw));
    const effectiveBudget = resume.budgetObservation
      ? appliedTeamRunBudget({maxModelSteps:Number(start.max_model_steps),maxCostQuota:Number(start.max_cost_quota),policyVersion:start.budget_policy_version as string|undefined},source,resume.budgetObservation)
      : {maxModelSteps:start.max_model_steps,maxCostQuota:start.max_cost_quota};
    if (effectiveBudget.maxModelSteps !== p.budget.maxModelSteps || effectiveBudget.maxCostQuota !== p.budget.maxCostQuota
      || start.budget_policy_version !== p.budget.policyVersion) throw Error("team_accepted_run_budget_changed");
    const journal = p.workspace.store.handoffAckRecoveryJournal(p.workspace.clientInstanceId, p.binding.threadId);
    if(resume.initialPlanRecovery){
      if(resume.reportCorrectionAttemptId||resume.reviewCorrection||resume.reviewCorrectionSuccessor||resume.acceptedReviewReport||resume.reportSuccessorReceipt||resume.roleNotForwardedRecovery||resume.roleCompletedResponseRecovery||resume.reportedRoleResultRecovery||resume.completedPlanRecovery)throw Error("team_initial_plan_resume_unproven");
      const candidate=initialTeamPlan(source,resume.initialPlanRecovery.run);
      if(journal.stopped(source.runId)||journal.pending(source.runId).length||resume.initialPlanRecovery.authGeneration!==p.authGeneration())throw Error("team_initial_plan_resume_unproven");
      const ack=journal.get(String(candidate.commit_id));
      const context=candidate.state==="accepted"?p.workspace.store.acceptedContext("handoff:"+candidate.commit_id):source.initialContext;
      if(!context||candidate.state==="accepted"&&(!ack||ack.state!=="acked"||ack.identity.contextReceiptId!==context.receipt.context_receipt_id))throw Error("team_initial_plan_resume_unproven");
      const history=p.workspace.store.publicRunHistory(source.runId,identity.threadId);
      if(history===undefined)throw Error("team_accepted_run_history_missing");
      this.grantGeneration=dispatchDecimal(p.authGeneration(),true);this.sourceIdentity=structuredClone(identity);this.runId=exactID(source.runId);
      this.historyRaw=history;this.acceptedContext=structuredClone(context);this.acceptedRunReconcileAttempted=true;
      const envelope=asObject(parseTeamJSON(context.rawBody));
      this.context={action:envelope.project_id===""?"project_adopt":"project_context",...(envelope.project_id===""?{}:{projectId:String(envelope.project_id)}),body:Buffer.from(context.rawBody)};
      return {kind:"acceptedRun",acceptedRun:{runId:this.runId},...this.lifecycle()};
    }
    const ack = journal.get(resume.reconcileAfterAck.commitId);
    const expectedAckKind = resume.reportedRoleResultRecovery
      ? !!ack && ["plan","role_result"].includes(ack.identity.candidateKind) && ack.identity.contextReceiptId === resume.reportedRoleResultRecovery.baseReceiptId
      : !!ack && ack.identity.candidateKind === (resume.reportCorrectionAttemptId || resume.roleNotForwardedRecovery || resume.roleCompletedResponseRecovery && !resume.roleCompletedResponseRecovery.ordinary ? "plan" : "role_result");
    if (!ack || ack.state !== "acked" || !expectedAckKind || ack.identity.runId !== source.runId
      || journal.stopped(source.runId) && !resume.roleNotForwardedRecovery && !resume.roleCompletedResponseRecovery && !resume.reportSuccessorReceipt || journal.pending(source.runId).length) throw Error("team_accepted_run_ack_unconfirmed");
    const history = p.workspace.store.publicRunHistory(source.runId, identity.threadId);
    if (history === undefined) throw Error("team_accepted_run_history_missing");
    const acceptedContext = p.workspace.store.acceptedContext("handoff:" + ack.identity.commitId);
    if (!acceptedContext || acceptedContext.receipt.context_receipt_id !== ack.identity.contextReceiptId
      || acceptedContext.receipt.project_id !== source.projectId) throw Error("team_accepted_run_context_missing");
    if (resume.reportedRoleResultRecovery && acceptedContext.receipt.context_receipt_id !== resume.reportedRoleResultRecovery.baseReceiptId)
      throw Error("team_reported_role_candidate_unverified");
    this.grantGeneration = dispatchDecimal(p.authGeneration(), true);
    this.sourceIdentity = structuredClone(identity);
    this.runId = exactID(source.runId);
    this.historyRaw = history;
    this.acceptedContext = structuredClone(acceptedContext);
    const envelope = asObject(parseTeamJSON(acceptedContext.rawBody));
    this.context = { action: envelope.project_id === "" ? "project_adopt" : "project_context",
      ...(envelope.project_id === "" ? {} : { projectId: String(envelope.project_id) }), body: Buffer.from(acceptedContext.rawBody) };
    // No source creation/binding, context submission, start body or old grant
    // resurrection. Runtime certification independently proves current execution.
    return { kind: "acceptedRun", acceptedRun: { runId: this.runId }, ...this.lifecycle() };
  }
  private lifecycle(): PreparedTeamTurnLifecycle {
    return {
      start: (runId, signal) => this.startAdvancing(runId, signal),
      beforeEvents: async (runId, signal) => {
        if (!this.driverTask) return this.advance(runId, signal);
        signal.throwIfAborted();
        // Event projection needs the first authoritative run observation, not
        // completion of an ordinary role/tool. A stopped run additionally
        // settles its already-running fact reconciliation before terminal SSE.
        const observing=AbortSignal.any([signal,this.authorizationAbort.signal,this.observationRecoveryAbort.signal,this.driverAbort!.signal]);
        if(this.firstRunObserved)await untilStopped(this.firstRunObserved,observing);
        if(this.advanceInFlight&&["paused","canceled","failed"].includes(String(this.latestRun?.state)))
          await untilStopped(this.advanceInFlight,observing);
        if (this.driverError) throw this.driverError;
        this.wakePending = true; this.wakeDriver?.();
      },
      recoverObservationFailure: (runId, error, signal) => this.recoverObservationFailure(runId,error,signal),
      projectEvents: (_runId, events) => this.project(events),
      close: () => this.close(),
    };
  }
  sideSource(parentRunId: string): { sourceContextRaw: string; historyRaw: string; projectId: string } {
    this.options.assertScope();
    if (this.options.side || this.terminal || this.stopping || this.runId !== parentRunId || !this.acceptedContext
      || this.latestRun && !["planning", "running", "awaiting_client_commit", "awaiting_user"].includes(String(this.latestRun.state))) throw new Error("team_side_parent_unavailable");
    return { sourceContextRaw: this.acceptedContext.rawBody, historyRaw: this.historyRaw, projectId: this.acceptedContext.receipt.project_id };
  }
  async cancel(): Promise<void> {
    this.stopping = true;
    let saveError: unknown;
    try { if (this.runId) this.options.workspace.store.handoffAckRecoveryJournal(this.options.workspace.clientInstanceId, this.options.binding.threadId).stop(this.runId,"cancel"); }
    catch (error) { saveError=error; }
    this.observationRecoveryAbort.abort(new Error("team_stop_requested"));
    this.driverAbort?.abort(new Error("team_stop_requested")); this.wakeDriver?.();
    if (this.flow) await this.flow.stop(new Error("team_stop_requested"));
    this.activeRoleAbort?.abort(new Error("team_stop_requested"));
    if (!this.runId) return;
    await this.call("run_cancel", {}, { runId: this.runId });
    if(saveError)throw new AggregateError([saveError],"team_handoff_stop_persistence_failed");
  }
  freezeAuthorization(): void {
    this.stopping = true;
    void this.flow?.stop(new Error("team_grant_request_revoked"));
    this.authorizationAbort.abort(new Error("team_grant_request_revoked"));
    this.driverAbort?.abort(new Error("team_grant_request_revoked")); this.wakeDriver?.();
    this.activeRoleAbort?.abort(new Error("team_grant_request_revoked"));
    if(this.runId)this.options.workspace.store.handoffAckRecoveryJournal(this.options.workspace.clientInstanceId,this.options.binding.threadId).stop(this.runId,"authorization");
  }
  private startFlow(): void {
    const p = this.options;
    if (p.side || this.flow || this.stopping || this.terminal || this.observationStopped || !this.runId || !this.acceptedContext || !p.flowForward || !p.authGeneration || this.budgetWaitObservations().length) return;
    const envelope = asObject(parseTeamJSON(this.acceptedContext.rawBody)), caps = asObject(envelope.tools_capabilities);
    // Only the original accepted context may opt in. New client capabilities
    // never upgrade an old task or confer server execution authority.
    if (canonicalJSON(caps.flow_check_lane ?? null) !== canonicalJSON(TEAM_FLOW_CHECK_LANE)) return;
    const generation = p.authGeneration(), r = p.workspace.store.registration;
    const check = () => { p.assertScope(); p.workspace.assertWriteOwnership();
      if (this.stopping || this.terminal || this.observationStopped || p.authGeneration!() !== generation) throw Error("team_flow_session_stopped"); };
    this.flow = new TeamFlowRuntime({ runId: this.runId, transport: p.transport, forward: p.flowForward, residentActors: p.residentActors,
      assertCurrent: check, history: p.workspace.store, historyRaw: () => this.historyRaw,
      executionGuard: bundle => teamExecutionContextGuard({ store: p.workspace.store, bundle, clientInstanceId: p.workspace.clientInstanceId,
        teamId: p.binding.model.slice(5), sessionId: p.binding.threadId, assertScope: check }),
      scope: run => {
        check(); if (run.id !== this.runId || run.project_id !== this.acceptedContext!.receipt.project_id || run.session_id !== p.binding.threadId
          || run.client_instance_id !== p.workspace.clientInstanceId || run.workspace_id !== r.workspaceId || run.workspace_epoch !== r.workspaceEpoch
          || run.parent_run_id || run.workstream_kind === "intake") throw Error("team_flow_scope_changed");
        return { accountScope: r.accountScope, authGeneration: generation, projectId: String(run.project_id), projectKey: r.projectKey,
          physicalWorkspaceId: r.physical.physicalId, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
          clientInstanceId: p.workspace.clientInstanceId, threadId: p.binding.threadId, sessionId: p.binding.threadId, runId: this.runId!,
          runVersion: dispatchDecimal(run.version), workerEpoch: dispatchDecimal(run.worker_epoch) };
      }, journal: scope => p.workspace.store.flowJournal(scope, check),
      commitCandidate: (run, candidate, signal) => this.commitCandidate(run, candidate, signal),
    });
    this.flow.start();
  }
  flowObservations(): { lastError?: string; items: ReturnType<TeamFlowRuntime["observations"]> } {
    this.options.assertScope(); this.options.workspace.assertWriteOwnership();
    return { lastError: this.flow?.lastError, items: this.flow?.observations() ?? [] };
  }
  private prepareContext(handoffRaw: string, idempotencyKey: string, baseHandoffRaw?: string): TeamControlRequest {
    const p = this.options;
    // A retry may observe a newer durable context receipt (for example after a
    // controller restart completed a handoff). Reusing the native turn key for
    // that changed body would make the local idempotency journal report a
    // conflict before the server can replay its idempotent run. Keep the
    // run_start key stable, but derive each exact context submission key from
    // the immutable body inputs and its current base receipt.
    const teamId = p.binding.model.slice(5), base = p.workspace.store.currentContextReceipt(
      p.workspace.clientInstanceId, teamId, p.binding.threadId, "native");
    const contextKey = idempotencyKey.startsWith("handoff:") ? idempotencyKey : "context:" + teamBytesDigest(canonicalJSON([
      idempotencyKey, base?.receiptId ?? "", teamBytesDigest(handoffRaw),
      teamBytesDigest(this.historyRaw), teamBytesDigest(canonicalJSON(p.toolsCapabilities)),
    ]));
    return preparePublicTeamContext({ binding: p.binding, store: p.workspace.store, clientInstanceId: p.workspace.clientInstanceId,
      toolsCapabilities: p.toolsCapabilities, handoffRaw, historyRaw: this.historyRaw, idempotencyKey: contextKey, baseHandoffRaw });
  }
  private acceptReceipt(context: TeamControlRequest, value: Record<string, unknown>): void {
    this.options.assertScope();
    const envelope = parseTeamJSON(Buffer.from(context.body!).toString("utf8")) as Record<string, unknown>;
    this.options.workspace.store.acceptContextReceipt(String(envelope.idempotency_key), value as unknown as TeamContextReceipt);
    this.acceptedContext = { rawBody: Buffer.from(context.body!).toString("utf8"), receipt: structuredClone(value) as unknown as TeamContextReceipt };
  }
  private startAdvancing(runId: string, signal: AbortSignal): void {
    signal.throwIfAborted();
    if (runId !== this.runId || this.stopping) throw Error("team_run_identity_changed");
    if (this.driverTask) { this.wakePending = true; this.wakeDriver?.(); return; }
    this.options.assertScope(); this.options.workspace.assertWriteOwnership();
    // Both new and recovered tasks enter here after preparation/certification.
    // Preparing or merely accepting a task must not launch a background lane.
    this.startFlow();
    const controller = this.driverAbort = new AbortController();
    const combined = AbortSignal.any([signal, controller.signal, this.authorizationAbort.signal,this.observationRecoveryAbort.signal]);
    this.firstRunObserved=new Promise<void>(resolve=>{this.finishFirstRunObservation=resolve;});
    // Publish ownership before the first await or grant request. Stream demand
    // is only a wakeup; it never owns a second execution loop.
    this.driverTask = Promise.resolve().then(async () => {
      while (!combined.aborted && !this.stopping && !this.terminal && !this.observationStopped) {
        this.wakePending = false;
        try { await this.advance(runId, combined); }
        catch (error) { if (!(error instanceof TeamHandoffRecoverySaved)) throw error; }
        if (combined.aborted || this.stopping || this.terminal || this.observationStopped) break;
        if (this.wakePending) continue;
        await new Promise<void>(resolve => {
          const done = () => { clearTimeout(timer); combined.removeEventListener("abort",done); this.wakeDriver=undefined; resolve(); };
          const timer = setTimeout(done, 500);
          this.wakeDriver=done; combined.addEventListener("abort",done,{once:true});
          if (combined.aborted || this.wakePending) done();
        });
      }
    }).catch(error => { if (!combined.aborted) { this.driverError=error;this.observationRecoveryAbort.abort(error); } })
      .finally(()=>this.finishFirstRunObservation?.());
  }
  private async recoverObservationFailure(runId:string,error:unknown,signal:AbortSignal):Promise<boolean> {
    const failure=temporaryObservationFailure(error),p=this.options;
    if(!failure||!this.ackRecoveryGeneration||!this.driverTask||this.driverError
      ||runId!==this.runId||this.stopping||this.terminal||this.observationStopped)return false;
    const current=()=>{
      p.assertScope();p.workspace.assertWriteOwnership();signal.throwIfAborted();this.authorizationAbort.signal.throwIfAborted();
      this.observationRecoveryAbort.signal.throwIfAborted();this.ackRecoverySignal?.throwIfAborted();
      if(this.stopping||p.authGeneration?.()!==this.ackRecoveryGeneration
        ||Date.now()>=(this.originalDeadlineAt??Infinity))throw Error("team_handoff_recovery_authority_expired");
    };
    current();
    const journal=p.workspace.store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId);
    if(journal.stopped(runId))return false;
    const checkpoint=journal.pending(runId).find(v=>v.state==="pending"&&v.identity.ownerInstanceId===this.ackRecoveryOwner
      &&!["protocol_conflict","local_conflict"].includes(v.classification));
    if(!checkpoint)return false;
    if(!this.observationRecoveryActive){
      this.observationRecoveryActive=true;
      if(this.originalDeadlineAt!==undefined)this.observationRecoveryTimer=setTimeout(
        ()=>this.observationRecoveryAbort.abort(Error("team_handoff_recovery_authority_expired")),this.originalDeadlineAt-Date.now());
    }
    const saved=journal.observationFailed(checkpoint.identity.commitId,failure);
    const stopped=AbortSignal.any([signal,this.authorizationAbort.signal,this.observationRecoveryAbort.signal]);
    let timer:ReturnType<typeof setTimeout>|undefined;
    try {
      await untilStopped(new Promise<void>(resolve=>{
        const done=()=>{clearTimeout(timer);if(this.wakeObservation===done)this.wakeObservation=undefined;resolve();};
        this.wakeObservation=done;
        timer=setTimeout(done,Math.max(0,Math.min(saved.nextAttemptAt,this.originalDeadlineAt??Infinity)-Date.now()));
      }),stopped);
      current();return true; // Only the existing driver may observe/send the ACK.
    }finally{clearTimeout(timer);this.wakeObservation=undefined;}
  }
  private close(): Promise<void> {
    if (this.closeTask) return this.closeTask;
    this.stopping=true;
    clearTimeout(this.observationRecoveryTimer);
    const reason=Error("team_public_observation_closed");
    this.driverAbort?.abort(reason); this.authorizationAbort.abort(reason);
    this.activeRoleAbort?.abort(reason); this.wakeDriver?.();
    if (!this.driverTask && !this.advanceInFlight && !this.flow) {
      this.options.workspace.close(this.terminal);
      return this.closeTask=Promise.resolve();
    }
    const flow=this.flow?.stop(reason);
    return this.closeTask=Promise.allSettled([this.driverTask,this.advanceInFlight,flow]).then(()=>{
      this.options.workspace.close(this.terminal);
    });
  }
  advance(runId: string, signal: AbortSignal): Promise<void> {
    if (runId !== this.runId) return Promise.reject(Error("team_run_identity_changed"));
    this.ackRecoverySignal ??= signal;
    if (this.advanceInFlight) return this.advanceInFlight;
    const work=Promise.resolve().then(()=>this.advanceBounded(runId, signal, false));
    this.advanceInFlight=work;
    void work.finally(()=>{
      if(this.advanceInFlight===work)this.advanceInFlight=undefined;
      // An ACK can arrive while the observer is waiting for a much later due
      // time. Its durable confirmation wakes this same SSE without another send.
      if(this.wakeObservation&&!this.stopping&&!this.options.workspace.store
        .handoffAckRecoveryJournal(this.options.workspace.clientInstanceId,this.options.binding.threadId).pending(runId).length)this.wakeObservation();
    }).catch(()=>{});
    return work;
  }
  private async advanceBounded(runId: string, signal: AbortSignal, reconciled: boolean): Promise<void> {
    if (this.terminal || this.observationStopped) return;
    signal = AbortSignal.any([signal, this.authorizationAbort.signal]); signal.throwIfAborted();
    if (runId !== this.runId) throw new Error("team_run_identity_changed");
    const p = this.options;
    let budgetWaiting = this.budgetWaitObservations();
    const completedRecovery = p.acceptedRun?.roleCompletedResponseRecovery;
    // This exact stopped request is entering fresh server authorization, not
    // polling or executing under its expired budget-wait grant. Other waits
    // keep their ordinary expiry/backoff checks. The executor must still get
    // and validate the successor grant before forwarding any model request.
    if (!this.completedResponseAttempted && completedRecovery?.activeResume
      && /^[a-f0-9]{64}$/.test(completedRecovery.activeResumePermit ?? "")) {
      const recoveringWait = budgetWaiting.find(wait => wait.attemptId === completedRecovery.attemptId);
      if (recoveringWait) {
        const attempts = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts;
        const stopped = attempts.assertActiveCompletedResponseStopped(completedRecovery.attemptId, completedRecovery.completedResponse);
        if (stopped.seed.runId !== runId || stopped.budgetWait?.requestKey !== recoveringWait.requestKey)
          throw Error("team_completed_response_scope_changed");
        budgetWaiting = budgetWaiting.filter(wait => wait !== recoveringWait);
      }
    }
    if (budgetWaiting.length) {
      signal.throwIfAborted(); p.assertScope(); p.workspace.assertWriteOwnership();
      if (budgetWaiting.some(wait => !Number.isSafeInteger(wait.authorityExpiresAtMs) || wait.authorityExpiresAtMs <= Date.now())
        || this.originalDeadlineAt !== undefined && Date.now() >= this.originalDeadlineAt) throw Error("team_role_grant_expired");
      if (p.authGeneration?.() !== this.grantGeneration || this.grantGeneration && p.workspace.store.authRevoked(this.grantGeneration))
        throw Error("team_grant_request_revoked");
      if (budgetWaiting.every(wait => wait.nextCheckAt > Date.now())) return;
    }
    if (p.acceptedRun) {
      if (this.stopping) return;
      p.assertScope(); p.workspace.assertWriteOwnership();
      if (p.authGeneration?.() !== this.grantGeneration || this.grantGeneration && p.workspace.store.authRevoked(this.grantGeneration))
        throw Error("team_grant_request_revoked");
    }
    if (p.acceptedRun && !p.acceptedRun.initialPlanRecovery && !p.acceptedRun.acceptedReviewReport && !p.acceptedRun.reviewCorrection && !p.acceptedRun.reportCorrectionAttemptId && !p.acceptedRun.roleNotForwardedRecovery && !p.acceptedRun.roleCompletedResponseRecovery && !p.acceptedRun.reportedRoleResultRecovery && !p.acceptedRun.completedPlanRecovery && this.latestRun) {
      if(this.originalResumeReadNextAt>Date.now())return;
      const coordination = p.workspace.store.originalAckCoordination(p.acceptedRun.source.identity, p.acceptedRun.reconcileAfterAck.commitId);
      if (coordination?.state === "unknown" && coordination.nextCheckAt > Date.now()) return;
      const recovery = p.workspace.store.originalResumeCoordination(p.acceptedRun.source.identity, p.acceptedRun.reconcileAfterAck.commitId);
      const observation = recovery.journal.latest(recovery.bindingRaw);
      if (observation && observation.state !== "advanced" && observation.nextCheckAt > Date.now()) return;
    }
    const waiting=p.workspace.store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId).pending(runId);
    if(waiting.length&&waiting.every(v=>v.nextAttemptAt>Date.now()))return;
    let run:Record<string,unknown>;
    if(waiting.length){
      const controller=new AbortController(),querySignal=AbortSignal.any([signal,controller.signal]);
      const timer=setTimeout(()=>controller.abort(Error("team_handoff_run_check_timeout")),5000);
      try{run=await untilStopped(this.call("run_get",undefined,{runId},querySignal),querySignal);}
      catch(error){if(signal.aborted||error instanceof TeamPublicControlError&&error.status<500&&![408,429].includes(error.status))throw error;
        const journal=p.workspace.store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId);
        journal.check(waiting[0].identity.commitId);journal.checkFailed(waiting[0].identity.commitId);
        throw new TeamHandoffRecoverySaved(journal.get(waiting[0].identity.commitId)!,error);
      }finally{clearTimeout(timer);}
    }else{
      const controller=new AbortController(),querySignal=AbortSignal.any([signal,controller.signal]);
      const timer=setTimeout(()=>controller.abort(Error(budgetWaiting.length ? "team_budget_wait_observation_timeout" : "team_run_observation_timeout")),budgetWaiting.length ? 5000 : 15000);
      try{run=await untilStopped(this.call("run_get",undefined,{runId},querySignal),querySignal);}
      finally{clearTimeout(timer);}
    }
    this.latestRun=run;
    if (this.recoveryFence && (run.id !== this.recoveryFence.runId || String(run.version) !== this.recoveryFence.runVersion
      || String(run.worker_epoch) !== this.recoveryFence.workerEpoch)) throw Error("team_unstarted_grant_remote_changed");
    this.observedSignal = signal;
    if (run.id !== runId || run.session_id !== p.binding.threadId || !Array.isArray(run.tasks) || !Array.isArray(run.handoffs)) throw new Error("team_run_projection_invalid");
    if (p.acceptedRun) {
      const r = p.workspace.store.registration;
      if (run.project_id !== p.acceptedRun.source.projectId || run.client_instance_id !== p.workspace.clientInstanceId
        || run.workspace_id !== r.workspaceId || run.workspace_epoch !== r.workspaceEpoch
        || run.parent_run_id || run.workstream_kind === "intake") throw Error("team_accepted_run_remote_changed");
      if(p.acceptedRun.budgetObservation){
        const start=asObject(parseTeamJSON(p.acceptedRun.source.startBodyRaw!));
        const current=appliedTeamRunBudget({maxModelSteps:Number(start.max_model_steps),maxCostQuota:Number(start.max_cost_quota),policyVersion:start.budget_policy_version as string|undefined},p.acceptedRun.source,run);
        if(current.maxModelSteps!==p.budget.maxModelSteps||current.maxCostQuota!==p.budget.maxCostQuota
          ||canonicalJSON(run.budget_adjustment ?? null)!==canonicalJSON(p.acceptedRun.budgetObservation.budget_adjustment ?? null))throw Error("team_original_resume_budget_adjustment_invalid");
      }
    }
    const ackJournal=p.workspace.store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId);
    if (p.acceptedRun?.reviewCorrection || p.acceptedRun?.acceptedReviewReport) {
      const sourceAck = ackJournal.get(p.acceptedRun.reconcileAfterAck.commitId);
      if (!sourceAck) throw Error("team_accepted_run_ack_unconfirmed");
      ackJournal.proveAcknowledgedChain(sourceAck, run, p.workspace.file);
      const control = (p.acceptedRun.reviewCorrection ?? p.acceptedRun.acceptedReviewReport)!;
      const acceptedReport = p.acceptedRun.acceptedReviewReport;
      const reviewSuccessor = p.acceptedRun.reviewCorrectionSuccessor;
      const attempts = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts;
      const attempt = attempts.read(control.attemptId), task = run.tasks.map(asObject).find(value => value.id === attempt?.seed.taskId);
      // The successor executor owns preparation, active renewal and confirmed
      // unsent recovery. A paused run can be one of those valid entry states;
      // activation history alone cannot decide whether it may resume. Keep
      // terminal runs closed and let the component validate its current lease.
      const reviewRunAvailable = reviewSuccessor ? run.state === "paused" || run.state === "running" : run.state === "running";
      if (!attempt || !task || !reviewRunAvailable || task.state !== "running" || attempt.seed.runId !== runId
        || attempt.seed.runVersion !== run.version || attempt.seed.workerEpoch !== run.worker_epoch
        || (reviewSuccessor ? !p.roleExecutor.resumeReportSuccessor : acceptedReport ? !p.roleExecutor.resumeAcceptedReviewReport : !p.roleExecutor.resumeReviewCorrection) || this.reportCorrectionAttempted) throw Error("team_review_correction_reconciliation_required");
      if (acceptedReport) verifyTeamAcceptedReviewReportControl(acceptedReport, attempt, attempts.inspectStoppedAcceptedReview(attempt.id));
      else verifyTeamReviewCorrectionControl(p.acceptedRun.reviewCorrection!, attempt, reviewSuccessor
        ? attempts.assertReportSuccessorReentry(attempt.id, reviewSuccessor.receipt).reviewCorrection!.previous.terminal
        : attempts.inspectStoppedReviewCandidate(attempt.id));
      this.reportCorrectionAttempted = true;
      const input = { run, task, bundle: asObject(parseTeamJSON(attempt.seed.bundleRaw)), grant: attempt.grant!.grantSnapshot, historyRaw: attempt.seed.historyRaw, signal };
      const result = reviewSuccessor ? await p.roleExecutor.resumeReportSuccessor!(input, reviewSuccessor)
        : acceptedReport ? await p.roleExecutor.resumeAcceptedReviewReport!(input, acceptedReport)
        : await p.roleExecutor.resumeReviewCorrection!(input, p.acceptedRun.reviewCorrection!);
      if ((acceptedReport ? result.review : !result.review || !result.submitted) || result.attemptId !== attempt.id || result.modelStepId === control.originalModelStepId)
        throw Error("team_review_correction_result_unconfirmed");
      if (acceptedReport) {
        if (!p.roleExecutor.submitCompleted) throw Error("team_role_result_delivery_unavailable");
        await p.roleExecutor.submitCompleted(attempt.id, run, signal);
      }
      this.historyRaw = result.historyRaw;
      p.workspace.store.savePublicRunHistory(runId, p.binding.threadId, result.historyRaw);
      const saved = attempts.read(attempt.id)!;
      const review = saved.reviews?.at(-1);
      if (!review) throw Error("team_review_correction_result_unconfirmed");
      const receipt = teamAcceptedReviewReceipt(review.serverReceiptRaw, review, runId, attempt.seed.taskId);
      if (acceptedReport) {
        // Final reporting is a separate operation. Its accepted review may have
        // arrived through a stopped successor; old correction flags stay intact.
        const intent = saved.acceptedReviewReport;
        if (!intent?.preparation) throw Error("team_accepted_review_report_unverified");
        verifyTeamAcceptedReviewReportControl(acceptedReport, saved, review);
        const authority = teamAcceptedReviewReportAuthority(intent.preparation.grant.grantSnapshot.report_correction);
        if (authority.accepted_review_id !== acceptedReport.acceptedReviewId
          || authority.original_model_step_id !== acceptedReport.originalModelStepId
          || authority.report_digest !== acceptedReport.originalReviewDigest
          || authority.source_submission_id !== acceptedReport.sourceSubmissionId
          || authority.source_result_digest !== acceptedReport.sourceResultDigest) throw Error("team_accepted_review_report_unverified");
        this.reviewCorrectionCheckpoint = { schema: "team-review-correction-checkpoint/v1", run_id: runId, task_id: attempt.seed.taskId,
          attempt_id: attempt.id, original_step_id: acceptedReport.originalModelStepId,
          model_step_id: result.modelStepId, correction_id: authority.id,
          source_result_digest: acceptedReport.sourceResultDigest, review_receipt: receipt,
          project_completed: false, continuation_deferred: true, boundary: "accepted_review_report" };
        this.observationStopped = true;
        return;
      }
      if (!saved.reviewCorrection || !(reviewSuccessor ? saved.reportSuccessor?.reviewAcceptedAtMs : saved.reviewCorrection.reviewAcceptedAtMs)) throw Error("team_review_correction_result_unconfirmed");
      this.reviewCorrectionCheckpoint = { schema: "team-review-correction-checkpoint/v1", run_id: runId, task_id: attempt.seed.taskId,
        attempt_id: attempt.id, original_step_id: saved.reviewCorrection.control.originalModelStepId,
        model_step_id: result.modelStepId, correction_id: teamReviewCorrectionAuthority((reviewSuccessor ? saved.grant! : saved.reviewCorrection.preparation!.grant).grantSnapshot.report_correction).id,
        source_result_digest: saved.reviewCorrection.control.sourceResultDigest,
        review_receipt: receipt, project_completed: false, continuation_deferred: true,
        boundary: "review_decision_correction" };
      this.observationStopped = true;
      return;
    }
    if (p.acceptedRun?.reportedRoleResultRecovery) {
      const expected = p.acceptedRun.reportedRoleResultRecovery;
      const roles = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
      const attempt = roles.attempts.listRun(runId).find(value => value.id === expected.attemptId);
      roles.attempts.assertStoppedReportAcknowledged(expected.attemptId);
      const candidate = assertReportedRoleCandidate(expected, attempt, run), registration = p.workspace.store.registration;
      if (!attempt || attempt.scope.authGeneration !== p.binding.ownerScope.generation || attempt.scope.accountScope !== registration.accountScope
        || attempt.scope.clientInstanceId !== p.workspace.clientInstanceId || attempt.scope.workspaceId !== registration.workspaceId
        || attempt.scope.workspaceEpoch !== registration.workspaceEpoch || attempt.scope.physicalWorkspaceId !== registration.physical.physicalId
        || attempt.scope.projectKey !== registration.projectKey || roles.attempts.listPending(runId).length) throw Error("team_reported_role_candidate_unverified");
      const completed = ackJournal.get(expected.commitId);
      if (completed?.state === "acked") {
        ackJournal.prove(completed, run, p.workspace.file, false);
      } else {
        // This feature consumes an acknowledged result, with no pending report.
        // Unrelated role recovery cannot become a prerequisite for its handoff.
        await this.commitCandidate(run, candidate, signal);
      }
      // Only this delivery was requested. Do not acquire a grant, coordinate
      // another role, or turn a committed report into public task completion.
      this.observationStopped = true;
      return;
    }
    const resumingNotForwarded = !!p.acceptedRun?.roleNotForwardedRecovery && !this.notForwardedAttempted && ["paused","running"].includes(String(run.state));
    const resumingReportSuccessor = !!p.acceptedRun?.reportSuccessorReceipt && !this.reportCorrectionAttempted && run.state === "paused";
    const continuationWait = isTeamContextContinuationWait(run);
    if (!continuationWait && !resumingNotForwarded && !resumingReportSuccessor && ["paused","cancel_requested","awaiting_quiescence","canceled","failed"].includes(String(run.state))) {
      ackJournal.stop(runId,run.state==="paused"?"pause":"cancel");
    }
    if (this.recoveryFence && this.recoveryTaskPinned) {
      const original = run.tasks.map(asObject).find(task => task.id === this.recoveryFence!.taskId);
      if (!original || !["ready", "running"].includes(String(original.state))
        || String(original.version) !== String(BigInt(this.recoveryFence.taskRevision) + (original.state === "running" ? 1n : 0n))) throw Error("team_unstarted_grant_remote_changed");
    }
    if (p.side && (run.parent_run_id !== p.side.parentRunId || run.workstream_id !== runId || run.workstream_kind !== "intake"
      || run.project_id !== p.side.projectId || run.handoffs.length !== 0)) throw new Error("team_side_run_identity_mismatch");
    this.finishFirstRunObservation?.();
    // A stopped run may still have an immutable proposal whose reply was lost.
    // The producer only reconciles it; stopped state forbids a new POST.
    if (!p.side && ["paused", "completed", "canceled", "failed"].includes(String(run.state)))
      await p.visualCandidates?.advance(run, signal);
    if (p.acceptedRun && !continuationWait && !resumingNotForwarded && !resumingReportSuccessor && ["paused", "cancel_requested", "awaiting_quiescence", "canceled", "failed"].includes(String(run.state))) {
      // This attach only resumes unfinished execution. A stop observed after
      // preparation invalidates it before report writes or coordination.
      this.observationStopped = run.state !== "canceled" && run.state !== "failed";
      this.terminal = !this.observationStopped; return;
    }
    // Observing old starts and delivering original tool facts is allowed after
    // stop. This interface cannot restore a grant or launch a role/tool.
    let factRecoveryError: unknown;
    try { await p.roleExecutor.recoverOperationFacts?.(run, signal); } catch (error) { factRecoveryError = error; }
    if (budgetWaiting.length && !["paused", "completed", "canceled", "failed", "cancel_requested", "awaiting_quiescence"].includes(String(run.state))) {
      // The saved refusal remains queryable. Even a later budget change grants
      // no permission to resume/reassign this unknown original role attempt.
      await this.flow?.stop(Error("team_role_budget_wait_saved"));
      if (factRecoveryError) throw factRecoveryError;
      const timeout = new AbortController(), bounded = AbortSignal.any([signal, timeout.signal]);
      const timer = setTimeout(() => timeout.abort(Error("team_budget_wait_observation_timeout")), 5000);
      try {
        const snapshot = await untilStopped(this.call("run_waits_get", undefined, { runId }, bounded), bounded);
        p.assertScope(); signal.throwIfAborted();
        if (!p.roleExecutor.observeBudgetWaits) throw Error("team_budget_wait_observer_unavailable");
        p.roleExecutor.observeBudgetWaits(run, snapshot, Date.now());
      } finally { clearTimeout(timer); }
      return;
    }
    let handoffRecovered = false;
    try {
      // A workstream owns its reply in the run snapshot. It must never fall
      // back to the parent project's HANDOFF (including after restart), or a
      // side-turn could publish unrelated parent output and lose its durable
      // assistant reply.
      if (!p.side && !run.parent_run_id && !run.workstream_id && p.workspace.store) handoffRecovered = await recoverTeamVisualHandoff({ store: p.workspace.store, file: p.workspace.file,
        clientInstanceId: p.workspace.clientInstanceId, threadId: p.binding.threadId, run, transport: p.transport, signal, assertCurrent: p.assertScope });
    } catch (error) { factRecoveryError = factRecoveryError ? new AggregateError([factRecoveryError, error], "team_fact_recovery_incomplete") : error; }
    // A lost result ACK must not delay the existing stop coordinator.
    if (run.state === "cancel_requested" || run.state === "awaiting_quiescence") {
      await this.call("run_reconcile", { client_instance_id: p.workspace.clientInstanceId }, { runId }, signal);
      if (factRecoveryError) throw factRecoveryError;
      return;
    }
    if (factRecoveryError) throw factRecoveryError;
    if (handoffRecovered) return; // Re-read the server run before any role/ACK.
    if (p.acceptedRun?.roleCompletedResponseRecovery && !this.completedResponseAttempted && run.state === "running") {
      const control = p.acceptedRun.roleCompletedResponseRecovery;
      if (!p.roleExecutor.resumeCompletedResponse || !p.roleExecutor.submitCompleted) throw Error("team_completed_response_recovery_unavailable");
      const attempts = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts;
      const attempt = control.deliveredRejection?attempts.assertDeliveredRejectionStopped(control.attemptId,control.completedResponse,control.deliveredRejection,control.preparedPredecessor)
        :control.activeResume?attempts.assertActiveCompletedResponseStopped(control.attemptId,control.completedResponse):attempts.assertCompletedResponseStopped(control.attemptId, control.completedResponse, control.ordinary, control.reconciled);
      const task = Array.isArray(run.tasks) ? run.tasks.find(value => value?.id === attempt.seed.taskId) : undefined;
      if (!task) throw Error("team_completed_response_scope_changed");
      this.completedResponseAttempted = true;
      const result = await p.roleExecutor.resumeCompletedResponse({ run, task, bundle: {}, grant: {}, historyRaw: attempt.seed.historyRaw, signal }, control);
      if (result.review ? !result.submitted : result.attemptId !== attempt.id) throw Error("team_completed_response_result_changed");
      this.historyRaw = result.historyRaw; p.workspace.store.savePublicRunHistory(runId, p.binding.threadId, this.historyRaw);
      if (!result.review) await p.roleExecutor.submitCompleted(attempt.id, await this.call("run_get", undefined, { runId }, signal), signal);
      return;
    }
    if (resumingNotForwarded) {
      const control = p.acceptedRun!.roleNotForwardedRecovery!;
      if (!p.roleExecutor.resumeNotForwarded || !p.roleExecutor.submitCompleted) throw Error("team_not_forwarded_recovery_unavailable");
      const attempts = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts;
      const attempt = control.resumePreparedGrantId ? attempts.assertNotForwardedPreparedStopped(control.attemptId, control.receipt, control.resumePreparedGrantId)
        : attempts.assertNotForwardedStopped(control.attemptId, control.receipt);
      const task = Array.isArray(run.tasks) ? run.tasks.find(value => value?.id === attempt.seed.taskId) : undefined;
      if (!task) throw Error("team_not_forwarded_scope_changed");
      this.notForwardedAttempted = true;
      const result = await p.roleExecutor.resumeNotForwarded({ run, task, bundle: {}, grant: {}, historyRaw: attempt.seed.historyRaw, signal }, { ...control, ackCommitId: p.acceptedRun!.reconcileAfterAck.commitId });
      if (result.review ? !result.submitted : result.attemptId !== attempt.id) throw Error("team_not_forwarded_result_changed");
      this.historyRaw = result.historyRaw;
      p.workspace.store.savePublicRunHistory(runId, p.binding.threadId, this.historyRaw);
      if (!result.review) await p.roleExecutor.submitCompleted(attempt.id, await this.call("run_get", undefined, { runId }, signal), signal);
      return;
    }
    if (p.acceptedRun?.reportCorrectionAttemptId && !this.reportCorrectionAttempted) {
      const receipt = p.acceptedRun.reportSuccessorReceipt;
      if (!(receipt ? p.roleExecutor.resumeReportSuccessor : p.roleExecutor.resumeReportCorrection) || !p.roleExecutor.submitCompleted) throw Error("team_report_correction_unavailable");
      const attempts = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts;
      const attempt = receipt ? attempts.assertReportSuccessorReentry(p.acceptedRun.reportCorrectionAttemptId, receipt)
        : attempts.assertReportCorrectionStopped(p.acceptedRun.reportCorrectionAttemptId);
      const task = Array.isArray(run.tasks) ? run.tasks.find(value => value?.id === attempt.seed.taskId) : undefined;
      if (!task) throw Error("team_report_correction_scope_changed");
      this.reportCorrectionAttempted = true;
      if (receipt && (attempt.state === "complete" || attempt.state === "report-acked")) {
        if (attempt.seed.runId!==runId || attempt.seed.runVersion!==run.version || attempt.seed.workerEpoch!==run.worker_epoch
          || attempt.scope.authGeneration!==p.binding.ownerScope.generation || attempt.scope.clientInstanceId!==p.workspace.clientInstanceId)
          throw Error("team_report_correction_scope_changed");
        if(attempt.state==="complete") {
          await p.roleExecutor.submitCompleted(attempt.id,run,signal);
          return; // Re-read the actual report ACK/candidate; no grant or native execution.
        }
        // The existing source_handoff_ack branch below owns a saved report ACK.
      } else if (receipt && attempt.reportSuccessor?.preparation) {
        if (!p.roleExecutor.observeReportSuccessor) throw Error("team_report_successor_observation_unavailable");
        await p.roleExecutor.observeReportSuccessor(attempt.id,signal);
        this.observationStopped = true; return;
      } else {
      const roleInput = { run, task, bundle: {}, grant: {}, historyRaw: attempt.seed.historyRaw, signal };
      const corrected = receipt ? await p.roleExecutor.resumeReportSuccessor!(roleInput, {attemptId:attempt.id,receipt,ackCommitId:p.acceptedRun.reconcileAfterAck.commitId})
        : await p.roleExecutor.resumeReportCorrection!(roleInput, {attemptId:attempt.id});
      if (corrected.attemptId !== attempt.id || corrected.review) throw Error("team_report_correction_changed");
      this.historyRaw = corrected.historyRaw;
      p.workspace.store.savePublicRunHistory(runId, p.binding.threadId, this.historyRaw);
      await p.roleExecutor.submitCompleted(attempt.id, receipt ? await this.call("run_get", undefined, {runId}, signal) : run, signal);
      return; // Continue the same coordinator through its next fresh run_get.
      }
    }
    if (p.acceptedRun?.reportCorrectionCompletionBoundary === "source_handoff_ack") {
      // The original correction receipt selects the candidate. No next role,
      // planner, dispatch or ordinary ACK can run in this delivery-only branch.
      const roles = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
      const attempt = roles.attempts.listRun(runId).find(value => value.id === p.acceptedRun!.reportCorrectionAttemptId);
      if (!attempt?.serverReceiptRaw || attempt.state !== "report-acked" || !attempt.report || roles.attempts.listPending(runId).length)
        throw Error("team_reported_role_candidate_unverified");
      const registration = p.workspace.store.registration;
      if (attempt.scope.authGeneration !== p.binding.ownerScope.generation || attempt.scope.accountScope !== registration.accountScope
        || attempt.scope.clientInstanceId !== p.workspace.clientInstanceId || attempt.scope.workspaceId !== registration.workspaceId
        || attempt.scope.workspaceEpoch !== registration.workspaceEpoch || attempt.scope.physicalWorkspaceId !== registration.physical.physicalId
        || attempt.scope.projectKey !== registration.projectKey) throw Error("team_reported_role_candidate_unverified");
      const receipt = asObject(asObject(parseTeamJSON(attempt.serverReceiptRaw)).data);
      const candidate = Array.isArray(run.handoffs) ? run.handoffs.map(asObject).find(value => value.id === receipt.candidate_id) : undefined;
      if (!candidate) throw Error("team_reported_role_candidate_unverified");
      const expected: TeamReportedRoleCandidate = { attemptId: attempt.id, runId, taskId: attempt.seed.taskId,
        candidateId: String(candidate.id), commitId: String(candidate.commit_id), runVersion: attempt.seed.runVersion,
        workerEpoch: attempt.seed.workerEpoch, sourceEventSequence: Number(run.event_sequence),
        baseReceiptId: String(candidate.base_receipt_id), fileDigest: String(candidate.file_digest), payloadDigest: String(candidate.payload_digest) };
      assertReportedRoleCandidate(expected, attempt, run);
      await this.commitCandidate(run, candidate, signal);
      const ack = ackJournal.get(expected.commitId);
      if (!ack || ack.state !== "acked") return; // Existing journal owns ACK retry/backoff.
      ackJournal.prove(ack, run, p.workspace.file);
      this.sourceHandoffCheckpoint = { schema: "team-source-handoff-checkpoint/v1", run_id: runId, task_id: expected.taskId,
        attempt_id: attempt.id, candidate_id: expected.candidateId, commit_id: expected.commitId,
        context_receipt_id: ack.identity.contextReceiptId, file_digest: expected.fileDigest, payload_digest: expected.payloadDigest,
        report_digest: attempt.report.digest, local_ack: true, coordination_deferred: true, project_completed: false };
      this.observationStopped = true;
      return;
    }
    // A report ACK may have been lost even though the task is no longer ready.
    // Drain only complete durable results before choosing another role/handoff.
    const recoveringAllowed = !["canceled", "failed", "cancel_requested", "awaiting_quiescence"].includes(String(run.state));
    const recovered = recoveringAllowed ? await p.roleExecutor.recoverCompleted?.(run, signal) : undefined;
    if (recovered) {
      if (!recovered.submitted || !Array.isArray(parseTeamJSON(recovered.historyRaw)) || Buffer.byteLength(recovered.historyRaw) > 2 * 1024 * 1024) throw new Error("team_role_recovery_invalid");
      this.historyRaw = recovered.historyRaw;
      p.workspace.store.savePublicRunHistory(runId, p.binding.threadId, this.historyRaw);
      return;
    }
    if (["canceled", "failed"].includes(String(run.state))) { this.terminal = true; return; }
    if (run.state === "paused") { this.observationStopped = true; return; }
    const pendingAck=ackJournal.pending(runId);
    if(pendingAck.length){
      for(const checkpoint of pendingAck.filter(v=>v.nextAttemptAt<=Date.now()).slice(0,1)) {
        await recoverTeamHandoffAck({journal:ackJournal,checkpoint,run,file:p.workspace.file,transport:p.transport,signal,
          assertCurrent:()=>{p.assertScope();p.workspace.assertWriteOwnership();},
          maySend:()=>checkpoint.identity.ownerInstanceId===this.ackRecoveryOwner&&!this.stopping
            &&!this.authorizationAbort.signal.aborted&&!this.ackRecoverySignal?.aborted&&!signal.aborted});
      }
      return; // No role/model/tool execution until the original ACK is confirmed.
    }
    if(ackJournal.stopped(runId)){this.observationStopped=true;return;}
    if (run.state === "completed") {
      signal.throwIfAborted();p.assertScope();p.workspace.assertWriteOwnership();
      ackJournal.confirmLegacyCompletedProject(run);
      this.completedTurnReply = readTeamWorkstreamTurnReply(run);
      this.terminal = true; return;
    }
    if(p.acceptedRun?.completedPlanRecovery&&!this.acceptedRunReconcileAttempted){
      // This response is already complete and billed. Its exact candidate,
      // verified at the current event cursor, needs the ordinary local commit
      // and ACK, never another planner wake or a reset of an older journal.
      const expected=p.acceptedRun.completedPlanRecovery;
      const delivered=ackJournal.get(expected.commitId);
      if(delivered?.state==="acked"){
        const i=delivered.identity;
        if(i.runId!==expected.runId||i.candidateId!==expected.candidateId||i.candidateKind!=="plan"||i.runVersion!==expected.runVersion
          ||i.workerEpoch!==expected.workerEpoch||i.baseReceiptId!==expected.baseReceiptId||i.fileDigest!==expected.fileDigest||i.payloadDigest!==expected.payloadDigest)
          throw Error("team_accepted_run_ack_unconfirmed");
        ackJournal.prove(delivered,run,p.workspace.file,false);this.acceptedRunReconcileAttempted=true;
      }else{
        const candidate=assertCompletedSourceIDsCandidate(expected,run);
        const ack=ackJournal.get(p.acceptedRun.reconcileAfterAck.commitId);
        if(!ack||ack.state!=="acked"||ack.identity.candidateKind!=="role_result"||ack.identity.contextReceiptId!==expected.baseReceiptId)
          throw Error("team_accepted_run_ack_unconfirmed");
        ackJournal.prove(ack,run,p.workspace.file,false);
        await this.commitCandidate(run,candidate,signal);
        this.acceptedRunReconcileAttempted=true;return;
      }
    }
    if (p.acceptedRun && !p.acceptedRun.reportCorrectionAttemptId && !p.acceptedRun.roleNotForwardedRecovery && !p.acceptedRun.roleCompletedResponseRecovery && !p.acceptedRun.completedPlanRecovery && !this.acceptedRunReconcileAttempted) {
      const ack = ackJournal.get(p.acceptedRun.reconcileAfterAck.commitId);
      if (!ack || ack.state !== "acked" || ack.identity.runId !== runId || ack.identity.candidateKind !== "role_result")
        throw Error("team_accepted_run_ack_unconfirmed");
      ackJournal.prove(ack, run, p.workspace.file, false);
      const originalCandidate = run.handoffs.map(asObject).find(value => value.id === ack.identity.candidateId);
      if (originalCandidate && (originalCandidate.state !== "accepted" || originalCandidate.commit_id !== ack.identity.commitId
        || originalCandidate.committed_receipt_id !== ack.identity.contextReceiptId)) throw Error("team_accepted_run_ack_unconfirmed");
      // A committed handoff can legitimately advance the original Run into
      // continuation planning. Reconcile through the current authenticated
      // server state; this does not reopen a paused Run or an old role grant.
      if (!["planning", "running", "awaiting_client_commit"].includes(String(run.state))) throw Error("team_accepted_run_not_running");
      const identity = p.acceptedRun.source.identity, commitId = ack.identity.commitId;
      const previous = p.workspace.store.originalAckCoordination(identity, commitId);
      if (previous?.state === "confirmed") {
        if (run.state === "planning") {
          await this.reconcileAuthorizedOriginalResume(run, signal); return;
        }
        const recovery=p.workspace.store.originalResumeCoordination(identity,commitId), observed=recovery.journal.latest(recovery.bindingRaw);
        if(observed && observed.state!=="advanced")recovery.journal.observe(observed,run);
        this.acceptedRunReconcileAttempted = true;
      }
      else {
        if (previous && previous.nextCheckAt > Date.now()) return;
        // The same logical coordinator request is durable before I/O. Its
        // bounded retry keeps the original body and server planner/outbox keys;
        // it never restarts a completed model step or creates another Run.
        let claimed = false;
        const deadline = new AbortController(), reconcileSignal = AbortSignal.any([signal, deadline.signal]);
        const timer = setTimeout(() => deadline.abort(Error("team_accepted_run_reconcile_timeout")), 15000);
        try {
          await untilStopped(this.call("run_reconcile", { client_instance_id: p.workspace.clientInstanceId }, { runId }, reconcileSignal,
            () => { if (this.stopping || ackJournal.stopped(runId)) throw Error("team_accepted_run_stopped");
              if (!claimed) { claimed = p.workspace.store.claimOriginalAckCoordination(identity, commitId);
                if (!claimed) throw Error("team_accepted_run_coordination_not_due"); } }), reconcileSignal);
          p.workspace.store.confirmOriginalAckCoordination(identity, commitId);
          this.acceptedRunReconcileAttempted = true;
        } catch (error) {
          signal.throwIfAborted();
          if (claimed) p.workspace.store.failOriginalAckCoordination(identity, commitId,
            error instanceof TeamPublicControlError ? { status: error.status, code: error.code } : { code: "transport_unconfirmed" });
          p.assertScope(); p.workspace.assertWriteOwnership();
          if (this.stopping || ackJournal.stopped(runId) || p.authGeneration?.() !== this.grantGeneration
            || this.grantGeneration && p.workspace.store.authRevoked(this.grantGeneration)) throw error;
          if (!claimed) { if (error instanceof Error && error.message === "team_accepted_run_coordination_not_due") return; throw error; }
          if (error instanceof TeamPublicControlError && [401, 403].includes(error.status)) throw error;
          return; // Unknown remains persisted; observation and the due check continue.
        } finally { clearTimeout(timer); }
        await this.advanceBounded(runId, signal, true); return;
      }
    }
    if(this.observationRecoveryActive){
      // The ACK is reconciled. Resume ordinary server-governed progression;
      // no old role/model/tool is replayed by the observer recovery hook.
      clearTimeout(this.observationRecoveryTimer);this.observationRecoveryActive=false;
    }
    const handoffs = p.acceptedRun ? run.handoffs.map(asObject).filter(candidate => {
      if (candidate.state !== "accepted" || candidate.kind !== "role_result" && !((p.acceptedRun?.reportCorrectionAttemptId || p.acceptedRun?.roleNotForwardedRecovery || p.acceptedRun?.roleCompletedResponseRecovery) && candidate.kind === "plan")
        && !(p.acceptedRun?.completedPlanRecovery?.candidateId===candidate.id&&candidate.kind==="plan")) return true;
      const ack = ackJournal.get(String(candidate.commit_id));
      if (!ack || ack.state !== "acked" || ack.identity.runId !== runId || ack.identity.candidateId !== candidate.id
        || ack.identity.contextReceiptId !== candidate.committed_receipt_id) throw Error("team_accepted_run_ack_unconfirmed");
      ackJournal.prove(ack, run, p.workspace.file, false); return false;
    }) : run.handoffs;
    if (handoffs.length) { await this.commitCandidate(run, asObject(handoffs[0]), signal); return; }
    if (!p.side) await p.visualCandidates?.advance(run, signal);
    if (run.state !== "running") return;
    if (!run.tasks.some(value => ["ready", "running", "waiting_tool"].includes(String(asObject(value).state)))) return;
    let acquired: Awaited<ReturnType<TeamPublicRunSession["acquireJournaledGrant"]>>;
    try { acquired = await this.acquireJournaledGrant(run, signal); }
    catch (error) {
      // The server may admit a patrol between watch and ordinary issuance.
      // Keep the original request journal and re-read on the next advance.
      if (error instanceof TeamGrantRequestError && error.status === 409
        && ["team_coordinator_replanned", "team_patrol_pending"].includes(error.code)) {
        // Existing grants replay before this exact server gate. It proves a
        // prepared ordinary request has no grant, so let admitted patrol run.
        // Keep its token and the run/worker fence until an actual claim.
        if (error.code === "team_patrol_pending") this.recoveryTaskPinned = false;
        return;
      }
      throw error;
    }
    if (!acquired) {
      if (!reconciled && run.tasks.some(value => asObject(value).state === "ready")) {
        await this.call("run_reconcile", { client_instance_id: p.workspace.clientInstanceId }, { runId }, signal);
        await this.advanceBounded(runId, signal, true);
      }
      return;
    }
    const { task, grant, journal, requestRef, executionSnapshot } = acquired, taskId = exactID(task.id);
    const bundle = await this.call("role_bundle_get", undefined, { runId, taskId }, signal);
    if (task.has_role_bundle === true && bundle.bundle_digest !== task.bundle_digest) throw new Error("team_role_bundle_changed");
    if (grant.bundle_digest !== bundle.bundle_digest || grant.run_id !== runId || grant.task_id !== taskId) throw new Error("team_role_grant_mismatch");
    if (bundle.input_snapshot_id !== executionSnapshot.snapshotId || bundle.input_digest !== executionSnapshot.digest
      || bundle.project_id !== run.project_id || bundle.workspace_epoch !== run.workspace_epoch
      || bundle.run_id !== runId || bundle.task_id !== taskId) throw new Error("team_role_execution_snapshot_changed");
    signal.throwIfAborted(); journal.claimExecution(requestRef);
    // The durable claim now owns recovery. Do not retain an admission fence
    // across later legitimate cancel/replan epochs.
    this.recoveryFence = undefined;
    const roleAbort=this.activeRoleAbort=new AbortController();
    const detached=()=>roleAbort.abort(signal.reason);signal.addEventListener("abort",detached,{once:true});if(signal.aborted)detached();
    let result:Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>;
    try{result=await p.roleExecutor.execute({ run, task, bundle, grant, historyRaw: this.historyRaw, signal:roleAbort.signal });}
    catch(error){
      if (!(error instanceof TeamRoleBudgetWaitSaved)) throw error;
      p.assertScope(); signal.throwIfAborted(); p.workspace.assertWriteOwnership();
      if (!this.budgetWaitObservations().some(wait => wait.taskId === taskId)) throw Error("team_budget_wait_fact_missing");
      await this.flow?.stop(error);
      return;
    }
    finally{signal.removeEventListener("abort",detached);if(this.activeRoleAbort===roleAbort)this.activeRoleAbort=undefined;}
    p.assertScope();
    if (!Array.isArray(parseTeamJSON(result.historyRaw)) || Buffer.byteLength(result.historyRaw) > 2 * 1024 * 1024) throw new Error("team_history_too_large");
    this.historyRaw = result.historyRaw;
    p.workspace.store.savePublicRunHistory(runId, p.binding.threadId, this.historyRaw);
    journal.finishExecution(requestRef);
    if(result.submitted)return;
    if (result.attemptId) {
      if (!p.roleExecutor.submitCompleted) throw new Error("team_role_report_delivery_unavailable");
      await p.roleExecutor.submitCompleted(result.attemptId, run, signal); return;
    }
    // The secret is sealed in the request journal; execution facts contain no token.
    const body = result.review ? { action: "review", review_task_id: taskId, model_step_id: exactID(result.modelStepId),
      client_instance_id: p.workspace.clientInstanceId, result: result.result }
      : { grant_id: grant.grant_id, grant_token: grant.token, client_instance_id: p.workspace.clientInstanceId,
        model_step_id: exactID(result.modelStepId), result: result.result };
    const submitted = await this.call("role_result", body, { runId }, signal);
    if (submitted.kind === "assistant_reply") {
      if (!run.workstream_id || !run.parent_run_id
        || (submitted.state === "completed" ? submitted.completion_scope !== "turn" : submitted.completion_scope !== undefined && submitted.completion_scope !== "turn")
        || !["completed", "running", "awaiting_user", "awaiting_assistant", "needs_rebase"].includes(String(submitted.state))) throw new Error("team_workstream_reply_invalid");
      // The reply has no HANDOFF candidate. The next run_get, rather than this
      // submission response, supplies the authoritative completion snapshot.
      return;
    }
  }
  private async commitCandidate(run: Record<string, unknown>, candidate: Record<string, unknown>, signal: AbortSignal): Promise<void> {
    const deadline = new AbortController(), combined = AbortSignal.any([signal, deadline.signal]);
    const end = performance.now() + 9000;
    const check = () => { if (performance.now() >= end) deadline.abort(Error("team_handoff_commit_timeout"));
      combined.throwIfAborted(); this.options.assertScope(); this.options.workspace.assertWriteOwnership(); };
    let reject!: (e: unknown) => void;
    const stopped = new Promise<never>((_, r) => { reject = r; }), cancel = () => reject(combined.reason);
    const timer = setTimeout(() => deadline.abort(Error("team_handoff_commit_timeout")), 9000);
    combined.addEventListener("abort", cancel, { once: true });
    const task = this.documentTail.then(() => { check(); return this.commitCandidateLocked(run, candidate, combined, check); });
    this.documentTail = task.catch(() => {});
    try { combined.throwIfAborted(); await Promise.race([task, stopped]); }
    catch(error){
      if(deadline.signal.aborted&&!signal.aborted&&typeof candidate.commit_id==="string"){
        const journal=this.options.workspace.store.handoffAckRecoveryJournal(this.options.workspace.clientInstanceId,this.options.binding.threadId);
        const checkpoint=journal.get(candidate.commit_id);
        if(checkpoint?.state==="pending")throw new TeamHandoffRecoverySaved(journal.failed(candidate.commit_id,error),error);
      }
      throw error;
    }
    finally { clearTimeout(timer); combined.removeEventListener("abort", cancel); }
  }
  private async commitCandidateLocked(run: Record<string, unknown>, candidate: Record<string, unknown>, signal: AbortSignal, check: () => void): Promise<void> {
    check();
    const p = this.options, { store, file } = p.workspace, runId = exactID(run.id), candidateId = exactID(candidate.id), commitId = exactID(candidate.commit_id);
    if(candidate.kind==="role_result"||candidate.kind==="project_result"){
      const roles=store.roleExecutionJournal(p.binding.ownerScope.generation,p.workspace.clientInstanceId);
      for(const attempt of roles.attempts.listRun(runId)){
        if(!attempt.savedResultAcknowledgement||candidate.kind==="role_result"&&attempt.seed.taskId!==candidate.task_id)continue;
        const complete=roles.attempts.completeStoppedSavedResultHistory(attempt.id,this.historyRaw);
        if(complete!==this.historyRaw){check();store.savePublicRunHistory(runId,p.binding.threadId,complete);this.historyRaw=complete;}
      }
    }
    if (typeof candidate.content !== "string") throw new Error("team_handoff_candidate_invalid");
    const parsed = validateTeamHandoff(candidate.content);
    if (parsed.fileDigest !== candidate.file_digest || parsed.payloadDigest !== candidate.payload_digest || parsed.lastCommitId !== commitId) throw new Error("team_handoff_candidate_digest_mismatch");
    if (candidate.kind === "flow_check_result" && candidate.state === "accepted") {
      const prior = store.acceptedContext("handoff:" + commitId), intent = store.handoffIntent(commitId);
      const envelope = prior && asObject(parseTeamJSON(prior.rawBody)), handoff = envelope && asObject(envelope.handoff);
      if (!prior || !intent || intent.state !== "committed" || intent.candidateRaw !== candidate.content
        || prior.receipt.context_receipt_id !== candidate.committed_receipt_id || envelope?.base_context_receipt_id !== candidate.base_receipt_id
        || envelope?.client_instance_id !== p.workspace.clientInstanceId || envelope?.session_id !== p.binding.threadId
        || envelope?.workspace_id !== store.registration.workspaceId || envelope?.workspace_epoch !== store.registration.workspaceEpoch
        || handoff?.file_digest !== candidate.file_digest || handoff?.payload_digest !== candidate.payload_digest) throw Error("team_flow_original_ack_unverified");
      check(); store.acknowledgeOutbox(commitId); return; // Historical ACK never rewrites today's HANDOFF.
    }
    if (candidate.run_version !== run.version) throw new Error("team_handoff_candidate_invalid");
    let intent = store.handoffIntent(commitId);
    if (!intent) {
      const base = file.read();
      if (base === null || teamBytesDigest(base) !== candidate.base_file_digest) throw new Error("team_handoff_file_conflict");
      const receipt = store.currentContextReceipt(p.workspace.clientInstanceId, p.binding.model.slice(5), p.binding.threadId, "native");
      if (receipt?.receiptId !== candidate.base_receipt_id) throw new Error("team_handoff_receipt_conflict");
      assertTeamDocumentRegistryTransition(base, candidate.content);
      check(); intent = store.prepareHandoff(commitId, base, candidate.content);
    } else if (intent.candidateRaw !== candidate.content) throw new Error("team_handoff_candidate_changed");
    assertTeamDocumentRegistryTransition(intent.baseRaw, candidate.content);
    // A crash can leave the file and native proof committed before SQLite's
    // completion record. Recover that exact candidate before attempting CAS.
    check(); const committed=file.read()===candidate.content?store.recoverHandoff(commitId):store.applyHandoff(commitId,check);
    check();
    if (committed !== "committed" || file.inspectCommit(commitId) !== "durably_applied") throw new Error("team_handoff_commit_unverified");
    const key = "handoff:" + commitId;
    const pending = store.pendingContexts().find(value => value.idempotencyKey === key);
    const current = store.currentContextReceipt(p.workspace.clientInstanceId, p.binding.model.slice(5), p.binding.threadId, "native");
    let accepted=store.acceptedContext(key);
    if (!accepted && current && current.receiptId === candidate.base_receipt_id) {
      check(); const context: TeamControlRequest = pending ? { action: "project_context", projectId: current.projectId, body: Buffer.from(pending.rawBody) } : this.prepareContext(candidate.content, key, intent.baseRaw);
      const receipt = await this.call(context.action, context.body!, context, signal, check);
      check();
      this.acceptReceipt(context, receipt); accepted=store.acceptedContext(key);
    }
    const acceptedEnvelope=accepted?parseTeamJSON(accepted.rawBody) as Record<string,unknown>:undefined;
    const acceptedHandoff=acceptedEnvelope?.handoff as Record<string,unknown>|undefined;
    const receiptId=accepted?.receipt.context_receipt_id;
    if (!receiptId || acceptedEnvelope?.base_context_receipt_id!==candidate.base_receipt_id
      || acceptedHandoff?.file_digest!==candidate.file_digest || acceptedHandoff?.payload_digest!==candidate.payload_digest
      || file.read() !== candidate.content || file.inspectCommit(commitId) !== "durably_applied") throw new Error("team_handoff_ack_unverified");
    if(candidate.kind!=="role_result"&&candidate.kind!=="plan"&&candidate.kind!=="project_result"){
      check();await this.call("handoff_ack",{commit_id:commitId,context_receipt_id:receiptId},{runId,candidateId},signal,check);
      check();store.acknowledgeOutbox(commitId);return;
    }
    const journal=store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId);
    this.ackRecoveryGeneration??=p.authGeneration?.();
    const checkpoint=journal.stage({runId,candidateId,commitId,contextReceiptId:receiptId,baseReceiptId:String(candidate.base_receipt_id),
      runVersion:Number(candidate.run_version),workerEpoch:Number(run.worker_epoch),candidateRaw:candidate.content,fileDigest:String(candidate.file_digest),payloadDigest:String(candidate.payload_digest),ownerInstanceId:this.ackRecoveryOwner,candidateKind:candidate.kind,
      ...(this.ackRecoveryGeneration ? {authGeneration:this.ackRecoveryGeneration} : {})});
    if (p.acceptedRun?.reportCorrectionCompletionBoundary === "source_handoff_ack") {
      if (candidate.kind !== "role_result") throw Error("team_report_correction_boundary_invalid");
      if (checkpoint.state !== "acked") await recoverTeamHandoffAck({ journal, checkpoint, run, file, transport:p.transport, signal,
        assertCurrent:check, receiptOnly:true, maySend:()=>checkpoint.identity.ownerInstanceId===this.ackRecoveryOwner
          && !this.stopping && !this.authorizationAbort.signal.aborted && !signal.aborted });
      return;
    }
    try {
      check(); let sent=false;
      await untilStopped(this.call("handoff_ack",Buffer.from(checkpoint.bodyRaw),{runId,candidateId},signal,()=>{check();if(!sent){journal.sent(commitId);sent=true;}}),signal);
      check(); journal.ack(commitId);
    } catch(error) {
      const reason=error instanceof TeamPublicControlError ? new TeamHandoffAckResponseError(error.status,error.code) : error;
      const saved=journal.failed(commitId,reason);
      if(reason instanceof TeamHandoffAckResponseError&&[401,403].includes(reason.status))throw error;
      throw new TeamHandoffRecoverySaved(saved,error);
    }
  }
  private async reconcileAuthorizedOriginalResume(run: Record<string, unknown>, signal: AbortSignal): Promise<void> {
    const p=this.options, accepted=p.acceptedRun!, runId=String(run.id);
    const {journal,bindingRaw}=p.workspace.store.originalResumeCoordination(accepted.source.identity,accepted.reconcileAfterAck.commitId);
    const prior=journal.latest(bindingRaw);
    if(prior && prior.state!=="advanced") {
      if(Date.now()>=prior.deadlineAt && run.event_sequence===JSON.parse(prior.markerRaw).sequence){journal.observe(prior,run);return;}
      if(prior.nextCheckAt>Date.now() && run.event_sequence===JSON.parse(prior.markerRaw).sequence){journal.observe(prior,run);return;}
    }
    const abort=new AbortController(),bounded=AbortSignal.any([signal,abort.signal]);
    const timer=setTimeout(()=>abort.abort(Error("team_original_resume_coordination_timeout")),15000);
    let claimed: ReturnType<typeof journal.claim>;
    try {
      // Fetch the already-existing marker independently of the SSE cursor.
      // A mere planning projection cannot authorize another paid step.
      const priorMarker=prior ? JSON.parse(prior.markerRaw) : undefined;
      // Repair markers point at repair_prepared, after the authorization and
      // (for successors) its closure. Re-read their bounded proof chain rather
      // than starting after the authorization and rejecting a valid wake.
      let cursor=priorMarker && priorMarker.payload.authorization_sequence===undefined ? priorMarker.sequence-1 : 0;
      const collected:Record<string,unknown>[]=[];
      for(let page=0;cursor!==run.event_sequence && page<20;page++){
        const part=await untilStopped(this.call("run_events",undefined,{runId,afterSequence:String(cursor)},bounded),bounded);
        if(!Array.isArray(part.events) || !part.events.length || part.events.length>200)throw Error("team_original_resume_marker_page_invalid");
        for(const raw of part.events){const event=asObject(raw);
          if(Number.isSafeInteger(event.sequence)&&Number(event.sequence)>Number(run.event_sequence)){
            // Events has no upper-bound parameter. Forward movement after
            // run_get is a normal snapshot race: observe again, never POST
            // against the older state or manufacture a new recovery key.
            this.originalResumeReadNextAt=Date.now()+5000;
            journal.readDiagnostic(bindingRaw,{reason:"server_event_snapshot_advanced",runEventSequence:run.event_sequence,
              observedSequence:event.sequence,nextCheckAt:this.originalResumeReadNextAt});return;
          }
          if(!Number.isSafeInteger(event.sequence)||Number(event.sequence)!==cursor+1)
            throw Error("team_original_resume_marker_page_invalid");
          cursor=Number(event.sequence);collected.push(event);
        }
        if(part.cursor!==cursor)throw Error("team_original_resume_marker_page_invalid");
      }
      if(cursor!==run.event_sequence)throw Error("team_original_resume_marker_history_limit");
      const events={events:collected,cursor};
      const marker=originalResumeMarker(run,events);
      await untilStopped(this.call("run_reconcile",{client_instance_id:p.workspace.clientInstanceId},{runId},bounded,()=>{
        if(this.stopping || p.workspace.store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId).stopped(runId))
          throw Error("team_accepted_run_stopped");
        if(!claimed) { claimed=journal.claim(bindingRaw,marker); if(!claimed)throw Error("team_original_resume_coordination_already_claimed"); }
      }),bounded);
      journal.accepted(claimed!.key);
    } catch(error) {
      if(claimed)journal.failed(claimed.key,error instanceof TeamPublicControlError ? {status:error.status,code:error.code??"transport_unconfirmed"} : {code:"transport_unconfirmed"});
      if(!claimed || signal.aborted || error instanceof TeamPublicControlError && [401,403].includes(error.status))throw error;
      // Retry only the same server-authorized coordinator key after durable
      // backoff. Server Prepare/Claim/BeginSend CAS never replays an old send;
      // an unknown model outcome still needs separate server reconciliation.
    } finally {clearTimeout(timer);}
  }
  private async call(action: TeamControlAction, body: Record<string, unknown> | Uint8Array | undefined, selectors: Omit<TeamControlRequest, "action" | "body">, signal?: AbortSignal, guard?: () => void) {
    const p = this.options;
    const check = () => { p.assertScope();
      if (p.acceptedRun) { p.workspace.assertWriteOwnership();
        if (this.authorizationAbort.signal.aborted || p.authGeneration?.() !== this.grantGeneration
          || this.grantGeneration && p.workspace.store.authRevoked(this.grantGeneration)) throw Error("team_grant_request_revoked"); }
    };
    check();
    const transport: TeamControlTransport = { teamContextCapabilities: () => p.transport.teamContextCapabilities(),
      teamControl: (request, signal) => { signal?.throwIfAborted(); check(); guard?.(); return p.transport.teamControl(request, signal); } };
    const response = await typedTeamClient(transport)(action, body === undefined ? undefined : body instanceof Uint8Array ? body : Buffer.from(JSON.stringify(body)), selectors, signal);
    check(); guard?.();
    if([401,403].includes(response.status))throw new TeamPublicControlError(response.status,"team_authorization_rejected",action);
    if (p.acceptedRun && (response.status < 200 || response.status >= 300)) {
      let code: unknown;
      try { code = (decodeTeamControlJSON(response).error as Record<string, unknown> | undefined)?.code; } catch { /* Status remains authoritative. */ }
      throw new TeamPublicControlError(response.status, code, action);
    }
    const payload = decodeTeamControlJSON(response);
    if (response.status < 200 || response.status >= 300 || payload.success !== true) throw new TeamPublicControlError(response.status,(payload.error as Record<string,unknown>|undefined)?.code,action);
    if (action === "run_get") this.latestRunRaw = new TextDecoder("utf-8", { fatal: true }).decode(response.body);
    return payload.data === undefined ? {} : asObject(payload.data);
  }
  private async acquireJournaledGrant(run: Record<string, unknown>, signal: AbortSignal): Promise<{
    task: Record<string, unknown>; grant: Record<string, unknown>; journal: TeamGrantRequestJournal; requestRef: string;
    executionSnapshot: { snapshotId: string; digest: string };
  } | undefined> {
    const p = this.options, r = p.workspace.store.registration;
    if (!p.authGeneration || !p.transport.teamDispatch || !this.latestRunRaw) throw Error("team_grant_request_transport_unavailable");
    const generation = dispatchDecimal(p.authGeneration(), true);
    this.grantGeneration ??= generation;
    const assertCurrent = () => {
      p.assertScope(); p.workspace.assertWriteOwnership(); signal.throwIfAborted();
      if (p.authGeneration!() !== this.grantGeneration) throw Error("team_grant_request_revoked");
    };
    assertCurrent();
    const exact = asObject(asObject(parseDispatchJSON(this.latestRunRaw)).data);
    if (exact.id !== this.runId || exact.session_id !== p.binding.threadId || exact.client_instance_id !== p.workspace.clientInstanceId
      || exact.workspace_id !== r.workspaceId || exact.workspace_epoch !== r.workspaceEpoch
      || exact.project_id !== (p.side?.projectId ?? this.acceptedContext?.receipt.project_id)) throw Error("team_grant_request_binding_changed");
    const scope: TeamDispatchInboxScope = { accountScope: p.binding.ownerScope.accountScope, authGeneration: generation,
      projectId: String(exact.project_id), projectKey: r.projectKey, physicalWorkspaceId: r.physical.physicalId, workspaceId: r.workspaceId,
      workspaceEpoch: r.workspaceEpoch, clientInstanceId: p.workspace.clientInstanceId, threadId: p.binding.threadId,
      sessionId: p.binding.threadId, runId: String(exact.id), runVersion: dispatchDecimal(exact.version), workerEpoch: dispatchDecimal(exact.worker_epoch) };
    // The run's control receipt advances after sibling/patrol HANDOFF ACKs.
    // Each dispatch keeps the independently accepted input frozen in its bundle.
    const controlContext = p.workspace.store.acceptedDispatchContext(String(exact.input_snapshot_id), p.workspace.clientInstanceId, p.binding.threadId, scope.projectId);
    const teamId = dispatchDecimal(controlContext.envelope.team_id, true);
    if (teamId !== p.binding.model.slice(5)) throw Error("team_grant_request_team_changed");
    const capabilitiesDigest = teamBytesDigest(canonicalJSON(p.toolsCapabilities));
    if (controlContext.envelope.capabilities_digest !== capabilitiesDigest) throw Error("team_grant_request_binding_changed");
    const inbox = p.workspace.store.dispatchInbox(scope, assertCurrent), observer = new TeamDispatchInboxClient(inbox, p.transport as TeamDispatchTransport);
    await observer.watchOnce(signal); assertCurrent();
    const journal = p.workspace.store.grantRequestJournal(scope, assertCurrent);
    const tasks = (exact.tasks as unknown[]).map(asObject);
    const candidates = inbox.records().map(record => ({ record, prior: journal.find(record.id), task: tasks.find(task => task.id === record.taskId),
      state: String(asObject(parseDispatchJSON(record.raw)).State), envelope: asObject(parseDispatchJSON(record.requestRaw)) }))
      .filter(item => item.task && ["ready", "running", "waiting_tool"].includes(String(item.task.state)) && item.prior?.state !== "finished");
    const recovering = (item: typeof candidates[number]) => ["leased", "observed"].includes(item.prior?.state ?? "")
      || ["running", "waiting_tool"].includes(String(item.task!.state)) || item.state === "leased";
    // An intent alone is not an active grant. At an idle boundary the server's
    // admitted expert patrol runs before ordinary ready work, including finalizers.
    candidates.sort((a, b) => {
      const priority = (item: typeof a) => recovering(item) ? 0
        : item.task!.purpose === "goal_patrol" && item.task!.role_key === "technical_expert" ? 1 : 2;
      return priority(a) - priority(b);
    });
    const snapshots = new Map<string, { snapshotId: string; digest: string }>();
    for (const { record, envelope } of candidates) {
      const observedTeamId = dispatchDecimal(asObject(parseDispatchJSON(record.raw)).TeamID);
      if (observedTeamId !== "0" && observedTeamId !== teamId) throw Error("team_grant_request_team_changed");
      const snapshotId = exactID(envelope.input_snapshot_id);
      const frozen = p.workspace.store.acceptedDispatchContext(snapshotId, p.workspace.clientInstanceId, p.binding.threadId, scope.projectId);
      if (dispatchDecimal(frozen.envelope.team_id, true) !== teamId) throw Error("team_grant_request_team_changed");
      if (frozen.envelope.capabilities_digest !== capabilitiesDigest) throw Error("team_grant_request_binding_changed");
      snapshots.set(record.id, { snapshotId, digest: frozen.receipt.digest });
    }
    await observer.flushAcks(signal); assertCurrent();
    // Unknown execution must be reconciled, never restarted or bypassed by a
    // different task. A remote running task without our journal is also not idle.
    if (candidates.some(item => ["claimed", "revoked"].includes(item.prior?.state ?? "") || item.state === "sent")
      || tasks.some(task => ["running", "waiting_tool"].includes(String(task.state))
        && !candidates.some(item => item.task === task && item.prior))) throw Error("team_grant_request_recovery_required");
    if (this.recoveryFence && this.recoveryTaskPinned && !candidates.some(item => item.record.taskId === this.recoveryFence!.taskId
      && item.record.taskRevision === this.recoveryFence!.taskRevision && item.prior)) throw Error("team_unstarted_grant_remote_changed");
    for (const item of candidates) {
      const { record, prior, task: exactTask } = item;
      if (this.recoveryFence && this.recoveryTaskPinned && record.taskId !== this.recoveryFence.taskId) continue;
      const revision = dispatchDecimal(exactTask!.version, true);
      if (revision !== record.taskRevision && (!prior || BigInt(revision) !== BigInt(record.taskRevision) + 1n)) {
        if (recovering(item)) throw Error("team_grant_request_recovery_required");
        continue;
      }
      if (!prior && recovering(item)) throw Error("team_grant_request_recovery_required");
      const task = (run.tasks as unknown[]).map(asObject).find(value => value.id === record.taskId)!;
      // Other role journals still use safe JS integers. Reject before issuing
      // authority when that older execution boundary cannot represent a fence.
      for (const value of [run.version, run.worker_epoch, task.version]) if (!Number.isSafeInteger(value)) throw Error("team_grant_execution_integer_out_of_range");
      p.roleExecutor.assertTaskCanStart?.(run, task);
      const acquired = await new TeamGrantRequestClient(journal, p.transport).acquire(record, capabilitiesDigest, signal);
      return { task, grant: acquired.grant, journal, requestRef: acquired.request.ref, executionSnapshot: snapshots.get(record.id)! };
    }
    return undefined;
  }
  private project(events: readonly Record<string, unknown>[]): { sse: string; terminal: boolean } {
    let sse = "";
    if (this.sequence === 0) sse += this.event("response.created", { response: this.response("in_progress", []) });
    for (const event of events) {
      // Native public output remains a single assistant turn. Progress belongs
      // to reasoning summaries and cannot advertise arbitrary runtime tools.
      sse += ": team " + String(event.kind).replace(/[\r\n]/g, " ") + "\n\n";
    }
    if ((this.terminal || this.observationStopped) && !this.emittedTerminal) {
      this.emittedTerminal = true;
      if (this.sourceHandoffCheckpoint) {
        sse += this.event("team.source_handoff_ack", { checkpoint: this.sourceHandoffCheckpoint });
        return { sse, terminal: true };
      }
      if (this.reviewCorrectionCheckpoint) {
        sse += this.event("team.review_correction", { checkpoint: this.reviewCorrectionCheckpoint });
        return { sse, terminal: true };
      }
      const complete = this.latestRun?.state === "completed";
      if (complete) {
        let text: string;
        const durableWorkstreamReply = this.completedTurnReply
          ?? (this.latestRun ? readTeamWorkstreamTurnReply(this.latestRun) : undefined);
        if (durableWorkstreamReply) text = durableWorkstreamReply.assistant_reply;
        else {
          const handoff = parseTeamJSON(this.options.workspace.file.read()!) as Record<string, unknown>;
          text = JSON.stringify(handoff.project_outcome ?? { state: "completed", run_id: this.runId });
        }
        const item = { id: "msg_team_" + this.options.binding.clientTurnId, type: "message", role: "assistant", status: "completed", content: [{ type: "output_text", text, annotations: [] }] };
        if (this.sourceIdentity && this.latestRun?.input_snapshot_id != null
          && !this.latestRun.parent_run_id && !this.latestRun.workstream_id) {
          this.options.assertScope(); this.observedSignal?.throwIfAborted();
          if (this.stopping) throw new Error("team_public_source_stopping");
          // Persist provenance before the completed SSE can close the store.
          // Old servers without an accepted snapshot ID can still render but
          // cannot advertise a verified source for a later mode transition.
          this.options.workspace.store.commitPublicRunSource(this.sourceIdentity, {
            completedRunRaw: JSON.stringify(this.latestRun), roleHistoryRaw: this.historyRaw,
            nativeProjectionRaw: JSON.stringify([item]), resultHandoffRaw: this.options.workspace.file.read()!,
          });
        }
        sse += this.event("response.output_item.added", { output_index: 0, item: { ...item, status: "in_progress", content: [] } });
        sse += this.event("response.output_text.delta", { item_id: item.id, output_index: 0, content_index: 0, delta: text });
        sse += this.event("response.output_item.done", { output_index: 0, item });
        sse += this.event("response.completed", { response: this.response("completed", [item]) });
      } else sse += this.event("response.failed", { response: { ...this.response("failed", []), error: { code: "team_run_" + this.latestRun?.state,
        message: this.observationStopped ? "Team run is paused and requires recovery" : "Team run ended without project completion" } } });
    }
    return { sse, terminal: this.terminal || this.observationStopped };
  }
  private response(status: string, output: unknown[]) { return { id: this.responseId, object: "response", model: this.options.binding.model, status, output }; }
  private event(type: string, value: Record<string, unknown>) { return `event: ${type}\ndata: ${JSON.stringify({ type, sequence_number: this.sequence++, ...value })}\n\n`; }
}
export function readTeamWorkstreamTurnReply(run: Record<string, unknown>): TeamWorkstreamTurnReply | undefined {
  if (!["parent_run_id", "workstream_id", "workstream_kind", "completion_scope", "assistant_reply"].some(key => key in run)) return undefined;
  if (run.state !== "completed" || run.completion_scope !== "turn" || run.assistant_action !== "respond"
    || typeof run.workstream_kind !== "string" || !run.workstream_kind
    || typeof run.assistant_reply !== "string" || !run.assistant_reply.trim()
    || typeof run.assistant_reply_digest !== "string" || !/^[a-f0-9]{64}$/.test(run.assistant_reply_digest)
    || teamBytesDigest(run.assistant_reply) !== run.assistant_reply_digest) throw new Error("team_workstream_reply_invalid");
  const parentRunId = exactID(run.parent_run_id), workstreamId = exactID(run.workstream_id);
  if (parentRunId === exactID(run.id)) throw new Error("team_workstream_reply_invalid");
  return { parent_run_id: parentRunId, workstream_id: workstreamId, workstream_kind: run.workstream_kind,
    completion_scope: "turn", assistant_action: "respond", assistant_reply: run.assistant_reply, assistant_reply_digest: run.assistant_reply_digest };
}
function asObject(value: unknown): Record<string, unknown> { if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error("team_response_invalid"); return value as Record<string, unknown>; }
function exactID(value: unknown): string { if (typeof value !== "string" || !/^[a-f0-9]{32}$/.test(value)) throw new Error("team_id_invalid"); return value; }
class TeamPublicControlError extends Error {readonly code:string;constructor(readonly status:number,code:unknown,action:string){super(`team_control_${action}_failed`);this.code=typeof code==="string"?code:"";}}
function temporaryObservationFailure(error:unknown):{status?:number;code?:string}|undefined {
  if(!(error instanceof Error))return undefined;
  const value=error as Error&{status?:number;code?:unknown;cause?:{code?:unknown}};
  if(typeof value.status==="number")return value.status>=500&&value.status<=599?{status:value.status}:undefined;
  const code=String(value.code??value.cause?.code??value.message);
  return /^(?:ECONNRESET|ECONNREFUSED|ETIMEDOUT|EPIPE|ENETUNREACH|EHOSTUNREACH|team_connection_closed|team_control_timeout|team_events_timeout)$/.test(code)?{code}:undefined;
}

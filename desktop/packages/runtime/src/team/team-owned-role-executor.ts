import { TeamVisualCompositionPolicy } from "./team-native-visual-composition";
import { teamGrantPermissionList } from "./team-grant-request-journal";
import { createHmac, randomUUID } from "node:crypto";
import { dirname, isAbsolute, join, relative, resolve } from "node:path";
import { existsSync, realpathSync } from "node:fs";
import { OwnedTeamAppServer, parseRawTeamHistory } from "./team-owned-app-server";
import { assertTeamOwnedRoleHomeCapacity, teamOwnedRoleHome } from "./team-owned-role-home";
import { extractTeamRoleReportJSON } from "./team-role-report-text";
import { TeamOwnedToolDispatcher } from "./team-owned-tool-dispatcher";
import { teamVisualExecution } from "./team-visual-operation-start";
import { recoverTeamOperationFacts } from "./team-operation-fact-recovery";
import { TeamOwnedTools, teamOwnedToolsForWorker, teamOwnedVerificationTool } from "./team-owned-tools";
import { TeamPreToolGate, type TeamToolAuthority } from "./team-pre-tool-gate";
import { verifyTeamRoleBundle, type TeamModelGrant } from "./team-owned-provider";
import { typedTeamClient } from "./team-control-client";
import { decodeTeamControlJSON, type TeamControlTransport } from "./team-control-protocol";
import { parseTeamJSON, teamBytesDigest, canonicalJSON } from "./team-context-protocol";
import type { PublicTeamWorkspace } from "./team-public-workspace";
import type { PublicTeamBinding } from "./team-public-binding";
import type { TeamPublicRoleExecutor } from "./team-public-run-session";
import { TeamProviderHistory, type TeamBudgetHistoryPreview, type TeamResponseDeliveryPreview } from "./team-provider-history";
import type { TeamProtectedGrantBinding } from "./team-protected-grant";
import { deliverTeamRoleResult } from "./team-role-result-delivery";
import { TeamRoleBudgetWaitSaved, teamReportCorrectionPrompt, type TeamRoleAttemptStore, type TeamRoleAttemptTerminal } from "./team-role-attempt-store";
import { TeamImageRoleExecutor, type TeamImageArtifactFilePort } from "./team-image-role-executor";
import { TeamImageVerificationPolicy } from "./team-native-image-verification";
import { TeamVisualPixelPolicy, teamVisualPixelScopeKeys } from "./team-native-visual-pixels";
import { TeamRuntimeCandidatePolicy } from "./team-native-runtime-candidate";
import { TeamImageSelfPolicy } from "./team-image-self-policy";
import { TeamTaskFilePolicy } from "./team-task-file-policy";
import { TeamDecompositionPolicy } from "./team-decomposition-baseline";
import { TeamRuntimeCapturePolicy } from "./team-native-runtime-capture";
import type { TeamTaskFileDispatcherOptions } from "./team-task-file-dispatcher";
import { teamImageSelfVerificationAvailable } from "./team-native-image-self";
import type { TeamImageSelfDispatcherOptions } from "./team-image-self-dispatcher";
import { reconcileTeamImageSelfRoleAttempt, coordinateTeamImageSelfRecovery, TeamImageSelfRoleRecoveryRequired } from "./team-image-self-role-recovery";
import { reconcileTeamTaskFileRoleAttempt, coordinateTeamTaskFileRecovery, TeamTaskFileRoleRecoveryRequired } from "./team-task-file-role-recovery";
import { TeamCommandTestPolicy } from "./team-command-test-dispatcher";
import type { TeamCommandRuntimeExecutionTarget } from "./team-command-runtime-provider";
import { assertTeamCommandTestCapability, type TeamCommandTestCapability } from "./team-command-test-capability";
import { stopTeamRoleResources } from "./team-role-cleanup";
import { bindTeamRoleActivationClock, bindTeamRoleLifetimeClock, teamRoleLifetime, TeamRoleDeadline, TEAM_ROLE_LIFETIME_SCHEMA } from "./team-role-lifetime";
import { renewUnreservedTeamReportSuccessor, retryUnsentTeamReportSuccessor, observeFailedSuccessorStep, bindRetainedSuccessorRequest } from "./team-report-successor-renewal";
import { TeamRoleResultFormat } from "./team-role-result-format";
import { teamBudgetRequestCanonicalDigest, teamBudgetRequestPayload } from "./team-budget-request-evidence";
import { prepareTeamBudgetDispatch, teamBudgetTransportAuthority } from "./team-budget-dispatch";
import { untilStopped } from "./team-handoff-ack-recovery";
import { teamReportCorrectionDigest, teamReportCorrectionGrantGeneration, verifyTeamReportCorrectionGrant } from "./team-report-correction-grant";
import { teamReviewCorrectionPrompt, TEAM_SOURCE_DESIGN_POLICY, type TeamReviewCorrectionControl } from "./team-review-correction";
import { teamAcceptedReviewReportPrompt, type TeamAcceptedReviewReportControl } from "./team-accepted-review-report";
import { TEAM_REPORT_SUCCESSOR_SCHEMA, TEAM_REVIEW_SUCCESSOR_SCHEMA, isTeamReviewSuccessor, verifyTeamReportSuccessorGrant, teamReportSuccessorGrantGeneration, teamReportSuccessorLeaseToken, type TeamReportSuccessorControl } from "./team-report-successor";
import { TEAM_VERIFIED_FAILURE_RECEIPT, teamFailureContinuationSchema, verifyTeamTransportRecoveryGrant, teamTransportRecoveryGrantGeneration, type TeamNotForwardedRecoveryControl } from "./team-not-forwarded-recovery";
import { TEAM_COMPLETED_RESPONSE_SCHEMA, teamCompletedResponseDelivery, verifyTeamCompletedResponseGrant, type TeamCompletedResponseControl } from "./team-completed-response-delivery";
import { TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA, teamOrdinaryCompletedResponseRecoveryKey } from "./team-ordinary-completed-response";
import { TEAM_DELIVERED_REJECTION_SCHEMA, teamDeliveredRejectionPreparation, verifyTeamDeliveredRejectionGrant } from "./team-delivered-rejection-continuation";
type RoleInput = Parameters<TeamPublicRoleExecutor["execute"]>[0];
interface BudgetResumeInput { attemptId: string; rejectionEventId: number; targetRemainingModelSteps: number }
interface ReportCorrectionInput { attemptId: string; review?: TeamReviewCorrectionControl; acceptedReviewReport?: TeamAcceptedReviewReportControl }
interface NotForwardedInput extends TeamNotForwardedRecoveryControl { request: Record<string, unknown>; ackCommitId: string; activeResume?:boolean }
interface CompletedResponseInput extends TeamCompletedResponseControl { request: Record<string, unknown>; retainedUnreserved?: {requestKey:string;payloadRaw:string;clientCanonicalDigest:string} }
interface ReportSuccessorInput extends TeamReportSuccessorControl { request: Record<string, unknown>; ackCommitId?: string; activeResume?: true }

/** A task-data projection after bundle verification; the server owns the result contract. */
export function teamRoleInitialTaskPrompt(bundle: Record<string, unknown>): string {
  const role = bundle.role_snapshot as Record<string, unknown>;
  const focus = { task_id: bundle.task_id, role_key: role?.role_key, activity_kind: bundle.activity_kind, purpose: bundle.purpose,
    goal: bundle.goal, acceptance_ids: bundle.acceptance_ids, acceptance_criteria: bundle.acceptance_criteria,
    allowed_tools: bundle.allowed_tools, write_paths: bundle.write_paths, responsibility: bundle.responsibility,
    role_result_json_schema: bundle.role_result_json_schema };
  return "Execute only your assigned task in the verified frozen role bundle. Its task goal and acceptance criteria define the work you must perform now. "
    + "The original public request and the bundle's broader objectives are project background, not your task for this turn. Other roles are dispatched by the server; do not take over their work or wait for the whole project's completion before performing your own assigned task. "
    + "Use only the granted tools and exact project paths. Satisfy your own acceptance criteria with actual tool results; never invent files, artifacts, evidence or completion. "
    + "Return the complete RoleResult required by the server-provided contract, or one exact TeamReviewDecision for an assigned review_target. The final assistant message must be only that JSON object, without prose or Markdown fences. Do not wrap it in role or result. "
    + "RoleResult is your model output, not a file to locate or read; do not probe an invented result-file path. Current task focus (copied from the frozen bundle):\n"
    + JSON.stringify(focus);
}

/** The actual review POST boundary. Staging and intent are durable before transport. */
export async function submitTeamOwnedReview(input: { attempts: TeamRoleAttemptStore; attemptId: string;
  terminal: TeamRoleAttemptTerminal; transport: TeamControlTransport; signal: AbortSignal; assertScope(): void }): Promise<void> {
  input.assertScope(); input.signal.throwIfAborted();
  const staged = input.attempts.stageReviewSubmission(input.attemptId, input.terminal);
  const intent = input.attempts.beginReviewSubmission(input.attemptId, staged.digest);
  const attempt = input.attempts.read(input.attemptId)!;
  const response = await typedTeamClient(input.transport)("role_result", Buffer.from(intent.bodyRaw),
    { runId: attempt.seed.runId }, input.signal);
  const responseRaw = new TextDecoder("utf-8", { fatal: true }).decode(response.body);
  const observed = input.attempts.recordReviewSubmissionResponse(input.attemptId, intent.digest, response.status, responseRaw);
  if (observed?.outcome !== "accepted") throw Error("team_review_submission_denied");
  input.assertScope();
  if (!input.attempts.recordReviewAccepted(input.attemptId, { ...input.terminal, serverReceiptRaw: responseRaw })) {
    throw Error("team_review_continuation_already_started");
  }
}

/** Re-send only a frozen completed review. Never grants native execution rights. */
export async function deliverStoppedTeamReview(input: { attempts: TeamRoleAttemptStore; attemptId: string;
  transport: TeamControlTransport; signal: AbortSignal; assertScope(): void }): Promise<TeamRoleAttemptTerminal> {
  input.assertScope(); input.signal.throwIfAborted();
  const item = input.attempts.inspectStoppedReviewSubmission(input.attemptId);
  const attempt = input.attempts.read(input.attemptId)!;
  const existing = attempt.stoppedReviewDeliveries?.find(value => value.submissionDigest === item.digest);
  if (existing) {
    if (existing.submissionDigest !== item.digest || existing.observation?.outcome !== "accepted") throw Error("team_review_delivery_reconciliation_required");
    return item.terminal;
  }
  input.attempts.beginStoppedReviewDelivery(input.attemptId, item.digest);
  const response = await typedTeamClient(input.transport)("role_result", Buffer.from(item.bodyRaw), { runId: attempt.seed.runId }, input.signal);
  const raw = new TextDecoder("utf-8", { fatal: true }).decode(response.body);
  input.assertScope(); input.signal.throwIfAborted();
  input.attempts.recordStoppedReviewDelivery(input.attemptId, item.digest, response.status, raw);
  if (input.attempts.read(input.attemptId)?.stoppedReviewDeliveries?.find(value => value.submissionDigest === item.digest)?.observation?.outcome !== "accepted") throw Error("team_review_submission_denied");
  return item.terminal;
}

export class TeamOwnedRoleExecutor implements TeamPublicRoleExecutor {
  private readonly activatedBudgetGrants = new WeakMap<Record<string, unknown>, Record<string, unknown>>();
  constructor(private readonly options: { executable: string; nodeExecutable: string; workerExecutable?: string; accountHome: string; workspace: PublicTeamWorkspace; binding: PublicTeamBinding;
    transport: TeamControlTransport; capabilitiesDigest: string; assertScope(): void; forward(body: string, signal: AbortSignal): Promise<Response>;
    executionContextGuard?(bundle: Record<string, unknown>): () => void;
    commandTestTarget?: TeamCommandRuntimeExecutionTarget;
    commandTestCapability?: TeamCommandTestCapability;
    imageForward?(body: string, signal: AbortSignal, idempotencyKey: string): Promise<Response>; imageFiles?: TeamImageArtifactFilePort }) {}
  private imageExecutor(assertExecutionContext?: () => void): TeamImageRoleExecutor {
    const p = this.options;
    if (!p.imageForward || !p.imageFiles) throw new Error("team_image_runtime_unavailable");
    const journal = p.workspace.store.imageRoleJournal(p.workspace.clientInstanceId);
    return new TeamImageRoleExecutor({ journal, grants: p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).grants,
      authGeneration: p.binding.ownerScope.generation, threadId: p.binding.threadId, capabilitiesDigest: p.capabilitiesDigest, transport: p.transport,
      files: p.imageFiles, forward: p.imageForward, assertAuthority: () => { p.assertScope(); p.workspace.assertWriteOwnership(); assertExecutionContext?.(); },
      assertLifetimeNegotiated: bundle => this.assertLifetimeNegotiated(bundle), retainCleanup: p.workspace.retainCleanup?.bind(p.workspace),
      saveHistory: (runId, raw) => p.workspace.store.savePublicRunHistory(runId, p.binding.threadId, raw) });
  }
  private assertLifetimeNegotiated(bundle: Record<string, unknown>): void {
    const p = this.options; p.assertScope();
    const accepted = p.workspace.store.acceptedDispatchContext(String(bundle.input_snapshot_id), p.workspace.clientInstanceId,
      p.binding.threadId, String(bundle.project_id));
    const caps = accepted.envelope.tools_capabilities as Record<string, unknown>;
    if (accepted.envelope.capabilities_digest !== p.capabilitiesDigest || teamBytesDigest(canonicalJSON(caps)) !== p.capabilitiesDigest
      || canonicalJSON(caps?.role_lifetime ?? null) !== canonicalJSON({ schema: TEAM_ROLE_LIFETIME_SCHEMA })) throw Error("team_role_lifetime_not_negotiated");
  }
  assertTaskCanStart(run: Record<string, unknown>, task: Record<string, unknown>): void {
    const p = this.options; p.assertScope();
    if (task.role_key === "art") { this.imageExecutor(); return; }
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    if (journal.attempts.find({ runId: String(run.id), taskId: String(task.id), runVersion: Number(run.version), workerEpoch: Number(run.worker_epoch) })) {
      throw new Error("team_role_attempt_recovery_required");
    }
    assertTeamOwnedRoleHomeCapacity(p.accountHome);
  }
  async submitCompleted(attemptId: string, run: Record<string, unknown>, signal: AbortSignal): Promise<void> {
    const p = this.options, journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    p.assertScope();
    const attempt = journal.attempts.read(attemptId);
    if (!attempt || attempt.state !== "complete" || !attempt.terminal) throw new Error("team_role_attempt_missing");
    // Persist complete history before the ACK can remove this pending report.
    // A crash between these writes retries the report, never loses history.
    p.workspace.store.savePublicRunHistory(attempt.seed.runId, p.binding.threadId, attempt.terminal.historyRaw);
    await deliverTeamRoleResult({ ...journal, attempt, run, signal, transport: p.transport, assertScope: p.assertScope });
  }
  async recoverOperationFacts(run: Record<string, unknown>, signal: AbortSignal): Promise<void> {
    const p = this.options; p.assertScope(); signal.throwIfAborted();
    if (p.binding.ownerScope.accountScope !== p.workspace.store.registration.accountScope
      || p.binding.physical.physicalId !== p.workspace.store.registration.physical.physicalId
      || run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId) throw Error("team_operation_recovery_scope_changed");
    const errors: unknown[] = [];
    for (const attempt of p.workspace.store.operationFactAttempts(p.workspace.clientInstanceId, { runId: String(run.id) })) {
      try { await recoverTeamOperationFacts({ attempt, run, store: p.workspace.store, authGeneration: p.binding.ownerScope.generation,
        transport: p.transport, signal, assertScope: p.assertScope, captureWorker: p.workerExecutable,
        captureProofDirectory: join(p.accountHome, "image-tool-proofs") }); } catch (error) { errors.push(error); }
    }
    if (errors.length) throw new AggregateError(errors, "team_operation_fact_recovery_incomplete");
  }
  async recoverCompleted(run: Record<string, unknown>, signal: AbortSignal) {
    const p = this.options, journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    p.assertScope();
    if (Array.isArray(run.tasks) && run.tasks.some(task => task?.role_key === "art")
      && p.workspace.store.imageRoleJournal(p.workspace.clientInstanceId).pending(String(run.id)).length) {
      const image = await this.imageExecutor().recover(run, signal);
      if (image) return image;
    }
    const selfErrors: unknown[] = [];
    for (const original of journal.attempts.listRun(String(run.id))) {
      try {
        const recovery = await reconcileTeamImageSelfRoleAttempt({ attempt: original, run, store: p.workspace.store, grants: journal.grants,
          authGeneration: p.binding.ownerScope.generation, transport: p.transport, signal, assertScope: p.assertScope });
        if (recovery?.roleResumeRequired) {
          await coordinateTeamImageSelfRecovery({ runId: String(run.id), clientInstanceId: p.workspace.clientInstanceId, transport: p.transport, signal, assertScope: p.assertScope });
          selfErrors.push(new TeamImageSelfRoleRecoveryRequired(recovery));
        }
      } catch (error) { selfErrors.push(error); }
      try {
        const recovery = await reconcileTeamTaskFileRoleAttempt({ attempt: original, run, store: p.workspace.store, grants: journal.grants,
          authGeneration: p.binding.ownerScope.generation, transport: p.transport, signal, assertScope: p.assertScope });
        if (recovery?.roleResumeRequired) {
          await coordinateTeamTaskFileRecovery({ runId: String(run.id), clientInstanceId: p.workspace.clientInstanceId, transport: p.transport, signal, assertScope: p.assertScope });
          selfErrors.push(new TeamTaskFileRoleRecoveryRequired(recovery));
        }
      } catch (error) { selfErrors.push(error); }
    }
    if (selfErrors.length) throw new AggregateError(selfErrors, "team_image_self_role_recovery_required");
    const attempt = journal.attempts.listPending(String(run.id))[0];
    if (!attempt) return undefined;
    await this.submitCompleted(attempt.id, run, signal);
    return { historyRaw: attempt.terminal!.historyRaw, modelStepId: attempt.terminal!.modelStepId,
      result: parseTeamJSON(attempt.terminal!.resultRaw), review: false, submitted: true };
  }
  budgetWaits(runId: string) {
    const p = this.options; p.assertScope();
    return p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.budgetWaits(runId);
  }
  observeBudgetWaits(run: Record<string, unknown>, snapshot: Record<string, unknown>, now = Date.now()): void {
    const p = this.options; p.assertScope();
    if (run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId
      || run.workspace_id !== p.workspace.store.registration.workspaceId || run.workspace_epoch !== p.workspace.store.registration.workspaceEpoch
      || snapshot.schema !== "team-wait-observation/v1" || snapshot.run_id !== run.id || !Array.isArray(snapshot.items)) throw Error("team_budget_wait_scope_changed");
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts;
    for (const wait of journal.budgetWaits(String(run.id))) {
      const matches = snapshot.items.filter(item => item && typeof item === "object" && !Array.isArray(item)
        && item.kind === "task_budget_decision" && item.subject_id === wait.taskId && item.current_scope === true
        && item.run_version === run.version && item.worker_epoch === run.worker_epoch && item.workspace_epoch === run.workspace_epoch);
      if (matches.length > 1) throw Error("team_budget_wait_ambiguous");
      journal.observeBudgetWait(wait.attemptId, matches[0], now);
    }
  }
  async execute(input: RoleInput): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    return this.executeWithBudgetDispatch(input, () => this.executeRole(input));
  }
  private async executeWithBudgetDispatch(input: RoleInput, execute: () => ReturnType<TeamPublicRoleExecutor["execute"]>): ReturnType<TeamPublicRoleExecutor["execute"]> {
    try { return await execute(); }
    catch (error) {
      if (!(error instanceof TeamRoleBudgetWaitSaved)) throw error;
      const p = this.options;
      const check = () => { p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted(); };
      check();
      const attempts = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts;
      const waits = attempts.budgetWaits(String(input.run.id)).filter(wait => wait.taskId === input.task.id);
      if (waits.length !== 1) throw error;
      const original = attempts.assertBudgetResumeStopped(waits[0].attemptId);
      const grant = this.activatedBudgetGrants.get(input.grant) ?? input.grant;
      const recovery = await prepareTeamBudgetDispatch({ original, run: input.run, grant,
        transport: p.transport, signal: input.signal, assertCurrent: check });
      if (!recovery) throw error;
      // resumeBudget calls executeRole directly. A second refusal stays saved;
      // it cannot recurse through this single-attempt product entry.
      return this.resumeBudget({ ...input, grant }, recovery);
    } finally { this.activatedBudgetGrants.delete(input.grant); }
  }
  async resumeCompletedResponse(input: RoleInput, control: TeamCompletedResponseControl): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    if(control.deliveredRejection)return this.resumeDeliveredRejection(input,control);
    const p = this.options; p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    const original = control.activeResume ? journal.attempts.assertActiveCompletedResponseStopped(control.attemptId, control.completedResponse) : journal.attempts.beginCompletedResponseDelivery(control.attemptId, control.completedResponse, Date.now(), control.ordinary, control.reconciled);
    if (input.run.id !== original.seed.runId || input.task.id !== original.seed.taskId) throw Error("team_completed_response_scope_changed");
    const response = await untilStopped(typedTeamClient(p.transport)("run_get", undefined, { runId: original.seed.runId }, input.signal), input.signal);
    const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown>;
    const task = Array.isArray(run?.tasks) ? run.tasks.find(value => value?.id === original.seed.taskId) : undefined;
    if (response.status !== 200 || payload.success !== true || run.state !== "running" || task?.state !== "running"
      || run.id !== original.seed.runId || run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId
      || run.workspace_id !== original.scope.workspaceId || run.workspace_epoch !== original.scope.workspaceEpoch
      || run.version !== original.seed.runVersion || run.worker_epoch !== original.seed.workerEpoch
      || task.role_key !== original.seed.role || task.bundle_digest !== original.grant!.binding.bundleDigest
      || !Number.isSafeInteger(task.version) || task.submission_id || task.result_digest) throw Error("team_completed_response_scope_changed");
    if(control.activeResume){
      const current=original.grant!,credential=journal.grants.restore(current.reference.ref,current.binding);
      if(!credential)throw Error("team_completed_response_credential_unavailable");
      const intent=teamCompletedResponseDelivery(original,control.completedResponse)!,previous=intent.previous.grant;
      const previousCredential=journal.grants.restore(previous.reference.ref,previous.binding);
      if(!previousCredential)throw Error("team_completed_response_credential_unavailable");
      const authority=current.grantSnapshot.transport_recovery as Record<string,unknown>;
      const saved=original.budgetWait?journal.attempts.readBudgetRequest(original.id):undefined;
      const retainedUnreserved=saved?{requestKey:original.budgetWait!.requestKey,payloadRaw:saved.payloadRaw,clientCanonicalDigest:saved.evidence.clientCanonicalDigest}:undefined;
      const permit=control.activeResumePermit;
      if(original.budgetWait&&(!permit||!retainedUnreserved))throw Error("team_completed_response_active_resume_unverified");
      if(permit!==undefined&&!/^[a-f0-9]{64}$/.test(permit))throw Error("team_completed_response_activation_denied");
      const token=permit?createHmac("sha256",credential.token).update(canonicalJSON(["team-completed-tools-resume/v1",current.binding.grantId,permit])).digest("hex"):credential.token;
      const refresh=await untilStopped(typedTeamClient(p.transport)("grant_issue",Buffer.from(JSON.stringify(permit?{task_id:original.seed.taskId,client_instance_id:p.workspace.clientInstanceId,grant_token:token,
        completed_tools_resume:{permit_digest:permit,previous_grant_id:current.binding.grantId,previous_grant_token:credential.token,client_attempt_id:original.id,native_thread_id:original.runtime!.nativeThreadId,...(retainedUnreserved?{unreserved_request_key:retainedUnreserved.requestKey,unreserved_client_canonical_digest:retainedUnreserved.clientCanonicalDigest}:{})}}:{task_id:original.seed.taskId,client_instance_id:p.workspace.clientInstanceId,grant_token:credential.token,
        role_completed_response_recovery:{schema:TEAM_COMPLETED_RESPONSE_SCHEMA,phase:"activate",recovery_key:original.notForwardedResume!.recoveryKey,completed_response:control.completedResponse,
          client_attempt_id:original.id,native_thread_id:original.runtime!.nativeThreadId,run_version:original.seed.runVersion,worker_epoch:original.seed.workerEpoch,task_revision:task.version,
          resume_grant_id:previous.binding.grantId,resume_grant_token:previousCredential.token,activation_nonce:authority.activation_nonce,delivery_turn_id:intent.proposal!.runtime.nativeTurnId,
          delivery_proposal_digest:intent.proposal!.digest,delivery_input_digest:intent.proposal!.inputDigest}})),{runId:original.seed.runId},input.signal),input.signal);
      const read=decodeTeamControlJSON(refresh),grant=read.data as Record<string,unknown>;
      if(refresh.status!==200||read.success!==true||grant?.token!==token||(!permit&&(grant.grant_id!==current.binding.grantId||grant.expires_at!==current.grantSnapshot.expires_at))
        ||(permit&&((grant.transport_recovery as any)?.predecessor_grant_id!==current.binding.grantId||(grant.transport_recovery as any)?.predecessor_deadline!==current.grantSnapshot.expires_at)))throw Error("team_completed_response_activation_denied");
      verifyTeamCompletedResponseGrant(grant,original,"active");bindTeamRoleLifetimeClock(grant,refresh);
      return this.executeWithBudgetDispatch({...input,run,task,grant},()=>this.executeRole({...input,run,task,grant,bundle:parseTeamJSON(original.seed.bundleRaw) as Record<string,unknown>,historyRaw:original.seed.historyRaw},undefined,undefined,undefined,{...control,request:{},retainedUnreserved}));
    }
    const previous = teamCompletedResponseDelivery(original, control.completedResponse)!.previous.grant, credential = journal.grants.restore(previous.reference.ref, previous.binding);
    if (!credential) throw Error("team_completed_response_credential_unavailable");
    const schema = control.ordinary ? TEAM_ORDINARY_COMPLETED_RESPONSE_SCHEMA : TEAM_COMPLETED_RESPONSE_SCHEMA;
    const recoveryKey = control.ordinary ? teamOrdinaryCompletedResponseRecoveryKey(original, control.completedResponse, control.ordinary) : original.notForwardedResume!.recoveryKey;
    const token = createHmac("sha256", credential.token).update(canonicalJSON([schema,
      recoveryKey, previous.binding.grantId, control.completedResponse.transport_sha256])).digest("hex");
    const request = { schema, phase: "prepare", recovery_key: recoveryKey,
      ...(control.ordinary ? { reconciliation_receipt: control.ordinary.receipt } : {}),
      completed_response: control.completedResponse, client_attempt_id: original.id, native_thread_id: original.runtime!.nativeThreadId,
      run_version: original.seed.runVersion, worker_epoch: original.seed.workerEpoch, task_revision: task.version,
      resume_grant_id: previous.binding.grantId, resume_grant_token: credential.token };
    const prepared = await untilStopped(typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
      task_id: original.seed.taskId, client_instance_id: p.workspace.clientInstanceId, grant_token: token, role_completed_response_recovery: request,
    })), { runId: original.seed.runId }, input.signal), input.signal);
    const decoded = decodeTeamControlJSON(prepared), grant = decoded.data as Record<string, unknown>;
    if (prepared.status !== 200 || decoded.success !== true || !grant || grant.token !== token) throw Error("team_completed_response_prepare_denied");
    verifyTeamCompletedResponseGrant(grant, original, "prepared"); bindTeamRoleLifetimeClock(grant, prepared);
    return this.executeRole({ ...input, run, task, grant, bundle: parseTeamJSON(original.seed.bundleRaw) as Record<string, unknown>, historyRaw: original.seed.historyRaw },
      undefined, undefined, undefined, { ...control, request });
  }
  private async resumeDeliveredRejection(input:RoleInput,control:TeamCompletedResponseControl):Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>>{
    const p=this.options;p.assertScope();p.workspace.assertWriteOwnership();input.signal.throwIfAborted();
    const journal=p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation,p.workspace.clientInstanceId);
    const original=control.preparedPredecessor
      ?journal.attempts.assertDeliveredRejectionStopped(control.attemptId,control.completedResponse,control.deliveredRejection!,control.preparedPredecessor)
      :journal.attempts.beginDeliveredRejectionResume(control.attemptId,control.completedResponse,control.deliveredRejection!);
    if(input.run.id!==original.seed.runId||input.task.id!==original.seed.taskId)throw Error("team_delivered_rejection_scope_changed");
    const response=await untilStopped(typedTeamClient(p.transport)("run_get",undefined,{runId:original.seed.runId},input.signal),input.signal);
    const payload=decodeTeamControlJSON(response),run=payload.data as Record<string,unknown>;
    const task=Array.isArray(run?.tasks)?run.tasks.find(v=>v?.id===original.seed.taskId):undefined;
    if(response.status!==200||payload.success!==true||run.state!=="running"||task?.state!=="running"||run.id!==original.seed.runId
      ||run.session_id!==p.binding.threadId||run.client_instance_id!==p.workspace.clientInstanceId||run.workspace_id!==original.scope.workspaceId
      ||run.workspace_epoch!==original.scope.workspaceEpoch||run.version!==original.seed.runVersion||run.worker_epoch!==original.seed.workerEpoch
      ||task.role_key!==original.seed.role||task.bundle_digest!==original.grant!.binding.bundleDigest||!Number.isSafeInteger(task.version)||task.submission_id||task.result_digest)
      throw Error("team_delivered_rejection_scope_changed");
    const previous=control.preparedPredecessor?teamDeliveredRejectionPreparation(original).preparation!.grant:original.deliveredRejectionResume!.previous.grant,
      credential=journal.grants.restore(previous.reference.ref,previous.binding);
    if(!credential)throw Error("team_delivered_rejection_credential_unavailable");
    const token=createHmac("sha256",credential.token).update(canonicalJSON([TEAM_DELIVERED_REJECTION_SCHEMA,original.notForwardedResume!.recoveryKey,
      previous.binding.grantId,control.deliveredRejection!.evidence_digest])).digest("hex");
    const request={schema:TEAM_DELIVERED_REJECTION_SCHEMA,phase:"prepare",recovery_key:original.notForwardedResume!.recoveryKey,
      completed_response:control.completedResponse,delivered_rejection:control.deliveredRejection,client_attempt_id:original.id,native_thread_id:original.runtime!.nativeThreadId,
      run_version:original.seed.runVersion,worker_epoch:original.seed.workerEpoch,task_revision:task.version,resume_grant_id:previous.binding.grantId,resume_grant_token:credential.token};
    const prepared=await untilStopped(typedTeamClient(p.transport)("grant_issue",Buffer.from(JSON.stringify({task_id:original.seed.taskId,
      client_instance_id:p.workspace.clientInstanceId,grant_token:token,role_completed_response_recovery:request})),{runId:original.seed.runId},input.signal),input.signal);
    const decoded=decodeTeamControlJSON(prepared),grant=decoded.data as Record<string,unknown>;
    if(prepared.status!==200||decoded.success!==true||!grant||grant.token!==token)throw Error("team_delivered_rejection_prepare_denied");
    verifyTeamDeliveredRejectionGrant(grant,original,"prepared",control.preparedPredecessor);bindTeamRoleLifetimeClock(grant,prepared);
    return this.executeRole({...input,run,task,grant,bundle:parseTeamJSON(original.seed.bundleRaw) as Record<string,unknown>,historyRaw:original.seed.historyRaw},
      undefined,undefined,undefined,undefined,{...control,request});
  }
  async resumeNotForwarded(input: RoleInput, control: TeamNotForwardedRecoveryControl & { ackCommitId: string }): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    const p = this.options; p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    const original = control.resumePreparedGrantId
      ? journal.attempts.assertNotForwardedPreparedStopped(control.attemptId, control.receipt, control.resumePreparedGrantId)
      : journal.attempts.beginNotForwardedResume(control.attemptId, control.receipt), intent = original.notForwardedResume!;
    const activeResume=!!intent.activatedAtMs;
    if (!activeResume&&(intent.preparation && !control.resumePreparedGrantId || intent.proposal) || input.run.id !== original.seed.runId || input.task.id !== original.seed.taskId)
      throw Error("team_not_forwarded_reconciliation_required");
    const response = await untilStopped(typedTeamClient(p.transport)("run_get", undefined, { runId: original.seed.runId }, input.signal), input.signal);
    const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown>;
    const task = Array.isArray(run?.tasks) ? run.tasks.find(value => value?.id === original.seed.taskId) : undefined;
    if (response.status !== 200 || payload.success !== true || run.state !== (activeResume?"running":"paused") || task?.state !== "running"
      || run.id !== original.seed.runId || run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId
      || run.workspace_id !== original.scope.workspaceId || run.workspace_epoch !== original.scope.workspaceEpoch
      || run.version !== original.seed.runVersion || run.worker_epoch !== original.seed.workerEpoch
      || task.role_key !== original.seed.role || task.bundle_digest !== original.grant!.binding.bundleDigest
      || !Number.isSafeInteger(task.version) || task.submission_id || task.result_digest) throw Error("team_not_forwarded_scope_changed");
    const originalGrant=activeResume?intent.previous!.grant:original.grant!;
    const oldCredential = journal.grants.restore(originalGrant.reference.ref, originalGrant.binding);
    if (!oldCredential) throw Error("team_not_forwarded_credential_unavailable");
    const lastUnreserved=intent.unreservedPreparations?.at(-1);
    const predecessor = activeResume ? (lastUnreserved&&!lastUnreserved.activatedAtMs?lastUnreserved.preparation.grant:original.grant!)
      : control.resumePreparedGrantId ? intent.preparation!.grant : undefined;
    const predecessorCredential = predecessor ? journal.grants.restore(predecessor.reference.ref, predecessor.binding) : undefined;
    if (predecessor && !predecessorCredential) throw Error("team_not_forwarded_credential_unavailable");
    const token = predecessorCredential
      ? createHmac("sha256", predecessorCredential.token).update(canonicalJSON(["team-role-prepared-successor/v1", intent.recoveryKey, predecessor!.binding.grantId])).digest("hex")
      : createHmac("sha256", oldCredential.token).update(intent.recoveryKey).digest("hex");
    const request = { schema: teamFailureContinuationSchema(intent.receipt), phase: "prepare", recovery_key: intent.recoveryKey,
      original_step_id: intent.receipt.step_id, receipt_sequence: intent.receipt.receipt_sequence, evidence_digest: intent.receipt.evidence_digest,
      original_grant_id: originalGrant.binding.grantId, original_request_key: intent.originalRequestKey,
      client_attempt_id: original.id, native_thread_id: original.runtime!.nativeThreadId,
      run_version: original.seed.runVersion, worker_epoch: original.seed.workerEpoch, task_revision: task.version, new_request_key: intent.requestKey,
      ...(predecessor ? { resume_grant_id: predecessor.binding.grantId, resume_grant_token: predecessorCredential!.token } : {}) };
    const prepared = await untilStopped(typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
      task_id: original.seed.taskId, client_instance_id: p.workspace.clientInstanceId, grant_token: token, role_not_forwarded_recovery: request,
    })), { runId: original.seed.runId }, input.signal), input.signal);
    const decoded = decodeTeamControlJSON(prepared), grant = decoded.data as Record<string, unknown>;
    if (prepared.status !== 200 || decoded.success !== true || !grant || grant.token !== token) throw Error("team_not_forwarded_prepare_denied");
    const authority = verifyTeamTransportRecoveryGrant(grant, original, intent, "prepared");
    if (authority.predecessor_grant_id !== predecessor?.binding.grantId || Boolean(authority.unreserved_predecessor)!==activeResume) throw Error("team_not_forwarded_prepare_denied");
    bindTeamRoleLifetimeClock(grant, prepared);
    const resumedInput = { ...input, run, task, grant, bundle: parseTeamJSON(original.seed.bundleRaw) as Record<string, unknown>, historyRaw: original.seed.historyRaw };
    return this.executeWithBudgetDispatch(resumedInput, () => this.executeRole(resumedInput,
      undefined, undefined, { ...control, request, activeResume }));
  }
  /** Obtain the original active request's replacement lease independently of
   * launching native. The execution consumer must adopt this saved lease and
   * preserve the old intent before sending; renewal alone is not completion. */
  async renewReportSuccessor(input: RoleInput, control: TeamReportSuccessorControl): Promise<Record<string, unknown>> {
    const p = this.options;
    const check = () => { p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted(); };
    check();
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    const original = journal.attempts.assertReportSuccessorReentry(control.attemptId, control.receipt);
    if (input.run.id !== original.seed.runId || input.task.id !== original.seed.taskId || control.resumePreparedGrantId)
      throw Error("team_report_successor_scope_changed");
    const response = await untilStopped(typedTeamClient(p.transport)("run_get", undefined, {runId: original.seed.runId}, input.signal), input.signal);
    check();
    const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown>;
    const task = Array.isArray(run?.tasks) ? run.tasks.find(value => value?.id === original.seed.taskId) : undefined;
    if (response.status !== 200 || payload.success !== true || !["running","paused"].includes(String(run.state)) || task?.state !== "running"
      || run.id !== original.seed.runId || run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId
      || run.workspace_id !== original.scope.workspaceId || run.workspace_epoch !== original.scope.workspaceEpoch
      || run.version !== original.seed.runVersion || run.worker_epoch !== original.seed.workerEpoch
      || task.role_key !== original.seed.role || task.bundle_digest !== original.grant!.binding.bundleDigest
      || !Number.isSafeInteger(task.version) || task.version < 1 || task.submission_id || task.result_digest)
      throw Error("team_report_successor_scope_changed");
    if(original.reportSuccessor!.unsentRetry||run.state==="paused"){
      const intent=original.reportSuccessor!,pending=intent.unsentRetry;
      const failedStepId=pending?.failedStepId??await observeFailedSuccessorStep({runId:original.seed.runId,taskId:original.seed.taskId,
        after:Number(intent.unsentRetries?.at(-1)?.receipt.receipt_sequence??(intent.receipt.result as Record<string,unknown>).receipt_sequence),
        through:Number(run.event_sequence),transport:p.transport,signal:input.signal,assertScope:check});
      check();
      return retryUnsentTeamReportSuccessor({attemptId:original.id,taskRevision:pending?.taskRevision??task.version,failedStepId,...journal,
        transport:p.transport,signal:input.signal,assertScope:check});
    }
    return renewUnreservedTeamReportSuccessor({attemptId: original.id, taskRevision: task.version, ...journal,
      transport: p.transport, signal: input.signal, assertScope: check});
  }
  async resumeReportSuccessor(input: RoleInput, control: TeamReportSuccessorControl & {ackCommitId?: string}): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    const p = this.options; p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    const saved = journal.attempts.read(control.attemptId);
    const pendingReview = saved?.reviewSubmissions?.at(-1);
    if (saved?.stopped && pendingReview?.terminal.runtimeInstanceId === saved.runtime?.runtimeInstanceId) {
      journal.attempts.assertReportSuccessorReentry(control.attemptId, control.receipt);
      if (input.run.id !== saved.seed.runId || input.run.state !== "running" || input.task.id !== saved.seed.taskId
        || input.task.state !== "running" || input.run.version !== saved.seed.runVersion || input.run.worker_epoch !== saved.seed.workerEpoch
        || input.run.client_instance_id !== p.workspace.clientInstanceId || input.run.session_id !== p.binding.threadId
        || input.task.bundle_digest !== saved.grant?.binding.bundleDigest) throw Error("team_review_delivery_scope_changed");
      const terminal = await deliverStoppedTeamReview({ attempts: journal.attempts, attemptId: saved.id, transport: p.transport,
        signal: input.signal, assertScope: () => { p.assertScope(); p.workspace.assertWriteOwnership(); } });
      return { historyRaw: terminal.historyRaw, modelStepId: terminal.modelStepId, result: parseTeamJSON(terminal.resultRaw),
        review: true, submitted: true, attemptId: saved.id };
    }
    if (saved?.reportSuccessor?.activatedAtMs) {
      const original = journal.attempts.assertReportSuccessorReentry(control.attemptId, control.receipt);
      const grant = await this.renewReportSuccessor(input, control);
      return this.executeRole({...input,grant,bundle:parseTeamJSON(original.seed.bundleRaw) as Record<string,unknown>,historyRaw:original.seed.historyRaw},
        undefined,undefined,undefined,undefined,undefined,{...control,request:{},activeResume:true});
    }
    const original = journal.attempts.beginReportSuccessor(control.attemptId, control.receipt), intent = original.reportSuccessor!;
    if (intent.preparation || intent.proposal || control.resumePreparedGrantId || input.run.id !== original.seed.runId || input.task.id !== original.seed.taskId)
      throw Error("team_report_successor_reconciliation_required");
    const response = await untilStopped(typedTeamClient(p.transport)("run_get", undefined, { runId: original.seed.runId }, input.signal), input.signal);
    const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown>;
    const task = Array.isArray(run?.tasks) ? run.tasks.find(value => value?.id === original.seed.taskId) : undefined;
    if (response.status !== 200 || payload.success !== true || run.state !== "paused" || task?.state !== "running"
      || run.id !== original.seed.runId || run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId
      || run.workspace_id !== original.scope.workspaceId || run.workspace_epoch !== original.scope.workspaceEpoch
      || run.version !== original.seed.runVersion || run.worker_epoch !== original.seed.workerEpoch
      || task.role_key !== original.seed.role || task.bundle_digest !== original.grant!.binding.bundleDigest
      || !Number.isSafeInteger(task.version) || task.version < 1 || task.submission_id || task.result_digest) throw Error("team_report_successor_scope_changed");
    if(control.ackCommitId){
      const ackJournal=p.workspace.store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId),checkpoint=ackJournal.get(control.ackCommitId);
      if(!checkpoint)throw Error("team_report_successor_ack_unconfirmed");
      ackJournal.assertReportSuccessorPause(original,checkpoint,run,p.workspace.file);
    }
    const credential = journal.grants.restore(intent.previous.grant.reference.ref, intent.previous.grant.binding);
    if (!credential) throw Error("team_report_successor_credential_unavailable");
    const result = control.receipt.result as Record<string, unknown>;
    const tokenFor = (predecessor?: string) => teamReportSuccessorLeaseToken(credential.token, original.id, intent.requestKey, predecessor);
    const baseRequest = { schema: isTeamReviewSuccessor(control.receipt) ? TEAM_REVIEW_SUCCESSOR_SCHEMA : TEAM_REPORT_SUCCESSOR_SCHEMA,
      ...(isTeamReviewSuccessor(control.receipt) ? { correction_kind: "review_decision" } : {}), phase: "prepare", correction_id: result.report_correction_id,
      original_step_id: result.step_id, original_grant_id: result.grant_id, original_grant_token: credential.token,
      original_request_key: intent.originalRequestKey, report_digest: result.original_report_digest,
      receipt_sequence: result.receipt_sequence, evidence_digest: result.evidence_digest, client_attempt_id: original.id,
      native_thread_id: intent.previous.runtime.nativeThreadId, run_version: original.seed.runVersion, worker_epoch: original.seed.workerEpoch,
      task_revision: task.version, new_request_key: intent.requestKey };
    if (!intent.leaseRequests?.length) journal.attempts.beginReportSuccessorLeaseRequest(original.id, task.version);
    const prepareLease = async () => {
      const current = journal.attempts.read(original.id)!, lease = current.reportSuccessor!.leaseRequests!.at(-1)!;
      if (lease.taskRevision !== task.version) throw Error("team_report_successor_scope_changed");
      const previous = current.reportSuccessor!.leaseRequests!.at(-2);
      const token = tokenFor(lease.predecessorGrantId);
      const request = { ...baseRequest, task_revision: lease.taskRevision,
        ...(lease.predecessorGrantId ? {resume_grant_id: lease.predecessorGrantId,
          resume_grant_token: tokenFor(previous?.predecessorGrantId)} : {}) };
      const response = await untilStopped(typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
        task_id: original.seed.taskId, client_instance_id: p.workspace.clientInstanceId, grant_token: token, report_correction_successor: request,
      })), { runId: original.seed.runId }, input.signal), input.signal);
      p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
      const decoded = decodeTeamControlJSON(response), grant = decoded.data as Record<string, unknown>;
      if (response.status !== 200 || decoded.success !== true || !grant || grant.token !== token) throw Error("team_report_successor_prepare_denied");
      verifyTeamReportSuccessorGrant(grant, current, current.reportSuccessor!, "prepared");
      const {token: _secret, ...snapshot} = grant;
      journal.attempts.recordReportSuccessorLease(original.id, lease.predecessorGrantId, snapshot);
      bindTeamRoleLifetimeClock(grant, response);
      return {grant, request};
    };
    let prepared = await prepareLease();
    if (Number(prepared.grant.expires_at) <= Number(prepared.grant.server_now)) {
      // Only an unstarted, server-confirmed prepared lease can be replaced.
      // One replacement per entry; a lost reply reuses this durable request.
      journal.attempts.beginReportSuccessorLeaseRequest(original.id, task.version, String(prepared.grant.grant_id));
      prepared = await prepareLease();
    }
    if (Number(prepared.grant.expires_at) <= Number(prepared.grant.server_now)) throw Error("team_report_successor_prepared_expired");
    // Lease replacement credentials are prepare-only; activation must not carry them.
    const {resume_grant_id: _resumeId, resume_grant_token: _resumeToken, ...request} = prepared.request;
    return this.executeRole({ ...input, run, task, grant: prepared.grant, bundle: parseTeamJSON(original.seed.bundleRaw) as Record<string, unknown>, historyRaw: original.seed.historyRaw },
      undefined, undefined, undefined, undefined, undefined, { ...control, request });
  }
  /** Re-observe an already issued claim after a lost control response. The
   * prepare replay is inert server-side; this method never starts native or
   * installs active history, and a consumed/unknown send remains non-replayable. */
  async observeReportSuccessor(attemptId: string, signal: AbortSignal): Promise<string> {
    const p=this.options;p.assertScope();p.workspace.assertWriteOwnership();signal.throwIfAborted();
    const journal=p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation,p.workspace.clientInstanceId);
    const attempt=journal.attempts.read(attemptId),intent=attempt?.reportSuccessor,prepared=intent?.preparation;
    if(!attempt||!intent||!prepared)throw Error("team_report_successor_unverified");
    const old=journal.grants.restore(intent.previous.grant.reference.ref,intent.previous.grant.binding);
    const credential=journal.grants.restore(prepared.grant.reference.ref,prepared.grant.binding);
    if(!old||!credential)throw Error("team_report_successor_credential_unavailable");
    const receipt=intent.receipt.result as Record<string,unknown>,proof=parseTeamJSON(String(intent.receipt.proof)) as Record<string,unknown>;
    const response=await untilStopped(typedTeamClient(p.transport)("grant_issue",Buffer.from(JSON.stringify({
      task_id:attempt.seed.taskId,client_instance_id:p.workspace.clientInstanceId,grant_token:credential.token,
      report_correction_successor:{schema:isTeamReviewSuccessor(intent.receipt)?TEAM_REVIEW_SUCCESSOR_SCHEMA:TEAM_REPORT_SUCCESSOR_SCHEMA,
        ...(isTeamReviewSuccessor(intent.receipt)?{correction_kind:"review_decision"}:{}),phase:"prepare",correction_id:receipt.report_correction_id,
        original_step_id:receipt.step_id,original_grant_id:receipt.grant_id,original_grant_token:old.token,original_request_key:intent.originalRequestKey,
        report_digest:receipt.original_report_digest,receipt_sequence:receipt.receipt_sequence,evidence_digest:receipt.evidence_digest,
        client_attempt_id:attempt.id,native_thread_id:intent.previous.runtime.nativeThreadId,run_version:attempt.seed.runVersion,
        worker_epoch:attempt.seed.workerEpoch,task_revision:proof.task_version,new_request_key:intent.requestKey},
    })),{runId:attempt.seed.runId},signal),signal);
    p.assertScope();p.workspace.assertWriteOwnership();signal.throwIfAborted();
    const decoded=decodeTeamControlJSON(response),grant=decoded.data as Record<string,unknown>;
    if(response.status!==200||decoded.success!==true||!grant||grant.token!==credential.token)throw Error("team_report_successor_observation_denied");
    const {token:_secret,...snapshot}=grant;journal.attempts.recordReportSuccessorObservation(attempt.id,snapshot);
    return String((snapshot.report_correction_successor as Record<string,unknown>).state);
  }
  /** Explicit report-only continuation. A rejected report is not a permit:
   * reconcile the current task first, then request a separate one-use grant. */
  async resumeReviewCorrection(input: RoleInput, control: TeamReviewCorrectionControl): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    const p = this.options; p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
    p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.beginReviewCorrection(control.attemptId, control);
    return this.resumeReportCorrection(input, { attemptId: control.attemptId, review: control });
  }
  async resumeAcceptedReviewReport(input: RoleInput, control: TeamAcceptedReviewReportControl): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    const p = this.options; p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
    p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.beginAcceptedReviewReport(control.attemptId, control);
    return this.resumeReportCorrection(input, { attemptId: control.attemptId, acceptedReviewReport: control });
  }
  async resumeReportCorrection(input: RoleInput, correction: ReportCorrectionInput): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    const p = this.options; p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    if (correction.review && correction.acceptedReviewReport) throw Error("team_review_correction_control_invalid");
    const original = correction.acceptedReviewReport ? journal.attempts.assertAcceptedReviewReportStopped(correction.attemptId) : correction.review ? journal.attempts.assertReviewCorrectionStopped(correction.attemptId)
      : journal.attempts.assertReportCorrectionStopped(correction.attemptId);
    if (input.run.id !== original.seed.runId || input.task.id !== original.seed.taskId) throw Error("team_report_correction_scope_changed");
    const timeout = new AbortController(), signal = AbortSignal.any([input.signal, timeout.signal]);
    const timer = setTimeout(() => timeout.abort(Error("team_report_correction_observation_timeout")), 5000);
    try {
      const response = await untilStopped(typedTeamClient(p.transport)("run_get", undefined, { runId: original.seed.runId }, signal), signal);
      const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown>;
      const task = Array.isArray(run?.tasks) ? run.tasks.find(value => value?.id === original.seed.taskId) : undefined;
      if (response.status !== 200 || payload.success !== true || run.state !== "running" || task?.state !== "running"
        || run.id !== original.seed.runId || run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId
        || run.workspace_id !== original.scope.workspaceId || run.workspace_epoch !== original.scope.workspaceEpoch
        || run.version !== original.seed.runVersion || run.worker_epoch !== original.seed.workerEpoch
        || task.role_key !== original.seed.role || task.bundle_digest !== original.grant!.binding.bundleDigest
        || !Number.isSafeInteger(task.version) || task.version < 1 || !Array.isArray(run.handoffs)
        || run.handoffs.some(value => value?.task_id === task.id && value.kind !== "plan")
        || task.submission_id || task.result_digest) throw Error("team_report_correction_reconciliation_required");
      p.assertScope(); p.workspace.assertWriteOwnership(); signal.throwIfAborted();
      const credential = journal.grants.restore(original.grant!.reference.ref, original.grant!.binding);
      if (!credential) throw Error("team_role_report_credential_unavailable");
      const reportDigest = teamReportCorrectionDigest(original);
      const reviewIntent = correction.acceptedReviewReport ? original.acceptedReviewReport : correction.review ? original.reviewCorrection : undefined;
      const recoveryKey = reviewIntent ? reviewIntent.recoveryKey : teamBytesDigest(canonicalJSON(["team-report-correction/v1", original.id, reportDigest]));
      // A stable independent token makes an explicit retry of grant issuance
      // idempotent without retaining plaintext or retrying an unknown model send.
      let token = createHmac("sha256", credential.token).update(recoveryKey).digest("hex");
      const terminal = reviewIntent ? reviewIntent.previous.terminal : original.terminal!;
      const correctionRequest = { recovery_key: recoveryKey, original_grant_id: original.grant!.binding.grantId,
          original_grant_token: credential.token, original_model_step_id: terminal.modelStepId,
          original_report: parseTeamJSON(terminal.resultRaw), report_digest: reportDigest,
          ...(correction.acceptedReviewReport ? { correction_kind: "accepted_review_report", source_design_policy: TEAM_SOURCE_DESIGN_POLICY, accepted_review_id: correction.acceptedReviewReport.acceptedReviewId }
            : correction.review ? { correction_kind: "review_decision", source_design_policy: TEAM_SOURCE_DESIGN_POLICY } : {}),
          rejection_code: correction.acceptedReviewReport ? "" : correction.review ? "team_source_acceptance_invalid" : "team_role_evidence_required", bundle_digest: original.grant!.binding.bundleDigest,
          run_version: original.seed.runVersion, worker_epoch: original.seed.workerEpoch, task_revision: task.version };
      const issue = (resume?: { resume_grant_id: string; resume_grant_token: string }) => untilStopped(typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
        client_instance_id: p.workspace.clientInstanceId, task_id: original.seed.taskId, grant_token: token,
        report_correction: { ...correctionRequest, ...resume },
      })), { runId: original.seed.runId }, signal), signal);
      let renewed = await issue(), renewal = decodeTeamControlJSON(renewed), grant = renewal.data as Record<string, unknown>;
      if (renewed.status !== 200 || renewal.success !== true || !grant || grant.token !== token) throw Error("team_report_correction_authority_denied");
      if ((grant.report_correction as { state?: string } | undefined)?.state === "expired") {
        verifyTeamReportCorrectionGrant(grant, original, true);
        // No automatic retry loop. One explicit continuation gets one fresh
        // lease after the server proves zero reservation/send across leases.
        const previous = original.reportCorrection?.grant;
        const priorToken = previous ? journal.grants.restore(previous.reference.ref, previous.binding)?.token : token;
        const priorId = previous?.binding.grantId ?? String(grant.grant_id);
        if (!priorToken || !/^[a-f0-9]{32}$/.test(priorId)) throw Error("team_role_report_credential_unavailable");
        token = createHmac("sha256", credential.token).update(canonicalJSON(["team-report-correction-resume/v1", recoveryKey, priorId])).digest("hex");
        renewed = await issue({ resume_grant_id: priorId, resume_grant_token: priorToken });
        renewal = decodeTeamControlJSON(renewed); grant = renewal.data as Record<string, unknown>;
      }
      p.assertScope(); p.workspace.assertWriteOwnership(); signal.throwIfAborted();
      if (renewed.status !== 200 || renewal.success !== true || !grant) throw Error("team_report_correction_authority_denied");
      if (grant.token !== token) throw Error("team_report_correction_authority_changed");
      verifyTeamReportCorrectionGrant(grant, original);
      bindTeamRoleLifetimeClock(grant, renewed);
      clearTimeout(timer);
      return await this.executeRole({ ...input, run, task, grant, bundle: parseTeamJSON(original.seed.bundleRaw) as Record<string, unknown>,
        historyRaw: original.seed.historyRaw }, undefined, correction);
    } finally { clearTimeout(timer); }
  }
  /** Explicit current-owner entry. A wait item is never execution authority;
   * only the later server decision can admit the actual new native request. */
  async resumeBudget(input: RoleInput, recovery: BudgetResumeInput): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    const p = this.options; p.assertScope(); p.workspace.assertWriteOwnership(); input.signal.throwIfAborted();
    const journal = p.workspace.store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    const original = journal.attempts.assertBudgetResumeStopped(recovery.attemptId);
    if (!Number.isSafeInteger(recovery.rejectionEventId) || recovery.rejectionEventId < 1
      || !Number.isSafeInteger(recovery.targetRemainingModelSteps) || recovery.targetRemainingModelSteps < 1
      || original.seed.runId !== input.run.id || original.seed.taskId !== input.task.id) throw Error("team_budget_resume_unverified");
    const timeout = new AbortController(), signal = AbortSignal.any([input.signal, timeout.signal]);
    const timer = setTimeout(() => timeout.abort(Error("team_budget_resume_observation_timeout")), 5000);
    try {
      const response = await untilStopped(typedTeamClient(p.transport)("run_get", undefined, { runId: original.seed.runId }, signal), signal);
      const payload = decodeTeamControlJSON(response), run = payload.data as Record<string, unknown>;
      const task = Array.isArray(run?.tasks) ? run.tasks.find(value => value?.id === original.seed.taskId) : undefined;
      if (response.status !== 200 || payload.success !== true || run.state !== "running" || task?.state !== "running"
        || run.id !== original.seed.runId || run.session_id !== p.binding.threadId || run.client_instance_id !== p.workspace.clientInstanceId
        || run.workspace_id !== original.scope.workspaceId || run.workspace_epoch !== original.scope.workspaceEpoch
        || run.version !== original.seed.runVersion || run.worker_epoch !== original.seed.workerEpoch
        || !Number.isSafeInteger(task.version) || task.version < 1) throw Error("team_budget_resume_scope_changed");
      clearTimeout(timer);
      return await this.executeRole({ ...input, run, task }, recovery);
    } finally { clearTimeout(timer); }
  }
  private async executeRole(input: RoleInput, recovery?: BudgetResumeInput, reportCorrection?: ReportCorrectionInput, unsent?: NotForwardedInput, delivery?: CompletedResponseInput, delivered?:CompletedResponseInput, successor?: ReportSuccessorInput): Promise<Awaited<ReturnType<TeamPublicRoleExecutor["execute"]>>> {
    const p = this.options, source = input.grant, { store } = p.workspace;
    const reviewCorrection = reportCorrection?.review;
    const reviewSuccessor = !!successor && isTeamReviewSuccessor(successor.receipt);
    const acceptedReviewReport = reportCorrection?.acceptedReviewReport;
    const boundedReview = Boolean(reviewCorrection || acceptedReviewReport);
    if (Boolean(source.report_correction) !== Boolean(reportCorrection || successor) || Boolean(source.report_correction_successor) !== Boolean(successor)) throw Error("team_report_correction_authority_required");
    const budgetTransport = recovery && source.transport_recovery
      ? teamBudgetTransportAuthority(source, store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertBudgetResumeStopped(recovery.attemptId)) : undefined;
    if (Boolean(source.transport_recovery) !== Boolean(unsent || delivery || delivered || budgetTransport) || Number(Boolean(recovery)) + Number(Boolean(reportCorrection)) + Number(Boolean(unsent)) + Number(Boolean(delivery)) + Number(Boolean(delivered)) + Number(Boolean(successor)) > 1)
      throw Error("team_not_forwarded_authority_required");
    if (source.execution_authorized === false && !unsent && !delivery && !delivered && !successor || source.schema === "team-grant-recovery/v1") throw Error("team_grant_observation_not_authorized");
    p.assertScope();
    const verifiedTools = teamOwnedToolsForWorker(p.workerExecutable,
      Array.isArray(source.allowed_tools) && source.allowed_tools.includes("command_test_v1") ? p.commandTestCapability : undefined);
    const grant: TeamModelGrant = { run_id: String(source.run_id), task_id: String(source.task_id), grant_id: String(source.grant_id),
      grant_token: String(source.token), client_instance_id: p.workspace.clientInstanceId, model: String(source.model), reasoning_effort: String(source.reasoning_effort), bundle_digest: String(source.bundle_digest),
      ...(source.execution_lifetime !== undefined ? { execution_lifetime: teamRoleLifetime(source.execution_lifetime) } : {}),
      ...(budgetTransport ? { transport_recovery: budgetTransport } : {}),
      ...(successor ? { report_correction: source.report_correction as TeamModelGrant["report_correction"],
        report_correction_successor: verifyTeamReportSuccessorGrant(source,
          store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.read(successor.attemptId)!,
          store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.read(successor.attemptId)!.reportSuccessor!, successor.activeResume ? "active" : "prepared") } : {}),
      ...(reportCorrection ? { report_correction: verifyTeamReportCorrectionGrant(source,
        acceptedReviewReport ? store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertAcceptedReviewReportStopped(reportCorrection.attemptId)
          : reviewCorrection ? store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertReviewCorrectionStopped(reportCorrection.attemptId)
          : store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertReportCorrectionStopped(reportCorrection.attemptId)) } : {}),
      ...(delivery ? { transport_recovery: verifyTeamCompletedResponseGrant(source,
        (delivery.activeResume ? store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertActiveCompletedResponseStopped(delivery.attemptId, delivery.completedResponse) : store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertCompletedResponseStopped(delivery.attemptId, delivery.completedResponse)), delivery.activeResume ? "active" : "prepared") } : {}),
      ...(delivered ? {transport_recovery:verifyTeamDeliveredRejectionGrant(source,
        store.roleExecutionJournal(p.binding.ownerScope.generation,p.workspace.clientInstanceId).attempts.assertDeliveredRejectionStopped(delivered.attemptId,delivered.completedResponse,delivered.deliveredRejection!,delivered.preparedPredecessor),"prepared",delivered.preparedPredecessor)} : {}),
      ...(unsent ? { transport_recovery: verifyTeamTransportRecoveryGrant(source,
        unsent.resumePreparedGrantId
          ? store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertNotForwardedPreparedStopped(unsent.attemptId, unsent.receipt, unsent.resumePreparedGrantId)
          : store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.assertNotForwardedStopped(unsent.attemptId, unsent.receipt),
        store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId).attempts.read(unsent.attemptId)!.notForwardedResume!, "prepared") } : {}),
      ...(source.visual_execution !== undefined ? { visual_execution: teamVisualExecution(source.visual_execution) } : {}) };
    if (source.client_instance_id !== grant.client_instance_id || source.workspace_id !== store.registration.workspaceId || source.workspace_epoch !== store.registration.workspaceEpoch
      || source.capabilities_digest !== p.capabilitiesDigest || source.run_id !== input.run.id || source.task_id !== input.task.id
      || source.run_version !== input.run.version || source.worker_epoch !== input.run.worker_epoch || typeof source.token !== "string" || !source.token
      || !Array.isArray(source.allowed_tools) || !source.allowed_tools.every(value => typeof value === "string" && verifiedTools.some(tool => tool.logicalName === value))) throw new Error("team_role_grant_scope_mismatch");
    verifyTeamRoleBundle(input.bundle, grant);
    if (grant.execution_lifetime) this.assertLifetimeNegotiated(input.bundle);
    const assertExecutionContext = p.executionContextGuard?.(input.bundle) ?? (() => {});
    assertExecutionContext();
    const imageInputs = Array.isArray(input.bundle.inputs) ? input.bundle.inputs as Array<{ key?: unknown; body?: unknown }> : [];
    const hasSelfPolicy = source.allowed_tools.includes("verify_image_assets")
      && imageInputs.some(value => typeof value?.key === "string" && value.key.startsWith("image_self_policy_"));
    const verificationPolicy = source.allowed_tools.includes("verify_image_assets") && (!hasSelfPolicy
      || imageInputs.some(value => typeof value?.key === "string" && value.key.startsWith("image_verification_")
        && (typeof value.body !== "string" || (parseTeamJSON(value.body) as Record<string, unknown>)?.schema !== "team-image-verification-evidence/v1")))
      ? new TeamImageVerificationPolicy(input.bundle, grant, store.registration.workspaceEpoch, source.run_version as number) : undefined;
    const selfPolicy = hasSelfPolicy ? new TeamImageSelfPolicy(input.bundle, grant, store.registration.workspaceEpoch, source.run_version as number) : undefined;
    const filePolicy=source.allowed_tools.includes("verify_task_files")?new TeamTaskFilePolicy(input.bundle,grant,store.registration.workspaceEpoch,Number(source.run_version)):undefined;
    let pixelPolicy: TeamVisualPixelPolicy | undefined;
    let compositionPolicy: TeamVisualCompositionPolicy | undefined;
    let candidatePolicy: TeamRuntimeCandidatePolicy | undefined;
    let capturePolicy: TeamRuntimeCapturePolicy | undefined;
    let commandTestPolicy: TeamCommandTestPolicy | undefined;
    if (source.allowed_tools.includes("command_test_v1")) {
      if (!p.commandTestTarget || !p.commandTestCapability || p.commandTestCapability.target !== p.commandTestTarget) throw Error("team_command_test_backend_unavailable");
      const teamId = p.binding.model.slice(5), projectId = String(input.run.project_id), sessionId = p.binding.threadId;
      if (input.run.session_id !== sessionId || input.run.client_instance_id !== p.workspace.clientInstanceId
        || input.run.workspace_id !== store.registration.workspaceId || input.run.workspace_epoch !== store.registration.workspaceEpoch) throw Error("team_command_test_scope_changed");
      const branch = store.acceptedSnapshotBranch(String(input.bundle.input_snapshot_id), p.workspace.clientInstanceId, teamId, sessionId, projectId);
      assertTeamCommandTestCapability(p.commandTestCapability, { accountScope:p.binding.ownerScope.accountScope,
        physicalId:p.binding.physical.physicalId,clientTurnId:p.binding.clientTurnId,
        scope:{team_id:teamId,client_instance_id:p.workspace.clientInstanceId,workspace_id:store.registration.workspaceId,
          workspace_epoch:store.registration.workspaceEpoch,project_key:store.registration.projectKey,session_id:sessionId,branch_id:branch} });
      const accepted = store.acceptedDispatchContext(String(input.bundle.input_snapshot_id), p.workspace.clientInstanceId, sessionId, projectId);
      const capabilities = accepted.envelope.tools_capabilities as Record<string, unknown>;
      if (accepted.envelope.capabilities_digest !== p.capabilitiesDigest || teamBytesDigest(canonicalJSON(capabilities)) !== p.capabilitiesDigest
        || !Array.isArray(capabilities.tools) || !capabilities.tools.includes("command_test_v1")
        || canonicalJSON(capabilities.command_test) !== canonicalJSON(p.commandTestCapability.descriptor)) throw Error("team_command_test_not_negotiated");
      commandTestPolicy = new TeamCommandTestPolicy(input.bundle, grant, {
        ...teamVisualPixelScopeKeys(p.binding.ownerScope.owner, teamId, p.workspace.clientInstanceId, store.registration.workspaceId, projectId, sessionId, branch),
        registration_id: p.commandTestTarget.registration.registration_id, team_id: teamId, project_id: projectId, session_id: sessionId,
        run_id: grant.run_id, task_id: grant.task_id, client_instance_id: p.workspace.clientInstanceId, workspace_id: store.registration.workspaceId,
        workspace_epoch: store.registration.workspaceEpoch, plan_version: source.run_version, worker_epoch: source.worker_epoch, capabilities_digest: p.capabilitiesDigest,
      }, p.commandTestTarget);
    }
    if (source.allowed_tools.includes("compare_image_pixels") || source.allowed_tools.includes("compose_image_assets") || source.allowed_tools.includes("collect_runtime_candidate") || source.allowed_tools.includes("capture_runtime_page")) {
      const teamId = p.binding.model.slice(5), projectId = String(input.run.project_id), sessionId = p.binding.threadId;
      if (input.run.session_id !== sessionId || input.run.client_instance_id !== p.workspace.clientInstanceId
        || input.run.workspace_id !== store.registration.workspaceId || input.run.workspace_epoch !== store.registration.workspaceEpoch) throw Error("team_visual_pixel_scope_changed");
      const branch = store.acceptedSnapshotBranch(String(input.bundle.input_snapshot_id), p.workspace.clientInstanceId, teamId, sessionId, projectId);
      const scope = {
        ...teamVisualPixelScopeKeys(p.binding.ownerScope.owner, teamId, p.workspace.clientInstanceId, store.registration.workspaceId, projectId, sessionId, branch),
        team_id: teamId, project_id: projectId, run_id: grant.run_id, task_id: grant.task_id, plan_version: source.run_version, worker_epoch: source.worker_epoch,
        session_id: sessionId, client_instance_id: p.workspace.clientInstanceId, workspace_id: store.registration.workspaceId,
        workspace_epoch: store.registration.workspaceEpoch, input_snapshot_id: input.bundle.input_snapshot_id, role_key: input.task.role_key,
      };
      if (source.allowed_tools.includes("compare_image_pixels")) pixelPolicy = new TeamVisualPixelPolicy(input.bundle, grant, scope);
      if (source.allowed_tools.includes("compose_image_assets")) compositionPolicy = new TeamVisualCompositionPolicy(input.bundle, grant, scope);
      if (source.allowed_tools.includes("collect_runtime_candidate")) candidatePolicy = new TeamRuntimeCandidatePolicy(input.bundle, grant, scope,
        store.acceptedRuntimeCandidateContext(String(input.bundle.input_snapshot_id), p.workspace.clientInstanceId, teamId, sessionId, projectId));
      if (source.allowed_tools.includes("capture_runtime_page")) capturePolicy = new TeamRuntimeCapturePolicy(input.bundle, grant, scope,
        store.acceptedRuntimeCandidateContext(String(input.bundle.input_snapshot_id), p.workspace.clientInstanceId, teamId, sessionId, projectId));
    }
    if (selfPolicy && (!teamImageSelfVerificationAvailable(p.workerExecutable) || input.bundle.project_id !== input.run.project_id
      || typeof input.run.project_id !== "string" || !/^[a-f0-9]{32}$/.test(input.run.project_id))) throw new Error("team_image_self_backend_unavailable");
    const decompositionPolicy = source.allowed_tools.includes("prepare_decomposition_baseline")
      ? new TeamDecompositionPolicy(input.bundle, grant, String(input.run.project_id)) : undefined;
    const role = input.task.role_key, roleSnapshot = input.bundle.role_snapshot as Record<string, unknown>;
    if (typeof role !== "string" || !role || roleSnapshot?.role_key !== role) throw new Error("team_role_grant_scope_mismatch");
    if (role === "art") { if (recovery || reportCorrection || unsent || delivery || delivered || successor) throw Error("team_role_resume_unsupported"); return this.imageExecutor(assertExecutionContext).execute(input); }
    const resultFormat = input.bundle.role_result_json_schema === undefined ? undefined : new TeamRoleResultFormat(input.bundle.role_result_json_schema);
    const { grants, attempts } = store.roleExecutionJournal(p.binding.ownerScope.generation, p.workspace.clientInstanceId);
    const begun = attempts.begin({ runId: grant.run_id, taskId: grant.task_id, runVersion: Number(source.run_version),
      workerEpoch: Number(source.worker_epoch), role, bundleRaw: JSON.stringify(input.bundle), historyRaw: input.historyRaw });
    const resuming = recovery ?? reportCorrection ?? unsent ?? delivery ?? delivered ?? successor;
    if (resuming ? begun.fresh || begun.attempt.id !== resuming.attemptId : !begun.fresh) throw new Error("team_role_attempt_recovery_required");
    const attempt = begun.attempt;
    const boundedReviewIntent = acceptedReviewReport ? attempt.acceptedReviewReport : reviewCorrection ? attempt.reviewCorrection : undefined;
    if (successor) {
      if(successor.activeResume)attempts.assertReportSuccessorReentry(attempt.id,successor.receipt);
      else attempts.assertReportSuccessorStopped(attempt.id, successor.receipt);
    }
    if (recovery) attempts.assertBudgetResumeStopped(attempt.id);
    if (acceptedReviewReport) attempts.assertAcceptedReviewReportStopped(attempt.id);
    else if (reviewCorrection) attempts.assertReviewCorrectionStopped(attempt.id);
    else if (reportCorrection) attempts.assertReportCorrectionStopped(attempt.id);
    if (delivery) { if(delivery.activeResume)attempts.assertActiveCompletedResponseStopped(attempt.id,delivery.completedResponse);else attempts.assertCompletedResponseStopped(attempt.id, delivery.completedResponse, delivery.ordinary, delivery.reconciled); }
    if(delivered)attempts.assertDeliveredRejectionStopped(attempt.id,delivered.completedResponse,delivered.deliveredRejection!,delivered.preparedPredecessor);
    if (unsent) {
      if (unsent.resumePreparedGrantId) attempts.assertNotForwardedPreparedStopped(attempt.id, unsent.receipt, unsent.resumePreparedGrantId);
      else attempts.assertNotForwardedStopped(attempt.id, unsent.receipt);
    }
    const grantBinding: TeamProtectedGrantBinding = { ...attempt.scope, runId: grant.run_id, taskId: grant.task_id,
      threadGeneration: grant.report_correction_successor ? teamReportSuccessorGrantGeneration(attempt, grant.report_correction_successor, grant.grant_id)
        : grant.report_correction ? teamReportCorrectionGrantGeneration(attempt, grant.report_correction, grant.grant_id)
        : grant.transport_recovery ? teamTransportRecoveryGrantGeneration(attempt, grant.transport_recovery, grant.grant_id) : attempt.threadGeneration,
      grantId: grant.grant_id, runVersion: Number(source.run_version), workerEpoch: Number(source.worker_epoch),
      role, model: grant.model, reasoningEffort: grant.reasoning_effort, bundleDigest: grant.bundle_digest, capabilitiesDigest: p.capabilitiesDigest,
      allowedTools: source.allowed_tools as string[], writePaths: source.write_paths as string[] };
    const reference = grants.protect(grantBinding, { token: grant.grant_token, expiresAtMs: Number(source.expires_at) * 1000 });
    const { token: _secret, ...grantSnapshot } = source;
    if (successor) { verifyTeamReportSuccessorGrant(source, attempt, attempt.reportSuccessor!, successor.activeResume ? "active" : "prepared");
    } else if(delivered){verifyTeamDeliveredRejectionGrant(source,attempt,"prepared",delivered.preparedPredecessor);
    } else if (delivery) {
      verifyTeamCompletedResponseGrant(source, attempt, delivery.activeResume ? "active" : "prepared");
    } else if (unsent) {
      verifyTeamTransportRecoveryGrant(source, attempt, attempt.notForwardedResume!, "prepared");
    } else if (reportCorrection) {
      verifyTeamReportCorrectionGrant(source, attempt);
    } else if (resuming) {
      if (canonicalJSON(grantBinding) !== canonicalJSON(attempt.grant?.binding) || canonicalJSON(reference) !== canonicalJSON(attempt.grant?.reference)) throw Error("team_budget_resume_grant_changed");
      for (const [key, value] of Object.entries(attempt.grant!.grantSnapshot)) if (!["expires_at", "server_now"].includes(key)
        && canonicalJSON(grantSnapshot[key] ?? null) !== canonicalJSON(value)) throw Error("team_budget_resume_grant_changed");
    } else attempts.attachGrant(attempt.id, { reference, binding: grantBinding, grantSnapshot });
    const history=new TeamProviderHistory({ owner_scope:p.binding.ownerScope.accountScope,run_id:grant.run_id,task_id:grant.task_id,bundle_digest:grant.bundle_digest,
      worker_epoch:source.worker_epoch,run_version:source.run_version,thread_generation:attempt.threadGeneration },input.historyRaw,store);
    const roots = canonicalWriteRoots(p.binding.physical.canonicalRoot, source.write_paths);
    const authority: TeamToolAuthority = { ownerScope: p.binding.ownerScope.accountScope, authGeneration: "scope-" + p.binding.ownerScope.generation,
      executionId: grant.run_id, workspaceEpoch: store.registration.workspaceEpoch, grantId: grant.grant_id, grantRevision: String(source.worker_epoch), assignmentRevision: String(source.run_version),
      expiresAtMs: Number(source.expires_at) * 1000, frozen: false, allowedTools: source.allowed_tools as string[], allowedEffects: ["read", "write"], canonicalWriteRoots: roots,
      allowedProcessHandles: [], executionBoundaryVerified: true, stdinBoundaryVerified: false };
    let cleanupStarted = false, lifetime: TeamRoleDeadline | undefined;
    const assertAuthority = () => { if (cleanupStarted) throw Error("team_role_cleanup_started"); lifetime?.check(); p.assertScope(); p.workspace.assertWriteOwnership(); assertExecutionContext();
      if (commandTestPolicy) assertTeamCommandTestCapability(p.commandTestCapability!);
      if (authority.frozen || authority.expiresAtMs <= Date.now()) throw new Error("team_role_grant_expired"); };
    assertAuthority();
    const abort = new AbortController(); let runtime!: OwnedTeamAppServer, threadId: string | undefined, lastStep: string | undefined, lastResponse: Record<string, unknown> | undefined;
    let nativeTurnId: string | undefined, completedTurnId: string | undefined, lastResponseRaw: string | undefined;
    let completeHistory: string | undefined, finalRoleTerminal = false, executionFailed = false;
    let modelRequests = 0, formatCorrectionActive = Boolean(reportCorrection || successor), correctionPrompt = acceptedReviewReport ? teamAcceptedReviewReportPrompt(attempt) : reviewCorrection ? teamReviewCorrectionPrompt(attempt) : reportCorrection ? teamReportCorrectionPrompt(attempt) : undefined, budgetRejected = false;
    let successorStarted = false, successorActivated = false, successorPreview: TeamBudgetHistoryPreview | undefined;
    let reportCorrectionStarted = false, reportCorrectionActivated = false, reportPreview: TeamBudgetHistoryPreview | undefined;
    let retainedReportPreparation: import("./team-report-preparation-input").TeamRetainedReportInput | undefined;
    let budgetActivated = false, budgetPreparationStarted = false, budgetPreview: TeamBudgetHistoryPreview | undefined, resumeTurnStartedAt = 0;
    let unsentActivated = false, unsentPreparationStarted = false, unsentPreview: TeamBudgetHistoryPreview | undefined;
    let unreservedPreview:TeamBudgetHistoryPreview|undefined,unreservedForwarded=false;
    let deliveryActivated = Boolean(delivery?.activeResume), deliveryPreparationStarted = false, deliveryTaken = Boolean(delivery?.activeResume), deliveryPreview: TeamResponseDeliveryPreview | undefined;
    let deliveredActivated=false,deliveredPreparationStarted=false,deliveredSendStarted=false,deliveredPreview:TeamBudgetHistoryPreview|undefined;
    const originalBudgetRequest = recovery ? attempts.readBudgetRequest(attempt.id) : undefined;
    if (recovery && !originalBudgetRequest) throw Error("team_budget_resume_evidence_missing");
    const gate = new TeamPreToolGate(() => { assertExecutionContext(); return authority; }, store, p.workspace.assertWriteOwnership);
    const imageSelf: TeamImageSelfDispatcherOptions | undefined = selfPolicy ? { policy: selfPolicy, journal: store,
      authGeneration: authority.authGeneration, projectId: String(input.run.project_id), workspaceId: store.registration.workspaceId,
      workspaceEpoch: store.registration.workspaceEpoch, planVersion: Number(source.run_version), workerEpoch: Number(source.worker_epoch) } : undefined;
    const taskFiles:TeamTaskFileDispatcherOptions|undefined=filePolicy?{policy:filePolicy,journal:store.taskFileJournal(),authGeneration:authority.authGeneration,
      projectId:String(input.run.project_id),workspaceId:store.registration.workspaceId,workspaceEpoch:store.registration.workspaceEpoch,
      planVersion:Number(source.run_version),workerEpoch:Number(source.worker_epoch)}:undefined;
    const toolHandlers = new TeamOwnedTools(p.binding.physical.canonicalRoot, () => authority, () => runtime, abort.signal,p.nodeExecutable,p.workerExecutable,
      operation => { assertAuthority(); gate.assertAuthorized(operation); },
      { physical: p.binding.physical, proofDirectory: join(p.accountHome, "image-tool-proofs"), assertReplyBudget: (callId, result) => history.assertImageReplyBudget(callId, result.contentItems), verificationPolicy, pixelPolicy, compositionPolicy, candidatePolicy, capturePolicy, decompositionPolicy, commandTestPolicy,
        ...(imageSelf ? { imageSelf: { options: imageSelf, grant } } : {}),...(taskFiles?{taskFiles:{options:taskFiles,grant}}:{}) });
    const tools = verifiedTools.filter(tool => authority.allowedTools.includes(tool.logicalName!))
      .map(tool => tool.logicalName === "verify_image_assets" && imageSelf ? teamOwnedVerificationTool(true, Boolean(verificationPolicy)) : tool);
    const dispatcher = new TeamOwnedToolDispatcher({ grant, transport: p.transport, journal: store,
      ...(commandTestPolicy ? { commandTest: { policy: commandTestPolicy, target: p.commandTestTarget!, journal: store.commandTestJournal(),
        physical: p.binding.physical, scratchParent: join(p.accountHome, "command-test-scratch") } } : {}),
      visualStarts: store.visualOperationStartJournal(), signal: abort.signal,
      toolAliases: Object.fromEntries(tools.map(tool => [tool.name, tool.logicalName!])), assertOwnerScope: () => {
        if (delivery?.ordinary) throw Error("team_completed_response_delivery_only");
        if(delivered&&(!deliveredActivated||!deliveredSendStarted))throw Error("team_delivered_rejection_activation_required");
        if (delivery && (!deliveryActivated || !deliveryTaken)) throw Error("team_completed_response_activation_required");
        if (unsent && !unsentActivated) throw Error("team_not_forwarded_activation_required");
        if (formatCorrectionActive) throw Error("team_role_format_correction_tools_denied");
        p.assertScope(); p.workspace.assertWriteOwnership(); },
      gate, operation: (call,key) => toolHandlers.operation(call,key), execute: (call, execution, admission) => toolHandlers.execute(call, execution, admission), ...(imageSelf ? { imageSelf } : {}),...(taskFiles?{taskFiles}:{}) });
    let resolveTurn!: () => void, rejectTurn!: (reason: unknown) => void;
    const nextTerminal = () => { const promise=new Promise<void>((resolve,reject) => { resolveTurn=resolve; rejectTurn=reject; }); void promise.catch(()=>{}); return promise; };
    let completed = nextTerminal();
    const externalAbort = () => { const reason = lifetime?.signal.reason ?? input.signal.reason; authority.frozen = true; abort.abort(reason);
      if (lifetime) runtime.close(); else if (threadId) void runtime.interrupt(threadId).catch(()=>{});
      rejectTurn(reason ?? new Error("team_role_observer_detached")); };
    // The CLI's SQLite home must also fit Windows path limits, even when the
    // process cwd accepts an extended-length path. Keep the complete identity
    // in the journal and a full, case-safe SHA256 in this new attempt's path.
    // Recovery uses its recorded rollout paths; existing homes are not moved.
    const roleHome = teamOwnedRoleHome(p.accountHome, grant.run_id, grant.task_id, attempt.threadGeneration);
    runtime = new OwnedTeamAppServer({ executable: p.executable, accountHome: roleHome, cwd: p.binding.physical.canonicalRoot,
      assertOwnerScope: p.assertScope, historyJournal: store, toolDispatcher: dispatcher,
      provider: { grant, tools, history, assertAuthority, allowTools: () => !formatCorrectionActive && !delivery?.ordinary,
        ...(delivered?{
          onLocalRejection:fact=>{if(deliveredPreparationStarted)attempts.recordDeliveredRejectionLocalRejection(attempt.id,runtime.runtimeInstanceId,fact);},
          prepareHistory:(nativeRaw:readonly string[],key:string)=>{
            if(deliveredActivated)return history.prepare(nativeRaw,key);
            if(deliveredPreview||key!==attempt.deliveredRejectionResume!.requestKey)throw Error("team_delivered_rejection_history_unverified");
            deliveredPreview=history.previewDeliveredRejection(nativeRaw,delivered.completedResponse.step_id,key);return deliveredPreview.inputRaw;
          },
          beforeForward:async(body:string,signal:AbortSignal)=>{
            if(deliveredActivated)return;assertAuthority();input.signal.throwIfAborted();signal.throwIfAborted();
            const turnId=runtime.currentTurnId(threadId!);if(!turnId||!deliveredPreview||!resumeTurnStartedAt)throw Error("team_delivered_rejection_turn_unverified");
            runtime.exportHistory(threadId!);
            attempts.prepareDeliveredRejectionProjection(attempt.id,{runtimeInstanceId:runtime.runtimeInstanceId,nativeThreadId:threadId!,nativeTurnId:turnId},
              deliveredPreview,body,runtime.verifiedFingerprintId(),resumeTurnStartedAt,Date.now());
            const intent=attempts.read(attempt.id)!.deliveredRejectionResume!;
            const response=await typedTeamClient(p.transport)("grant_issue",Buffer.from(JSON.stringify({task_id:grant.task_id,client_instance_id:grant.client_instance_id,grant_token:grant.grant_token,
              role_completed_response_recovery:{...delivered.request,phase:"activate",activation_nonce:grant.transport_recovery!.activation_nonce,
                resume_turn_id:turnId,resume_proposal_digest:intent.proposal!.digest,resume_input_digest:intent.proposal!.inputDigest,resume_request_key:intent.requestKey,
                new_client_canonical_digest:intent.proposal!.clientCanonicalDigest}})),{runId:grant.run_id},AbortSignal.any([signal,abort.signal,input.signal]));
            assertAuthority();input.signal.throwIfAborted();signal.throwIfAborted();
            const payload=decodeTeamControlJSON(response),active=payload.data as Record<string,unknown>;
            if(response.status!==200||payload.success!==true||!active||active.token!==grant.grant_token)throw Error("team_delivered_rejection_activation_denied");
            const{token:_secret,...snapshot}=active;attempts.activateDeliveredRejectionResume(attempt.id,deliveredPreview,snapshot);
            grant.transport_recovery=verifyTeamDeliveredRejectionGrant(snapshot,attempts.read(attempt.id)!,"active");deliveredActivated=true;history.adoptBudgetRecovery(deliveredPreview);
          },
        }:{}),
        ...(delivery ? {
          ...(delivery.retainedUnreserved?{retainedRequest:(prepared:string,key:string)=>{
            if(unreservedForwarded)return prepared;
            if(key!==delivery.retainedUnreserved!.requestKey)throw Error("team_completed_response_active_resume_unverified");
            return bindRetainedSuccessorRequest(delivery.retainedUnreserved!.payloadRaw,prepared);
          }}:{}),
          onLocalRejection: fact => { if (deliveryPreparationStarted) attempts.recordCompletedResponseLocalRejection(attempt.id, runtime.runtimeInstanceId, fact, delivery.completedResponse); },
          prepareHistory: (nativeRaw: readonly string[], key: string) => {
            if(delivery.retainedUnreserved&&!unreservedForwarded){
              if(key!==delivery.retainedUnreserved.requestKey||unreservedPreview)throw Error("team_completed_response_active_resume_unverified");
              unreservedPreview=history.previewUnreservedSuccessor(nativeRaw,key);return unreservedPreview.inputRaw;
            }
            if (deliveryActivated) { if (delivery.ordinary) throw Error("team_completed_response_delivery_only"); return history.prepare(nativeRaw, key); }
            if (deliveryPreview || key !== delivery.completedResponse.request_key) throw Error("team_completed_response_history_unverified");
            deliveryPreview = delivery.ordinary || delivery.reconciled ? history.previewReconciledResponseDelivery(nativeRaw, key, delivery.completedResponse.step_id)
              : history.previewResponseDelivery(nativeRaw, key, delivery.completedResponse.step_id); return deliveryPreview.inputRaw;
          },
          beforeForward: async (body: string, signal: AbortSignal) => {
            if(delivery.retainedUnreserved&&!unreservedForwarded){
              assertAuthority();signal.throwIfAborted();input.signal.throwIfAborted();
              const turnId=runtime.currentTurnId(threadId!);
              if(!turnId||!unreservedPreview||!resumeTurnStartedAt)throw Error("team_completed_response_turn_unverified");
              runtime.exportHistory(threadId!);
              attempts.prepareCompletedToolsUnreservedRequest(attempt.id,delivery.completedResponse,unreservedPreview,body,turnId,resumeTurnStartedAt);
              history.adoptBudgetRecovery(unreservedPreview);unreservedForwarded=true;return;
            }
            if (deliveryActivated) return;
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const turnId = runtime.currentTurnId(threadId!);
            if (!turnId || !deliveryPreview || !resumeTurnStartedAt) throw Error("team_completed_response_turn_unverified");
            runtime.exportHistory(threadId!);
            attempts.prepareCompletedResponseProjection(attempt.id, { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: threadId!, nativeTurnId: turnId },
              deliveryPreview, body, runtime.verifiedFingerprintId(), resumeTurnStartedAt, Date.now(), delivery.completedResponse);
            const intent = teamCompletedResponseDelivery(attempts.read(attempt.id)!, delivery.completedResponse)!;
            const response = await typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
              task_id: grant.task_id, client_instance_id: grant.client_instance_id, grant_token: grant.grant_token,
              role_completed_response_recovery: { ...delivery.request, phase: "activate", activation_nonce: grant.transport_recovery!.activation_nonce,
                delivery_turn_id: turnId, delivery_proposal_digest: intent.proposal!.digest, delivery_input_digest: intent.proposal!.inputDigest },
            })), { runId: grant.run_id }, AbortSignal.any([signal, abort.signal, input.signal]));
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const payload = decodeTeamControlJSON(response), active = payload.data as Record<string, unknown>;
            if (response.status !== 200 || payload.success !== true || !active || active.token !== grant.grant_token) throw Error("team_completed_response_activation_denied");
            const { token: _secret, ...snapshot } = active;
            attempts.activateCompletedResponseDelivery(attempt.id, deliveryPreview, snapshot);
            grant.transport_recovery = verifyTeamCompletedResponseGrant(snapshot, attempts.read(attempt.id)!, "active");
            deliveryActivated = true; history.adoptResponseDelivery(deliveryPreview);
          },
          recoverResponse: async (_body: string, signal: AbortSignal) => {
            if (deliveryTaken) { if (delivery.ordinary) throw Error("team_completed_response_delivery_only"); return undefined; }
            assertAuthority(); signal.throwIfAborted();
            if (!deliveryActivated) throw Error("team_completed_response_activation_required");
            const turnId = runtime.currentTurnId(threadId!); if (!turnId) throw Error("team_completed_response_turn_unverified");
            const raw = attempts.takeCompletedResponseDelivery(attempt.id, { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: threadId!, nativeTurnId: turnId });
            deliveryTaken = true;
            return new Response(raw, { headers: { "Content-Type": "text/event-stream", "X-AiOpenTool-Team-Step-Id": delivery.completedResponse.step_id } });
          },
        } : {}),
        ...(unsent ? {
          onLocalRejection: fact => { if (unsentPreparationStarted)
            attempts.recordNotForwardedLocalRejection(attempt.id, runtime.runtimeInstanceId, fact); },
          prepareHistory: (nativeRaw: readonly string[], key: string) => {
            if (unsentActivated) return history.prepare(nativeRaw, key);
            if (unsentPreview) throw Error("team_not_forwarded_reconciliation_required");
            unsentPreview = unsent.activeResume ? history.previewUnreservedRecovery(nativeRaw,key)
              : attempt.notForwardedResume!.receipt.schema === TEAM_VERIFIED_FAILURE_RECEIPT
                ? history.previewVerifiedFailure(nativeRaw, attempt.notForwardedResume!.originalRequestKey, String(attempt.notForwardedResume!.receipt.step_id), key)
                : history.previewBudgetRecovery(nativeRaw, attempt.notForwardedResume!.originalRequestKey, key); return unsentPreview.inputRaw;
          },
          beforeForward: async (body: string, signal: AbortSignal) => {
            if (unsentActivated) return;
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const turnId = runtime.currentTurnId(threadId!);
            if (!turnId || !unsentPreview || !resumeTurnStartedAt) throw Error("team_not_forwarded_turn_unverified");
            runtime.exportHistory(threadId!);
            attempts.prepareNotForwardedProjection(attempt.id, { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: threadId!, nativeTurnId: turnId },
              unsentPreview, body, runtime.verifiedFingerprintId(), resumeTurnStartedAt, Date.now());
            const response = await typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
              task_id: grant.task_id, client_instance_id: grant.client_instance_id, grant_token: grant.grant_token,
              role_not_forwarded_recovery: { ...unsent.request, phase: "activate", activation_nonce: grant.transport_recovery!.activation_nonce,
                new_client_canonical_digest: teamBudgetRequestCanonicalDigest(body) },
            })), { runId: grant.run_id }, AbortSignal.any([signal, abort.signal, input.signal]));
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const payload = decodeTeamControlJSON(response), active = payload.data as Record<string, unknown>;
            if (response.status !== 200 || payload.success !== true || !active || active.token !== grant.grant_token)
              throw Error("team_not_forwarded_activation_denied");
            const { token: _secret, ...activeSnapshot } = active;
            attempts.activateNotForwardedResume(attempt.id, unsentPreview, activeSnapshot);
            // The model/tool identity now reflects activation. Keep `source`
            // immutable: its fresh prepare observation anchors the same fixed
            // deadline, and activation must not restart that monotonic clock.
            grant.transport_recovery = verifyTeamTransportRecoveryGrant(activeSnapshot, attempts.read(attempt.id)!, attempt.notForwardedResume!, "active");
            bindTeamRoleActivationClock(source, active, response);
            this.activatedBudgetGrants.set(source, active);
            unsentActivated = true; history.adoptBudgetRecovery(unsentPreview);
            const observed = await typedTeamClient(p.transport)("run_get", undefined, { runId: grant.run_id }, AbortSignal.any([signal, abort.signal, input.signal]));
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const observedPayload = decodeTeamControlJSON(observed), observedRun = observedPayload.data as Record<string, unknown>;
            if (observed.status !== 200 || observedPayload.success !== true || !observedRun) throw Error("team_not_forwarded_activation_unconfirmed");
            const ackJournal = store.handoffAckRecoveryJournal(p.workspace.clientInstanceId, p.binding.threadId), checkpoint = ackJournal.get(unsent.ackCommitId);
            if (!checkpoint) throw Error("team_not_forwarded_ack_unconfirmed");
            ackJournal.resumeAfterRoleTransportRecovery(attempts.read(attempt.id)!, checkpoint, observedRun, p.workspace.file);
          },
        } : {}),
        ...(successor ? {
          onLocalRejection: fact => { if (successorStarted) attempts.recordReportSuccessorRejection(attempt.id,runtime.runtimeInstanceId,fact); },
          ...(successor.activeResume ? {retainedRequest:(prepared:string,key:string)=>{
            if(key!==attempt.reportSuccessor!.requestKey)throw Error("team_report_successor_unverified");
            return bindRetainedSuccessorRequest(attempt.reportSuccessor!.proposal!.bodyRaw,prepared);
          }} : {}),
          prepareHistory: (nativeRaw: readonly string[], key: string) => {
            if (successorPreview || successorActivated || key !== attempt.reportSuccessor!.requestKey) throw Error("team_report_successor_exhausted");
            const intent = attempt.reportSuccessor!, receipt = intent.receipt.result as Record<string, unknown>;
            successorPreview = successor.activeResume ? history.previewUnreservedSuccessor(nativeRaw,key)
              : history.previewReportSuccessor(nativeRaw, intent.originalRequestKey, String(receipt.step_id), key);
            return successorPreview.inputRaw;
          },
          beforeForward: async (body: string, signal: AbortSignal) => {
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const turnId = runtime.currentTurnId(threadId!);
            if (!turnId || !successorPreview || !resumeTurnStartedAt || successorActivated) throw Error("team_report_successor_turn_unverified");
            runtime.exportHistory(threadId!);
            const payloadRaw = teamBudgetRequestPayload(body);
            if(successor.activeResume){
              attempts.activateUnreservedReportSuccessorExecution(attempt.id,{runtimeInstanceId:runtime.runtimeInstanceId,nativeThreadId:threadId!,nativeTurnId:turnId},
                successorPreview,payloadRaw,runtime.verifiedFingerprintId(),resumeTurnStartedAt,Date.now());
              successorActivated=true;
              return;
            }
            attempts.prepareReportSuccessorProjection(attempt.id, {runtimeInstanceId:runtime.runtimeInstanceId,nativeThreadId:threadId!,nativeTurnId:turnId},
              successorPreview, payloadRaw, runtime.verifiedFingerprintId(), resumeTurnStartedAt, Date.now());
            const response = await typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({
              task_id:grant.task_id, client_instance_id:grant.client_instance_id, grant_token:grant.grant_token,
              report_correction_successor: {...successor.request, phase:"activate", activation_nonce:grant.report_correction_successor!.activation_nonce,
                new_client_canonical_digest:teamBudgetRequestCanonicalDigest(body), new_client_request:parseTeamJSON(payloadRaw)},
            })), {runId:grant.run_id}, AbortSignal.any([signal,abort.signal,input.signal]));
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const payload = decodeTeamControlJSON(response), active = payload.data as Record<string, unknown>;
            if (response.status !== 200 || payload.success !== true || !active || active.token !== grant.grant_token) throw Error("team_report_successor_activation_denied");
            const {token:_secret,...snapshot} = active;
            attempts.activateReportSuccessor(attempt.id, successorPreview, snapshot);
            grant.report_correction_successor = verifyTeamReportSuccessorGrant(snapshot, attempts.read(attempt.id)!, attempt.reportSuccessor!, "active");
            successorActivated = true; history.adoptBudgetRecovery(successorPreview);
            if (successor.ackCommitId) {
              const observed = await typedTeamClient(p.transport)("run_get", undefined, {runId:grant.run_id}, AbortSignal.any([signal,abort.signal,input.signal]));
              assertAuthority(); signal.throwIfAborted(); input.signal.throwIfAborted();
              const observedPayload = decodeTeamControlJSON(observed), run = observedPayload.data as Record<string, unknown>;
              const journal = store.handoffAckRecoveryJournal(p.workspace.clientInstanceId,p.binding.threadId), checkpoint = journal.get(successor.ackCommitId);
              if (observed.status !== 200 || observedPayload.success !== true || !run || !checkpoint) throw Error("team_report_successor_ack_unconfirmed");
              journal.resumeAfterReportSuccessor(attempts.read(attempt.id)!,checkpoint,run,p.workspace.file);
            }
          },
        } : {}),
        ...(reportCorrection ? {
          onLocalRejection: fact => { if (reportCorrectionStarted) {
            if (boundedReview) attempts.recordReviewCorrectionRejection(attempt.id, runtime.runtimeInstanceId, fact, false, Boolean(acceptedReviewReport));
            else attempts.recordReportCorrectionLocalRejection(attempt.id, runtime.runtimeInstanceId, fact); } },
          prepareHistory: (nativeRaw: readonly string[], key: string) => {
            if (reportPreview || reportCorrectionActivated) throw Error("team_report_correction_exhausted");
            reportPreview = history.previewReportCorrection(nativeRaw, key, correctionPrompt!, boundedReviewIntent ? boundedReviewIntent.previous.terminal : attempt.reportRejections![0].terminal,
              { atMs: resumeTurnStartedAt, observedAtMs: Date.now() }, retainedReportPreparation); return reportPreview.inputRaw;
          },
          beforeForward: async (_body: string, signal: AbortSignal) => {
            assertAuthority(); signal.throwIfAborted(); input.signal.throwIfAborted();
            const turnId = runtime.currentTurnId(threadId!);
            if (!turnId || !reportPreview) throw Error("team_report_correction_turn_unverified");
            runtime.exportHistory(threadId!);
            const currentRuntime = { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: threadId!, nativeTurnId: turnId };
            if (boundedReview) attempts.activateReviewCorrection(attempt.id, currentRuntime, reportPreview, Date.now(), Boolean(acceptedReviewReport));
            else attempts.activateReportCorrection(attempt.id, currentRuntime, reportPreview);
            reportCorrectionActivated = true; history.adoptBudgetRecovery(reportPreview);
          },
        } : {}),
        ...(recovery ? {
          prepareHistory: (nativeRaw: readonly string[], key: string) => {
            if (budgetActivated) return history.prepare(nativeRaw, key);
            if (budgetPreview) throw Error("team_budget_resume_reconciliation_required");
            budgetPreview = history.previewBudgetRecovery(nativeRaw, attempt.budgetWait!.requestKey, key); return budgetPreview.inputRaw;
          },
          beforeForward: async (body: string, signal: AbortSignal) => {
            if (budgetActivated) return;
            assertAuthority(); input.signal.throwIfAborted();
            const turnId = runtime.currentTurnId(threadId!); if (!turnId || !budgetPreview || !resumeTurnStartedAt) throw Error("team_budget_resume_turn_unverified");
            runtime.exportHistory(threadId!); // Reads only this owned thread's actual rollout.
            const request = { decision_key: randomUUID(), rejection_event_id: recovery.rejectionEventId,
              rejected_request_key: attempt.budgetWait!.requestKey, old_client_canonical_digest: originalBudgetRequest!.evidence.clientCanonicalDigest,
              new_recovery_key: budgetPreview.recoveryKey, new_client_canonical_digest: teamBudgetRequestCanonicalDigest(body),
              client_canonical_version: originalBudgetRequest!.evidence.clientCanonicalVersion, target_remaining_model_steps: recovery.targetRemainingModelSteps,
              client_instance_id: p.workspace.clientInstanceId, grant_id: grant.grant_id, run_version: source.run_version, worker_epoch: source.worker_epoch, task_revision: input.task.version };
            attempts.prepareBudgetResume(attempt.id, { runtime: { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: threadId!, nativeTurnId: turnId },
              preview: budgetPreview, bodyRaw: body, request, turnStartedAtMs: resumeTurnStartedAt, observedAtMs: Date.now(), fingerprintId: runtime.verifiedFingerprintId() });
            const response = await typedTeamClient(p.transport)("task_budget_recover", Buffer.from(JSON.stringify(request)), { runId: grant.run_id, taskId: grant.task_id }, AbortSignal.any([signal, abort.signal, input.signal]));
            assertAuthority(); input.signal.throwIfAborted(); signal.throwIfAborted();
            const payload = decodeTeamControlJSON(response), receipt = payload.data as Record<string, unknown>;
            if (response.status !== 200 || payload.success !== true || !receipt || receipt.state !== "ready" || receipt.authorization !== "one_request") {
              budgetRejected = true; throw new TeamRoleBudgetWaitSaved();
            }
            if (JSON.stringify(receipt).includes(grant.grant_token)) throw Error("team_response_contains_credential");
            attempts.activateBudgetResume(attempt.id, budgetPreview, JSON.stringify(receipt));
            budgetActivated = true; history.adoptBudgetRecovery(budgetPreview);
          },
        } : {}),
        nextStepIdempotencyKey: () => { if ((reportCorrection || successor) && modelRequests) throw Error("team_report_correction_exhausted");
          if (delivery?.ordinary && modelRequests) throw Error("team_completed_response_delivery_only");
          modelRequests++; if(delivery?.retainedUnreserved&&modelRequests===1)return delivery.retainedUnreserved.requestKey; return boundedReviewIntent ? boundedReviewIntent.requestKey : successor ? attempt.reportSuccessor!.requestKey : delivered&&modelRequests===1?attempt.deliveredRejectionResume!.requestKey:delivery && !delivery.activeResume && modelRequests === 1 ? delivery.completedResponse.request_key : unsent && modelRequests === 1 ? attempt.notForwardedResume!.requestKey : randomUUID(); },
        forward: (body, signal) => { if (budgetRejected) throw new TeamRoleBudgetWaitSaved();
          if (boundedReview) {
            const turnId = runtime.currentTurnId(threadId!);
            if (!reportCorrectionActivated || !turnId) throw Error("team_review_correction_activation_required");
            attempts.recordReviewCorrectionSendIntent(attempt.id, {runtimeInstanceId:runtime.runtimeInstanceId,nativeThreadId:threadId!,nativeTurnId:turnId}, body, Date.now(), Boolean(acceptedReviewReport));
          }
          if (successor) {
            if (!successorActivated) throw Error("team_report_successor_activation_required");
            const turnId = runtime.currentTurnId(threadId!); if (!turnId) throw Error("team_report_successor_turn_unverified");
            if(successor.activeResume)attempts.recordUnreservedReportSuccessorSendIntent(attempt.id,{runtimeInstanceId:runtime.runtimeInstanceId,nativeThreadId:threadId!,nativeTurnId:turnId},body);
            else attempts.recordReportSuccessorSendIntent(attempt.id, {runtimeInstanceId:runtime.runtimeInstanceId,nativeThreadId:threadId!,nativeTurnId:turnId}, body);
          }
          if(delivered){if(!deliveredActivated)throw Error("team_delivered_rejection_activation_required");
            if(!deliveredSendStarted){const turnId=runtime.currentTurnId(threadId!);if(!turnId)throw Error("team_delivered_rejection_turn_unverified");
              attempts.recordDeliveredRejectionSendIntent(attempt.id,{runtimeInstanceId:runtime.runtimeInstanceId,nativeThreadId:threadId!,nativeTurnId:turnId},body);deliveredSendStarted=true;}}
          if (delivery?.ordinary) throw Error("team_completed_response_delivery_only");
          if (delivery && (!deliveryActivated || !deliveryTaken)) throw Error("team_completed_response_activation_required");
          if (unsent && !unsentActivated) throw Error("team_not_forwarded_activation_required"); return p.forward(body, signal); },
        onResponseObservation:(observation,sentRequestBodyRaw)=>{assertAuthority();if(observation.body.includes(grant.grant_token))throw new Error("team_response_contains_credential");
          if (delivery?.ordinary || delivery?.reconciled && observation.requestKey === delivery.completedResponse.request_key) attempts.recordOrdinaryCompletedResponseObservation(attempt.id, observation);
          else if (successor?.activeResume || unsent?.activeResume || delivery?.retainedUnreserved&&observation.requestKey===delivery.retainedUnreserved.requestKey) store.recordModelTransportForLease(history.id,observation.requestKey,grant.grant_id,observation);
          else store.recordModelTransport(history.id,observation.requestKey,observation);
          if (attempts.recordBudgetWait(attempt.id, history.id, observation)) { budgetRejected = true; attempts.recordBudgetRequest(attempt.id, sentRequestBodyRaw); }},
        onCompletedResponse: (stepId, responseRaw) => { assertAuthority(); if (responseRaw.includes(grant.grant_token)) throw new Error("team_response_contains_credential");
          store.recordModelResponse(grant.run_id, grant.task_id, stepId, responseRaw); lastStep = stepId; lastResponseRaw = responseRaw; lastResponse = parseTeamJSON(responseRaw) as Record<string, unknown>; },
      }, onRPCRejection: fact => { if (successorStarted) attempts.recordReportSuccessorRejection(attempt.id,runtime.runtimeInstanceId,fact,true);
        else if (reportCorrectionStarted) {
          if (boundedReview) attempts.recordReviewCorrectionRejection(attempt.id, runtime.runtimeInstanceId, fact, true, Boolean(acceptedReviewReport));
          else attempts.recordReportCorrectionRPCRejection(attempt.id, runtime.runtimeInstanceId, fact);
        }
      }, onFailure:(code,diagnostic)=>{const error=new Error(code);
        if(diagnostic)error.stack+="\nTeam tool rejection phase="+diagnostic.phase+" reason="+diagnostic.reason;
        rejectTurn(error);}, onNotification: (method, params) => {
        if (cleanupStarted) return;
        if (method === "turn/completed" && params.threadId === threadId) {
          const turn=params.turn as Record<string,unknown>; if (turn.status === "completed") { completedTurnId = String(turn.id); resolveTurn(); } else rejectTurn(new Error("team_role_turn_" + String(turn.status)));
        }
      } });
    let renewTimer: ReturnType<typeof setInterval> | undefined, renewing: Promise<void> | undefined;
    const renew = async () => {
      try {
        assertAuthority(); const response = await typedTeamClient(p.transport)("grant_issue", Buffer.from(JSON.stringify({ renew_grant_id: grant.grant_id, grant_token: grant.grant_token, client_instance_id: grant.client_instance_id })), { runId: grant.run_id }, abort.signal);
        // Preserve ordinary renewal semantics, but never install a late reply after cleanup/revocation.
        abort.signal.throwIfAborted(); p.assertScope(); p.workspace.assertWriteOwnership(); assertExecutionContext();
        if (cleanupStarted) throw Error("team_role_cleanup_started");
        const value = decodeTeamControlJSON(response), renewed = value.data as Record<string, unknown>;
        if (response.status !== 200 || value.success !== true || !renewed) throw new Error("team_grant_renewal_denied");
        bindTeamRoleLifetimeClock(renewed, response);
        if (canonicalJSON(teamRoleLifetime(renewed.execution_lifetime) ?? null) !== canonicalJSON(grant.execution_lifetime ?? null)) throw Error("team_grant_renewal_changed");
        lifetime?.renew(renewed);
        for (const key of ["grant_id","run_id","task_id","client_instance_id","model","reasoning_effort","workspace_id","workspace_epoch","capabilities_digest","worker_epoch","run_version","bundle_digest"] as const) if (renewed[key] !== source[key]) throw new Error("team_grant_renewal_changed");
        if (canonicalJSON(teamGrantPermissionList(renewed.allowed_tools)) !== canonicalJSON(source.allowed_tools) || canonicalJSON(teamGrantPermissionList(renewed.write_paths)) !== canonicalJSON(source.write_paths) || renewed.token !== source.token) throw new Error("team_grant_renewal_changed");
        if (canonicalJSON(teamVisualExecution(renewed.visual_execution) ?? null) !== canonicalJSON(grant.visual_execution ?? null)) throw new Error("team_grant_renewal_changed");
        authority.expiresAtMs = Number(renewed.expires_at) * 1000; assertAuthority();
        grants.protect(grantBinding, { token: grant.grant_token, expiresAtMs: authority.expiresAtMs });
      } catch (error) { authority.frozen = true; abort.abort(error); rejectTurn(error);
        if (!cleanupStarted && threadId) void runtime.interrupt(threadId).catch(()=>{}); }
    };
    if (grant.execution_lifetime || grant.report_correction || grant.transport_recovery) {
      lifetime = new TeamRoleDeadline(source, input.signal);
      // A grant can expire while its bundle is fetched. No process intent or
      // resource hold exists yet, so do not wait for an impossible child exit.
      try { lifetime.check(); } catch (error) { lifetime.dispose(); throw error; }
    }
    const executionSignal = lifetime?.signal ?? input.signal;
    executionSignal.addEventListener("abort", externalAbort, { once: true });
    let nativePending: Promise<unknown> | undefined;
    const nativeWait = async <T>(work: Promise<T>): Promise<T> => {
      nativePending = work; try { return lifetime ? await lifetime.wait(work) : await work; }
      finally { if (!executionSignal.aborted) nativePending = undefined; }
    };
    const cleanupOwner = p.workspace.retainCleanup?.();
    const assertCleanupOwner = () => { if (cleanupOwner) cleanupOwner.assertCurrent(); else { p.assertScope(); p.workspace.assertWriteOwnership(); } };
    let resourcesJoined = false, cleanupRecorded = false;
    const releaseJoined = () => { if (resourcesJoined && cleanupRecorded) cleanupOwner?.release(); };
    try {
      executionSignal.throwIfAborted(); assertAuthority();
      if (successor) {
        if(successor.activeResume)attempts.startUnreservedReportSuccessorExecution(attempt.id,runtime.runtimeInstanceId,{reference,binding:grantBinding,grantSnapshot});
        else attempts.startReportSuccessorPreparation(attempt.id, runtime.runtimeInstanceId, {reference,binding:grantBinding,grantSnapshot});
        successorStarted = true;
      }
      else if(delivered){attempts.startDeliveredRejectionPreparation(attempt.id,runtime.runtimeInstanceId,{reference,binding:grantBinding,grantSnapshot},Date.now(),delivered.preparedPredecessor);deliveredPreparationStarted=true;}
      else if (delivery) { if(delivery.activeResume)attempts.startActiveCompletedResponseResume(attempt.id,delivery.completedResponse,runtime.runtimeInstanceId,Date.now(),delivery.activeResumePermit?{reference,binding:grantBinding,grantSnapshot}:undefined);else attempts.startCompletedResponsePreparation(attempt.id, runtime.runtimeInstanceId, { reference, binding: grantBinding, grantSnapshot }); deliveryPreparationStarted = true; }
      else if (unsent) { attempts.startNotForwardedPreparation(attempt.id, runtime.runtimeInstanceId, { reference, binding: grantBinding, grantSnapshot }, Date.now(), unsent.resumePreparedGrantId); unsentPreparationStarted = true; }
      else if (reportCorrection) {
        if (boundedReview) attempts.startReviewCorrection(attempt.id, runtime.runtimeInstanceId, { reference, binding: grantBinding, grantSnapshot }, Date.now(), Boolean(acceptedReviewReport));
        else attempts.startReportCorrection(attempt.id, runtime.runtimeInstanceId, Date.now(), { reference, binding: grantBinding, grantSnapshot });
        reportCorrectionStarted = true;
      }
      else if (!recovery) attempts.startIntent(attempt.id, runtime.runtimeInstanceId);
      else { attempts.startBudgetResumePreparation(attempt.id, runtime.runtimeInstanceId); budgetPreparationStarted = true; }
      await nativeWait(runtime.start()); assertAuthority();
      if (resuming) { threadId = attempt.runtime!.nativeThreadId; await nativeWait(runtime.resume(threadId)); }
      else { threadId = await nativeWait(runtime.createRoleThread(input.bundle,"[]")); assertAuthority(); history.bindNativeThread(threadId); }
      if (reportCorrection && attempt.reportCorrection) {
        const receipt = await nativeWait(runtime.reconcileUnsentReportPreparation(threadId, attempt.reportRejections![0].terminal.nativeTurnId, correctionPrompt!));
        attempts.recordReportPreparationRollback(attempt.id, receipt);
        retainedReportPreparation = receipt.retainedInput;
      }
      if (!reportCorrection && !unsent && !delivery && !delivered && !successor && !budgetTransport) renewTimer=setInterval(()=>{if(!renewing) renewing=renew().finally(()=>{renewing=undefined});},30_000);
      for(let turn=0;turn<100;turn++){
        if(turn){history.beginNextNativeTurn();completed=nextTerminal();lastStep=undefined;lastResponse=undefined;lastResponseRaw=undefined;completedTurnId=undefined;}
        assertAuthority(); resumeTurnStartedAt = Date.now(); nativeTurnId = (recovery || unsent || delivery || delivered || successor || retainedReportPreparation) && turn === 0 ? await nativeWait(runtime.startBudgetResumeTurn(threadId)) : await nativeWait(runtime.startTurn(threadId,correctionPrompt ?? (turn===0
          ? teamRoleInitialTaskPrompt(input.bundle)
          : "The server stored your previous review decision. A review accepts or rejects an assigned input; it does not complete your own task. Continue any remaining assigned review targets, then carry out the remaining work in your original frozen role bundle using only its granted tools and paths. Keep the same task and grant; do not change the bundle, run version, or worker epoch. Return your own full RoleResult only when your task's acceptance criteria are satisfied. For a review-only task with no remaining work, return the required RoleResult now. The final assistant message must be only the JSON object, without prose or Markdown fences. RoleResult is your model output, not a file to locate or read; do not probe an invented result-file path. Do not invent another final-project reviewer.")));
        assertAuthority(); if ((!recovery || budgetActivated) && (!reportCorrection || reportCorrectionActivated) && (!unsent || unsentActivated) && (!delivery || deliveryActivated) && (!delivered||deliveredActivated) && (!successor || successorActivated)) attempts.markRunning(attempt.id, { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: threadId, nativeTurnId });
        await (lifetime ? lifetime.wait(completed) : completed); assertAuthority();
        if (!lastStep || !lastResponse || !lastResponseRaw || completedTurnId !== nativeTurnId) throw new Error("team_role_complete_model_step_missing");
        const historyRaw = history.markNativeTerminal();
        completeHistory = historyRaw;
        const output = (lastResponse as Record<string,unknown>).output; if (!Array.isArray(output)) throw new Error("team_role_result_missing");
        const texts = output.filter(item => item?.type === "message" && item.role === "assistant").flatMap(item => Array.isArray(item.content) ? item.content.filter((part:Record<string,unknown>)=>part.type==="output_text").map((part:Record<string,unknown>)=>String(part.text)) : []);
        const resultRaw = extractTeamRoleReportJSON(texts.join("")), result = parseTeamJSON(resultRaw);
        const review=typeof (result as Record<string,unknown>).submission_id==="string" && typeof (result as Record<string,unknown>).decision==="string";
        const terminal = { runtimeInstanceId: runtime.runtimeInstanceId, nativeThreadId: threadId, nativeTurnId,
          modelStepId: lastStep, responseRaw: lastResponseRaw, historyRaw, resultRaw };
        if ((reviewCorrection || reviewSuccessor) && !review) throw Error("team_review_correction_result_required");
        if (resultFormat && !reviewCorrection && !reviewSuccessor && (!review || formatCorrectionActive)) {
          const issues = resultFormat.check(result);
          if (issues.length) {
            if (reportCorrection || successor) throw Error("team_report_correction_format_invalid");
            const frozenRemaining = input.bundle.remaining_model_steps;
            const remainingModelSteps = Number.isSafeInteger(frozenRemaining) && Number(frozenRemaining) >= 0
              ? Math.max(0, Number(frozenRemaining) - modelRequests) : 0;
            const correctionAllowed = !recovery && !unsent && !delivery && !formatCorrectionActive && remainingModelSteps > 0;
            const admitted = attempts.recordFormatRejected(attempt.id, { ...terminal, schemaDigest: resultFormat.digest,
              issues, correctionAllowed, modelRequests, remainingModelSteps });
            if (!admitted) throw Error("team_role_result_format_invalid");
            formatCorrectionActive = true;
            correctionPrompt = resultFormat.correctionPrompt(issues);
            continue;
          }
        }
        if ((reportCorrection && !reviewCorrection || successor && !reviewSuccessor) && review) throw Error("team_report_correction_review_denied");
        if(!review){ attempts.recordTerminal(attempt.id, terminal); finalRoleTerminal = true;
          return {historyRaw,modelStepId:lastStep,result,review:false,attemptId:attempt.id}; }
        await nativeWait(submitTeamOwnedReview({ attempts, attemptId: attempt.id, terminal, transport: p.transport,
          signal: abort.signal, assertScope: assertAuthority }));
        // Delivery of a recovered review is progress, not completion of this role's own task.
        if (delivery?.ordinary || reviewCorrection || reviewSuccessor) return {historyRaw,modelStepId:lastStep,result,review:true,submitted:true,attemptId:attempt.id};
        const observation=await nativeWait(typedTeamClient(p.transport)("run_get",undefined,{runId:grant.run_id},abort.signal)),payload=decodeTeamControlJSON(observation),run=payload.data as Record<string,unknown>;
        if(observation.status!==200||payload.success!==true||!run||run.id!==grant.run_id||!Array.isArray(run.tasks))throw new Error("team_review_observation_invalid");
        const task=run.tasks.find(item=>item?.id===grant.task_id);
        if(task?.state==="awaiting_client_commit")return {historyRaw,modelStepId:lastStep,result,review:true,submitted:true};
        if(run.state!=="running"||task?.state!=="running")return {historyRaw,modelStepId:lastStep,result,review:true,submitted:true};
      }
      throw new Error("team_role_step_budget_exhausted");
    } catch (error) {
      executionFailed = true;
      if (budgetRejected && !executionSignal.aborted && authority.expiresAtMs > Date.now()) throw new TeamRoleBudgetWaitSaved();
      throw error;
    } finally {
      const executionHadFailed = executionFailed;
      cleanupStarted = true; authority.frozen = true;
      if(renewTimer)clearInterval(renewTimer); executionSignal.removeEventListener("abort", externalAbort); lifetime?.dispose(); abort.abort();
      try {
        const cleanup = await stopTeamRoleResources({ runtimeInstanceId: runtime.runtimeInstanceId,
          renewal: nativePending ? Promise.allSettled([nativePending, ...(renewing ? [renewing] : [])]) : renewing, stopBrokers: () => toolHandlers.stopNativeFileBrokers(),
          stopRuntime: () => runtime.stop(), joinRuntime: () => runtime.joinStopped(), closeRuntime: () => runtime.close(),
          onJoined: () => { resourcesJoined = true; releaseJoined(); } });
        assertCleanupOwner();
        if (successor && !successorActivated && !successor.activeResume) { if (successorStarted) attempts.recordReportSuccessorPreparationCleanup(attempt.id, cleanup); }
        else if(delivered&&!deliveredActivated){if(deliveredPreparationStarted)attempts.recordDeliveredRejectionPreparationCleanup(attempt.id,cleanup);}
        else if (delivery && !deliveryActivated) { if (deliveryPreparationStarted) attempts.recordCompletedResponsePreparationCleanup(attempt.id, cleanup, delivery.completedResponse); }
        else if (unsent && !unsentActivated) { if (unsentPreparationStarted) attempts.recordNotForwardedPreparationCleanup(attempt.id, cleanup); }
        else if (reportCorrection && !reportCorrectionActivated) { if (reportCorrectionStarted) {
          if (boundedReview) attempts.recordReviewCorrectionPreparationCleanup(attempt.id, cleanup, Boolean(acceptedReviewReport));
          else attempts.recordReportCorrectionPreparationCleanup(attempt.id, cleanup);
        } }
        else if (recovery && !budgetActivated) { if (budgetPreparationStarted) attempts.recordBudgetPreparationCleanup(attempt.id, cleanup); }
        else attempts.recordCleanup(attempt.id, cleanup);
        // Revocation does not prevent writing original cleanup facts, but it forbids staging a new completed result.
        let executionOwnerCurrent = true;
        try { p.assertScope(); p.workspace.assertWriteOwnership(); } catch { executionOwnerCurrent = false; executionFailed = true; }
        const stopped = cleanup.runtimeExit, original = attempts.read(attempt.id)!;
        if (executionOwnerCurrent && threadId && stopped && original.runtime && (!recovery || budgetActivated) && (!reportCorrection || reportCorrectionActivated) && (!unsent || unsentActivated) && (!delivery || deliveryActivated)&&(!delivered||deliveredActivated) && (!successor || successorActivated)) attempts.recordRuntimeStopped(attempt.id, { ...stopped, nativeThreadId: threadId });
        if (!executionFailed && cleanup.state === "complete" && threadId && stopped) {
          if (finalRoleTerminal) attempts.stageResult(attempt.id);
          if (completeHistory) store.savePublicRunHistory(grant.run_id, p.binding.threadId, completeHistory);
        } else if (!executionHadFailed) throw Error(executionOwnerCurrent ? "team_role_cleanup_unknown" : "team_role_cleanup_owner_revoked");
      } catch (error) { executionFailed = true; throw error; }
      finally {
        try { assertCleanupOwner();
          if (executionFailed && !["complete", "report-acked"].includes(attempts.read(attempt.id)!.state)) attempts.markUnknown(attempt.id);
        } finally { cleanupRecorded = true; releaseJoined(); }
      }
    }
  }
}

function canonicalWriteRoots(root: string, values: unknown): string[] {
  if(!Array.isArray(values))throw new Error("team_grant_paths_invalid");
  return values.map(value=>{
    if(typeof value!=="string"||!value||isAbsolute(value)||value.includes("\\")||value.includes(":"))throw new Error("team_grant_paths_invalid");
    const path=resolve(root,value);let ancestor=path;while(!existsSync(ancestor)){const next=dirname(ancestor);if(next===ancestor)throw new Error("team_grant_paths_invalid");ancestor=next;}
    const canonical=resolve(realpathSync.native(ancestor),relative(ancestor,path)),suffix=relative(root,canonical);
    if(isAbsolute(suffix)||suffix===".."||suffix.startsWith("..\\")||suffix.startsWith("../")||/^\.aiopentool(?:[\\/]|$)/i.test(suffix))throw new Error("team_grant_paths_invalid");return canonical;
  });
}
export function appendOriginalOutputs(historyRaw: string, responses: readonly string[]): string {
  const history=parseRawTeamHistory(historyRaw), known=new Set(history.rawItems.map(item=>teamBytesDigest(canonicalJSON(parseTeamJSON(item)))));
  const append:string[]=[];
  for(const response of responses)parseTeamJSON(response,(path,raw)=>{if(path.length===2&&path[0]==="output"){
    const digest=teamBytesDigest(canonicalJSON(parseTeamJSON(raw)));if(!known.has(digest)){known.add(digest);append.push(raw);}
  }});
  const result=historyRaw.trimEnd().slice(0,-1)+(append.length?(history.items.length?",":"")+append.join(","):"")+"]";
  parseRawTeamHistory(result);return result;
}

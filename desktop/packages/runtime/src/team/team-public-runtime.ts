import type { TeamEvaluationInput } from "./team-evaluation-start";
import { teamVisualCompositionCapabilities } from "./team-native-visual-composition";
import { teamRuntimeCaptureCapabilities } from "./team-native-runtime-capture";
import { TEAM_ROLE_LIFETIME_SCHEMA } from "./team-role-lifetime";
import { teamRuntimeCandidateCapabilities } from "./team-native-runtime-candidate";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { TeamVisualDesignBrowser } from "./team-visual-design-browser";
import { nativeTeamVisualGalleryInspector } from "./team-visual-design-gallery";
import { TeamPublicWorkspaceRegistry, type PublicTeamWorkspace, type TeamUnstartedRunFence, type TeamOriginalHandoffAckObservation } from "./team-public-workspace";
import { TeamPublicRunSession, type TeamPublicRunSessionOptions } from "./team-public-run-session";
import { TeamProjectRoleResidents } from "./team-project-role-residents";
import { TEAM_FLOW_CHECK_LANE } from "./team-flow-runtime";
import type { TeamPublicRunSourceSeed } from "./team-context-store";
import { typedTeamClient } from "./team-control-client";
import { TeamHandoffAckResponseError, untilStopped } from "./team-handoff-ack-recovery";
import { readSystemPauseIngressMarker } from "./team-system-pause-ingress-marker";
import { readCompletedSourceIDsRecovery, type TeamCompletedSourceIDsCandidate } from "./team-completed-source-ids-recovery";
import { TeamOwnedRoleExecutor } from "./team-owned-role-executor";
import { assertTeamOwnedRoleHomeCapacity } from "./team-owned-role-home";
import { WindowsNativeTeamHandoffFile } from "./team-native-handoff-file";
import { teamOwnedToolsForWorker } from "./team-owned-tools";
import { teamImageSelfCapabilitiesForWorker } from "./team-image-self-capability";
import { teamTaskFileCapabilities } from "./team-task-file-capability";
import { teamVisualPixelCapabilities } from "./team-native-visual-pixels";
import { WINDOWS_TEAM_SCHEMA_FINGERPRINT } from "./codex-team-agent-adapter";
import { teamExecutionContextGuard } from "./team-execution-context-guard";
import { certifyPreparedTeamRuntime, prepareTeamRuntimeNativeEvidence, teamDocumentRegistryCapabilities } from "./team-runtime-capabilities";
import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier, TEAM_HISTORY_BYTE_BUDGET } from "./team-context-protocol";
import type { TeamPublicBindingRegistry, PublicTeamBinding } from "./team-public-binding";
import { readPublicTeamHistory, type PublicTeamSideContext } from "./team-public-context";
import { committedTeamSideHistory, freezeTeamTurnHistory, validateCommittedTeamSideHistory, type CommittedTeamSideHistory } from "./team-side-context-history";
import type { PublicTeamTurnInput, PreparedPublicTeamTurn, AnyPreparedPublicTeamTurn } from "./public-team-turn-adapter";
import type { TeamOwnerScopeSnapshot } from "./team-owner-scope";
import { TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL, type TeamControlTransport } from "./team-control-protocol";
import type { TeamReadResponse } from "./team-read-protocol";
import type { TeamOpenDatabase } from "./team-workspace-lock";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import { TeamNativeHistoryApplier, type TeamNativeHistoryApplyPort } from "./team-native-history-apply";
import { freezeTeamDirectReturnHistory } from "./team-direct-return-history";
import { submitTeamDirectReturnContext } from "./team-direct-return-context";
import { TeamDirectModeBoundaryHostAdapter } from "./team-direct-mode-boundary-host-adapter";
import { TeamSessionBridgeClient } from "./team-session-bridge-client";
import type { TeamImageArtifactFilePort } from "./team-image-role-executor";
import { WindowsNativeTeamImageArtifactFile } from "./team-native-image-artifact-file";
import { teamContextPaths } from "./team-workspace-lock";
import { TeamVisualCandidateProducer } from "./team-visual-candidate-producer";
import type { VisualRegistrationIssue } from "./team-visual-candidate-journal";
import { TeamNativeImageTools } from "./team-native-image-tools";
import { appliedTeamRunBudget } from "./team-applied-budget";
import {initialTeamPlan,type TeamInitialPlanResume} from "./team-initial-plan-resume";
import { prepareTeamCommandRuntimeRegistration, type TeamCommandRuntimeApprovedSource } from "./team-command-runtime-registration";
import { teamCommandRuntimeExecutionTarget, type TeamCommandRuntimeExecutionTarget } from "./team-command-runtime-provider";
import { prepareTeamCommandTestCapability, type TeamCommandTestCapability } from "./team-command-test-capability";

export interface TeamServerBudget { maxModelSteps: number; maxCostQuota: number; policyVersion?: string; roleLifetime?: boolean }

/** Existing work keeps the budget originally sent, including an absent policy
 * version. Discovery defaults never refill or replace an accepted run. */
export function originalTeamRunBudget(source: TeamPublicRunSourceSeed): TeamServerBudget {
  if (!source.runId || !source.initialContext || !source.startBodyRaw) throw Error("team_original_resume_source_incomplete");
  const start = parseTeamJSON(source.startBodyRaw) as Record<string, unknown>;
  const envelope = parseTeamJSON(source.initialContext.rawBody) as Record<string, unknown>;
  const capabilities = envelope.tools_capabilities as Record<string, unknown>;
  if (start.client_turn_id !== source.identity.clientTurnId || start.idempotency_key !== source.identity.clientTurnId
    || start.model !== "team:" + source.identity.teamId || start.context_receipt_id !== source.initialContext.receipt.context_receipt_id
    || canonicalJSON(start.input) !== canonicalJSON(parseTeamJSON(source.inputRaw))
    || !Number.isInteger(start.max_model_steps) || Number(start.max_model_steps) < 1 || Number(start.max_model_steps) > 100
    || !Number.isInteger(start.max_cost_quota) || Number(start.max_cost_quota) < 1 || Number(start.max_cost_quota) > 2147483647
    || start.budget_policy_version !== undefined && typeof start.budget_policy_version !== "string") throw Error("team_original_resume_budget_invalid");
  return { maxModelSteps: Number(start.max_model_steps), maxCostQuota: Number(start.max_cost_quota),
    ...(start.budget_policy_version !== undefined ? { policyVersion: start.budget_policy_version as string } : {}),
    ...(canonicalJSON(capabilities?.role_lifetime ?? null) === canonicalJSON({ schema: TEAM_ROLE_LIFETIME_SCHEMA }) ? { roleLifetime: true } : {}) };
}
/** A newer client may support more tools, but resuming a run cannot enlarge
 * its frozen surface. Every previously advertised capability must still work. */
export function originalTeamToolsCapabilities(source:TeamPublicRunSourceSeed,frozen:Record<string,unknown>|undefined,current:Record<string,unknown>):Record<string,unknown> {
  if(!source.initialContext||!frozen)throw Error("team_original_resume_capabilities_missing");
  const original=(parseTeamJSON(source.initialContext.rawBody) as Record<string,unknown>).tools_capabilities;
  if(canonicalJSON(original)!==canonicalJSON(frozen)||!Array.isArray(frozen.tools)||!Array.isArray(current.tools))throw Error("team_original_resume_capabilities_changed");
  for(const [name,value] of Object.entries(frozen)) {
    if(name==="tools") {if((value as unknown[]).some(tool=>!(current.tools as unknown[]).includes(tool)))throw Error("team_original_resume_tool_unavailable");}
    else if(canonicalJSON(value)!==canonicalJSON(current[name]??null))throw Error("team_original_resume_capability_unavailable");
  }
  return structuredClone(frozen);
}
function originalAckRecoveryEnabled(response:TeamReadResponse):boolean {
  if([401,403].includes(response.status))throw new TeamHandoffAckResponseError(response.status,"team_handoff_authorization_rejected");
  if(response.status!==200)throw new TeamHandoffAckResponseError(response.status,"team_handoff_capabilities_unconfirmed");
  const value=parseTeamJSON(response.body) as Record<string,unknown>,data=value.data as Record<string,unknown>;
  const capability=data?.handoff_ack_recovery as Record<string,unknown> | undefined;
  return value.success===true&&capability?.schema===TEAM_HANDOFF_ACK_RECOVERY_PROTOCOL&&capability.enabled===true
    &&Object.keys(capability).sort().join(",")==="enabled,schema";
}
export function parseTeamServerBudget(response: TeamReadResponse): TeamServerBudget {
  const value=parseTeamJSON(response.body) as Record<string,unknown>, data=value.data as Record<string,unknown>, budget=data?.default_budget as Record<string,unknown>;
  const execution=data?.context_execution as Record<string,unknown>;
  // read/v1 remains discovery only. Execution readiness is an independent
  // server projection; a directory flag never authorizes a context run.
  if(response.status!==200||value.success!==true||execution?.protocol!=="team-context/v1"||execution.enabled!==true||budget?.configured!==true||budget.source!=="server_default"
    ||typeof budget.policy_version!=="string"||!/^[a-f0-9]{64}$/.test(budget.policy_version)
    ||!Number.isInteger(budget.max_model_steps)||Number(budget.max_model_steps)<1||Number(budget.max_model_steps)>100
    ||!Number.isInteger(budget.max_cost_quota)||Number(budget.max_cost_quota)<1||Number(budget.max_cost_quota)>2147483647)throw new Error("team_server_budget_unavailable");
  const lifetime = execution.role_lifetime as Record<string, unknown> | undefined;
  if (lifetime !== undefined && (!lifetime || typeof lifetime !== "object" || Array.isArray(lifetime)
    || Object.keys(lifetime).sort().join(",") !== "enabled,schema" || lifetime.schema !== TEAM_ROLE_LIFETIME_SCHEMA || lifetime.enabled !== true)) throw Error("team_role_lifetime_capability_invalid");
  return{maxModelSteps:Number(budget.max_model_steps),maxCostQuota:Number(budget.max_cost_quota),policyVersion:budget.policy_version,
    ...(lifetime ? { roleLifetime: true } : {})};
}
/** Main's assembled team host. This factory never enables the capability gate. */
export interface PublicTeamSideTurnInput {
  ownerScope: TeamOwnerScopeSnapshot; threadId: string; parentRunId: string; messageId: string;
  input: readonly unknown[]; signal: AbortSignal; expectedNativeTurnId?: string;
}
export interface CapturedPublicTeamSideTurn {
  clientTurnId: string; threadId: string; parentRunId: string; nativeTurnId: string;
  messageId: string; inputRaw: string; model: string;
}
interface RuntimeSession {
  binding: PublicTeamBinding; workspace: PublicTeamWorkspace; session: TeamPublicRunSession; side: boolean; runId?: string;
}
interface SideQueue { accountScope: string; threadId: string; waiting: Array<{ grant(): void; cancel(reason: unknown): void }> }
export interface PublicTeamDirectReturnInput {
  ownerScope: TeamOwnerScopeSnapshot; physical: PhysicalWorkspace; threadId: string; targetModel: string; signal: AbortSignal;
  createNativePort(workspace: PublicTeamWorkspace): TeamNativeHistoryApplyPort;
}
export class TeamPublicRuntime {
  private readonly residentActors = new TeamProjectRoleResidents();
  readRegisteredProjectForWorkspace(input: { ownerScope: TeamOwnerScopeSnapshot; physical: PhysicalWorkspace }): { projectId: string; workspaceId: string; workspaceEpoch: string; projectKey: string } | undefined {
    this.ports.assertScope(input.ownerScope);
    return this.registry(input.ownerScope).registeredProjectForWorkspace(input.physical);
  }
  async bindRegisteredProject(input: { ownerScope: TeamOwnerScopeSnapshot; physical: PhysicalWorkspace;
    threadId?: string; teamId: string; projectId: string; signal: AbortSignal; assertCurrent(): void }): Promise<string> {
    const assertCurrent = () => { input.signal.throwIfAborted(); input.assertCurrent(); this.ports.assertScope(input.ownerScope);
      if (input.threadId && this.primary(input.ownerScope, input.threadId)) throw Error("team_primary_turn_active"); };
    assertCurrent();
    return this.registry(input.ownerScope).bindRegisteredProject({ ...input, transport: this.ports.transport(), assertCurrent });
  }
  private registries=new Map<string,TeamPublicWorkspaceRegistry>();
  private sessions=new Map<string,RuntimeSession>();
  private sideQueues=new Map<string,SideQueue>();
  private pendingSideTurns=new Set<string>();
  constructor(private readonly ports:{ bindings:TeamPublicBindingRegistry;localAppData:string;openDatabase:TeamOpenDatabase;
    workerExecutable():string;ownedExecutable():string;nodeExecutable():string;transport():TeamControlTransport;
    readCapabilities(signal:AbortSignal):Promise<TeamReadResponse>;assertScope(scope:TeamOwnerScopeSnapshot):void;
    authGeneration?(scope:TeamOwnerScopeSnapshot):string;
    commandRuntimeSource?(input:{ownerScope:TeamOwnerScopeSnapshot;workerExecutable:string;nodeExecutable:string;
      signal:AbortSignal;assertCurrent():void}):Promise<TeamCommandRuntimeApprovedSource|undefined>;
    createWorkspaceRegistry?(scope:TeamOwnerScopeSnapshot):TeamPublicWorkspaceRegistry;
    /** Trusted host/project configuration; not read from a Responses payload. */
    evaluationForProject?(binding: PublicTeamBinding): TeamEvaluationInput | undefined;
    certifyCapabilities?: boolean;
    roleLifetimeEnabled?: boolean;
    readSideHistory?(scope:TeamOwnerScopeSnapshot,threadId:string,beforeClientTurnId?:string):CommittedTeamSideHistory|undefined;
    onPrimarySessionChanged?(threadId:string):void;
    forward(body:string,signal:AbortSignal):Promise<Response>;
    imageForward?(body:string,signal:AbortSignal,idempotencyKey:string):Promise<Response>;
    createImageFilePort?(workspace:PublicTeamWorkspace,binding:PublicTeamBinding):TeamImageArtifactFilePort }){}
  /** The trusted desktop/mobile host supplies the same native connection port
   * and original send callback. The fence spans the final actual turn/start,
   * not only the preparatory history upload. No matching source means no I/O
   * to TeamControl and no HANDOFF/workspace creation. */
  async withPreparedDirectReturn<T>(input: PublicTeamDirectReturnInput, dispatch: () => Promise<T>): Promise<T> {
    const p = this.ports, scope = input.ownerScope, assertScope = () => { p.assertScope(scope); input.signal.throwIfAborted(); };
    assertScope(); teamIdentifier(input.threadId);
    if (typeof input.targetModel !== "string" || !input.targetModel || input.targetModel !== input.targetModel.trim()
      || input.targetModel.length > 256 || /[\u0000-\u001f\u007f]/.test(input.targetModel) || /^team:/i.test(input.targetModel)) throw new Error("team_return_target_invalid");
    if (this.primary(scope, input.threadId)) throw new Error("team_primary_turn_active");
    const executionId = "return-" + randomUUID();
    const workspace = this.registry(scope).openForDirectReturn(input.physical, input.threadId, executionId, assertScope);
    if (!workspace) { assertScope(); return dispatch(); }
    let reconciled = true, firstError: unknown;
    try {
      const store = workspace.store, r = store.registration, journal = store.directReturns();
      let checkpoint = journal.pending(input.threadId);
      reconciled = !checkpoint;
      if (checkpoint && checkpoint.seed.targetModel !== input.targetModel) throw new Error("team_return_target_pending");
      const check = () => { assertScope(); workspace.assertWriteOwnership(); };
      check(); const port = input.createNativePort(workspace); check(); port.assertOwner();
      return await port.withExclusiveThread(input.threadId, async () => {
        check(); port.assertOwner();
        const sourceScope = { accountScope: scope.accountScope, workspaceId: r.workspaceId, workspaceEpoch: r.workspaceEpoch,
          clientInstanceId: workspace.clientInstanceId, threadId: input.threadId };
        const sources = store.completedPublicRunSources(sourceScope);
        if (!sources.length) throw new Error("team_return_source_changed");
        const sourceDigest = teamBytesDigest(canonicalJSON(sources));
        if (checkpoint) {
          if (checkpoint.seed.sourceDigest !== sourceDigest || canonicalJSON(checkpoint.seed.scope) !== canonicalJSON(sourceScope)
            || canonicalJSON(checkpoint.seed.sourceTurnIds) !== canonicalJSON(sources.map(source => source.identity.clientTurnId))) throw new Error("team_return_source_changed");
        } else {
          const target = await port.readTarget(input.threadId); check(); port.assertOwner();
          if (target.accountScope !== scope.accountScope || target.workspaceId !== r.workspaceId || target.workspaceEpoch !== r.workspaceEpoch
            || target.sessionId !== input.threadId || target.threadId !== input.threadId || target.status !== "idle"
            || target.fingerprintId !== WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId) throw new Error("team_history_native_identity_mismatch");
          const side = p.readSideHistory?.(scope, input.threadId) ?? committedTeamSideHistory(scope.accountScope, input.threadId, 0, []);
          validateCommittedTeamSideHistory(side, scope.accountScope, input.threadId);
          const withSide = freezeTeamTurnHistory(target.historyRaw, side);
          const frozen = freezeTeamDirectReturnHistory({ scope: sourceScope, historyRaw: withSide.historyRaw, sources });
          if (frozen.historyRaw === target.historyRaw) {
            check(); port.assertOwner();
            journal.observeNoop({ version: 1, executionId, scope: sourceScope, sourceDigest, observedHistoryDigest: teamBytesDigest(target.historyRaw) });
            return dispatch();
          }
          checkpoint = journal.freeze({ version: 1, scope: sourceScope, transitionId: executionId, historyImportId: randomUUID(),
            targetModel: input.targetModel, sourceDigest, sourceTurnIds: sources.map(source => source.identity.clientTurnId),
            nativeBaselineRaw: target.historyRaw, historyRaw: frozen.historyRaw });
          reconciled = false;
        }
        const seed = checkpoint.seed, transport = p.transport();
        // Capability negotiation contains awaits too; gate the real send boundary.
        const guarded: TeamControlTransport = { teamContextCapabilities: () => transport.teamContextCapabilities(),
          teamControl(request, signal) { check(); port.assertOwner(); return transport.teamControl(request, signal); } };
        const accepted = await submitTeamDirectReturnContext({ workspace, source: sources[sources.length - 1], transitionId: seed.transitionId,
          historyRaw: seed.historyRaw, transport: guarded, assertScope: check, signal: input.signal });
        check(); port.assertOwner();
        checkpoint = journal.bindBoundary(seed.transitionId, { transitionId: seed.transitionId, historyImportId: seed.historyImportId,
          fromMode: "team", toMode: "direct", teamId: sources[sources.length - 1].identity.teamId, targetModel: seed.targetModel,
          sessionId: input.threadId, sourceThreadId: input.threadId, targetThreadId: input.threadId, clientInstanceId: workspace.clientInstanceId,
          projectId: accepted.receipt.project_id, sourceReceiptId: accepted.receipt.context_receipt_id, sourceDigest: accepted.receipt.digest,
          historyRaw: accepted.historyRaw, targetBaselineDigest: teamBytesDigest(seed.nativeBaselineRaw) });
        const bridge = new TeamSessionBridgeClient({ transport: () => guarded, ownerScope: async () => { check(); return scope; }, assertOwnerScope: check });
        const boundary = new TeamDirectModeBoundaryHostAdapter(store, bridge), boundaryInput = checkpoint.boundary!;
        await boundary.prepare(boundaryInput, input.signal); check(); port.assertOwner();
        // The applier reads first: an unknown prior write may only be confirmed
        // by complete readback. Its durable claim prevents a second injection.
        await boundary.applyNative(boundaryInput, new TeamNativeHistoryApplier(store, port), input.signal);
        check(); port.assertOwner(); journal.commit(seed.transitionId); reconciled = true;
        return dispatch();
      });
    } catch (error) { firstError = error; throw error; }
    finally {
      try { workspace.close(reconciled); }
      catch (cleanup) { if (firstError !== undefined) throw new AggregateError([firstError, cleanup], "team_return_cleanup_failed", { cause: firstError }); throw cleanup; }
    }
  }
  async prepare(input:PublicTeamTurnInput&{ownerScope:TeamOwnerScopeSnapshot}):Promise<AnyPreparedPublicTeamTurn>{
    const p=this.ports,scope=input.ownerScope,assertScope=()=>p.assertScope(scope);
    assertScope();const binding=await p.bindings.resolve(input.request.model,input.headers??{},scope);
    if(p.certifyCapabilities){if(!binding.assertNativeCapability)throw new Error("team_runtime_native_unverified");binding.assertNativeCapability();}
    if(binding.originalRunResume)return this.prepareOriginalRun(input,binding);
    const capabilities=await p.readCapabilities(input.signal),budget=parseTeamServerBudget(capabilities);assertScope();
    if(this.primary(scope,binding.threadId))throw new Error("team_primary_turn_active");
    const registry=this.registry(scope);
    const authGeneration=p.authGeneration?.(scope);
    const assertRecovery=()=>{assertScope();input.signal.throwIfAborted();
      if(authGeneration!==undefined&&p.authGeneration?.(scope)!==authGeneration)throw Error("team_handoff_recovery_authority_expired");};
    await registry.recoverCompletedReports(binding.physical,binding.threadId,p.transport(),assertRecovery,input.signal,binding.clientTurnId,scope.generation,
      authGeneration?{authGeneration,capabilityEnabled:originalAckRecoveryEnabled(capabilities)}:undefined);
    assertScope();
    if (authGeneration) registry.recoverEvaluationStart(binding,authGeneration,assertRecovery);
    const recoveryFence=authGeneration?await registry.recoverUnstartedGrant(binding,authGeneration,p.transport(),()=>{assertScope();
      if(p.authGeneration?.(scope)!==authGeneration)throw Error("team_grant_request_revoked");},input.signal):undefined;
    // Resolve prior durable work first, then reject an unusable local role
    // directory before opening a new session or sending a paid planner request.
    assertTeamOwnedRoleHomeCapacity(join(p.localAppData,"AiOpenTool","team-context",scope.accountScope));
    const workspace=registry.open(binding.physical,binding.clientTurnId,assertScope,false,binding.threadId);
    return this.createSession(binding,workspace,budget,input.signal,undefined,recoveryFence);
  }
  /** Read-only menu discovery: an ambiguous thread is never resolved by age. */
  originalExecutionResumeTarget(input:{ownerScope:TeamOwnerScopeSnapshot;physical:PhysicalWorkspace;threadId:string;runId?:string}):{runId:string;model:string;teamId:string}|undefined {
    const check=()=>this.ports.assertScope(input.ownerScope);check();teamIdentifier(input.threadId);
    if(this.primary(input.ownerScope,input.threadId))throw Error("team_primary_turn_active");
    const source=this.registry(input.ownerScope).originalRunResumeTarget(input.physical,input.threadId,input.runId,check);
    return source?.runId?{runId:source.runId,model:"team:"+source.identity.teamId,teamId:source.identity.teamId}:undefined;
  }
  private async prepareOriginalRun(input:PublicTeamTurnInput&{ownerScope:TeamOwnerScopeSnapshot},consumer:PublicTeamBinding):Promise<AnyPreparedPublicTeamTurn>{
    const p=this.ports,scope=input.ownerScope,registry=this.registry(scope),runId=consumer.originalRunResume!.runId;
    const generation=p.authGeneration?.(scope);
    if(!generation)throw Error("team_grant_request_generation_unavailable");
    const check=()=>{p.assertScope(scope);input.signal.throwIfAborted();consumer.assertNativeCapability?.();
      if(p.authGeneration?.(scope)!==generation)throw Error("team_original_resume_authority_changed");};
    check();if(this.primary(scope,consumer.threadId))throw Error("team_primary_turn_active");
    const source=registry.originalRunResumeTarget(consumer.physical,consumer.threadId,runId,check);
    if(!source||source.identity.teamId!==consumer.model.slice(5))throw Error("team_original_resume_source_missing");
    let budget=originalTeamRunBudget(source);
    // The new consumer may authenticate a fresh connection; only current
    // execution permission can coordinate work, never the ACK-only endpoint.
    const capabilityAbort=new AbortController(),capabilitySignal=AbortSignal.any([input.signal,capabilityAbort.signal]);
    const capabilityTimer=setTimeout(()=>capabilityAbort.abort(Error("team_original_resume_capabilities_timeout")),15000);
    let capabilities:TeamReadResponse;
    try{capabilities=await untilStopped(p.readCapabilities(capabilitySignal),capabilitySignal);}
    finally{clearTimeout(capabilityTimer);}
    check();
    const discovery=parseTeamJSON(capabilities.body) as Record<string,unknown>,data=discovery.data as Record<string,unknown>;
    const execution=data?.context_execution as Record<string,unknown>;
    if(capabilities.status!==200||discovery.success!==true||execution?.protocol!=="team-context/v1"||execution.enabled!==true)
      throw Error("team_original_resume_execution_unavailable");
    const transport=p.transport();
    const guarded:TeamControlTransport={teamContextCapabilities:()=>transport.teamContextCapabilities(),
      teamControl:(request,signal)=>{check();return transport.teamControl(request,signal);}};
    const abort=new AbortController(),bounded=AbortSignal.any([input.signal,abort.signal]);
    const timer=setTimeout(()=>abort.abort(Error("team_original_resume_timeout")),15000);
    let response;
    try { response=await untilStopped(typedTeamClient(guarded)("run_get",undefined,{runId},bounded),bounded); }
    finally {clearTimeout(timer);}
    check();const value=parseTeamJSON(Buffer.from(response.body).toString()) as Record<string,unknown>,run=value.data as Record<string,unknown>;
    if(response.status!==200||value.success!==true||!run||run.id!==runId||run.project_id!==source.projectId
      ||run.session_id!==source.identity.threadId||run.client_instance_id!==source.identity.clientInstanceId
      ||run.workspace_id!==source.identity.workspaceId||run.workspace_epoch!==source.identity.workspaceEpoch
      ||run.parent_run_id||run.workstream_kind==="intake"||!((consumer.originalRunResume?.reportSuccessorReceipt||consumer.originalRunResume?.reviewCorrectionSuccessor) ? ["paused","running"].includes(String(run.state))
        : consumer.originalRunResume?.roleNotForwardedRecovery ? run.state === "paused" : consumer.originalRunResume?.roleCompletedResponseRecovery ? run.state === "running" : ["planning","running","awaiting_client_commit"].includes(String(run.state))))
      throw Error("team_original_resume_run_unconfirmed");
    budget=appliedTeamRunBudget(budget,source,run);
    const ingressPause=consumer.originalRunResume?.systemPauseResume;
    let completedPlanRecovery:TeamCompletedSourceIDsCandidate|undefined;
    if(ingressPause?.completedSourceIDsBindingRaw!==undefined&&(ingressPause.ingressRepairBindingRaw!==undefined||consumer.originalRunResume?.reportCorrectionAttemptId))
      throw Error("team_system_pause_resume_control_invalid");
    if(ingressPause&&(ingressPause.ingressRepairBindingRaw!==undefined||ingressPause.completedSourceIDsBindingRaw!==undefined)){
      const markerAbort=new AbortController(),markerSignal=AbortSignal.any([input.signal,markerAbort.signal]);
      const markerTimer=setTimeout(()=>markerAbort.abort(Error("team_system_pause_ingress_marker_timeout")),15000);
      try{const read=async(cursor:number)=>{
        check();const response=await untilStopped(typedTeamClient(guarded)("run_events",undefined,{runId,afterSequence:String(cursor)},markerSignal),markerSignal);
        const result=parseTeamJSON(Buffer.from(response.body).toString("utf8")) as Record<string,unknown>;
        if(response.status!==200||result.success!==true||!result.data||typeof result.data!=="object")throw Error("team_system_pause_ingress_history_unconfirmed");
        return result.data as Record<string,unknown>;
      };
        if(ingressPause.completedSourceIDsBindingRaw!==undefined)completedPlanRecovery=await readCompletedSourceIDsRecovery(ingressPause,run,read);
        else await readSystemPauseIngressMarker(ingressPause,run,read);
      }finally{clearTimeout(markerTimer);}
      check();
    }
    await registry.recoverCompletedReports(consumer.physical,consumer.threadId,guarded,check,input.signal,source.identity.clientTurnId,undefined,
      {authGeneration:generation,capabilityEnabled:originalAckRecoveryEnabled(capabilities),runId,clientTurnId:source.identity.clientTurnId,onlyOriginalAck:true});
    check();assertTeamOwnedRoleHomeCapacity(join(p.localAppData,"AiOpenTool","team-context",scope.accountScope));
    const reportCorrectionAttemptId=consumer.originalRunResume!.reportCorrectionAttemptId;
    const reviewCorrection=consumer.originalRunResume!.reviewCorrection;
    const reviewCorrectionSuccessor=consumer.originalRunResume!.reviewCorrectionSuccessor;
    const acceptedReviewReport=consumer.originalRunResume!.acceptedReviewReport;
    const roleNotForwardedRecovery=consumer.originalRunResume!.roleNotForwardedRecovery;
    const roleCompletedResponseRecovery=consumer.originalRunResume!.roleCompletedResponseRecovery;
    let initialPlanRecovery:TeamInitialPlanResume|undefined;
    if(!reportCorrectionAttemptId&&!reviewCorrection&&!reviewCorrectionSuccessor&&!acceptedReviewReport&&!roleNotForwardedRecovery&&!roleCompletedResponseRecovery&&!consumer.originalRunResume!.systemPauseResume){
      // A first plan has no previous handoff ACK. This eligibility check is
      // read-only; workspace admission separately checks local journals.
      try{initialTeamPlan(source,run);initialPlanRecovery={run,authGeneration:generation};}catch{/* existing role recovery keeps its own admission */}
    }
    const reopened=registry.openForOriginalRunResume(consumer.physical,{threadId:consumer.threadId,runId,teamId:source.identity.teamId,
      ...(initialPlanRecovery?{initialPlanRecovery}:{}),
      ...(consumer.originalRunResume?.systemPauseResume?{systemPauseResume:{proof:consumer.originalRunResume.systemPauseResume,run}}:{}),
      ...(reportCorrectionAttemptId?{reportCorrectionAttemptId,reportSuccessorReceipt:consumer.originalRunResume!.reportSuccessorReceipt,reportRejection:consumer.originalRunResume!.reportRejection}:{}),
      ...(reviewCorrection?{reviewCorrection}:{}),
      ...(reviewCorrectionSuccessor?{reviewCorrectionSuccessor}:{}),
      ...(acceptedReviewReport?{acceptedReviewReport}:{}),
      ...(roleNotForwardedRecovery?{roleNotForwardedRecovery}:{}),...(roleCompletedResponseRecovery?{roleCompletedResponseRecovery}:{})},check);
    try {
      if(canonicalJSON(reopened.source)!==canonicalJSON(source))throw Error("team_original_resume_source_changed");
      reopened.workspace.store.preparePublicRunConsumer(source.identity,{requestId:consumer.requestId,nativeTurnId:consumer.nativeTurnId,
        clientTurnId:consumer.clientTurnId,inputRaw:canonicalJSON(consumer.input)});
      const binding:PublicTeamBinding=Object.freeze({...consumer,originalRunResume:undefined,clientTurnId:source.identity.clientTurnId,
        nativeTurnId:source.identity.nativeTurnId,input:parseTeamJSON(source.inputRaw) as readonly unknown[]});
      return await this.createSession(binding,reopened.workspace,budget,input.signal,undefined,undefined,check,
        {source,reconcileAfterAck:{commitId:reopened.ackCommitId},consumptionClientTurnId:consumer.clientTurnId,
          ...(run.budget_adjustment?{budgetObservation:run}:{}),
          ...(initialPlanRecovery?{initialPlanRecovery}:{}),
          ...(completedPlanRecovery?{completedPlanRecovery}:{}),
          ...(reviewCorrectionSuccessor?{reviewCorrectionSuccessor}:{}),
          ...(acceptedReviewReport?{acceptedReviewReport}:{}), ...(reviewCorrection?{reviewCorrection}:{}), ...(reportCorrectionAttemptId?{reportCorrectionAttemptId,reportSuccessorReceipt:consumer.originalRunResume!.reportSuccessorReceipt,
            ...(consumer.originalRunResume!.reportCorrectionCompletionBoundary ? {reportCorrectionCompletionBoundary:consumer.originalRunResume!.reportCorrectionCompletionBoundary} : {})}:{}),...(roleNotForwardedRecovery?{roleNotForwardedRecovery}:{}),...(roleCompletedResponseRecovery?{roleCompletedResponseRecovery}:{})});
    } catch(error) {reopened.workspace.close(false);throw error;}
  }
  /** Desktop view entry: deliver only durable tool results, without preparing a turn. */
  async recoverSavedToolResults(input:{ownerScope:TeamOwnerScopeSnapshot;physical:PhysicalWorkspace;threadId:string;
    nativeIdle:boolean;signal:AbortSignal;assertCurrent():void}):Promise<boolean> {
    const p=this.ports,scope=input.ownerScope,generation=p.authGeneration?.(scope);
    const check=()=>{p.assertScope(scope);input.assertCurrent();input.signal.throwIfAborted();
      if(!generation||p.authGeneration?.(scope)!==generation)throw Error("team_handoff_recovery_authority_expired");};
    check();teamIdentifier(input.threadId);
    const registry=this.registry(scope);
    if(!registry.hasRecordedThread(input.physical,input.threadId))return false;
    if(!input.nativeIdle||this.primary(scope,input.threadId))throw Error("team_primary_turn_active");
    await registry.recoverCompletedReports(input.physical,input.threadId,p.transport(),check,input.signal,
      undefined,scope.generation,undefined,true);
    check();return true;
  }
  /** Trusted current-account entry for one original durable ACK. No native
   * turn replay, budget refresh, run_start, role executor or grant recovery. */
  async resumeOriginalHandoffAck(input:{ownerScope:TeamOwnerScopeSnapshot;physical:PhysicalWorkspace;threadId:string;
    runId:string;clientTurnId:string;signal:AbortSignal}):Promise<{acknowledged:number;observations:TeamOriginalHandoffAckObservation[]}> {
    const p=this.ports,scope=input.ownerScope;
    p.assertScope(scope);input.signal.throwIfAborted();
    [input.threadId,input.runId,input.clientTurnId].forEach(teamIdentifier);
    if(this.primary(scope,input.threadId))throw Error("team_primary_turn_active");
    const generation=p.authGeneration?.(scope);
    if(!generation)throw Error("team_grant_request_generation_unavailable");
    const check=()=>{p.assertScope(scope);input.signal.throwIfAborted();
      if(p.authGeneration?.(scope)!==generation)throw Error("team_handoff_recovery_authority_expired");};
    const observations:TeamOriginalHandoffAckObservation[]=[];
    const acknowledged=await this.registry(scope).recoverCompletedReports(input.physical,input.threadId,p.transport(),check,input.signal,
      input.clientTurnId,undefined,{authGeneration:generation,capabilityEnabled:false,runId:input.runId,clientTurnId:input.clientTurnId,
        readCapability:async signal=>{const response=await p.readCapabilities(signal);check();return originalAckRecoveryEnabled(response);},
        onlyOriginalAck:true,observe:value=>observations.push(value)});
    return {acknowledged,observations};
  }
  flowObservations(scope:TeamOwnerScopeSnapshot,threadId:string):Array<{runId?:string;lastError?:string;items:ReturnType<TeamPublicRunSession["flowObservations"]>["items"]}>{
    this.ports.assertScope(scope);teamIdentifier(threadId);
    return [...this.sessions.values()].filter(entry=>!entry.side&&entry.binding.ownerScope===scope&&entry.binding.threadId===threadId)
      .map(entry=>({runId:entry.runId,...entry.session.flowObservations()}));
  }
  hasPrimaryThread(threadId:string):boolean{
    return [...this.sessions.values()].some(entry=>!entry.side&&entry.binding.threadId===threadId);
  }
  /** Optional read hint over existing live state only: no registry open,
   * migration, remote directory, grant, or owner lookup is initiated. */
  visualReviewAvailable(threadId: string): boolean {
    for (const entry of this.sessions.values()) {
      if (entry.side || entry.binding.threadId !== threadId || !entry.runId) continue;
      try {
        this.ports.assertScope(entry.binding.ownerScope); entry.binding.assertNativeCapability?.();
        entry.workspace.assertWriteOwnership(); entry.session.sideSource(entry.runId);
        return true;
      } catch { /* Stale owner/native/workspace is not an available review. */ }
    }
    return false;
  }
  primaryIdentity(scope:TeamOwnerScopeSnapshot,threadId:string):{parentRunId:string;nativeTurnId:string;model:string}|undefined{
    this.ports.assertScope(scope);const parent=this.primary(scope,threadId);
    if(!parent?.runId)return undefined;
    parent.session.sideSource(parent.runId);
    return{parentRunId:parent.runId,nativeTurnId:parent.binding.nativeTurnId,model:parent.binding.model};
  }
  /** Fresh owner + account registry; no old run, grant, workspace migration or
   * gallery is needed to read/revoke a historical mobile decision. */
  mobileVisualDecisionContext(scope: TeamOwnerScopeSnapshot, projectId: string, signal: AbortSignal) {
    const assertCurrent = () => { this.ports.assertScope(scope); signal.throwIfAborted(); };
    assertCurrent();
    return { journal: this.registry(scope).mobileVisualDecisionJournal(projectId), transport: this.ports.transport(), signal, assertCurrent };
  }
  /** Host menu capture. Only the real current primary owns this display
   * session; historical candidates retain their independent source identity. */
  visualCandidateIssues(scope: TeamOwnerScopeSnapshot, threadId: string): VisualRegistrationIssue[] {
    this.ports.assertScope(scope);
    const parent = this.primary(scope, threadId);
    if (!parent?.runId) return [];
    parent.workspace.assertWriteOwnership();
    parent.binding.assertNativeCapability?.();
    return parent.session.visualCandidateIssues();
  }
  visualDesignBrowser(scope: TeamOwnerScopeSnapshot, threadId: string, signal: AbortSignal): TeamVisualDesignBrowser {
    this.ports.assertScope(scope); signal.throwIfAborted();
    const parent = this.primary(scope, threadId), runId = parent?.runId;
    if (!parent || !runId) throw new Error("team_visual_current_run_unavailable");
    const source = parent.session.sideSource(runId), registration = parent.workspace.store.registration;
    const display = Object.freeze({ runId, projectId: source.projectId, teamId: parent.binding.model.slice(5), threadId,
      workspaceId: registration.workspaceId, workspaceEpoch: registration.workspaceEpoch, clientInstanceId: parent.workspace.clientInstanceId });
    const assertCurrent = () => {
      this.ports.assertScope(scope); signal.throwIfAborted();
      if (this.primary(scope, threadId) !== parent || parent.runId !== runId) throw new Error("team_visual_current_run_changed");
      parent.workspace.assertWriteOwnership(); parent.binding.assertNativeCapability?.();
      if (parent.session.sideSource(runId).projectId !== source.projectId) throw new Error("team_visual_project_changed");
    };
    assertCurrent();
    return new TeamVisualDesignBrowser({ display, owner: scope, physical: parent.binding.physical, transport: this.ports.transport(), signal, assertCurrent,
      decisions: () => { assertCurrent(); return { clientTurnId: parent.binding.clientTurnId, journal: parent.workspace.store.visualDecisionJournal(source.projectId) }; },
      inspect: nativeTeamVisualGalleryInspector(this.ports.workerExecutable(), parent.binding.physical,
        join(teamContextPaths(this.ports.localAppData, scope.accountScope, registration.workspaceId).workspaceRoot, "visual-proofs")) });
  }
  /** Persist the accepted source and full input before any execution/FIFO wait. */
  captureSideTurn(input:PublicTeamSideTurnInput&{expectedNativeTurnId:string}):CapturedPublicTeamSideTurn{
    const p=this.ports,scope=input.ownerScope,assertScope=()=>p.assertScope(scope);
    assertScope();teamIdentifier(input.threadId);teamIdentifier(input.messageId);
    if(!/^[a-f0-9]{32}$/.test(input.parentRunId)||!Array.isArray(input.input))throw new Error("team_side_turn_invalid");
    const inputRaw=canonicalJSON(input.input);
    if(Buffer.byteLength(inputRaw)>TEAM_HISTORY_BYTE_BUDGET)throw new Error("team_history_too_large");
    if(input.signal.aborted)throw input.signal.reason??new Error("team_side_turn_aborted");
    const parent=this.primary(scope,input.threadId);
    if(!parent||parent.runId!==input.parentRunId)throw new Error("team_side_parent_unavailable");
    if(parent.binding.nativeTurnId!==input.expectedNativeTurnId)throw new Error("team_side_native_turn_mismatch");
    const source=parent.session.sideSource(input.parentRunId);
    parent.workspace.assertWriteOwnership();
    const clientTurnId=teamBytesDigest(canonicalJSON(["team-workstream/v1",scope.accountScope,input.threadId,input.parentRunId,input.messageId]));
    const frozen=parent.workspace.store.rememberPublicSideTurn(clientTurnId,inputRaw,source.sourceContextRaw,source.historyRaw);
    return{clientTurnId,threadId:input.threadId,parentRunId:input.parentRunId,nativeTurnId:parent.binding.nativeTurnId,
      messageId:input.messageId,inputRaw:frozen.inputRaw,model:parent.binding.model};
  }
  /** Called by an authenticated host observation, never by fields in a model
   * HTTP request. The parent supplies all workspace/model/context identity. */
  async prepareSideTurn(input:PublicTeamSideTurnInput):Promise<PreparedPublicTeamTurn>{
    const p=this.ports,scope=input.ownerScope,assertScope=()=>p.assertScope(scope);
    const identity=this.primaryIdentity(scope,input.threadId);
    if(!identity)throw new Error("team_side_parent_unavailable");
    const captured=this.captureSideTurn({...input,expectedNativeTurnId:input.expectedNativeTurnId??identity.nativeTurnId});
    const clientTurnId=captured.clientTurnId,parent=this.primary(scope,input.threadId)!;
    const source=parent.session.sideSource(input.parentRunId),frozen=parent.workspace.store.publicSideTurn(clientTurnId)!;
    const binding:PublicTeamBinding=Object.freeze({...parent.binding,requestId:input.messageId,clientTurnId,input:parseTeamJSON(frozen.inputRaw) as readonly unknown[]});
    if(this.pendingSideTurns.has(clientTurnId)||this.sessions.has(this.sessionKey(binding)))throw new Error("team_public_turn_active");
    const side:PublicTeamSideContext={...frozen,parentRunId:input.parentRunId,projectId:source.projectId,branchId:"side-"+clientTurnId};
    this.pendingSideTurns.add(clientTurnId);
    let release:(()=>void)|undefined;
    try{
      release=await this.acquireSideQueue(canonicalJSON([scope.accountScope,input.threadId,input.parentRunId]),scope.accountScope,input.threadId,input.signal);
      assertScope();
      if(input.signal.aborted)throw input.signal.reason??new Error("team_side_turn_aborted");
      if(this.primary(scope,input.threadId)!==parent)throw new Error("team_side_parent_unavailable");
      parent.session.sideSource(input.parentRunId);
      const budget=parseTeamServerBudget(await p.readCapabilities(input.signal));assertScope();
      if(input.signal.aborted)throw input.signal.reason??new Error("team_side_turn_aborted");
      if(this.primary(scope,input.threadId)!==parent)throw new Error("team_side_parent_unavailable");
      parent.session.sideSource(input.parentRunId);
      const workspace=this.registry(scope).share(binding.physical,parent.binding.clientTurnId,binding.clientTurnId,assertScope);
      const prepared=await this.createSession(binding,workspace,budget,input.signal,side,undefined,()=>{
        if(this.primary(scope,input.threadId)!==parent)throw new Error("team_side_parent_unavailable");
        parent.session.sideSource(input.parentRunId);
      }),close=prepared.close;
      let closed:Promise<void>|undefined;
      prepared.close=()=>closed??=(async()=>{try{await close?.();}finally{this.pendingSideTurns.delete(clientTurnId);release!();}})();
      return prepared;
    }catch(error){this.pendingSideTurns.delete(clientTurnId);release?.();throw error;}
  }
  primaryRunId(scope:TeamOwnerScopeSnapshot,threadId:string):string|undefined{
    return this.primaryIdentity(scope,threadId)?.parentRunId;
  }
  private primary(scope:TeamOwnerScopeSnapshot,threadId:string):RuntimeSession|undefined{
    return [...this.sessions.values()].find(entry=>!entry.side&&entry.binding.ownerScope.accountScope===scope.accountScope&&entry.binding.threadId===threadId);
  }
  private sessionKey(binding:PublicTeamBinding):string{return canonicalJSON([binding.ownerScope.accountScope,binding.threadId,binding.clientTurnId]);}
  private acquireSideQueue(key:string,accountScope:string,threadId:string,signal:AbortSignal):Promise<()=>void>{
    if(signal.aborted)return Promise.reject(signal.reason??new Error("team_side_turn_aborted"));
    const existing=this.sideQueues.get(key);
    const queue=existing??{accountScope,threadId,waiting:[]};
    const release=()=>{
      let released=false;
      return()=>{if(released)return;released=true;const next=queue.waiting.shift();if(next)next.grant();else if(this.sideQueues.get(key)===queue)this.sideQueues.delete(key);};
    };
    if(!existing){this.sideQueues.set(key,queue);return Promise.resolve(release());}
    return new Promise((resolve,reject)=>{
      const waiter={grant:()=>{signal.removeEventListener("abort",aborted);resolve(release());},cancel:(reason:unknown)=>{
        const index=queue.waiting.indexOf(waiter);if(index>=0)queue.waiting.splice(index,1);
        signal.removeEventListener("abort",aborted);reject(reason);
      }};
      const aborted=()=>waiter.cancel(signal.reason??new Error("team_side_turn_aborted"));
      queue.waiting.push(waiter);signal.addEventListener("abort",aborted,{once:true});
      if(signal.aborted)aborted();
    });
  }
  private registry(scope:TeamOwnerScopeSnapshot):TeamPublicWorkspaceRegistry{
    const p=this.ports;
    let registry=this.registries.get(scope.accountScope);
    if(!registry){registry=p.createWorkspaceRegistry?.(scope)??new TeamPublicWorkspaceRegistry({localAppData:p.localAppData,accountScope:scope.accountScope,openDatabase:p.openDatabase,
      captureRecovery:{worker:()=>p.workerExecutable(),proofDirectory:join(p.localAppData,"AiOpenTool","team-context",scope.accountScope,"image-tool-proofs")},
      createFile:(registration,assertOwnership)=>new WindowsNativeTeamHandoffFile(p.workerExecutable(),p.localAppData,scope.accountScope,registration.workspaceId,registration.physical,assertOwnership),
      createHandoffRecoveryFile:registration=>{
        const file=new WindowsNativeTeamHandoffFile(p.workerExecutable(),p.localAppData,scope.accountScope,registration.workspaceId,registration.physical,()=>{throw Error("team_handoff_recovery_read_only");});
        return{read:()=>file.read(),inspectCommit:(id:string)=>file.inspectCommit(id)};
      },
      createImageRecoveryFile:registration=>new WindowsNativeTeamImageArtifactFile(p.workerExecutable(),registration.physical,
        join(teamContextPaths(p.localAppData,scope.accountScope,registration.workspaceId).workspaceRoot,"image-proofs"))});this.registries.set(scope.accountScope,registry);}
    return registry;
  }
  private createSession(binding:PublicTeamBinding,workspace:PublicTeamWorkspace,budget:TeamServerBudget,signal:AbortSignal,side?:PublicTeamSideContext,recoveryFence?:TeamUnstartedRunFence,assertParent?:()=>void):Promise<PreparedPublicTeamTurn>;
  private createSession(binding:PublicTeamBinding,workspace:PublicTeamWorkspace,budget:TeamServerBudget,signal:AbortSignal,side:undefined,recoveryFence:undefined,assertParent:()=>void,acceptedRun:NonNullable<TeamPublicRunSessionOptions["acceptedRun"]>):Promise<AnyPreparedPublicTeamTurn>;
  private async createSession(binding:PublicTeamBinding,workspace:PublicTeamWorkspace,budget:TeamServerBudget,signal:AbortSignal,side?:PublicTeamSideContext,recoveryFence?:TeamUnstartedRunFence,assertParent?:()=>void,
    acceptedRun?:TeamPublicRunSessionOptions["acceptedRun"]):Promise<AnyPreparedPublicTeamTurn>{
    const p=this.ports,scope=binding.ownerScope,assertScope=()=>p.assertScope(scope);
    try{
      assertScope();assertParent?.();workspace.assertWriteOwnership();
      const before=side?binding.clientTurnId:undefined;
      const frozen=acceptedRun?{historyRaw:acceptedRun.source.initialHistoryRaw}:workspace.store.freezePublicTurnHistory(binding.clientTurnId,binding.threadId,before,()=>{
        const snapshot=p.readSideHistory?.(scope,binding.threadId,before)??committedTeamSideHistory(scope.accountScope,binding.threadId,0,[],before);
        validateCommittedTeamSideHistory(snapshot,scope.accountScope,binding.threadId,before);
        return freezeTeamTurnHistory(side?.historyRaw??readPublicTeamHistory(binding),snapshot);
      });
      assertScope();
      if(side)side={...side,historyRaw:frozen.historyRaw};
      const transport=p.transport();
      const workerExecutable=p.workerExecutable();
      const nodeExecutable=p.nodeExecutable(),branchId=side?.branchId??"native";
      const generation=p.authGeneration?.(scope)??String(scope.generation);
      const check=()=>{signal.throwIfAborted();assertScope();assertParent?.();workspace.assertWriteOwnership();
        if((p.authGeneration?.(scope)??String(scope.generation))!==generation)throw Error("team_command_runtime_authorization_changed");};
      // Register before the first context body can be frozen. No provider or no
      // approved measured tuple durably fixes this turn's command surface off.
      // Keep the actual measured source that produced (or revalidated) this
      // receipt. A typed tuple alone cannot select an executable for the role.
      let commandSource:TeamCommandRuntimeApprovedSource|undefined;
      const commandBinding=()=>{const r=workspace.store.registration;return {accountScope:scope.accountScope,
        authGeneration:p.authGeneration?.(scope)??String(scope.generation),physicalId:binding.physical.physicalId,clientTurnId:binding.clientTurnId,
        scope:{team_id:binding.model.slice(5),client_instance_id:workspace.clientInstanceId,workspace_id:r.workspaceId,
           workspace_epoch:r.workspaceEpoch,project_key:r.projectKey,session_id:binding.threadId,branch_id:branchId}};};
      const commandJournal=workspace.store.commandRuntimeRegistration(commandBinding());
      const frozenCapabilities=workspace.store.publicTurnToolsCapabilities(workspace.clientInstanceId,binding.model.slice(5),binding.threadId,branchId,binding.clientTurnId);
      const commandRegistration=await prepareTeamCommandRuntimeRegistration({journal:commandJournal,
        transport,signal,assertCurrent:check,now:Date.now,
        contextAlreadyFrozen:frozenCapabilities!==undefined,
        source:p.commandRuntimeSource?async boundedSignal=>{
          const source=await p.commandRuntimeSource!({ownerScope:scope,workerExecutable,nodeExecutable,signal:boundedSignal,assertCurrent:check});
          boundedSignal.throwIfAborted();check();commandSource=source;return source;
        }:undefined});
      check();
      let commandTestTarget:TeamCommandRuntimeExecutionTarget|undefined;
      if(commandSource&&commandRegistration){
        try{commandTestTarget=teamCommandRuntimeExecutionTarget(commandSource,commandRegistration);}
        catch{check();} // An unmeasured/unavailable optional target cannot enable commands.
      }
      let commandTestCapability:TeamCommandTestCapability|undefined;
      const frozenCommand=Array.isArray(frozenCapabilities?.tools)&&frozenCapabilities.tools.includes("command_test_v1");
      if(commandTestTarget&&(!frozenCapabilities||frozenCommand))commandTestCapability=prepareTeamCommandTestCapability({target:commandTestTarget,journal:commandJournal,currentBinding:commandBinding,assertCurrent:check});
      if(frozenCommand&&(!commandTestCapability||canonicalJSON(frozenCapabilities!.command_test)!==canonicalJSON(commandTestCapability.descriptor)))throw Error("team_command_test_recovery_required");
      const tools=teamOwnedToolsForWorker(workerExecutable,commandTestCapability);
      commandTestCapability?.assertCurrent();
      const ownedExecutable=p.ownedExecutable();
      const nativeEvidence=p.certifyCapabilities?prepareTeamRuntimeNativeEvidence(binding,workspace,ownedExecutable):undefined;
      const currentToolsCapabilities={protocol:"team-context/v1",tools:tools.map(tool=>tool.logicalName),runtime_fingerprint:WINDOWS_TEAM_SCHEMA_FINGERPRINT.fingerprintId,
        ...(!side && p.authGeneration?.(scope) ? { flow_check_lane: TEAM_FLOW_CHECK_LANE } : {}),
        ...(p.roleLifetimeEnabled === true && budget.roleLifetime === true ? { role_lifetime: { schema: TEAM_ROLE_LIFETIME_SCHEMA } } : {}),
        pre_tool_gate:"dynamic-dispatch/v1",sandbox:"windows-unelevated/v1",history_mode:"full",...teamImageSelfCapabilitiesForWorker(workerExecutable,tools),...teamTaskFileCapabilities(tools),
        ...teamDocumentRegistryCapabilities(nativeEvidence,tools,workerExecutable),...teamVisualPixelCapabilities(tools),...teamVisualCompositionCapabilities(tools),...teamRuntimeCandidateCapabilities(tools),...teamRuntimeCaptureCapabilities(tools),
        ...(commandTestCapability?{command_test:commandTestCapability.descriptor}:{})};
      const toolsCapabilities=acceptedRun?originalTeamToolsCapabilities(acceptedRun.source,frozenCapabilities,currentToolsCapabilities):currentToolsCapabilities;
      const executor=new TeamOwnedRoleExecutor({executable:ownedExecutable,nodeExecutable,workerExecutable,accountHome:join(p.localAppData,"AiOpenTool","team-context",scope.accountScope),workspace,binding,transport,
        capabilitiesDigest:teamBytesDigest(canonicalJSON(toolsCapabilities)),assertScope,forward:p.forward,commandTestTarget,commandTestCapability,
        executionContextGuard:bundle=>teamExecutionContextGuard({store:workspace.store,bundle,clientInstanceId:workspace.clientInstanceId,teamId:binding.model.slice(5),sessionId:binding.threadId,assertScope}),
        imageForward:p.imageForward,imageFiles:p.createImageFilePort?.(workspace,binding)});
      let visualCandidates:TeamVisualCandidateProducer|undefined;
      if(!side&&"visual_design_candidate_registration" in toolsCapabilities){
        const generation=p.authGeneration?.(scope);if(!generation)throw Error("team_grant_request_generation_unavailable");
        const native=new TeamNativeImageTools(workerExecutable,binding.physical,join(teamContextPaths(p.localAppData,scope.accountScope,workspace.store.registration.workspaceId).workspaceRoot,"visual-candidate-proofs"));
        visualCandidates=new TeamVisualCandidateProducer({store:workspace.store,owner:scope,teamId:binding.model.slice(5),sessionId:binding.threadId,
          clientInstanceId:workspace.clientInstanceId,...workspace.store.visualCandidateRegistration(generation,workspace.clientInstanceId,binding.threadId),transport,
          assertCurrent:()=>{assertScope();workspace.assertWriteOwnership();if(p.authGeneration?.(scope)!==generation)throw Error("team_visual_registration_owner_changed");},
          inspect:(image,signal,check)=>native.execute("inspect_image",{path:image.path,expected_sha256:image.sha256},teamBytesDigest(randomUUID()),[],signal,check,()=>{})});
      }
      const session=new TeamPublicRunSession({binding,workspace,transport,toolsCapabilities,budget,residentActors:this.residentActors,
        evaluation: !side && !acceptedRun ? p.evaluationForProject?.(binding) : undefined,assertScope:acceptedRun?()=>{assertScope();assertParent?.();}:assertScope,roleExecutor:executor,side,recoveryFence,initialHistoryRaw:frozen.historyRaw,acceptedRun,
        visualCandidates,flowForward:p.forward,
        authGeneration:()=>{const generation=p.authGeneration?.(scope);if(!generation)throw Error("team_grant_request_generation_unavailable");return generation;}});
      commandTestCapability?.assertCurrent();
      const prepared=acceptedRun?session.prepareAcceptedRun():session.prepare(),close=prepared.close,accepted=prepared.runAccepted,key=this.sessionKey(binding);
      const entry:RuntimeSession={binding,workspace,session,side:!!side};
      this.sessions.set(key,entry);
      const notifyPrimary=()=>{if(!side){try{p.onPrimarySessionChanged?.(binding.threadId);}catch{/* Invalidation cannot roll back a session or authorize work. */}}};
      prepared.runAccepted=value=>{accepted?.(value);entry.runId=String(value.run_id);};
      let closed:Promise<void>|undefined;
      prepared.close=()=>closed??=(async()=>{try{await close?.();}finally{
        if(this.sessions.get(key)===entry){this.sessions.delete(key);notifyPrimary();}}})();
      if(p.certifyCapabilities){try{certifyPreparedTeamRuntime(prepared,{binding,workspace,historyRaw:frozen.historyRaw,ownedExecutable,executor,session,nativeEvidence,originalSource:acceptedRun?.source});}
        catch(error){this.sessions.delete(key);throw error;}}
      notifyPrimary();
      return prepared;
    }catch(error){workspace.close(side!==undefined);throw error;}
  }
  async cancelNativeThread(scope:TeamOwnerScopeSnapshot,threadId:string):Promise<void>{
    this.ports.assertScope(scope);teamIdentifier(threadId);
    const errors:unknown[]=[];
    try{this.registries.get(scope.accountScope)?.suppressHandoffRecovery(threadId);}catch(error){errors.push(error);}
    for(const queue of this.sideQueues.values())if(queue.accountScope===scope.accountScope&&queue.threadId===threadId)for(const waiter of [...queue.waiting])waiter.cancel(new Error("team_stop_requested"));
    const outcomes=await Promise.allSettled([...this.sessions.values()].filter(entry=>entry.binding.ownerScope.accountScope===scope.accountScope&&entry.binding.threadId===threadId).map(entry=>entry.session.cancel()));
    for(const result of outcomes)if(result.status==="rejected")errors.push(result.reason);
    if(errors.length)throw new AggregateError(errors,"team_stop_incomplete");
  }
  freezeAuthorization(authGeneration:string):void{
    const errors:unknown[]=[];
    for(const entry of this.sessions.values())try{entry.session.freezeAuthorization();}catch(error){errors.push(error);}
    for(const registry of this.registries.values())try{registry.freezeAuthorization(authGeneration);}catch(error){errors.push(error);}
    if(errors.length)throw new AggregateError(errors,"team_grant_request_freeze_incomplete");
  }
}

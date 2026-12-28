// Integration excerpts from packages/runtime/src/official-desktop-runtime-binding.ts
// Keep each declaration or statement in its original host scope. Not a standalone module.

// L1 ImportDeclaration
import type { TeamVisualMobileDecisionDirectoryIPC, TeamVisualMobileDecisionDirectoryParams } from "./team/team-visual-mobile-decision-directory";

// L5 ImportDeclaration
import type { TeamNativeSideIngress } from "./team/team-native-side-ingress";

// L6 ImportDeclaration
import type { TeamVisualMobileIPC, TeamVisualMobileMethod, TeamVisualMobileParams } from "./team/team-visual-mobile-ipc";

// L7 ImportDeclaration
import type { TeamVisualMobileDecisionIPC, TeamVisualMobileDecisionMethod, TeamVisualMobileDecisionParams } from "./team/team-visual-mobile-decision-ipc";

// L8 ImportDeclaration
import type { TeamMobileSideHistory } from "./team/team-mobile-side-history";

// L9 ImportDeclaration
import type { TeamVisualSourceIPC, TeamVisualSourceGuard, TeamVisualSourceMethod, TeamVisualSourceParams } from "./team/team-visual-source-ipc";

// L14 ImportDeclaration
import {
  DESKTOP_LOCAL_HOST_ID,
  DESKTOP_RUNTIME_CONTROL_CONTRACT,
  DESKTOP_RUNTIME_CONTROL_LIMITS,
  DesktopRuntimeControlErrorV1,
  type ActiveTaskPhaseV1,
  type DesktopControlErrorCodeV1,
  type DesktopCapabilitiesV1,
  type DesktopEventV1,
  type DesktopRuntimeDiscoveryResultV1,
  type DesktopRuntimeEventProjectionV1,
  type DesktopRuntimeSourceActiveTaskV1,
  type DesktopRuntimeSourceAdapterV1,
  type DesktopRuntimeModelListV1,
  type DesktopProjectListV1,
  type ThreadModelGetParamsV1,
  type ThreadModelSetParamsV1,
  type TerminalModelStateV1,
  type DesktopRuntimeSourceTurnStartResultV1,
  type DesktopThreadMessageV1,
  type DesktopThreadV1,
  type DisposableV1,
  type ISO8601,
  type JsonValue,
  type LocalTurnAttachmentV1,
  type ThreadArchiveParamsV1,
  type ThreadArchiveResultV1,
  type ThreadListParamsV1,
  type ThreadListResultV1,
  type ThreadReadParamsV1,
  type ThreadReadResultV1,
  type TeamSideHistoryReadParamsV1,
  type TeamSideHistoryContentParamsV1,
  type ThreadRenameParamsV1,
  type ThreadStartParamsV1,
  type ThreadStartResultV1,
  type TurnStartParamsV1,
  type SteerParamsV1,
  type InterruptParamsV1,
  type ServerRequestResponseV1,
  type ThreadGoalClearParamsV1,
  type ThreadGoalClearResultV1,
  type ThreadGoalGetParamsV1,
  type ThreadGoalGetResultV1,
  type ThreadGoalSetParamsV1,
  type ThreadGoalSetResultV1,
  type ThreadGoalV1,
  type ScheduledTaskCreateParamsV1,
  type ScheduledTaskDeleteParamsV1,
  type ScheduledTaskDeleteResultV1,
  type ScheduledTaskListParamsV1,
  type ScheduledTaskListResultV1,
  type ScheduledTaskMutationResultV1,
  type ScheduledTaskUpdateParamsV1,
  type ScheduledTaskV1,
  type DesktopVirtualWindowListenerV1,
} from "./desktop-runtime-control-api";

// L251 PropertySignature
teamSideIngress?: Pick<TeamNativeSideIngress, "acceptSteer">;

// L253 PropertySignature
teamSideHistory?: Pick<TeamMobileSideHistory, "read" | "content">;

// L254 PropertySignature
teamVisualSource?: Pick<TeamVisualSourceIPC, "call">;

// L255 PropertySignature
teamVisualMetadataReview?: boolean;

// L256 PropertySignature
teamVisualMobile?: Pick<TeamVisualMobileIPC, "call">;

// L257 PropertySignature
teamVisualMobileDecision?: Pick<TeamVisualMobileDecisionIPC, "call">;

// L258 PropertySignature
teamVisualMobileDecisionDirectory?: Pick<TeamVisualMobileDecisionDirectoryIPC, "call">;

// L388 IfStatement
if (frozenProfile.fingerprintId === "chatgpt-26.911.7940") {
    if (options.teamVisualSource) capabilities.teamVisualSourceIpcV1 = true;
    if (options.teamVisualSource && options.teamVisualMobile) capabilities.teamVisualMobileDisplayIpcV1 = true;
    if (options.teamVisualMetadataReview === true && options.teamVisualSource && options.teamVisualMobile) capabilities.teamVisualMetadataReviewIpcV1 = true;
    if (options.teamVisualMobileDecision) capabilities.teamVisualMobileDecisionIpcV1 = true;
    if (options.teamVisualMobileDecisionDirectory) capabilities.teamVisualMobileDecisionDirectoryIpcV1 = true;
  }

// L713 FirstStatement
const visualGuardAtSource = async (params: { threadId: string }, guard: TeamVisualSourceGuard): Promise<TeamVisualSourceGuard> => {
    guard.assertCallCurrent(); guard.assertCurrent();
    if (profile.fingerprintId !== "chatgpt-26.911.7940") throw codedError("CONTROL_CONTRACT_UNVERIFIED");
    const source = activeSessionSource();
    if (source === null || await resolveThreadSource(params.threadId) !== source) throw codedError("THREAD_NOT_FOUND");
    const scoped: TeamVisualSourceGuard = { identity: guard.identity, assertCallCurrent: () => guard.assertCallCurrent(), assertCurrent: () => {
      guard.assertCurrent();
      if (activeSessionSource() !== source) throw codedError("EVENT_STREAM_CHANGED");
      const persisted = threadSource(params.threadId);
      if (persisted !== null && persisted !== source) throw codedError("THREAD_NOT_FOUND");
    } };
    scoped.assertCurrent(); scoped.assertCallCurrent(); return scoped;
  };

// L727 PropertyAssignment
visualSource: async (method: TeamVisualSourceMethod, params: TeamVisualSourceParams, guard: TeamVisualSourceGuard) => {
      if (method === "team.visual_source.metadata" && !(options.teamVisualMetadataReview === true && options.teamVisualMobile)) throw codedError("CAPABILITY_UNAVAILABLE");
      const scoped = await visualGuardAtSource(params, guard), result = await options.teamVisualSource!.call(method, params, scoped);
      scoped.assertCurrent(); scoped.assertCallCurrent(); return result;
    }

// L732 PropertyAssignment
visualMobile: async (method: TeamVisualMobileMethod, params: TeamVisualMobileParams, guard: TeamVisualSourceGuard) => {
      const scoped = await visualGuardAtSource(params, guard), result = await options.teamVisualMobile!.call(method, params, scoped);
      scoped.assertCurrent(); scoped.assertCallCurrent(); return result;
    }

// L736 PropertyAssignment
visualMobileDecisionDirectory: async (params: TeamVisualMobileDecisionDirectoryParams, guard: TeamVisualSourceGuard) => {
      const scoped = await visualGuardAtSource(params, guard);
      scoped.assertCurrent(); scoped.assertCallCurrent();
      const result = await options.teamVisualMobileDecisionDirectory!.call(params, scoped);
      scoped.assertCurrent(); scoped.assertCallCurrent(); return result;
    }

// L742 PropertyAssignment
visualMobileDecision: async (method: TeamVisualMobileDecisionMethod, params: TeamVisualMobileDecisionParams, guard: TeamVisualSourceGuard) => {
      // Fixed cleanup only: a disappeared phone route/thread must not prevent
      // invalidating that same authenticated IPC session's pending nonce.
      const scoped = method === "team.visual_mobile.decision_close" ? guard : await visualGuardAtSource(params, guard);
      scoped.assertCurrent(); scoped.assertCallCurrent();
      const result = await options.teamVisualMobileDecision!.call(method, params, scoped);
      scoped.assertCurrent(); scoped.assertCallCurrent(); return result;
    }

// L751 PropertyAssignment
sideHistoryRead: (params: TeamSideHistoryReadParamsV1) => readSideAtSource(params.threadId, () => options.teamSideHistory!.read({
        threadId: params.threadId, ...(params.before === undefined ? {} : { before: params.before }),
      }))

// L754 PropertyAssignment
sideHistoryContent: (params: TeamSideHistoryContentParamsV1) => readSideAtSource(params.threadId, () => options.teamSideHistory!.content({
        threadId: params.threadId, id: params.id, field: params.field, offset: params.offset, expectedDigest: params.expectedDigest,
      }))

// L1015 IfStatement
if (profile.fingerprintId === "chatgpt-26.911.7940" && options.teamVisualSource && options.teamVisualMobile
        && operationSessionSource !== null && persistedSource === operationSessionSource && activeSessionSource() === operationSessionSource
        && options.teamVisualReviewAvailable?.(params.threadId) === true) {
        normalized.thread.teamVisualReview = { schema: "team-visual-review-availability/v1", available: true };
      }

// L1020 IfStatement
if (profile.fingerprintId === "chatgpt-26.911.7940" && (options.teamVisualMobileDecision || options.teamVisualMobileDecisionDirectory) && options.teamVisualDecisionProject
        && operationSessionSource !== null && persistedSource === operationSessionSource && activeSessionSource() === operationSessionSource) {
        const projectId = await options.teamVisualDecisionProject(params.threadId);
        if (activeSessionSource() !== operationSessionSource || threadSource(params.threadId) !== persistedSource) throw codedError("EVENT_STREAM_CHANGED");
        if (projectId !== undefined) {
          if (!/^[a-f0-9]{32}$/.test(projectId)) throw codedError("INVALID_INPUT");
          normalized.thread.teamVisualDecisions = { schema: "team-visual-decision-availability/v1", available: true, projectId };
        }
      }

// L1438 MethodDeclaration
async acceptSideSteer(params: SteerParamsV1, correlation: Parameters<NonNullable<DesktopRuntimeSourceAdapterV1["acceptSideSteer"]>>[1]) {
        if (profile.fingerprintId !== "chatgpt-26.911.7940" || profile.strategies.steer !== "turn_steer_context_null_v1") throw codedError("CONTROL_CONTRACT_UNVERIFIED");
        const accepted = await options.teamSideIngress!.acceptSteer({ origin: "mobile", correlation, fingerprintId: profile.fingerprintId,
          params: { threadId: params.target.key.threadId, expectedTurnId: params.target.key.turnId, clientUserMessageId: params.commandId,
            input: [{ type: "text", text: params.message, text_elements: [] }], additionalContext: null, responsesapiClientMetadata: null } });
        if (accepted === null) return null;
        if (accepted.result.turnId !== params.target.key.turnId) throw codedError("CONTROL_CONTRACT_UNVERIFIED");
        return { afterAck: () => accepted.afterAck() };
      }

import { validateTeamVisualMobileDecisionDirectoryParams, validateTeamVisualMobileDecisionDirectoryResult, type TeamVisualMobileDecisionDirectoryParams, type TeamVisualMobileDecisionDirectoryResult } from "./team/team-visual-mobile-decision-directory";
import { createHash, randomUUID } from "node:crypto";
import { validateTeamVisualSourceParams, type TeamVisualSourceMethod, type TeamVisualSourceParams, type TeamVisualSourceResult, type TeamVisualSourceGuard } from "./team/team-visual-source-ipc";
import { validateTeamVisualMobileParams, type TeamVisualMobileMethod, type TeamVisualMobileParams, type TeamVisualMobileResult } from "./team/team-visual-mobile-ipc";
import { validateTeamVisualMobileDecisionParams, validateTeamVisualMobileDecisionResult, type TeamVisualMobileDecisionMethod, type TeamVisualMobileDecisionParams, type TeamVisualMobileDecisionResult } from "./team/team-visual-mobile-decision-ipc";
import { isAbsolute } from "node:path";
import { sanitizeDesktopRuntimeEventSourceForMobileV1 } from "./desktop-runtime-mobile-event-sanitizer";
import type { TeamMobileSideHistoryRequest, TeamMobileSideHistoryPage, TeamMobileSideContentRequest, TeamMobileSideContent } from "./team/team-mobile-side-history";

export const DESKTOP_RUNTIME_CONTROL_CONTRACT = "desktop-runtime-control/v1" as const;
export const DESKTOP_RUNTIME_CONTROL_API_VERSION = 1 as const;
export const DESKTOP_LOCAL_HOST_ID = "local" as const;
const DESKTOP_RUNTIME_BINDING_FALLBACK_POLL_MS = 5_000;

export const DESKTOP_RUNTIME_CONTROL_LIMITS = {
  maxIdUtf8Bytes: 256,
  maxClientVersionUtf8Bytes: 64,
  maxSteerUtf8Bytes: 65_536,
  maxPromptUtf8Bytes: 262_144,
  maxBaseInstructionsUtf8Bytes: 262_144,
  maxLocalPathUtf8Bytes: 4_096,
  maxAttachmentsPerTurn: 20,
  maxAttachmentBytes: 20_971_520,
  maxAttachmentTotalBytes: 104_857_600,
  maxThreadTitleUtf8Bytes: 512,
  maxGoalObjectiveUtf8Bytes: 262_144,
  maxScheduledTasks: 1_000,
  maxScheduledTaskNameUtf8Bytes: 512,
  maxScheduleUtf8Bytes: 4_096,
  maxWorkspaceLabelUtf8Bytes: 256,
  maxVisibleOutputTailUtf8Bytes: 65_536,
  maxProgressSummaryUtf8Bytes: 512,
  maxActiveProgressItemsPerTask: 32,
  maxProgressItemLabelUtf8Bytes: 512,
  maxActiveTasks: 256,
  maxBatchTargets: 256,
  loadedThreadPageSize: 200,
  legacyThreadPageSize: 100,
  loadedThreadReadConcurrency: 4,
  reconciliationMaxReadRetries: 3,
  replayMaxEvents: 10_000,
  replayMaxBytes: 33_554_432,
  replayMaxAgeMs: 600_000,
  // Desktop generation can emit short, dense bursts while an assistant turn
  // is streaming. Keep the consumer bound aligned with the already bounded
  // replay window so a healthy Host is not killed merely because one burst
  // temporarily outruns the named-pipe writer.
  consumerMaxEvents: 10_000,
  consumerMaxBytes: 33_554_432,
  idempotencyMaxEntries: 4_096,
  idempotencyMaxBytes: 33_554_432,
  idempotencyMaxResultBytes: 786_432,
  idempotencyTtlMs: 86_400_000,
  terminalTombstoneMaxEntries: 10_000,
  terminalTombstoneTtlMs: 600_000,
  openSessionTimeoutMs: 15_000,
  sourceReadTimeoutMs: 5_000,
  sourceControlTimeoutMs: 10_000,
  sourceInterruptTimeoutMs: 30_000,
  sourceCreateTimeoutMs: 30_000,
  batchDeadlineMs: 60_000,
  reconciliationIntervalMs: 15_000,
} as const;

export type UUID = string;
export type U64 = string;
export type ISO8601 = string;
export type JsonPrimitive = null | boolean | number | string;
export type JsonValue =
  | JsonPrimitive
  | readonly JsonValue[]
  | { readonly [key: string]: JsonValue };
export type EmptyObjectV1 = Record<string, never>;

export interface DisposableV1 {
  dispose(): void;
}

export interface EventCursorV1 {
  streamId: UUID;
  seq: U64;
}

export interface TaskKeyV1 {
  runtimeInstanceId: UUID;
  appServerInstanceId: UUID;
  hostId: "local";
  threadId: string;
  turnId: string;
}

export type ActiveTaskDiscoveryV1 = "complete" | "observed_only" | "unavailable";
export type CompatibilityModeV1 =
  | "certified"
  | "business_contract_verified"
  | "read_only_only"
  | "unavailable";

export interface OfficialCompatibilityV1 {
  mode: CompatibilityModeV1;
  officialVersion: string | null;
  officialBuildId: string | null;
  selectedFingerprintId: string | null;
  selectionMode:
    | "exact"
    | "nearest-compatible"
    | "provisional-compatible"
    | null;
  profileId: string | null;
  profileRevision: U64 | null;
  observedOriginalAsarSha256: string | null;
}

export interface DesktopCapabilitiesV1 {
  contract: typeof DESKTOP_RUNTIME_CONTROL_CONTRACT;
  apiVersion: typeof DESKTOP_RUNTIME_CONTROL_API_VERSION;
  transport: "in_process_shared_connection";
  sourceProtocol: "codex-app-server-v2";
  hostId: "local";
  sharedAppServer: true;
  eventFanout: boolean;
  replay: true;
  threadList: boolean;
  threadRead: boolean;
  threadStart: boolean;
  threadRename: boolean;
  threadArchive: boolean;
  turnStart: boolean;
  modelList: boolean;
  teamVisualSourceIpcV1?: boolean;
  teamVisualMetadataReviewIpcV1?: boolean;
  teamVisualMobileDisplayIpcV1?: boolean;
  teamVisualMobileDecisionIpcV1?: boolean;
  teamVisualMobileDecisionDirectoryIpcV1?: boolean;
  threadModelSelectionV1?: boolean;
  newConversationModelSelectionV1?: boolean;
  projectThreadCreationV1?: boolean;
  planTurnStart: boolean;
  steer: boolean;
  interrupt: boolean;
  batchControl: boolean;
  commandResultQuery: true;
  serverRequestObservation: boolean;
  serverRequestResponse: boolean;
  activeTaskDiscovery: ActiveTaskDiscoveryV1;
  allActiveControl: boolean;
  /** Native thread/goal/* protocol, exposed only by a certified official build. */
  threadGoal: boolean;
  /** Official Automations store; exact 26.727+ fingerprint only. */
  scheduledTasks: boolean;
  compatibility: OfficialCompatibilityV1;
  limits: typeof DESKTOP_RUNTIME_CONTROL_LIMITS;
}

export type ActiveTaskPhaseV1 =
  | "starting"
  | "reasoning_summary"
  | "agent_message"
  | "command"
  | "file_change"
  | "mcp_tool"
  | "plan"
  | "waiting"
  | "unknown";

export type TaskControlStateV1 =
  | "idle"
  | "steer_in_flight"
  | "interrupt_in_flight"
  | "interrupt_requested"
  | "outcome_unknown";

export interface ActiveProgressItemV1 {
  itemId: string;
  kind: "command" | "file_change" | "mcp_tool" | "plan" | "agent_message" | "other";
  state: "in_progress" | "waiting" | "completed" | "failed";
  label: string;
  startedAt: ISO8601 | null;
  updatedAt: ISO8601;
}

export interface ActiveTaskV1 {
  key: TaskKeyV1;
  controlRevision: U64;
  controlState: TaskControlStateV1;
  phase: ActiveTaskPhaseV1;
  waitingOnApproval: boolean;
  waitingOnUserInput: boolean;
  canSteer: boolean;
  canInterrupt: boolean;
  threadTitle: string | null;
  workspaceLabel: string | null;
  progressSummary: string | null;
  activeProgressItems: readonly ActiveProgressItemV1[];
  activeProgressItemsTruncated: boolean;
  visibleAssistantTextTail: string;
  visibleAssistantTextTruncated: boolean;
  startedAt: ISO8601 | null;
  updatedAt: ISO8601;
  lastEventCursor: EventCursorV1 | null;
}

export type SnapshotIncompleteReasonV1 =
  | null
  | "active_discovery_binding_unsupported"
  | "active_task_limit_exceeded"
  | "thread_read_failed"
  | "reconciling"
  | "source_unavailable";

export interface DesktopSnapshotV1 {
  runtimeInstanceId: UUID;
  appServerInstanceId: UUID;
  hostId: "local";
  cursor: EventCursorV1;
  registryRevision: U64;
  completeness: ActiveTaskDiscoveryV1;
  incompleteReason: SnapshotIncompleteReasonV1;
  activeTaskTotal: U64;
  activeTasksTruncated: boolean;
  activeTasks: readonly ActiveTaskV1[];
  pendingServerRequests: readonly PendingServerRequestV1[];
  takenAt: ISO8601;
}

export interface PendingServerRequestV1 {
  requestId: string;
  method: string;
  params: JsonValue;
  threadId: string | null;
  turnId: string | null;
  receivedAt: ISO8601;
}

export type DesktopConnectionStateV1 = "connecting" | "ready" | "disconnected" | "failed";
export type BridgeStateChangeV1 =
  | { type: "task_upsert"; task: ActiveTaskV1 }
  | {
      type: "task_remove";
      key: TaskKeyV1;
      terminalStatus: "success" | "error" | "interrupted" | "unknown";
    }
  | {
      type: "discovery_changed";
      completeness: ActiveTaskDiscoveryV1;
      incompleteReason: SnapshotIncompleteReasonV1;
      activeTaskTotal: U64;
      activeTasksTruncated: boolean;
    }
  | {
      type: "model_source_changed";
      transitionId: string;
      from: string;
      to: string;
      reconnectRequired: boolean;
    }
  | {
      type: "generated_asset_materialized";
      threadId: string;
      turnId: string | null;
      assetSha256: string;
    };

export type DesktopEventSourceV1 =
  | { kind: "connection_state"; state: DesktopConnectionStateV1; error: string | null }
  | { kind: "notification"; method: string; params: JsonValue }
  | { kind: "server_request"; requestId: string; method: string; params: JsonValue }
  | {
      kind: "bridge_control";
      commandId: UUID;
      operation: "steer" | "interrupt";
      target: TaskKeyV1;
      controlRevision: U64;
      state: "in_flight" | "accepted" | "rejected" | "unknown";
      task: ActiveTaskV1 | null;
    }
  | { kind: "bridge_state"; change: BridgeStateChangeV1 };

export interface DesktopEventV1 {
  eventId: string;
  cursor: EventCursorV1;
  runtimeInstanceId: UUID;
  appServerInstanceId: UUID;
  registryRevision: U64;
  occurredAt: ISO8601;
  hostId: "local";
  source: DesktopEventSourceV1;
  correlation: {
    threadId: string | null;
    turnId: string | null;
    itemId: string | null;
  };
}

export type EventResetReasonV1 = "no_cursor" | "stream_changed" | "cursor_expired";
export interface OpenEventStreamParamsV1 {
  after: EventCursorV1 | null;
  resetPolicy: "snapshot";
}
export interface EventStreamBootstrapV1 {
  mode: "resume" | "snapshot";
  resetReason: EventResetReasonV1 | null;
  resumeAfter: EventCursorV1 | null;
  firstExpectedSeq: U64;
  snapshot: DesktopSnapshotV1 | null;
}
export interface DesktopEventStreamV1 extends AsyncIterable<DesktopEventV1> {
  readonly bootstrap: EventStreamBootstrapV1;
  next(): Promise<IteratorResult<DesktopEventV1, undefined>>;
  close(params: { reason: "adapter_stop" | "host_stop" | "resync" }): Promise<void>;
}

export interface OpenDesktopSessionParamsV1 {
  clientInstanceId: UUID;
  clientName: "codex-mobile-host";
  clientVersion: string;
}
export interface CloseDesktopSessionParamsV1 {
  reason: "host_stop" | "desktop_quit" | "fatal_error";
}
export interface GetSnapshotParamsV1 {
  expectedRuntimeInstanceId: UUID | null;
  expectedAppServerInstanceId: UUID | null;
}

export type DesktopThreadStatusV1 = "idle" | "running" | "completed" | "interrupted" | "error";
export interface DesktopThreadV1 {
  teamVisualReview?: { schema: "team-visual-review-availability/v1"; available: true };
  teamVisualDecisions?: { schema: "team-visual-decision-availability/v1"; available: true; projectId: string };
  threadId: string;
  /** Stable source/provider partition (official, domestic provider, relay). */
  providerId?: string;
  /** Exact logical model source used to produce this row. */
  sessionSourceId?: string;
  title: string | null;
  preview: string | null;
  projectName?: string | null;
  /** Stable project identity; names are presentation only. */
  projectId?: UUID | null;
  createdAt: ISO8601;
  updatedAt: ISO8601;
  status: DesktopThreadStatusV1;
  archived: boolean;
  activeTask: ActiveTaskV1 | null;
}
export interface DesktopThreadMessageV1 {
  messageId: string;
  threadId: string;
  turnId: string | null;
  role: "user" | "assistant";
  content: string;
  createdAt: ISO8601;
  streaming: boolean;
}
export interface ExpectedDesktopInstanceV1 {
  expectedRuntimeInstanceId: UUID;
  expectedAppServerInstanceId: UUID;
}
export interface ThreadListParamsV1 extends ExpectedDesktopInstanceV1 {
  archived: boolean;
  cursor: string | null;
  /** Requested upstream page size: an integer from 1 through 100. */
  limit: number;
}
export interface ThreadListResultV1 {
  data: readonly DesktopThreadV1[];
  nextCursor: string | null;
}
export interface ThreadReadParamsV1 extends ExpectedDesktopInstanceV1 {
  threadId: string;
}
export interface ThreadReadResultV1 {
  thread: DesktopThreadV1 | null;
  messages: readonly DesktopThreadMessageV1[];
  /** Bounded public failure of the current final turn, restored after reconnect. */
  latestTurnFailure?: Record<string, JsonValue>;
  /**
   * Local-only files proved to belong to this authoritative thread result.
   * The managed Host revalidates these paths and must remove this field before
   * producing the mobile response.
   */
  assetCandidates?: readonly DesktopLocalAssetCandidateV1[];
}
export type TeamSideHistoryReadParamsV1 = ExpectedDesktopInstanceV1 & TeamMobileSideHistoryRequest;
export type TeamSideHistoryContentParamsV1 = ExpectedDesktopInstanceV1 & TeamMobileSideContentRequest;
export interface DesktopLocalAssetCandidateV1 {
  localPath: string;
  /**
   * Canonical thread workspace root that the desktop runtime independently
   * proved owns this file. Older runtimes may omit it for fixed Host roots.
   */
  authorityRoot?: string;
  /** Authoritative reply turn that owns this generated asset, when available. */
  turnId?: string | null;
}

export type DesktopApprovalPolicyV1 = "untrusted" | "on-failure" | "on-request" | "never";
export type DesktopSandboxModeV1 = "read-only" | "workspace-write" | "danger-full-access";
export interface TrustedExecutionProfileV1 {
  cwd: string;
  approvalPolicy: DesktopApprovalPolicyV1;
  sandbox: DesktopSandboxModeV1;
}
export interface DesktopProjectListV1 {
  projects: Array<{ projectId: UUID; projectName: string; repositoryUrl: string; revision: number; lastUpdatedAt: number }>;
  revision: number; syncedAt: number;
}
export interface ThreadStartParamsV1 extends ExpectedDesktopInstanceV1 {
  projectId?: UUID;
  commandId: UUID;
  /** Mobile-observed channel identity; the desktop current source remains authoritative. */
  sessionSourceId?: string;
  taskTitle: string | null;
  baseInstructions: string | null;
  execution: TrustedExecutionProfileV1;
}
export interface ThreadStartResultV1 {
  commandId: UUID;
  thread: DesktopThreadV1;
  titleApplied: boolean;
  status: "accepted" | "partial";
}
export interface ThreadRenameParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  threadId: string;
  title: string;
}
export interface ThreadArchiveParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  threadId: string;
  archived: boolean;
}
export interface ThreadArchiveResultV1 {
  threadId: string;
  archived: boolean;
  status: "accepted";
}
export interface LocalTurnAttachmentV1 {
  uploadId: string;
  filename: string;
  contentType: string;
  sizeBytes: U64;
  sha256: string;
  localPath: string;
}
export interface TurnStartParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  /** Mobile-observed channel identity; the desktop current source remains authoritative. */
  sessionSourceId?: string;
  threadId: string;
  message: string;
  /** Hidden per-turn execution contract supplied by the trusted mobile client. */
  developerInstructions?: string;
  attachments: readonly LocalTurnAttachmentV1[];
  collaborationMode: "default" | "plan";
  approvalPolicy: DesktopApprovalPolicyV1;
  sandbox: DesktopSandboxModeV1;
  /** Optional mobile terminal default. Omitted requests keep the PC choice. */
  model?: string;
  reasoningEffort?: "low" | "medium" | "high" | "xhigh";
}
export interface TurnStartResultV1 {
  commandId: UUID;
  target: TaskKeyV1;
  streamId: UUID;
  controlRevision: U64 | null;
  status: "accepted" | "completed_before_response";
}

export interface DesktopRuntimeModelListV1 {
  models: readonly string[];
  defaultModel: string | null;
}

export interface TerminalModelGetParamsV1 extends ExpectedDesktopInstanceV1 {}
export interface ThreadModelGetParamsV1 extends TerminalModelGetParamsV1 { threadId: string }
export interface ThreadModelSetParamsV1 extends TerminalModelSetParamsV1 { threadId: string }
export interface TerminalModelSetParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  model: string;
  expectedRevision: U64;
  reasoningEffort?: "low" | "medium" | "high" | "xhigh";
}
export interface TerminalModelStateV1 {
  threadId: string;
  currentModel: string | null;
  selectedModel: string;
  models: readonly string[];
  revision: U64;
  running: boolean;
  reasoningEffort?: "low" | "medium" | "high" | "xhigh";
}

export type ThreadGoalStatusV1 =
  | "active"
  | "paused"
  | "blocked"
  | "usageLimited"
  | "budgetLimited"
  | "complete";

export interface ThreadGoalV1 {
  threadId: string;
  objective: string;
  status: ThreadGoalStatusV1;
  tokenBudget: number | null;
  tokensUsed: number;
  timeUsedSeconds: number;
  createdAt: number;
  updatedAt: number;
}

export interface ThreadGoalGetParamsV1 extends ExpectedDesktopInstanceV1 {
  threadId: string;
}
export interface ThreadGoalGetResultV1 {
  goal: ThreadGoalV1 | null;
}
export interface ThreadGoalSetParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  threadId: string;
  objective: string | null;
  status: ThreadGoalStatusV1 | null;
  tokenBudget: number | null;
}
export interface ThreadGoalSetResultV1 {
  commandId: UUID;
  goal: ThreadGoalV1;
}
export interface ThreadGoalClearParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  threadId: string;
}
export interface ThreadGoalClearResultV1 {
  commandId: UUID;
  threadId: string;
  cleared: boolean;
}

export type ScheduledTaskStatusV1 = "ACTIVE" | "PAUSED";
export type ScheduledTaskKindV1 = "cron" | "heartbeat";
export interface ScheduledTaskV1 {
  id: string;
  kind: ScheduledTaskKindV1;
  name: string;
  prompt: string;
  status: ScheduledTaskStatusV1;
  rrule: string;
  targetThreadId: string | null;
  cwds: readonly string[];
  nextRunAt: number | null;
  lastRunAt: number | null;
  createdAt: number;
  updatedAt: number;
}
export interface ScheduledTaskListParamsV1 extends ExpectedDesktopInstanceV1 {}
export interface ScheduledTaskListResultV1 { data: readonly ScheduledTaskV1[] }
export interface ScheduledTaskCreateParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  kind: ScheduledTaskKindV1;
  name: string;
  prompt: string;
  rrule: string;
  targetThreadId: string | null;
  cwds: readonly string[];
}
export interface ScheduledTaskUpdateParamsV1 extends ScheduledTaskCreateParamsV1 {
  taskId: string;
  status: ScheduledTaskStatusV1;
}
export interface ScheduledTaskDeleteParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  taskId: string;
}
export interface ScheduledTaskMutationResultV1 { commandId: UUID; task: ScheduledTaskV1 }
export interface ScheduledTaskDeleteResultV1 {
  commandId: UUID;
  taskId: string;
  status: "deleted" | "not_found";
}

export type ServerRequestResponseV1 =
  | {
      kind: "approval";
      decision: "approve" | "approve_once" | "approve_session" | "reject";
      reason: string | null;
    }
  | {
      kind: "user_input";
      response: string;
    };

export interface ServerRequestRespondParamsV1 extends ExpectedDesktopInstanceV1 {
  commandId: UUID;
  requestId: string;
  response: ServerRequestResponseV1;
}

export interface ServerRequestRespondResultV1 {
  commandId: UUID;
  requestId: string;
  accepted: true;
}

export interface ControlTargetV1 {
  key: TaskKeyV1;
  expectedStreamId: UUID;
  expectedControlRevision: U64;
}
export interface SteerParamsV1 {
  commandId: UUID;
  target: ControlTargetV1;
  message: string;
}
export interface InterruptParamsV1 {
  commandId: UUID;
  target: ControlTargetV1;
}
export interface CommandAcceptedV1 {
  commandId: UUID;
  operation: "steer" | "interrupt";
  target: TaskKeyV1;
  streamId: UUID;
  acceptedAt: ISO8601;
  acceptedControlRevision: U64;
  status: "accepted";
}

export type BatchSelectionV1 =
  | { mode: "all_active" }
  | { mode: "explicit"; targets: readonly ControlTargetV1[] };
export type BatchOperationV1 = { type: "interrupt" } | { type: "steer"; message: string };
export interface BatchControlParamsV1 {
  commandId: UUID;
  expectedRuntimeInstanceId: UUID;
  expectedAppServerInstanceId: UUID;
  expectedStreamId: UUID;
  expectedRegistryRevision: U64;
  selection: BatchSelectionV1;
  operation: BatchOperationV1;
}
export type BatchItemStatusV1 =
  | "accepted"
  | "already_terminal"
  | "conflict"
  | "rejected"
  | "unknown"
  | "not_dispatched";

export const DESKTOP_CONTROL_ERROR_CODES_V1 = [
  "BRIDGE_NOT_READY",
  "WINDOW_SERVICES_UNAVAILABLE",
  "PRIMARY_WINDOW_UNAVAILABLE",
  "DESKTOP_CONTEXT_UNAVAILABLE",
  "LOCAL_CONNECTION_UNAVAILABLE",
  "LOCAL_CONNECTION_NOT_READY",
  "CAPABILITY_UNAVAILABLE",
  "CONTROL_CONTRACT_UNVERIFIED",
  "CONTROL_FORBIDDEN",
  "REMOTE_CONTROL_DISABLED",
  "REMOTE_CONTROL_AUDIT_UNAVAILABLE",
  "SESSION_ALREADY_OPEN",
  "BRIDGE_DISPOSED",
  "RUNTIME_INSTANCE_MISMATCH",
  "APP_SERVER_INSTANCE_MISMATCH",
  "THREAD_NOT_FOUND",
  "TASK_NOT_FOUND",
  "TURN_NOT_ACTIVE",
  "STALE_TURN",
  "STALE_TASK",
  "STALE_SNAPSHOT",
  "EVENT_STREAM_CHANGED",
  "EVENT_CURSOR_EXPIRED",
  "EVENT_STREAM_ALREADY_OPEN",
  "BACKPRESSURE_OVERFLOW",
  "BATCH_LIMIT_EXCEEDED",
  "INVALID_INPUT",
  "IDEMPOTENCY_KEY_REUSED",
  "IDEMPOTENCY_LEDGER_FULL",
  "IDEMPOTENCY_RESULT_UNKNOWN",
  "RESPONSE_TOO_LARGE",
  "SOURCE_TIMEOUT",
  "SOURCE_REJECTED",
  "VISUAL_ORIGINALS_UNAVAILABLE",
  "INTERNAL_ERROR",
] as const;

export type DesktopControlErrorCodeV1 =
  typeof DESKTOP_CONTROL_ERROR_CODES_V1[number];
export type DesktopControlRetryV1 =
  | "never"
  | "when_ready"
  | "after_snapshot"
  | "same_command_id";
export type DesktopControlDispatchOutcomeV1 =
  | "not_dispatched"
  | "rejected"
  | "unknown";
export interface ActiveTaskControlSnapshotV1 {
  key: TaskKeyV1;
  controlRevision: U64;
  controlState: TaskControlStateV1;
  canSteer: boolean;
  canInterrupt: boolean;
}
export interface DesktopControlErrorCurrentV1 {
  runtimeInstanceId: UUID;
  appServerInstanceId: UUID | null;
  registryRevision: U64 | null;
  task: ActiveTaskControlSnapshotV1 | null;
}
export interface DesktopControlErrorShapeV1 {
  code: DesktopControlErrorCodeV1;
  message: string;
  retry: DesktopControlRetryV1;
  dispatchOutcome: DesktopControlDispatchOutcomeV1 | null;
  current: DesktopControlErrorCurrentV1 | null;
}
export interface BatchControlItemV1 {
  target: TaskKeyV1;
  status: BatchItemStatusV1;
  receipt: CommandAcceptedV1 | null;
  error: DesktopControlErrorShapeV1 | null;
}
export interface BatchControlResultV1 {
  commandId: UUID;
  status: "complete" | "partial" | "failed";
  frozenRegistryRevision: U64;
  results: readonly BatchControlItemV1[];
}

export type DesktopCommandOperationV1 =
  | "thread.model.set"
  | "terminal.model.set"
  | "thread.start"
  | "thread.rename"
  | "thread.archive"
  | "turn.start"
  | "turn.steer"
  | "turn.interrupt"
  | "turn.control_batch"
  | "server_request.respond"
  | "thread.goal.set"
  | "thread.goal.clear"
  | "scheduled_task.create"
  | "scheduled_task.update"
  | "scheduled_task.delete";

export type DesktopCommandResultPayloadV1 =
  | TerminalModelStateV1
  | ThreadStartResultV1
  | DesktopThreadV1
  | ThreadArchiveResultV1
  | TurnStartResultV1
  | CommandAcceptedV1
  | BatchControlResultV1
  | ServerRequestRespondResultV1
  | ThreadGoalSetResultV1
  | ThreadGoalClearResultV1
  | ScheduledTaskMutationResultV1
  | ScheduledTaskDeleteResultV1;

export interface CommandResultQueryParamsV1 {
  commandId: UUID;
}

/**
 * A bounded, process-local recovery receipt. Results are scoped to the
 * currently opened clientInstanceId; command IDs owned by another Host
 * identity are deliberately indistinguishable from an unknown ID.
 */
export interface CommandResultQueryResultV1 {
  commandId: UUID;
  status: "not_found" | "in_flight" | "succeeded" | "failed";
  operation: DesktopCommandOperationV1 | null;
  startedAt: ISO8601 | null;
  completedAt: ISO8601 | null;
  expiresAt: ISO8601 | null;
  result: DesktopCommandResultPayloadV1 | null;
  error: DesktopControlErrorShapeV1 | null;
}

export interface DesktopRuntimeControlSessionV1 {
  getCapabilities(
    params: EmptyObjectV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopCapabilitiesV1>;
  getSnapshot(
    params: GetSnapshotParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopSnapshotV1>;
  projectList(params: ExpectedDesktopInstanceV1, context?: DesktopRuntimeLocalCallContextV1): Promise<DesktopProjectListV1>;
  threadList(
    params: ThreadListParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadListResultV1>;
  threadRead(
    params: ThreadReadParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadReadResultV1>;
  visualSource?(method: TeamVisualSourceMethod, params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualSourceResult>;
  visualMobile?(method: TeamVisualMobileMethod, params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileResult>;
  visualMobileDecisionDirectory?(params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileDecisionDirectoryResult>;
  visualMobileDecision?(method: TeamVisualMobileDecisionMethod, params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileDecisionResult>;
  sideHistoryRead?(params: TeamSideHistoryReadParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamMobileSideHistoryPage>;
  sideHistoryContent?(params: TeamSideHistoryContentParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamMobileSideContent>;
  threadStart(
    params: ThreadStartParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadStartResultV1>;
  threadRename(
    params: ThreadRenameParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopThreadV1>;
  threadArchive(
    params: ThreadArchiveParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadArchiveResultV1>;
  turnStart(
    params: TurnStartParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TurnStartResultV1>;
  terminalModelGet(
    params: TerminalModelGetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TerminalModelStateV1>;
  threadModelGet(params: ThreadModelGetParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TerminalModelStateV1>;
  threadModelSet(params: ThreadModelSetParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TerminalModelStateV1>;
  terminalModelSet(
    params: TerminalModelSetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TerminalModelStateV1>;
  threadGoalGet(
    params: ThreadGoalGetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalGetResultV1>;
  threadGoalSet(
    params: ThreadGoalSetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalSetResultV1>;
  threadGoalClear(
    params: ThreadGoalClearParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalClearResultV1>;
  scheduledTaskList(
    params: ScheduledTaskListParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskListResultV1>;
  scheduledTaskCreate(
    params: ScheduledTaskCreateParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskMutationResultV1>;
  scheduledTaskUpdate(
    params: ScheduledTaskUpdateParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskMutationResultV1>;
  scheduledTaskDelete(
    params: ScheduledTaskDeleteParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskDeleteResultV1>;
  openEventStream(
    params: OpenEventStreamParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopEventStreamV1>;
  steer(
    params: SteerParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandAcceptedV1>;
  interrupt(
    params: InterruptParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandAcceptedV1>;
  controlBatch(
    params: BatchControlParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<BatchControlResultV1>;
  respondServerRequest(
    params: ServerRequestRespondParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ServerRequestRespondResultV1>;
  commandResult(
    params: CommandResultQueryParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandResultQueryResultV1>;
  close(
    params: CloseDesktopSessionParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<void>;
}
export interface DesktopRuntimeControlApiV1 {
  readonly contract: typeof DESKTOP_RUNTIME_CONTROL_CONTRACT;
  readonly apiVersion: typeof DESKTOP_RUNTIME_CONTROL_API_VERSION;
  openSession(
    params: OpenDesktopSessionParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopRuntimeControlSessionV1>;
}

/**
 * Process-local request context produced by the authenticated Pipe dispatcher.
 * It is deliberately absent from every wire DTO and idempotency hash.
 */
export interface DesktopRuntimeResponseAckV1 {
  connectionId: string;
  register(afterAck: () => Promise<void>): void;
}
export interface DesktopRuntimeLocalCallContextV1 {
  deadlineAtMs: number;
  transportEpoch: bigint;
  isTransportCurrent(): boolean;
  /** Trusted process-local callbacks; never included in wire DTOs or hashes. */
  responseAck?: DesktopRuntimeResponseAckV1 & { requestId: string };
}

export interface DesktopVirtualWindowListenerV1 {
  readonly id: -2147483001;
  send(channel: string, payload: unknown): void;
  sendCritical(channel: string, payload: unknown): void;
  isFocused(): boolean;
  onFocusChanged(callback: (focused: boolean) => void): DisposableV1;
  isDestroyed(): boolean;
  onDestroyed(callback: () => void): DisposableV1;
}

export interface DesktopRuntimeSourceActiveTaskV1
  extends Omit<
    ActiveTaskV1,
    "key" | "lastEventCursor" | "controlRevision" | "controlState"
  > {
  threadId: string;
  turnId: string;
}

export type DesktopRuntimeSourceStateChangeV1 =
  | { type: "task_upsert"; task: DesktopRuntimeSourceActiveTaskV1 }
  | {
      type: "task_remove";
      threadId: string;
      turnId: string;
      terminalStatus: "success" | "error" | "interrupted" | "unknown";
    }
  | {
      type: "discovery_changed";
      completeness: ActiveTaskDiscoveryV1;
      incompleteReason: SnapshotIncompleteReasonV1;
      activeTaskTotal: U64;
      activeTasksTruncated: boolean;
    };

export type DesktopRuntimeSourceEventV1 =
  | Extract<DesktopEventSourceV1, { kind: "connection_state" }>
  | Extract<DesktopEventSourceV1, { kind: "notification" }>
  | Extract<DesktopEventSourceV1, { kind: "server_request" }>;

export interface DesktopRuntimeEventProjectionV1 {
  source?: DesktopRuntimeSourceEventV1;
  stateChange?: DesktopRuntimeSourceStateChangeV1;
  correlation: DesktopEventV1["correlation"];
}

export interface DesktopRuntimeDiscoveryResultV1 {
  completeness: ActiveTaskDiscoveryV1;
  incompleteReason: SnapshotIncompleteReasonV1;
  activeTasks: readonly DesktopRuntimeSourceActiveTaskV1[];
}

export interface DesktopRuntimeSourceTurnStartResultV1 {
  turnId: string;
  status: "accepted" | "completed_before_response";
  task: DesktopRuntimeSourceActiveTaskV1 | null;
}

/**
 * This is the stable, allowlisted surface produced by a fingerprint-specific
 * official binding. It intentionally has no generic `method + params` entry.
 */
export interface DesktopRuntimeSourceConnectionV1 {
  readonly identity: object;
  isReady(): boolean;
  registerVirtualListener(listener: DesktopVirtualWindowListenerV1): DisposableV1;
  projectBroadcast(
    channel: string,
    payload: unknown,
  ): DesktopRuntimeEventProjectionV1 | readonly DesktopRuntimeEventProjectionV1[] | null;
  /** Known event/ACK targets must be checked even when thread enumeration omits them. */
  discoverActiveTasks?(knownTasks?: readonly Pick<DesktopRuntimeSourceActiveTaskV1,
    "threadId" | "turnId">[], observe?: (detail: Record<string, unknown>) => void): Promise<DesktopRuntimeDiscoveryResultV1>;
  projectList?(): Promise<DesktopProjectListV1>;
  resolveThreadStartProject?(params: ThreadStartParamsV1): Promise<{ projectId?: UUID; cwd: string }>;
  threadList(params: ThreadListParamsV1): Promise<ThreadListResultV1>;
  threadRead(params: ThreadReadParamsV1): Promise<ThreadReadResultV1>;
  visualSource?(method: TeamVisualSourceMethod, params: TeamVisualSourceParams, guard: TeamVisualSourceGuard): Promise<TeamVisualSourceResult>;
  visualMobile?(method: TeamVisualMobileMethod, params: TeamVisualMobileParams, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileResult>;
  visualMobileDecisionDirectory?(params: TeamVisualMobileDecisionDirectoryParams, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileDecisionDirectoryResult>;
  visualMobileDecision?(method: TeamVisualMobileDecisionMethod, params: TeamVisualMobileDecisionParams, guard: TeamVisualSourceGuard): Promise<TeamVisualMobileDecisionResult>;
  sideHistoryRead?(params: TeamSideHistoryReadParamsV1): Promise<TeamMobileSideHistoryPage>;
  sideHistoryContent?(params: TeamSideHistoryContentParamsV1): Promise<TeamMobileSideContent>;
  threadStart(params: ThreadStartParamsV1): Promise<ThreadStartResultV1>;
  threadRename(params: ThreadRenameParamsV1): Promise<DesktopThreadV1>;
  threadArchive(params: ThreadArchiveParamsV1): Promise<ThreadArchiveResultV1>;
  modelList?(): Promise<DesktopRuntimeModelListV1>;
  modelSelectionGet?(params: ThreadModelGetParamsV1): Promise<TerminalModelStateV1>;
  modelSelectionSet?(params: ThreadModelSetParamsV1): Promise<TerminalModelStateV1>;
  turnStart(params: TurnStartParamsV1): Promise<DesktopRuntimeSourceTurnStartResultV1>;
  threadGoalGet(params: ThreadGoalGetParamsV1): Promise<ThreadGoalGetResultV1>;
  threadGoalSet(params: ThreadGoalSetParamsV1): Promise<ThreadGoalSetResultV1>;
  threadGoalClear(params: ThreadGoalClearParamsV1): Promise<ThreadGoalClearResultV1>;
  scheduledTaskList(params: ScheduledTaskListParamsV1): Promise<ScheduledTaskListResultV1>;
  scheduledTaskCreate(params: ScheduledTaskCreateParamsV1): Promise<ScheduledTaskMutationResultV1>;
  scheduledTaskUpdate(params: ScheduledTaskUpdateParamsV1): Promise<ScheduledTaskMutationResultV1>;
  scheduledTaskDelete(params: ScheduledTaskDeleteParamsV1): Promise<ScheduledTaskDeleteResultV1>;
  respondServerRequest(params: {
    requestId: string;
    request: PendingServerRequestV1;
    response: ServerRequestResponseV1;
  }): Promise<void>;
  acceptSideSteer?(params: SteerParamsV1, correlation: {
    requestId: string; connectionId: string; hostId: "local"; commandId: string;
  }): Promise<{ afterAck(): Promise<void> } | null>;
  steer(params: SteerParamsV1): Promise<void>;
  interrupt(params: InterruptParamsV1): Promise<void>;
}

export interface DesktopRuntimeSourceResolverV1 {
  resolveLocalConnection(): Promise<DesktopRuntimeSourceConnectionV1 | null>;
  subscribe?(listener: () => void): DisposableV1;
}

export interface DesktopWindowServicesV1 {
  getPrimaryWindow(): unknown;
  getContextForWebContents(webContents: unknown): unknown;
}

export interface DesktopRuntimeSourceAdapterV1
  extends Omit<DesktopRuntimeSourceConnectionV1, "identity"> {}

export interface WindowServicesDesktopRuntimeSourceResolverOptionsV1 {
  getWindowServices(): unknown;
  adaptLocalConnection(connection: object): DesktopRuntimeSourceAdapterV1 | null;
}

/**
 * The only official-object traversal used by the stable facade. A
 * fingerprint-specific adapter receives the already-existing `"local"`
 * connection and must return the fixed allowlist above.
 */
export class WindowServicesDesktopRuntimeSourceResolverV1
implements DesktopRuntimeSourceResolverV1 {
  private readonly cache = new WeakMap<object, DesktopRuntimeSourceConnectionV1>();

  constructor(private readonly options: WindowServicesDesktopRuntimeSourceResolverOptionsV1) {}

  async resolveLocalConnection(): Promise<DesktopRuntimeSourceConnectionV1 | null> {
    const services = asRecord(this.options.getWindowServices());
    if (!services ||
      typeof services.getPrimaryWindow !== "function" ||
      typeof services.getContextForWebContents !== "function") {
      return null;
    }

    let primary: Record<string, unknown> | null;
    let context: Record<string, unknown> | null;
    try {
      primary = asRecord(services.getPrimaryWindow.call(services));
      if (!primary || !("webContents" in primary)) return null;
      context = asRecord(
        services.getContextForWebContents.call(services, primary.webContents),
      );
    } catch {
      return null;
    }
    const registry = asRecord(context?.appServerConnectionRegistry);
    if (!registry) return null;
    const getter = typeof registry.getMaybeConnection === "function"
      ? registry.getMaybeConnection
      : null;
    if (!getter) return null;

    let connection: unknown;
    try {
      connection = getter.call(registry, DESKTOP_LOCAL_HOST_ID);
    } catch {
      return null;
    }
    if ((typeof connection !== "object" || connection === null) &&
      typeof connection !== "function") {
      return null;
    }
    const identity = connection as object;
    const cached = this.cache.get(identity);
    if (cached) {
      try {
        return cached.isReady() ? cached : null;
      } catch {
        return null;
      }
    }
    let adapter: DesktopRuntimeSourceAdapterV1 | null;
    try {
      adapter = this.options.adaptLocalConnection(identity);
    } catch {
      return null;
    }
    if (!adapter) return null;
    const source: DesktopRuntimeSourceConnectionV1 = {
      identity,
      isReady: () => adapter.isReady(),
      registerVirtualListener: listener => adapter.registerVirtualListener(listener),
      projectBroadcast: (channel, payload) => adapter.projectBroadcast(channel, payload),
      ...(adapter.discoverActiveTasks
        ? { discoverActiveTasks: (knownTasks, observe) => adapter.discoverActiveTasks!(knownTasks, observe) }
        : {}),
      ...(adapter.projectList ? { projectList: () => adapter.projectList!() } : {}),
      ...(adapter.resolveThreadStartProject ? { resolveThreadStartProject: params => adapter.resolveThreadStartProject!(params) } : {}),
      threadList: params => adapter.threadList(params),
      threadRead: params => adapter.threadRead(params),
      ...(adapter.visualMobile ? { visualMobile: (method: TeamVisualMobileMethod, params: TeamVisualMobileParams, guard: TeamVisualSourceGuard) => adapter.visualMobile!(method, params, guard) } : {}),
      ...(adapter.visualMobileDecisionDirectory ? { visualMobileDecisionDirectory: (params: TeamVisualMobileDecisionDirectoryParams, guard: TeamVisualSourceGuard) => adapter.visualMobileDecisionDirectory!(params, guard) } : {}),
      ...(adapter.visualMobileDecision ? { visualMobileDecision: (method: TeamVisualMobileDecisionMethod, params: TeamVisualMobileDecisionParams, guard: TeamVisualSourceGuard) => adapter.visualMobileDecision!(method, params, guard) } : {}),
      ...(adapter.visualSource ? { visualSource: (method: TeamVisualSourceMethod, params: TeamVisualSourceParams, guard: TeamVisualSourceGuard) => adapter.visualSource!(method, params, guard) } : {}),
      ...(adapter.sideHistoryRead ? { sideHistoryRead: (params: TeamSideHistoryReadParamsV1) => adapter.sideHistoryRead!(params) } : {}),
      ...(adapter.sideHistoryContent ? { sideHistoryContent: (params: TeamSideHistoryContentParamsV1) => adapter.sideHistoryContent!(params) } : {}),
      threadStart: params => adapter.threadStart(params),
      threadRename: params => adapter.threadRename(params),
      threadArchive: params => adapter.threadArchive(params),
      ...(adapter.modelList ? { modelList: () => adapter.modelList!() } : {}),
      ...(adapter.modelSelectionGet ? { modelSelectionGet: params => adapter.modelSelectionGet!(params) } : {}),
      ...(adapter.modelSelectionSet ? { modelSelectionSet: params => adapter.modelSelectionSet!(params) } : {}),
      turnStart: params => adapter.turnStart(params),
      threadGoalGet: params => adapter.threadGoalGet(params),
      threadGoalSet: params => adapter.threadGoalSet(params),
      threadGoalClear: params => adapter.threadGoalClear(params),
      scheduledTaskList: params => adapter.scheduledTaskList(params),
      scheduledTaskCreate: params => adapter.scheduledTaskCreate(params),
      scheduledTaskUpdate: params => adapter.scheduledTaskUpdate(params),
      scheduledTaskDelete: params => adapter.scheduledTaskDelete(params),
      respondServerRequest: params => adapter.respondServerRequest(params),
      ...(adapter.acceptSideSteer ? { acceptSideSteer: (params: SteerParamsV1, correlation: Parameters<NonNullable<DesktopRuntimeSourceAdapterV1["acceptSideSteer"]>>[1]) => adapter.acceptSideSteer!(params, correlation) } : {}),
      steer: params => adapter.steer(params),
      interrupt: params => adapter.interrupt(params),
    };
    this.cache.set(identity, source);
    return source;
  }
}

const DESKTOP_CONTROL_ERROR_CODE_SET_V1 = new Set<string>(
  DESKTOP_CONTROL_ERROR_CODES_V1,
);

const AFTER_SNAPSHOT_ERROR_CODES_V1 = new Set<DesktopControlErrorCodeV1>([
  "RUNTIME_INSTANCE_MISMATCH",
  "APP_SERVER_INSTANCE_MISMATCH",
  "THREAD_NOT_FOUND",
  "TASK_NOT_FOUND",
  "TURN_NOT_ACTIVE",
  "STALE_TURN",
  "STALE_TASK",
  "STALE_SNAPSHOT",
  "EVENT_STREAM_CHANGED",
  "EVENT_CURSOR_EXPIRED",
  "BACKPRESSURE_OVERFLOW",
]);

const WHEN_READY_ERROR_CODES_V1 = new Set<DesktopControlErrorCodeV1>([
  "BRIDGE_NOT_READY",
  "WINDOW_SERVICES_UNAVAILABLE",
  "PRIMARY_WINDOW_UNAVAILABLE",
  "DESKTOP_CONTEXT_UNAVAILABLE",
  "LOCAL_CONNECTION_UNAVAILABLE",
  "LOCAL_CONNECTION_NOT_READY",
  "REMOTE_CONTROL_AUDIT_UNAVAILABLE",
  "BRIDGE_DISPOSED",
  "IDEMPOTENCY_LEDGER_FULL",
  "SOURCE_TIMEOUT",
]);

export function isDesktopControlErrorCodeV1(
  value: unknown,
): value is DesktopControlErrorCodeV1 {
  return typeof value === "string" && DESKTOP_CONTROL_ERROR_CODE_SET_V1.has(value);
}

export function desktopControlErrorShapeV1(
  code: DesktopControlErrorCodeV1,
  current: DesktopControlErrorCurrentV1 | null = null,
): DesktopControlErrorShapeV1 {
  if (code === "IDEMPOTENCY_RESULT_UNKNOWN") {
    return {
      code,
      message: code,
      retry: "same_command_id",
      dispatchOutcome: "unknown",
      current,
    };
  }
  if (code === "SOURCE_REJECTED") {
    return {
      code,
      message: code,
      retry: "never",
      dispatchOutcome: "rejected",
      current,
    };
  }
  if (code === "RESPONSE_TOO_LARGE") {
    return {
      code,
      message: code,
      retry: "never",
      // The source method has already returned before the transport can know
      // that its encoded response exceeds the frame limit. A write may
      // therefore have committed and must never be advertised as safe to
      // replay automatically.
      dispatchOutcome: "unknown",
      current,
    };
  }
  if (AFTER_SNAPSHOT_ERROR_CODES_V1.has(code)) {
    return {
      code,
      message: code,
      retry: "after_snapshot",
      dispatchOutcome: "not_dispatched",
      current,
    };
  }
  if (WHEN_READY_ERROR_CODES_V1.has(code)) {
    return {
      code,
      message: code,
      retry: "when_ready",
      dispatchOutcome: "not_dispatched",
      current,
    };
  }
  return {
    code,
    message: code,
    retry: "never",
    dispatchOutcome: "not_dispatched",
    current,
  };
}

export class DesktopRuntimeControlErrorV1 extends Error {
  readonly shape: DesktopControlErrorShapeV1;

  constructor(
    readonly code: DesktopControlErrorCodeV1,
    current: DesktopControlErrorCurrentV1 | null = null,
  ) {
    super(code);
    this.name = "DesktopRuntimeControlErrorV1";
    this.shape = desktopControlErrorShapeV1(code, current);
  }
}

function commandResultErrorShape(error: unknown): DesktopControlErrorShapeV1 {
  try {
    if (error instanceof DesktopRuntimeControlErrorV1) {
      return cloneJson(error.shape);
    }
    const code = (error as { code?: unknown })?.code;
    if (isDesktopControlErrorCodeV1(code)) {
      return desktopControlErrorShapeV1(code);
    }
  } catch {
    // Fall through to the conservative post-dispatch result below.
  }
  // Once an idempotency reservation exists, an unclassified failure can have
  // happened after the official write was dispatched. Never downgrade it to
  // INTERNAL_ERROR/not_dispatched, which could authorize an unsafe replay.
  return desktopControlErrorShapeV1("IDEMPOTENCY_RESULT_UNKNOWN");
}

function sourceFailureDiagnostic(error: unknown): Record<string, unknown> {
  const record = error !== null && typeof error === "object"
    ? error as Record<string, unknown>
    : null;
  const data = record?.data !== null && typeof record?.data === "object"
    ? record.data as Record<string, unknown>
    : null;
  const message = error instanceof Error ? error.message : "";
  const messageClass = [
    ["invalid_params", /invalid\s+params|invalid\s+request/i],
    ["missing_field", /missing\s+(?:required\s+)?field/i],
    ["unknown_field", /unknown\s+field|unknown\s+variant/i],
    ["thread_not_found", /thread[^\r\n]{0,64}not\s+found/i],
    ["thread_not_loaded", /thread[^\r\n]{0,64}not\s+loaded/i],
    ["rollout_not_found", /no\s+rollout\s+found\s+for\s+thread\s+id/i],
    ["invalid_thread_id", /invalid\s+thread\s+id/i],
    ["before_first_user_message", /before\s+first\s+user\s+message/i],
    ["turn_active", /turn[^\r\n]{0,64}(?:active|progress|running)/i],
    ["approval_policy", /approval/i],
    ["sandbox_policy", /sandbox/i],
  ].find(([, pattern]) => (pattern as RegExp).test(message))?.[0] ?? "other";
  return {
    sourceFailureCode: error instanceof DesktopRuntimeControlErrorV1
      ? error.code
      : typeof record?.code === "string" || typeof record?.code === "number"
        ? String(record.code).slice(0, 96)
        : error instanceof Error
          ? error.name.slice(0, 96)
          : null,
    sourceFailureJsonRpcCode:
      typeof record?.jsonRpcCode === "string" || typeof record?.jsonRpcCode === "number"
        ? String(record.jsonRpcCode).slice(0, 96)
        : null,
    sourceFailureMessageClass: messageClass,
    sourceFailureMessageSha256: message === ""
      ? null
      : createHash("sha256").update(message).digest("hex"),
    sourceFailureOwnKeys: record
      ? Object.keys(record).sort().slice(0, 24)
      : [],
    sourceFailureDataCode:
      typeof data?.code === "string" || typeof data?.code === "number"
        ? String(data.code).slice(0, 96)
        : null,
    sourceFailureDataKeys: data
      ? Object.keys(data).sort().slice(0, 24)
      : [],
  };
}

function definitiveSourceWriteFailure(
  error: unknown,
): DesktopRuntimeControlErrorV1 | null {
  if (
    error instanceof DesktopRuntimeControlErrorV1
    && error.code === "THREAD_NOT_FOUND"
  ) {
    return error;
  }
  const record = error !== null && typeof error === "object"
    ? error as Record<string, unknown>
    : null;
  const data = record?.data !== null && typeof record?.data === "object"
    ? record.data as Record<string, unknown>
    : null;
  const classifiedCodes = [record?.code, data?.code]
    .filter((value): value is string => typeof value === "string")
    .map(value => value.trim().toLowerCase().replace(/[-\s]+/g, "_"));
  const message = error instanceof Error ? error.message : "";
  if (
    classifiedCodes.includes("thread_not_found")
    || /thread[^\r\n]{0,64}not\s+found/i.test(message)
  ) {
    // The official app-server has explicitly rejected the write before a turn
    // could be created. This is a definitive outcome and is safe to retry with
    // a freshly listed thread; it must not poison the idempotency ledger as an
    // ambiguous post-dispatch result.
    return new DesktopRuntimeControlErrorV1("THREAD_NOT_FOUND");
  }
  return null;
}

export interface DesktopRuntimeControlApiOptionsV1 {
  sourceResolver: DesktopRuntimeSourceResolverV1;
  capabilities: DesktopCapabilitiesV1;
  onDiagnostic?(stage: string, detail: Record<string, unknown>): void;
  /**
   * Resident Runtime-owned receipt store shared by every Host/API generation.
   * Omit only when the API itself has the same lifetime as the desktop
   * Runtime.
   */
  commandResultStore?: DesktopRuntimeCommandResultStoreV1;
  /**
   * Returns an opaque, main-process-owned authorization generation. It is
   * captured when the typed Host session opens and compared by object identity
   * immediately before every mutation. The object never enters a wire DTO.
   */
  captureMutationAuthorization?(): object | null;
  onMutationAuthorizationRejected?(detail: {
    method: DesktopRuntimeMutationMethodV1;
    sessionAuthorizationPresent: boolean;
    currentAuthorizationPresent: boolean;
    authorizationMatches: boolean;
    authorizeMutationPresent: boolean;
  }): void;
  authorizeMutation?(request: DesktopRuntimeMutationAuthorizationRequestV1): boolean;
  /**
   * Rebinds mobile starts to the permission selection currently shown by the
   * desktop composer. Host-supplied values are only a transport fallback.
   */
  resolveExecutionPolicy?(request: {
    method: "thread.start" | "turn.start";
    threadId: string | null;
    requested: {
      approvalPolicy: DesktopApprovalPolicyV1;
      sandbox: DesktopSandboxModeV1;
    };
  }): {
    approvalPolicy: DesktopApprovalPolicyV1;
    sandbox: DesktopSandboxModeV1;
  };
  authorizeExecution?(request: {
    cwd: string | null;
    attachments: readonly LocalTurnAttachmentV1[];
  }): boolean | Promise<boolean>;
  now?: () => number;
  deadlineNow?: () => number;
  uuid?: () => UUID;
  sourceReadyPollMs?: number;
  sourceResolveTimeoutMs?: number;
  openSessionTimeoutMs?: number;
}

export type DesktopRuntimeMutationMethodV1 = DesktopCommandOperationV1;

export interface DesktopRuntimeMutationAuthorizationRequestV1 {
  authorization: object;
  method: DesktopRuntimeMutationMethodV1;
  commandId: UUID;
  execution: {
    cwd: string | null;
    approvalPolicy: DesktopApprovalPolicyV1;
    sandbox: DesktopSandboxModeV1;
    attachmentCount: number;
  } | null;
}

const UUID_PATTERN =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const U64_PATTERN = /^(0|[1-9][0-9]*)$/;
const SEMVER_PATTERN =
  /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/;
const MAX_U64 = 18_446_744_073_709_551_615n;

function fail(code: DesktopControlErrorCodeV1): never {
  throw new DesktopRuntimeControlErrorV1(code);
}

function asRecord(value: unknown): Record<string, any> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, any>
    : null;
}

function exactKeys(
  value: unknown,
  expected: readonly string[],
  code: DesktopControlErrorCodeV1 = "INVALID_INPUT",
): asserts value is Record<string, unknown> {
  const record = asRecord(value);
  if (!record) fail(code);
  const actual = Object.keys(record).sort();
  const wanted = [...expected].sort();
  if (actual.length !== wanted.length ||
    actual.some((key, index) => key !== wanted[index])) {
    fail(code);
  }
}

function utf8Bytes(value: string): number {
  return Buffer.byteLength(value, "utf8");
}

function assertString(
  value: unknown,
  minBytes: number,
  maxBytes: number,
  code: DesktopControlErrorCodeV1 = "INVALID_INPUT",
): asserts value is string {
  if (typeof value !== "string") fail(code);
  const bytes = utf8Bytes(value);
  if (bytes < minBytes || bytes > maxBytes) fail(code);
}

function assertUuid(value: unknown): asserts value is UUID {
  if (typeof value !== "string" || !UUID_PATTERN.test(value)) fail("INVALID_INPUT");
}

function parseU64(value: unknown): bigint {
  if (typeof value !== "string" || !U64_PATTERN.test(value)) fail("INVALID_INPUT");
  const parsed = BigInt(value);
  if (parsed > MAX_U64) fail("INVALID_INPUT");
  return parsed;
}

function assertInstanceParams(value: Record<string, unknown>): void {
  assertUuid(value.expectedRuntimeInstanceId);
  assertUuid(value.expectedAppServerInstanceId);
}

function assertTaskKey(value: unknown): asserts value is TaskKeyV1 {
  exactKeys(value, [
    "runtimeInstanceId",
    "appServerInstanceId",
    "hostId",
    "threadId",
    "turnId",
  ]);
  assertUuid(value.runtimeInstanceId);
  assertUuid(value.appServerInstanceId);
  if (value.hostId !== DESKTOP_LOCAL_HOST_ID) fail("INVALID_INPUT");
  assertString(value.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  assertString(value.turnId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
}

function assertControlTarget(value: unknown): asserts value is ControlTargetV1 {
  exactKeys(value, ["key", "expectedStreamId", "expectedControlRevision"]);
  assertTaskKey(value.key);
  assertUuid(value.expectedStreamId);
  parseU64(value.expectedControlRevision);
}

function incrementU64(value: U64): U64 {
  const next = parseU64(value) + 1n;
  if (next > MAX_U64) fail("INTERNAL_ERROR");
  return next.toString(10);
}

function decrementU64(value: U64): U64 {
  const current = parseU64(value);
  return (current > 0n ? current - 1n : 0n).toString(10);
}

function canonicalJson(value: unknown): string {
  if (value === null) return "null";
  if (typeof value === "string" || typeof value === "boolean") return JSON.stringify(value);
  if (typeof value === "number") {
    if (!Number.isFinite(value)) fail("INVALID_INPUT");
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) return `[${value.map(canonicalJson).join(",")}]`;
  const record = asRecord(value);
  if (!record) fail("INVALID_INPUT");
  return `{${Object.keys(record).sort().map(key =>
    `${JSON.stringify(key)}:${canonicalJson(record[key])}`).join(",")}}`;
}

function cloneJson<T>(value: T): T {
  return JSON.parse(canonicalJson(value)) as T;
}

function taskKeyString(key: TaskKeyV1): string {
  return [
    key.runtimeInstanceId,
    key.appServerInstanceId,
    key.hostId,
    key.threadId,
    key.turnId,
  ].join("\0");
}

function sameActiveTaskExceptCursor(
  left: ActiveTaskV1,
  right: ActiveTaskV1,
): boolean {
  const { lastEventCursor: _leftCursor, ...leftWithoutCursor } = left;
  const { lastEventCursor: _rightCursor, ...rightWithoutCursor } = right;
  return canonicalJson(leftWithoutCursor) === canonicalJson(rightWithoutCursor);
}

function taskKeysEqual(left: TaskKeyV1, right: TaskKeyV1): boolean {
  return taskKeyString(left) === taskKeyString(right);
}

function wait(ms: number): Promise<void> {
  return new Promise(resolve => {
    const timer = setTimeout(resolve, ms);
    timer.unref?.();
  });
}

function withTimeout<T>(promise: Promise<T>, timeoutMs: number): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(
      () => reject(new DesktopRuntimeControlErrorV1("SOURCE_TIMEOUT")),
      timeoutMs,
    );
    timer.unref?.();
    void promise.then(
      value => {
        clearTimeout(timer);
        resolve(value);
      },
      error => {
        clearTimeout(timer);
        reject(error);
      },
    );
  });
}

function safeIso(now: number): ISO8601 {
  return new Date(now).toISOString();
}

class VirtualWindowListenerV1 implements DesktopVirtualWindowListenerV1 {
  readonly id = -2147483001 as const;
  private destroyed = false;
  private readonly callbacks = new Set<() => void>();

  constructor(private readonly sink: (channel: string, payload: unknown) => void) {}

  send(channel: string, payload: unknown): void {
    if (this.destroyed) return;
    try {
      this.sink(channel, payload);
    } catch {
      // An official broadcast must never be able to unwind into the desktop.
    }
  }

  sendCritical(channel: string, payload: unknown): void {
    // The official desktop connection uses the critical delivery path for
    // server requests such as Computer Use approval. It has the same
    // process-local sink semantics as a regular broadcast; omitting this
    // method silently excluded approvals while notifications kept flowing.
    this.send(channel, payload);
  }

  isFocused(): boolean {
    // This process-local listener is never an interactive desktop surface.
    return false;
  }

  onFocusChanged(_callback: (focused: boolean) => void): DisposableV1 {
    // A virtual listener never gains focus, so no focus transition is emitted.
    return { dispose() {} };
  }

  isDestroyed(): boolean {
    return this.destroyed;
  }

  onDestroyed(callback: () => void): DisposableV1 {
    if (this.destroyed) {
      callback();
      return { dispose() {} };
    }
    this.callbacks.add(callback);
    return { dispose: () => this.callbacks.delete(callback) };
  }

  dispose(): void {
    if (this.destroyed) return;
    this.destroyed = true;
    for (const callback of this.callbacks) {
      try {
        callback();
      } catch {
        // Destruction is best-effort from the observer's perspective.
      }
    }
    this.callbacks.clear();
  }
}

interface ReplayEntry {
  event: DesktopEventV1;
  bytes: number;
  createdAtMs: number;
}

interface PendingNext {
  resolve(result: IteratorResult<DesktopEventV1, undefined>): void;
  reject(error: Error): void;
}

class DesktopEventStreamImplV1 implements DesktopEventStreamV1 {
  private queue: ReplayEntry[];
  private queueBytes: number;
  private pending: PendingNext | null = null;
  private closed = false;
  private failed: Error | null = null;

  constructor(
    readonly bootstrap: EventStreamBootstrapV1,
    replay: readonly ReplayEntry[],
    private readonly onClose: (stream: DesktopEventStreamImplV1) => void,
  ) {
    this.queue = [...replay];
    this.queueBytes = replay.reduce((total, entry) => total + entry.bytes, 0);
  }

  next(): Promise<IteratorResult<DesktopEventV1, undefined>> {
    if (this.failed) return Promise.reject(this.failed);
    if (this.queue.length > 0) {
      const entry = this.queue.shift()!;
      this.queueBytes -= entry.bytes;
      return Promise.resolve({ done: false, value: cloneJson(entry.event) });
    }
    if (this.closed) return Promise.resolve({ done: true, value: undefined });
    if (this.pending) {
      return Promise.reject(new DesktopRuntimeControlErrorV1("INVALID_INPUT"));
    }
    return new Promise((resolve, reject) => {
      this.pending = { resolve, reject };
    });
  }

  [Symbol.asyncIterator](): AsyncIterator<DesktopEventV1, undefined> {
    return this;
  }

  push(entry: ReplayEntry): void {
    if (this.closed || this.failed) return;
    if (this.pending) {
      const pending = this.pending;
      this.pending = null;
      pending.resolve({ done: false, value: cloneJson(entry.event) });
      return;
    }
    if (this.queue.length + 1 > DESKTOP_RUNTIME_CONTROL_LIMITS.consumerMaxEvents ||
      this.queueBytes + entry.bytes > DESKTOP_RUNTIME_CONTROL_LIMITS.consumerMaxBytes) {
      this.fail(new DesktopRuntimeControlErrorV1("BACKPRESSURE_OVERFLOW"));
      return;
    }
    this.queue.push(entry);
    this.queueBytes += entry.bytes;
  }

  async close(params: {
    reason: "adapter_stop" | "host_stop" | "resync";
  }): Promise<void> {
    exactKeys(params, ["reason"]);
    if (!["adapter_stop", "host_stop", "resync"].includes(params.reason)) fail("INVALID_INPUT");
    this.finish();
  }

  finish(): void {
    if (this.closed || this.failed) return;
    this.closed = true;
    this.queue = [];
    this.queueBytes = 0;
    const pending = this.pending;
    this.pending = null;
    pending?.resolve({ done: true, value: undefined });
    this.onClose(this);
  }

  fail(error: Error): void {
    if (this.closed || this.failed) return;
    this.failed = error;
    this.queue = [];
    this.queueBytes = 0;
    const pending = this.pending;
    this.pending = null;
    pending?.reject(error);
    this.onClose(this);
  }
}

interface IdempotencyEntry {
  clientInstanceId: UUID;
  commandId: UUID;
  operation: DesktopCommandOperationV1;
  hash: string;
  createdAtMs: number;
  settledAtMs: number | null;
  promise: Promise<unknown> | null;
  status: "in_flight" | "succeeded" | "failed";
  result: DesktopCommandResultPayloadV1 | null;
  error: DesktopControlErrorShapeV1 | null;
  payloadBytes: number;
  sideAcks?: Array<(session: DesktopRuntimeControlSessionImplV1, context: DesktopRuntimeLocalCallContextV1) => Promise<void>>;
}

interface DesktopRuntimeCommandResultStoreStateV1 {
  ledger: Map<string, IdempotencyEntry>;
  payloadBytes: number;
}

const DESKTOP_RUNTIME_COMMAND_RESULT_STORES_V1 =
  new WeakMap<
    DesktopRuntimeCommandResultStoreV1,
    DesktopRuntimeCommandResultStoreStateV1
  >();

/**
 * Opaque ownership token for the bounded command receipt ledger. Keeping the
 * map module-private prevents transport or Host code from mutating receipts.
 */
export class DesktopRuntimeCommandResultStoreV1 {
  constructor() {
    DESKTOP_RUNTIME_COMMAND_RESULT_STORES_V1.set(this, {
      ledger: new Map(),
      payloadBytes: 0,
    });
  }
}

function commandResultStoreState(
  store: DesktopRuntimeCommandResultStoreV1,
): DesktopRuntimeCommandResultStoreStateV1 {
  const state = DESKTOP_RUNTIME_COMMAND_RESULT_STORES_V1.get(store);
  if (!state) fail("INTERNAL_ERROR");
  return state;
}

interface RefreshBindingJob {
  attemptId: bigint;
  deadlineAtMs: number;
  ownerContext: DesktopRuntimeLocalCallContextV1 | undefined;
  promise: Promise<DesktopRuntimeSourceConnectionV1 | null>;
  committed: boolean;
}

function assertIso8601(value: unknown, nullable = false): asserts value is ISO8601 | null {
  if (nullable && value === null) return;
  if (typeof value !== "string" ||
    !/^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}Z$/.test(value) ||
    !Number.isFinite(Date.parse(value))) {
    fail("INVALID_INPUT");
  }
}

function assertCorrelation(
  value: unknown,
): asserts value is DesktopEventV1["correlation"] {
  exactKeys(value, ["threadId", "turnId", "itemId"]);
  for (const key of ["threadId", "turnId", "itemId"] as const) {
    const id = value[key];
    if (id !== null) assertString(id, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  }
}

function assertSourceTask(value: unknown): asserts value is DesktopRuntimeSourceActiveTaskV1 {
  exactKeys(value, [
    "threadId",
    "turnId",
    "phase",
    "waitingOnApproval",
    "waitingOnUserInput",
    "canSteer",
    "canInterrupt",
    "threadTitle",
    "workspaceLabel",
    "progressSummary",
    "activeProgressItems",
    "activeProgressItemsTruncated",
    "visibleAssistantTextTail",
    "visibleAssistantTextTruncated",
    "startedAt",
    "updatedAt",
  ]);
  assertString(value.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  assertString(value.turnId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  if (!["starting", "reasoning_summary", "agent_message", "command", "file_change",
    "mcp_tool", "plan", "waiting", "unknown"].includes(value.phase as string)) {
    fail("INVALID_INPUT");
  }
  for (const key of [
    "waitingOnApproval",
    "waitingOnUserInput",
    "canSteer",
    "canInterrupt",
    "activeProgressItemsTruncated",
    "visibleAssistantTextTruncated",
  ] as const) {
    if (typeof value[key] !== "boolean") fail("INVALID_INPUT");
  }
  const nullableStrings: Array<[unknown, number]> = [
    [value.threadTitle, DESKTOP_RUNTIME_CONTROL_LIMITS.maxThreadTitleUtf8Bytes],
    [value.workspaceLabel, DESKTOP_RUNTIME_CONTROL_LIMITS.maxWorkspaceLabelUtf8Bytes],
    [value.progressSummary, DESKTOP_RUNTIME_CONTROL_LIMITS.maxProgressSummaryUtf8Bytes],
  ];
  for (const [item, max] of nullableStrings) {
    if (item !== null) assertString(item, 0, max);
  }
  assertString(
    value.visibleAssistantTextTail,
    0,
    DESKTOP_RUNTIME_CONTROL_LIMITS.maxVisibleOutputTailUtf8Bytes,
  );
  if (!Array.isArray(value.activeProgressItems) ||
    value.activeProgressItems.length > DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveProgressItemsPerTask) {
    fail("INVALID_INPUT");
  }
  for (const item of value.activeProgressItems) {
    exactKeys(item, ["itemId", "kind", "state", "label", "startedAt", "updatedAt"]);
    assertString(item.itemId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (!["command", "file_change", "mcp_tool", "plan", "agent_message", "other"]
      .includes(item.kind as string)) {
      fail("INVALID_INPUT");
    }
    if (!["in_progress", "waiting", "completed", "failed"].includes(item.state as string)) {
      fail("INVALID_INPUT");
    }
    assertString(item.label, 0, DESKTOP_RUNTIME_CONTROL_LIMITS.maxProgressItemLabelUtf8Bytes);
    assertIso8601(item.startedAt, true);
    assertIso8601(item.updatedAt);
  }
  assertIso8601(value.startedAt, true);
  assertIso8601(value.updatedAt);
}

function assertSourceThread(value: unknown): asserts value is DesktopThreadV1 {
  const record = asRecord(value);
  if (!record) fail("INVALID_INPUT");
  exactKeys(value, [
    "threadId",
    ...(record.providerId === undefined ? [] : ["providerId"]),
    ...(record.sessionSourceId === undefined ? [] : ["sessionSourceId"]),
    ...(record.teamVisualReview === undefined ? [] : ["teamVisualReview"]),
    ...(record.teamVisualDecisions === undefined ? [] : ["teamVisualDecisions"]),
    "title",
    "preview",
    ...(record.projectName === undefined ? [] : ["projectName"]),
    ...(record.projectId === undefined ? [] : ["projectId"]),
    "createdAt",
    "updatedAt",
    "status",
    "archived",
    "activeTask",
  ]);
  if (record.teamVisualReview !== undefined) {
    exactKeys(record.teamVisualReview, ["schema", "available"]);
    const hint = record.teamVisualReview as Record<string, unknown>;
    if (hint.schema !== "team-visual-review-availability/v1" || hint.available !== true) fail("INVALID_INPUT");
  }
  if (record.teamVisualDecisions !== undefined) {
    exactKeys(record.teamVisualDecisions, ["schema", "available", "projectId"]);
    const hint = record.teamVisualDecisions as Record<string, unknown>;
    if (hint.schema !== "team-visual-decision-availability/v1" || hint.available !== true || typeof hint.projectId !== "string"
      || !/^[a-f0-9]{32}$/.test(hint.projectId)) fail("INVALID_INPUT");
  }
  assertString(value.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  if (record.providerId !== undefined) {
    assertString(record.providerId, 1, 128);
  }
  if (record.sessionSourceId !== undefined) {
    assertString(record.sessionSourceId, 1, 64);
  }
  if (value.title !== null) {
    assertString(
      value.title,
      0,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxThreadTitleUtf8Bytes,
    );
  }
  if (value.preview !== null) {
    assertString(
      value.preview,
      0,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxVisibleOutputTailUtf8Bytes,
    );
  }
  if (record.projectName !== undefined && record.projectName !== null) {
    assertString(
      record.projectName,
      0,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxThreadTitleUtf8Bytes,
    );
  }
  if (record.projectId !== undefined && record.projectId !== null) assertUuid(record.projectId);
  assertIso8601(value.createdAt);
  assertIso8601(value.updatedAt);
  if (!["idle", "running", "completed", "interrupted", "error"].includes(
    value.status as string,
  )) {
    fail("INVALID_INPUT");
  }
  if (typeof value.archived !== "boolean") fail("INVALID_INPUT");
  if (value.activeTask !== null && !asRecord(value.activeTask)) fail("INVALID_INPUT");
}

function assertSourceThreadMessage(
  value: unknown,
): asserts value is DesktopThreadMessageV1 {
  exactKeys(value, [
    "messageId",
    "threadId",
    "turnId",
    "role",
    "content",
    "createdAt",
    "streaming",
  ]);
  assertString(value.messageId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  assertString(value.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  if (value.turnId !== null) {
    assertString(value.turnId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  }
  if (!["user", "assistant"].includes(value.role as string)) fail("INVALID_INPUT");
  assertString(value.content, 0, DESKTOP_RUNTIME_CONTROL_LIMITS.maxPromptUtf8Bytes);
  assertIso8601(value.createdAt);
  if (typeof value.streaming !== "boolean") fail("INVALID_INPUT");
}

function assertThreadListResult(
  value: unknown,
  limit: number,
): asserts value is ThreadListResultV1 {
  exactKeys(value, ["data", "nextCursor"]);
  if (!Array.isArray(value.data) || value.data.length > limit) fail("INVALID_INPUT");
  for (const thread of value.data) assertSourceThread(thread);
  if (value.nextCursor !== null) assertString(value.nextCursor, 1, 4_096);
}

function assertMobileSideBody(value: unknown): void {
  exactKeys(value, ["byteLength", "sha256"]);
  if (!Number.isSafeInteger(value.byteLength) || Number(value.byteLength) < 0 || typeof value.sha256 !== "string" || !/^[a-f0-9]{64}$/.test(value.sha256)) fail("INVALID_INPUT");
}
function assertMobileSidePage(value: TeamMobileSideHistoryPage, request: TeamSideHistoryReadParamsV1): void {
  exactKeys(value, ["threadId", "items", "olderThan"]);
  if (value.threadId !== request.threadId || !Array.isArray(value.items) || value.items.length > 10) fail("INVALID_INPUT");
  let previous = 0; const ids = new Set<string>();
  for (const item of value.items) {
    exactKeys(item, ["id", "sequence", "nativeTurnId", "userMessageId", "assistantMessageId", "state", "input",
      ...(item.reply === undefined ? [] : ["reply"]), ...(item.failureCode === undefined ? [] : ["failureCode"])]);
    if (!/^[a-f0-9]{64}$/.test(item.id) || ids.has(item.id) || !Number.isSafeInteger(item.sequence) || item.sequence <= previous
      || request.before !== undefined && item.sequence >= request.before || !["queued", "dispatching", "accepted", "completed", "failed", "needs_recovery"].includes(item.state)) fail("INVALID_INPUT");
    ids.add(item.id); previous = item.sequence;
    [item.nativeTurnId, item.userMessageId, item.assistantMessageId].forEach(id => assertString(id, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes));
    assertMobileSideBody(item.input);
    if (item.state === "completed") { if (!item.reply) fail("INVALID_INPUT"); assertMobileSideBody(item.reply); }
    else if (item.reply !== undefined) fail("INVALID_INPUT");
    if (item.failureCode !== undefined && !/^[a-z][a-z0-9_]{0,95}$/.test(item.failureCode)) fail("INVALID_INPUT");
  }
  if (value.olderThan !== null && (!value.items.length || value.olderThan !== value.items[0].sequence)) fail("INVALID_INPUT");
}
function assertMobileSideContent(value: TeamMobileSideContent, request: TeamSideHistoryContentParamsV1): void {
  exactKeys(value, ["threadId", "id", "field", "offset", "nextOffset", "byteLength", "sha256", "dataBase64"]);
  assertMobileSideBody({ byteLength: value.byteLength, sha256: value.sha256 });
  if (value.threadId !== request.threadId || value.id !== request.id || value.field !== request.field || value.offset !== request.offset
    || value.sha256 !== request.expectedDigest || typeof value.dataBase64 !== "string" || value.dataBase64.length > 87_384) fail("INVALID_INPUT");
  const bytes = Buffer.from(value.dataBase64, "base64"), end = value.offset + bytes.length;
  if (bytes.length > 65_536 || bytes.toString("base64") !== value.dataBase64 || end > value.byteLength
    || (value.nextOffset === null ? end !== value.byteLength : !bytes.length || value.nextOffset !== end || end >= value.byteLength)) fail("INVALID_INPUT");
}

function assertThreadReadResult(
  value: unknown,
): asserts value is ThreadReadResultV1 {
  const record = asRecord(value);
  if (!record) fail("INVALID_INPUT");
  exactKeys(value, ["thread", "messages",
    ...(record.assetCandidates === undefined ? [] : ["assetCandidates"]),
    ...(record.latestTurnFailure === undefined ? [] : ["latestTurnFailure"])]);
  if (value.thread !== null) assertSourceThread(value.thread);
  if (!Array.isArray(value.messages)) fail("INVALID_INPUT");
  for (const message of value.messages) assertSourceThreadMessage(message);
  if (value.thread === null && value.messages.length !== 0) fail("INVALID_INPUT");
  if (value.latestTurnFailure !== undefined) {
    const error = asRecord(value.latestTurnFailure);
    if (!error || !value.thread || error.threadId !== value.thread.threadId) fail("INVALID_INPUT");
    const optional = ["message", "code", "requestId", "httpStatus", "codexErrorInfo"];
    exactKeys(error, ["threadId", "turnId", ...optional.filter(key => error[key] !== undefined)]);
    assertString(error.turnId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (error.message !== undefined) assertString(error.message, 1, 65_536);
    for (const key of ["code", "requestId", "codexErrorInfo"]) {
      if (error[key] !== undefined && (typeof error[key] !== "string" || !/^[A-Za-z0-9._:-]{1,128}$/.test(error[key] as string))) fail("INVALID_INPUT");
    }
    if (error.httpStatus !== undefined && (typeof error.httpStatus !== "number" || !Number.isInteger(error.httpStatus) || error.httpStatus < 100 || error.httpStatus > 599)) fail("INVALID_INPUT");
  }
  if (value.assetCandidates !== undefined) {
    if (!Array.isArray(value.assetCandidates) || value.assetCandidates.length > 20) {
      fail("INVALID_INPUT");
    }
    for (const candidate of value.assetCandidates) {
      const candidateRecord = asRecord(candidate);
      if (!candidateRecord) fail("INVALID_INPUT");
      exactKeys(candidate, [
        "localPath",
        ...(candidateRecord.authorityRoot === undefined ? [] : ["authorityRoot"]),
        ...(candidateRecord.turnId === undefined ? [] : ["turnId"]),
      ]);
      assertString(
        candidate.localPath,
        1,
        DESKTOP_RUNTIME_CONTROL_LIMITS.maxLocalPathUtf8Bytes,
      );
      if (!isAbsolute(candidate.localPath)) fail("INVALID_INPUT");
      if (candidateRecord.authorityRoot !== undefined) {
        assertString(
          candidateRecord.authorityRoot,
          1,
          DESKTOP_RUNTIME_CONTROL_LIMITS.maxLocalPathUtf8Bytes,
        );
        if (!isAbsolute(candidateRecord.authorityRoot)) fail("INVALID_INPUT");
      }
      if (candidateRecord.turnId !== undefined && candidateRecord.turnId !== null) {
        assertString(
          candidateRecord.turnId,
          1,
          DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes,
        );
      }
    }
  }
}

function assertThreadGoal(value: unknown): asserts value is ThreadGoalV1 {
  exactKeys(value, [
    "threadId",
    "objective",
    "status",
    "tokenBudget",
    "tokensUsed",
    "timeUsedSeconds",
    "createdAt",
    "updatedAt",
  ]);
  assertString(value.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  assertString(
    value.objective,
    1,
    DESKTOP_RUNTIME_CONTROL_LIMITS.maxGoalObjectiveUtf8Bytes,
  );
  if (![
    "active",
    "paused",
    "blocked",
    "usageLimited",
    "budgetLimited",
    "complete",
  ].includes(value.status as string)) fail("INVALID_INPUT");
  for (const number of [
    value.tokensUsed,
    value.timeUsedSeconds,
    value.createdAt,
    value.updatedAt,
  ]) {
    if (typeof number !== "number" || !Number.isSafeInteger(number) || number < 0) {
      fail("INVALID_INPUT");
    }
  }
  if (
    value.tokenBudget !== null
    && (typeof value.tokenBudget !== "number"
      || !Number.isSafeInteger(value.tokenBudget)
      || value.tokenBudget <= 0)
  ) fail("INVALID_INPUT");
}

function assertScheduledTask(value: unknown): asserts value is ScheduledTaskV1 {
  exactKeys(value, [
    "id", "kind", "name", "prompt", "status", "rrule", "targetThreadId",
    "cwds", "nextRunAt", "lastRunAt", "createdAt", "updatedAt",
  ]);
  assertString(value.id, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  if (value.kind !== "cron" && value.kind !== "heartbeat") fail("INVALID_INPUT");
  assertString(value.name, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxScheduledTaskNameUtf8Bytes);
  assertString(value.prompt, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxPromptUtf8Bytes);
  assertString(value.rrule, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxScheduleUtf8Bytes);
  if (value.status !== "ACTIVE" && value.status !== "PAUSED") fail("INVALID_INPUT");
  if (!Array.isArray(value.cwds) || value.cwds.length > 32) fail("INVALID_INPUT");
  for (const cwd of value.cwds) {
    assertString(cwd, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxLocalPathUtf8Bytes);
    if (!isAbsolute(cwd)) fail("INVALID_INPUT");
  }
  if (value.targetThreadId !== null) {
    assertString(value.targetThreadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  }
  for (const number of [value.nextRunAt, value.lastRunAt]) {
    if (number !== null && (typeof number !== "number" || !Number.isSafeInteger(number) || number < 0)) {
      fail("INVALID_INPUT");
    }
  }
  for (const number of [value.createdAt, value.updatedAt]) {
    if (typeof number !== "number" || !Number.isSafeInteger(number) || number < 0) fail("INVALID_INPUT");
  }
}

function assertSourceStateChange(
  value: unknown,
): asserts value is DesktopRuntimeSourceStateChangeV1 {
  const record = asRecord(value);
  if (!record || typeof record.type !== "string") fail("INVALID_INPUT");
  if (record.type === "task_upsert") {
    exactKeys(record, ["type", "task"]);
    assertSourceTask(record.task);
    return;
  }
  if (record.type === "task_remove") {
    exactKeys(record, ["type", "threadId", "turnId", "terminalStatus"]);
    assertString(record.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    assertString(record.turnId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (!["success", "error", "interrupted", "unknown"].includes(
      record.terminalStatus as string,
    )) {
      fail("INVALID_INPUT");
    }
    return;
  }
  if (record.type === "discovery_changed") {
    exactKeys(record, [
      "type",
      "completeness",
      "incompleteReason",
      "activeTaskTotal",
      "activeTasksTruncated",
    ]);
    if (!["complete", "observed_only", "unavailable"].includes(
      record.completeness as string,
    )) {
      fail("INVALID_INPUT");
    }
    if (![null, "active_discovery_binding_unsupported", "active_task_limit_exceeded",
      "thread_read_failed", "reconciling", "source_unavailable"]
      .includes(record.incompleteReason as SnapshotIncompleteReasonV1)) {
      fail("INVALID_INPUT");
    }
    parseU64(record.activeTaskTotal);
    if (typeof record.activeTasksTruncated !== "boolean") fail("INVALID_INPUT");
    return;
  }
  fail("INVALID_INPUT");
}

function assertSourceEvent(value: unknown): asserts value is DesktopRuntimeSourceEventV1 {
  const record = asRecord(value);
  if (!record || typeof record.kind !== "string") fail("INVALID_INPUT");
  if (record.kind === "connection_state") {
    exactKeys(record, ["kind", "state", "error"]);
    if (!["connecting", "ready", "disconnected", "failed"].includes(
      record.state as string,
    )) {
      fail("INVALID_INPUT");
    }
    if (record.error !== null) assertString(record.error, 0, 512);
    return;
  }
  if (record.kind === "notification") {
    exactKeys(record, ["kind", "method", "params"]);
    assertString(record.method, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    canonicalJson(record.params);
    return;
  }
  if (record.kind === "server_request") {
    exactKeys(record, ["kind", "requestId", "method", "params"]);
    assertString(record.requestId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    assertString(record.method, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    canonicalJson(record.params);
    return;
  }
  fail("INVALID_INPUT");
}

interface TaskControlAuthorityV1 {
  revision: U64;
  state: TaskControlStateV1;
  sourceCanSteer: boolean;
  sourceCanInterrupt: boolean;
}

interface TerminalTaskTombstoneV1 {
  removedAtMs: number;
  terminalStatus: "success" | "error" | "interrupted" | "unknown";
}

function materializeSourceTask(
  value: DesktopRuntimeSourceActiveTaskV1,
  runtimeInstanceId: UUID,
  appServerInstanceId: UUID,
  cursor: EventCursorV1 | null,
  authority: TaskControlAuthorityV1,
  capabilities: Pick<DesktopCapabilitiesV1, "steer" | "interrupt">,
): ActiveTaskV1 {
  assertSourceTask(value);
  const controlsIdle = authority.state === "idle";
  return cloneJson({
    key: {
      runtimeInstanceId,
      appServerInstanceId,
      hostId: DESKTOP_LOCAL_HOST_ID,
      threadId: value.threadId,
      turnId: value.turnId,
    },
    controlRevision: authority.revision,
    controlState: authority.state,
    phase: value.phase,
    waitingOnApproval: value.waitingOnApproval,
    waitingOnUserInput: value.waitingOnUserInput,
    canSteer: controlsIdle && authority.sourceCanSteer && capabilities.steer,
    canInterrupt:
      controlsIdle && authority.sourceCanInterrupt && capabilities.interrupt,
    threadTitle: value.threadTitle,
    workspaceLabel: value.workspaceLabel,
    progressSummary: value.progressSummary,
    activeProgressItems: value.activeProgressItems,
    activeProgressItemsTruncated: value.activeProgressItemsTruncated,
    visibleAssistantTextTail: value.visibleAssistantTextTail,
    visibleAssistantTextTruncated: value.visibleAssistantTextTruncated,
    startedAt: value.startedAt,
    updatedAt: value.updatedAt,
    lastEventCursor: cursor,
  } satisfies ActiveTaskV1);
}

function defaultStartingSourceTask(
  threadId: string,
  turnId: string,
  now: ISO8601,
): DesktopRuntimeSourceActiveTaskV1 {
  return {
    threadId,
    turnId,
    phase: "starting",
    waitingOnApproval: false,
    waitingOnUserInput: false,
    canSteer: true,
    canInterrupt: true,
    threadTitle: null,
    workspaceLabel: null,
    progressSummary: null,
    activeProgressItems: [],
    activeProgressItemsTruncated: false,
    visibleAssistantTextTail: "",
    visibleAssistantTextTruncated: false,
    startedAt: now,
    updatedAt: now,
  };
}

export class DesktopRuntimeControlApiImplV1 implements DesktopRuntimeControlApiV1 {
  readonly contract = DESKTOP_RUNTIME_CONTROL_CONTRACT;
  readonly apiVersion = DESKTOP_RUNTIME_CONTROL_API_VERSION;
  readonly runtimeInstanceId: UUID;

  private readonly now: () => number;
  private readonly deadlineNow: () => number;
  private readonly uuid: () => UUID;
  private readonly capabilities: DesktopCapabilitiesV1;
  private readonly commandResultStore: DesktopRuntimeCommandResultStoreV1;
  private source: DesktopRuntimeSourceConnectionV1 | null = null;
  private appServerInstanceId: UUID | null = null;
  private streamId: UUID | null = null;
  private sequence = 0n;
  private registryRevision: U64 = "1";
  private completeness: ActiveTaskDiscoveryV1 = "unavailable";
  private incompleteReason: SnapshotIncompleteReasonV1 = "source_unavailable";
  private activeTasksTruncated = false;
  private declaredActiveTaskTotal: U64 = "0";
  private readonly activeTasks = new Map<string, ActiveTaskV1>();
  private readonly pendingServerRequests = new Map<string, PendingServerRequestV1>();
  private readonly overflowActiveTasks = new Map<string, ActiveTaskV1>();
  private readonly untrackedOverflowTaskKeys = new Set<string>();
  private readonly threadEventGenerations = new Map<string, bigint>();
  private nextThreadEventGeneration = 0n;
  private readonly taskControlAuthorities = new Map<string, TaskControlAuthorityV1>();
  private readonly terminalTaskTombstones =
    new Map<string, TerminalTaskTombstoneV1>();
  private inFlightTerminalTombstoneProtections = 0;
  private replay: ReplayEntry[] = [];
  private replayBytes = 0;
  private listener: VirtualWindowListenerV1 | null = null;
  private listenerRegistration: DisposableV1 | null = null;
  private readonly ownedListeners = new Set<VirtualWindowListenerV1>();
  private eventStream: DesktopEventStreamImplV1 | null = null;
  private session: DesktopRuntimeControlSessionImplV1 | null = null;
  private resolverSubscription: DisposableV1 | null = null;
  private replacementPoll: NodeJS.Timeout | null = null;
  private nextDiscoveryAtMs: number | null = null;
  private disposed = false;
  private refreshJob: RefreshBindingJob | null = null;
  private nextRefreshAttemptId = 0n;
  private committedRefreshAttemptId = 0n;
  private reconciliationPromise: Promise<void> | null = null;
  private reconciliationIdentity: object | null = null;
  private lastModelSourceTransitionId: string | null = null;
  private terminalModelPreference: {
    model: string;
    reasoningEffort?: "low" | "medium" | "high" | "xhigh";
    revision: bigint;
  } | null = null;
  private readonly generatedAssetAnnouncements = new Set<string>();

  constructor(private readonly options: DesktopRuntimeControlApiOptionsV1) {
    this.now = options.now ?? Date.now;
    this.deadlineNow = options.deadlineNow ?? Date.now;
    this.uuid = options.uuid ?? randomUUID;
    this.commandResultStore =
      options.commandResultStore ?? new DesktopRuntimeCommandResultStoreV1();
    this.runtimeInstanceId = this.checkedUuid();
    this.capabilities = cloneJson(options.capabilities);
    this.assertCapabilities();
    for (const duration of [
      options.sourceReadyPollMs,
      options.sourceResolveTimeoutMs,
      options.openSessionTimeoutMs,
    ]) {
      if (
        duration !== undefined
        && (!Number.isSafeInteger(duration) || duration <= 0)
      ) {
        fail("INTERNAL_ERROR");
      }
    }
    this.resolverSubscription = options.sourceResolver.subscribe?.(() => {
      void this.refreshBinding().catch(() => undefined);
    }) ?? null;
    this.replacementPoll = setInterval(() => {
      void this.refreshBinding().catch(() => undefined);
    }, DESKTOP_RUNTIME_BINDING_FALLBACK_POLL_MS);
    this.replacementPoll.unref?.();
  }

  async openSession(
    params: OpenDesktopSessionParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopRuntimeControlSessionV1> {
    exactKeys(params, ["clientInstanceId", "clientName", "clientVersion"]);
    assertUuid(params.clientInstanceId);
    if (params.clientName !== "codex-mobile-host") fail("INVALID_INPUT");
    assertString(
      params.clientVersion,
      1,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxClientVersionUtf8Bytes,
    );
    if (!SEMVER_PATTERN.test(params.clientVersion)) fail("INVALID_INPUT");
    if (this.disposed) fail("BRIDGE_DISPOSED");
    if (this.session) fail("SESSION_ALREADY_OPEN");

    const timeoutMs =
      this.options.openSessionTimeoutMs ?? DESKTOP_RUNTIME_CONTROL_LIMITS.openSessionTimeoutMs;
    const callContext = this.deriveCallContext(context, timeoutMs);
    const deadline = callContext.deadlineAtMs;
    let source: DesktopRuntimeSourceConnectionV1 | null = null;
    do {
      this.assertCallCurrent(callContext);
      try {
        source = await this.refreshBinding(callContext, timeoutMs);
      } catch (error) {
        if (
          !(error instanceof DesktopRuntimeControlErrorV1)
          || error.code !== "SOURCE_TIMEOUT"
        ) {
          throw error;
        }
        const remaining = deadline - this.deadlineNow();
        if (remaining <= 0) throw error;
        await wait(Math.min(
          this.options.sourceReadyPollMs ?? 100,
          remaining,
        ));
        continue;
      }
      if (source) break;
      const remaining = deadline - this.deadlineNow();
      if (remaining <= 0) break;
      await wait(Math.min(
        this.options.sourceReadyPollMs ?? 100,
        remaining,
      ));
    } while (!this.disposed);
    this.assertCallCurrent(callContext);
    if (!source || !this.appServerInstanceId || !this.streamId) fail("BRIDGE_NOT_READY");

    const session = new DesktopRuntimeControlSessionImplV1(
      this,
      cloneJson(params),
      this.options.captureMutationAuthorization?.() ?? null,
    );
    this.session = session;
    return session;
  }

  /** Local desktop shutdown only; not exposed on the mobile control contract. */
  async interruptObservedTurnsForRestart(
    turns: readonly { threadId: string; turnId: string }[],
    timeoutMs = 3_000,
  ): Promise<{ requested: number; failed: number }> {
    if (this.disposed || turns.length === 0) return { requested: 0, failed: turns.length };
    const deadline = Date.now() + timeoutMs;
    const source = await this.refreshBinding(undefined, timeoutMs);
    if (!source || !this.appServerInstanceId || !this.streamId) return { requested: 0, failed: turns.length };
    const appServerInstanceId = this.appServerInstanceId;
    const streamId = this.streamId;
    const results = await Promise.allSettled(turns.slice(0, 256).map(async turn => {
      if (this.source !== source || this.appServerInstanceId !== appServerInstanceId || !source.isReady()) {
        fail("EVENT_STREAM_CHANGED");
      }
      const activeTask = [...this.activeTasks.values()].find(candidate =>
        candidate.key.threadId === turn.threadId && candidate.key.turnId === turn.turnId,
      );
      await withTimeout(source.interrupt({
        commandId: this.checkedUuid(),
        target: {
          key: { runtimeInstanceId: this.runtimeInstanceId, appServerInstanceId, hostId: "local", ...turn },
          expectedStreamId: streamId,
          // Interrupts must use the latest authority fence.  A fixed initial
          // revision is rejected after any progress event and leaves the
          // pre-quit turn looking active in the next process.
          expectedControlRevision: activeTask?.controlRevision ?? "1",
        },
      }), Math.max(1, deadline - Date.now()));
    }));
    const requested = results.filter(result => result.status === "fulfilled").length;
    // An interrupt ACK is not a completion notification. Never synthesize a
    // successful terminal event; startup recovery owns any unacknowledged turn.
    return { requested, failed: turns.length - requested };
  }

  async dispose(): Promise<void> {
    if (this.disposed) return;
    this.disposed = true;
    this.refreshJob = null;
    this.nextRefreshAttemptId += 1n;
    await this.session?.close({ reason: "desktop_quit" }).catch(() => undefined);
    this.session = null;
    this.rotateSource(null);
    for (const listener of this.ownedListeners) {
      listener.dispose();
    }
    this.ownedListeners.clear();
    this.resolverSubscription?.dispose();
    this.resolverSubscription = null;
    if (this.replacementPoll) clearInterval(this.replacementPoll);
    this.replacementPoll = null;
  }

  async refreshBinding(
    context?: DesktopRuntimeLocalCallContextV1,
    maximumDurationMs: number = DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
  ): Promise<DesktopRuntimeSourceConnectionV1 | null> {
    if (this.disposed) return null;
    const callerDeadline = this.callDeadline(context, maximumDurationMs);
    for (;;) {
      this.remainingUntilDeadline(callerDeadline, context);
      if (this.disposed) return null;
      let job = this.refreshJob;
      if (
        !job
        || job.deadlineAtMs <= this.deadlineNow()
        || !this.isRefreshOwnerCurrent(job)
      ) {
        if (job && this.refreshJob === job) this.refreshJob = null;
        job = this.startRefreshJob(context, callerDeadline);
      }
      let candidate: DesktopRuntimeSourceConnectionV1 | null;
      try {
        candidate = await withTimeout(
          job.promise,
          this.remainingUntilDeadline(callerDeadline, context),
        );
      } catch (error) {
        if (this.refreshJob === job) this.refreshJob = null;
        if (
          error instanceof DesktopRuntimeControlErrorV1
          && error.code === "SOURCE_TIMEOUT"
        ) {
          throw error;
        }
        fail("SOURCE_TIMEOUT");
      }
      const resolvedAtMs = this.deadlineNow();
      if (
        !Number.isSafeInteger(resolvedAtMs)
        || resolvedAtMs >= callerDeadline
        || resolvedAtMs >= job.deadlineAtMs
      ) {
        if (this.refreshJob === job) this.refreshJob = null;
        fail("SOURCE_TIMEOUT");
      }
      this.assertCallCurrent(context);
      if (this.disposed) return null;
      if (job.committed) {
        if (job.attemptId === this.committedRefreshAttemptId) {
          const committed = this.source;
          await this.awaitCurrentReconciliation(
            committed,
            callerDeadline,
            context,
          );
          return committed?.identity === this.source?.identity
            ? this.source
            : null;
        }
        continue;
      }
      if (
        this.refreshJob !== job
        || !this.isRefreshOwnerCurrent(job)
        || job.attemptId <= this.committedRefreshAttemptId
      ) {
        continue;
      }
      this.refreshJob = null;
      this.committedRefreshAttemptId = job.attemptId;
      job.committed = true;
      const committed = this.commitResolvedSource(candidate);
      await this.awaitCurrentReconciliation(
        committed,
        callerDeadline,
        context,
      );
      return committed?.identity === this.source?.identity
        ? this.source
        : null;
    }
  }

  /**
   * Announces the already-committed desktop model-source switch without
   * tearing down the resident Host event stream. Mobile clients immediately
   * discard the old provider catalogue and perform an authoritative refresh;
   * the desktop process restart, when one is required, owns the later runtime
   * continuity change. Rotating here used to race delivery of this one event
   * and incorrectly turned a model switch into a Host-fatal failure.
   */
  notifyModelSourceChanged(change: {
    transitionId: string;
    from: string;
    to: string;
    reconnectRequired: boolean;
  }): boolean {
    exactKeys(change, ["transitionId", "from", "to", "reconnectRequired"]);
    assertString(change.transitionId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    assertString(change.from, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    assertString(change.to, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (typeof change.reconnectRequired !== "boolean") fail("INVALID_INPUT");
    if (
      this.disposed
      || !this.source
      || !this.appServerInstanceId
      || !this.streamId
      || !this.eventStream
      || change.from === change.to
      || this.lastModelSourceTransitionId === change.transitionId
    ) return false;
    this.lastModelSourceTransitionId = change.transitionId;
    this.appendEvent({
      kind: "bridge_state",
      change: {
        type: "model_source_changed",
        transitionId: change.transitionId,
        from: change.from,
        to: change.to,
        reconnectRequired: change.reconnectRequired,
      },
    }, {
      threadId: null,
      turnId: null,
      itemId: null,
    });
    return true;
  }

  /**
   * Wakes the resident Host as soon as a desktop-generated asset has been
   * durably committed to the local conversation asset ledger.  The event is
   * identity-only: image/document bytes stay in the authenticated local asset
   * path and are never embedded in the runtime event stream.
   */
  notifyGeneratedAssetMaterialized(change: {
    threadId: string;
    turnId: string | null;
    assetSha256: string;
  }): boolean {
    exactKeys(change, ["threadId", "turnId", "assetSha256"]);
    assertString(change.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (change.turnId !== null) {
      assertString(change.turnId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    }
    if (!/^[0-9a-f]{64}$/.test(change.assetSha256)) fail("INVALID_INPUT");
    const identity = `${change.threadId}\0${change.turnId ?? ""}\0${change.assetSha256}`;
    if (
      this.disposed
      || !this.source
      || !this.appServerInstanceId
      || !this.streamId
      || !this.eventStream
      || this.generatedAssetAnnouncements.has(identity)
    ) return false;
    this.generatedAssetAnnouncements.add(identity);
    while (this.generatedAssetAnnouncements.size > 4_096) {
      const oldest = this.generatedAssetAnnouncements.values().next().value;
      if (typeof oldest !== "string") break;
      this.generatedAssetAnnouncements.delete(oldest);
    }
    this.appendEvent({
      kind: "bridge_state",
      change: {
        type: "generated_asset_materialized",
        threadId: change.threadId,
        turnId: change.turnId,
        assetSha256: change.assetSha256,
      },
    }, {
      threadId: change.threadId,
      turnId: change.turnId,
      itemId: null,
    });
    return true;
  }

  private startRefreshJob(
    ownerContext: DesktopRuntimeLocalCallContextV1 | undefined,
    callerDeadline: number,
  ): RefreshBindingJob {
    const attemptId = this.nextRefreshAttemptId + 1n;
    this.nextRefreshAttemptId = attemptId;
    const deadlineAtMs = Math.min(
      callerDeadline,
      this.callDeadline(
        ownerContext,
        this.options.sourceResolveTimeoutMs
          ?? DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
      ),
    );
    const promise = withTimeout(
      Promise.resolve().then(
        () => this.options.sourceResolver.resolveLocalConnection(),
      ),
      this.remainingUntilDeadline(deadlineAtMs, ownerContext),
    );
    const job: RefreshBindingJob = {
      attemptId,
      deadlineAtMs,
      ownerContext,
      promise,
      committed: false,
    };
    this.refreshJob = job;
    return job;
  }

  private isRefreshOwnerCurrent(job: RefreshBindingJob): boolean {
    if (!job.ownerContext) return true;
    try {
      this.assertCallCurrent(job.ownerContext);
      return true;
    } catch {
      return false;
    }
  }

  private commitResolvedSource(
    next: DesktopRuntimeSourceConnectionV1 | null,
  ): DesktopRuntimeSourceConnectionV1 | null {
    if (this.disposed) return null;
    if (next && next.identity === this.source?.identity) {
      if (
        this.nextDiscoveryAtMs !== null
        && this.safeNowMs() >= this.nextDiscoveryAtMs
      ) {
        this.scheduleReconciliation(next);
      }
      return this.source;
    }
    if (!next && !this.source) return null;
    this.rotateSource(next);
    if (!next || this.source?.identity !== next.identity) return null;
    this.scheduleReconciliation(next);
    return this.source?.identity === next.identity ? this.source : null;
  }

  private scheduleReconciliation(next: DesktopRuntimeSourceConnectionV1): void {
    if (
      this.reconciliationPromise
      && this.reconciliationIdentity === next.identity
    ) {
      return;
    }
    const promise = this.reconcileActiveTasks(next);
    this.reconciliationPromise = promise;
    this.reconciliationIdentity = next.identity;
    void promise.finally(() => {
      if (this.reconciliationPromise === promise) {
        this.reconciliationPromise = null;
        this.reconciliationIdentity = null;
      }
    }).catch(() => undefined);
  }

  private async awaitCurrentReconciliation(
    source: DesktopRuntimeSourceConnectionV1 | null,
    callerDeadline: number,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<void> {
    const reconciliation = this.reconciliationPromise;
    if (
      !source
      || !reconciliation
      || this.reconciliationIdentity !== source.identity
    ) {
      return;
    }
    await withTimeout(
      reconciliation,
      this.remainingUntilDeadline(callerDeadline, context),
    );
    this.remainingUntilDeadline(callerDeadline, context);
  }

  private async reconcileActiveTasks(
    next: DesktopRuntimeSourceConnectionV1,
  ): Promise<void> {
    const baselineIdentity = next.identity;
    this.nextDiscoveryAtMs = null;
    if (next.discoverActiveTasks) {
      try {
        for (
          let retry = 0;
          retry <= DESKTOP_RUNTIME_CONTROL_LIMITS.reconciliationMaxReadRetries;
          retry += 1
        ) {
          const baselineThreadGenerations =
            new Map(this.threadEventGenerations);
          const knownTasks = [...this.activeTasks.values(), ...this.overflowActiveTasks.values()]
            .map(task => ({ threadId: task.key.threadId, turnId: task.key.turnId }));
          const discovery = await withTimeout(
            next.discoverActiveTasks(knownTasks, detail => {
              this.options.onDiagnostic?.("active_discovery_known_turns", detail);
            }),
            DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
          );
          if (this.disposed || this.source?.identity !== baselineIdentity) return;
          const unstableThreadIds = this.changedThreadIdsSince(
            baselineThreadGenerations,
          );
          if (unstableThreadIds.size === 0) {
            this.applyDiscovery(discovery);
            break;
          }
          if (retry === DESKTOP_RUNTIME_CONTROL_LIMITS.reconciliationMaxReadRetries) {
            // Reconcile every stable thread from the final read, but preserve
            // live state for the threads that changed while that read was in
            // flight. This prevents unrelated busy threads from starving the
            // whole registry without manufacturing terminal absence.
            this.applyDiscovery(discovery, unstableThreadIds);
            break;
          }
        }
      } catch {
        if (!this.disposed && this.source?.identity === baselineIdentity) {
          if (this.updateDiscovery(
            "observed_only",
            this.overflowActiveTasks.size > 0
              ? "active_task_limit_exceeded"
              : "thread_read_failed",
            this.activeTasksTruncated,
            this.declaredActiveTaskTotal,
          )) {
            this.appendDiscoveryStateEvent();
          }
        }
      } finally {
        if (!this.disposed && this.source?.identity === baselineIdentity) {
          this.nextDiscoveryAtMs =
            this.safeNowMs() + DESKTOP_RUNTIME_CONTROL_LIMITS.reconciliationIntervalMs;
        }
      }
    } else {
      if (!this.disposed && this.updateDiscovery(
        "unavailable",
        "active_discovery_binding_unsupported",
        false,
        "0",
      )) {
        this.appendDiscoveryStateEvent();
      }
      this.nextDiscoveryAtMs = null;
    }
  }

  private rotateSource(next: DesktopRuntimeSourceConnectionV1 | null): void {
    this.eventStream?.fail(new DesktopRuntimeControlErrorV1("EVENT_STREAM_CHANGED"));
    this.eventStream = null;
    this.listenerRegistration?.dispose();
    this.listenerRegistration = null;
    if (this.listener) {
      this.listener.dispose();
      this.ownedListeners.delete(this.listener);
    }
    this.listener = null;
    this.source = null;
    this.appServerInstanceId = null;
    this.streamId = null;
    this.sequence = 0n;
    this.registryRevision = "1";
    this.completeness = "unavailable";
    this.incompleteReason = "source_unavailable";
    this.activeTasksTruncated = false;
    this.declaredActiveTaskTotal = "0";
    this.activeTasks.clear();
    this.pendingServerRequests.clear();
    this.overflowActiveTasks.clear();
    this.untrackedOverflowTaskKeys.clear();
    this.threadEventGenerations.clear();
    this.nextThreadEventGeneration = 0n;
    this.taskControlAuthorities.clear();
    this.terminalTaskTombstones.clear();
    this.nextDiscoveryAtMs = null;
    this.replay = [];
    this.replayBytes = 0;
    if (!next || this.disposed) return;

    const appServerInstanceId = this.checkedUuid();
    const streamId = this.checkedUuid();
    const listener = new VirtualWindowListenerV1((channel, payload) => {
      if (this.source?.identity !== next.identity ||
        this.appServerInstanceId !== appServerInstanceId) {
        return;
      }
      this.acceptBroadcast(next, channel, payload);
    });
    this.ownedListeners.add(listener);
    this.source = next;
    this.appServerInstanceId = appServerInstanceId;
    this.streamId = streamId;
    this.listener = listener;
    this.completeness = "observed_only";
    this.incompleteReason = "reconciling";
    let registration: DisposableV1;
    try {
      registration = next.registerVirtualListener(listener);
      if (!registration || typeof registration.dispose !== "function") {
        throw new Error("invalid listener registration");
      }
    } catch {
      if (this.listener === listener) this.rotateSource(null);
      else {
        listener.dispose();
        this.ownedListeners.delete(listener);
      }
      return;
    }
    // Event-continuity rotation deliberately changes streamId while retaining
    // this source listener. Source identity, app-server generation and listener
    // object are the lifetime fences; streamId must not dispose a healthy
    // registration after a synchronous registration broadcast.
    if (
      this.source?.identity !== next.identity
      || this.appServerInstanceId !== appServerInstanceId
      || this.listener !== listener
    ) {
      registration.dispose();
      listener.dispose();
      this.ownedListeners.delete(listener);
      return;
    }
    this.listenerRegistration = registration;
  }

  private acceptBroadcast(
    source: DesktopRuntimeSourceConnectionV1,
    channel: string,
    payload: unknown,
  ): void {
    let projected:
      | DesktopRuntimeEventProjectionV1
      | readonly DesktopRuntimeEventProjectionV1[]
      | null;
    try {
      projected = source.projectBroadcast(channel, payload);
    } catch {
      return;
    }
    if (projected === null) return;
    const items = Array.isArray(projected) ? projected : [projected];
    for (const item of items) {
      try {
        exactKeys(item, ["source", "stateChange", "correlation"].filter(
          key => key in item,
        ));
        assertCorrelation(item.correlation);
        const hasSource = item.source !== undefined;
        const hasState = item.stateChange !== undefined;
        if (hasSource === hasState) fail("INVALID_INPUT");
        if (hasSource) {
          assertSourceEvent(item.source);
          if (item.correlation.threadId !== null) {
            this.bumpThreadEventGeneration(item.correlation.threadId);
          }
          const sourceEvent = cloneJson(item.source);
          if (sourceEvent.kind === "server_request") {
            this.pendingServerRequests.set(sourceEvent.requestId, {
              requestId: sourceEvent.requestId,
              method: sourceEvent.method,
              params: cloneJson(sourceEvent.params),
              threadId: item.correlation.threadId,
              turnId: item.correlation.turnId,
              receivedAt: safeIso(this.now()),
            });
            while (this.pendingServerRequests.size > 256) {
              const oldest = this.pendingServerRequests.keys().next().value;
              if (typeof oldest !== "string") break;
              this.pendingServerRequests.delete(oldest);
            }
          } else if (sourceEvent.kind === "notification" &&
            sourceEvent.method === "serverRequest/resolved") {
            const resolvedParams = asRecord(sourceEvent.params);
            const rawRequestId = resolvedParams?.requestId;
            const resolvedRequestId = typeof rawRequestId === "number" && Number.isSafeInteger(rawRequestId)
              ? `n:${rawRequestId}`
              : typeof rawRequestId === "string" && Buffer.byteLength(rawRequestId, "utf8") > 0
                ? `s:${Buffer.from(rawRequestId, "utf8").toString("base64url")}`
                : null;
            if (resolvedRequestId) this.pendingServerRequests.delete(resolvedRequestId);
          }
          this.appendEvent(sourceEvent, cloneJson(item.correlation));
          if (
            sourceEvent.kind === "connection_state"
            && sourceEvent.state !== "ready"
          ) {
            // The outer registry object can survive an internal app-server
            // restart. Rotate facade identities immediately; the resolver
            // will only rebind this object once its certified readiness probe
            // reports ready again.
            this.rotateSource(null);
            void this.refreshBinding().catch(() => undefined);
            return;
          }
        } else {
          assertSourceStateChange(item.stateChange);
          this.appendStateChange(item.stateChange, item.correlation);
        }
      } catch {
        // A malformed projection disables only that broadcast.
      }
    }
  }

  private applyDiscovery(
    discovery: DesktopRuntimeDiscoveryResultV1,
    protectedThreadIds: ReadonlySet<string> = new Set(),
  ): void {
    exactKeys(discovery, ["completeness", "incompleteReason", "activeTasks"]);
    if (!["complete", "observed_only", "unavailable"].includes(discovery.completeness)) {
      fail("INVALID_INPUT");
    }
    if (![null, "active_discovery_binding_unsupported", "active_task_limit_exceeded",
      "thread_read_failed", "reconciling", "source_unavailable"]
      .includes(discovery.incompleteReason)) {
      fail("INVALID_INPUT");
    }
    if (!Array.isArray(discovery.activeTasks)) fail("INVALID_INPUT");
    for (const task of discovery.activeTasks) assertSourceTask(task);
    this.pruneTerminalTaskTombstones();
    const discoveredCandidates = discovery.activeTasks
      .map(task => ({
        task,
        key: this.sourceTaskKeyString(task),
      }))
      .filter(candidate => !this.terminalTaskTombstones.has(candidate.key))
      .sort((left, right) =>
        Buffer.compare(Buffer.from(left.key), Buffer.from(right.key)));
    for (let index = 1; index < discoveredCandidates.length; index += 1) {
      if (discoveredCandidates[index - 1].key === discoveredCandidates[index].key) {
        fail("INVALID_INPUT");
      }
    }

    const previousActiveTasks = new Map(this.activeTasks);
    const previousOverflowTasks = new Map(this.overflowActiveTasks);
    const previousUntrackedOverflowKeys =
      new Set(this.untrackedOverflowTaskKeys);
    const previousKnownTasks = new Map([
      ...previousActiveTasks,
      ...previousOverflowTasks,
    ]);
    type KnownTaskRecord = {
      key: string;
      source: DesktopRuntimeSourceActiveTaskV1 | null;
      previous: ActiveTaskV1 | null;
    };
    const records = new Map<string, KnownTaskRecord>();
    const authoritativeAbsence = discovery.completeness === "complete";
    if (!authoritativeAbsence) {
      for (const [key, previous] of previousKnownTasks) {
        records.set(key, { key, source: null, previous });
      }
    } else if (protectedThreadIds.size > 0) {
      for (const [key, previous] of previousKnownTasks) {
        if (protectedThreadIds.has(previous.key.threadId)) {
          records.set(key, { key, source: null, previous });
        }
      }
    }
    for (const candidate of discoveredCandidates) {
      if (protectedThreadIds.has(candidate.task.threadId)) continue;
      records.set(candidate.key, {
        key: candidate.key,
        source: candidate.task,
        previous: previousKnownTasks.get(candidate.key) ?? null,
      });
    }

    const sortedRecords = [...records.values()].sort((left, right) =>
      Buffer.compare(Buffer.from(left.key), Buffer.from(right.key)));
    const preservedUntrackedOverflowKeys = new Set<string>();
    if (!authoritativeAbsence) {
      for (const key of previousUntrackedOverflowKeys) {
        preservedUntrackedOverflowKeys.add(key);
      }
    } else if (protectedThreadIds.size > 0) {
      for (const key of previousUntrackedOverflowKeys) {
        const threadId = key.split("\0", 5)[3];
        if (threadId && protectedThreadIds.has(threadId)) {
          preservedUntrackedOverflowKeys.add(key);
        }
      }
    }
    let declaredTotalValue = BigInt(
      sortedRecords.length
      + [...preservedUntrackedOverflowKeys]
        .filter(key => !records.has(key)).length,
    );
    if (!authoritativeAbsence) {
      const priorDeclaredTotal = parseU64(this.declaredActiveTaskTotal);
      if (priorDeclaredTotal > declaredTotalValue) {
        declaredTotalValue = priorDeclaredTotal;
      }
      const discoveredTotal = BigInt(discoveredCandidates.length);
      if (discoveredTotal > declaredTotalValue) {
        declaredTotalValue = discoveredTotal;
      }
    }
    const declaredTotal = declaredTotalValue.toString(10);
    const truncated =
      declaredTotalValue > BigInt(DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks);
    const completeness = truncated
      ? "observed_only"
      : authoritativeAbsence && protectedThreadIds.size > 0
        ? "observed_only"
        : discovery.completeness;
    const reason = truncated
      ? "active_task_limit_exceeded"
      : authoritativeAbsence && protectedThreadIds.size > 0
        ? "reconciling"
        : discovery.incompleteReason;

    // Keep the visible 256 plus at most one further page for deterministic
    // promotion. The source may report a much larger total, but facade-owned
    // overflow state remains bounded.
    const storedRecords = sortedRecords.slice(
      0,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks * 2,
    );
    this.ensureTaskControlAuthorityCapacity(
      storedRecords.map(record => record.key),
    );
    const stagedAuthorities = new Map(this.taskControlAuthorities);
    const normalized = storedRecords.map(record => {
      if (!record.source) return record.previous!;
      const task = this.normalizeSourceTask(
        record.source,
        null,
        previousKnownTasks,
        stagedAuthorities,
        false,
      );
      return record.previous && sameActiveTaskExceptCursor(record.previous, task)
        ? { ...task, lastEventCursor: record.previous.lastEventCursor }
        : task;
    });
    const kept = normalized.slice(
      0,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks,
    );
    const overflow = normalized.slice(
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks,
    );
    const metadataChanged =
      this.completeness !== completeness
      || this.incompleteReason !== reason
      || this.activeTasksTruncated !== truncated
      || this.declaredActiveTaskTotal !== declaredTotal;
    const registryChanged =
      previousActiveTasks.size !== kept.length
      || kept.some(task => {
        const previous = previousActiveTasks.get(taskKeyString(task.key));
        return !previous || previous.controlRevision !== task.controlRevision;
      })
      || metadataChanged;
    const keptKeys = new Set(kept.map(task => taskKeyString(task.key)));
    const nextKnownKeys = new Set(sortedRecords.map(record => record.key));
    const nextOverflowTasks = new Map(
      overflow.map(task => [taskKeyString(task.key), task] as const),
    );
    const visibilityBoundaryChanged =
      [...previousActiveTasks.keys()].some(key =>
        !keptKeys.has(key) && nextKnownKeys.has(key))
      || kept.some(task => previousOverflowTasks.has(taskKeyString(task.key)));
    const removed = [...previousActiveTasks.values()]
      .filter(task => {
        const key = taskKeyString(task.key);
        return !nextKnownKeys.has(key);
      })
      .sort((left, right) =>
        Buffer.compare(
          Buffer.from(taskKeyString(left.key)),
          Buffer.from(taskKeyString(right.key)),
        ));
    const changed = kept
      .filter(task => {
        const previous = previousActiveTasks.get(taskKeyString(task.key));
        return !previous || !sameActiveTaskExceptCursor(previous, task);
      })
      .sort((left, right) =>
        Buffer.compare(
          Buffer.from(taskKeyString(left.key)),
          Buffer.from(taskKeyString(right.key)),
        ));

    this.activeTasks.clear();
    for (const task of kept) this.activeTasks.set(taskKeyString(task.key), task);
    this.overflowActiveTasks.clear();
    for (const [key, task] of nextOverflowTasks) {
      this.overflowActiveTasks.set(key, task);
    }
    this.untrackedOverflowTaskKeys.clear();
    for (
      const record of sortedRecords.slice(
        DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks * 2,
        DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks * 3,
      )
    ) {
      this.untrackedOverflowTaskKeys.add(record.key);
    }
    for (const key of preservedUntrackedOverflowKeys) {
      this.rememberUntrackedOverflowKey(key);
    }
    this.taskControlAuthorities.clear();
    for (const [key, authority] of stagedAuthorities) {
      this.taskControlAuthorities.set(key, authority);
    }
    this.completeness = completeness;
    this.incompleteReason = reason;
    this.activeTasksTruncated = truncated;
    this.declaredActiveTaskTotal = declaredTotal;
    if (registryChanged) {
      this.registryRevision = incrementU64(this.registryRevision);
    }
    for (const task of removed) {
      const keyString = taskKeyString(task.key);
      if (!this.terminalTaskTombstones.has(keyString)) {
        this.terminalTaskTombstones.set(keyString, {
          removedAtMs: this.safeNowMs(),
          terminalStatus: "unknown",
        });
      }
    }
    this.pruneTerminalTaskTombstones();
    if (visibilityBoundaryChanged) {
      // A truncated reconciliation can move a still-active task across the
      // visible 256-task boundary. V1 has no non-terminal "unobserved" delta,
      // so rotate continuity and require a fresh snapshot instead of forging
      // a terminal task_remove event.
      this.rotateEventContinuity();
      return;
    }
    for (const task of removed) {
      this.appendEvent(
        {
          kind: "bridge_state",
          change: {
            type: "task_remove",
            key: cloneJson(task.key),
            terminalStatus: "unknown",
          },
        },
        { threadId: task.key.threadId, turnId: task.key.turnId, itemId: null },
      );
    }
    for (const task of changed) {
      const identity = this.requireAppServerIdentity();
      const withCursor: ActiveTaskV1 = {
        ...task,
        lastEventCursor: {
          streamId: identity.streamId,
          seq: String(this.sequence + 1n),
        },
      };
      this.activeTasks.set(taskKeyString(withCursor.key), withCursor);
      this.appendEvent(
        {
          kind: "bridge_state",
          change: { type: "task_upsert", task: cloneJson(withCursor) },
        },
        {
          threadId: withCursor.key.threadId,
          turnId: withCursor.key.turnId,
          itemId: null,
        },
      );
    }
    if (metadataChanged) {
      this.appendEvent(
        {
          kind: "bridge_state",
          change: {
            type: "discovery_changed",
            completeness,
            incompleteReason: reason,
            activeTaskTotal: declaredTotal,
            activeTasksTruncated: truncated,
          },
        },
        { threadId: null, turnId: null, itemId: null },
      );
    }
  }

  private updateDiscovery(
    completeness: ActiveTaskDiscoveryV1,
    incompleteReason: SnapshotIncompleteReasonV1,
    truncated: boolean,
    total: U64,
  ): boolean {
    parseU64(total);
    const changed = this.completeness !== completeness ||
      this.incompleteReason !== incompleteReason ||
      this.activeTasksTruncated !== truncated ||
      this.declaredActiveTaskTotal !== total;
    this.completeness = completeness;
    this.incompleteReason = incompleteReason;
    this.activeTasksTruncated = truncated;
    this.declaredActiveTaskTotal = total;
    if (changed) this.registryRevision = incrementU64(this.registryRevision);
    return changed;
  }

  private changedThreadIdsSince(
    baseline: ReadonlyMap<string, bigint>,
  ): Set<string> {
    const changed = new Set<string>();
    for (const [threadId, generation] of baseline) {
      if (this.threadEventGenerations.get(threadId) !== generation) {
        changed.add(threadId);
      }
    }
    for (const [threadId, generation] of this.threadEventGenerations) {
      if (baseline.get(threadId) !== generation) changed.add(threadId);
    }
    return changed;
  }

  private bumpThreadEventGeneration(threadId: string): void {
    this.nextThreadEventGeneration += 1n;
    if (
      !this.threadEventGenerations.has(threadId)
      && this.threadEventGenerations.size
        >= DESKTOP_RUNTIME_CONTROL_LIMITS.terminalTombstoneMaxEntries
    ) {
      const oldest = this.threadEventGenerations.keys().next().value;
      if (typeof oldest === "string") this.threadEventGenerations.delete(oldest);
    }
    // Refresh insertion order too, so the bounded map retains recently busy
    // threads. Eviction is visible as a generation change to an in-flight
    // reconciliation and therefore cannot validate a stale read.
    this.threadEventGenerations.delete(threadId);
    this.threadEventGenerations.set(threadId, this.nextThreadEventGeneration);
  }

  private storeOverflowTask(task: ActiveTaskV1): boolean {
    const key = taskKeyString(task.key);
    if (this.overflowActiveTasks.has(key)) {
      this.overflowActiveTasks.set(key, task);
      return false;
    }
    const previouslyUntracked = this.untrackedOverflowTaskKeys.delete(key);
    if (
      this.overflowActiveTasks.size
      < DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks
    ) {
      this.overflowActiveTasks.set(key, task);
      return !previouslyUntracked;
    }
    const largestKey = [...this.overflowActiveTasks.keys()]
      .sort((left, right) =>
        Buffer.compare(Buffer.from(right), Buffer.from(left)))[0];
    if (
      largestKey
      && Buffer.compare(Buffer.from(key), Buffer.from(largestKey)) < 0
    ) {
      this.overflowActiveTasks.delete(largestKey);
      this.rememberUntrackedOverflowKey(largestKey);
      this.overflowActiveTasks.set(key, task);
    } else {
      this.rememberUntrackedOverflowKey(key);
    }
    return !previouslyUntracked;
  }

  private rememberUntrackedOverflowKey(key: string): void {
    if (this.untrackedOverflowTaskKeys.has(key)) {
      this.untrackedOverflowTaskKeys.delete(key);
    }
    while (
      this.untrackedOverflowTaskKeys.size
      >= DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks
    ) {
      const oldest = this.untrackedOverflowTaskKeys.values().next().value;
      if (typeof oldest !== "string") break;
      this.untrackedOverflowTaskKeys.delete(oldest);
    }
    this.untrackedOverflowTaskKeys.add(key);
  }

  private appendDiscoveryStateEvent(
    correlation: DesktopEventV1["correlation"] = {
      threadId: null,
      turnId: null,
      itemId: null,
    },
  ): void {
    this.appendEvent(
      {
        kind: "bridge_state",
        change: {
          type: "discovery_changed",
          completeness: this.completeness,
          incompleteReason: this.incompleteReason,
          activeTaskTotal: this.declaredActiveTaskTotal,
          activeTasksTruncated: this.activeTasksTruncated,
        },
      },
      correlation,
    );
  }

  private appendStateChange(
    change: DesktopRuntimeSourceStateChangeV1,
    correlation: DesktopEventV1["correlation"],
  ): void {
    const identity = this.requireAppServerIdentity();
    if (change.type === "task_upsert") {
      this.bumpThreadEventGeneration(change.task.threadId);
      this.pruneTerminalTaskTombstones();
      const sourceKey = this.sourceTaskKeyString(change.task);
      if (this.terminalTaskTombstones.has(sourceKey)) {
        return;
      }
      const knownTasks = new Map([
        ...this.activeTasks,
        ...this.overflowActiveTasks,
      ]);
      if (this.overflowActiveTasks.has(sourceKey)) {
        const task = this.normalizeSourceTask(
          change.task,
          null,
          knownTasks,
        );
        this.overflowActiveTasks.set(sourceKey, task);
        return;
      }
      if (
        !this.activeTasks.has(sourceKey)
        && this.activeTasks.size >= DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks
      ) {
        const largestVisibleKey = [...this.activeTasks.keys()]
          .sort((left, right) =>
            Buffer.compare(Buffer.from(right), Buffer.from(left)))[0];
        if (!largestVisibleKey || Buffer.compare(
          Buffer.from(sourceKey),
          Buffer.from(largestVisibleKey),
        ) >= 0) {
          const task = this.normalizeSourceTask(
            change.task,
            null,
            knownTasks,
          );
          const tracked = this.storeOverflowTask(task);
          this.completeness = "observed_only";
          this.incompleteReason = "active_task_limit_exceeded";
          this.activeTasksTruncated = true;
          if (tracked) {
            this.declaredActiveTaskTotal =
              incrementU64(this.declaredActiveTaskTotal);
          }
          this.registryRevision = incrementU64(this.registryRevision);
          this.appendDiscoveryStateEvent({
            threadId: change.task.threadId,
            turnId: change.task.turnId,
            itemId: null,
          });
          return;
        }
        const task = this.normalizeSourceTask(
          change.task,
          null,
          knownTasks,
        );
        const demoted = this.activeTasks.get(largestVisibleKey)!;
        this.activeTasks.delete(largestVisibleKey);
        this.storeOverflowTask(demoted);
        this.activeTasks.set(sourceKey, task);
        this.completeness = "observed_only";
        this.incompleteReason = "active_task_limit_exceeded";
        this.activeTasksTruncated = true;
        this.declaredActiveTaskTotal =
          incrementU64(this.declaredActiveTaskTotal);
        this.registryRevision = incrementU64(this.registryRevision);
        this.rotateEventContinuity();
        return;
      }
      const nextCursor = { streamId: identity.streamId, seq: String(this.sequence + 1n) };
      const task = this.normalizeSourceTask(change.task, nextCursor);
      const key = taskKeyString(task.key);
      const previous = this.activeTasks.get(key);
      this.activeTasks.set(key, task);
      if (!previous) {
        this.declaredActiveTaskTotal =
          incrementU64(this.declaredActiveTaskTotal);
      }
      if (!previous || previous.controlRevision !== task.controlRevision) {
        this.registryRevision = incrementU64(this.registryRevision);
      }
      this.appendEvent(
        { kind: "bridge_state", change: { type: "task_upsert", task } },
        correlation,
      );
      return;
    }
    if (change.type === "task_remove") {
      this.bumpThreadEventGeneration(change.threadId);
      const key: TaskKeyV1 = {
        runtimeInstanceId: identity.runtimeInstanceId,
        appServerInstanceId: identity.appServerInstanceId,
        hostId: DESKTOP_LOCAL_HOST_ID,
        threadId: change.threadId,
        turnId: change.turnId,
      };
      const keyString = taskKeyString(key);
      this.pruneTerminalTaskTombstones();
      const existingTombstone = this.terminalTaskTombstones.get(keyString);
      if (existingTombstone) {
        if (existingTombstone.terminalStatus === change.terminalStatus) return;
        if (
          existingTombstone.terminalStatus !== "unknown"
          && change.terminalStatus === "unknown"
        ) {
          return;
        }
        if (existingTombstone.terminalStatus !== "unknown") fail("INVALID_INPUT");
        // A reconciliation tombstone can only know "no longer active".
        // Permit the later authoritative completion to refine that status
        // without extending its lifetime or reviving the task.
        existingTombstone.terminalStatus = change.terminalStatus;
        this.appendEvent(
          {
            kind: "bridge_state",
            change: {
              type: "task_remove",
              key,
              terminalStatus: change.terminalStatus,
            },
          },
          {
            threadId: change.threadId,
            turnId: change.turnId,
            itemId: null,
          },
        );
        return;
      }
      this.makeTaskControlAuthoritySpace();
      this.terminalTaskTombstones.set(keyString, {
        removedAtMs: this.safeNowMs(),
        terminalStatus: change.terminalStatus,
      });
      this.pruneTerminalTaskTombstones();
      const removedVisible = this.activeTasks.delete(keyString);
      const removedOverflow = this.overflowActiveTasks.delete(keyString);
      const removedUntrackedOverflow =
        this.untrackedOverflowTaskKeys.delete(keyString);
      const wasTruncated = this.activeTasksTruncated;
      const knownStoredTotal =
        this.activeTasks.size
        + this.overflowActiveTasks.size
        + this.untrackedOverflowTaskKeys.size
        + (removedVisible || removedOverflow || removedUntrackedOverflow ? 1 : 0);
      const removedUnknownOverflow =
        !removedVisible
        && !removedOverflow
        && !removedUntrackedOverflow
        && this.activeTasksTruncated
        && parseU64(this.declaredActiveTaskTotal) > BigInt(knownStoredTotal);
      if (
        removedVisible
        || removedOverflow
        || removedUntrackedOverflow
        || removedUnknownOverflow
      ) {
        this.registryRevision = incrementU64(this.registryRevision);
        this.declaredActiveTaskTotal =
          decrementU64(this.declaredActiveTaskTotal);
      }
      let promoted = false;
      if (removedVisible && this.overflowActiveTasks.size > 0) {
        const [promotedKey, promotedTask] = [...this.overflowActiveTasks]
          .sort(([left], [right]) =>
            Buffer.compare(Buffer.from(left), Buffer.from(right)))[0];
        this.overflowActiveTasks.delete(promotedKey);
        this.activeTasks.set(promotedKey, {
          ...promotedTask,
          lastEventCursor: null,
        });
        promoted = true;
      }
      this.activeTasksTruncated =
        parseU64(this.declaredActiveTaskTotal)
        > BigInt(DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks);
      if (this.activeTasksTruncated) {
        this.completeness = "observed_only";
        this.incompleteReason = "active_task_limit_exceeded";
      } else if (wasTruncated) {
        this.completeness = "observed_only";
        this.incompleteReason = "reconciling";
      }
      if (promoted) this.rotateEventContinuity();
      this.appendEvent(
        {
          kind: "bridge_state",
          change: {
            type: "task_remove",
            key,
            terminalStatus: change.terminalStatus,
          },
        },
        correlation,
      );
      if (
        removedOverflow
        || removedUntrackedOverflow
        || removedUnknownOverflow
        || promoted
        || wasTruncated !== this.activeTasksTruncated
      ) {
        this.appendDiscoveryStateEvent(correlation);
      }
      return;
    }
    this.updateDiscovery(
      change.completeness,
      change.incompleteReason,
      change.activeTasksTruncated,
      change.activeTaskTotal,
    );
    this.appendDiscoveryStateEvent(correlation);
  }

  private normalizeSourceTask(
    value: DesktopRuntimeSourceActiveTaskV1,
    cursor: EventCursorV1 | null,
    activeTasks: ReadonlyMap<string, ActiveTaskV1> = this.activeTasks,
    authorities: Map<string, TaskControlAuthorityV1> = this.taskControlAuthorities,
    reserveAuthority = true,
  ): ActiveTaskV1 {
    assertSourceTask(value);
    const identity = this.requireAppServerIdentity();
    const key: TaskKeyV1 = {
      runtimeInstanceId: identity.runtimeInstanceId,
      appServerInstanceId: identity.appServerInstanceId,
      hostId: DESKTOP_LOCAL_HOST_ID,
      threadId: value.threadId,
      turnId: value.turnId,
    };
    const keyString = taskKeyString(key);
    const previous = activeTasks.get(keyString);
    const priorAuthority = authorities.get(keyString);
    let authority: TaskControlAuthorityV1;
    if (!priorAuthority) {
      if (reserveAuthority) this.makeTaskControlAuthoritySpace();
      authority = {
        revision: previous?.controlRevision ?? "1",
        state: previous?.controlState ?? "idle",
        sourceCanSteer: value.canSteer,
        sourceCanInterrupt: value.canInterrupt,
      };
    } else {
      const sourceControlsChanged =
        priorAuthority.sourceCanSteer !== value.canSteer
        || priorAuthority.sourceCanInterrupt !== value.canInterrupt;
      const authoritativeRecovery =
        previous !== undefined
        && priorAuthority.state === "outcome_unknown";
      const reappeared = previous === undefined;
      authority = {
        // Display-only official updates do not invalidate a control target.
        // Capability changes, reappearance, and an authoritative observation
        // that resolves an unknown local outcome do.
        revision: sourceControlsChanged || authoritativeRecovery || reappeared
          ? incrementU64(priorAuthority.revision)
          : priorAuthority.revision,
        state: authoritativeRecovery || reappeared
          ? "idle"
          : priorAuthority.state,
        sourceCanSteer: value.canSteer,
        sourceCanInterrupt: value.canInterrupt,
      };
    }
    authorities.set(keyString, authority);
    return materializeSourceTask(
      value,
      identity.runtimeInstanceId,
      identity.appServerInstanceId,
      cursor,
      authority,
      this.capabilities,
    );
  }

  private ensureTaskControlAuthorityCapacity(keys: readonly string[]): void {
    const missing = keys.filter(key => !this.taskControlAuthorities.has(key));
    if (
      this.taskControlAuthorities.size + missing.length
      <= DESKTOP_RUNTIME_CONTROL_LIMITS.terminalTombstoneMaxEntries
    ) {
      return;
    }
    this.makeTaskControlAuthoritySpace(missing.length);
    if (
      this.taskControlAuthorities.size + missing.length
      > DESKTOP_RUNTIME_CONTROL_LIMITS.terminalTombstoneMaxEntries
    ) {
      fail("EVENT_STREAM_CHANGED");
    }
  }

  private makeTaskControlAuthoritySpace(requiredEntries = 1): void {
    this.pruneTerminalTaskTombstones();
    if (
      this.taskControlAuthorities.size + requiredEntries
      <= DESKTOP_RUNTIME_CONTROL_LIMITS.terminalTombstoneMaxEntries
    ) {
      return;
    }
    // A stream rotation makes every previously issued ControlTarget stale,
    // after which terminal tombstones can be discarded without revision reuse.
    this.rotateEventContinuity();
    for (const key of this.taskControlAuthorities.keys()) {
      if (
        !this.activeTasks.has(key)
        && !this.overflowActiveTasks.has(key)
        && !this.terminalTaskTombstones.has(key)
      ) {
        this.taskControlAuthorities.delete(key);
      }
    }
    if (
      this.taskControlAuthorities.size + requiredEntries
      > DESKTOP_RUNTIME_CONTROL_LIMITS.terminalTombstoneMaxEntries
    ) {
      fail("EVENT_STREAM_CHANGED");
    }
  }

  private sourceTaskKeyString(
    value: Pick<DesktopRuntimeSourceActiveTaskV1, "threadId" | "turnId">,
  ): string {
    const identity = this.requireAppServerIdentity();
    return taskKeyString({
      runtimeInstanceId: identity.runtimeInstanceId,
      appServerInstanceId: identity.appServerInstanceId,
      hostId: DESKTOP_LOCAL_HOST_ID,
      threadId: value.threadId,
      turnId: value.turnId,
    });
  }

  private protectTerminalTaskTombstones(): () => void {
    this.inFlightTerminalTombstoneProtections += 1;
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.inFlightTerminalTombstoneProtections = Math.max(
        0,
        this.inFlightTerminalTombstoneProtections - 1,
      );
      this.pruneTerminalTaskTombstones();
    };
  }

  private pruneTerminalTaskTombstones(): void {
    // A terminal event can race an upstream control/start response. Retain all
    // tombstones until those responses have been classified so advancing the
    // wall clock or reaching the steady-state capacity cannot revive a task
    // while its mutation is still in flight. Source calls are deadline-bounded,
    // so this is a short-lived, fail-closed capacity deferral.
    if (this.inFlightTerminalTombstoneProtections > 0) return;
    const oldest = this.safeNowMs()
      - DESKTOP_RUNTIME_CONTROL_LIMITS.terminalTombstoneTtlMs;
    for (const [key, tombstone] of this.terminalTaskTombstones) {
      if (tombstone.removedAtMs <= oldest) {
        this.terminalTaskTombstones.delete(key);
      }
    }
    while (
      this.terminalTaskTombstones.size
      > DESKTOP_RUNTIME_CONTROL_LIMITS.terminalTombstoneMaxEntries
    ) {
      const oldestEntry = [...this.terminalTaskTombstones.entries()]
        .sort((left, right) => left[1].removedAtMs - right[1].removedAtMs)[0];
      if (!oldestEntry) break;
      this.terminalTaskTombstones.delete(oldestEntry[0]);
    }
  }

  private safeNowMs(): number {
    const value = this.now();
    return Number.isFinite(value) && value >= 0 ? Math.trunc(value) : 0;
  }

  private appendEvent(
    source: DesktopEventSourceV1,
    correlation: DesktopEventV1["correlation"],
  ): DesktopEventV1 {
    const identity = this.requireAppServerIdentity();
    if (this.sequence >= MAX_U64) {
      this.rotateEventContinuity();
      fail("EVENT_STREAM_CHANGED");
    }
    this.sequence += 1n;
    const cursor = { streamId: identity.streamId, seq: this.sequence.toString(10) };
    // This is the sole live/replay event creation boundary. Applying the
    // mobile-safe projection here prevents provider-specific, reconnect and
    // replay routes from growing their own incompatible base64 rules.
    const mobileSafeSource = sanitizeDesktopRuntimeEventSourceForMobileV1(source);
    const event: DesktopEventV1 = {
      eventId: `${cursor.streamId}:${cursor.seq}`,
      cursor,
      runtimeInstanceId: identity.runtimeInstanceId,
      appServerInstanceId: identity.appServerInstanceId,
      registryRevision: this.registryRevision,
      occurredAt: safeIso(this.now()),
      hostId: DESKTOP_LOCAL_HOST_ID,
      source: mobileSafeSource,
      correlation,
    };
    const canonical = canonicalJson(event);
    const bytes = utf8Bytes(canonical);
    this.options.onDiagnostic?.("mobile_event_appended", {
      eventId: event.eventId,
      sourceKind: event.source.kind,
      ...(event.source.kind === "notification" || event.source.kind === "server_request"
        ? { sourceMethod: event.source.method }
        : {}),
      bytes,
      payloadOmitted: event.source.kind === "notification"
        && typeof (event.source.params as Record<string, unknown>)?.payloadOmitted === "boolean",
    });
    if (bytes > DESKTOP_RUNTIME_CONTROL_LIMITS.replayMaxBytes) {
      this.rotateEventContinuity();
      fail("EVENT_STREAM_CHANGED");
    }
    const entry: ReplayEntry = {
      event: cloneJson(event),
      bytes,
      createdAtMs: this.now(),
    };
    this.replay.push(entry);
    this.replayBytes += bytes;
    this.pruneReplay();
    this.eventStream?.push(entry);
    return cloneJson(event);
  }

  private rotateEventContinuity(): void {
    this.eventStream?.fail(new DesktopRuntimeControlErrorV1("EVENT_STREAM_CHANGED"));
    this.eventStream = null;
    this.streamId = this.checkedUuid();
    this.sequence = 0n;
    this.replay = [];
    this.replayBytes = 0;
    for (const [key, task] of this.activeTasks) {
      this.activeTasks.set(key, { ...task, lastEventCursor: null });
    }
  }

  private pruneReplay(): void {
    const oldestAllowed = this.now() - DESKTOP_RUNTIME_CONTROL_LIMITS.replayMaxAgeMs;
    while (this.replay.length > 0 &&
      (this.replay.length > DESKTOP_RUNTIME_CONTROL_LIMITS.replayMaxEvents ||
        this.replayBytes > DESKTOP_RUNTIME_CONTROL_LIMITS.replayMaxBytes ||
        this.replay[0].createdAtMs < oldestAllowed)) {
      this.replayBytes -= this.replay.shift()!.bytes;
    }
  }

  private snapshot(): DesktopSnapshotV1 {
    const identity = this.requireAppServerIdentity();
    const oldestPendingAt = this.now() - 10 * 60_000;
    for (const [requestId, request] of this.pendingServerRequests) {
      if (Date.parse(request.receivedAt) < oldestPendingAt) {
        this.pendingServerRequests.delete(requestId);
      }
    }
    const activeTasks = [...this.activeTasks.values()]
      .sort((left, right) =>
        Buffer.compare(Buffer.from(taskKeyString(left.key)), Buffer.from(taskKeyString(right.key))))
      .slice(0, DESKTOP_RUNTIME_CONTROL_LIMITS.maxActiveTasks)
      .map(task => cloneJson(task));
    return {
      runtimeInstanceId: identity.runtimeInstanceId,
      appServerInstanceId: identity.appServerInstanceId,
      hostId: DESKTOP_LOCAL_HOST_ID,
      cursor: { streamId: identity.streamId, seq: this.sequence.toString(10) },
      registryRevision: this.registryRevision,
      completeness: this.completeness,
      incompleteReason: this.incompleteReason,
      activeTaskTotal: this.declaredActiveTaskTotal,
      activeTasksTruncated: this.activeTasksTruncated,
      activeTasks,
      pendingServerRequests: [...this.pendingServerRequests.values()]
        .map(request => cloneJson(request)),
      takenAt: safeIso(this.now()),
    };
  }

  private requireAppServerIdentity(): {
    runtimeInstanceId: UUID;
    appServerInstanceId: UUID;
    streamId: UUID;
  } {
    if (!this.source || !this.appServerInstanceId || !this.streamId) {
      fail("BRIDGE_NOT_READY");
    }
    return {
      runtimeInstanceId: this.runtimeInstanceId,
      appServerInstanceId: this.appServerInstanceId,
      streamId: this.streamId,
    };
  }

  private checkedUuid(): UUID {
    const value = this.uuid();
    assertUuid(value);
    return value;
  }

  private assertCapabilities(): void {
    try {
      exactKeys(this.capabilities, [
        "contract",
        "apiVersion",
        "transport",
        "sourceProtocol",
        "hostId",
        "sharedAppServer",
        "eventFanout",
        "replay",
        "threadList",
        "threadRead",
        "threadStart",
        "threadRename",
        "threadArchive",
        "turnStart",
        "modelList",
        ...("teamVisualSourceIpcV1" in this.capabilities ? ["teamVisualSourceIpcV1"] : []),
        ...("teamVisualMetadataReviewIpcV1" in this.capabilities ? ["teamVisualMetadataReviewIpcV1"] : []),
        ...("teamVisualMobileDisplayIpcV1" in this.capabilities ? ["teamVisualMobileDisplayIpcV1"] : []),
        ...("teamVisualMobileDecisionIpcV1" in this.capabilities ? ["teamVisualMobileDecisionIpcV1"] : []),
        ...("teamVisualMobileDecisionDirectoryIpcV1" in this.capabilities ? ["teamVisualMobileDecisionDirectoryIpcV1"] : []),
        ...("threadModelSelectionV1" in this.capabilities ? ["threadModelSelectionV1"] : []),
        ...("newConversationModelSelectionV1" in this.capabilities ? ["newConversationModelSelectionV1"] : []),
        ...("projectThreadCreationV1" in this.capabilities ? ["projectThreadCreationV1"] : []),
        "planTurnStart",
        "steer",
        "interrupt",
        "batchControl",
        "commandResultQuery",
        "serverRequestObservation",
        "serverRequestResponse",
        "activeTaskDiscovery",
        "allActiveControl",
        "threadGoal",
        "scheduledTasks",
        "compatibility",
        "limits",
      ]);
      if (
        this.capabilities.contract !== DESKTOP_RUNTIME_CONTROL_CONTRACT
        || this.capabilities.apiVersion !== DESKTOP_RUNTIME_CONTROL_API_VERSION
        || this.capabilities.transport !== "in_process_shared_connection"
        || this.capabilities.sourceProtocol !== "codex-app-server-v2"
        || this.capabilities.hostId !== DESKTOP_LOCAL_HOST_ID
        || this.capabilities.sharedAppServer !== true
        || this.capabilities.replay !== true
        || this.capabilities.commandResultQuery !== true
        || typeof this.capabilities.serverRequestResponse !== "boolean"
      ) {
        fail("INTERNAL_ERROR");
      }
      for (const key of [
        "eventFanout",
        "threadList",
        "threadRead",
        "threadStart",
        "threadRename",
        "threadArchive",
        "turnStart",
        "modelList",
        "planTurnStart",
        "steer",
        "interrupt",
        "batchControl",
        "serverRequestObservation",
        "allActiveControl",
        "threadGoal",
        "scheduledTasks",
      ] as const) {
        if (typeof this.capabilities[key] !== "boolean") fail("INTERNAL_ERROR");
      }
      if (!["complete", "observed_only", "unavailable"].includes(
        this.capabilities.activeTaskDiscovery,
      )) {
        fail("INTERNAL_ERROR");
      }

      for (const key of ["teamVisualSourceIpcV1", "teamVisualMetadataReviewIpcV1", "teamVisualMobileDisplayIpcV1", "teamVisualMobileDecisionIpcV1", "teamVisualMobileDecisionDirectoryIpcV1", "threadModelSelectionV1", "newConversationModelSelectionV1", "projectThreadCreationV1"] as const) {
        if (this.capabilities[key] !== undefined && typeof this.capabilities[key] !== "boolean") fail("INTERNAL_ERROR");
      }
      const compatibility = this.capabilities.compatibility;
      exactKeys(compatibility, [
        "mode",
        "officialVersion",
        "officialBuildId",
        "selectedFingerprintId",
        "selectionMode",
        "profileId",
        "profileRevision",
        "observedOriginalAsarSha256",
      ]);
      if (![
        "certified",
        "business_contract_verified",
        "read_only_only",
        "unavailable",
      ].includes(compatibility.mode)) {
        fail("INTERNAL_ERROR");
      }
      for (const value of [
        compatibility.officialVersion,
        compatibility.officialBuildId,
        compatibility.selectedFingerprintId,
        compatibility.profileId,
      ]) {
        if (value !== null) {
          assertString(value, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
        }
      }
      if (
        ![
          "exact",
          "nearest-compatible",
          "provisional-compatible",
          null,
        ].includes(
          compatibility.selectionMode,
        )
      ) {
        fail("INTERNAL_ERROR");
      }
      if (compatibility.profileRevision !== null) {
        parseU64(compatibility.profileRevision);
      }
      if (
        compatibility.observedOriginalAsarSha256 !== null
        && !/^[0-9a-f]{64}$/.test(
          compatibility.observedOriginalAsarSha256,
        )
      ) {
        fail("INTERNAL_ERROR");
      }

      exactKeys(
        this.capabilities.limits,
        Object.keys(DESKTOP_RUNTIME_CONTROL_LIMITS),
      );
      if (
        canonicalJson(this.capabilities.limits)
        !== canonicalJson(DESKTOP_RUNTIME_CONTROL_LIMITS)
      ) {
        fail("INTERNAL_ERROR");
      }
      if (
        this.capabilities.planTurnStart
        && (!this.capabilities.turnStart || !this.capabilities.modelList)
      ) {
        fail("INTERNAL_ERROR");
      }
      if (
        this.capabilities.allActiveControl
        && (
          !["certified", "business_contract_verified"].includes(
            compatibility.mode,
          )
          || this.capabilities.activeTaskDiscovery !== "complete"
          || !this.capabilities.steer
          || !this.capabilities.interrupt
          || !this.capabilities.batchControl
        )
      ) {
        fail("INTERNAL_ERROR");
      }
      if (
        ["read_only_only", "unavailable"].includes(compatibility.mode)
        && [
          this.capabilities.threadStart,
          this.capabilities.threadRename,
          this.capabilities.threadArchive,
          this.capabilities.turnStart,
          this.capabilities.planTurnStart,
          this.capabilities.steer,
          this.capabilities.interrupt,
          this.capabilities.batchControl,
          this.capabilities.allActiveControl,
          this.capabilities.threadGoal,
          this.capabilities.scheduledTasks,
        ].some(value => value !== false)
      ) {
        fail("INTERNAL_ERROR");
      }
    } catch {
      fail("INTERNAL_ERROR");
    }
  }

  private ensureSession(session: DesktopRuntimeControlSessionImplV1): void {
    if (this.session !== session || session.isClosed) fail("BRIDGE_DISPOSED");
  }

  private async sourceFor(
    session: DesktopRuntimeControlSessionImplV1,
    context?: DesktopRuntimeLocalCallContextV1,
    maximumDurationMs: number = DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
  ): Promise<DesktopRuntimeSourceConnectionV1> {
    this.ensureSession(session);
    this.assertCallCurrent(context);
    const source = await this.refreshBinding(context, maximumDurationMs);
    if (!source) fail("BRIDGE_NOT_READY");
    this.assertCallCurrent(context);
    this.ensureSession(session);
    return source;
  }

  private checkInstances(params: ExpectedDesktopInstanceV1): void {
    const identity = this.requireAppServerIdentity();
    if (params.expectedRuntimeInstanceId !== identity.runtimeInstanceId) {
      fail("RUNTIME_INSTANCE_MISMATCH");
    }
    if (params.expectedAppServerInstanceId !== identity.appServerInstanceId) {
      fail("APP_SERVER_INSTANCE_MISMATCH");
    }
  }

  async sessionCapabilities(
    session: DesktopRuntimeControlSessionImplV1,
    params: EmptyObjectV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopCapabilitiesV1> {
    exactKeys(params, []);
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
    );
    await this.sourceFor(session, callContext);
    return cloneJson({
      ...this.capabilities,
      activeTaskDiscovery: this.completeness,
      allActiveControl: this.capabilities.allActiveControl &&
        this.completeness === "complete" &&
        !this.activeTasksTruncated,
    });
  }

  async sessionSnapshot(
    session: DesktopRuntimeControlSessionImplV1,
    params: GetSnapshotParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopSnapshotV1> {
    exactKeys(params, ["expectedRuntimeInstanceId", "expectedAppServerInstanceId"]);
    if (params.expectedRuntimeInstanceId !== null) assertUuid(params.expectedRuntimeInstanceId);
    if (params.expectedAppServerInstanceId !== null) assertUuid(params.expectedAppServerInstanceId);
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
    );
    await this.sourceFor(session, callContext);
    const identity = this.requireAppServerIdentity();
    if (params.expectedRuntimeInstanceId !== null &&
      params.expectedRuntimeInstanceId !== identity.runtimeInstanceId) {
      fail("RUNTIME_INSTANCE_MISMATCH");
    }
    if (params.expectedAppServerInstanceId !== null &&
      params.expectedAppServerInstanceId !== identity.appServerInstanceId) {
      fail("APP_SERVER_INSTANCE_MISMATCH");
    }
    return cloneJson(this.snapshot());
  }

  async sessionProjectList(session: DesktopRuntimeControlSessionImplV1, params: ExpectedDesktopInstanceV1, context?: DesktopRuntimeLocalCallContextV1): Promise<DesktopProjectListV1> {
    exactKeys(params, ["expectedRuntimeInstanceId", "expectedAppServerInstanceId"]);
    assertInstanceParams(params);
    const callContext = this.deriveCallContext(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs);
    const source = await this.sourceFor(session, callContext);
    this.checkInstances(params);
    if (!this.capabilities.projectThreadCreationV1 || !source.projectList) fail("CONTROL_CONTRACT_UNVERIFIED");
    const result = await this.runSourceRead(source, params.expectedAppServerInstanceId, () => source.projectList!(), DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs, callContext);
    exactKeys(result, ["projects", "revision", "syncedAt"]);
    if (!Array.isArray(result.projects) || result.projects.length > 2048 || !Number.isSafeInteger(result.revision) || result.revision < 0 || !Number.isFinite(result.syncedAt)) fail("INVALID_INPUT");
    const ids = new Set<string>();
    for (const project of result.projects) {
      exactKeys(project, ["projectId", "projectName", "repositoryUrl", "revision", "lastUpdatedAt"]);
      assertUuid(project.projectId); assertString(project.projectName, 1, 2048);
      if (project.repositoryUrl !== "" || !Number.isSafeInteger(project.revision) || project.revision < 1 || !Number.isFinite(project.lastUpdatedAt) || ids.has(project.projectId)) fail("INVALID_INPUT");
      ids.add(project.projectId);
    }
    return cloneJson(result);
  }

  async sessionThreadList(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadListParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadListResultV1> {
    let stage = "input_validation";
    try {
      exactKeys(params, [
        "expectedRuntimeInstanceId",
        "expectedAppServerInstanceId",
        "archived",
        "cursor",
        "limit",
      ]);
      assertInstanceParams(params);
      if (typeof params.archived !== "boolean" ||
        !Number.isInteger(params.limit) || params.limit < 1 || params.limit > 100) {
        fail("INVALID_INPUT");
      }
      if (params.cursor !== null) assertString(params.cursor, 1, 4_096);
      const callContext = this.deriveCallContext(
        context,
        DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
      );
      stage = "source_resolution";
      const source = await this.sourceFor(session, callContext);
      stage = "instance_validation";
      this.checkInstances(params);
      stage = "source_call";
      const result = await this.runSourceRead(
        source,
        params.expectedAppServerInstanceId,
        () => source.threadList(cloneJson(params)),
        DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
        callContext,
      );
      stage = "result_validation";
      assertThreadListResult(result, params.limit);
      return cloneJson({
        data: result.data.map(thread => this.withAuthoritativeActiveTask(thread)),
        nextCursor: result.nextCursor,
      });
    } catch (error) {
      this.options.onDiagnostic?.("source_read_failed", {
        method: "thread.list",
        stage,
        ...sourceFailureDiagnostic(error),
      });
      throw error;
    }
  }

  async sessionThreadRead(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadReadParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadReadResultV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "threadId",
    ]);
    assertInstanceParams(params);
    assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
    );
    const source = await this.sourceFor(session, callContext);
    this.checkInstances(params);
    const result = await this.runSourceRead(
      source,
      params.expectedAppServerInstanceId,
      () => source.threadRead(cloneJson(params)),
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
      callContext,
    );
    assertThreadReadResult(result);
    return cloneJson({
      thread: result.thread === null
        ? null
        : this.withAuthoritativeActiveTask(result.thread),
      messages: result.messages,
      ...(result.latestTurnFailure === undefined ? {} : { latestTurnFailure: result.latestTurnFailure }),
      ...(result.assetCandidates === undefined
        ? {}
        : { assetCandidates: result.assetCandidates }),
    });
  }

  async sessionVisualSource(session: DesktopRuntimeControlSessionImplV1, method: TeamVisualSourceMethod, value: unknown,
    context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualSourceResult> {
    let params: TeamVisualSourceParams;
    try { params = validateTeamVisualSourceParams(method, value); } catch { fail("INVALID_INPUT"); }
    // The first metadata read freezes the whole original gallery. Its bounded
    // budget matches eager prepare; list/close keep the ordinary read budget.
    const timeoutMs = ["team.visual_source.prepare", "team.visual_source.metadata", "team.visual_source.read"].includes(method)
      ? DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs : DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs;
    const callContext = this.deriveCallContext(context, timeoutMs), source = await this.sourceFor(session, callContext, timeoutMs);
    this.checkInstances(params); if (!source.visualSource) fail("CAPABILITY_UNAVAILABLE");
    const guard: TeamVisualSourceGuard = { identity: session, assertCurrent: () => {
      this.ensureSession(session); this.checkInstances(params);
      if (this.source?.identity !== source.identity || !source.isReady() || context && !context.isTransportCurrent()) fail("EVENT_STREAM_CHANGED");
    }, assertCallCurrent: () => this.assertCallCurrent(callContext) };
    guard.assertCurrent();
    const result = await this.runSourceRead(source, params.expectedAppServerInstanceId, () => source.visualSource!(method, params, guard), timeoutMs, callContext);
    guard.assertCurrent();
    if (!result || result.threadId !== params.threadId || result.schema !== "team-visual-source-" + method.split(".").at(-1) + "/v1"
      || params.leaseId && result.leaseId !== params.leaseId || Buffer.byteLength(JSON.stringify(result)) > 786432) fail("INVALID_INPUT");
    return cloneJson(result);
  }

  async sessionVisualMobile(session: DesktopRuntimeControlSessionImplV1, method: TeamVisualMobileMethod, value: unknown,
    context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileResult> {
    let params: TeamVisualMobileParams;
    try { params = validateTeamVisualMobileParams(method, value); } catch { fail("INVALID_INPUT"); }
    const timeoutMs = method === "team.visual_mobile.close" ? DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs : DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs;
    const callContext = this.deriveCallContext(context, timeoutMs), source = await this.sourceFor(session, callContext, timeoutMs);
    this.checkInstances(params); if (!source.visualMobile) fail("CAPABILITY_UNAVAILABLE");
    const guard: TeamVisualSourceGuard = { identity: session, assertCurrent: () => {
      this.ensureSession(session); this.checkInstances(params);
      if (this.source?.identity !== source.identity || !source.isReady() || context && !context.isTransportCurrent()) fail("EVENT_STREAM_CHANGED");
    }, assertCallCurrent: () => this.assertCallCurrent(callContext) };
    guard.assertCurrent();
    const result = await this.runSourceRead(source, params.expectedAppServerInstanceId, () => source.visualMobile!(method, params, guard), timeoutMs, callContext);
    guard.assertCurrent();
    const schema = method === "team.visual_mobile.open" ? "team-visual-review-open/v1" : method === "team.visual_mobile.displayed" ? "team-visual-review-receipt/v1" : "team-visual-review-close/v1";
    if (!result || result.reviewSessionId !== params.reviewSessionId || result.schema !== schema || Buffer.byteLength(JSON.stringify(result)) > 65536) fail("INVALID_INPUT");
    return cloneJson(result);
  }

  async sessionVisualMobileDecisionDirectory(session: DesktopRuntimeControlSessionImplV1, value: unknown,
    context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileDecisionDirectoryResult> {
    let params: TeamVisualMobileDecisionDirectoryParams;
    try { params = validateTeamVisualMobileDecisionDirectoryParams(value); } catch { fail("INVALID_INPUT"); }
    const timeoutMs = DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs;
    const callContext = this.deriveCallContext(context, timeoutMs), source = await this.sourceFor(session, callContext, timeoutMs);
    this.checkInstances(params); if (!source.visualMobileDecisionDirectory) fail("CAPABILITY_UNAVAILABLE");
    const guard: TeamVisualSourceGuard = { identity: session, assertCurrent: () => {
      this.ensureSession(session); this.checkInstances(params);
      if (this.source?.identity !== source.identity || !source.isReady() || context && !context.isTransportCurrent()) fail("EVENT_STREAM_CHANGED");
    }, assertCallCurrent: () => this.assertCallCurrent(callContext) };
    guard.assertCurrent();
    const result = await this.runSourceRead(source, params.expectedAppServerInstanceId, () => source.visualMobileDecisionDirectory!(params, guard), timeoutMs, callContext);
    guard.assertCurrent();
    try { return validateTeamVisualMobileDecisionDirectoryResult(result, params); } catch { fail("INVALID_INPUT"); }
  }

  async sessionVisualMobileDecision(session: DesktopRuntimeControlSessionImplV1, method: TeamVisualMobileDecisionMethod, value: unknown,
    context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileDecisionResult> {
    let params: TeamVisualMobileDecisionParams;
    try { params = validateTeamVisualMobileDecisionParams(method, value); } catch { fail("INVALID_INPUT"); }
    const timeoutMs = method === "team.visual_mobile.decision_close" ? DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs : DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs;
    const callContext = this.deriveCallContext(context, timeoutMs), source = await this.sourceFor(session, callContext, timeoutMs);
    this.checkInstances(params); if (!source.visualMobileDecision) fail("CAPABILITY_UNAVAILABLE");
    const guard: TeamVisualSourceGuard = { identity: session, assertCurrent: () => {
      this.ensureSession(session); this.checkInstances(params);
      if (this.source?.identity !== source.identity || !source.isReady() || context && !context.isTransportCurrent()) fail("EVENT_STREAM_CHANGED");
    }, assertCallCurrent: () => this.assertCallCurrent(callContext) };
    guard.assertCurrent();
    const result = await this.runSourceRead(source, params.expectedAppServerInstanceId, () => source.visualMobileDecision!(method, params, guard), timeoutMs, callContext);
    guard.assertCurrent();
    try { return validateTeamVisualMobileDecisionResult(method, result, params); } catch { fail("INVALID_INPUT"); }
  }

  async sessionSideHistoryRead(session: DesktopRuntimeControlSessionImplV1, params: TeamSideHistoryReadParamsV1,
    context?: DesktopRuntimeLocalCallContextV1): Promise<TeamMobileSideHistoryPage> {
    exactKeys(params, ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "threadId", ...(params.before === undefined ? [] : ["before"])]);
    assertInstanceParams(params); assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (params.before !== undefined && (!Number.isSafeInteger(params.before) || params.before <= 0)) fail("INVALID_INPUT");
    const callContext = this.deriveCallContext(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs), source = await this.sourceFor(session, callContext);
    this.checkInstances(params); if (!source.sideHistoryRead) fail("CAPABILITY_UNAVAILABLE");
    const result = await this.runSourceRead(source, params.expectedAppServerInstanceId, () => source.sideHistoryRead!(cloneJson(params)),
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs, callContext);
    assertMobileSidePage(result, params); return cloneJson(result);
  }

  async sessionSideHistoryContent(session: DesktopRuntimeControlSessionImplV1, params: TeamSideHistoryContentParamsV1,
    context?: DesktopRuntimeLocalCallContextV1): Promise<TeamMobileSideContent> {
    exactKeys(params, ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "threadId", "id", "field", "offset", "expectedDigest"]);
    assertInstanceParams(params); assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (!/^[a-f0-9]{64}$/.test(params.id) || !["input", "reply"].includes(params.field) || !Number.isSafeInteger(params.offset)
      || params.offset < 0 || !/^[a-f0-9]{64}$/.test(params.expectedDigest)) fail("INVALID_INPUT");
    const callContext = this.deriveCallContext(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs), source = await this.sourceFor(session, callContext);
    this.checkInstances(params); if (!source.sideHistoryContent) fail("CAPABILITY_UNAVAILABLE");
    const result = await this.runSourceRead(source, params.expectedAppServerInstanceId, () => source.sideHistoryContent!(cloneJson(params)),
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs, callContext);
    assertMobileSideContent(result, params); return cloneJson(result);
  }

  private withAuthoritativeActiveTask(thread: DesktopThreadV1): DesktopThreadV1 {
    const activeTask = [...this.activeTasks.values()]
      .filter(task => task.key.threadId === thread.threadId)
      .sort((left, right) => {
        const updated = Date.parse(right.updatedAt) - Date.parse(left.updatedAt);
        return updated || Buffer.compare(
          Buffer.from(taskKeyString(left.key)),
          Buffer.from(taskKeyString(right.key)),
        );
      })[0] ?? null;
    return {
      ...thread,
      activeTask: activeTask === null ? null : cloneJson(activeTask),
    };
  }

  async sessionThreadStart(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadStartParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadStartResultV1> {
    this.assertThreadStart(params);
    const resolvedPolicy = this.options.resolveExecutionPolicy?.({
      method: "thread.start",
      threadId: null,
      requested: {
        approvalPolicy: params.execution.approvalPolicy,
        sandbox: params.execution.sandbox,
      },
    }) ?? params.execution;
    assertApprovalAndSandbox(resolvedPolicy.approvalPolicy, resolvedPolicy.sandbox);
    const effectiveParams: ThreadStartParamsV1 = {
      ...params,
      execution: {
        ...params.execution,
        approvalPolicy: resolvedPolicy.approvalPolicy,
        sandbox: resolvedPolicy.sandbox,
      },
    };
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs,
    );
    let sourceParams = effectiveParams;
    return this.idempotent(
      session,
      "thread.start",
      effectiveParams.commandId,
      effectiveParams,
      async () => {
        const source = await this.sourceFor(
          session,
          callContext,
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs,
        );
        this.checkInstances(effectiveParams);
        if (source.resolveThreadStartProject) {
          const projectValue = await this.runSourceRead(
            source,
            effectiveParams.expectedAppServerInstanceId,
            () => source.resolveThreadStartProject!(cloneJson(effectiveParams)),
            DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs,
            callContext,
          );
          const project = asRecord(projectValue);
          if (!project || Object.keys(project).some(key => key !== "projectId" && key !== "cwd")) fail("INVALID_INPUT");
          assertString(project.cwd, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxLocalPathUtf8Bytes);
          if (project.projectId !== undefined) assertUuid(project.projectId);
          this.checkInstances(effectiveParams);
          sourceParams = { ...effectiveParams, ...(project.projectId ? { projectId: project.projectId } : {}), execution: { ...effectiveParams.execution, cwd: project.cwd } };
        } else if (effectiveParams.projectId) fail("CONTROL_CONTRACT_UNVERIFIED");
        await this.authorize(sourceParams.execution.cwd, []);
        return source;
      },
      async source => {
        this.authorizeMutation(
          session,
          "thread.start",
          effectiveParams.commandId,
          {
            cwd: sourceParams.execution.cwd,
            approvalPolicy: effectiveParams.execution.approvalPolicy,
            sandbox: effectiveParams.execution.sandbox,
            attachmentCount: 0,
          },
          callContext,
        );
        const result = await this.runSourceWrite(
          source,
          effectiveParams.expectedAppServerInstanceId,
          () => source.threadStart(cloneJson(sourceParams)),
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs,
          callContext,
        );
        return cloneJson(result);
      },
    );
  }

  async sessionThreadRename(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadRenameParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopThreadV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "commandId",
      "threadId",
      "title",
    ]);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    assertString(params.title, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxThreadTitleUtf8Bytes);
    if (params.title.trim() === "") fail("INVALID_INPUT");
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
    );
    return this.idempotent(
      session,
      "thread.rename",
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(
          session,
          callContext,
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
        );
        this.checkInstances(params);
        return source;
      },
      async source => {
        this.authorizeMutation(
          session,
          "thread.rename",
          params.commandId,
          null,
          callContext,
        );
        const result = await this.runSourceWrite(
          source,
          params.expectedAppServerInstanceId,
          () => source.threadRename({
            ...cloneJson(params),
            title: params.title.trim(),
          }),
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
          callContext,
        );
        return cloneJson(result);
      },
    );
  }

  async sessionThreadArchive(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadArchiveParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadArchiveResultV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "commandId",
      "threadId",
      "archived",
    ]);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (typeof params.archived !== "boolean") fail("INVALID_INPUT");
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
    );
    return this.idempotent(
      session,
      "thread.archive",
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(
          session,
          callContext,
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
        );
        this.checkInstances(params);
        return source;
      },
      async source => {
        this.authorizeMutation(
          session,
          "thread.archive",
          params.commandId,
          null,
          callContext,
        );
        const result = await this.runSourceWrite(
          source,
          params.expectedAppServerInstanceId,
          () => source.threadArchive(cloneJson(params)),
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
          callContext,
        );
        return cloneJson(result);
      },
    );
  }

  async sessionTurnStart(
    session: DesktopRuntimeControlSessionImplV1,
    params: TurnStartParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TurnStartResultV1> {
    this.assertTurnStart(params);
    const resolvedPolicy = this.options.resolveExecutionPolicy?.({
      method: "turn.start",
      threadId: params.threadId,
      requested: {
        approvalPolicy: params.approvalPolicy,
        sandbox: params.sandbox,
      },
    }) ?? params;
    assertApprovalAndSandbox(resolvedPolicy.approvalPolicy, resolvedPolicy.sandbox);
    const effectiveParams: TurnStartParamsV1 = {
      ...params,
      approvalPolicy: resolvedPolicy.approvalPolicy,
      sandbox: resolvedPolicy.sandbox,
    };
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs,
    );
    return this.idempotent(
      session,
      "turn.start",
      effectiveParams.commandId,
      effectiveParams,
      async () => {
        const source = await this.sourceFor(
          session,
          callContext,
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs,
        );
        this.checkInstances(effectiveParams);
        if (!this.capabilities.turnStart ||
          (effectiveParams.collaborationMode === "plan" && !this.capabilities.planTurnStart)) {
          fail("CAPABILITY_UNAVAILABLE");
        }
        await this.authorize(null, effectiveParams.attachments);
        return source;
      },
      async source => {
        this.authorizeMutation(
          session,
          "turn.start",
          effectiveParams.commandId,
          {
            cwd: null,
            approvalPolicy: effectiveParams.approvalPolicy,
            sandbox: effectiveParams.sandbox,
            attachmentCount: effectiveParams.attachments.length,
          },
          callContext,
        );
        const releaseTombstoneProtection =
          this.protectTerminalTaskTombstones();
        try {
          const sourceResult = await this.runSourceWrite(
            source,
            effectiveParams.expectedAppServerInstanceId,
            () => source.turnStart(cloneJson(effectiveParams)),
            DESKTOP_RUNTIME_CONTROL_LIMITS.sourceCreateTimeoutMs,
            callContext,
          );
          exactKeys(sourceResult, ["turnId", "status", "task"]);
          assertString(
            sourceResult.turnId,
            1,
            DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes,
          );
          if (!["accepted", "completed_before_response"].includes(sourceResult.status)) {
            fail("INTERNAL_ERROR");
          }
          if (sourceResult.task !== null) assertSourceTask(sourceResult.task);
          const identity = this.requireAppServerIdentity();
          const target: TaskKeyV1 = {
            runtimeInstanceId: identity.runtimeInstanceId,
            appServerInstanceId: identity.appServerInstanceId,
            hostId: DESKTOP_LOCAL_HOST_ID,
            threadId: effectiveParams.threadId,
            turnId: sourceResult.turnId,
          };
          const taskKey = taskKeyString(target);
          this.pruneTerminalTaskTombstones();
          if (
            sourceResult.status === "completed_before_response"
            || this.terminalTaskTombstones.has(taskKey)
          ) {
            return {
              commandId: effectiveParams.commandId,
              target,
              streamId: identity.streamId,
              controlRevision: null,
              status: "completed_before_response",
            };
          }
          let task = this.activeTasks.get(taskKey);
          if (!task) {
            this.appendStateChange(
              {
                type: "task_upsert",
                task: sourceResult.task ?? defaultStartingSourceTask(
                  effectiveParams.threadId,
                  sourceResult.turnId,
                  safeIso(this.now()),
                ),
              },
              {
                threadId: effectiveParams.threadId,
                turnId: sourceResult.turnId,
                itemId: null,
              },
            );
            task = this.activeTasks.get(taskKey);
          }
          return {
            commandId: effectiveParams.commandId,
            target,
            streamId: identity.streamId,
            controlRevision: task?.controlRevision ?? null,
            status: sourceResult.status,
          };
        } finally {
          releaseTombstoneProtection();
        }
      },
    );
  }

  async sessionModelSelection(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadModelGetParamsV1 | ThreadModelSetParamsV1,
    write: boolean,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TerminalModelStateV1> {
    exactKeys(params, ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "threadId",
      ...(write ? ["commandId", "model", "expectedRevision", ...("reasoningEffort" in params ? ["reasoningEffort"] : [])] : [])]);
    assertInstanceParams(params);
    assertString(params.threadId, 0, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    const callContext = this.deriveCallContext(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs);
    const resolve = async () => {
      const source = await this.sourceFor(session, callContext);
      this.checkInstances(params);
      if (!source.modelSelectionGet || (write && !source.modelSelectionSet)) fail("CAPABILITY_UNAVAILABLE");
      return source;
    };
    if (!write) {
      const source = await resolve();
      return this.runSourceRead(source, params.expectedAppServerInstanceId,
        () => source.modelSelectionGet!(cloneJson(params)), DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs, callContext);
    }
    const input = params as ThreadModelSetParamsV1;
    assertUuid(input.commandId);
    assertString(input.model, 1, 200);
    parseU64(input.expectedRevision);
    if (input.reasoningEffort !== undefined && !["low", "medium", "high", "xhigh"].includes(input.reasoningEffort)) fail("INVALID_INPUT");
    const method = input.threadId ? "thread.model.set" : "terminal.model.set";
    return this.idempotent(session, method, input.commandId, input, resolve, async source => {
      this.authorizeMutation(session, method, input.commandId, null, callContext);
      return this.runSourceWrite(source, input.expectedAppServerInstanceId,
        () => source.modelSelectionSet!(cloneJson(input)), DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs, callContext);
    });
  }

  async sessionTerminalModelGet(
    session: DesktopRuntimeControlSessionImplV1,
    params: TerminalModelGetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TerminalModelStateV1> {
    exactKeys(params, ["expectedRuntimeInstanceId", "expectedAppServerInstanceId"]);
    if (this.capabilities.newConversationModelSelectionV1) return this.sessionModelSelection(session, { ...params, threadId: "" }, false, context);
    assertInstanceParams(params);
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
    );
    const source = await this.sourceFor(session, callContext);
    this.checkInstances(params);
    if (!source.modelList) fail("CAPABILITY_UNAVAILABLE");
    const catalog = await this.runSourceRead(
      source,
      params.expectedAppServerInstanceId,
      () => source.modelList!(),
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
      callContext,
    );
    return this.terminalModelState(catalog);
  }

  async sessionTerminalModelSet(
    session: DesktopRuntimeControlSessionImplV1,
    params: TerminalModelSetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TerminalModelStateV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "commandId",
      "model",
      "expectedRevision",
      ...("reasoningEffort" in params ? ["reasoningEffort"] : []),
    ]);
    if (this.capabilities.newConversationModelSelectionV1) return this.sessionModelSelection(session, { ...params, threadId: "" }, true, context);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    assertString(params.model, 1, 200);
    const expectedRevision = parseU64(params.expectedRevision);
    if (params.reasoningEffort !== undefined &&
      !["low", "medium", "high", "xhigh"].includes(params.reasoningEffort)) {
      fail("INVALID_INPUT");
    }
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
    );
    const source = await this.sourceFor(session, callContext);
    this.checkInstances(params);
    if (!source.modelList) fail("CAPABILITY_UNAVAILABLE");
    const catalog = await this.runSourceRead(
      source,
      params.expectedAppServerInstanceId,
      () => source.modelList!(),
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
      callContext,
    );
    if (!catalog.models.includes(params.model)) fail("INVALID_INPUT");
    const current = this.terminalModelState(catalog);
    if (expectedRevision !== BigInt(current.revision)) fail("STALE_SNAPSHOT");
    this.terminalModelPreference = {
      model: params.model,
      ...(params.reasoningEffort ? { reasoningEffort: params.reasoningEffort } : {}),
      revision: expectedRevision + 1n,
    };
    return this.terminalModelState(catalog);
  }

  private terminalModelState(catalog: DesktopRuntimeModelListV1): TerminalModelStateV1 {
    const selectedModel = this.terminalModelPreference?.model ?? catalog.defaultModel;
    if (!selectedModel) fail("CONTROL_CONTRACT_UNVERIFIED");
    return {
      threadId: "",
      currentModel: catalog.defaultModel,
      selectedModel,
      models: [...catalog.models],
      revision: (this.terminalModelPreference?.revision ?? 1n).toString(),
      running: this.activeTasks.size > 0,
      ...(this.terminalModelPreference?.reasoningEffort
        ? { reasoningEffort: this.terminalModelPreference.reasoningEffort }
        : {}),
    };
  }

  async sessionThreadGoalGet(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadGoalGetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalGetResultV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "threadId",
    ]);
    assertInstanceParams(params);
    assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
    );
    const source = await this.sourceFor(session, callContext);
    this.checkInstances(params);
    if (!this.capabilities.threadGoal) fail("CAPABILITY_UNAVAILABLE");
    const result = await this.runSourceRead(
      source,
      params.expectedAppServerInstanceId,
      () => source.threadGoalGet(cloneJson(params)),
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
      callContext,
    );
    exactKeys(result, ["goal"]);
    if (result.goal !== null) assertThreadGoal(result.goal);
    return cloneJson(result);
  }

  async sessionThreadGoalSet(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadGoalSetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalSetResultV1> {
    assertThreadGoalSetParams(params);
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
    );
    return this.idempotent(
      session,
      "thread.goal.set",
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(
          session,
          callContext,
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
        );
        this.checkInstances(params);
        if (!this.capabilities.threadGoal) fail("CAPABILITY_UNAVAILABLE");
        return source;
      },
      async source => {
        this.authorizeMutation(
          session,
          "thread.goal.set",
          params.commandId,
          null,
          callContext,
        );
        const result = await this.runSourceWrite(
          source,
          params.expectedAppServerInstanceId,
          () => source.threadGoalSet(cloneJson(params)),
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
          callContext,
        );
        exactKeys(result, ["commandId", "goal"]);
        if (result.commandId !== params.commandId) fail("CONTROL_CONTRACT_UNVERIFIED");
        assertThreadGoal(result.goal);
        return cloneJson(result);
      },
    );
  }

  async sessionThreadGoalClear(
    session: DesktopRuntimeControlSessionImplV1,
    params: ThreadGoalClearParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalClearResultV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "commandId",
      "threadId",
    ]);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
    );
    return this.idempotent(
      session,
      "thread.goal.clear",
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(session, callContext);
        this.checkInstances(params);
        if (!this.capabilities.threadGoal) fail("CAPABILITY_UNAVAILABLE");
        return source;
      },
      async source => {
        this.authorizeMutation(session, "thread.goal.clear", params.commandId, null, callContext);
        const result = await this.runSourceWrite(
          source,
          params.expectedAppServerInstanceId,
          () => source.threadGoalClear(cloneJson(params)),
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
          callContext,
        );
        exactKeys(result, ["commandId", "threadId", "cleared"]);
        if (result.commandId !== params.commandId ||
          result.threadId !== params.threadId ||
          typeof result.cleared !== "boolean") {
          fail("CONTROL_CONTRACT_UNVERIFIED");
        }
        return cloneJson(result);
      },
    );
  }

  async sessionScheduledTaskList(
    session: DesktopRuntimeControlSessionImplV1,
    params: ScheduledTaskListParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskListResultV1> {
    exactKeys(params, ["expectedRuntimeInstanceId", "expectedAppServerInstanceId"]);
    assertInstanceParams(params);
    const callContext = this.deriveCallContext(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs);
    const source = await this.sourceFor(session, callContext);
    this.checkInstances(params);
    if (!this.capabilities.scheduledTasks) fail("CAPABILITY_UNAVAILABLE");
    const result = await this.runSourceRead(
      source,
      params.expectedAppServerInstanceId,
      () => source.scheduledTaskList(cloneJson(params)),
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
      callContext,
    );
    exactKeys(result, ["data"]);
    if (!Array.isArray(result.data) || result.data.length > DESKTOP_RUNTIME_CONTROL_LIMITS.maxScheduledTasks) {
      fail("CONTROL_CONTRACT_UNVERIFIED");
    }
    for (const task of result.data) assertScheduledTask(task);
    return cloneJson(result);
  }

  async sessionScheduledTaskCreate(
    session: DesktopRuntimeControlSessionImplV1,
    params: ScheduledTaskCreateParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskMutationResultV1> {
    return this.sessionScheduledTaskMutation(session, params, "create", context);
  }

  async sessionScheduledTaskUpdate(
    session: DesktopRuntimeControlSessionImplV1,
    params: ScheduledTaskUpdateParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskMutationResultV1> {
    return this.sessionScheduledTaskMutation(session, params, "update", context);
  }

  private async sessionScheduledTaskMutation(
    session: DesktopRuntimeControlSessionImplV1,
    params: ScheduledTaskCreateParamsV1 | ScheduledTaskUpdateParamsV1,
    operation: "create" | "update",
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskMutationResultV1> {
    assertScheduledTaskMutationParams(params, operation);
    const commandOperation = `scheduled_task.${operation}` as const;
    const callContext = this.deriveCallContext(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs);
    return this.idempotent(
      session,
      commandOperation,
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(session, callContext);
        this.checkInstances(params);
        if (!this.capabilities.scheduledTasks) fail("CAPABILITY_UNAVAILABLE");
        return source;
      },
      async source => {
        this.authorizeMutation(session, commandOperation, params.commandId, null, callContext);
        const result = await this.runSourceWrite(
          source,
          params.expectedAppServerInstanceId,
          () => operation === "create"
            ? source.scheduledTaskCreate(cloneJson(params as ScheduledTaskCreateParamsV1))
            : source.scheduledTaskUpdate(cloneJson(params as ScheduledTaskUpdateParamsV1)),
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
          callContext,
        );
        exactKeys(result, ["commandId", "task"]);
        if (result.commandId !== params.commandId) fail("CONTROL_CONTRACT_UNVERIFIED");
        assertScheduledTask(result.task);
        return cloneJson(result);
      },
    );
  }

  async sessionScheduledTaskDelete(
    session: DesktopRuntimeControlSessionImplV1,
    params: ScheduledTaskDeleteParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskDeleteResultV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId", "expectedAppServerInstanceId", "commandId", "taskId",
    ]);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    assertString(params.taskId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    const callContext = this.deriveCallContext(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs);
    return this.idempotent(
      session,
      "scheduled_task.delete",
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(session, callContext);
        this.checkInstances(params);
        if (!this.capabilities.scheduledTasks) fail("CAPABILITY_UNAVAILABLE");
        return source;
      },
      async source => {
        this.authorizeMutation(session, "scheduled_task.delete", params.commandId, null, callContext);
        const result = await this.runSourceWrite(
          source,
          params.expectedAppServerInstanceId,
          () => source.scheduledTaskDelete(cloneJson(params)),
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
          callContext,
        );
        exactKeys(result, ["commandId", "taskId", "status"]);
        if (result.commandId !== params.commandId || result.taskId !== params.taskId ||
          (result.status !== "deleted" && result.status !== "not_found")) {
          fail("CONTROL_CONTRACT_UNVERIFIED");
        }
        return cloneJson(result);
      },
    );
  }

  async sessionOpenEventStream(
    session: DesktopRuntimeControlSessionImplV1,
    params: OpenEventStreamParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopEventStreamV1> {
    exactKeys(params, ["after", "resetPolicy"]);
    if (params.resetPolicy !== "snapshot") fail("INVALID_INPUT");
    if (params.after !== null) {
      exactKeys(params.after, ["streamId", "seq"]);
      assertUuid(params.after.streamId);
      parseU64(params.after.seq);
    }
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
    );
    await this.sourceFor(session, callContext);
    if (this.eventStream) fail("EVENT_STREAM_ALREADY_OPEN");
    const identity = this.requireAppServerIdentity();
    this.pruneReplay();

    let bootstrap: EventStreamBootstrapV1;
    let replay: ReplayEntry[] = [];
    if (params.after === null) {
      bootstrap = {
        mode: "snapshot",
        resetReason: "no_cursor",
        resumeAfter: null,
        firstExpectedSeq: String(this.sequence + 1n),
        snapshot: this.snapshot(),
      };
    } else if (params.after.streamId !== identity.streamId) {
      bootstrap = {
        mode: "snapshot",
        resetReason: "stream_changed",
        resumeAfter: null,
        firstExpectedSeq: String(this.sequence + 1n),
        snapshot: this.snapshot(),
      };
    } else {
      const after = parseU64(params.after.seq);
      const earliest = this.replay.length > 0
        ? parseU64(this.replay[0].event.cursor.seq)
        : this.sequence + 1n;
      if (after > this.sequence || after + 1n < earliest) {
        bootstrap = {
          mode: "snapshot",
          resetReason: "cursor_expired",
          resumeAfter: null,
          firstExpectedSeq: String(this.sequence + 1n),
          snapshot: this.snapshot(),
        };
      } else {
        replay = this.replay.filter(entry => parseU64(entry.event.cursor.seq) > after);
        bootstrap = {
          mode: "resume",
          resetReason: null,
          resumeAfter: cloneJson(params.after),
          firstExpectedSeq: String(after + 1n),
          snapshot: null,
        };
      }
    }
    const replayBytes = replay.reduce(
      (total, entry) => total + entry.bytes,
      0,
    );
    if (
      replay.length > DESKTOP_RUNTIME_CONTROL_LIMITS.consumerMaxEvents
      || replayBytes > DESKTOP_RUNTIME_CONTROL_LIMITS.consumerMaxBytes
    ) {
      fail("BACKPRESSURE_OVERFLOW");
    }
    const stream = new DesktopEventStreamImplV1(
      cloneJson(bootstrap),
      replay,
      closed => {
        if (this.eventStream === closed) this.eventStream = null;
      },
    );
    this.eventStream = stream;
    return stream;
  }

  async sessionSteer(
    session: DesktopRuntimeControlSessionImplV1,
    params: SteerParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandAcceptedV1> {
    exactKeys(params, ["commandId", "target", "message"]);
    assertUuid(params.commandId);
    assertControlTarget(params.target);
    assertString(params.message, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxSteerUtf8Bytes);
    if (params.message.trim() === "") fail("INVALID_INPUT");
    return this.control(
      session,
      "steer",
      cloneJson(params),
      context,
    );
  }

  async sessionInterrupt(
    session: DesktopRuntimeControlSessionImplV1,
    params: InterruptParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandAcceptedV1> {
    exactKeys(params, ["commandId", "target"]);
    assertUuid(params.commandId);
    assertControlTarget(params.target);
    return this.control(session, "interrupt", cloneJson(params), context);
  }

  async sessionControlBatch(
    session: DesktopRuntimeControlSessionImplV1,
    params: BatchControlParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<BatchControlResultV1> {
    this.assertBatch(params);
    const batchContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.batchDeadlineMs,
    );
    return this.idempotent(
      session,
      "turn.control_batch",
      params.commandId,
      params,
      async () => {
        await this.sourceFor(
          session,
          batchContext,
          DESKTOP_RUNTIME_CONTROL_LIMITS.batchDeadlineMs,
        );
        const identity = this.requireAppServerIdentity();
        if (params.expectedRuntimeInstanceId !== identity.runtimeInstanceId) {
          fail("RUNTIME_INSTANCE_MISMATCH");
        }
        if (params.expectedAppServerInstanceId !== identity.appServerInstanceId) {
          fail("APP_SERVER_INSTANCE_MISMATCH");
        }
        if (params.expectedStreamId !== identity.streamId) fail("EVENT_STREAM_CHANGED");
        if (params.expectedRegistryRevision !== this.registryRevision) fail("STALE_SNAPSHOT");
        if (!this.capabilities.batchControl) fail("CAPABILITY_UNAVAILABLE");
        let targets: ControlTargetV1[];
        if (params.selection.mode === "all_active") {
          if (!this.capabilities.allActiveControl ||
            this.completeness !== "complete" ||
            this.activeTasksTruncated) {
            fail("CAPABILITY_UNAVAILABLE");
          }
          targets = [...this.activeTasks.values()].map(task => ({
            key: cloneJson(task.key),
            expectedStreamId: identity.streamId,
            expectedControlRevision: task.controlRevision,
          }));
        } else {
          targets = params.selection.targets.map(target => cloneJson(target));
        }
        if (targets.length > DESKTOP_RUNTIME_CONTROL_LIMITS.maxBatchTargets) {
          fail("BATCH_LIMIT_EXCEEDED");
        }
        targets.sort((left, right) => {
          const thread = Buffer.compare(
            Buffer.from(left.key.threadId),
            Buffer.from(right.key.threadId),
          );
          return thread ||
            Buffer.compare(Buffer.from(left.key.turnId), Buffer.from(right.key.turnId));
        });
        return {
          targets,
          frozenRegistryRevision: this.registryRevision,
        };
      },
      async ({ targets, frozenRegistryRevision }, entry) => {
      this.authorizeMutation(
        session,
        "turn.control_batch",
        params.commandId,
        null,
        batchContext,
      );
      const results: BatchControlItemV1[] = [];
      for (let targetIndex = 0; targetIndex < targets.length; targetIndex += 1) {
        const target = targets[targetIndex];
        const itemCommandId = deterministicUuid(params.commandId, target);
        try {
          const receipt = params.operation.type === "steer"
            ? await this.control(session, "steer", {
                commandId: itemCommandId,
                target,
                message: params.operation.message,
              }, batchContext)
            : await this.control(
                session,
                "interrupt",
                { commandId: itemCommandId, target },
                batchContext,
              );
          const child = commandResultStoreState(this.commandResultStore).ledger.get(this.commandLedgerKey(session.clientInstanceId, itemCommandId));
          if (child?.sideAcks) (entry.sideAcks ??= []).push(...child.sideAcks);
          results.push({
            target: cloneJson(target.key),
            status: "accepted",
            receipt,
            error: null,
          });
        } catch (error) {
          const shape = error instanceof DesktopRuntimeControlErrorV1
            ? cloneJson(error.shape)
            : desktopControlErrorShapeV1("INTERNAL_ERROR");
          const code = shape.code;
          results.push({
            target: cloneJson(target.key),
            status: code === "TURN_NOT_ACTIVE"
              ? "already_terminal"
              : code === "IDEMPOTENCY_RESULT_UNKNOWN"
                ? "unknown"
                : code === "SOURCE_TIMEOUT"
                  || code === "EVENT_STREAM_CHANGED"
                  || code === "REMOTE_CONTROL_DISABLED"
                  ? "not_dispatched"
                  : "rejected",
            receipt: null,
            error: shape,
          });
          if (
            code === "SOURCE_TIMEOUT"
            || code === "EVENT_STREAM_CHANGED"
            || code === "REMOTE_CONTROL_DISABLED"
          ) {
            for (
              let remainingIndex = targetIndex + 1;
              remainingIndex < targets.length;
              remainingIndex += 1
            ) {
              results.push({
                target: cloneJson(targets[remainingIndex].key),
                status: "not_dispatched",
                receipt: null,
                error: cloneJson(shape),
              });
            }
            break;
          }
        }
      }
      const accepted = results.filter(result => result.status === "accepted").length;
      return {
        commandId: params.commandId,
        status: accepted === results.length
          ? "complete"
          : accepted === 0
            ? "failed"
            : "partial",
        frozenRegistryRevision,
        results,
      };
      },
      batchContext,
    );
  }

  async sessionRespondServerRequest(
    session: DesktopRuntimeControlSessionImplV1,
    params: ServerRequestRespondParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ServerRequestRespondResultV1> {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "commandId",
      "requestId",
      "response",
    ]);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    assertString(params.requestId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    const response = asRecord(params.response);
    if (!response || (response.kind !== "approval" && response.kind !== "user_input")) {
      fail("INVALID_INPUT");
    }
    if (response.kind === "approval") {
      exactKeys(response, ["kind", "decision", "reason"]);
      if (!["approve", "approve_once", "approve_session", "reject"].includes(
        response.decision as string,
      )) {
        fail("INVALID_INPUT");
      }
      if (response.reason !== null) {
        assertString(response.reason, 0, DESKTOP_RUNTIME_CONTROL_LIMITS.maxProgressSummaryUtf8Bytes);
      }
    } else {
      exactKeys(response, ["kind", "response"]);
      assertString(response.response, 0, DESKTOP_RUNTIME_CONTROL_LIMITS.maxPromptUtf8Bytes);
    }
    const callContext = this.deriveCallContext(
      context,
      DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
    );
    return this.idempotent(
      session,
      "server_request.respond",
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(
          session,
          callContext,
          DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
        );
        this.checkInstances(params);
        if (!this.capabilities.serverRequestResponse) fail("CAPABILITY_UNAVAILABLE");
        return source;
      },
      async source => {
        this.authorizeMutation(
          session,
          "server_request.respond",
          params.commandId,
          null,
          callContext,
        );
        const pendingRequest = this.pendingServerRequests.get(params.requestId);
        if (!pendingRequest) fail("SOURCE_REJECTED");
        try {
          await this.runSourceWrite(
            source,
            params.expectedAppServerInstanceId,
            () => source.respondServerRequest({
              requestId: params.requestId,
              request: cloneJson(pendingRequest),
              response: cloneJson(params.response),
            }),
            DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs,
            callContext,
          );
        } catch (error) {
          // A request rejected by the current app-server is no longer
          // actionable.  Retaining it in the authoritative snapshot leaves a
          // permanently unclickable approval on mobile.
          if (error instanceof DesktopRuntimeControlErrorV1 && error.code === "SOURCE_REJECTED") {
            this.pendingServerRequests.delete(params.requestId);
          }
          throw error;
        }
        this.pendingServerRequests.delete(params.requestId);
        return {
          commandId: params.commandId,
          requestId: params.requestId,
          accepted: true,
        };
      },
    );
  }

  async sessionCommandResult(
    session: DesktopRuntimeControlSessionImplV1,
    params: CommandResultQueryParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandResultQueryResultV1> {
    exactKeys(params, ["commandId"]);
    assertUuid(params.commandId);
    this.ensureSession(session);
    this.assertCallCurrent(context);
    this.pruneLedger();
    const entry = commandResultStoreState(this.commandResultStore).ledger.get(
      this.commandLedgerKey(
        session.clientInstanceId,
        params.commandId,
      ),
    );
    if (!entry) {
      return {
        commandId: params.commandId,
        status: "not_found",
        operation: null,
        startedAt: null,
        completedAt: null,
        expiresAt: null,
        result: null,
        error: null,
      };
    }
    const completedAt = entry.settledAtMs === null
      ? null
      : safeIso(entry.settledAtMs);
    return {
      commandId: entry.commandId,
      status: entry.status,
      operation: entry.operation,
      startedAt: safeIso(entry.createdAtMs),
      completedAt,
      expiresAt: entry.settledAtMs === null
        ? null
        : safeIso(
            entry.settledAtMs
              + DESKTOP_RUNTIME_CONTROL_LIMITS.idempotencyTtlMs,
          ),
      result: entry.result === null ? null : cloneJson(entry.result),
      error: entry.error === null ? null : cloneJson(entry.error),
    };
  }

  async closeSession(
    session: DesktopRuntimeControlSessionImplV1,
    params: CloseDesktopSessionParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<void> {
    exactKeys(params, ["reason"]);
    if (!["host_stop", "desktop_quit", "fatal_error"].includes(params.reason)) {
      fail("INVALID_INPUT");
    }
    this.assertCallCurrent(context);
    if (this.session !== session) return;
    this.eventStream?.finish();
    this.eventStream = null;
    this.session = null;
  }

  private async control(
    session: DesktopRuntimeControlSessionImplV1,
    operation: "steer" | "interrupt",
    params: SteerParamsV1 | InterruptParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandAcceptedV1> {
    const sourceTimeoutMs = operation === "interrupt"
      ? DESKTOP_RUNTIME_CONTROL_LIMITS.sourceInterruptTimeoutMs
      : DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs;
    const callContext = this.deriveCallContext(
      context,
      sourceTimeoutMs,
    );
    return this.idempotent(
      session,
      operation === "steer" ? "turn.steer" : "turn.interrupt",
      params.commandId,
      params,
      async () => {
        const source = await this.sourceFor(
          session,
          callContext,
          sourceTimeoutMs,
        );
        const identity = this.requireAppServerIdentity();
        const target = params.target;
        if (target.key.runtimeInstanceId !== identity.runtimeInstanceId) {
          fail("RUNTIME_INSTANCE_MISMATCH");
        }
        if (target.key.appServerInstanceId !== identity.appServerInstanceId) {
          fail("APP_SERVER_INSTANCE_MISMATCH");
        }
        if (target.expectedStreamId !== identity.streamId) fail("EVENT_STREAM_CHANGED");
        if (target.key.hostId !== DESKTOP_LOCAL_HOST_ID) fail("INVALID_INPUT");
        const key = taskKeyString(target.key);
        const task = this.activeTasks.get(key);
        if (!task || !taskKeysEqual(task.key, target.key)) fail("TURN_NOT_ACTIVE");
        if (task.controlRevision !== target.expectedControlRevision) fail("STALE_TASK");
        if (operation === "steer" ? !task.canSteer : !task.canInterrupt) {
          fail("STALE_TASK");
        }
        if (operation === "steer" && !this.capabilities.steer ||
          operation === "interrupt" && !this.capabilities.interrupt) {
          fail("CAPABILITY_UNAVAILABLE");
        }
        return { source, identity, target, key, task };
      },
      async ({ source, identity, target, key }, entry) => {
      if (this.source?.identity !== source.identity) {
        fail("EVENT_STREAM_CHANGED");
      }
      const dispatchTask = this.activeTasks.get(key);
      if (!dispatchTask || !taskKeysEqual(dispatchTask.key, target.key)) {
        fail("TURN_NOT_ACTIVE");
      }
      if (dispatchTask.controlRevision !== target.expectedControlRevision ||
        (operation === "steer" ? !dispatchTask.canSteer : !dispatchTask.canInterrupt)) {
        fail("STALE_TASK");
      }
      this.authorizeMutation(
        session,
        operation === "steer" ? "turn.steer" : "turn.interrupt",
        params.commandId,
        null,
        callContext,
      );
      const remainingSourceTimeoutMs = this.remainingCallTimeout(
        callContext,
        sourceTimeoutMs,
      );
      if (operation === "steer" && source.acceptSideSteer) {
        const sideParams = cloneJson(params as SteerParamsV1);
        if (await this.acceptSideControl(session, source, sideParams, callContext)) {
          entry.sideAcks = [async (replaySession, replayContext) => {
            const replaySource = await this.sourceFor(replaySession, replayContext, sourceTimeoutMs);
            this.authorizeMutation(replaySession, "turn.steer", sideParams.commandId, null, replayContext);
            if (!replaySource.acceptSideSteer || !await this.acceptSideControl(replaySession, replaySource, sideParams, replayContext)) fail("IDEMPOTENCY_RESULT_UNKNOWN");
          }];
          return { commandId: params.commandId, operation, target: cloneJson(target.key), streamId: identity.streamId,
            acceptedAt: safeIso(this.now()), acceptedControlRevision: dispatchTask.controlRevision, status: "accepted" };
        }
        // A declined side admission may await owner/source work. Recheck the
        // original native control fences immediately before its actual write.
        const current = this.activeTasks.get(key);
        if (!current || !taskKeysEqual(current.key, target.key)) fail("TURN_NOT_ACTIVE");
        if (current.controlRevision !== target.expectedControlRevision || !current.canSteer) fail("STALE_TASK");
        this.authorizeMutation(session, "turn.steer", params.commandId, null, callContext);
      }
      const releaseTombstoneProtection =
        this.protectTerminalTaskTombstones();
      try {
        const inFlight = this.updateTaskControl(
          dispatchTask,
          operation === "steer" ? "steer_in_flight" : "interrupt_in_flight",
        );
        this.appendEvent(
          {
            kind: "bridge_control",
            commandId: params.commandId,
            operation,
            target: cloneJson(inFlight.key),
            controlRevision: inFlight.controlRevision,
            state: "in_flight",
            task: cloneJson(inFlight),
          },
          {
            threadId: target.key.threadId,
            turnId: target.key.turnId,
            itemId: null,
          },
        );
        const sourceIdentity = source.identity;
        try {
          if (operation === "steer") {
            const sourceParams = cloneJson(params as SteerParamsV1);
            sourceParams.message = sourceParams.message.trim();
            await withTimeout(
              source.steer(sourceParams),
              remainingSourceTimeoutMs,
            );
          } else {
            await withTimeout(
              source.interrupt(cloneJson(params as InterruptParamsV1)),
              remainingSourceTimeoutMs,
            );
          }
          this.assertCallCurrent(callContext);
          await this.assertSourceStillCurrent(
            sourceIdentity,
            identity.appServerInstanceId,
            callContext,
            sourceTimeoutMs,
          );
        } catch (error) {
          const explicitlyRejected = error instanceof DesktopRuntimeControlErrorV1 &&
            error.code === "SOURCE_REJECTED";
          if (this.source?.identity === sourceIdentity) {
            const current = this.activeTasks.get(key);
            if (current) {
              const failed = this.updateTaskControl(
                current,
                explicitlyRejected ? "idle" : "outcome_unknown",
              );
              this.appendEvent(
                {
                  kind: "bridge_control",
                  commandId: params.commandId,
                  operation,
                  target: cloneJson(failed.key),
                  controlRevision: failed.controlRevision,
                  state: explicitlyRejected ? "rejected" : "unknown",
                  task: cloneJson(failed),
                },
                {
                  threadId: target.key.threadId,
                  turnId: target.key.turnId,
                  itemId: null,
                },
              );
            }
          }
          if (explicitlyRejected) throw error;
          fail("IDEMPOTENCY_RESULT_UNKNOWN");
        }
        const current = this.activeTasks.get(key);
        let acceptedRevision = current?.controlRevision ?? inFlight.controlRevision;
        if (current) {
          const accepted = this.updateTaskControl(
            current,
            operation === "steer" ? "idle" : "interrupt_requested",
          );
          acceptedRevision = accepted.controlRevision;
          this.appendEvent(
            {
              kind: "bridge_control",
              commandId: params.commandId,
              operation,
              target: cloneJson(accepted.key),
              controlRevision: accepted.controlRevision,
              state: "accepted",
              task: cloneJson(accepted),
            },
            {
              threadId: target.key.threadId,
              turnId: target.key.turnId,
              itemId: null,
            },
          );
        }
        return {
          commandId: params.commandId,
          operation,
          target: cloneJson(target.key),
          streamId: identity.streamId,
          acceptedAt: safeIso(this.now()),
          acceptedControlRevision: acceptedRevision,
          status: "accepted",
        };
      } finally {
        releaseTombstoneProtection();
      }
      },
      callContext,
    );
  }

  private async acceptSideControl(
    session: DesktopRuntimeControlSessionImplV1, source: DesktopRuntimeSourceConnectionV1,
    params: SteerParamsV1, context: DesktopRuntimeLocalCallContextV1,
  ): Promise<boolean> {
    const ack = context.responseAck;
    if (!ack || !source.acceptSideSteer) fail("CONTROL_CONTRACT_UNVERIFIED");
    const identity = this.requireAppServerIdentity();
    this.ensureSession(session); this.assertCallCurrent(context);
    const accepted = await withTimeout(source.acceptSideSteer(params, {
      requestId: ack.requestId, connectionId: ack.connectionId, hostId: DESKTOP_LOCAL_HOST_ID, commandId: params.commandId,
    }), this.remainingCallTimeout(context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs));
    this.assertCallCurrent(context);
    await this.assertSourceStillCurrent(source.identity, identity.appServerInstanceId, context, DESKTOP_RUNTIME_CONTROL_LIMITS.sourceControlTimeoutMs);
    if (accepted === null) return false;
    if (!accepted || typeof accepted.afterAck !== "function") fail("CONTROL_CONTRACT_UNVERIFIED");
    ack.register(() => accepted.afterAck());
    return true;
  }

  private updateTaskControl(
    task: ActiveTaskV1,
    state: TaskControlStateV1,
  ): ActiveTaskV1 {
    const key = taskKeyString(task.key);
    const currentAuthority = this.taskControlAuthorities.get(key);
    if (!currentAuthority) fail("INTERNAL_ERROR");
    const authority: TaskControlAuthorityV1 = {
      ...currentAuthority,
      revision: incrementU64(currentAuthority.revision),
      state,
    };
    this.taskControlAuthorities.set(key, authority);
    const controlsIdle = state === "idle";
    const next: ActiveTaskV1 = {
      ...task,
      controlRevision: authority.revision,
      controlState: state,
      canSteer:
        controlsIdle && authority.sourceCanSteer && this.capabilities.steer,
      canInterrupt:
        controlsIdle && authority.sourceCanInterrupt && this.capabilities.interrupt,
      updatedAt: safeIso(this.now()),
    };
    this.activeTasks.set(key, next);
    this.registryRevision = incrementU64(this.registryRevision);
    return next;
  }

  private async assertSourceStillCurrent(
    identity: object,
    expectedAppServerInstanceId: UUID,
    context?: DesktopRuntimeLocalCallContextV1,
    maximumDurationMs: number = DESKTOP_RUNTIME_CONTROL_LIMITS.sourceReadTimeoutMs,
  ): Promise<void> {
    const next = await this.refreshBinding(context, maximumDurationMs);
    this.assertCallCurrent(context);
    if (
      !next
      || next.identity !== identity
      || this.appServerInstanceId !== expectedAppServerInstanceId
    ) {
      fail("IDEMPOTENCY_RESULT_UNKNOWN");
    }
  }

  private async runSourceRead<T>(
    source: DesktopRuntimeSourceConnectionV1,
    expectedAppServerInstanceId: UUID,
    invoke: () => Promise<T>,
    timeoutMs: number,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<T> {
    const remainingTimeoutMs = this.remainingCallTimeout(context, timeoutMs);
    if (
      this.source?.identity !== source.identity
      || this.appServerInstanceId !== expectedAppServerInstanceId
    ) {
      fail("EVENT_STREAM_CHANGED");
    }
    const result = await withTimeout(invoke(), remainingTimeoutMs);
    this.assertCallCurrent(context);
    const next = await this.refreshBinding(context, timeoutMs);
    this.assertCallCurrent(context);
    if (
      !next
      || next.identity !== source.identity
      || this.appServerInstanceId !== expectedAppServerInstanceId
    ) {
      fail("EVENT_STREAM_CHANGED");
    }
    return result;
  }

  private async runSourceWrite<T>(
    source: DesktopRuntimeSourceConnectionV1,
    expectedAppServerInstanceId: UUID,
    invoke: () => Promise<T>,
    timeoutMs: number,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<T> {
    let dispatched = false;
    try {
      const remainingTimeoutMs = this.remainingCallTimeout(context, timeoutMs);
      if (
        this.source?.identity !== source.identity
        || this.appServerInstanceId !== expectedAppServerInstanceId
      ) {
        fail("EVENT_STREAM_CHANGED");
      }
      dispatched = true;
      const result = await withTimeout(invoke(), remainingTimeoutMs);
      // A resolved source mutation is already a definitive official result.
      // The Host transport can disappear between the official response and
      // delivery to mobile (for example during a resident Host rebind). Keep
      // the successful result in the Runtime-owned idempotency ledger so the
      // same command ID can recover it after reconnect; converting it to
      // IDEMPOTENCY_RESULT_UNKNOWN would strand an already-created thread.
      return result;
    } catch (error) {
      this.options.onDiagnostic?.("source_write_failed", {
        dispatched,
        ...sourceFailureDiagnostic(error),
        sourceIdentityCurrent: this.source?.identity === source.identity,
        appServerInstanceCurrent:
          this.appServerInstanceId === expectedAppServerInstanceId,
      });
      if (!dispatched && error instanceof DesktopRuntimeControlErrorV1) {
        throw error;
      }
      if (error instanceof DesktopRuntimeControlErrorV1 &&
        (error.code === "SOURCE_REJECTED" ||
          error.code === "IDEMPOTENCY_RESULT_UNKNOWN")) {
        throw error;
      }
      const definitiveFailure = definitiveSourceWriteFailure(error);
      if (definitiveFailure) throw definitiveFailure;
      fail("IDEMPOTENCY_RESULT_UNKNOWN");
    }
  }

  private authorizeMutation(
    session: DesktopRuntimeControlSessionImplV1,
    method: DesktopRuntimeMutationMethodV1,
    commandId: UUID,
    execution: DesktopRuntimeMutationAuthorizationRequestV1["execution"],
    context?: DesktopRuntimeLocalCallContextV1,
  ): void {
    this.assertCallCurrent(context);
    const authorization = session.mutationAuthorization;
    const currentAuthorization =
      this.options.captureMutationAuthorization?.() ?? null;
    if (
      !authorization
      || !this.options.captureMutationAuthorization
      || currentAuthorization !== authorization
      || !this.options.authorizeMutation
    ) {
      this.options.onMutationAuthorizationRejected?.({
        method,
        sessionAuthorizationPresent: authorization !== null,
        currentAuthorizationPresent: currentAuthorization !== null,
        authorizationMatches:
          authorization !== null && currentAuthorization === authorization,
        authorizeMutationPresent: Boolean(this.options.authorizeMutation),
      });
      fail("REMOTE_CONTROL_DISABLED");
    }
    let allowed = false;
    try {
      allowed = this.options.authorizeMutation({
        authorization,
        method,
        commandId,
        execution: execution ? cloneJson(execution) : null,
      }) === true;
    } catch (error) {
      if (error instanceof DesktopRuntimeControlErrorV1) throw error;
      allowed = false;
    }
    if (!allowed) fail("REMOTE_CONTROL_DISABLED");
  }

  private callDeadline(
    context: DesktopRuntimeLocalCallContextV1 | undefined,
    maximumDurationMs: number,
  ): number {
    const now = this.deadlineNow();
    if (!Number.isSafeInteger(now) || now < 0) fail("SOURCE_TIMEOUT");
    const localDeadline = now + maximumDurationMs;
    if (!context) return localDeadline;
    this.assertCallContextShape(context);
    return Math.min(localDeadline, context.deadlineAtMs);
  }

  private remainingCallTimeout(
    context: DesktopRuntimeLocalCallContextV1 | undefined,
    maximumDurationMs: number,
  ): number {
    this.assertCallCurrent(context);
    const remaining = this.callDeadline(context, maximumDurationMs)
      - this.deadlineNow();
    if (!Number.isSafeInteger(remaining) || remaining <= 0) {
      fail("SOURCE_TIMEOUT");
    }
    return remaining;
  }

  private remainingUntilDeadline(
    deadlineAtMs: number,
    context?: DesktopRuntimeLocalCallContextV1,
  ): number {
    this.assertCallCurrent(context);
    const remaining = deadlineAtMs - this.deadlineNow();
    if (!Number.isSafeInteger(remaining) || remaining <= 0) {
      fail("SOURCE_TIMEOUT");
    }
    return remaining;
  }

  private deriveCallContext(
    context: DesktopRuntimeLocalCallContextV1 | undefined,
    maximumDurationMs: number,
  ): DesktopRuntimeLocalCallContextV1 {
    if (!context) {
      return {
        deadlineAtMs: this.callDeadline(undefined, maximumDurationMs),
        transportEpoch: 1n,
        isTransportCurrent: () => true,
      };
    }
    this.assertCallContextShape(context);
    return {
      deadlineAtMs: this.callDeadline(context, maximumDurationMs),
      transportEpoch: context.transportEpoch,
      isTransportCurrent: context.isTransportCurrent,
      ...(context.responseAck ? { responseAck: context.responseAck } : {}),
    };
  }

  private assertCallCurrent(
    context: DesktopRuntimeLocalCallContextV1 | undefined,
  ): void {
    if (!context) return;
    this.assertCallContextShape(context);
    let transportCurrent = false;
    try {
      transportCurrent = context.isTransportCurrent() === true;
    } catch {}
    if (!transportCurrent) fail("EVENT_STREAM_CHANGED");
    if (context.deadlineAtMs <= this.deadlineNow()) fail("SOURCE_TIMEOUT");
  }

  private assertCallContextShape(
    context: DesktopRuntimeLocalCallContextV1,
  ): void {
    if (
      !context
      || !Number.isSafeInteger(context.deadlineAtMs)
      || context.deadlineAtMs <= 0
      || typeof context.transportEpoch !== "bigint"
      || context.transportEpoch <= 0n
      || typeof context.isTransportCurrent !== "function"
    ) {
      fail("INVALID_INPUT");
    }
  }

  private async authorize(
    cwd: string | null,
    attachments: readonly LocalTurnAttachmentV1[],
  ): Promise<void> {
    if (!this.options.authorizeExecution ||
      !await this.options.authorizeExecution({ cwd, attachments: cloneJson(attachments) })) {
      fail("INVALID_INPUT");
    }
  }

  private assertThreadStart(params: ThreadStartParamsV1): void {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "commandId",
      ...(params.projectId === undefined ? [] : ["projectId"]),
      ...(params.sessionSourceId === undefined ? [] : ["sessionSourceId"]),
      "taskTitle",
      "baseInstructions",
      "execution",
    ]);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    if (params.projectId !== undefined) assertUuid(params.projectId);
    if (params.sessionSourceId !== undefined) {
      assertString(params.sessionSourceId, 1, 64);
    }
    if (params.taskTitle !== null) {
      assertString(params.taskTitle, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxThreadTitleUtf8Bytes);
      if (params.taskTitle.trim() === "") fail("INVALID_INPUT");
    }
    if (params.baseInstructions !== null) {
      assertString(
        params.baseInstructions,
        0,
        DESKTOP_RUNTIME_CONTROL_LIMITS.maxBaseInstructionsUtf8Bytes,
      );
    }
    exactKeys(params.execution, ["cwd", "approvalPolicy", "sandbox"]);
    assertString(
      params.execution.cwd,
      1,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxLocalPathUtf8Bytes,
    );
    assertApprovalAndSandbox(params.execution.approvalPolicy, params.execution.sandbox);
  }

  private assertTurnStart(params: TurnStartParamsV1): void {
    exactKeys(params, [
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "commandId",
      ...(params.sessionSourceId === undefined ? [] : ["sessionSourceId"]),
      "threadId",
      "message",
      ...(params.developerInstructions === undefined ? [] : ["developerInstructions"]),
      "attachments",
      "collaborationMode",
      "approvalPolicy",
      "sandbox",
      ...(params.model === undefined ? [] : ["model"]),
      ...(params.reasoningEffort === undefined ? [] : ["reasoningEffort"]),
    ]);
    assertInstanceParams(params);
    assertUuid(params.commandId);
    if (params.sessionSourceId !== undefined) {
      assertString(params.sessionSourceId, 1, 64);
    }
    assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    assertString(params.message, 0, DESKTOP_RUNTIME_CONTROL_LIMITS.maxPromptUtf8Bytes);
    if (params.model !== undefined) assertString(params.model, 1, 200);
    if (params.reasoningEffort !== undefined &&
      !["low", "medium", "high", "xhigh"].includes(params.reasoningEffort)) {
      fail("INVALID_INPUT");
    }
    if (params.developerInstructions !== undefined) {
      assertString(
        params.developerInstructions,
        1,
        DESKTOP_RUNTIME_CONTROL_LIMITS.maxBaseInstructionsUtf8Bytes,
      );
      if (params.developerInstructions.trim() === "") fail("INVALID_INPUT");
    }
    if (!Array.isArray(params.attachments) ||
      params.attachments.length > DESKTOP_RUNTIME_CONTROL_LIMITS.maxAttachmentsPerTurn ||
      (params.message.trim() === "" && params.attachments.length === 0)) {
      fail("INVALID_INPUT");
    }
    let total = 0n;
    for (const attachment of params.attachments) {
      exactKeys(attachment, [
        "uploadId",
        "filename",
        "contentType",
        "sizeBytes",
        "sha256",
        "localPath",
      ]);
      assertString(attachment.uploadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
      assertString(attachment.filename, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
      assertString(attachment.contentType, 1, 256);
      const size = parseU64(attachment.sizeBytes);
      if (size > BigInt(DESKTOP_RUNTIME_CONTROL_LIMITS.maxAttachmentBytes)) fail("INVALID_INPUT");
      total += size;
      if (typeof attachment.sha256 !== "string" ||
        !/^[0-9a-f]{64}$/.test(attachment.sha256)) {
        fail("INVALID_INPUT");
      }
      assertString(
        attachment.localPath,
        1,
        DESKTOP_RUNTIME_CONTROL_LIMITS.maxLocalPathUtf8Bytes,
      );
    }
    if (total > BigInt(DESKTOP_RUNTIME_CONTROL_LIMITS.maxAttachmentTotalBytes)) {
      fail("INVALID_INPUT");
    }
    if (!["default", "plan"].includes(params.collaborationMode)) fail("INVALID_INPUT");
    assertApprovalAndSandbox(params.approvalPolicy, params.sandbox);
  }

  private assertBatch(params: BatchControlParamsV1): void {
    exactKeys(params, [
      "commandId",
      "expectedRuntimeInstanceId",
      "expectedAppServerInstanceId",
      "expectedStreamId",
      "expectedRegistryRevision",
      "selection",
      "operation",
    ]);
    assertUuid(params.commandId);
    assertUuid(params.expectedRuntimeInstanceId);
    assertUuid(params.expectedAppServerInstanceId);
    assertUuid(params.expectedStreamId);
    parseU64(params.expectedRegistryRevision);
    const selection = asRecord(params.selection);
    if (!selection || !["all_active", "explicit"].includes(selection.mode)) fail("INVALID_INPUT");
    if (selection.mode === "all_active") {
      exactKeys(selection, ["mode"]);
    } else {
      exactKeys(selection, ["mode", "targets"]);
      if (!Array.isArray(selection.targets) || selection.targets.length < 1 ||
        selection.targets.length > DESKTOP_RUNTIME_CONTROL_LIMITS.maxBatchTargets) {
        fail("INVALID_INPUT");
      }
      const seen = new Set<string>();
      for (const target of selection.targets) {
        assertControlTarget(target);
        const key = taskKeyString(target.key);
        if (seen.has(key)) fail("INVALID_INPUT");
        seen.add(key);
      }
    }
    const operation = asRecord(params.operation);
    if (!operation || !["steer", "interrupt"].includes(operation.type)) fail("INVALID_INPUT");
    if (operation.type === "interrupt") {
      exactKeys(operation, ["type"]);
    } else {
      exactKeys(operation, ["type", "message"]);
      assertString(operation.message, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxSteerUtf8Bytes);
      if (operation.message.trim() === "") fail("INVALID_INPUT");
    }
  }

  private async idempotent<T extends DesktopCommandResultPayloadV1, V>(
    session: DesktopRuntimeControlSessionImplV1,
    operation: DesktopCommandOperationV1,
    commandId: UUID,
    params: unknown,
    validate: () => Promise<V>,
    execute: (validated: V, entry: IdempotencyEntry) => Promise<T>,
    ackContext?: DesktopRuntimeLocalCallContextV1,
  ): Promise<T> {
    this.ensureSession(session);
    this.pruneLedger();
    const ledger = commandResultStoreState(this.commandResultStore).ledger;
    const key = this.commandLedgerKey(
      session.clientInstanceId,
      commandId,
    );
    const hash = createHash("sha256").update(canonicalJson(params)).digest("hex");
    const existing = ledger.get(key);
    if (existing) {
      if (existing.operation !== operation || existing.hash !== hash) {
        fail("IDEMPOTENCY_KEY_REUSED");
      }
      const result = await this.replayCommandEntry<T>(existing);
      if (existing.sideAcks) {
        if (!ackContext?.responseAck) fail("CONTROL_CONTRACT_UNVERIFIED");
        for (const prepareAck of existing.sideAcks) await prepareAck(session, ackContext);
      }
      return result;
    }

    this.makeLedgerCapacity();
    const createdAtMs = this.commandReceiptNow();
    const entry: IdempotencyEntry = {
      clientInstanceId: session.clientInstanceId,
      commandId,
      operation,
      hash,
      createdAtMs,
      settledAtMs: null,
      promise: null,
      status: "in_flight",
      result: null,
      error: null,
      payloadBytes: 0,
    };
    ledger.set(key, entry);
    const promise = Promise.resolve().then(async () => {
      let validated: V;
      try {
        validated = await validate();
        this.ensureSession(session);
      } catch (error) {
        // Validation is guaranteed to happen before the official write. Do not
        // freeze a transient pre-dispatch failure for 24 hours, but keep the
        // reservation until every concurrent duplicate has observed it.
        if (ledger.get(key) === entry) this.deleteLedgerEntry(key, entry);
        throw error;
      }

      let result: T;
      try {
        result = await execute(validated, entry);
      } catch (error) {
        throw this.settleCommandFailure(entry, error);
      }

      try {
        const canonical = canonicalJson(result);
        const payloadBytes = utf8Bytes(canonical);
        if (
          payloadBytes
            > DESKTOP_RUNTIME_CONTROL_LIMITS.idempotencyMaxResultBytes
        ) {
          throw new DesktopRuntimeControlErrorV1("RESPONSE_TOO_LARGE");
        }
        if (!this.reserveLedgerPayload(entry, payloadBytes)) {
          throw new DesktopRuntimeControlErrorV1(
            "IDEMPOTENCY_RESULT_UNKNOWN",
          );
        }
        const snapshot = JSON.parse(canonical) as T;
        this.commitLedgerPayload(entry, payloadBytes);
        entry.result = snapshot;
        entry.error = null;
        entry.settledAtMs = this.commandReceiptNow(createdAtMs);
        entry.status = "succeeded";
        entry.promise = null;
        return JSON.parse(canonical) as T;
      } catch (error) {
        const receiptError =
          error instanceof DesktopRuntimeControlErrorV1
            && (
              error.code === "RESPONSE_TOO_LARGE"
              || error.code === "IDEMPOTENCY_RESULT_UNKNOWN"
            )
            ? error
            : new DesktopRuntimeControlErrorV1(
                "IDEMPOTENCY_RESULT_UNKNOWN",
              );
        throw this.settleCommandFailure(entry, receiptError);
      }
    });
    entry.promise = promise;
    return promise;
  }

  private replayCommandEntry<T extends DesktopCommandResultPayloadV1>(
    entry: IdempotencyEntry,
  ): Promise<T> {
    if (entry.status === "in_flight") {
      if (!entry.promise) fail("INTERNAL_ERROR");
      return entry.promise as Promise<T>;
    }
    if (entry.status === "succeeded") {
      if (entry.result === null || entry.error !== null) fail("INTERNAL_ERROR");
      return Promise.resolve(cloneJson(entry.result) as T);
    }
    if (entry.result !== null || entry.error === null) fail("INTERNAL_ERROR");
    return Promise.reject(new DesktopRuntimeControlErrorV1(
      entry.error.code,
      entry.error.current === null ? null : cloneJson(entry.error.current),
    ));
  }

  private pruneLedger(): void {
    const ledger = commandResultStoreState(this.commandResultStore).ledger;
    const oldest =
      this.commandReceiptNow()
      - DESKTOP_RUNTIME_CONTROL_LIMITS.idempotencyTtlMs;
    for (const [key, entry] of ledger) {
      if (
        entry.settledAtMs !== null
        && entry.settledAtMs <= oldest
      ) {
        this.deleteLedgerEntry(key, entry);
      }
    }
  }

  private makeLedgerCapacity(): void {
    this.pruneLedger();
    const ledger = commandResultStoreState(this.commandResultStore).ledger;
    while (ledger.size >= DESKTOP_RUNTIME_CONTROL_LIMITS.idempotencyMaxEntries) {
      let oldestSettled: { key: string; settledAtMs: number } | null = null;
      for (const [key, entry] of ledger) {
        if (entry.settledAtMs === null) continue;
        if (!oldestSettled || entry.settledAtMs < oldestSettled.settledAtMs) {
          oldestSettled = { key, settledAtMs: entry.settledAtMs };
        }
      }
      if (!oldestSettled) fail("IDEMPOTENCY_LEDGER_FULL");
      const entry = ledger.get(oldestSettled.key);
      if (!entry) fail("INTERNAL_ERROR");
      this.deleteLedgerEntry(oldestSettled.key, entry);
    }
  }

  private settleCommandFailure(
    entry: IdempotencyEntry,
    error: unknown,
  ): DesktopRuntimeControlErrorV1 {
    let shape = commandResultErrorShape(error);
    let canonical: string;
    try {
      canonical = canonicalJson(shape);
    } catch {
      shape = desktopControlErrorShapeV1("IDEMPOTENCY_RESULT_UNKNOWN");
      canonical = canonicalJson(shape);
    }
    const payloadBytes = utf8Bytes(canonical);
    if (!this.reserveLedgerPayload(entry, payloadBytes)) {
      // The entry itself already occupies a bounded slot and compact error
      // shapes are far below the total byte budget. Treat an impossible
      // accounting failure conservatively without leaving the entry in flight.
      shape = desktopControlErrorShapeV1("IDEMPOTENCY_RESULT_UNKNOWN");
      canonical = canonicalJson(shape);
    }
    this.commitLedgerPayload(entry, utf8Bytes(canonical));
    entry.result = null;
    entry.error = JSON.parse(canonical) as DesktopControlErrorShapeV1;
    entry.settledAtMs = this.commandReceiptNow(entry.createdAtMs);
    entry.status = "failed";
    entry.promise = null;
    return new DesktopRuntimeControlErrorV1(
      entry.error.code,
      entry.error.current === null ? null : cloneJson(entry.error.current),
    );
  }

  private reserveLedgerPayload(
    entry: IdempotencyEntry,
    payloadBytes: number,
  ): boolean {
    const state = commandResultStoreState(this.commandResultStore);
    while (
      state.payloadBytes - entry.payloadBytes + payloadBytes
        > DESKTOP_RUNTIME_CONTROL_LIMITS.idempotencyMaxBytes
    ) {
      let oldestSettled:
        | { key: string; entry: IdempotencyEntry }
        | null = null;
      for (const [key, candidate] of state.ledger) {
        if (candidate === entry || candidate.settledAtMs === null) continue;
        if (
          !oldestSettled
          || candidate.settledAtMs < oldestSettled.entry.settledAtMs!
        ) {
          oldestSettled = { key, entry: candidate };
        }
      }
      if (!oldestSettled) return false;
      this.deleteLedgerEntry(oldestSettled.key, oldestSettled.entry);
    }
    return true;
  }

  private commitLedgerPayload(
    entry: IdempotencyEntry,
    payloadBytes: number,
  ): void {
    const state = commandResultStoreState(this.commandResultStore);
    state.payloadBytes -= entry.payloadBytes;
    entry.payloadBytes = payloadBytes;
    state.payloadBytes += payloadBytes;
  }

  private deleteLedgerEntry(key: string, entry: IdempotencyEntry): void {
    const state = commandResultStoreState(this.commandResultStore);
    if (state.ledger.get(key) !== entry) return;
    state.ledger.delete(key);
    state.payloadBytes = Math.max(0, state.payloadBytes - entry.payloadBytes);
    entry.payloadBytes = 0;
  }

  private commandReceiptNow(minimum = 0): number {
    try {
      const value = this.now();
      if (
        Number.isFinite(value)
        && value >= 0
        && value <= 8_640_000_000_000_000
      ) {
        return Math.max(minimum, Math.trunc(value));
      }
    } catch {
      // A test hook or embedding fault must not leave a completed write
      // permanently recorded as in-flight.
    }
    return Math.max(minimum, Date.now());
  }

  private commandLedgerKey(
    clientInstanceId: UUID,
    commandId: UUID,
  ): string {
    return `${clientInstanceId}\0${commandId}`;
  }
}

class DesktopRuntimeControlSessionImplV1 implements DesktopRuntimeControlSessionV1 {
  private closed = false;

  constructor(
    private readonly owner: DesktopRuntimeControlApiImplV1,
    private readonly openParams: OpenDesktopSessionParamsV1,
    readonly mutationAuthorization: object | null,
  ) {}

  get isClosed(): boolean {
    return this.closed;
  }

  get clientInstanceId(): UUID {
    return this.openParams.clientInstanceId;
  }

  getCapabilities(
    params: EmptyObjectV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopCapabilitiesV1> {
    return this.owner.sessionCapabilities(this, params, context);
  }

  getSnapshot(
    params: GetSnapshotParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopSnapshotV1> {
    return this.owner.sessionSnapshot(this, params, context);
  }

  projectList(params: ExpectedDesktopInstanceV1, context?: DesktopRuntimeLocalCallContextV1): Promise<DesktopProjectListV1> {
    return this.owner.sessionProjectList(this, params, context);
  }

  threadList(
    params: ThreadListParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadListResultV1> {
    return this.owner.sessionThreadList(this, params, context);
  }

  threadRead(
    params: ThreadReadParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadReadResultV1> {
    return this.owner.sessionThreadRead(this, params, context);
  }
  visualSource(method: TeamVisualSourceMethod, params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualSourceResult> {
    return this.owner.sessionVisualSource(this, method, params, context);
  }
  visualMobile(method: TeamVisualMobileMethod, params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileResult> {
    return this.owner.sessionVisualMobile(this, method, params, context);
  }
  visualMobileDecisionDirectory(params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileDecisionDirectoryResult> {
    return this.owner.sessionVisualMobileDecisionDirectory(this, params, context);
  }
  visualMobileDecision(method: TeamVisualMobileDecisionMethod, params: unknown, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamVisualMobileDecisionResult> {
    return this.owner.sessionVisualMobileDecision(this, method, params, context);
  }
  sideHistoryRead(params: TeamSideHistoryReadParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamMobileSideHistoryPage> {
    return this.owner.sessionSideHistoryRead(this, params, context);
  }
  sideHistoryContent(params: TeamSideHistoryContentParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TeamMobileSideContent> {
    return this.owner.sessionSideHistoryContent(this, params, context);
  }

  threadStart(
    params: ThreadStartParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadStartResultV1> {
    return this.owner.sessionThreadStart(this, params, context);
  }

  threadRename(
    params: ThreadRenameParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopThreadV1> {
    return this.owner.sessionThreadRename(this, params, context);
  }

  threadArchive(
    params: ThreadArchiveParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadArchiveResultV1> {
    return this.owner.sessionThreadArchive(this, params, context);
  }

  turnStart(
    params: TurnStartParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TurnStartResultV1> {
    return this.owner.sessionTurnStart(this, params, context);
  }

  terminalModelGet(
    params: TerminalModelGetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TerminalModelStateV1> {
    return this.owner.sessionTerminalModelGet(this, params, context);
  }
  threadModelGet(params: ThreadModelGetParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TerminalModelStateV1> {
    if (!params.threadId) fail("INVALID_INPUT");
    return this.owner.sessionModelSelection(this, params, false, context);
  }
  threadModelSet(params: ThreadModelSetParamsV1, context?: DesktopRuntimeLocalCallContextV1): Promise<TerminalModelStateV1> {
    if (!params.threadId) fail("INVALID_INPUT");
    return this.owner.sessionModelSelection(this, params, true, context);
  }

  terminalModelSet(
    params: TerminalModelSetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<TerminalModelStateV1> {
    return this.owner.sessionTerminalModelSet(this, params, context);
  }

  threadGoalGet(
    params: ThreadGoalGetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalGetResultV1> {
    return this.owner.sessionThreadGoalGet(this, params, context);
  }

  threadGoalSet(
    params: ThreadGoalSetParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalSetResultV1> {
    return this.owner.sessionThreadGoalSet(this, params, context);
  }

  threadGoalClear(
    params: ThreadGoalClearParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ThreadGoalClearResultV1> {
    return this.owner.sessionThreadGoalClear(this, params, context);
  }

  scheduledTaskList(
    params: ScheduledTaskListParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskListResultV1> {
    return this.owner.sessionScheduledTaskList(this, params, context);
  }

  scheduledTaskCreate(
    params: ScheduledTaskCreateParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskMutationResultV1> {
    return this.owner.sessionScheduledTaskCreate(this, params, context);
  }

  scheduledTaskUpdate(
    params: ScheduledTaskUpdateParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskMutationResultV1> {
    return this.owner.sessionScheduledTaskUpdate(this, params, context);
  }

  scheduledTaskDelete(
    params: ScheduledTaskDeleteParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ScheduledTaskDeleteResultV1> {
    return this.owner.sessionScheduledTaskDelete(this, params, context);
  }

  openEventStream(
    params: OpenEventStreamParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<DesktopEventStreamV1> {
    return this.owner.sessionOpenEventStream(this, params, context);
  }

  steer(
    params: SteerParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandAcceptedV1> {
    return this.owner.sessionSteer(this, params, context);
  }

  interrupt(
    params: InterruptParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandAcceptedV1> {
    return this.owner.sessionInterrupt(this, params, context);
  }

  controlBatch(
    params: BatchControlParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<BatchControlResultV1> {
    return this.owner.sessionControlBatch(this, params, context);
  }

  respondServerRequest(
    params: ServerRequestRespondParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<ServerRequestRespondResultV1> {
    return this.owner.sessionRespondServerRequest(this, params, context);
  }

  commandResult(
    params: CommandResultQueryParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<CommandResultQueryResultV1> {
    return this.owner.sessionCommandResult(this, params, context);
  }

  async close(
    params: CloseDesktopSessionParamsV1,
    context?: DesktopRuntimeLocalCallContextV1,
  ): Promise<void> {
    await this.owner.closeSession(this, params, context);
    this.closed = true;
  }
}

function assertApprovalAndSandbox(
  approvalPolicy: unknown,
  sandbox: unknown,
): void {
  if (!["untrusted", "on-failure", "on-request", "never"].includes(
    approvalPolicy as string,
  ) ||
    !["read-only", "workspace-write", "danger-full-access"].includes(
      sandbox as string,
    )) {
    fail("INVALID_INPUT");
  }
}

function assertThreadGoalSetParams(params: ThreadGoalSetParamsV1): void {
  exactKeys(params, [
    "expectedRuntimeInstanceId",
    "expectedAppServerInstanceId",
    "commandId",
    "threadId",
    "objective",
    "status",
    "tokenBudget",
  ]);
  assertInstanceParams(params);
  assertUuid(params.commandId);
  assertString(params.threadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  if (params.objective !== null) {
    assertString(
      params.objective,
      1,
      DESKTOP_RUNTIME_CONTROL_LIMITS.maxGoalObjectiveUtf8Bytes,
    );
    if (params.objective.trim() === "") fail("INVALID_INPUT");
  }
  if (params.status !== null && ![
    "active",
    "paused",
    "blocked",
    "usageLimited",
    "budgetLimited",
    "complete",
  ].includes(params.status)) fail("INVALID_INPUT");
  if (params.objective === null && params.status === null) fail("INVALID_INPUT");
  if (
    params.tokenBudget !== null
    && (!Number.isSafeInteger(params.tokenBudget) || params.tokenBudget <= 0)
  ) fail("INVALID_INPUT");
}

function assertScheduledTaskMutationParams(
  params: ScheduledTaskCreateParamsV1 | ScheduledTaskUpdateParamsV1,
  operation: "create" | "update",
): void {
  exactKeys(params, operation === "create"
    ? ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "commandId", "kind", "name", "prompt", "rrule", "targetThreadId", "cwds"]
    : ["expectedRuntimeInstanceId", "expectedAppServerInstanceId", "commandId", "kind", "name", "prompt", "rrule", "targetThreadId", "cwds", "taskId", "status"]);
  assertInstanceParams(params);
  assertUuid(params.commandId);
  if (params.kind !== "cron" && params.kind !== "heartbeat") fail("INVALID_INPUT");
  assertString(params.name, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxScheduledTaskNameUtf8Bytes);
  assertString(params.prompt, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxPromptUtf8Bytes);
  assertString(params.rrule, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxScheduleUtf8Bytes);
  if (params.name.trim() === "" || params.prompt.trim() === "" || params.rrule.trim() === "") fail("INVALID_INPUT");
  if (!Array.isArray(params.cwds) || params.cwds.length > 32) fail("INVALID_INPUT");
  for (const cwd of params.cwds) {
    assertString(cwd, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxLocalPathUtf8Bytes);
    if (!isAbsolute(cwd)) fail("INVALID_INPUT");
  }
  if (params.kind === "heartbeat") {
    assertString(params.targetThreadId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
  } else if (params.targetThreadId !== null || params.cwds.length === 0) {
    fail("INVALID_INPUT");
  }
  if (operation === "update") {
    const update = params as ScheduledTaskUpdateParamsV1;
    assertString(update.taskId, 1, DESKTOP_RUNTIME_CONTROL_LIMITS.maxIdUtf8Bytes);
    if (update.status !== "ACTIVE" && update.status !== "PAUSED") fail("INVALID_INPUT");
  }
}

function deterministicUuid(batchCommandId: UUID, target: ControlTargetV1): UUID {
  const namespace = Buffer.from(
    "4d0c2f2a69a05c8fa4a74e53d1c4b9dd",
    "hex",
  );
  const hash = createHash("sha1")
    .update(namespace)
    .update(canonicalJson({ batchCommandId, target }), "utf8")
    .digest();
  const bytes = Buffer.from(hash.subarray(0, 16));
  bytes[6] = (bytes[6] & 0x0f) | 0x50;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  return [
    bytes.subarray(0, 4).toString("hex"),
    bytes.subarray(4, 6).toString("hex"),
    bytes.subarray(6, 8).toString("hex"),
    bytes.subarray(8, 10).toString("hex"),
    bytes.subarray(10, 16).toString("hex"),
  ].join("-");
}

export function createDesktopRuntimeControlApiV1(
  options: DesktopRuntimeControlApiOptionsV1,
): DesktopRuntimeControlApiImplV1 {
  return new DesktopRuntimeControlApiImplV1(options);
}

import { z } from 'zod';
import { RemoteAssetRefSchemaV1 } from './assets.js';
import { TeamVisualReviewRequestSchemas } from './team-visual-review.js';
import { TeamVisualDecisionRequestSchemas } from './team-visual-decision.js';
import { TEAM_VISUAL_DECISION_DIRECTORY_ACTION, TeamVisualDecisionDirectoryRequestSchema } from './team-visual-decision-directory.js';

export const U64StringSchemaV1 = z.string().regex(/^(0|[1-9][0-9]{0,19})$/);
export const PositiveU64StringSchemaV1 = z.string().regex(/^[1-9][0-9]{0,19}$/);
export const UUIDSchemaV1 = z.string().uuid();

export const TerminalSessionSourceIdSchemaV1 = z.enum([
  'native',
  'aiopentool-benefit',
  'relay-plain',
  'deepseek',
  'zhipu',
  'qwen',
]);

export const ExpectedDesktopInstanceSchemaV1 = z.object({
  expectedRuntimeInstanceId: UUIDSchemaV1,
  expectedAppServerInstanceId: UUIDSchemaV1,
}).strict();

export const MobileProjectRouteSchemaV1 = z.object({
  intent: z.enum([
    'small-html-game', 'large-html-game', 'small-static-site', 'medium-static-site',
    'other-engine-game', 'other-dynamic-site', 'native-android-apk', 'unknown',
  ]),
  profile: z.enum([
    'website-message-board', 'website-blog', 'website-erp', 'website-ecommerce',
    'apk-single-player-game', 'apk-photo-manager', 'apk-file-cleaner',
    'generic-website', 'generic-apk', 'none',
  ]),
  backendRuntime: z.enum(['none', 'optional-node', 'node']),
}).strict();
export type MobileProjectRouteV1 = z.infer<typeof MobileProjectRouteSchemaV1>;

export const NullableExpectedDesktopInstanceSchemaV1 = z.object({
  expectedRuntimeInstanceId: UUIDSchemaV1.nullable(),
  expectedAppServerInstanceId: UUIDSchemaV1.nullable(),
}).strict();

export const EventCursorSchemaV1 = z.object({
  streamId: UUIDSchemaV1,
  seq: PositiveU64StringSchemaV1,
}).strict();

export const TaskKeySchemaV1 = z.object({
  runtimeInstanceId: UUIDSchemaV1,
  appServerInstanceId: UUIDSchemaV1,
  hostId: z.literal('local'),
  threadId: z.string().min(1),
  turnId: z.string().min(1),
}).strict();

export const MobileControlTargetSchemaV1 = z.object({
  key: TaskKeySchemaV1,
  expectedStreamId: UUIDSchemaV1,
  expectedControlRevision: PositiveU64StringSchemaV1,
}).strict();

const CommandIdSchema = z.object({ commandId: UUIDSchemaV1 }).strict();

export const TerminalHostGetStatusRequestSchemaV1 = z.object({}).strict();

export const TerminalThreadModelGetRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  threadId: z.string().min(1).max(512),
}).strict();
export const TerminalThreadModelSetRequestSchemaV1 = TerminalThreadModelGetRequestSchemaV1.extend({
  commandId: UUIDSchemaV1,
  model: z.string().min(1).max(200).regex(/^[A-Za-z0-9][A-Za-z0-9._:/+-]*$/),
  expectedRevision: PositiveU64StringSchemaV1,
  reasoningEffort: z.enum(['low', 'medium', 'high', 'xhigh']).optional(),
}).strict();

export const TerminalModelGetRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({}).strict();
export const TerminalModelSetRequestSchemaV1 = TerminalThreadModelSetRequestSchemaV1.omit({ threadId: true }).strict();

export const TerminalProjectListRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({}).strict();
export const TerminalProjectDeleteRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  projectId: UUIDSchemaV1,
  expectedRevision: PositiveU64StringSchemaV1,
  archiveBeforeDelete: z.literal(true),
}).strict();
export const TerminalProjectDeleteStatusRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  projectId: UUIDSchemaV1,
  operationId: UUIDSchemaV1,
}).strict();

export const TerminalThreadListRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  archived: z.boolean(),
  cursor: z.string().nullable(),
  limit: z.number().int().min(1).max(100),
}).strict();

export const TerminalSideHistoryReadRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  threadId: z.string().min(1),
  before: z.number().int().positive().safe().optional(),
}).strict();

export const TerminalSideHistoryContentRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  threadId: z.string().min(1),
  id: z.string().regex(/^[0-9a-f]{64}$/),
  field: z.enum(['input', 'reply']),
  offset: z.number().int().nonnegative().safe(),
  expectedDigest: z.string().regex(/^[0-9a-f]{64}$/),
}).strict();

export const TerminalThreadReadRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  threadId: z.string().min(1),
  continuationToken: z.string().min(1).max(4_096).nullable().optional(),
  maxPlaintextBytes: z.literal(524_288).optional(),
  incrementalAnchor: z.discriminatedUnion('mode', [
    z.object({ mode: z.literal('latest') }).strict(),
    z.object({
      mode: z.literal('before'),
      messageId: z.string().min(1).max(512),
      createdAt: z.string().datetime({ offset: true }).max(64).nullable().optional(),
    }).strict(),
    z.object({
      mode: z.literal('after'),
      messageId: z.string().min(1).max(512),
      createdAt: z.string().datetime({ offset: true }).max(64).nullable().optional(),
    }).strict(),
  ]).optional(),
}).strict().superRefine((value, context) => {
  if (typeof value.continuationToken === 'string' && value.incrementalAnchor !== undefined) {
    context.addIssue({
      code: z.ZodIssueCode.custom,
      path: ['incrementalAnchor'],
      message: 'thread.read continuation and incremental anchor are mutually exclusive',
    });
  }
});

export const TerminalThreadStartRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  sessionSourceId: TerminalSessionSourceIdSchemaV1.optional(),
  taskTitle: z.string().max(512).nullable(),
  baseInstructions: z.string().max(262_144).nullable(),
  projectId: UUIDSchemaV1.optional(),
}).strict();

const TerminalSessionTaskFieldsSchemaV1 = {
  sessionSourceId: TerminalSessionSourceIdSchemaV1.optional(),
  taskTitle: z.string().max(512).nullable(),
  baseInstructions: z.string().max(262_144).nullable(),
  message: z.string().trim().min(1).max(262_144),
  developerInstructions: z.string().trim().min(1).max(262_144).optional(),
  mobileProjectRoute: MobileProjectRouteSchemaV1.optional(),
  projectId: UUIDSchemaV1.optional(),
  collaborationMode: z.enum(['default', 'plan']),
} as const;

export const TerminalSessionStartRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  ...TerminalSessionTaskFieldsSchemaV1,
}).strict();

export const TerminalSessionQueueListRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1;

export const TerminalSessionQueueUpdateRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  queueId: UUIDSchemaV1,
  expectedQueueRevision: PositiveU64StringSchemaV1,
  ...TerminalSessionTaskFieldsSchemaV1,
}).strict();

export const TerminalSessionQueueDeleteRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  queueId: UUIDSchemaV1,
  expectedQueueRevision: PositiveU64StringSchemaV1,
}).strict();

export const TerminalThreadRenameRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  threadId: z.string().min(1),
  title: z.string().trim().min(1).max(512),
}).strict();

export const TerminalThreadArchiveRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  threadId: z.string().min(1),
  archived: z.boolean(),
}).strict();

export const TerminalThreadGoalGetRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  threadId: z.string().min(1),
}).strict();

export const TerminalThreadGoalStatusSchemaV1 = z.enum([
  'active',
  'paused',
  'blocked',
  'usageLimited',
  'budgetLimited',
  'complete',
]);

export const TerminalThreadGoalSetRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  threadId: z.string().min(1),
  objective: z.string().trim().min(1).max(262_144).nullable(),
  status: TerminalThreadGoalStatusSchemaV1.nullable(),
  tokenBudget: z.number().int().positive().safe().nullable(),
}).strict().refine(value => value.objective !== null || value.status !== null, {
  message: 'Goal update requires an objective or status',
});

export const TerminalThreadGoalClearRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  threadId: z.string().min(1),
}).strict();

const TerminalScheduledTaskBaseRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  kind: z.enum(['cron', 'heartbeat']),
  name: z.string().trim().min(1).max(512),
  prompt: z.string().trim().min(1).max(262_144),
  rrule: z.string().trim().min(1).max(4_096),
  targetThreadId: z.string().min(1).nullable(),
  cwds: z.array(z.string().min(1).max(4_096)).max(32),
});

const scheduledTaskTargetMatchesKind = (value: {
  kind: 'cron' | 'heartbeat';
  targetThreadId: string | null;
  cwds: string[];
}) => value.kind === 'heartbeat'
  ? value.targetThreadId !== null
  : value.targetThreadId === null && value.cwds.length > 0;

export const TerminalScheduledTaskListRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1;
export const TerminalScheduledTaskCreateRequestSchemaV1 =
  TerminalScheduledTaskBaseRequestSchemaV1.strict().refine(scheduledTaskTargetMatchesKind);
export const TerminalScheduledTaskUpdateRequestSchemaV1 =
  TerminalScheduledTaskBaseRequestSchemaV1.extend({
    taskId: z.string().min(1),
    status: z.enum(['ACTIVE', 'PAUSED']),
  }).strict().refine(scheduledTaskTargetMatchesKind);
export const TerminalScheduledTaskDeleteRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  taskId: z.string().min(1),
}).strict();

export const TerminalTurnStartRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  sessionSourceId: TerminalSessionSourceIdSchemaV1.optional(),
  threadId: z.string().min(1),
  message: z.string().max(262_144),
  developerInstructions: z.string().trim().min(1).max(262_144).optional(),
  mobileProjectRoute: MobileProjectRouteSchemaV1.optional(),
  projectId: UUIDSchemaV1.optional(),
  collaborationMode: z.enum(['default', 'plan']),
  remoteAssets: z.array(RemoteAssetRefSchemaV1).max(20).optional(),
}).strict().refine(value => value.message.trim().length > 0 || Boolean(value.remoteAssets?.length), {
  message: 'Remote V1 turn.start requires text or a remote asset',
});

export const TerminalTurnSteerRequestSchemaV1 = z.object({
  commandId: UUIDSchemaV1,
  target: MobileControlTargetSchemaV1,
  message: z.string().trim().min(1).max(262_144),
}).strict();

export const TerminalTurnQueueListRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  threadId: z.string().min(1).nullable().optional(),
}).strict();

export const TerminalTurnQueueAddRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  threadId: z.string().min(1),
  message: z.string().max(262_144),
  developerInstructions: z.string().trim().min(1).max(262_144).optional(),
  mobileProjectRoute: MobileProjectRouteSchemaV1.optional(),
  projectId: UUIDSchemaV1.optional(),
  collaborationMode: z.enum(['default', 'plan']),
  remoteAssets: z.array(RemoteAssetRefSchemaV1).max(20).optional(),
}).strict().refine(value => value.message.trim().length > 0 || Boolean(value.remoteAssets?.length), {
  message: 'Queued turn requires text or a remote asset',
});

export const TerminalTurnQueueCancelRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  queueId: UUIDSchemaV1,
}).strict();

export const TerminalTurnQueueUpdateRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  queueId: UUIDSchemaV1,
  expectedQueueRevision: PositiveU64StringSchemaV1,
  threadId: z.string().min(1),
  message: z.string().max(262_144),
  developerInstructions: z.string().trim().min(1).max(262_144).optional(),
  mobileProjectRoute: MobileProjectRouteSchemaV1.optional(),
  projectId: UUIDSchemaV1.optional(),
  collaborationMode: z.enum(['default', 'plan']),
  remoteAssets: z.array(RemoteAssetRefSchemaV1).max(20).optional(),
}).strict().refine(value => value.message.trim().length > 0 || Boolean(value.remoteAssets?.length), {
  message: 'Queued turn update requires text or a remote asset',
});

export const TerminalTurnQueueDeleteRequestSchemaV1 = ExpectedDesktopInstanceSchemaV1.extend({
  commandId: UUIDSchemaV1,
  queueId: UUIDSchemaV1,
  expectedQueueRevision: PositiveU64StringSchemaV1,
}).strict();

export const TerminalTurnInterruptRequestSchemaV1 = z.object({
  commandId: UUIDSchemaV1,
  target: MobileControlTargetSchemaV1,
}).strict();

export const TerminalTurnListActiveRequestSchemaV1 =
  NullableExpectedDesktopInstanceSchemaV1;

const BatchSelectionSchema = z.discriminatedUnion('mode', [
  z.object({ mode: z.literal('all_active') }).strict(),
  z.object({
    mode: z.literal('explicit'),
    targets: z.array(MobileControlTargetSchemaV1).min(1).max(256),
  }).strict(),
]);

const BatchOperationSchema = z.discriminatedUnion('type', [
  z.object({ type: z.literal('interrupt') }).strict(),
  z.object({
    type: z.literal('steer'),
    message: z.string().trim().min(1).max(262_144),
  }).strict(),
]);

export const TerminalTurnControlBatchRequestSchemaV1 = z.object({
  commandId: UUIDSchemaV1,
  expectedRuntimeInstanceId: UUIDSchemaV1,
  expectedAppServerInstanceId: UUIDSchemaV1,
  expectedStreamId: UUIDSchemaV1,
  expectedRegistryRevision: PositiveU64StringSchemaV1,
  selection: BatchSelectionSchema,
  operation: BatchOperationSchema,
}).strict();

export const TerminalServerRequestRespondRequestSchemaV1 =
  ExpectedDesktopInstanceSchemaV1.extend({
    commandId: UUIDSchemaV1,
    requestId: z.string().min(1).max(256),
    response: z.discriminatedUnion('kind', [
      z.object({
        kind: z.literal('approval'),
        decision: z.enum(['approve', 'approve_once', 'approve_session', 'reject']),
        reason: z.string().max(16_384).nullable(),
      }).strict(),
      z.object({
        kind: z.literal('user_input'),
        response: z.string().max(262_144),
      }).strict(),
    ]),
  }).strict();

export const TerminalStateResyncRequestSchemaV1 = z.object({
  afterDesktopEventCursor: EventCursorSchemaV1.nullable(),
  continuationToken: z.string().nullable().optional(),
  maxPlaintextBytes: z.literal(524_288).optional(),
}).strict();

export const TerminalNetworkActionRequestSchemasV1 = {
  ...TeamVisualReviewRequestSchemas,
  ...TeamVisualDecisionRequestSchemas,
  [TEAM_VISUAL_DECISION_DIRECTORY_ACTION]: TeamVisualDecisionDirectoryRequestSchema,
  'host.get_status': TerminalHostGetStatusRequestSchemaV1,
  'project.list': TerminalProjectListRequestSchemaV1,
  'project.delete': TerminalProjectDeleteRequestSchemaV1,
  'project.delete_status': TerminalProjectDeleteStatusRequestSchemaV1,
  'thread.list': TerminalThreadListRequestSchemaV1,
  'thread.read': TerminalThreadReadRequestSchemaV1,
  'team.side_history.read': TerminalSideHistoryReadRequestSchemaV1,
  'team.side_history.content': TerminalSideHistoryContentRequestSchemaV1,
  'session.start': TerminalSessionStartRequestSchemaV1,
  'session.queue.list': TerminalSessionQueueListRequestSchemaV1,
  'session.queue.update': TerminalSessionQueueUpdateRequestSchemaV1,
  'session.queue.delete': TerminalSessionQueueDeleteRequestSchemaV1,
  'thread.start': TerminalThreadStartRequestSchemaV1,
  'thread.rename': TerminalThreadRenameRequestSchemaV1,
  'thread.model.get': TerminalThreadModelGetRequestSchemaV1,
  'thread.model.set': TerminalThreadModelSetRequestSchemaV1,
  'terminal.model.get': TerminalModelGetRequestSchemaV1,
  'terminal.model.set': TerminalModelSetRequestSchemaV1,
  'thread.archive': TerminalThreadArchiveRequestSchemaV1,
  'thread.goal.get': TerminalThreadGoalGetRequestSchemaV1,
  'thread.goal.set': TerminalThreadGoalSetRequestSchemaV1,
  'thread.goal.clear': TerminalThreadGoalClearRequestSchemaV1,
  'scheduled_task.list': TerminalScheduledTaskListRequestSchemaV1,
  'scheduled_task.create': TerminalScheduledTaskCreateRequestSchemaV1,
  'scheduled_task.update': TerminalScheduledTaskUpdateRequestSchemaV1,
  'scheduled_task.delete': TerminalScheduledTaskDeleteRequestSchemaV1,
  'turn.start': TerminalTurnStartRequestSchemaV1,
  'turn.steer': TerminalTurnSteerRequestSchemaV1,
  'turn.queue.list': TerminalTurnQueueListRequestSchemaV1,
  'turn.queue.add': TerminalTurnQueueAddRequestSchemaV1,
  'turn.queue.cancel': TerminalTurnQueueCancelRequestSchemaV1,
  'turn.queue.update': TerminalTurnQueueUpdateRequestSchemaV1,
  'turn.queue.delete': TerminalTurnQueueDeleteRequestSchemaV1,
  'turn.interrupt': TerminalTurnInterruptRequestSchemaV1,
  'turn.list_active': TerminalTurnListActiveRequestSchemaV1,
  'turn.control_batch': TerminalTurnControlBatchRequestSchemaV1,
  'server_request.respond': TerminalServerRequestRespondRequestSchemaV1,
  'state.resync': TerminalStateResyncRequestSchemaV1,
} as const;

export type TerminalNetworkActionNameV1 = keyof typeof TerminalNetworkActionRequestSchemasV1;

export const TERMINAL_NETWORK_READ_ACTIONS_V1 = new Set<TerminalNetworkActionNameV1>([
  TEAM_VISUAL_DECISION_DIRECTORY_ACTION,
  'team.visual_review.decision_get',
  'team.visual_review.decision_lookup',
  'team.visual_review.list',
  'team.visual_review.image_access',
  'team.visual_review.close',
  'host.get_status',
  'project.list',
  'project.delete_status',
  'thread.list',
  'thread.read',
  'team.side_history.read',
  'team.side_history.content',
  'session.queue.list',
  'thread.goal.get',
  'thread.model.get',
  'terminal.model.get',
  'scheduled_task.list',
  'turn.list_active',
  'turn.queue.list',
  'state.resync',
]);

export const TERMINAL_NETWORK_WRITE_OPERATIONS_V1 = {
  'team.visual_review.decide': 'team_visual_review_decide',
  'team.visual_review.revoke': 'team_visual_review_revoke',
  'team.visual_review.open': 'team_visual_review_open',
  'team.visual_review.displayed': 'team_visual_review_displayed',
  'project.delete': 'project_delete',
  'session.start': 'session_start',
  'session.queue.update': 'session_queue_update',
  'session.queue.delete': 'session_queue_delete',
  'thread.start': 'thread_start',
  'thread.rename': 'thread_rename',
  'thread.model.set': 'thread_model_set',
  'terminal.model.set': 'terminal_model_set',
  'thread.archive': 'thread_archive',
  'thread.goal.set': 'thread_goal_set',
  'thread.goal.clear': 'thread_goal_clear',
  'scheduled_task.create': 'scheduled_task_create',
  'scheduled_task.update': 'scheduled_task_update',
  'scheduled_task.delete': 'scheduled_task_delete',
  'turn.start': 'turn_start',
  'turn.steer': 'steer',
  'turn.queue.add': 'turn_queue_add',
  'turn.queue.cancel': 'turn_queue_cancel',
  'turn.queue.update': 'turn_queue_update',
  'turn.queue.delete': 'turn_queue_delete',
  'turn.interrupt': 'interrupt',
  'turn.control_batch': 'batch',
  'server_request.respond': 'server_request_respond',
} as const;

export function getTerminalNetworkRequestSchemaV1(action: string) {
  return TerminalNetworkActionRequestSchemasV1[action as TerminalNetworkActionNameV1];
}

export function isTerminalNetworkActionV1(action: string): action is TerminalNetworkActionNameV1 {
  return action in TerminalNetworkActionRequestSchemasV1;
}

export function isTerminalNetworkWriteActionV1(
  action: TerminalNetworkActionNameV1,
): action is keyof typeof TERMINAL_NETWORK_WRITE_OPERATIONS_V1 {
  return action in TERMINAL_NETWORK_WRITE_OPERATIONS_V1;
}

void CommandIdSchema;

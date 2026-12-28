import { z } from 'zod';
import {
  ApprovalSchema,
  AttachmentSchema,
  ContentSchema,
  ThreadIdSchema,
  ThreadListItemSchema,
  ThreadMessageSchema,
  TimestampSchema,
  TurnIdSchema,
} from './actions.js';

export const HostStatusEventSchema = z.object({
  status: z.enum(['online', 'offline', 'busy']),
  version: z.string().optional(),
  activeTasks: z.number().int().nonnegative().optional(),
}).passthrough();
export type HostStatusEvent = z.infer<typeof HostStatusEventSchema>;

export const ThreadCreatedEventSchema = ThreadListItemSchema;
export const ThreadUpdatedEventSchema = ThreadListItemSchema;
export const ThreadArchivedEventSchema = z.object({
  threadId: ThreadIdSchema,
  archived: z.boolean().optional(),
  archivedAt: TimestampSchema.optional(),
}).passthrough();
export type ThreadCreatedEvent = z.infer<typeof ThreadCreatedEventSchema>;
export type ThreadUpdatedEvent = z.infer<typeof ThreadUpdatedEventSchema>;
export type ThreadArchivedEvent = z.infer<typeof ThreadArchivedEventSchema>;

export const TurnStartedEventSchema = z.object({
  threadId: ThreadIdSchema,
  turnId: TurnIdSchema,
  startedAt: TimestampSchema.optional(),
}).passthrough();
export const TurnCompletedEventSchema = z.object({
  threadId: ThreadIdSchema,
  turnId: TurnIdSchema,
  finalMessage: ContentSchema.optional(),
  durationMs: z.number().nonnegative().optional(),
  status: z.string().optional(),
}).passthrough();
export const TurnFailedEventSchema = TurnCompletedEventSchema;
export const TurnInterruptedEventSchema = TurnCompletedEventSchema;
export type TurnStartedEvent = z.infer<typeof TurnStartedEventSchema>;
export type TurnCompletedEvent = z.infer<typeof TurnCompletedEventSchema>;
export type TurnFailedEvent = z.infer<typeof TurnFailedEventSchema>;
export type TurnInterruptedEvent = z.infer<typeof TurnInterruptedEventSchema>;

export const MessageDeltaEventSchema = z.object({
  threadId: ThreadIdSchema,
  turnId: TurnIdSchema,
  delta: ContentSchema,
  sequence: z.number().int().nonnegative().optional(),
}).passthrough();
export const MessageCompletedEventSchema = ThreadMessageSchema;
// 旧导出名兼容；wire 事件名统一为 message.delta。
export const TurnDeltaEventSchema = MessageDeltaEventSchema;
export type MessageDeltaEvent = z.infer<typeof MessageDeltaEventSchema>;
export type MessageCompletedEvent = z.infer<typeof MessageCompletedEventSchema>;
export type TurnDeltaEvent = MessageDeltaEvent;

export const ActivityBaseSchema = z.object({
  threadId: ThreadIdSchema,
  turnId: TurnIdSchema,
  itemId: z.string().optional(),
  status: z.unknown().optional(),
  completed: z.boolean().optional(),
}).passthrough();
export const ActivityCommandEventSchema = ActivityBaseSchema.extend({
  command: z.unknown().optional(),
  cwd: z.string().optional(),
  exitCode: z.number().nullable().optional(),
  durationMs: z.number().nonnegative().optional(),
}).passthrough();
export const ActivityFileChangeEventSchema = ActivityBaseSchema.extend({ changes: z.unknown().optional() }).passthrough();
export const ActivityPlanEventSchema = ActivityBaseSchema.extend({ text: z.string().optional() }).passthrough();
export const ActivityToolEventSchema = ActivityBaseSchema.extend({
  tool: z.string().optional(),
  server: z.string().optional(),
  success: z.boolean().optional(),
}).passthrough();

export const ApprovalRequestedEventSchema = ApprovalSchema;
export const ApprovalResolvedEventSchema = ApprovalSchema;
export const UserInputRequestedEventSchema = ApprovalSchema;
export const UserInputResolvedEventSchema = ApprovalSchema;
export type ApprovalRequestedEvent = z.infer<typeof ApprovalRequestedEventSchema>;
export type UserInputRequestedEvent = z.infer<typeof UserInputRequestedEventSchema>;

export const AttachmentReadyEventSchema = AttachmentSchema.extend({ ready: z.literal(true) });
// 旧导出名兼容。
export const AttachmentTicketEventSchema = AttachmentReadyEventSchema;
export type AttachmentReadyEvent = z.infer<typeof AttachmentReadyEventSchema>;
export type AttachmentTicketEvent = AttachmentReadyEvent;

export const ConnectionResyncRequiredEventSchema = z.object({
  reason: z.string().optional(),
  sinceSequence: z.number().int().nonnegative().optional(),
}).passthrough();
export const ErrorEventSchema = z.object({
  code: z.string().optional(),
  message: z.string(),
  requestId: z.string().optional(),
}).passthrough();

// 旧 state.snapshot 仅保留解析兼容；V1 权威同步使用 state.resync 响应。
export const StateSnapshotEventSchema = z.object({
  threads: z.array(ThreadListItemSchema),
  snapshotAt: TimestampSchema,
}).passthrough();
export type StateSnapshotEvent = z.infer<typeof StateSnapshotEventSchema>;

export const EventNameSchema = z.enum([
  'host.status_changed',
  'thread.created',
  'thread.updated',
  'thread.archived',
  'turn.started',
  'turn.completed',
  'turn.failed',
  'turn.interrupted',
  'message.delta',
  'message.completed',
  'activity.command',
  'activity.file_change',
  'activity.plan',
  'activity.tool',
  'approval.requested',
  'approval.resolved',
  'user_input.requested',
  'user_input.resolved',
  'attachment.ready',
  'connection.resync_required',
  'error',
]);
export type EventName = z.infer<typeof EventNameSchema>;

export const EventPayloadSchemas = {
  'host.status_changed': HostStatusEventSchema,
  'thread.created': ThreadCreatedEventSchema,
  'thread.updated': ThreadUpdatedEventSchema,
  'thread.archived': ThreadArchivedEventSchema,
  'turn.started': TurnStartedEventSchema,
  'turn.completed': TurnCompletedEventSchema,
  'turn.failed': TurnFailedEventSchema,
  'turn.interrupted': TurnInterruptedEventSchema,
  'message.delta': MessageDeltaEventSchema,
  'message.completed': MessageCompletedEventSchema,
  'activity.command': ActivityCommandEventSchema,
  'activity.file_change': ActivityFileChangeEventSchema,
  'activity.plan': ActivityPlanEventSchema,
  'activity.tool': ActivityToolEventSchema,
  'approval.requested': ApprovalRequestedEventSchema,
  'approval.resolved': ApprovalResolvedEventSchema,
  'user_input.requested': UserInputRequestedEventSchema,
  'user_input.resolved': UserInputResolvedEventSchema,
  'attachment.ready': AttachmentReadyEventSchema,
  'connection.resync_required': ConnectionResyncRequiredEventSchema,
  error: ErrorEventSchema,
} as const;

export type EventPayloadMap = { [K in keyof typeof EventPayloadSchemas]: z.infer<(typeof EventPayloadSchemas)[K]> };
export function getEventSchema(event: string) {
  return EventPayloadSchemas[event as EventName];
}
export function isKnownEvent(event: string): event is EventName {
  return event in EventPayloadSchemas;
}

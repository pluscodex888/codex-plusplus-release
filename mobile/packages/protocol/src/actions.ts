import { z } from 'zod';

export const ThreadIdSchema = z.string().min(1);
export const TurnIdSchema = z.string().min(1);
export const ContentSchema = z.string();
export const TimestampSchema = z.number().int().nonnegative();
export const Sha256Schema = z.string().regex(/^[0-9a-f]{64}$/i);

export const AttachmentSchema = z.object({
  uploadId: z.string().min(1),
  filename: z.string().min(1),
  contentType: z.string().min(1),
  size: z.number().int().nonnegative().max(20 * 1024 * 1024),
  sha256: Sha256Schema,
  ready: z.boolean().optional(),
});
export type Attachment = z.infer<typeof AttachmentSchema>;

export const ThreadListItemSchema = z.object({
  threadId: ThreadIdSchema,
  providerId: z.string().trim().min(1).max(128).optional(),
  sessionSourceId: z.string().trim().min(1).max(64).optional(),
  title: z.string(),
  preview: z.string().optional(),
  projectName: z.string().trim().min(1).max(512).nullable().optional(),
  projectId: z.string().uuid().nullable().optional(),
  createdAt: TimestampSchema,
  updatedAt: TimestampSchema,
  archived: z.boolean(),
  lastTurnId: TurnIdSchema.optional(),
  lastMessage: z.string().optional(),
  status: z.enum(['idle', 'running', 'completed', 'failed']).optional(),
});
export type ThreadListItem = z.infer<typeof ThreadListItemSchema>;

export const ThreadMessageSchema = z.object({
  id: z.string().min(1),
  role: z.enum(['user', 'assistant', 'system']),
  content: ContentSchema,
  threadId: ThreadIdSchema.optional(),
  turnId: TurnIdSchema.optional(),
  createdAt: TimestampSchema,
  isStreaming: z.boolean().optional(),
  attachments: z.array(AttachmentSchema).optional(),
});
export type ThreadMessage = z.infer<typeof ThreadMessageSchema>;

export const ActivitySchema = z.object({
  id: z.string().min(1),
  type: z.enum(['command', 'file_change', 'plan', 'tool']),
  threadId: ThreadIdSchema,
  turnId: TurnIdSchema,
  itemId: z.string().optional(),
  status: z.unknown().optional(),
  completed: z.boolean().optional(),
  createdAt: TimestampSchema,
  command: z.unknown().optional(),
  cwd: z.string().optional(),
  exitCode: z.number().nullable().optional(),
  durationMs: z.number().nonnegative().optional(),
  changes: z.unknown().optional(),
  text: z.string().optional(),
  tool: z.string().optional(),
  server: z.string().optional(),
  success: z.boolean().optional(),
}).passthrough();
export type Activity = z.infer<typeof ActivitySchema>;

export const ApprovalQuestionSchema = z.object({
  id: z.string().min(1),
  header: z.string().optional(),
  question: z.string(),
  options: z.array(z.object({
    label: z.string(),
    value: z.string(),
    description: z.string().optional(),
  })).optional(),
  multiSelect: z.boolean().optional(),
});

export const ApprovalSchema = z.object({
  approvalId: z.string().min(1),
  requestId: z.union([z.string(), z.number()]).optional(),
  threadId: ThreadIdSchema.optional(),
  turnId: TurnIdSchema.optional(),
  toolName: z.string().optional(),
  title: z.string(),
  description: z.string().optional(),
  options: z.array(z.object({ label: z.string(), value: z.string() })).optional(),
  kind: z.enum(['approval', 'user_input', 'ask']).optional(),
  questions: z.array(ApprovalQuestionSchema).optional(),
  timeoutMs: z.number().int().positive().optional(),
  createdAt: TimestampSchema,
  status: z.enum(['pending', 'approved', 'rejected', 'timeout']),
});

export const HostGetStatusRequestSchema = z.object({});
export const HostGetStatusResponseSchema = z.object({
  status: z.enum(['online', 'offline', 'busy']),
  version: z.string().min(1),
  uptimeMs: TimestampSchema,
  activeTasks: z.number().int().nonnegative(),
  totalMessages: z.number().int().nonnegative(),
  push: z.object({
    enabled: z.boolean(),
    registeredDevices: z.number().int().nonnegative(),
    expoRegistrations: z.number().int().nonnegative(),
    nativeRegistrations: z.number().int().nonnegative(),
    delivery: z.enum(['disabled', 'expo', 'registration-only', 'unregistered']),
  }).optional(),
});

export const ThreadListRequestSchema = z.object({
  archived: z.boolean().optional(),
  limit: z.number().int().positive().max(200).optional(),
  offset: z.number().int().nonnegative().optional(),
});
export const ThreadListResponseSchema = z.object({
  threads: z.array(ThreadListItemSchema),
  total: z.number().int().nonnegative(),
});

export const ThreadReadRequestSchema = z.object({ threadId: ThreadIdSchema, providerId: z.string().trim().min(1).max(128).optional() });
export const ThreadReadResponseSchema = z.object({
  thread: ThreadListItemSchema,
  messages: z.array(ThreadMessageSchema),
  activities: z.array(ActivitySchema).optional(),
});

export const ThreadStartRequestSchema = z.object({
  title: z.string().optional(),
  instructions: z.string().optional(),
  providerId: z.string().trim().min(1).max(128).optional(),
  projectId: z.string().uuid().optional(),
});
export const ThreadStartResponseSchema = ThreadListItemSchema;

export const ThreadRenameRequestSchema = z.object({
  threadId: ThreadIdSchema,
  title: z.string().trim().min(1).max(120),
  providerId: z.string().trim().min(1).max(128).optional(),
});
export const ThreadRenameResponseSchema = ThreadListItemSchema;

export const ThreadArchiveRequestSchema = z.object({
  threadId: ThreadIdSchema,
  archived: z.boolean().optional(),
  providerId: z.string().trim().min(1).max(128).optional(),
});
export const ThreadArchiveResponseSchema = z.object({
  threadId: ThreadIdSchema,
  archived: z.boolean(),
  archivedAt: TimestampSchema,
});

export const TurnStartRequestSchema = z.object({
  threadId: ThreadIdSchema,
  message: ContentSchema,
  developerInstructions: ContentSchema.min(1).optional(),
  attachments: z.array(AttachmentSchema).optional(),
  collaborationMode: z.enum(['default', 'plan']).optional(),
  providerId: z.string().trim().min(1).max(128).optional(),
  projectId: z.string().uuid().optional(),
}).refine((value) => value.message.trim().length > 0 || Boolean(value.attachments?.length), {
  message: '消息或附件不能为空',
});
export const TurnStartResponseSchema = z.object({
  turnId: TurnIdSchema,
  threadId: ThreadIdSchema,
  status: z.literal('running'),
  startedAt: TimestampSchema,
});

export const TurnSteerRequestSchema = z.object({
  threadId: ThreadIdSchema,
  turnId: TurnIdSchema,
  message: ContentSchema.min(1),
  providerId: z.string().trim().min(1).max(128).optional(),
});
export const TurnSteerResponseSchema = z.object({
  turnId: TurnIdSchema,
  accepted: z.literal(true),
});

export const TurnInterruptRequestSchema = z.object({ threadId: ThreadIdSchema, turnId: TurnIdSchema, providerId: z.string().trim().min(1).max(128).optional() });
export const TurnInterruptResponseSchema = z.object({
  turnId: TurnIdSchema,
  interrupted: z.literal(true),
  interruptedAt: TimestampSchema,
});

export const ApprovalListRequestSchema = z.object({});
export const ApprovalListResponseSchema = z.object({ approvals: z.array(ApprovalSchema) });
export const ApprovalRespondRequestSchema = z.object({
  approvalId: z.string().min(1),
  decision: z.enum(['approve', 'reject']),
  value: z.string().optional(),
});
export const ApprovalRespondResponseSchema = z.object({
  approvalId: z.string().min(1),
  accepted: z.literal(true),
});

export const AskRespondRequestSchema = z.object({
  askId: z.string().min(1),
  response: z.string(),
});
export const AskRespondResponseSchema = z.object({ askId: z.string().min(1), accepted: z.literal(true) });

// 兼容最初文档中的动作名；运行时统一使用 ask.respond。
export const UserInputRespondRequestSchema = z.object({
  inputId: z.string().min(1),
  response: z.string(),
});
export const UserInputRespondResponseSchema = z.object({ inputId: z.string().min(1), accepted: z.literal(true) });

export const AttachmentPrepareRequestSchema = z.object({
  filename: z.string().min(1),
  contentType: z.string().min(1),
  size: z.number().int().nonnegative().max(20 * 1024 * 1024),
  sha256: Sha256Schema,
});
export const AttachmentPrepareResponseSchema = z.object({
  uploadId: z.string().min(1),
  chunkSize: z.number().int().positive(),
  maxSize: z.number().int().positive(),
  expiresAt: TimestampSchema,
});
export const AttachmentChunkRequestSchema = z.object({
  uploadId: z.string().min(1),
  index: z.number().int().nonnegative(),
  dataBase64: z.string(),
});
export const AttachmentChunkResponseSchema = z.object({ received: z.literal(true), size: z.number().int().nonnegative() });
export const AttachmentCommitRequestSchema = z.object({
  uploadId: z.string().min(1),
  chunkCount: z.number().int().positive(),
  sha256: Sha256Schema,
});
export const AttachmentCommitResponseSchema = AttachmentSchema.extend({ ready: z.literal(true) });
export const AttachmentAbortRequestSchema = z.object({ uploadId: z.string().min(1) });
export const AttachmentAbortResponseSchema = z.object({ aborted: z.literal(true) });

export const StateResyncRequestSchema = z.object({});
export const StateResyncResponseSchema = z.object({
  snapshot: z.object({
    threads: z.array(ThreadListItemSchema),
    approvals: z.array(ApprovalSchema),
    activeTurns: z.array(z.object({ threadId: ThreadIdSchema, turnId: TurnIdSchema })),
    recentEvents: z.array(z.unknown()),
  }),
  appliedAt: TimestampSchema,
});

export const PushRegisterRequestSchema = z.object({
  token: z.string().min(1),
  platform: z.enum(['apns', 'fcm', 'expo']),
  deviceId: z.string().optional(),
});
export const PushRegisterResponseSchema = z.object({ registered: z.literal(true) });
export const PushUnregisterRequestSchema = z.object({
  deviceId: z.string().min(1),
});
export const PushUnregisterResponseSchema = z.object({
  unregistered: z.literal(true),
  removed: z.number().int().nonnegative(),
});

// Owner-scoped metadata-only project catalog. localPath and source contents
// never cross the mobile boundary; the VM creates an empty binding directory
// and records repositoryUrl without cloning or pulling.
export const ProjectRefSchema = z.object({
  projectId: z.string().uuid(),
  projectName: z.string().trim().min(1).max(512),
  repositoryUrl: z.string().url().refine((value) => {
    try { const u = new URL(value); return u.protocol === 'https:' && u.hostname === 'git.example.invalid' && (u.port === '' || u.port === '443'); } catch { return false; }
  }, 'repository must use git.example.invalid HTTPS'),
  revision: z.number().int().positive(),
  lastUpdatedAt: TimestampSchema,
});
export type ProjectRef = z.infer<typeof ProjectRefSchema>;
export const ProjectListRequestSchema = z.object({});
export const ProjectListResponseSchema = z.object({
  projects: z.array(ProjectRefSchema),
  syncedAt: TimestampSchema,
  revision: z.number().int().nonnegative(),
});
export const ProjectDeleteRequestSchema = z.object({
  projectId: z.string().uuid(),
  expectedRevision: z.number().int().positive(),
});
export const ProjectDeleteResponseSchema = z.object({
  projectId: z.string().uuid(),
  operationId: z.string().min(1),
  accepted: z.literal(true),
});

export const ActionNameSchema = z.enum([
  'host.get_status',
  'thread.list',
  'thread.read',
  'thread.start',
  'thread.rename',
  'thread.archive',
  'turn.start',
  'turn.steer',
  'turn.interrupt',
  'approval.list',
  'approval.respond',
  'ask.respond',
  'user_input.respond',
  'attachment.prepare',
  'attachment.chunk',
  'attachment.commit',
  'attachment.abort',
  'state.resync',
  'push.register',
  'push.unregister',
  'project.list',
  'project.delete',
]);
export type ActionName = z.infer<typeof ActionNameSchema>;

export const ActionRequestSchemas = {
  'host.get_status': HostGetStatusRequestSchema,
  'thread.list': ThreadListRequestSchema,
  'thread.read': ThreadReadRequestSchema,
  'thread.start': ThreadStartRequestSchema,
  'thread.rename': ThreadRenameRequestSchema,
  'thread.archive': ThreadArchiveRequestSchema,
  'turn.start': TurnStartRequestSchema,
  'turn.steer': TurnSteerRequestSchema,
  'turn.interrupt': TurnInterruptRequestSchema,
  'approval.list': ApprovalListRequestSchema,
  'approval.respond': ApprovalRespondRequestSchema,
  'ask.respond': AskRespondRequestSchema,
  'user_input.respond': UserInputRespondRequestSchema,
  'attachment.prepare': AttachmentPrepareRequestSchema,
  'attachment.chunk': AttachmentChunkRequestSchema,
  'attachment.commit': AttachmentCommitRequestSchema,
  'attachment.abort': AttachmentAbortRequestSchema,
  'state.resync': StateResyncRequestSchema,
  'push.register': PushRegisterRequestSchema,
  'push.unregister': PushUnregisterRequestSchema,
  'project.list': ProjectListRequestSchema,
  'project.delete': ProjectDeleteRequestSchema,
} as const;

export const ActionResponseSchemas = {
  'host.get_status': HostGetStatusResponseSchema,
  'thread.list': ThreadListResponseSchema,
  'thread.read': ThreadReadResponseSchema,
  'thread.start': ThreadStartResponseSchema,
  'thread.rename': ThreadRenameResponseSchema,
  'thread.archive': ThreadArchiveResponseSchema,
  'turn.start': TurnStartResponseSchema,
  'turn.steer': TurnSteerResponseSchema,
  'turn.interrupt': TurnInterruptResponseSchema,
  'approval.list': ApprovalListResponseSchema,
  'approval.respond': ApprovalRespondResponseSchema,
  'ask.respond': AskRespondResponseSchema,
  'user_input.respond': UserInputRespondResponseSchema,
  'attachment.prepare': AttachmentPrepareResponseSchema,
  'attachment.chunk': AttachmentChunkResponseSchema,
  'attachment.commit': AttachmentCommitResponseSchema,
  'attachment.abort': AttachmentAbortResponseSchema,
  'state.resync': StateResyncResponseSchema,
  'push.register': PushRegisterResponseSchema,
  'push.unregister': PushUnregisterResponseSchema,
  'project.list': ProjectListResponseSchema,
  'project.delete': ProjectDeleteResponseSchema,
} as const;

export type ActionRequestPayloadMap = { [K in keyof typeof ActionRequestSchemas]: z.infer<(typeof ActionRequestSchemas)[K]> };
export type ActionResponsePayloadMap = { [K in keyof typeof ActionResponseSchemas]: z.infer<(typeof ActionResponseSchemas)[K]> };

export function getRequestSchema(action: string) {
  return ActionRequestSchemas[action as ActionName];
}
export function getResponseSchema(action: string) {
  return ActionResponseSchemas[action as ActionName];
}
export function isKnownAction(action: string): action is ActionName {
  return action in ActionRequestSchemas;
}

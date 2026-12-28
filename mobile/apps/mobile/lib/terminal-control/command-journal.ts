export interface CommandJournalStorage {
  getItem(key: string): Promise<string | null>;
  setItem(key: string, value: string): Promise<void>;
}

export interface PendingTerminalCommand {
  accountId: string;
  deviceId: string;
  action: TerminalWriteAction;
  operation: string;
  payloadHash: string;
  commandId: string;
  status: 'pending' | 'unknown';
  createdAtMs: number;
  updatedAtMs: number;
}

interface CommandJournalFile {
  version: 1;
  entries: PendingTerminalCommand[];
}

export const TERMINAL_WRITE_OPERATIONS = {
  'team.visual_review.open': 'team_visual_review_open',
  'team.visual_review.displayed': 'team_visual_review_displayed',
  'team.visual_review.decide': 'team_visual_review_decide',
  'team.visual_review.revoke': 'team_visual_review_revoke',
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

export type TerminalWriteAction = keyof typeof TERMINAL_WRITE_OPERATIONS;

export interface PreparedTerminalCommand {
  commandId: string;
  idempotencyKey: string;
  payload: Record<string, unknown>;
  reused: boolean;
}

export class UnknownTerminalCommandNotFoundError extends Error {
  constructor() {
    super('未找到可由用户确认重发的结果未知命令');
    this.name = 'UnknownTerminalCommandNotFoundError';
  }
}

export class VisualCommandReconcileRequiredError extends Error {
  readonly code = 'team_visual_command_reconcile_required';
  constructor(readonly commandId: string) {
    super('设计稿审阅已有未确认操作，请先核对原操作结果，不能跨连接重发');
    this.name = 'VisualCommandReconcileRequiredError';
  }
}

function isVisualWriteAction(action: TerminalWriteAction): boolean {
  return action === 'team.visual_review.open' || action === 'team.visual_review.displayed'
    || action === 'team.visual_review.decide' || action === 'team.visual_review.revoke';
}

export interface TerminalCommandJournalOptions {
  storageKey?: string;
  ttlMs?: number;
  maxEntries?: number;
  now?: () => number;
  hash: (value: string) => Promise<string>;
  createCommandId: () => string;
}

const DEFAULT_STORAGE_KEY = 'terminalPendingWriteCommandsV1';
const DEFAULT_TTL_MS = 24 * 60 * 60 * 1000;
const DEFAULT_MAX_ENTRIES = 128;

export function isTerminalWriteAction(action: string): action is TerminalWriteAction {
  return action in TERMINAL_WRITE_OPERATIONS;
}

export function canonicalJson(value: unknown): string {
  if (value === null || typeof value === 'boolean' || typeof value === 'string') {
    return JSON.stringify(value);
  }
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) throw new Error('命令参数包含无效数字');
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) {
    return `[${value.map(item => canonicalJson(item)).join(',')}]`;
  }
  if (typeof value === 'object') {
    const record = value as Record<string, unknown>;
    return `{${Object.keys(record)
      .sort()
      .filter(key => key !== 'commandId' && record[key] !== undefined)
      .map(key => `${JSON.stringify(key)}:${canonicalJson(record[key])}`)
      .join(',')}}`;
  }
  throw new Error('命令参数不是有效 JSON');
}

export class TerminalCommandJournal {
  private readonly storageKey: string;
  private readonly ttlMs: number;
  private readonly maxEntries: number;
  private readonly now: () => number;
  private writeTail = Promise.resolve();

  constructor(
    private readonly storage: CommandJournalStorage,
    private readonly options: TerminalCommandJournalOptions,
  ) {
    this.storageKey = options.storageKey ?? DEFAULT_STORAGE_KEY;
    this.ttlMs = options.ttlMs ?? DEFAULT_TTL_MS;
    this.maxEntries = options.maxEntries ?? DEFAULT_MAX_ENTRIES;
    this.now = options.now ?? Date.now;
  }

  async prepare(
    accountId: string,
    deviceId: string,
    action: TerminalWriteAction,
    payload: Record<string, unknown>,
  ): Promise<PreparedTerminalCommand> {
    return this.enqueue(async () => {
      const now = this.now();
      const state = await this.load(now);
      const payloadHash = await this.options.hash(canonicalJson(payload));
      const existing = state.entries.find(entry =>
        entry.accountId === accountId
        && entry.deviceId === deviceId
        && entry.action === action
        && entry.payloadHash === payloadHash);
      if (existing) {
        if (isVisualWriteAction(action)) {
          // Preserve the old possibly-sent fact; the caller's current route
          // cannot authorize a replay of an earlier review's journal entry.
          throw new VisualCommandReconcileRequiredError(existing.commandId);
        }
        existing.updatedAtMs = now;
        await this.save(state);
        return {
          commandId: existing.commandId,
          idempotencyKey: `${existing.operation}:${existing.commandId}`,
          payload: { ...payload, commandId: existing.commandId },
          reused: true,
        };
      }

      const operation = TERMINAL_WRITE_OPERATIONS[action];
      const proposed = typeof payload.commandId === 'string' ? payload.commandId : '';
      if (isVisualWriteAction(action) && proposed
        && state.entries.some(entry => entry.commandId === proposed)) {
        throw new VisualCommandReconcileRequiredError(proposed);
      }
      const commandId = proposed || this.options.createCommandId();
      state.entries.push({
        accountId,
        deviceId,
        action,
        operation,
        payloadHash,
        commandId,
        status: 'pending',
        createdAtMs: now,
        updatedAtMs: now,
      });
      while (state.entries.length > this.maxEntries) state.entries.shift();
      await this.save(state);
      return {
        commandId,
        idempotencyKey: `${operation}:${commandId}`,
        payload: { ...payload, commandId },
        reused: false,
      };
    });
  }

  /**
   * Starts a new command identity only after the UI has obtained explicit user
   * confirmation. Automatic retries must continue to use prepare(), which
   * deliberately reuses pending and unknown command identities.
   */
  async prepareConfirmedRetryAfterUnknown(
    accountId: string,
    deviceId: string,
    action: TerminalWriteAction,
    payload: Record<string, unknown>,
  ): Promise<PreparedTerminalCommand> {
    if (isVisualWriteAction(action)) {
      throw new Error('设计稿操作必须核对原回执，不能生成新命令覆盖未知结果');
    }
    return this.enqueue(async () => {
      const now = this.now();
      const state = await this.load(now);
      const payloadHash = await this.options.hash(canonicalJson(payload));
      const existingIndex = state.entries.findIndex(entry =>
        entry.accountId === accountId
        && entry.deviceId === deviceId
        && entry.action === action
        && entry.payloadHash === payloadHash);
      if (existingIndex >= 0 && state.entries[existingIndex]?.status !== 'unknown') {
        throw new UnknownTerminalCommandNotFoundError();
      }

      if (existingIndex >= 0) state.entries.splice(existingIndex, 1);
      const operation = TERMINAL_WRITE_OPERATIONS[action];
      const commandId = this.options.createCommandId();
      state.entries.push({
        accountId,
        deviceId,
        action,
        operation,
        payloadHash,
        commandId,
        status: 'pending',
        createdAtMs: now,
        updatedAtMs: now,
      });
      while (state.entries.length > this.maxEntries) state.entries.shift();
      await this.save(state);
      return {
        commandId,
        idempotencyKey: `${operation}:${commandId}`,
        payload: { ...payload, commandId },
        reused: false,
      };
    });
  }

  async markConfirmed(commandId: string): Promise<void> {
    await this.enqueue(async () => {
      const state = await this.load(this.now());
      state.entries = state.entries.filter(entry => entry.commandId !== commandId);
      await this.save(state);
    });
  }

  async markUnknown(commandId: string): Promise<void> {
    await this.enqueue(async () => {
      const now = this.now();
      const state = await this.load(now);
      const entry = state.entries.find(item => item.commandId === commandId);
      if (!entry) return;
      entry.status = 'unknown';
      entry.updatedAtMs = now;
      await this.save(state);
    });
  }

  async pending(accountId: string, deviceId: string): Promise<PendingTerminalCommand[]> {
    await this.writeTail.catch(() => undefined);
    const state = await this.load(this.now());
    return state.entries
      .filter(entry => entry.accountId === accountId && entry.deviceId === deviceId)
      .map(entry => ({ ...entry }));
  }

  private enqueue<T>(operation: () => Promise<T>): Promise<T> {
    const result = this.writeTail.catch(() => undefined).then(operation);
    this.writeTail = result.then(() => undefined, () => undefined);
    return result;
  }

  private async load(now: number): Promise<CommandJournalFile> {
    const raw = await this.storage.getItem(this.storageKey);
    if (!raw) return { version: 1, entries: [] };
    try {
      const parsed = JSON.parse(raw) as Partial<CommandJournalFile>;
      if (parsed.version !== 1 || !Array.isArray(parsed.entries)) {
        throw new Error('unsupported version');
      }
      return {
        version: 1,
        entries: parsed.entries
          .filter(isPendingCommand)
          .filter(entry => entry.createdAtMs + this.ttlMs > now)
          .slice(-this.maxEntries),
      };
    } catch {
      throw new Error('无法读取远控待确认命令记录');
    }
  }

  private async save(state: CommandJournalFile): Promise<void> {
    await this.storage.setItem(this.storageKey, JSON.stringify(state));
  }
}

function isPendingCommand(value: unknown): value is PendingTerminalCommand {
  if (!value || typeof value !== 'object') return false;
  const entry = value as Record<string, unknown>;
  return typeof entry.accountId === 'string'
    && typeof entry.deviceId === 'string'
    && typeof entry.action === 'string'
    && isTerminalWriteAction(entry.action)
    && typeof entry.operation === 'string'
    && typeof entry.payloadHash === 'string'
    && /^[a-f0-9]{64}$/i.test(entry.payloadHash)
    && typeof entry.commandId === 'string'
    && (entry.status === 'pending' || entry.status === 'unknown')
    && typeof entry.createdAtMs === 'number'
    && typeof entry.updatedAtMs === 'number';
}

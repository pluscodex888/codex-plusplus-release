import * as fs from 'node:fs/promises';
import * as path from 'node:path';
import { randomUUID } from 'node:crypto';
import type { MobileProjectRouteV1 } from '@codex-mobile/protocol';

export interface PersistentTurnQueueItemV1 {
  queueId: string;
  enqueueCommandId: string;
  runtimeCommandId: string;
  threadId: string;
  message: string;
  developerInstructions?: string;
  mobileProjectRoute?: MobileProjectRouteV1;
  collaborationMode: 'default' | 'plan';
  status: 'pending' | 'dispatching' | 'failed';
  createdAtMs: number;
  updatedAtMs: number;
  lastErrorCode: string | null;
}

interface PersistentTurnQueueFileV1 {
  version: 1;
  items: PersistentTurnQueueItemV1[];
  receipts: PersistentTurnQueueReceiptV1[];
}

export interface PersistentTurnQueueReceiptV1 {
  commandId: string;
  action: 'turn.queue.add' | 'turn.queue.cancel';
  queueId: string;
  threadId: string | null;
  cancelled: boolean | null;
  createdAtMs: number;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;

export class PersistentTurnQueueV1 {
  private readonly filePath: string;
  private state: PersistentTurnQueueFileV1 = { version: 1, items: [], receipts: [] };
  private loaded = false;
  private writeTail = Promise.resolve();

  constructor(dataDir: string, private readonly now: () => number = Date.now) {
    this.filePath = path.join(dataDir, 'terminal-turn-queue-v1.json');
  }

  async load(): Promise<void> {
    if (this.loaded) return;
    await fs.mkdir(path.dirname(this.filePath), { recursive: true });
    try {
      const parsed = JSON.parse(await fs.readFile(this.filePath, 'utf8')) as unknown;
      if (!isQueueFile(parsed)) throw new Error('invalid queue file');
      this.state = {
        version: 1,
        items: parsed.items.map(item => ({
          ...item,
          status: item.status === 'dispatching' ? 'pending' : item.status,
        })),
        receipts: parsed.receipts.filter(receipt => receipt.createdAtMs + 24 * 60 * 60 * 1_000 > this.now()).slice(-256),
      };
      await this.flush();
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOENT') {
        const backup = `${this.filePath}.invalid-${this.now()}`;
        await fs.rename(this.filePath, backup).catch(() => undefined);
      }
      this.state = { version: 1, items: [], receipts: [] };
      await this.flush();
    }
    this.loaded = true;
  }

  list(threadId: string): PersistentTurnQueueItemV1[] {
    this.assertLoaded();
    return this.state.items
      .filter(item => item.threadId === threadId)
      .map(item => structuredClone(item));
  }

  findByEnqueueCommandId(commandId: string): PersistentTurnQueueItemV1 | null {
    this.assertLoaded();
    const item = this.state.items.find(candidate => candidate.enqueueCommandId === commandId);
    return item ? structuredClone(item) : null;
  }

  findReceipt(commandId: string, action: PersistentTurnQueueReceiptV1['action']): PersistentTurnQueueReceiptV1 | null {
    this.assertLoaded();
    const receipt = this.state.receipts.find(candidate => candidate.commandId === commandId && candidate.action === action);
    return receipt ? structuredClone(receipt) : null;
  }

  async add(input: {
    enqueueCommandId: string;
    threadId: string;
    message: string;
    developerInstructions?: string;
    mobileProjectRoute?: MobileProjectRouteV1;
    collaborationMode: 'default' | 'plan';
  }): Promise<PersistentTurnQueueItemV1> {
    return this.mutate(async () => {
      const existing = this.state.items.find(item => item.enqueueCommandId === input.enqueueCommandId);
      if (existing) return structuredClone(existing);
      const now = this.now();
      const item: PersistentTurnQueueItemV1 = {
        queueId: randomUUID(),
        enqueueCommandId: input.enqueueCommandId,
        runtimeCommandId: randomUUID(),
        threadId: input.threadId,
        message: input.message,
        ...(input.developerInstructions ? { developerInstructions: input.developerInstructions } : {}),
        ...(input.mobileProjectRoute ? { mobileProjectRoute: structuredClone(input.mobileProjectRoute) } : {}),
        collaborationMode: input.collaborationMode,
        status: 'pending',
        createdAtMs: now,
        updatedAtMs: now,
        lastErrorCode: null,
      };
      this.state.items.push(item);
      this.addReceipt({
        commandId: input.enqueueCommandId,
        action: 'turn.queue.add',
        queueId: item.queueId,
        threadId: item.threadId,
        cancelled: null,
        createdAtMs: now,
      });
      await this.flush();
      return structuredClone(item);
    });
  }

  async cancel(commandId: string, queueId: string): Promise<boolean> {
    return this.mutate(async () => {
      const before = this.state.items.length;
      this.state.items = this.state.items.filter(item => item.queueId !== queueId || item.status === 'dispatching');
      const removed = this.state.items.length !== before;
      this.addReceipt({
        commandId,
        action: 'turn.queue.cancel',
        queueId,
        threadId: null,
        cancelled: removed,
        createdAtMs: this.now(),
      });
      await this.flush();
      return removed;
    });
  }

  async markDispatching(queueId: string): Promise<PersistentTurnQueueItemV1 | null> {
    return this.mutate(async () => {
      const item = this.state.items.find(candidate => candidate.queueId === queueId);
      if (!item || item.status !== 'pending') return null;
      item.status = 'dispatching';
      item.updatedAtMs = this.now();
      item.lastErrorCode = null;
      await this.flush();
      return structuredClone(item);
    });
  }

  async markPending(queueId: string, code: string | null): Promise<void> {
    await this.mutate(async () => {
      const item = this.state.items.find(candidate => candidate.queueId === queueId);
      if (!item) return;
      item.status = 'pending';
      item.updatedAtMs = this.now();
      item.lastErrorCode = code;
      await this.flush();
    });
  }

  async markFailed(queueId: string, code: string): Promise<void> {
    await this.mutate(async () => {
      const item = this.state.items.find(candidate => candidate.queueId === queueId);
      if (!item) return;
      item.status = 'failed';
      item.updatedAtMs = this.now();
      item.lastErrorCode = code;
      await this.flush();
    });
  }

  async complete(queueId: string): Promise<void> {
    await this.mutate(async () => {
      this.state.items = this.state.items.filter(item => item.queueId !== queueId);
      await this.flush();
    });
  }

  pendingHeads(): PersistentTurnQueueItemV1[] {
    this.assertLoaded();
    const heads = new Map<string, PersistentTurnQueueItemV1>();
    for (const item of this.state.items) {
      if (item.status !== 'pending' || heads.has(item.threadId)) continue;
      heads.set(item.threadId, item);
    }
    return [...heads.values()].map(item => structuredClone(item));
  }

  private mutate<T>(operation: () => Promise<T>): Promise<T> {
    const result = this.writeTail.catch(() => undefined).then(operation);
    this.writeTail = result.then(() => undefined, () => undefined);
    return result;
  }

  private async flush(): Promise<void> {
    const temporary = `${this.filePath}.${process.pid}.${randomUUID()}.tmp`;
    await fs.writeFile(temporary, JSON.stringify(this.state), { encoding: 'utf8', mode: 0o600 });
    await fs.rename(temporary, this.filePath);
  }

  private addReceipt(receipt: PersistentTurnQueueReceiptV1): void {
    this.state.receipts = this.state.receipts
      .filter(candidate => candidate.commandId !== receipt.commandId)
      .filter(candidate => candidate.createdAtMs + 24 * 60 * 60 * 1_000 > this.now());
    this.state.receipts.push(receipt);
    this.state.receipts = this.state.receipts.slice(-256);
  }

  private assertLoaded(): void {
    if (!this.loaded) throw new Error('Persistent turn queue is not loaded');
  }
}

function isQueueFile(value: unknown): value is PersistentTurnQueueFileV1 {
  if (!value || typeof value !== 'object') return false;
  const file = value as Record<string, unknown>;
  if (file.version !== 1 || !Array.isArray(file.items) || !file.items.every(isQueueItem)) return false;
  if (file.receipts === undefined) file.receipts = [];
  return Array.isArray(file.receipts) && file.receipts.every(isQueueReceipt);
}

function isQueueItem(value: unknown): value is PersistentTurnQueueItemV1 {
  if (!value || typeof value !== 'object') return false;
  const item = value as Record<string, unknown>;
  return typeof item.queueId === 'string' && UUID.test(item.queueId)
    && typeof item.enqueueCommandId === 'string' && UUID.test(item.enqueueCommandId)
    && typeof item.runtimeCommandId === 'string' && UUID.test(item.runtimeCommandId)
    && typeof item.threadId === 'string' && item.threadId.length > 0
    && typeof item.message === 'string' && item.message.trim().length > 0
    && (item.developerInstructions === undefined || (
      typeof item.developerInstructions === 'string'
      && item.developerInstructions.trim().length > 0
    ))
    && (item.mobileProjectRoute === undefined || isMobileProjectRoute(item.mobileProjectRoute))
    && (item.collaborationMode === 'default' || item.collaborationMode === 'plan')
    && (item.status === 'pending' || item.status === 'dispatching' || item.status === 'failed')
    && typeof item.createdAtMs === 'number'
    && typeof item.updatedAtMs === 'number'
    && (item.lastErrorCode === null || typeof item.lastErrorCode === 'string');
}

function isMobileProjectRoute(value: unknown): value is MobileProjectRouteV1 {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const route = value as Record<string, unknown>;
  return typeof route.intent === 'string'
    && typeof route.profile === 'string'
    && (route.backendRuntime === 'none' || route.backendRuntime === 'optional-node' || route.backendRuntime === 'node');
}

function isQueueReceipt(value: unknown): value is PersistentTurnQueueReceiptV1 {
  if (!value || typeof value !== 'object') return false;
  const receipt = value as Record<string, unknown>;
  return typeof receipt.commandId === 'string' && UUID.test(receipt.commandId)
    && (receipt.action === 'turn.queue.add' || receipt.action === 'turn.queue.cancel')
    && typeof receipt.queueId === 'string' && UUID.test(receipt.queueId)
    && (receipt.threadId === null || typeof receipt.threadId === 'string')
    && (receipt.cancelled === null || typeof receipt.cancelled === 'boolean')
    && typeof receipt.createdAtMs === 'number';
}

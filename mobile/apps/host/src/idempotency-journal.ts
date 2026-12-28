import { randomUUID } from 'node:crypto';
import * as fs from 'node:fs/promises';
import * as path from 'node:path';

export interface PersistedIdempotencyError {
  code:
    | 'IDEMPOTENCY_RESULT_UNKNOWN'
    | 'IDEMPOTENCY_REQUEST_FAILED'
    | 'IDEMPOTENCY_KEY_REUSED';
  message: string;
}

export interface PersistedIdempotencyEntry {
  keyHash: string;
  status: 'fulfilled' | 'rejected';
  response?: unknown;
  error?: PersistedIdempotencyError;
  /** SHA-256 of canonical action params. The original params are never persisted. */
  payloadHash?: string;
  expiresAt: number;
}

interface JournalFile {
  version: 1;
  entries: PersistedIdempotencyEntry[];
}

const isEntry = (value: unknown): value is PersistedIdempotencyEntry => {
  if (!value || typeof value !== 'object') return false;
  const entry = value as Record<string, unknown>;
  return typeof entry.keyHash === 'string'
    && /^[a-f0-9]{64}$/.test(entry.keyHash)
    && (entry.status === 'fulfilled' || entry.status === 'rejected')
    && (entry.payloadHash === undefined
      || (typeof entry.payloadHash === 'string' && /^[a-f0-9]{64}$/.test(entry.payloadHash)))
    && typeof entry.expiresAt === 'number'
    && Number.isFinite(entry.expiresAt);
};

/** 原子持久化的 Host 幂等日志；不保存原始 action、key 或请求参数。 */
export class IdempotencyJournal {
  private readonly entries = new Map<string, PersistedIdempotencyEntry>();
  private writeChain: Promise<void> = Promise.resolve();

  constructor(
    private readonly filePath: string,
    private readonly maxEntries: number,
  ) {}

  async load(now = Date.now()): Promise<PersistedIdempotencyEntry[]> {
    this.entries.clear();
    try {
      const raw = await fs.readFile(this.filePath, 'utf8');
      const parsed = JSON.parse(raw) as Partial<JournalFile>;
      if (parsed.version !== 1 || !Array.isArray(parsed.entries)) {
        throw new Error('幂等日志格式不受支持');
      }
      for (const entry of parsed.entries) {
        if (!isEntry(entry) || entry.expiresAt <= now) continue;
        this.entries.set(entry.keyHash, entry);
      }
      this.prune(now);
      return Array.from(this.entries.values());
    } catch (error: any) {
      if (error?.code === 'ENOENT') return [];
      throw new Error(`无法加载 Host 幂等日志：${error instanceof Error ? error.message : String(error)}`);
    }
  }

  async set(entry: PersistedIdempotencyEntry): Promise<void> {
    // 更新已有键时移动到末尾，保证上限淘汰顺序与内存缓存一致。
    this.entries.delete(entry.keyHash);
    this.entries.set(entry.keyHash, structuredClone(entry));
    this.prune(Date.now());
    await this.enqueueFlush();
  }

  private prune(now: number): void {
    for (const [key, entry] of this.entries) {
      if (entry.expiresAt <= now) this.entries.delete(key);
    }
    while (this.entries.size > this.maxEntries) {
      const oldest = this.entries.keys().next().value as string | undefined;
      if (!oldest) break;
      this.entries.delete(oldest);
    }
  }

  private enqueueFlush(): Promise<void> {
    const operation = this.writeChain.catch(() => undefined).then(() => this.flush());
    this.writeChain = operation;
    return operation;
  }

  private async flush(): Promise<void> {
    const dir = path.dirname(this.filePath);
    await fs.mkdir(dir, { recursive: true });
    const tempPath = `${this.filePath}.tmp-${process.pid}-${randomUUID()}`;
    const body: JournalFile = { version: 1, entries: Array.from(this.entries.values()) };
    try {
      await fs.writeFile(tempPath, JSON.stringify(body, null, 2), 'utf8');
      await fs.rename(tempPath, this.filePath);
    } catch (error) {
      await fs.rm(tempPath, { force: true }).catch(() => undefined);
      throw error;
    }
  }
}

import { EventEmitter } from 'events';
import { createHash } from 'node:crypto';
import {
  IdempotencyJournal,
  type PersistedIdempotencyEntry,
  type PersistedIdempotencyError,
} from './idempotency-journal.js';

export type ActionHandler = (params: any, ctx: any) => Promise<any>;

interface IdempotencyEntry {
  promise: Promise<any>;
  payloadHash: string | null;
  expiresAt: number;
  inFlight: boolean;
  persistedErrorCode?: PersistedIdempotencyError['code'];
}

export type ProtocolRouterUnknownRecoveryV1 =
  | { status: 'succeeded'; response: unknown }
  | { status: 'failed' }
  | { status: 'unknown' };

export interface ProtocolRouterOptions {
  journalPath?: string;
  idempotencyTtlMs?: number;
  maxIdempotencyEntries?: number;
  recoverUnknown?: (
    action: string,
    params: unknown,
    context: unknown,
  ) => Promise<ProtocolRouterUnknownRecoveryV1>;
}

const UNKNOWN_RESULT_ERROR: PersistedIdempotencyError = {
  code: 'IDEMPOTENCY_RESULT_UNKNOWN',
  message: '上一次请求结果尚未确认；为避免重复执行，相同请求号不会再次执行',
};

const FAILED_RESULT_ERROR: PersistedIdempotencyError = {
  code: 'IDEMPOTENCY_REQUEST_FAILED',
  message: '上一次请求执行失败；请修改请求后重新提交',
};

const REUSED_KEY_ERROR: PersistedIdempotencyError = {
  code: 'IDEMPOTENCY_KEY_REUSED',
  message: 'The idempotency key was already used with different request parameters',
};

function canonicalJson(value: unknown): string {
  if (value === null || typeof value === 'boolean' || typeof value === 'string') {
    return JSON.stringify(value);
  }
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) throw new Error('Idempotency payload contains a non-finite number');
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) {
    return `[${value.map(item => canonicalJson(item)).join(',')}]`;
  }
  if (typeof value === 'object') {
    const object = value as Record<string, unknown>;
    const entries = Object.keys(object)
      .sort()
      .filter(key => object[key] !== undefined)
      .map(key => `${JSON.stringify(key)}:${canonicalJson(object[key])}`);
    return `{${entries.join(',')}}`;
  }
  throw new Error('Idempotency payload is not valid JSON');
}

export class ProtocolRouter extends EventEmitter {
  private handlers = new Map<string, ActionHandler>();
  private idempotency = new Map<string, IdempotencyEntry>();
  private readonly idempotencyTtlMs: number;
  private readonly maxIdempotencyEntries: number;
  private readonly journal?: IdempotencyJournal;

  constructor(private readonly options: ProtocolRouterOptions = {}) {
    super();
    this.idempotencyTtlMs = options.idempotencyTtlMs ?? 24 * 60 * 60 * 1000;
    this.maxIdempotencyEntries = options.maxIdempotencyEntries ?? 4096;
    if (options.journalPath) {
      this.journal = new IdempotencyJournal(options.journalPath, this.maxIdempotencyEntries);
    }
  }

  async loadIdempotency(): Promise<void> {
    if (!this.journal) return;
    const entries = await this.journal.load();
    this.idempotency.clear();
    for (const entry of entries) {
      const promise = this.promiseFromPersisted(entry);
      // 已持久化的失败结果在真正重放前先挂一个处理器，避免启动时产生
      // unhandledRejection；返回给调用方的原 Promise 仍会正常 reject。
      promise.catch(() => undefined);
      this.idempotency.set(entry.keyHash, {
        promise,
        payloadHash: entry.payloadHash ?? null,
        expiresAt: entry.expiresAt,
        inFlight: false,
        persistedErrorCode: entry.status === 'rejected'
          ? entry.error?.code
          : undefined,
      });
    }
  }

  register(action: string, handler: ActionHandler): void {
    this.handlers.set(action, handler);
  }

  async route(action: string, params: any, ctx: any = {}): Promise<any> {
    const h = this.handlers.get(action);
    if (!h) {
      throw new Error('unknown action: ' + action);
    }

    const rawKey = typeof ctx?.idempotencyKey === 'string'
      ? ctx.idempotencyKey.trim()
      : '';
    if (!rawKey) return h(params, ctx);

    this.pruneIdempotency();
    // 点号和斜杠是同一 Mobile Protocol 动作的兼容别名。幂等缓存必须使用
    // 规范动作名，否则断线前后的客户端版本差异会绕过同一个请求键。
    const canonicalAction = action.replaceAll('/', '.');
    const key = this.hashKey(canonicalAction, rawKey);
    const payloadHash = createHash('sha256').update(canonicalJson(params)).digest('hex');
    const existing = this.idempotency.get(key);
    if (existing && existing.expiresAt > Date.now()) {
      if (existing.payloadHash !== null && existing.payloadHash !== payloadHash) {
        const error = new Error(REUSED_KEY_ERROR.message);
        (error as Error & { code?: string }).code = REUSED_KEY_ERROR.code;
        throw error;
      }
      if (
        !existing.inFlight
        && existing.persistedErrorCode === UNKNOWN_RESULT_ERROR.code
        && this.options.recoverUnknown
      ) {
        return this.recoverUnknown(
          existing,
          key,
          canonicalAction,
          params,
          ctx,
          payloadHash,
        );
      }
      return existing.promise;
    }

    if (this.idempotency.size >= this.maxIdempotencyEntries) {
      const error = new Error('The idempotency ledger is full');
      (error as Error & { code?: string }).code = 'IDEMPOTENCY_LEDGER_FULL';
      throw error;
    }
    const expiresAt = Date.now() + this.idempotencyTtlMs;
    const entry: IdempotencyEntry = {
      promise: Promise.resolve(),
      payloadHash,
      expiresAt,
      inFlight: true,
      persistedErrorCode: UNKNOWN_RESULT_ERROR.code,
    };
    const promise = Promise.resolve().then(async () => {
      // 先原子落盘安全占位，再执行不可逆写操作。若 Host 在提交窗口退出，
      // 新进程会重放该安全错误而不是再次调用 app-server。
      await this.persist({
        keyHash: key,
        status: 'rejected',
        error: UNKNOWN_RESULT_ERROR,
        payloadHash,
        expiresAt,
      });
      try {
        const response = await h(params, ctx);
        await this.persist({ keyHash: key, status: 'fulfilled', response, payloadHash, expiresAt });
        entry.persistedErrorCode = undefined;
        return response;
      } catch (error) {
        const isUnknown = (error as Error & { code?: string })?.code === 'IDEMPOTENCY_RESULT_UNKNOWN';
        await this.persist({
          keyHash: key,
          status: 'rejected',
          error: isUnknown ? UNKNOWN_RESULT_ERROR : FAILED_RESULT_ERROR,
          payloadHash,
          expiresAt,
        }).catch(() => undefined);
        entry.persistedErrorCode = isUnknown
          ? UNKNOWN_RESULT_ERROR.code
          : FAILED_RESULT_ERROR.code;
        throw error;
      } finally {
        entry.inFlight = false;
      }
    });
    entry.promise = promise;
    this.idempotency.set(key, entry);

    // 不要在失败时删除幂等记录。对 turn.start 这类写操作，底层可能已经
    // 提交成功，只是 app-server 响应或手机响应在断线窗口丢失。此时重新
    // 执行同一个 key 会创建第二个 turn。相同逻辑请求必须重放第一次的
    // 成功或失败结果；用户修改输入后由客户端生成新 key 再发起新请求。
    return promise;
  }

  has(action: string): boolean {
    return this.handlers.has(action);
  }

  private pruneIdempotency(): void {
    const now = Date.now();
    for (const [key, entry] of this.idempotency) {
      if (!entry.inFlight && entry.expiresAt <= now) this.idempotency.delete(key);
    }
    while (this.idempotency.size >= this.maxIdempotencyEntries) {
      const oldest = Array.from(this.idempotency.entries())
        .find(([, entry]) => !entry.inFlight)?.[0];
      if (!oldest) break;
      this.idempotency.delete(oldest);
    }
  }

  private hashKey(action: string, rawKey: string): string {
    return createHash('sha256').update(action).update('\0').update(rawKey).digest('hex');
  }

  private recoverUnknown(
    entry: IdempotencyEntry,
    keyHash: string,
    action: string,
    params: unknown,
    context: unknown,
    payloadHash: string,
  ): Promise<unknown> {
    entry.inFlight = true;
    const recovery = Promise.resolve()
      .then(() => this.options.recoverUnknown!(action, params, context))
      .then(async result => {
        if (result.status === 'succeeded') {
          await this.persist({
            keyHash,
            status: 'fulfilled',
            response: result.response,
            payloadHash,
            expiresAt: entry.expiresAt,
          });
          entry.persistedErrorCode = undefined;
          return result.response;
        }
        if (result.status === 'failed') {
          await this.persist({
            keyHash,
            status: 'rejected',
            error: FAILED_RESULT_ERROR,
            payloadHash,
            expiresAt: entry.expiresAt,
          });
          entry.persistedErrorCode = FAILED_RESULT_ERROR.code;
          throw persistedError(FAILED_RESULT_ERROR);
        }
        await this.persist({
          keyHash,
          status: 'rejected',
          error: UNKNOWN_RESULT_ERROR,
          payloadHash,
          expiresAt: entry.expiresAt,
        });
        entry.persistedErrorCode = UNKNOWN_RESULT_ERROR.code;
        throw persistedError(UNKNOWN_RESULT_ERROR);
      })
      .catch(async error => {
        const code = (error as Error & { code?: string })?.code;
        if (
          code === FAILED_RESULT_ERROR.code
          || code === UNKNOWN_RESULT_ERROR.code
        ) {
          throw error;
        }
        await this.persist({
          keyHash,
          status: 'rejected',
          error: UNKNOWN_RESULT_ERROR,
          payloadHash,
          expiresAt: entry.expiresAt,
        }).catch(() => undefined);
        entry.persistedErrorCode = UNKNOWN_RESULT_ERROR.code;
        throw persistedError(UNKNOWN_RESULT_ERROR);
      })
      .finally(() => {
        entry.inFlight = false;
      });
    // A recovered rejection is persisted and deliberately replayable, but it
    // must not become an unhandled rejection while no caller is attached.
    void recovery.catch(() => undefined);
    entry.promise = recovery;
    return recovery;
  }

  private async persist(entry: PersistedIdempotencyEntry): Promise<void> {
    await this.journal?.set(entry);
  }

  private promiseFromPersisted(entry: PersistedIdempotencyEntry): Promise<any> {
    if (entry.status === 'fulfilled') return Promise.resolve(entry.response);
    return Promise.reject(persistedError(entry.error ?? UNKNOWN_RESULT_ERROR));
  }
}

function persistedError(error: PersistedIdempotencyError): Error {
  const value = new Error(error.message);
  (value as Error & {
    code?: string;
    dispatchOutcome?: 'not_dispatched' | 'unknown';
  }).code = error.code;
  if (error.code === UNKNOWN_RESULT_ERROR.code) {
    (value as Error & { dispatchOutcome?: 'unknown' }).dispatchOutcome = 'unknown';
  }
  return value;
}

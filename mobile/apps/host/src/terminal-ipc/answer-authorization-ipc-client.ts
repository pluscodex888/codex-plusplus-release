import { randomUUID } from 'node:crypto';
import { EventEmitter } from 'node:events';
import * as net from 'node:net';
import type { Duplex } from 'node:stream';
import {
  encodeLengthPrefixed,
  LengthPrefixedFrameReader,
} from './framing.js';
import {
  authenticatePipeClientV1,
  type PipeCapabilityV1,
} from './pipe-auth.js';

const UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const U64 = /^(?:0|[1-9][0-9]{0,19})$/;
const MAX_U64 = (1n << 64n) - 1n;
const MAX_AUTHORIZATION_FRAME_BYTES = 64 * 1024;

export interface AnswerAuthorizationSnapshotV1 {
  siteBaseURL: string;
  accessToken: string;
  answerUserId: string;
  authGeneration: string;
}

export type AnswerAuthorizationMethodV1 =
  | 'authorization.get'
  | 'authorization.refresh';

export interface AnswerAuthorizationIpcClientOptions {
  capability: PipeCapabilityV1;
  connector?: (pipePath: string) => Promise<Duplex>;
  now?: () => number;
  requestTimeoutMs?: number;
  idFactory?: () => string;
}

interface PendingAuthorizationRequest {
  id: string;
  method: AnswerAuthorizationMethodV1;
  resolve: (snapshot: AnswerAuthorizationSnapshotV1) => void;
  reject: (error: Error) => void;
  timer: NodeJS.Timeout;
}

export class AnswerAuthorizationError extends Error {
  constructor(
    public readonly code:
      | 'AUTHORIZATION_UNAVAILABLE'
      | 'AUTHORIZATION_CHANGED'
      | 'AUTHORIZATION_PROTOCOL_INVALID'
      | 'AUTHORIZATION_PIPE_UNAVAILABLE',
  ) {
    super(code);
    this.name = 'AnswerAuthorizationError';
  }
}

function connectNamedPipe(pipePath: string): Promise<Duplex> {
  return new Promise((resolve, reject) => {
    const socket = net.createConnection(pipePath);
    socket.once('connect', () => resolve(socket));
    socket.once('error', reject);
  });
}

/**
 * Strict, persistent Host-only credential injection channel.
 *
 * The one-shot bootstrap contains only this Pipe capability. Answer access
 * tokens remain in process memory, are never copied to disk and are never
 * included in an error message or diagnostic event.
 */
export class AnswerAuthorizationIpcClient extends EventEmitter {
  private stream: Duplex | null = null;
  private reader: LengthPrefixedFrameReader | null = null;
  private pending: PendingAuthorizationRequest | null = null;
  private baseline: AnswerAuthorizationSnapshotV1 | null = null;
  private authorizationOperationTail: Promise<void> = Promise.resolve();
  private stopping = false;
  private unavailableEmitted = false;
  private readonly now: () => number;
  private readonly requestTimeoutMs: number;
  private readonly idFactory: () => string;

  constructor(private readonly options: AnswerAuthorizationIpcClientOptions) {
    super();
    this.now = options.now ?? Date.now;
    this.requestTimeoutMs = options.requestTimeoutMs ?? 5_000;
    this.idFactory = options.idFactory ?? randomUUID;
    if (
      !Number.isSafeInteger(this.requestTimeoutMs)
      || this.requestTimeoutMs < 1
      || this.requestTimeoutMs > 30_000
    ) {
      throw new Error('Answer authorization IPC timeout is invalid');
    }
  }

  get isConnected(): boolean {
    return this.stream !== null;
  }

  async start(): Promise<void> {
    if (this.stream) throw new Error('Answer authorization Pipe is already connected');
    this.stopping = false;
    this.unavailableEmitted = false;
    const connector = this.options.connector ?? connectNamedPipe;
    const stream = await connector(this.options.capability.pipePath);
    try {
      const pendingFrames = await authenticatePipeClientV1(
        stream,
        this.options.capability,
        'mobilecodex/answer-authorization-ipc-v1',
      );
      // The capability is single-use for this Host generation.
      this.options.capability.bootstrapSecret.fill(0);
      const reader = new LengthPrefixedFrameReader(
        MAX_AUTHORIZATION_FRAME_BYTES,
      );
      this.stream = stream;
      this.reader = reader;
      reader.on('frame', (frame: Buffer) => this.handleFrame(frame));
      reader.on('frameError', (error: Error) => this.failPipe(error));
      stream.on('data', chunk => reader.push(chunk));
      stream.once('error', error => this.failPipe(error));
      stream.once('close', () => {
        reader.finish();
        this.stream = null;
        if (!this.stopping) {
          this.failPipe(new AnswerAuthorizationError(
            'AUTHORIZATION_PIPE_UNAVAILABLE',
          ));
        }
      });
      for (const frame of pendingFrames) this.handleFrame(frame);
      this.emit('ready');
    } catch (error) {
      stream.destroy();
      this.options.capability.bootstrapSecret.fill(0);
      throw stableAuthorizationError(
        error,
        'AUTHORIZATION_PIPE_UNAVAILABLE',
      );
    }
  }

  getAuthorization(): Promise<AnswerAuthorizationSnapshotV1> {
    return this.serializeAuthorizationOperation(async () => {
      const snapshot = await this.request('authorization.get');
      if (!this.baseline) {
        this.baseline = cloneSnapshot(snapshot);
        return snapshot;
      }
      if (
        snapshot.answerUserId !== this.baseline.answerUserId
        || snapshot.authGeneration !== this.baseline.authGeneration
        || snapshot.siteBaseURL !== this.baseline.siteBaseURL
        || snapshot.accessToken !== this.baseline.accessToken
      ) {
        clearSnapshot(snapshot);
        this.clearBaseline();
        throw new AnswerAuthorizationError('AUTHORIZATION_CHANGED');
      }
      return snapshot;
    });
  }

  refreshAuthorization(): Promise<AnswerAuthorizationSnapshotV1> {
    return this.serializeAuthorizationOperation(async () => {
      if (!this.baseline) {
        throw new AnswerAuthorizationError('AUTHORIZATION_UNAVAILABLE');
      }
      const snapshot = await this.request('authorization.refresh');
      if (
        snapshot.answerUserId !== this.baseline.answerUserId
        || canonicalSiteBaseURL(snapshot.siteBaseURL)
          !== canonicalSiteBaseURL(this.baseline.siteBaseURL)
        || BigInt(snapshot.authGeneration) <= BigInt(this.baseline.authGeneration)
      ) {
        clearSnapshot(snapshot);
        this.clearBaseline();
        throw new AnswerAuthorizationError('AUTHORIZATION_CHANGED');
      }
      // Only a ref-matched refresh response may advance the in-memory baseline.
      this.clearBaseline();
      this.baseline = cloneSnapshot(snapshot);
      return snapshot;
    });
  }

  private serializeAuthorizationOperation<T>(operation: () => Promise<T>): Promise<T> {
    const result = this.authorizationOperationTail.then(operation, operation);
    this.authorizationOperationTail = result.then(
      () => undefined,
      () => undefined,
    );
    return result;
  }

  stop(): void {
    if (this.stopping) return;
    this.stopping = true;
    const pending = this.pending;
    this.pending = null;
    if (pending) {
      clearTimeout(pending.timer);
      pending.reject(new AnswerAuthorizationError(
        'AUTHORIZATION_PIPE_UNAVAILABLE',
      ));
    }
    const stream = this.stream;
    this.stream = null;
    this.reader?.removeAllListeners();
    this.reader = null;
    stream?.destroy();
    this.options.capability.bootstrapSecret.fill(0);
    this.clearBaseline();
  }

  private request(
    method: AnswerAuthorizationMethodV1,
  ): Promise<AnswerAuthorizationSnapshotV1> {
    const stream = this.stream;
    if (!stream || this.stopping) {
      return Promise.reject(new AnswerAuthorizationError(
        'AUTHORIZATION_PIPE_UNAVAILABLE',
      ));
    }
    if (this.pending) {
      return Promise.reject(new AnswerAuthorizationError(
        'AUTHORIZATION_PROTOCOL_INVALID',
      ));
    }
    const id = this.idFactory();
    if (!UUID.test(id)) {
      return Promise.reject(new AnswerAuthorizationError(
        'AUTHORIZATION_PROTOCOL_INVALID',
      ));
    }
    const deadline = this.now() + this.requestTimeoutMs;
    if (!Number.isSafeInteger(deadline) || deadline < 1) {
      return Promise.reject(new AnswerAuthorizationError(
        'AUTHORIZATION_PROTOCOL_INVALID',
      ));
    }
    const payload = Buffer.from(JSON.stringify({
      schemaVersion: 1,
      type: 'request',
      id,
      method,
      deadlineAtMs: String(deadline),
      params: {},
    }), 'utf8');
    return new Promise<AnswerAuthorizationSnapshotV1>((resolve, reject) => {
      const timer = setTimeout(() => {
        if (this.pending?.id !== id) return;
        this.pending = null;
        const error = new AnswerAuthorizationError(
          'AUTHORIZATION_PIPE_UNAVAILABLE',
        );
        reject(error);
        this.failPipe(error);
      }, this.requestTimeoutMs);
      timer.unref?.();
      this.pending = { id, method, resolve, reject, timer };
      stream.write(encodeLengthPrefixed(payload), error => {
        if (!error) return;
        if (this.pending?.id === id) {
          clearTimeout(timer);
          this.pending = null;
          reject(new AnswerAuthorizationError(
            'AUTHORIZATION_PIPE_UNAVAILABLE',
          ));
        }
        this.failPipe(error);
      });
    });
  }

  private handleFrame(frame: Buffer): void {
    const pending = this.pending;
    if (!pending) {
      this.failPipe(new AnswerAuthorizationError(
        'AUTHORIZATION_PROTOCOL_INVALID',
      ));
      return;
    }
    try {
      const value = JSON.parse(
        new TextDecoder('utf-8', { fatal: true }).decode(frame),
      ) as unknown;
      if (!isRecord(value) || value.schemaVersion !== 1) {
        throw new AnswerAuthorizationError(
          'AUTHORIZATION_PROTOCOL_INVALID',
        );
      }
      if (value.type === 'error') {
        if (
          !hasExactKeys(value, ['schemaVersion', 'type', 'ref', 'error'])
          || value.ref !== pending.id
          || !isRecord(value.error)
          || !hasExactKeys(value.error, ['code'])
          || value.error.code !== 'AUTHORIZATION_UNAVAILABLE'
        ) {
          throw new AnswerAuthorizationError(
            'AUTHORIZATION_PROTOCOL_INVALID',
          );
        }
        clearTimeout(pending.timer);
        this.pending = null;
        this.clearBaseline();
        pending.reject(new AnswerAuthorizationError(
          'AUTHORIZATION_UNAVAILABLE',
        ));
        return;
      }
      if (
        value.type !== 'response'
        || !hasExactKeys(value, ['schemaVersion', 'type', 'ref', 'result'])
        || value.ref !== pending.id
      ) {
        throw new AnswerAuthorizationError(
          'AUTHORIZATION_PROTOCOL_INVALID',
        );
      }
      const snapshot = parseAuthorizationSnapshot(value.result);
      clearTimeout(pending.timer);
      this.pending = null;
      pending.resolve(snapshot);
    } catch (error) {
      clearTimeout(pending.timer);
      this.pending = null;
      const stable = stableAuthorizationError(
        error,
        'AUTHORIZATION_PROTOCOL_INVALID',
      );
      pending.reject(stable);
      this.failPipe(stable);
    }
  }

  private failPipe(error: unknown): void {
    const stable = stableAuthorizationError(
      error,
      'AUTHORIZATION_PIPE_UNAVAILABLE',
    );
    const pending = this.pending;
    this.pending = null;
    if (pending) {
      clearTimeout(pending.timer);
      pending.reject(stable);
    }
    const stream = this.stream;
    this.stream = null;
    this.reader?.removeAllListeners();
    this.reader = null;
    stream?.destroy();
    this.clearBaseline();
    if (!this.stopping && !this.unavailableEmitted) {
      this.unavailableEmitted = true;
      this.emit('authorizationUnavailable', stable);
    }
  }

  private clearBaseline(): void {
    if (!this.baseline) return;
    clearSnapshot(this.baseline);
    this.baseline = null;
  }
}

function parseAuthorizationSnapshot(
  value: unknown,
): AnswerAuthorizationSnapshotV1 {
  if (
    !isRecord(value)
    || !hasExactKeys(value, [
      'siteBaseURL',
      'accessToken',
      'answerUserId',
      'authGeneration',
    ])
    || typeof value.siteBaseURL !== 'string'
    || typeof value.accessToken !== 'string'
    || typeof value.answerUserId !== 'string'
    || typeof value.authGeneration !== 'string'
    || value.siteBaseURL.length < 1
    || value.siteBaseURL.length > 2_048
    || value.accessToken.length < 1
    || value.accessToken.length > 8_192
    || value.accessToken.trim() !== value.accessToken
    || /[\r\n\0]/.test(value.accessToken)
    || value.answerUserId.length < 1
    || value.answerUserId.length > 128
    || /[\u0000-\u001f\u007f]/.test(value.answerUserId)
    || !isU64(value.authGeneration)
  ) {
    throw new AnswerAuthorizationError('AUTHORIZATION_PROTOCOL_INVALID');
  }
  let parsed: URL;
  try {
    parsed = new URL(value.siteBaseURL);
  } catch {
    throw new AnswerAuthorizationError('AUTHORIZATION_PROTOCOL_INVALID');
  }
  const loopbackHttp = parsed.protocol === 'http:'
    && ['localhost', '127.0.0.1', '[::1]'].includes(parsed.hostname);
  if (
    (parsed.protocol !== 'https:' && !loopbackHttp)
    || parsed.username
    || parsed.password
    || parsed.search
    || parsed.hash
  ) {
    throw new AnswerAuthorizationError('AUTHORIZATION_PROTOCOL_INVALID');
  }
  return {
    siteBaseURL: value.siteBaseURL,
    accessToken: value.accessToken,
    answerUserId: value.answerUserId,
    authGeneration: value.authGeneration,
  };
}

function cloneSnapshot(
  snapshot: AnswerAuthorizationSnapshotV1,
): AnswerAuthorizationSnapshotV1 {
  return {
    siteBaseURL: snapshot.siteBaseURL,
    accessToken: snapshot.accessToken,
    answerUserId: snapshot.answerUserId,
    authGeneration: snapshot.authGeneration,
  };
}

function clearSnapshot(snapshot: AnswerAuthorizationSnapshotV1): void {
  snapshot.siteBaseURL = '';
  snapshot.accessToken = '';
  snapshot.answerUserId = '';
  snapshot.authGeneration = '';
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function hasExactKeys(
  value: Record<string, unknown>,
  keys: readonly string[],
): boolean {
  return Object.keys(value).sort().join(',') === [...keys].sort().join(',');
}

function isU64(value: string): boolean {
  return U64.test(value) && BigInt(value) <= MAX_U64;
}

function canonicalSiteBaseURL(value: string): string {
  return new URL(value).href;
}

function stableAuthorizationError(
  error: unknown,
  fallback: AnswerAuthorizationError['code'],
): AnswerAuthorizationError {
  return error instanceof AnswerAuthorizationError
    ? error
    : new AnswerAuthorizationError(fallback);
}

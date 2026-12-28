import { createHash, randomUUID } from 'node:crypto';
import type { DesktopEventCursorV1 } from './desktop-runtime-event-store.js';
import type { TerminalNetworkRouteContextV1 } from './terminal-route-registry.js';

export const THREAD_READ_PAGE_SIZE = 20;
const DEFAULT_TOKEN_TTL_MS = 60_000;
const DEFAULT_SESSION_TTL_MS = 10 * 60_000;
const DEFAULT_MAX_TOKENS = 256;
const DEFAULT_MAX_SESSION_BYTES = 32 * 1024 * 1024;
const DEFAULT_MAX_CACHED_RESPONSE_BYTES = 32 * 1024 * 1024;
const ENVELOPE_UUID_PLACEHOLDER = '00000000-0000-4000-8000-000000000000';

export type ThreadReadIncrementalAnchorV1 =
  | { mode: 'latest' }
  | { mode: 'before' | 'after'; messageId: string; createdAt?: string | null };

export interface NetworkPageResponseV1<T> {
  pageId: string;
  pageIndex: number;
  value: T;
  nextContinuationToken: string | null;
  complete: boolean;
  snapshotBarrierCursor: DesktopEventCursorV1 | null;
}

interface MessageAnchorV1 {
  messageId: string;
  createdAt: string | null;
}

interface PagerBindingV1 {
  terminalId: string;
  routeSessionId: string;
  routeConnectionId: string;
  mobileClientInstanceId: string;
  desktopBindId: string;
  connectionEpoch: string;
  streamId: string;
  expectedRuntimeInstanceId: string;
  expectedAppServerInstanceId: string;
}

interface PagerSessionV1 {
  sessionId: string;
  pageId: string;
  threadId: string;
  queryDigest: string;
  binding: PagerBindingV1;
  barrier: DesktopEventCursorV1;
  baseValue: Record<string, unknown>;
  snapshotEndAnchor: MessageAnchorV1 | null;
  snapshotPrefixDigest: string;
  bytes: number;
  expiresAtMs: number;
}

interface ContinuationEntryV1 {
  token: string;
  sessionId: string;
  pageIndex: number;
  mode: 'before' | 'after';
  anchor: MessageAnchorV1;
  expiresAtMs: number;
  cachedResponse: NetworkPageResponseV1<Record<string, unknown>> | null;
  cachedBytes: number;
}

export interface PreparedThreadReadContinuationV1 {
  token: string;
  barrier: DesktopEventCursorV1;
  cachedResponse: NetworkPageResponseV1<Record<string, unknown>> | null;
}

export class ThreadReadPagerError extends Error {
  readonly code: string;

  constructor(code: string) {
    super(code);
    this.name = 'ThreadReadPagerError';
    this.code = code;
  }
}

function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

function messageAnchor(value: unknown): MessageAnchorV1 | null {
  const record = asRecord(value);
  const messageId = typeof record?.messageId === 'string'
    && record.messageId.trim()
    && record.messageId === record.messageId.trim()
    ? record.messageId
    : null;
  if (!messageId) return null;
  return {
    messageId,
    createdAt: typeof record?.createdAt === 'string' ? record.createdAt : null,
  };
}

function queryDigest(threadId: string, anchor: ThreadReadIncrementalAnchorV1): string {
  return createHash('sha256')
    .update(JSON.stringify({ threadId, anchor }))
    .digest('hex');
}

function validatedMessagePrefixDigest(messages: readonly unknown[], end: number): string {
  const hash = createHash('sha256');
  const messageIds = new Set<string>();
  for (let index = 0; index < end; index += 1) {
    const anchor = messageAnchor(messages[index]);
    if (!anchor || messageIds.has(anchor.messageId)) {
      throw new ThreadReadPagerError('THREAD_READ_ANCHOR_STALE');
    }
    messageIds.add(anchor.messageId);
    const encoded = JSON.stringify(messages[index]) ?? 'undefined';
    hash.update(String(Buffer.byteLength(encoded, 'utf8')));
    hash.update(':');
    hash.update(encoded, 'utf8');
  }
  return hash.digest('hex');
}

/**
 * `value` is JSON-encoded once into the response payload, then that payload is
 * JSON-escaped again inside MobileNetworkEnvelopeV1.  Budget the actual outer
 * plaintext shape (using maximum-width sequence/timestamp values), not merely
 * the inner page object.
 */
function mobileNetworkEnvelopeBytes(value: NetworkPageResponseV1<Record<string, unknown>>): number {
  const payload = JSON.stringify(value);
  return Buffer.byteLength(JSON.stringify({
    v: 1,
    type: 'response',
    id: ENVELOPE_UUID_PLACEHOLDER,
    ref: ENVELOPE_UUID_PLACEHOLDER,
    payload,
    seq: Number.MAX_SAFE_INTEGER,
    ts: Number.MAX_SAFE_INTEGER,
  }), 'utf8');
}

function bindingFrom(input: {
  context: TerminalNetworkRouteContextV1;
  barrier: DesktopEventCursorV1;
  expectedRuntimeInstanceId: string;
  expectedAppServerInstanceId: string;
}): PagerBindingV1 {
  return {
    terminalId: input.context.terminalId,
    routeSessionId: input.context.routeSessionId,
    routeConnectionId: input.context.routeConnectionId,
    mobileClientInstanceId: input.context.mobileClientInstanceId,
    desktopBindId: input.context.desktopBindId,
    connectionEpoch: input.context.connectionEpoch,
    streamId: input.barrier.streamId,
    expectedRuntimeInstanceId: input.expectedRuntimeInstanceId,
    expectedAppServerInstanceId: input.expectedAppServerInstanceId,
  };
}

function sameBinding(left: PagerBindingV1, right: PagerBindingV1): boolean {
  return (Object.keys(left) as Array<keyof PagerBindingV1>)
    .every(key => left[key] === right[key]);
}

function resolveUniqueAnchor(
  messages: readonly unknown[],
  anchor: MessageAnchorV1,
): number {
  const matches: number[] = [];
  messages.forEach((message, index) => {
    if (messageAnchor(message)?.messageId === anchor.messageId) matches.push(index);
  });
  if (matches.length !== 1) throw new ThreadReadPagerError('THREAD_READ_ANCHOR_STALE');
  const index = matches[0];
  const actual = messageAnchor(messages[index]);
  if (typeof anchor.createdAt === 'string' && actual?.createdAt !== anchor.createdAt) {
    throw new ThreadReadPagerError('THREAD_READ_ANCHOR_STALE');
  }
  return index;
}

function messagesFromResult(value: unknown): { record: Record<string, unknown>; messages: unknown[] } {
  const record = asRecord(value);
  if (!record) throw new ThreadReadPagerError('THREAD_READ_RESULT_INVALID');
  return { record, messages: Array.isArray(record.messages) ? record.messages : [] };
}

export class ThreadReadPagerV1 {
  private readonly entries = new Map<string, ContinuationEntryV1>();
  private readonly sessions = new Map<string, PagerSessionV1>();
  private readonly now: () => number;
  private readonly tokenTtlMs: number;
  private readonly sessionTtlMs: number;
  private readonly maxTokens: number;
  private readonly maxSessionBytes: number;
  private readonly maxCachedResponseBytes: number;
  private totalSessionBytes = 0;
  private totalCachedResponseBytes = 0;

  constructor(options: {
    now?: () => number;
    tokenTtlMs?: number;
    sessionTtlMs?: number;
    maxTokens?: number;
    maxSessionBytes?: number;
    maxCachedResponseBytes?: number;
  } = {}) {
    this.now = options.now ?? Date.now;
    this.tokenTtlMs = options.tokenTtlMs ?? DEFAULT_TOKEN_TTL_MS;
    this.sessionTtlMs = options.sessionTtlMs ?? DEFAULT_SESSION_TTL_MS;
    this.maxTokens = options.maxTokens ?? DEFAULT_MAX_TOKENS;
    this.maxSessionBytes = options.maxSessionBytes ?? DEFAULT_MAX_SESSION_BYTES;
    this.maxCachedResponseBytes = options.maxCachedResponseBytes
      ?? DEFAULT_MAX_CACHED_RESPONSE_BYTES;
  }

  start(input: {
    result: unknown;
    threadId: string;
    incrementalAnchor: ThreadReadIncrementalAnchorV1;
    maxPlaintextBytes: number;
    context: TerminalNetworkRouteContextV1;
    snapshotBarrierCursor: DesktopEventCursorV1 | null;
    expectedRuntimeInstanceId: string;
    expectedAppServerInstanceId: string;
  }): NetworkPageResponseV1<Record<string, unknown>> {
    this.prune();
    const { record, messages } = messagesFromResult(input.result);
    const barrier = input.snapshotBarrierCursor;
    if (!barrier) throw new ThreadReadPagerError('THREAD_READ_PAGINATION_UNAVAILABLE');
    const pageId = randomUUID();
    // Never clone the potentially huge message history just to discard it.
    const { messages: _messages, ...rawBaseValue } = record;
    const firstPageBaseValue = structuredClone(rawBaseValue);
    const { assets: _firstPageAssets, ...continuationBaseValue } = firstPageBaseValue;
    const snapshotPrefixDigest = validatedMessagePrefixDigest(messages, messages.length);
    const snapshotEndAnchor = messages.length > 0
      ? messageAnchor(messages[messages.length - 1])
      : null;
    let start: number;
    let end: number;
    let continuationMode: 'before' | 'after';
    if (input.incrementalAnchor.mode === 'latest') {
      start = Math.max(0, messages.length - THREAD_READ_PAGE_SIZE);
      end = messages.length;
      continuationMode = 'before';
    } else {
      const anchorIndex = resolveUniqueAnchor(messages, {
        messageId: input.incrementalAnchor.messageId,
        createdAt: input.incrementalAnchor.createdAt ?? null,
      });
      if (input.incrementalAnchor.mode === 'before') {
        end = anchorIndex;
        start = Math.max(0, end - THREAD_READ_PAGE_SIZE);
        continuationMode = 'before';
      } else {
        start = anchorIndex + 1;
        end = Math.min(messages.length, start + THREAD_READ_PAGE_SIZE);
        continuationMode = 'after';
      }
    }
    const expiresAtMs = this.now() + this.sessionTtlMs;
    const session: PagerSessionV1 = {
      sessionId: randomUUID(),
      pageId,
      threadId: input.threadId,
      queryDigest: queryDigest(input.threadId, input.incrementalAnchor),
      binding: bindingFrom({
        context: input.context,
        barrier,
        expectedRuntimeInstanceId: input.expectedRuntimeInstanceId,
        expectedAppServerInstanceId: input.expectedAppServerInstanceId,
      }),
      barrier: { ...barrier },
      baseValue: continuationBaseValue,
      snapshotEndAnchor,
      snapshotPrefixDigest,
      bytes: Buffer.byteLength(JSON.stringify(continuationBaseValue), 'utf8'),
      expiresAtMs,
    };
    return this.buildPage({
      session,
      messages,
      pageIndex: 0,
      mode: continuationMode,
      start,
      end,
      capEnd: messages.length,
      maxPlaintextBytes: input.maxPlaintextBytes,
      persistSession: true,
      baseValueOverride: firstPageBaseValue,
    });
  }

  prepareContinuation(input: {
    continuationToken: string;
    threadId: string;
    context: TerminalNetworkRouteContextV1;
    currentStreamCursor: DesktopEventCursorV1 | null;
    expectedRuntimeInstanceId: string;
    expectedAppServerInstanceId: string;
  }): PreparedThreadReadContinuationV1 {
    this.prune();
    const entry = this.entries.get(input.continuationToken);
    const session = entry ? this.sessions.get(entry.sessionId) : null;
    if (!entry || !session || entry.expiresAtMs <= this.now()) {
      throw new ThreadReadPagerError('THREAD_READ_CONTINUATION_EXPIRED');
    }
    const cursor = input.currentStreamCursor;
    if (!cursor || session.threadId !== input.threadId || !sameBinding(
      session.binding,
      bindingFrom({
        context: input.context,
        barrier: cursor,
        expectedRuntimeInstanceId: input.expectedRuntimeInstanceId,
        expectedAppServerInstanceId: input.expectedAppServerInstanceId,
      }),
    )) throw new ThreadReadPagerError('THREAD_READ_CONTINUATION_STALE');
    return {
      token: input.continuationToken,
      barrier: { ...session.barrier },
      cachedResponse: entry.cachedResponse
        ? structuredClone(entry.cachedResponse)
        : null,
    };
  }

  continue(input: {
    prepared: PreparedThreadReadContinuationV1;
    result: unknown;
    maxPlaintextBytes: number;
  }): NetworkPageResponseV1<Record<string, unknown>> {
    this.prune();
    const entry = this.entries.get(input.prepared.token);
    const session = entry ? this.sessions.get(entry.sessionId) : null;
    if (!entry || !session || entry.expiresAtMs <= this.now()) {
      throw new ThreadReadPagerError('THREAD_READ_CONTINUATION_EXPIRED');
    }
    if (entry.cachedResponse) return structuredClone(entry.cachedResponse);
    const { messages } = messagesFromResult(input.result);
    let capEnd = messages.length;
    if (session.snapshotEndAnchor) {
      capEnd = resolveUniqueAnchor(messages, session.snapshotEndAnchor) + 1;
    } else if (messages.length > 0) {
      throw new ThreadReadPagerError('THREAD_READ_ANCHOR_STALE');
    }
    if (validatedMessagePrefixDigest(messages, capEnd) !== session.snapshotPrefixDigest) {
      throw new ThreadReadPagerError('THREAD_READ_CONTINUATION_STALE');
    }
    const anchorIndex = resolveUniqueAnchor(messages, entry.anchor);
    const start = entry.mode === 'before'
      ? Math.max(0, anchorIndex - THREAD_READ_PAGE_SIZE)
      : anchorIndex + 1;
    const end = entry.mode === 'before'
      ? anchorIndex
      : Math.min(capEnd, start + THREAD_READ_PAGE_SIZE);
    const response = this.buildPage({
      session,
      messages,
      pageIndex: entry.pageIndex,
      mode: entry.mode,
      start,
      end,
      capEnd,
      maxPlaintextBytes: input.maxPlaintextBytes,
      persistSession: false,
    });
    const cachedBytes = Buffer.byteLength(JSON.stringify(response), 'utf8');
    if (this.totalCachedResponseBytes + cachedBytes > this.maxCachedResponseBytes) {
      if (response.nextContinuationToken) this.removeEntry(response.nextContinuationToken);
      throw new ThreadReadPagerError('THREAD_READ_PAGER_CAPACITY');
    }
    entry.cachedResponse = structuredClone(response);
    entry.cachedBytes = cachedBytes;
    this.totalCachedResponseBytes += cachedBytes;
    return response;
  }

  get size(): number {
    this.prune();
    return this.entries.size;
  }

  private buildPage(input: {
    session: PagerSessionV1;
    messages: unknown[];
    pageIndex: number;
    mode: 'before' | 'after';
    start: number;
    end: number;
    capEnd: number;
    maxPlaintextBytes: number;
    persistSession: boolean;
    baseValueOverride?: Record<string, unknown>;
  }): NetworkPageResponseV1<Record<string, unknown>> {
    const fitted = this.fitPage(input);
    const hasNext = input.mode === 'before'
      ? fitted.start > 0
      : fitted.end < input.capEnd;
    let nextContinuationToken: string | null = null;
    if (hasNext) {
      const nextBoundary = input.mode === 'before'
        ? input.messages[fitted.start]
        : input.messages[fitted.end - 1];
      const anchor = messageAnchor(nextBoundary);
      if (!anchor) throw new ThreadReadPagerError('THREAD_READ_ANCHOR_STALE');
      try {
        nextContinuationToken = this.register({
          sessionId: input.session.sessionId,
          pageIndex: input.pageIndex + 1,
          mode: input.mode,
          anchor,
          expiresAtMs: Math.min(
            input.session.expiresAtMs,
            this.now() + this.tokenTtlMs,
          ),
        });
        if (input.persistSession && !this.sessions.has(input.session.sessionId)) {
          try {
            this.storeSession(input.session);
          } catch (error) {
            this.removeEntry(nextContinuationToken);
            throw error;
          }
        }
      } catch (error) {
        throw error;
      }
    }
    return {
      pageId: input.session.pageId,
      pageIndex: input.pageIndex,
      value: {
        ...(input.baseValueOverride ?? input.session.baseValue),
        messages: input.messages.slice(fitted.start, fitted.end),
      },
      nextContinuationToken,
      complete: nextContinuationToken === null,
      snapshotBarrierCursor: { ...input.session.barrier },
    };
  }

  private fitPage(input: {
    session: PagerSessionV1;
    messages: unknown[];
    pageIndex: number;
    mode: 'before' | 'after';
    start: number;
    end: number;
    capEnd: number;
    maxPlaintextBytes: number;
    baseValueOverride?: Record<string, unknown>;
  }): { start: number; end: number } {
    let { start, end } = input;
    const responseBytes = () => {
      const hasNext = input.mode === 'before' ? start > 0 : end < input.capEnd;
      return mobileNetworkEnvelopeBytes({
        pageId: input.session.pageId,
        pageIndex: input.pageIndex,
        value: {
          ...(input.baseValueOverride ?? input.session.baseValue),
          messages: input.messages.slice(start, end),
        },
        nextContinuationToken: hasNext ? ENVELOPE_UUID_PLACEHOLDER : null,
        complete: !hasNext,
        snapshotBarrierCursor: input.session.barrier,
      });
    };
    while (end > start && responseBytes() > input.maxPlaintextBytes) {
      if (end - start === 1) throw new ThreadReadPagerError('THREAD_READ_MESSAGE_TOO_LARGE');
      if (input.mode === 'after') end -= 1;
      else start += 1;
    }
    if (responseBytes() > input.maxPlaintextBytes) {
      throw new ThreadReadPagerError('THREAD_READ_PAGE_TOO_LARGE');
    }
    return { start, end };
  }

  private storeSession(session: PagerSessionV1): void {
    this.prune();
    if (this.totalSessionBytes + session.bytes > this.maxSessionBytes) {
      throw new ThreadReadPagerError('THREAD_READ_PAGER_CAPACITY');
    }
    this.sessions.set(session.sessionId, session);
    this.totalSessionBytes += session.bytes;
  }

  private register(input: Omit<ContinuationEntryV1, 'token' | 'cachedResponse' | 'cachedBytes'>): string {
    this.prune();
    if (this.entries.size >= this.maxTokens) {
      throw new ThreadReadPagerError('THREAD_READ_PAGER_CAPACITY');
    }
    const token = randomUUID();
    this.entries.set(token, {
      ...input,
      token,
      cachedResponse: null,
      cachedBytes: 0,
    });
    return token;
  }

  private removeSession(sessionId: string): void {
    const session = this.sessions.get(sessionId);
    if (!session) return;
    this.sessions.delete(sessionId);
    this.totalSessionBytes -= session.bytes;
  }

  private removeEntry(token: string): void {
    const entry = this.entries.get(token);
    if (!entry) return;
    this.entries.delete(token);
    this.totalCachedResponseBytes -= entry.cachedBytes;
  }

  private prune(): void {
    const now = this.now();
    for (const [token, entry] of this.entries) {
      if (entry.expiresAtMs <= now) {
        this.removeEntry(token);
      }
    }
    const liveSessionIds = new Set([...this.entries.values()].map(entry => entry.sessionId));
    for (const [sessionId, session] of this.sessions) {
      if (session.expiresAtMs <= now || !liveSessionIds.has(sessionId)) {
        this.removeSession(sessionId);
      }
    }
  }
}

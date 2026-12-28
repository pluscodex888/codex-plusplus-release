const UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const POSITIVE_U64 = /^[1-9][0-9]{0,19}$/;
const NON_NEGATIVE_U64 = /^(?:0|[1-9][0-9]{0,19})$/;
const MAX_MOBILE_INNER_ENVELOPE_BYTES = 524_288;
export const DEFAULT_RESYNC_MAX_PAYLOAD_BYTES = 500 * 1024;

function responseEnvelopeBytes(payload: string): number {
  // Payload is a JSON string inside a second JSON envelope. Quote/backslash
  // escaping can almost double its bytes; a fixed headroom is not sufficient.
  return Buffer.byteLength(JSON.stringify({
    v: 1, type: 'response',
    id: '00000000-0000-4000-8000-000000000000',
    ref: '00000000-0000-4000-8000-000000000000',
    payload, seq: Number.MAX_SAFE_INTEGER, ts: Number.MAX_SAFE_INTEGER,
  }), 'utf8');
}

export interface DesktopEventCursorV1 {
  streamId: string;
  seq: string;
}

export interface SafeDesktopRuntimeEventV1 {
  eventId: string;
  cursor: DesktopEventCursorV1;
  runtimeInstanceId: string;
  appServerInstanceId: string;
  registryRevision: string;
  occurredAt: string;
  hostId: 'local';
  source: Record<string, unknown>;
  correlation: {
    threadId: string | null;
    turnId: string | null;
    itemId: string | null;
  };
}

export interface DesktopRuntimeResyncResultV1 {
  mode: 'replay' | 'snapshot';
  resetReason: null | 'no_cursor' | 'stream_changed' | 'cursor_expired' | 'event_gap';
  afterDesktopEventCursor: DesktopEventCursorV1 | null;
  snapshot: unknown | null;
  events: SafeDesktopRuntimeEventV1[];
  complete: boolean;
}

export type DesktopRuntimeEventAppendResultV1 =
  | { status: 'accepted'; event: SafeDesktopRuntimeEventV1 }
  | { status: 'duplicate'; event: SafeDesktopRuntimeEventV1 }
  | {
    status: 'resync_required';
    reason: 'stream_changed' | 'event_gap';
    event: SafeDesktopRuntimeEventV1;
  };

interface StoredEvent {
  event: SafeDesktopRuntimeEventV1;
  bytes: number;
  acceptedAtMs: number;
}

export interface DesktopRuntimeEventStoreOptionsV1 {
  maxEvents?: number;
  maxBytes?: number;
  maxEventBytes?: number;
  maxAgeMs?: number;
  now?: () => number;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function exactKeys(value: Record<string, unknown>, expected: readonly string[]): boolean {
  const actual = Object.keys(value).sort();
  const sorted = [...expected].sort();
  return actual.length === sorted.length
    && actual.every((key, index) => key === sorted[index]);
}

function requireUuid(value: unknown, field: string): asserts value is string {
  if (typeof value !== 'string' || !UUID.test(value)) {
    throw new Error(`Desktop runtime event ${field} is invalid`);
  }
}

function requireU64(value: unknown, field: string): asserts value is string {
  if (typeof value !== 'string' || !POSITIVE_U64.test(value)) {
    throw new Error(`Desktop runtime event ${field} is invalid`);
  }
  if (BigInt(value) > ((1n << 64n) - 1n)) {
    throw new Error(`Desktop runtime event ${field} exceeds uint64`);
  }
}

function requireCursorU64(value: unknown, field: string): asserts value is string {
  if (typeof value !== 'string' || !NON_NEGATIVE_U64.test(value)) {
    throw new Error(`Desktop runtime event ${field} is invalid`);
  }
  if (BigInt(value) > ((1n << 64n) - 1n)) {
    throw new Error(`Desktop runtime event ${field} exceeds uint64`);
  }
}

export function parseSafeDesktopRuntimeEventV1(value: unknown): SafeDesktopRuntimeEventV1 {
  if (!isRecord(value) || !exactKeys(value, [
    'eventId',
    'cursor',
    'runtimeInstanceId',
    'appServerInstanceId',
    'registryRevision',
    'occurredAt',
    'hostId',
    'source',
    'correlation',
  ])) {
    throw new Error('Desktop runtime event contains unknown or missing fields');
  }
  if (typeof value.eventId !== 'string' || value.eventId.length < 1 || value.eventId.length > 256) {
    throw new Error('Desktop runtime event eventId is invalid');
  }
  requireUuid(value.runtimeInstanceId, 'runtimeInstanceId');
  requireUuid(value.appServerInstanceId, 'appServerInstanceId');
  requireU64(value.registryRevision, 'registryRevision');
  if (value.hostId !== 'local') throw new Error('Desktop runtime event hostId is invalid');
  if (
    typeof value.occurredAt !== 'string'
    || value.occurredAt.length > 64
    || !Number.isFinite(Date.parse(value.occurredAt))
  ) {
    throw new Error('Desktop runtime event occurredAt is invalid');
  }
  if (!isRecord(value.cursor) || !exactKeys(value.cursor, ['streamId', 'seq'])) {
    throw new Error('Desktop runtime event cursor is invalid');
  }
  requireUuid(value.cursor.streamId, 'cursor.streamId');
  requireU64(value.cursor.seq, 'cursor.seq');
  if (!isRecord(value.source) || typeof value.source.kind !== 'string') {
    throw new Error('Desktop runtime event source is invalid');
  }
  if (!isRecord(value.correlation)
    || !exactKeys(value.correlation, ['threadId', 'turnId', 'itemId'])) {
    throw new Error('Desktop runtime event correlation is invalid');
  }
  for (const field of ['threadId', 'turnId', 'itemId'] as const) {
    const item = value.correlation[field];
    if (item !== null && (typeof item !== 'string' || item.length > 256)) {
      throw new Error(`Desktop runtime event correlation.${field} is invalid`);
    }
  }
  return structuredClone(value) as unknown as SafeDesktopRuntimeEventV1;
}

function parseCursor(value: unknown): DesktopEventCursorV1 | null {
  if (value === null) return null;
  if (!isRecord(value) || !exactKeys(value, ['streamId', 'seq'])) {
    throw new Error('Desktop event cursor is invalid');
  }
  requireUuid(value.streamId, 'cursor.streamId');
  // Event entries always start at one, but the authoritative snapshot taken
  // immediately before the first entry is cursor zero.
  requireCursorU64(value.seq, 'cursor.seq');
  return { streamId: value.streamId, seq: value.seq };
}

/**
 * Host-owned replay state. It only stores the already-normalized desktop event
 * contract and never reaches back into official app-server objects.
 */
export class DesktopRuntimeEventStoreV1 {
  private readonly maxEvents: number;
  private readonly maxBytes: number;
  private readonly maxEventBytes: number;
  private readonly maxAgeMs: number;
  private readonly now: () => number;
  private events: StoredEvent[] = [];
  private totalBytes = 0;
  private streamId: string | null = null;
  private lastSequence = 0n;
  private replayFloorSequence = 0n;
  private snapshot: unknown | null = null;
  private gap = false;

  constructor(options: DesktopRuntimeEventStoreOptionsV1 = {}) {
    this.maxEvents = options.maxEvents ?? 10_000;
    this.maxBytes = options.maxBytes ?? 32 * 1024 * 1024;
    // Leaves room for the Mobile Event envelope around the desktop event while
    // staying below the frozen 524,288-byte inner-envelope limit.
    this.maxEventBytes = options.maxEventBytes ?? 480 * 1024;
    this.maxAgeMs = options.maxAgeMs ?? 10 * 60_000;
    this.now = options.now ?? Date.now;
  }

  setBootstrap(value: unknown): void {
    if (!isRecord(value)) return;
    const bootstrap = isRecord(value.bootstrap) ? value.bootstrap : value;
    if ('snapshot' in bootstrap && bootstrap.snapshot !== null) {
      this.setSnapshot(bootstrap.snapshot);
    }
  }

  setSnapshot(value: unknown): void {
    const snapshot = structuredClone(value);
    this.snapshot = snapshot;
    if (!isRecord(value) || !isRecord(value.cursor)) return;
    try {
      const cursor = parseCursor(value.cursor);
      if (!cursor) return;
      // snapshot.get is the state authority, but older desktop bindings can
      // publish a cursor that lags behind events the Host has already accepted.
      // The snapshot was fetched after those events were observed, so moving a
      // same-stream barrier backwards would manufacture a permanent gap:
      // every reconnect would reset to the stale sequence and immediately see
      // the already-observed live event as another gap. Preserve the Host's
      // monotonic same-stream barrier and expose that effective cursor in the
      // returned snapshot. A genuine stream change still trusts the new stream.
      const reportedSequence = BigInt(cursor.seq);
      const effectiveSequence = this.streamId === cursor.streamId
        && this.lastSequence > reportedSequence
        ? this.lastSequence
        : reportedSequence;
      if (isRecord(snapshot)) {
        snapshot.cursor = {
          streamId: cursor.streamId,
          seq: effectiveSequence.toString(),
        };
      }
      this.clearEvents();
      this.streamId = cursor.streamId;
      this.lastSequence = effectiveSequence;
      this.replayFloorSequence = this.lastSequence;
      this.gap = false;
    } catch {
      // A snapshot that does not expose the frozen cursor can still be used as
      // a conservative barrier. It must not weaken the current replay fence.
    }
  }

  append(raw: unknown): DesktopRuntimeEventAppendResultV1 {
    const event = parseSafeDesktopRuntimeEventV1(raw);
    const sequence = BigInt(event.cursor.seq);
    let resetReason: 'stream_changed' | 'event_gap' | null = null;
    if (this.streamId !== null && event.cursor.streamId !== this.streamId) {
      this.clearEvents();
      this.gap = true;
      resetReason = 'stream_changed';
    } else if (this.streamId === event.cursor.streamId) {
      if (sequence <= this.lastSequence) {
        const duplicate = this.events.find(item =>
          item.event.cursor.seq === event.cursor.seq
          && item.event.eventId === event.eventId);
        if (duplicate) return { status: 'duplicate', event };
        // A snapshot is authoritative through replayFloorSequence. Desktop
        // bindings can re-emit an already-covered notification with a fresh
        // eventId after snapshot.get; treating that late frame as a new gap
        // creates a permanent snapshot/resync loop at the same cursor.
        if (sequence <= this.replayFloorSequence) {
          return { status: 'duplicate', event };
        }
        this.clearEvents();
        this.gap = true;
        resetReason = 'event_gap';
      } else if (this.lastSequence !== 0n && sequence !== this.lastSequence + 1n) {
        this.clearEvents();
        this.gap = true;
        resetReason = 'event_gap';
      }
    }
    this.streamId = event.cursor.streamId;
    this.lastSequence = sequence;
    if (this.events.length === 0 && !this.gap) {
      this.replayFloorSequence = sequence - 1n;
    }
    const eventJson = JSON.stringify(event);
    const bytes = Buffer.byteLength(eventJson, 'utf8');
    const mobileEnvelopeBytes = Buffer.byteLength(JSON.stringify({
      v: 1,
      type: 'event',
      id: '00000000-0000-4000-8000-000000000000',
      event: 'desktop.runtime_event',
      payload: eventJson,
      seq: Number.MAX_SAFE_INTEGER,
      ts: Number.MAX_SAFE_INTEGER,
    }), 'utf8');
    if (
      bytes > this.maxEventBytes
      || bytes > this.maxBytes
      || mobileEnvelopeBytes > MAX_MOBILE_INNER_ENVELOPE_BYTES
    ) {
      this.clearEvents();
      this.gap = true;
      return { status: 'resync_required', reason: 'event_gap', event };
    }
    this.events.push({ event, bytes, acceptedAtMs: this.now() });
    this.totalBytes += bytes;
    this.prune();
    return resetReason
      ? { status: 'resync_required', reason: resetReason, event }
      : { status: 'accepted', event };
  }

  resync(
    after: unknown,
    maxPayloadBytes = DEFAULT_RESYNC_MAX_PAYLOAD_BYTES,
  ): DesktopRuntimeResyncResultV1 {
    if (
      !Number.isSafeInteger(maxPayloadBytes)
      || maxPayloadBytes < 16 * 1024
      || maxPayloadBytes > MAX_MOBILE_INNER_ENVELOPE_BYTES
    ) {
      throw new Error('Desktop state resync payload limit is invalid');
    }
    const cursor = parseCursor(after);
    this.prune();
    if (!cursor) return this.snapshotResult('no_cursor', null);
    if (!this.streamId || cursor.streamId !== this.streamId) {
      return this.snapshotResult('stream_changed', cursor);
    }
    if (this.gap) return this.snapshotResult('event_gap', cursor);
    const afterSequence = BigInt(cursor.seq);
    if (afterSequence > this.lastSequence) {
      return this.snapshotResult('event_gap', cursor);
    }
    if (afterSequence < this.replayFloorSequence) {
      return this.snapshotResult('cursor_expired', cursor);
    }
    const first = this.events[0];
    if (first && afterSequence + 1n < BigInt(first.event.cursor.seq)) {
      return this.snapshotResult('cursor_expired', cursor);
    }
    const pending = this.events
      .filter(item => BigInt(item.event.cursor.seq) > afterSequence)
      .map(item => structuredClone(item.event));
    const events: SafeDesktopRuntimeEventV1[] = [];
    const emptyPage = {
      mode: 'replay' as const,
      resetReason: null,
      afterDesktopEventCursor: cursor,
      snapshot: null,
      events: [],
      complete: false,
    };
    let pageBytes = Buffer.byteLength(JSON.stringify(emptyPage), 'utf8');
    let envelopeBytes = responseEnvelopeBytes(JSON.stringify(emptyPage));
    const completeByteAdjustment = Buffer.byteLength('true') - Buffer.byteLength('false');
    for (const [index, event] of pending.entries()) {
      const eventJson = JSON.stringify(event);
      const eventBytes = Buffer.byteLength(eventJson, 'utf8');
      const encodedEventBytes = Buffer.byteLength(JSON.stringify(eventJson), 'utf8') - 2;
      const separatorBytes = events.length === 0 ? 0 : 1;
      const candidateBytes = pageBytes
        + separatorBytes
        + eventBytes
        + (index + 1 === pending.length ? completeByteAdjustment : 0);
      const candidateEnvelopeBytes = envelopeBytes + separatorBytes + encodedEventBytes
        + (index + 1 === pending.length ? completeByteAdjustment : 0);
      if (candidateBytes > maxPayloadBytes || candidateEnvelopeBytes > MAX_MOBILE_INNER_ENVELOPE_BYTES) break;
      events.push(event);
      pageBytes += separatorBytes + eventBytes;
      envelopeBytes += separatorBytes + encodedEventBytes;
    }
    if (pending.length > 0 && events.length === 0) {
      return this.snapshotResult('event_gap', cursor);
    }
    return {
      mode: 'replay',
      resetReason: null,
      afterDesktopEventCursor: cursor,
      snapshot: null,
      events,
      complete: events.length === pending.length,
    };
  }

  /** Authoritative barrier for paged read responses; never advances state. */
  currentCursor(): DesktopEventCursorV1 | null {
    // A freshly opened desktop event stream has a valid snapshot cursor at
    // sequence zero. No live event has been appended yet, but that zero cursor
    // still proves the read happened after the authoritative snapshot and is
    // therefore a valid pagination/replay barrier.
    if (!this.streamId || this.gap) return null;
    return { streamId: this.streamId, seq: this.lastSequence.toString() };
  }

  /**
   * Proves that every event after a read barrier can still be replayed. This is
   * deliberately read-only: a paged thread read must never advance or repair
   * the event stream merely to make a continuation appear valid.
   */
  validateReplayBarrier(value: unknown): boolean {
    let barrier: DesktopEventCursorV1 | null = null;
    try {
      barrier = parseCursor(value);
    } catch {
      return false;
    }
    this.prune();
    if (!barrier || !this.streamId || barrier.streamId !== this.streamId || this.gap) {
      return false;
    }
    const sequence = BigInt(barrier.seq);
    if (sequence > this.lastSequence || sequence < this.replayFloorSequence) return false;
    const first = this.events[0];
    return !(first && sequence + 1n < BigInt(first.event.cursor.seq));
  }

  private snapshotResult(
    reason: Exclude<DesktopRuntimeResyncResultV1['resetReason'], null>,
    after: DesktopEventCursorV1 | null,
  ): DesktopRuntimeResyncResultV1 {
    return {
      mode: 'snapshot',
      resetReason: reason,
      afterDesktopEventCursor: after,
      snapshot: structuredClone(this.snapshot),
      events: [],
      complete: true,
    };
  }

  private prune(): void {
    const oldest = this.now() - this.maxAgeMs;
    while (
      this.events.length > 0
      && (
        this.events.length > this.maxEvents
        || this.totalBytes > this.maxBytes
        || this.events[0].acceptedAtMs < oldest
      )
    ) {
      const removed = this.events.shift()!;
      this.totalBytes -= removed.bytes;
      const removedSequence = BigInt(removed.event.cursor.seq);
      if (removedSequence > this.replayFloorSequence) {
        this.replayFloorSequence = removedSequence;
      }
    }
  }

  private clearEvents(): void {
    this.events = [];
    this.totalBytes = 0;
  }
}

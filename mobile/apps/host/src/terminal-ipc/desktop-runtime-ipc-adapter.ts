import { EventEmitter } from 'node:events';
import { randomUUID } from 'node:crypto';
import * as net from 'node:net';
import type { Duplex } from 'node:stream';
import { encodeLengthPrefixed, LengthPrefixedFrameReader } from './framing.js';
import {
  authenticatePipeClientV1,
  type PipeCapabilityV1,
} from './pipe-auth.js';
import { HOST_VERSION } from '../version.js';
import type {
  AuthoritativeControlStatusV1,
} from '@codex-mobile/protocol';

export type DesktopRuntimeIpcMethodV1 =
  | 'session.open'
  | 'session.close'
  | 'capabilities.get'
  | 'snapshot.get'
  | 'project.list'
  | 'thread.list'
  | 'thread.read'
  | 'team.side_history.read'
  | 'team.side_history.content'
  | 'team.visual_source.list'
  | 'team.visual_source.prepare'
  | 'team.visual_source.metadata'
  | 'team.visual_source.read'
  | 'team.visual_source.close'
  | 'team.visual_mobile.open'
  | 'team.visual_mobile.displayed'
  | 'team.visual_mobile.close'
  | 'team.visual_mobile.prepare_decision'
  | 'team.visual_mobile.decide'
  | 'team.visual_mobile.decision_get'
  | 'team.visual_mobile.decision_lookup'
  | 'team.visual_mobile.decision_directory'
  | 'team.visual_mobile.prepare_revoke'
  | 'team.visual_mobile.revoke'
  | 'team.visual_mobile.decision_close'
  | 'thread.start'
  | 'thread.rename'
  | 'thread.model.get'
  | 'thread.model.set'
  | 'terminal.model.get'
  | 'terminal.model.set'
  | 'thread.archive'
  | 'thread.goal.get'
  | 'thread.goal.set'
  | 'thread.goal.clear'
  | 'scheduled_task.list'
  | 'scheduled_task.create'
  | 'scheduled_task.update'
  | 'scheduled_task.delete'
  | 'turn.start'
  | 'event_stream.open'
  | 'turn.steer'
  | 'turn.interrupt'
  | 'turn.control_batch'
  | 'server_request.respond'
  | 'command.result';

type DesktopRuntimeInternalIpcMethodV1 =
  | DesktopRuntimeIpcMethodV1
  | 'mobile_control.status.report';

const METHODS = new Set<DesktopRuntimeInternalIpcMethodV1>([
  'session.open',
  'session.close',
  'capabilities.get',
  'snapshot.get',
  'project.list',
  'thread.list',
  'thread.read',
  'team.side_history.read',
  'team.side_history.content',
  'team.visual_source.list',
  'team.visual_source.prepare',
  'team.visual_source.metadata',
  'team.visual_source.read',
  'team.visual_source.close',
  'team.visual_mobile.open',
  'team.visual_mobile.displayed',
  'team.visual_mobile.close',
  'team.visual_mobile.prepare_decision',
  'team.visual_mobile.decide',
  'team.visual_mobile.decision_get',
  'team.visual_mobile.decision_lookup',
  'team.visual_mobile.decision_directory',
  'team.visual_mobile.prepare_revoke',
  'team.visual_mobile.revoke',
  'team.visual_mobile.decision_close',
  'thread.start',
  'thread.rename',
  'thread.model.get',
  'thread.model.set',
  'terminal.model.get',
  'terminal.model.set',
  'thread.archive',
  'thread.goal.get',
  'thread.goal.set',
  'thread.goal.clear',
  'scheduled_task.list',
  'scheduled_task.create',
  'scheduled_task.update',
  'scheduled_task.delete',
  'turn.start',
  'event_stream.open',
  'turn.steer',
  'turn.interrupt',
  'turn.control_batch',
  'server_request.respond',
  'command.result',
  'mobile_control.status.report',
]);

export interface DesktopRuntimeCommandResultQueryV1 {
  clientInstanceId: string;
  commandId: string;
}

export interface DesktopRuntimeIpcAdapterOptions {
  capability: PipeCapabilityV1;
  hostClientInstanceId: string;
  connector?: (path: string) => Promise<Duplex>;
}

interface PendingCall {
  resolve(value: unknown): void;
  reject(error: Error): void;
  timer: NodeJS.Timeout;
  dispatchAttempted: boolean;
  method: DesktopRuntimeInternalIpcMethodV1;
}

const RECOVERABLE_WRITE_METHODS = new Set<DesktopRuntimeInternalIpcMethodV1>([
  'terminal.model.set',
  'thread.model.set',
  'thread.start',
  'thread.rename',
  'thread.archive',
  'thread.goal.set',
  'thread.goal.clear',
  'scheduled_task.create',
  'scheduled_task.update',
  'scheduled_task.delete',
  'turn.start',
  'turn.steer',
  'turn.interrupt',
  'turn.control_batch',
  'server_request.respond',
]);

function connectNamedPipe(path: string): Promise<Duplex> {
  return new Promise((resolve, reject) => {
    const socket = net.createConnection(path);
    socket.once('connect', () => resolve(socket));
    socket.once('error', reject);
  });
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function assertExactKeys(value: Record<string, unknown>, keys: string[]): void {
  const actual = Object.keys(value).sort();
  const expected = [...keys].sort();
  if (actual.length !== expected.length || actual.some((key, index) => key !== expected[index])) {
    throw new Error('Runtime IPC message contains unknown or missing fields');
  }
}

const UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const POSITIVE_U64 = /^[1-9][0-9]{0,19}$/;
const MAX_U64 = (1n << 64n) - 1n;

export class DesktopRuntimeIpcAdapter extends EventEmitter {
  private stream: Duplex | null = null;
  private reader: LengthPrefixedFrameReader | null = null;
  private pending = new Map<string, PendingCall>();
  private stopping = false;
  private eventStreamBootstrap: unknown = null;
  private nextMobileControlReportSequence = 1n;

  constructor(private readonly options: DesktopRuntimeIpcAdapterOptions) {
    super();
  }

  get isReady(): boolean {
    return this.stream !== null;
  }

  async start(): Promise<void> {
    if (this.stream) throw new Error('Desktop runtime IPC is already connected');
    this.stopping = false;
    const connector = this.options.connector ?? connectNamedPipe;
    const stream = await connector(this.options.capability.pipePath);
    try {
      await authenticatePipeClientV1(
        stream,
        this.options.capability,
        'mobilecodex/desktop-runtime-ipc-v1',
      );
      this.stream = stream;
      const reader = new LengthPrefixedFrameReader();
      this.reader = reader;
      reader.on('frame', (frame: Buffer) => this.handleFrame(frame));
      reader.on('frameError', (error: Error) => this.failConnection(error));
      stream.on('data', chunk => reader.push(chunk));
      stream.once('error', error => this.failConnection(error));
      stream.once('close', () => {
        reader.finish();
        this.failConnection(new Error('Desktop runtime IPC closed'));
      });

      await this.call('session.open', {
        clientInstanceId: this.options.hostClientInstanceId,
        clientName: 'codex-mobile-host',
        clientVersion: HOST_VERSION,
      }, 15_000);
      this.eventStreamBootstrap = await this.call('event_stream.open', {
        after: null,
        resetPolicy: 'snapshot',
      }, 15_000);
      this.emit('ready');
    } catch (error) {
      stream.destroy();
      this.stream = null;
      this.reader = null;
      this.rejectPending(error instanceof Error ? error : new Error(String(error)));
      this.options.capability.bootstrapSecret.fill(0);
      throw error;
    }
  }

  getEventStreamBootstrap(): unknown {
    return structuredClone(this.eventStreamBootstrap);
  }

  async call(
    method: DesktopRuntimeIpcMethodV1,
    params: Record<string, unknown>,
    timeoutMs: number,
  ): Promise<unknown> {
    return this.callInternal(method, params, timeoutMs);
  }

  /**
   * Authenticated Host-to-runtime control-plane observation. This is
   * intentionally absent from DesktopRuntimeIpcMethodV1 so the Mobile action
   * dispatcher cannot select it as an arbitrary runtime method.
   */
  async reportMobileControlStatus(
    status: AuthoritativeControlStatusV1,
    timeoutMs = 5_000,
  ): Promise<void> {
    if (
      !Number.isSafeInteger(timeoutMs)
      || timeoutMs < 1
      || timeoutMs > 5_000
    ) {
      throw new Error('Mobile control status report timeout is invalid');
    }
    const reportSeq = this.nextMobileControlReportSequence++;
    const result = await this.callInternal('mobile_control.status.report', {
      schemaVersion: 1,
      reportSeq: reportSeq.toString(),
      status: serializeAuthoritativeControlStatus(status),
    }, timeoutMs);
    if (
      !isPlainObject(result)
      || Object.keys(result).sort().join(',')
        !== 'accepted,observationSequence,reportSeq,schemaVersion'
      || result.schemaVersion !== 1
      || result.accepted !== true
      || result.reportSeq !== reportSeq.toString()
      || result.observationSequence !== status.observationSequence.toString()
    ) {
      throw new Error('Mobile control status report acknowledgement is invalid');
    }
  }

  private async callInternal(
    method: DesktopRuntimeInternalIpcMethodV1,
    params: Record<string, unknown>,
    timeoutMs: number,
  ): Promise<unknown> {
    if (!METHODS.has(method)) throw new Error(`Unsupported runtime IPC method: ${method}`);
    const stream = this.stream;
    if (!stream || this.stopping) throw new Error('Desktop runtime IPC is unavailable');
    if (!isPlainObject(params)) throw new Error('Runtime IPC params must be an object');

    const id = randomUUID();
    const deadlineAtMs = Date.now() + timeoutMs;
    const message = {
      schemaVersion: 1,
      type: 'request',
      id,
      method,
      deadlineAtMs: String(deadlineAtMs),
      params,
    } as const;
    const body = Buffer.from(JSON.stringify(message), 'utf8');

    return new Promise<unknown>((resolve, reject) => {
      const timer = setTimeout(() => {
        const pending = this.pending.get(id);
        if (!pending) return;
        this.pending.delete(id);
        const error = new Error(`Desktop runtime call timed out: ${method}`);
        const isUnknownWrite = this.isUnknownWrite(pending);
        (error as Error & { code?: string; dispatchOutcome?: string }).code =
          isUnknownWrite ? 'IDEMPOTENCY_RESULT_UNKNOWN' : 'SOURCE_TIMEOUT';
        (error as Error & { dispatchOutcome?: string }).dispatchOutcome =
          isUnknownWrite ? 'unknown' : 'not_dispatched';
        reject(error);
      }, timeoutMs);
      timer.unref?.();
      const pending: PendingCall = {
        resolve,
        reject,
        timer,
        dispatchAttempted: false,
        method,
      };
      this.pending.set(id, pending);
      try {
        // Once a mutation enters stream.write, the peer may have received the
        // complete frame even when its callback is delayed or reports an
        // error. From this point onward only command.result can disambiguate
        // the outcome; the Host must never persist a definitive failure.
        pending.dispatchAttempted = true;
        stream.write(encodeLengthPrefixed(body), error => {
          if (!error) return;
          if (!this.pending.delete(id)) return;
          clearTimeout(timer);
          reject(this.pendingFailure(pending, error));
        });
      } catch (error) {
        if (!this.pending.delete(id)) return;
        clearTimeout(timer);
        reject(this.pendingFailure(
          pending,
          error instanceof Error ? error : new Error(String(error)),
        ));
      }
    });
  }

  /**
   * Internal, read-only recovery path. The caller must name the exact Host
   * installation identity that opened this runtime session. A different Host
   * identity is deliberately indistinguishable from an unavailable scope and
   * is rejected before any Pipe write.
   *
   * This method is not part of TerminalNetworkActionRequestSchemasV1 and must
   * never be exposed as an arbitrary Mobile action.
   */
  async queryCommandResult(
    query: DesktopRuntimeCommandResultQueryV1,
    timeoutMs = 5_000,
  ): Promise<unknown> {
    if (
      !isPlainObject(query)
      || Object.keys(query).sort().join(',') !== 'clientInstanceId,commandId'
      || !UUID.test(query.clientInstanceId)
      || !UUID.test(query.commandId)
      || !Number.isSafeInteger(timeoutMs)
      || timeoutMs < 1
      || timeoutMs > 5_000
    ) {
      throw new Error('Desktop runtime command result query is invalid');
    }
    if (query.clientInstanceId !== this.options.hostClientInstanceId) {
      const error = new Error('Desktop runtime command result scope is unavailable');
      (error as Error & { code?: string }).code = 'HOST_CLIENT_SCOPE_MISMATCH';
      throw error;
    }
    return this.call('command.result', { commandId: query.commandId }, timeoutMs);
  }

  async stop(reason: 'host_stop' | 'desktop_quit' | 'fatal_error' = 'host_stop'): Promise<void> {
    if (this.stopping) return;
    this.stopping = true;
    if (this.stream) {
      await this.callWhileStopping('session.close', { reason }, 2_000).catch(() => undefined);
    }
    const stream = this.stream;
    this.stream = null;
    this.eventStreamBootstrap = null;
    stream?.end();
    this.rejectPending(new Error('Desktop runtime IPC stopped'));
    this.options.capability.bootstrapSecret.fill(0);
  }

  private async callWhileStopping(
    method: DesktopRuntimeIpcMethodV1,
    params: Record<string, unknown>,
    timeoutMs: number,
  ): Promise<unknown> {
    this.stopping = false;
    try {
      return await this.call(method, params, timeoutMs);
    } finally {
      this.stopping = true;
    }
  }

  private handleFrame(frame: Buffer): void {
    try {
      const value = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(frame));
      if (!isPlainObject(value) || value.schemaVersion !== 1 || typeof value.type !== 'string') {
        throw new Error('Invalid desktop runtime IPC message');
      }
      if (value.type === 'event') {
        assertExactKeys(value, ['schemaVersion', 'type', 'event']);
        if (!isPlainObject(value.event)) throw new Error('Invalid desktop runtime event');
        this.emit('runtimeEvent', value.event);
        return;
      }
      if (value.type !== 'response' && value.type !== 'error') {
        throw new Error('Unexpected desktop runtime IPC message type');
      }
      assertExactKeys(value, value.type === 'response'
        ? ['schemaVersion', 'type', 'ref', 'result']
        : ['schemaVersion', 'type', 'ref', 'error']);
      if (typeof value.ref !== 'string') throw new Error('Runtime IPC response ref is invalid');
      const pending = this.pending.get(value.ref);
      if (!pending) return;
      this.pending.delete(value.ref);
      clearTimeout(pending.timer);
      if (value.type === 'response') {
        pending.resolve(value.result);
      } else {
        const shape = isPlainObject(value.error) ? value.error : {};
        const error = new Error(typeof shape.message === 'string'
          ? shape.message
          : 'Desktop runtime request failed');
        if (typeof shape.code === 'string') (error as Error & { code?: string }).code = shape.code;
        pending.reject(error);
      }
    } catch (error) {
      this.failConnection(error);
    }
  }

  private failConnection(error: unknown): void {
    if (!this.stream) return;
    const failure = error instanceof Error ? error : new Error(String(error));
    const stream = this.stream;
    this.stream = null;
    this.reader = null;
    stream?.destroy();
    this.rejectPending(failure);
    if (!this.stopping) this.emit('runtimeError', failure);
  }

  private rejectPending(error: Error): void {
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(this.pendingFailure(pending, error));
    }
    this.pending.clear();
  }

  private isUnknownWrite(pending: PendingCall): boolean {
    return pending.dispatchAttempted
      && RECOVERABLE_WRITE_METHODS.has(pending.method);
  }

  private pendingFailure(pending: PendingCall, fallback: Error): Error {
    if (!this.isUnknownWrite(pending)) return fallback;
    const unknown = new Error(
      `Desktop runtime write result is unknown: ${pending.method}`,
    );
    (unknown as Error & {
      code?: string;
      dispatchOutcome?: string;
    }).code = 'IDEMPOTENCY_RESULT_UNKNOWN';
    (unknown as Error & {
      dispatchOutcome?: string;
    }).dispatchOutcome = 'unknown';
    return unknown;
  }
}

function serializeAuthoritativeControlStatus(
  status: AuthoritativeControlStatusV1,
): Record<string, unknown> {
  const expectedKeys = [
    'schemaVersion',
    'bridgeOnline',
    'controlChannelOnline',
    'acceptsMobileControl',
    'hostReady',
    'runtimeReady',
    'remotelyControllable',
    'lastSeenAtMs',
    'localControlPolicyRevision',
    'controlStateSequence',
    'observationSequence',
    'observedAtMs',
    'validUntilMs',
    'hostGenerationId',
  ];
  if (
    !isPlainObject(status)
    || Object.keys(status).sort().join(',') !== expectedKeys.sort().join(',')
    || status.schemaVersion !== 1
    || typeof status.bridgeOnline !== 'boolean'
    || typeof status.controlChannelOnline !== 'boolean'
    || typeof status.acceptsMobileControl !== 'boolean'
    || typeof status.hostReady !== 'boolean'
    || typeof status.runtimeReady !== 'boolean'
    || typeof status.remotelyControllable !== 'boolean'
    || typeof status.lastSeenAtMs !== 'bigint'
    || !isPositiveSafeEpoch(status.lastSeenAtMs)
    || typeof status.localControlPolicyRevision !== 'string'
    || !POSITIVE_U64.test(status.localControlPolicyRevision)
    || BigInt(status.localControlPolicyRevision) > MAX_U64
    || typeof status.controlStateSequence !== 'bigint'
    || !isPositiveU64(status.controlStateSequence)
    || typeof status.observationSequence !== 'bigint'
    || !isPositiveU64(status.observationSequence)
    || typeof status.observedAtMs !== 'bigint'
    || !isPositiveSafeEpoch(status.observedAtMs)
    || typeof status.validUntilMs !== 'bigint'
    || !isPositiveSafeEpoch(status.validUntilMs)
    || status.validUntilMs <= status.observedAtMs
    || typeof status.hostGenerationId !== 'string'
    || !UUID.test(status.hostGenerationId)
  ) {
    throw new Error('Authoritative mobile control status is invalid');
  }
  return {
    schemaVersion: 1,
    bridgeOnline: status.bridgeOnline,
    controlChannelOnline: status.controlChannelOnline,
    acceptsMobileControl: status.acceptsMobileControl,
    hostReady: status.hostReady,
    runtimeReady: status.runtimeReady,
    remotelyControllable: status.remotelyControllable,
    lastSeenAtMs: status.lastSeenAtMs.toString(),
    localControlPolicyRevision: status.localControlPolicyRevision,
    controlStateSequence: status.controlStateSequence.toString(),
    observationSequence: status.observationSequence.toString(),
    observedAtMs: status.observedAtMs.toString(),
    validUntilMs: status.validUntilMs.toString(),
    hostGenerationId: status.hostGenerationId,
  };
}

function isPositiveU64(value: bigint): boolean {
  return value > 0n && value <= MAX_U64;
}

function isPositiveSafeEpoch(value: bigint): boolean {
  return value > 0n && value <= BigInt(Number.MAX_SAFE_INTEGER);
}

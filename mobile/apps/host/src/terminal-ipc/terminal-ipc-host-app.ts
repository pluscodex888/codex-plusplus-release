import { EventEmitter } from 'node:events';
import type {
  AuthoritativeControlStatusV1,
  MobileEventEnvelopeV1,
  MobileRequestEnvelopeV1,
  MobileResponseEnvelopeV1,
} from '@codex-mobile/protocol';
import { MobileNetworkEnvelopeSchemaV1 } from '@codex-mobile/protocol';
import { TerminalRoutePipeTransport } from './terminal-route-transport.js';
import { DesktopRuntimeIpcAdapter } from './desktop-runtime-ipc-adapter.js';
import {
  TerminalRequestDispatcher,
  type HostTransportResponderV1,
  type TerminalDispatchFenceV1,
} from './terminal-request-dispatcher.js';
import {
  TerminalRouteRegistry,
  type TerminalNetworkRouteCloseV1,
  type TerminalNetworkRouteContextV1,
  type TerminalNetworkRouteRegistrationV1,
} from './terminal-route-registry.js';
import {
  DesktopRuntimeEventStoreV1,
  type SafeDesktopRuntimeEventV1,
} from './desktop-runtime-event-store.js';
import { randomUUID } from 'node:crypto';
import type { AnswerTerminalControlLifecycle } from './answer-terminal-control-lifecycle.js';

export type DecodedTerminalRouteEnvelopeV1 =
  | {
    type: 'route_establish';
    registration: TerminalNetworkRouteRegistrationV1;
    responseEnvelope?: Uint8Array;
  }
  | {
    type: 'route_close';
    close: TerminalNetworkRouteCloseV1;
  }
  | {
    type: 'rpc_request';
    context: TerminalNetworkRouteContextV1;
    request: MobileRequestEnvelopeV1;
  };

/**
 * E2E is deliberately above TerminalRoutePipeTransport. The transport sees
 * only opaque route bytes; the implementation supplied here owns route keys,
 * P-256/HKDF/AES-GCM and confirmation state.
 */
export interface TerminalRouteEnvelopeCodecV1 {
  decode(envelope: Uint8Array): Promise<DecodedTerminalRouteEnvelopeV1>;
  encodeResponse(
    response: MobileResponseEnvelopeV1,
    context: TerminalNetworkRouteContextV1,
  ): Promise<Uint8Array>;
  encodeEvent?(
    event: MobileEventEnvelopeV1,
    registration: TerminalNetworkRouteRegistrationV1,
  ): Promise<Uint8Array>;
  closeRoute(routeSessionId: string, routeConnectionId: string): void;
  closeAll(): void;
  unprotectAssetSecret?(
    routeSessionId: string,
    routeConnectionId: string,
    context: string,
    ciphertext: string,
  ): string;
  protectAssetSecret?(
    routeSessionId: string,
    routeConnectionId: string,
    context: string,
    plaintextBase64Url: string,
  ): string;
}

export class TerminalRouteCodecRevocationErrorV1 extends Error {
  constructor(
    public readonly close: TerminalNetworkRouteCloseV1,
    code: string,
  ) {
    super(code);
    this.name = 'TerminalRouteCodecRevocationErrorV1';
  }
}

export interface TerminalIpcHostAppOptions {
  transport: TerminalRoutePipeTransport;
  runtimeAdapter: DesktopRuntimeIpcAdapter;
  routeRegistry: TerminalRouteRegistry;
  dispatcher: TerminalRequestDispatcher;
  eventStore: DesktopRuntimeEventStoreV1;
  routeCodec: TerminalRouteEnvelopeCodecV1;
  controlLifecycle?: AnswerTerminalControlLifecycle;
  onReady?: () => Promise<void>;
  onStopped?: () => Promise<void>;
  reportStartupFailure?: (
    error: unknown,
    phase: TerminalIpcHostStartupPhaseV1,
  ) => void;
  reportRuntimeEventTrace?: (record: TerminalRuntimeEventTraceV1) => void;
}

export interface TerminalRuntimeEventTraceV1 {
  stage:
    | 'host_event_received'
    | 'host_event_rejected'
    | 'host_event_stored'
    | 'host_event_duplicate'
    | 'host_event_sent'
    | 'host_asset_push_failed'
    | 'host_assets_sent';
  eventId: string;
  routeSessionId?: string;
  eventBytes?: number;
  assetCount?: number;
  registrationCount?: number;
  appendStatus?: 'accepted' | 'duplicate' | 'resync_required';
  code?: string;
}

export type TerminalIpcHostStartupPhaseV1 =
  | 'runtime_adapter_start'
  | 'dispatcher_start'
  | 'route_transport_start'
  | 'control_lifecycle_start'
  | 'readiness_publish'
  | 'readiness_verify';

export type TerminalIpcHostFatalSourceV1 =
  | 'runtime'
  | 'route_transport'
  | 'control_lifecycle';

export interface TerminalIpcHostFatalV1 {
  source: TerminalIpcHostFatalSourceV1;
  code:
    | 'TERMINAL_RUNTIME_UNAVAILABLE'
    | 'TERMINAL_ROUTE_TRANSPORT_UNAVAILABLE'
    | 'TERMINAL_CONTROL_LIFECYCLE_UNAVAILABLE';
  error: Error;
  cleanupError?: Error;
}

export class TerminalIpcHostApp extends EventEmitter {
  private static readonly CLEANUP_TIMEOUT_MS = 5_000;
  private started = false;
  private stopping = false;
  private stopPromise: Promise<void> | null = null;
  private fatalShutdown: Promise<void> | null = null;
  private envelopeListener?: (bytes: Buffer) => void;
  private transportErrorListener?: (error: Error) => void;
  private runtimeErrorListener?: (error: Error) => void;
  private runtimeEventListener?: (event: unknown) => void;
  private transportCloseListener?: () => void;
  private controlFatalListener?: (error: Error) => void;
  private controlStatusListener?: (
    status: AuthoritativeControlStatusV1,
  ) => void;
  private eventTail = Promise.resolve();
  private generation = 0;
  private generationAbortController = new AbortController();
  private readonly inboundTasks = new Set<Promise<void>>();

  constructor(private readonly options: TerminalIpcHostAppOptions) {
    super();
    this.options.routeRegistry.bindRevocationSink(close => {
      if (close.scope === 'all') {
        this.options.routeCodec.closeAll();
        return;
      }
      this.options.routeCodec.closeRoute(
        close.routeSessionId,
        close.routeConnectionId,
      );
    });
  }

  get isReady(): boolean {
    return this.started
      && this.options.transport.isConnected
      && this.options.runtimeAdapter.isReady
      && (!this.options.controlLifecycle
        || this.options.controlLifecycle.isReady
        || this.options.controlLifecycle.allowsDeferredStart);
  }

  async start(): Promise<void> {
    if (this.started) throw new Error('Terminal IPC Host is already started');
    this.options.dispatcher.onHostNotReady?.();
    this.stopping = false;
    this.stopPromise = null;
    this.fatalShutdown = null;
    this.generation += 1;
    this.generationAbortController.abort();
    this.generationAbortController = new AbortController();
    this.eventTail = Promise.resolve();
    const generation = this.generation;
    const generationSignal = this.generationAbortController.signal;
    this.envelopeListener = bytes => {
      this.trackInboundEnvelope(bytes, generation, generationSignal);
    };
    this.transportErrorListener = error => this.handleFatal(error);
    this.runtimeErrorListener = error => this.handleRuntimeFailure(error);
    this.runtimeEventListener = event => {
      this.reportRuntimeEventTrace({
        stage: 'host_event_received',
        eventId: this.runtimeEventId(event),
        eventBytes: this.runtimeEventBytes(event),
      });
      this.eventTail = this.eventTail
        .then(() => this.handleRuntimeEvent(
          event,
          generation,
          generationSignal,
        ))
        .catch(error => {
          this.reportRuntimeEventTrace({
            stage: 'host_event_rejected',
            eventId: this.runtimeEventId(event),
            eventBytes: this.runtimeEventBytes(event),
            code: this.runtimeEventFailureCode(error),
          });
          this.emit(
            'runtimeEventError',
            error instanceof Error ? error : new Error(String(error)),
          );
        });
    };
    this.transportCloseListener = () => this.handleFatal(
      new Error('Terminal route pipe closed'),
    );
    this.controlFatalListener = error => this.handleControlFailure(error);
    this.controlStatusListener = status => {
      if (!status.remotelyControllable) {
        this.options.routeRegistry.close({
          scope: 'all',
          routeSessionId: null,
          routeConnectionId: null,
          reasonCode: 'authoritative_control_unavailable',
        });
      }
      this.emit('controlStatus', structuredClone(status));
    };
    this.options.transport.on('envelope', this.envelopeListener);
    this.options.transport.on('transportError', this.transportErrorListener);
    this.options.transport.on('close', this.transportCloseListener);
    this.options.runtimeAdapter.on('runtimeError', this.runtimeErrorListener);
    this.options.runtimeAdapter.on('runtimeEvent', this.runtimeEventListener);
    this.options.controlLifecycle?.on('fatal', this.controlFatalListener);
    this.options.controlLifecycle?.on(
      'controlStatus',
      this.controlStatusListener,
    );
    let startupPhase: TerminalIpcHostStartupPhaseV1 = 'runtime_adapter_start';
    try {
      // Runtime and its unique event stream must be ready before a route can
      // become dispatchable.
      await this.options.runtimeAdapter.start();
      this.options.eventStore.setBootstrap(
        this.options.runtimeAdapter.getEventStreamBootstrap(),
      );
      startupPhase = 'dispatcher_start';
      await this.options.dispatcher.start();
      startupPhase = 'route_transport_start';
      await this.options.transport.start();
      startupPhase = 'control_lifecycle_start';
      await this.options.controlLifecycle?.start(this.options.transport);
      if (
        !this.options.runtimeAdapter.isReady
        || !this.options.transport.isConnected
        || (this.options.controlLifecycle
          && !this.options.controlLifecycle.isReady
          && !this.options.controlLifecycle.allowsDeferredStart)
      ) {
        throw new Error('Terminal IPC Host dependencies are not ready');
      }
      startupPhase = 'readiness_publish';
      await this.options.onReady?.();
      startupPhase = 'readiness_verify';
      if (
        !this.options.runtimeAdapter.isReady
        || !this.options.transport.isConnected
        || (this.options.controlLifecycle
          && !this.options.controlLifecycle.isReady
          && !this.options.controlLifecycle.allowsDeferredStart)
      ) {
        throw new Error('Terminal IPC Host dependencies changed while publishing readiness');
      }
      this.started = true;
      this.options.dispatcher.onHostReady?.();
      this.emit('ready');
    } catch (error) {
      try {
        this.options.reportStartupFailure?.(error, startupPhase);
      } catch {
        // A bounded diagnostic must never replace the authoritative startup
        // failure or delay fail-closed teardown.
      }
      await this.stop('fatal_error', 'startup_failed').catch(() => undefined);
      throw error;
    }
  }

  stop(
    runtimeReason: 'host_stop' | 'desktop_quit' | 'fatal_error' = 'host_stop',
    routeReason = 'host_stop',
  ): Promise<void> {
    if (this.stopPromise) return this.stopPromise;
    this.stopPromise = this.performStop(runtimeReason, routeReason);
    return this.stopPromise;
  }

  private async performStop(
    runtimeReason: 'host_stop' | 'desktop_quit' | 'fatal_error',
    routeReason: string,
  ): Promise<void> {
    this.stopping = true;
    this.started = false;
    this.options.dispatcher.onHostNotReady?.();
    this.generationAbortController.abort();
    let firstError: unknown;
    this.detachListeners();
    // The readiness marker is a supervisor-facing lease. Revoke it before
    // tearing down either Pipe so a dead Host can never remain selectable.
    try {
      await settleWithin(
        Promise.resolve(this.options.onStopped?.()),
        TerminalIpcHostApp.CLEANUP_TIMEOUT_MS,
        'Terminal readiness revocation timed out',
      );
    } catch (error) {
      firstError = error;
    }
    try {
      this.options.routeRegistry.close({
        scope: 'all',
        routeSessionId: null,
        routeConnectionId: null,
        reasonCode: routeReason,
      });
    } catch (error) {
      firstError ??= error;
    }

    let controlStop = Promise.resolve();
    try {
      controlStop = Promise.resolve(this.options.controlLifecycle?.stop());
    } catch (error) {
      firstError ??= error;
    }
    // Abort the route transport before awaiting lifecycle shutdown. A Pipe
    // write whose callback never returns must not keep a revoked generation
    // alive or prevent the supervisor from receiving the fatal exit.
    try {
      this.options.transport.stop();
    } catch (error) {
      firstError ??= error;
    }

    let runtimeStop = Promise.resolve();
    try {
      runtimeStop = Promise.resolve(
        this.options.runtimeAdapter.stop(runtimeReason),
      );
    } catch (error) {
      firstError ??= error;
    }

    const inboundDrain = Promise.allSettled([
      ...this.inboundTasks,
      this.eventTail,
    ]).then(() => undefined);
    try {
      await settleWithin(
        Promise.allSettled([
          controlStop,
          runtimeStop,
          inboundDrain,
        ]).then(results => {
          const rejected = results.find(
            (result): result is PromiseRejectedResult =>
              result.status === 'rejected',
          );
          if (rejected) throw rejected.reason;
        }),
        TerminalIpcHostApp.CLEANUP_TIMEOUT_MS,
        'Terminal generation cleanup timed out',
      );
    } catch (error) {
      firstError ??= error;
    }
    // Registry closeAll above revokes all routes known at stop entry. Sweep
    // the Codec again only after every in-flight decode has drained: an attach
    // decode may have derived keys concurrently after the early revocation
    // but before observing the generation abort.
    try {
      this.options.routeCodec.closeAll();
    } catch (error) {
      firstError ??= error;
    }
    try {
      this.emit('close');
    } catch (error) {
      firstError ??= error;
    }
    if (firstError) throw firstError;
  }

  private async handleRuntimeEvent(
    raw: unknown,
    generation: number,
    signal: AbortSignal,
  ): Promise<void> {
    if (!this.isGenerationCurrent(generation, signal)) return;
    const appended = this.options.eventStore.append(raw);
    this.options.dispatcher.onRuntimeEvent?.();
    this.options.dispatcher.notifyGeneratedAssetMaterialized?.(appended.event);
    const registrations = this.options.routeRegistry.activeRegistrations();
    this.reportRuntimeEventTrace({
      stage: appended.status === 'duplicate'
        ? 'host_event_duplicate'
        : 'host_event_stored',
      eventId: appended.event.eventId,
      eventBytes: Buffer.byteLength(JSON.stringify(appended.event), 'utf8'),
      registrationCount: registrations.length,
      appendStatus: appended.status,
    });
    if (appended.status === 'duplicate') return;
    if (!this.options.routeCodec.encodeEvent) return;
    for (const registration of registrations) {
      try {
        if (!this.isGenerationCurrent(generation, signal)) return;
        const event = appended.status === 'accepted'
          ? this.runtimeEventEnvelope(appended.event, registration)
          : this.resyncRequiredEnvelope(appended.reason, appended.event, registration);
        const encoded = await this.options.routeCodec.encodeEvent(event, registration);
        if (!this.isGenerationCurrent(generation, signal)) return;
        await this.options.transport.send(encoded);
        this.reportRuntimeEventTrace({
          stage: 'host_event_sent',
          eventId: appended.event.eventId,
          routeSessionId: registration.routeSessionId,
          eventBytes: Buffer.byteLength(JSON.stringify(appended.event), 'utf8'),
        });
        if (appended.status === 'accepted') {
          this.trackCompletedTurnAssets(
            appended.event,
            registration,
            generation,
            signal,
          );
        }
      } catch (error) {
        if (!this.isGenerationCurrent(generation, signal)) return;
        this.options.routeRegistry.close({
          scope: 'route',
          routeSessionId: registration.routeSessionId,
          routeConnectionId: registration.routeConnectionId,
          reasonCode: 'event_delivery_failed',
        });
        this.emit('routeError', error instanceof Error ? error : new Error(String(error)));
      }
    }
  }

  private runtimeEventEnvelope(
    event: SafeDesktopRuntimeEventV1,
    registration: TerminalNetworkRouteRegistrationV1,
  ): MobileEventEnvelopeV1 {
    const envelope: MobileEventEnvelopeV1 = {
      v: 1,
      type: 'event',
      id: randomUUID(),
      event: 'desktop.runtime_event',
      payload: JSON.stringify(event),
      seq: Number.MAX_SAFE_INTEGER,
      ts: Date.now(),
    };
    MobileNetworkEnvelopeSchemaV1.parse(envelope);
    envelope.seq = this.options.routeRegistry.nextDesktopEnvelopeSequence(
      registration.routeSessionId,
      registration.routeConnectionId,
    );
    return envelope;
  }

  private trackCompletedTurnAssets(
    event: SafeDesktopRuntimeEventV1,
    registration: TerminalNetworkRouteRegistrationV1,
    generation: number,
    signal: AbortSignal,
  ): void {
    const task = (async (): Promise<void> => {
      try {
        const assetPayload = await this.options.dispatcher.publishCompletedTurnAssets(
          event,
          registration,
          signal,
        );
        if (!assetPayload || !this.isGenerationCurrent(generation, signal)) return;
        if (!this.options.routeCodec.encodeEvent) return;
        const assetEvent = this.threadAssetsEnvelope(assetPayload, registration);
        const encodedAssets = await this.options.routeCodec.encodeEvent(assetEvent, registration);
        if (!this.isGenerationCurrent(generation, signal)) return;
        await this.options.transport.send(encodedAssets);
        this.reportRuntimeEventTrace({
          stage: 'host_assets_sent',
          eventId: event.eventId,
          routeSessionId: registration.routeSessionId,
          assetCount: assetPayload.assets.length,
        });
      } catch (error) {
        if (!this.isGenerationCurrent(generation, signal)) return;
        this.reportRuntimeEventTrace({
          stage: 'host_asset_push_failed',
          eventId: event.eventId,
          routeSessionId: registration.routeSessionId,
          code: this.runtimeEventFailureCode(error),
        });
      }
    })();
    this.inboundTasks.add(task);
    void task.finally(() => {
      this.inboundTasks.delete(task);
    }).catch(() => undefined);
  }

  private threadAssetsEnvelope(
    payload: { threadId: string; turnId: string | null; assets: unknown[] },
    registration: TerminalNetworkRouteRegistrationV1,
  ): MobileEventEnvelopeV1 {
    const envelope: MobileEventEnvelopeV1 = {
      v: 1,
      type: 'event',
      id: randomUUID(),
      event: 'desktop.thread_assets',
      payload: JSON.stringify({
        schema: 'desktop-thread-assets-v1',
        ...payload,
      }),
      seq: Number.MAX_SAFE_INTEGER,
      ts: Date.now(),
    };
    MobileNetworkEnvelopeSchemaV1.parse(envelope);
    envelope.seq = this.options.routeRegistry.nextDesktopEnvelopeSequence(
      registration.routeSessionId,
      registration.routeConnectionId,
    );
    return envelope;
  }

  private reportRuntimeEventTrace(record: TerminalRuntimeEventTraceV1): void {
    try {
      this.options.reportRuntimeEventTrace?.(record);
      this.emit('runtimeEventTrace', structuredClone(record));
    } catch {
      // Sanitized diagnostics cannot acquire route or lifecycle authority.
    }
  }

  private runtimeEventId(raw: unknown): string {
    if (
      raw !== null
      && typeof raw === 'object'
      && !Array.isArray(raw)
      && typeof (raw as { eventId?: unknown }).eventId === 'string'
    ) {
      return (raw as { eventId: string }).eventId.slice(0, 256);
    }
    return 'unknown';
  }

  private runtimeEventBytes(raw: unknown): number | undefined {
    try {
      return Buffer.byteLength(JSON.stringify(raw), 'utf8');
    } catch {
      return undefined;
    }
  }

  private runtimeEventFailureCode(error: unknown): string {
    const candidate = (error as { code?: unknown } | null)?.code;
    if (typeof candidate === 'string' && /^[A-Z][A-Z0-9_]{1,63}$/.test(candidate)) {
      return candidate;
    }
    if (error instanceof Error) {
      return error.message
        .toUpperCase()
        .replace(/[^A-Z0-9_]+/g, '_')
        .replace(/^_+|_+$/g, '')
        .slice(0, 64) || 'RUNTIME_EVENT_REJECTED';
    }
    return 'RUNTIME_EVENT_REJECTED';
  }

  private resyncRequiredEnvelope(
    reason: 'stream_changed' | 'event_gap',
    event: SafeDesktopRuntimeEventV1,
    registration: TerminalNetworkRouteRegistrationV1,
  ): MobileEventEnvelopeV1 {
    const envelope: MobileEventEnvelopeV1 = {
      v: 1,
      type: 'event',
      id: randomUUID(),
      event: 'connection.resync_required',
      payload: JSON.stringify({
        reason,
        afterDesktopEventCursor: event.cursor,
      }),
      seq: Number.MAX_SAFE_INTEGER,
      ts: Date.now(),
    };
    MobileNetworkEnvelopeSchemaV1.parse(envelope);
    envelope.seq = this.options.routeRegistry.nextDesktopEnvelopeSequence(
      registration.routeSessionId,
      registration.routeConnectionId,
    );
    return envelope;
  }

  private trackInboundEnvelope(
    bytes: Buffer,
    generation: number,
    signal: AbortSignal,
  ): void {
    const task = this.handleEnvelope(bytes, generation, signal);
    this.inboundTasks.add(task);
    void task.finally(() => {
      this.inboundTasks.delete(task);
    }).catch(() => undefined);
  }

  private async handleEnvelope(
    bytes: Buffer,
    generation: number,
    signal: AbortSignal,
  ): Promise<void> {
    try {
      if (!this.isGenerationCurrent(generation, signal)) return;
      if (this.options.controlLifecycle?.handleEnvelope(bytes)) return;
      if (
        this.options.controlLifecycle
        && !this.options.controlLifecycle.isRemotelyControllable
      ) {
        throw new Error('AUTHORITATIVE_CONTROL_UNAVAILABLE');
      }
      const envelope = await this.options.routeCodec.decode(bytes);
      if (!this.isGenerationCurrent(generation, signal)) {
        if (envelope.type === 'route_establish') {
          this.revokeRegistration(
            envelope.registration,
            'host_generation_revoked',
          );
        }
        return;
      }
      if (envelope.type === 'route_establish') {
        try {
          this.options.routeRegistry.establish(envelope.registration);
          if (!this.isGenerationCurrent(generation, signal)) {
            this.revokeRegistration(
              envelope.registration,
              'host_generation_revoked',
            );
            return;
          }
          if (envelope.responseEnvelope) {
            await this.options.transport.send(envelope.responseEnvelope);
          }
        } catch (error) {
          // codec.decode has already derived and retained this route's keys.
          // Registry rejection or ACK delivery failure must roll them back.
          this.revokeRegistration(
            envelope.registration,
            'route_establish_failed',
          );
          throw error;
        }
        return;
      }
      if (envelope.type === 'route_close') {
        this.options.routeRegistry.close(envelope.close);
        return;
      }
      const generationFence: TerminalDispatchFenceV1 = {
        signal,
        isCurrent: () => this.isGenerationCurrent(generation, signal),
      };
      const responder: HostTransportResponderV1 = {
        respond: async response => {
          try {
            if (!this.isGenerationCurrent(generation, signal)) {
              throw generationRevokedError();
            }
            const encoded = await this.options.routeCodec.encodeResponse(
              response,
              envelope.context,
            );
            if (!this.isGenerationCurrent(generation, signal)) {
              throw generationRevokedError();
            }
            await this.options.transport.send(encoded);
          } catch (error) {
            // Encoding advances the route's outbound E2E sequence before the
            // transport write is confirmed. Any encode/write failure therefore
            // makes the route unusable and must synchronously revoke its keys.
            this.options.routeRegistry.close({
              scope: 'route',
              routeSessionId: envelope.context.routeSessionId,
              routeConnectionId: envelope.context.routeConnectionId,
              reasonCode: 'response_delivery_failed',
            });
            throw error;
          }
        },
      };
      await this.options.dispatcher.dispatchTerminalRequest(
        envelope.request,
        responder,
        envelope.context,
        generationFence,
      );
    } catch (error) {
      if (!this.isGenerationCurrent(generation, signal)) return;
      if (error instanceof TerminalRouteCodecRevocationErrorV1) {
        this.options.routeRegistry.close(error.close);
      }
      // A malformed/fenced/E2E-invalid envelope is a logical control failure.
      // It must not own or close the resident Bridge WebSocket.
      this.emit('routeError', error instanceof Error ? error : new Error(String(error)));
    }
  }

  private revokeRegistration(
    registration: TerminalNetworkRouteRegistrationV1,
    reasonCode: string,
  ): void {
    this.options.routeRegistry.close({
      scope: 'route',
      routeSessionId: registration.routeSessionId,
      routeConnectionId: registration.routeConnectionId,
      reasonCode,
    });
  }

  private isGenerationCurrent(
    generation: number,
    signal: AbortSignal,
  ): boolean {
    return !signal.aborted && generation === this.generation;
  }

  private handleRuntimeFailure(error: Error): void {
    this.beginFatalShutdown(
      'runtime',
      'TERMINAL_RUNTIME_UNAVAILABLE',
      'runtime_unavailable',
      error,
    );
    this.emit('runtimeUnavailable', error);
  }

  private handleFatal(error: Error): void {
    this.beginFatalShutdown(
      'route_transport',
      'TERMINAL_ROUTE_TRANSPORT_UNAVAILABLE',
      'route_transport_unavailable',
      error,
    );
    this.emit('transportUnavailable', error);
  }

  private handleControlFailure(error: Error): void {
    this.beginFatalShutdown(
      'control_lifecycle',
      'TERMINAL_CONTROL_LIFECYCLE_UNAVAILABLE',
      'control_lifecycle_unavailable',
      error,
    );
    this.emit('controlLifecycleUnavailable', error);
  }

  private beginFatalShutdown(
    source: TerminalIpcHostFatalSourceV1,
    code: TerminalIpcHostFatalV1['code'],
    routeReason: string,
    error: Error,
  ): void {
    // Startup failures are owned by start()'s fail-closed cleanup. Once ready,
    // any loss of either mandatory Pipe is terminal for this generation.
    if (!this.started || this.stopping || this.fatalShutdown) return;
    const fatal: TerminalIpcHostFatalV1 = { source, code, error };
    this.fatalShutdown = (async () => {
      try {
        await this.stop('fatal_error', routeReason);
      } catch (cleanupError) {
        fatal.cleanupError = cleanupError instanceof Error
          ? cleanupError
          : new Error(String(cleanupError));
      }
      // Emitted only after readiness revocation and best-effort teardown.
      // The managed CLI turns this into a non-zero process exit so its
      // supervisor can create a fresh bootstrap generation.
      this.emit('fatal', fatal);
    })();
    void this.fatalShutdown.catch(() => undefined);
  }

  private detachListeners(): void {
    if (this.envelopeListener) this.options.transport.off('envelope', this.envelopeListener);
    if (this.transportErrorListener) {
      this.options.transport.off('transportError', this.transportErrorListener);
    }
    if (this.transportCloseListener) {
      this.options.transport.off('close', this.transportCloseListener);
    }
    if (this.runtimeErrorListener) {
      this.options.runtimeAdapter.off('runtimeError', this.runtimeErrorListener);
    }
    if (this.runtimeEventListener) {
      this.options.runtimeAdapter.off('runtimeEvent', this.runtimeEventListener);
    }
    if (this.controlFatalListener) {
      this.options.controlLifecycle?.off('fatal', this.controlFatalListener);
    }
    if (this.controlStatusListener) {
      this.options.controlLifecycle?.off(
        'controlStatus',
        this.controlStatusListener,
      );
    }
    this.envelopeListener = undefined;
    this.transportErrorListener = undefined;
    this.runtimeErrorListener = undefined;
    this.runtimeEventListener = undefined;
    this.transportCloseListener = undefined;
    this.controlFatalListener = undefined;
    this.controlStatusListener = undefined;
  }
}

function generationRevokedError(): Error {
  const error = new Error('HOST_GENERATION_REVOKED');
  (error as Error & { code?: string }).code = 'HOST_GENERATION_REVOKED';
  return error;
}

async function settleWithin<T>(
  promise: Promise<T>,
  timeoutMs: number,
  message: string,
): Promise<T> {
  let timer: NodeJS.Timeout | undefined;
  try {
    return await Promise.race([
      promise,
      new Promise<T>((_resolve, reject) => {
        timer = setTimeout(() => reject(new Error(message)), timeoutMs);
        timer.unref?.();
      }),
    ]);
  } finally {
    if (timer) clearTimeout(timer);
  }
}

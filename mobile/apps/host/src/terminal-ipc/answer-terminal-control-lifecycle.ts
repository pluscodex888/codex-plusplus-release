import {
  createPrivateKey,
  KeyObject,
  randomUUID,
  sign,
} from 'node:crypto';
import { EventEmitter } from 'node:events';
import { hostname } from 'node:os';
import {
  decodeTerminalRouteEnvelopeV1,
  encodeTerminalRouteEnvelopeV1,
  TerminalRouteKindV1,
  type AuthoritativeControlStatusV1,
  type DesktopControlStateV1,
  type TerminalRouteEnvelopeV1,
} from '@codex-mobile/protocol';
import {
  AnswerAuthorizationError,
  AnswerAuthorizationIpcClient,
  type AnswerAuthorizationSnapshotV1,
} from './answer-authorization-ipc-client.js';
import type { TerminalRoutePipeTransport } from './terminal-route-transport.js';
import { answerNetworkFetch } from './answer-network-fetch.js';

const UUID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const POSITIVE_U64 = /^[1-9][0-9]{0,19}$/;
const MAX_U64 = (1n << 64n) - 1n;
const BASE64URL_TOKEN = /^[A-Za-z0-9_-]{43,128}$/;
const SHA256 = /^[0-9a-f]{64}$/;
const MAX_ANSWER_RESPONSE_BYTES = 64 * 1024;
const MAX_CONTROL_STATUS_VALIDITY_MS = 65_000n;
const MAX_CONTROL_STATUS_FUTURE_SKEW_MS = 10_000n;
export const DEFAULT_ATTACH_ACK_TIMEOUT_MS = 120_000;
const MAX_LIFECYCLE_TIMING_MS = 180_000;

export interface AnswerTerminalBindingV1 {
  deviceId: string;
  agentInstanceId: string;
  ownershipRevision: string;
  credentialVersion: string;
  identityPublicKey: string;
}

interface AnswerTerminalDeviceV1 extends AnswerTerminalBindingV1 {
  displayName: string;
  computerName?: string;
  metadataRevision: string;
  state: string;
  boundAtMs: string;
}

interface AnswerTerminalTicketV1 {
  ticket: string;
  expiresAtMs: number;
  deviceId: string;
  ownershipRevision: string;
  credentialVersion: string;
}

export interface AnswerTerminalControlLifecycleOptions {
  authorization: AnswerAuthorizationIpcClient;
  agentInstanceId: string;
  identityPrivateKey: string | Buffer | KeyObject;
  displayName?: string;
  computerName?: string;
  fetcher?: typeof fetch;
  now?: () => number;
  idFactory?: () => string;
  heartbeatIntervalMs?: number;
  ticketRenewBeforeMs?: number;
  attachAckTimeoutMs?: number;
  httpTimeoutMs?: number;
  retryDelaysMs?: readonly number[];
  /**
   * Production managed Hosts stay resident while a transient Answer outage
   * prevents the initial control-ticket attach.  The control plane remains
   * unavailable until attach succeeds, but the Host process itself is not
   * treated as dead.
   */
  residentRetry?: boolean;
  createDesktopControlState?(
    controlStateSequence: bigint,
  ): DesktopControlStateV1;
  reportAuthoritativeControlStatus?(
    status: AuthoritativeControlStatusV1,
  ): Promise<void>;
  reportControlExchangeDiagnostic?(
    diagnostic: AnswerTerminalControlExchangeDiagnosticV1,
  ): void;
}

export interface AnswerTerminalControlExchangeDiagnosticV1 {
  kind: 'attach' | 'heartbeat' | 'status' | 'answer_api';
  event:
    | 'await_started'
    | 'transport_send_ok'
    | 'transport_send_failed'
    | 'ack_timeout'
    | 'ack_ignored_route_mismatch'
    | 'ack_rejected_envelope'
    | 'ack_rejected_status'
    | 'ack_accepted'
    | 'authoritative_status_expired'
    | 'reattach_started'
    | 'reattach_failed'
    | 'reattach_succeeded'
    | 'request_failed';
  endpoint?: 'devices' | 'bind_challenge' | 'bind' | 'control_ticket';
  httpStatus?: number;
}

interface AcceptedControlAcknowledgementV1 {
  connectionEpoch: bigint;
  status: AuthoritativeControlStatusV1;
}

interface PendingControlAcknowledgement {
  kind: 'attach' | 'heartbeat';
  routeId: string;
  sequence: bigint;
  expectedConnectionEpoch: bigint | null;
  expectedDesktopControlState: DesktopControlStateV1;
  resolve: (acknowledgement: AcceptedControlAcknowledgementV1) => void;
  reject: (error: Error) => void;
  timer: NodeJS.Timeout;
}

interface AnswerAuthorizationFenceV1 {
  siteBaseURL: string;
  answerUserId: string;
  authGeneration: string;
}

export class AnswerTerminalControlError extends Error {
  constructor(
    public readonly code:
      | 'ANSWER_CONTROL_ABORTED'
      | 'ANSWER_CONTROL_PROTOCOL_INVALID'
      | 'ANSWER_CONTROL_REQUEST_FAILED'
      | 'ANSWER_CONTROL_DEVICE_FENCE_FAILED'
      | 'ANSWER_CONTROL_ATTACH_FAILED',
    public readonly transient = false,
  ) {
    super(code);
    this.name = 'AnswerTerminalControlError';
  }
}

/**
 * Host-owned terminal control plane:
 * Answer device binding -> one-time desktop ticket -> raw route attach ->
 * 20-second presence heartbeat on the consumed long-lived authorization.
 *
 * The Bridge remains a byte tunnel. Account and authorization generation
 * fencing stays on the dedicated local authorization Pipe.
 */
export class AnswerTerminalControlLifecycle extends EventEmitter {
  private readonly identityPrivateKey: KeyObject;
  private readonly identityPublicKey: string;
  private readonly fetcher: typeof fetch;
  private readonly now: () => number;
  private readonly idFactory: () => string;
  private readonly heartbeatIntervalMs: number;
  private readonly attachAckTimeoutMs: number;
  private readonly httpTimeoutMs: number;
  private readonly retryDelaysMs: readonly number[];
  private readonly residentRetry: boolean;
  private readonly abortController = new AbortController();
  private binding: AnswerTerminalBindingV1 | null = null;
  private transport: TerminalRoutePipeTransport | null = null;
  private pendingControlAcknowledgement:
    PendingControlAcknowledgement | null = null;
  private heartbeatTask: Promise<void> | null = null;
  private residentStartTask: Promise<void> | null = null;
  private controlStatusExpiryTimer: NodeJS.Timeout | null = null;
  private attachRouteId = '';
  private connectionEpoch = 0n;
  private nextSequence = 1n;
  private nextControlStateSequence = 1n;
  private lastObservationSequence = 0n;
  private remotelyControllable = false;
  private authoritativeStatusValidUntilMs = 0;
  private prepared = false;
  private started = false;
  private stopping = false;
  private fatalEmitted = false;

  private readonly authorizationUnavailableListener = (error: Error): void => {
    this.fail(error);
  };

  constructor(private readonly options: AnswerTerminalControlLifecycleOptions) {
    super();
    if (!UUID.test(options.agentInstanceId)) {
      throw new Error('Answer terminal agent instance ID is invalid');
    }
    this.identityPrivateKey = options.identityPrivateKey instanceof KeyObject
      ? options.identityPrivateKey
      : createPrivateKey(options.identityPrivateKey);
    if (this.identityPrivateKey.asymmetricKeyType !== 'ed25519') {
      throw new Error('Answer terminal identity private key must be Ed25519');
    }
    const jwk = this.identityPrivateKey.export({ format: 'jwk' });
    if (typeof jwk.x !== 'string') {
      throw new Error('Answer terminal identity public key is unavailable');
    }
    const publicBytes = Buffer.from(jwk.x, 'base64url');
    if (publicBytes.byteLength !== 32) {
      throw new Error('Answer terminal identity public key is invalid');
    }
    this.identityPublicKey = publicBytes.toString('base64');
    publicBytes.fill(0);
    this.fetcher = options.fetcher ?? answerNetworkFetch;
    this.now = options.now ?? Date.now;
    this.idFactory = options.idFactory ?? randomUUID;
    this.heartbeatIntervalMs = options.heartbeatIntervalMs ?? 20_000;
    // The attach/heartbeat ACK crosses the desktop pipe, gateway and Answer
    // route.  It is a bounded network transaction, not a process liveness
    // lease.  Keep the bound comfortably above the observed business window;
    // actual pipe/socket close events still fail immediately.
    this.attachAckTimeoutMs = options.attachAckTimeoutMs
      ?? DEFAULT_ATTACH_ACK_TIMEOUT_MS;
    this.httpTimeoutMs = options.httpTimeoutMs ?? 10_000;
    // Authorization outages are normally longer than a single heartbeat.
    // Keep the managed Host resident, but avoid hammering Answer while the
    // control-ticket issuer is unavailable.  The final delay is deliberately
    // bounded at one minute; explicit test schedules can still inject 0 ms.
    this.retryDelaysMs = options.retryDelaysMs ?? [
      1_000,
      2_000,
      5_000,
      15_000,
      30_000,
      60_000,
    ];
    this.residentRetry = options.residentRetry === true;
    for (const value of [
      this.heartbeatIntervalMs,
      this.attachAckTimeoutMs,
      this.httpTimeoutMs,
      ...this.retryDelaysMs,
    ]) {
      if (
        !Number.isSafeInteger(value)
        || value < 0
        || value > MAX_LIFECYCLE_TIMING_MS
      ) {
        throw new Error('Answer terminal lifecycle timing is invalid');
      }
    }
    if (
      this.heartbeatIntervalMs < 1
      || this.attachAckTimeoutMs < 1
      || this.httpTimeoutMs < 1
    ) {
      throw new Error('Answer terminal lifecycle timing is invalid');
    }
  }

  get isReady(): boolean {
    return this.started
      && this.binding !== null
      && this.transport?.isConnected === true
      && this.connectionEpoch > 0n
      && this.authoritativeStatusValidUntilMs > this.now();
  }

  /** The Host may publish runtime readiness before remote control attaches. */
  get allowsDeferredStart(): boolean {
    return this.residentRetry;
  }

  get boundDeviceId(): string {
    return this.binding?.deviceId ?? '';
  }

  get isRemotelyControllable(): boolean {
    return this.isReady && this.remotelyControllable;
  }

  async prepare(): Promise<AnswerTerminalBindingV1> {
    if (this.prepared || this.stopping) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_DEVICE_FENCE_FAILED',
      );
    }
    this.options.authorization.on(
      'authorizationUnavailable',
      this.authorizationUnavailableListener,
    );
    try {
      await this.options.authorization.start();
      const initialAuthorization =
        await this.options.authorization.getAuthorization();
      clearSnapshotReference(initialAuthorization);
      let bindCommandId = '';
      const binding = await this.withTransientRetry(() =>
        this.ensureBinding(() => {
          bindCommandId ||= this.createCommandId();
          return bindCommandId;
        }));
      this.binding = cloneBinding(binding);
      this.prepared = true;
      return cloneBinding(binding);
    } catch (error) {
      await this.stop();
      throw stableControlError(error);
    }
  }

  async start(transport: TerminalRoutePipeTransport): Promise<void> {
    if (!this.prepared || !this.binding || this.started || this.stopping) {
      throw new AnswerTerminalControlError('ANSWER_CONTROL_ATTACH_FAILED');
    }
    this.transport = transport;
    if (this.residentRetry) {
      this.started = true;
      this.residentStartTask = this.startResidentControlLoop();
      return;
    }
    try {
      const ticketCommandId = this.createCommandId();
      const ticket = await this.withTransientRetry(
        () => this.createDesktopTicket(ticketCommandId),
      );
      const epoch = await this.attachDesktop(ticket);
      if (ticket.expiresAtMs <= this.now()) {
        throw new AnswerTerminalControlError(
          'ANSWER_CONTROL_ATTACH_FAILED',
        );
      }
      this.connectionEpoch = epoch;
      this.started = true;
      this.heartbeatTask = this.runHeartbeatLoop();
    } catch (error) {
      throw stableControlError(error, 'ANSWER_CONTROL_ATTACH_FAILED');
    }
  }

  /**
   * Consumes only the private desktop attach/heartbeat ACK. Mobile route
   * envelopes are left untouched for the E2E route codec.
   */
  handleEnvelope(bytes: Uint8Array): boolean {
    const pending = this.pendingControlAcknowledgement;
    if (!pending) return false;
    let envelope: TerminalRouteEnvelopeV1;
    try {
      envelope = decodeTerminalRouteEnvelopeV1(bytes);
    } catch {
      return false;
    }
    if (envelope.kind !== TerminalRouteKindV1.ack) {
      return false;
    }
    if (envelope.routeId !== pending.routeId) {
      this.reportControlExchangeDiagnostic({
        kind: pending.kind,
        event: 'ack_ignored_route_mismatch',
      });
      return false;
    }
    const connectionEpochIsValid = pending.kind === 'attach'
      ? envelope.connectionEpoch > 0n
      : envelope.connectionEpoch === pending.expectedConnectionEpoch;
    if (
      !this.binding
      || envelope.deviceId !== this.binding.deviceId
      || envelope.sequence !== pending.sequence
      || !connectionEpochIsValid
      || envelope.answerControlTicket !== ''
      || envelope.opaquePayload.byteLength !== 0
      || envelope.ownershipRevision !== ''
      || envelope.credentialVersion !== ''
      || envelope.authorizationExpiresAtMs !== 0n
      || envelope.mobileClientInstanceId !== ''
      || envelope.routeConnectionId !== ''
      || envelope.authorizationProfile !== ''
      || envelope.desktopBindId !== ''
      || envelope.desktopControlState !== undefined
      || envelope.authoritativeControlStatus === undefined
    ) {
      this.reportControlExchangeDiagnostic({
        kind: pending.kind,
        event: 'ack_rejected_envelope',
      });
      clearTimeout(pending.timer);
      this.pendingControlAcknowledgement = null;
      pending.reject(new AnswerTerminalControlError(
        'ANSWER_CONTROL_ATTACH_FAILED',
      ));
      return true;
    }
    let status: AuthoritativeControlStatusV1;
    try {
      status = validateAuthoritativeControlStatus(
        envelope.authoritativeControlStatus,
        pending.expectedDesktopControlState,
        this.lastObservationSequence,
        BigInt(this.now()),
      );
    } catch {
      this.reportControlExchangeDiagnostic({
        kind: pending.kind,
        event: 'ack_rejected_status',
      });
      clearTimeout(pending.timer);
      this.pendingControlAcknowledgement = null;
      pending.reject(new AnswerTerminalControlError(
        'ANSWER_CONTROL_ATTACH_FAILED',
      ));
      return true;
    }
    clearTimeout(pending.timer);
    this.pendingControlAcknowledgement = null;
    this.reportControlExchangeDiagnostic({
      kind: pending.kind,
      event: 'ack_accepted',
    });
    pending.resolve({
      connectionEpoch: envelope.connectionEpoch,
      status,
    });
    return true;
  }

  async stop(): Promise<void> {
    if (this.stopping) return;
    this.stopping = true;
    this.started = false;
    this.abortController.abort();
    this.clearControlStatusExpiryTimer();
    this.rejectPendingControlAcknowledgement(
      new AnswerTerminalControlError('ANSWER_CONTROL_ABORTED'),
    );
    this.options.authorization.off(
      'authorizationUnavailable',
      this.authorizationUnavailableListener,
    );
    this.options.authorization.stop();
    const heartbeatTask = this.heartbeatTask;
    this.heartbeatTask = null;
    const residentStartTask = this.residentStartTask;
    this.residentStartTask = null;
    await heartbeatTask?.catch(() => undefined);
    await residentStartTask?.catch(() => undefined);
    this.clearControlState();
  }

  private async startResidentControlLoop(): Promise<void> {
    let attempt = 0;
    while (!this.stopping && !this.abortController.signal.aborted) {
      try {
        const ticketCommandId = this.createCommandId();
        const ticket = await this.withTransientRetry(
          () => this.createDesktopTicket(ticketCommandId),
        );
        const epoch = await this.attachDesktop(ticket);
        if (ticket.expiresAtMs <= this.now()) {
          throw new AnswerTerminalControlError(
            'ANSWER_CONTROL_ATTACH_FAILED',
          );
        }
        this.connectionEpoch = epoch;
        this.heartbeatTask = this.runHeartbeatLoop();
        return;
      } catch (error) {
        const failure = stableControlError(
          error,
          'ANSWER_CONTROL_ATTACH_FAILED',
        );
        if (
          this.stopping
          || this.abortController.signal.aborted
          || !(failure instanceof AnswerTerminalControlError)
          || (!failure.transient
            && !(
              this.residentRetry
              && failure.code === 'ANSWER_CONTROL_REQUEST_FAILED'
            ))
        ) {
          this.fail(failure);
          return;
        }
        this.connectionEpoch = 0n;
        this.attachRouteId = '';
        this.reportControlExchangeDiagnostic({
          kind: 'heartbeat',
          event: 'reattach_failed',
        });
        const retryDelayMs = this.retryDelayForAttempt(attempt);
        attempt += 1;
        await cancellableDelay(retryDelayMs, this.abortController.signal);
      }
    }
  }

  private retryDelayForAttempt(attempt: number): number {
    if (this.retryDelaysMs.length > 0) {
      return this.retryDelaysMs[Math.min(attempt, this.retryDelaysMs.length - 1)];
    }
    return Math.min(60_000, 1_000 * (2 ** Math.min(attempt, 6)));
  }

  private async ensureBinding(
    getBindCommandId: () => string,
  ): Promise<AnswerTerminalBindingV1> {
    const list = await this.requestJson('/terminal-control/devices', 'GET');
    if (
      !isRecord(list)
      || !hasExactKeys(list, ['devices'])
      || !Array.isArray(list.devices)
      || list.devices.length > 1_024
    ) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_PROTOCOL_INVALID',
      );
    }
    const devices = list.devices.map(parseDevice);
    const matches = devices.filter(device =>
      device.agentInstanceId === this.options.agentInstanceId);
    if (matches.length > 1) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_DEVICE_FENCE_FAILED',
      );
    }
    if (matches.length === 1) {
      return this.requireUsableBinding(matches[0]);
    }
    return this.bindDevice(getBindCommandId());
  }

  private async bindDevice(
    commandId: string,
  ): Promise<AnswerTerminalBindingV1> {
    const challengeValue = await this.requestJson(
      '/terminal-control/devices/bind-challenge',
      'POST',
      { agent_instance_id: this.options.agentInstanceId },
    );
    const challenge = parseChallenge(challengeValue, this.now());
    const authorization = await this.options.authorization.getAuthorization();
    const ownerUserId = authorization.answerUserId;
    clearSnapshotReference(authorization);
    const transcript = [
      'terminal-control-bind-v1',
      challenge.challengeId,
      ownerUserId,
      this.options.agentInstanceId,
      commandId,
    ].join('\n');
    const signature = sign(
      null,
      Buffer.from(transcript, 'utf8'),
      this.identityPrivateKey,
    ).toString('base64');
    const value = await this.requestJson(
      '/terminal-control/devices/bind',
      'POST',
      {
        challenge_id: challenge.challengeId,
        agent_instance_id: this.options.agentInstanceId,
        identity_public_key: this.identityPublicKey,
        challenge_signature: signature,
        display_name: this.options.displayName ?? 'Codex汉化增强版',
        computer_name: this.reportedComputerName(),
        command_id: commandId,
      },
    );
    return this.requireUsableBinding(parseDevice(value));
  }

  private requireUsableBinding(
    device: AnswerTerminalDeviceV1,
  ): AnswerTerminalBindingV1 {
    if (
      device.agentInstanceId !== this.options.agentInstanceId
      || device.identityPublicKey !== this.identityPublicKey
      || device.state !== 'active'
    ) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_DEVICE_FENCE_FAILED',
      );
    }
    return {
      deviceId: device.deviceId,
      agentInstanceId: device.agentInstanceId,
      ownershipRevision: device.ownershipRevision,
      credentialVersion: device.credentialVersion,
      identityPublicKey: device.identityPublicKey,
    };
  }

  private async createDesktopTicket(
    commandId: string,
  ): Promise<AnswerTerminalTicketV1> {
    const binding = this.binding;
    if (!binding) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_DEVICE_FENCE_FAILED',
      );
    }
    const authorization = await this.options.authorization.getAuthorization();
    const ownerUserId = authorization.answerUserId;
    clearSnapshotReference(authorization);
    const transcript = [
      'terminal-control-ticket-v1',
      binding.deviceId,
      ownerUserId,
      'desktop',
      commandId,
      binding.ownershipRevision,
    ].join('\n');
    const proof = sign(
      null,
      Buffer.from(transcript, 'utf8'),
      this.identityPrivateKey,
    ).toString('base64');
    const value = await this.requestJson(
      `/terminal-control/devices/${encodeURIComponent(
        binding.deviceId,
      )}/control-ticket`,
      'POST',
      {
        client_role: 'desktop',
        expected_ownership_revision: binding.ownershipRevision,
        agent_instance_id: this.options.agentInstanceId,
        proof,
        command_id: commandId,
        computer_name: this.reportedComputerName(),
      },
    );
    const ticket = parseTicket(value, this.now());
    if (
      ticket.deviceId !== binding.deviceId
      || ticket.ownershipRevision !== binding.ownershipRevision
      || ticket.credentialVersion !== binding.credentialVersion
    ) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_DEVICE_FENCE_FAILED',
      );
    }
    return ticket;
  }

  private reportedComputerName(): string {
    return (this.options.computerName ?? hostname())
      .replace(/[\u0000-\u001f\u007f]/g, '')
      .trim()
      .slice(0, 255);
  }

  private async attachDesktop(ticket: AnswerTerminalTicketV1): Promise<bigint> {
    const transport = this.transport;
    const binding = this.binding;
    if (!transport?.isConnected || !binding) {
      throw new AnswerTerminalControlError('ANSWER_CONTROL_ATTACH_FAILED');
    }
    const routeId = this.createCommandId();
    const sequence = this.nextSequence++;
    const desktopControlState = this.createDesktopControlState();
    this.attachRouteId = routeId;
    const acknowledgement = this.createControlAcknowledgement(
      'attach',
      routeId,
      sequence,
      null,
      desktopControlState,
    );
    let ticketValue = ticket.ticket;
    try {
      const envelope = encodeControlEnvelope({
        kind: TerminalRouteKindV1.attach,
        routeId,
        deviceId: binding.deviceId,
        answerControlTicket: ticketValue,
        connectionEpoch: 0n,
        sequence,
        desktopControlState,
      });
      ticketValue = '';
      ticket.ticket = '';
      const accepted = await this.sendAndAwaitControlAcknowledgement(
        transport,
        envelope,
        acknowledgement,
      );
      await this.reportAuthoritativeControlStatus(accepted.status);
      return accepted.connectionEpoch;
    } catch (error) {
      ticketValue = '';
      ticket.ticket = '';
      const pending = this.pendingControlAcknowledgement;
      if (pending?.routeId === routeId) {
        this.rejectPendingControlAcknowledgement(
          new AnswerTerminalControlError(
            'ANSWER_CONTROL_ATTACH_FAILED',
          ),
        );
      }
      void acknowledgement.catch(() => undefined);
      throw stableControlError(error, 'ANSWER_CONTROL_ATTACH_FAILED');
    }
  }

  private async runHeartbeatLoop(): Promise<void> {
    try {
      while (!this.abortController.signal.aborted) {
        await cancellableDelay(
          this.heartbeatIntervalMs,
          this.abortController.signal,
        );
        if (this.abortController.signal.aborted) return;
        // The already-consumed desktop ticket and connection epoch fence this
        // generation. A heartbeat carries no Answer credential, so a normal
        // web-token refresh must not terminate an otherwise healthy Host.
        // Account and scope remain checked by every Answer API operation.
        const binding = this.binding;
        const transport = this.transport;
        if (!binding || !transport?.isConnected) {
          throw new AnswerTerminalControlError(
            'ANSWER_CONTROL_ATTACH_FAILED',
          );
        }
        const sequence = this.nextSequence++;
        const desktopControlState = this.createDesktopControlState();
        const acknowledgement = this.createControlAcknowledgement(
          'heartbeat',
          this.attachRouteId,
          sequence,
          this.connectionEpoch,
          desktopControlState,
        );
        try {
          const envelope = encodeControlEnvelope({
            kind: TerminalRouteKindV1.heartbeat,
            routeId: this.attachRouteId,
            deviceId: binding.deviceId,
            answerControlTicket: '',
            connectionEpoch: this.connectionEpoch,
            sequence,
            desktopControlState,
          });
          const accepted = await this.sendAndAwaitControlAcknowledgement(
            transport,
            envelope,
            acknowledgement,
          );
          await this.reportAuthoritativeControlStatus(accepted.status);
        } catch (error) {
          this.rejectPendingControlAcknowledgement(
            new AnswerTerminalControlError(
              'ANSWER_CONTROL_ATTACH_FAILED',
              true,
            ),
          );
          void acknowledgement.catch(() => undefined);
          const failure = stableControlError(
            error,
            'ANSWER_CONTROL_ATTACH_FAILED',
          );
          if (
            failure instanceof AnswerTerminalControlError
            && failure.transient
          ) {
            await this.reattachAfterTransientControlFailure();
            continue;
          }
          throw failure;
        }
      }
    } catch (error) {
      if (!this.stopping && !this.abortController.signal.aborted) {
        this.fail(error);
      }
    }
  }

  private createControlAcknowledgement(
    kind: PendingControlAcknowledgement['kind'],
    routeId: string,
    sequence: bigint,
    expectedConnectionEpoch: bigint | null,
    expectedDesktopControlState: DesktopControlStateV1,
  ): Promise<AcceptedControlAcknowledgementV1> {
    if (this.pendingControlAcknowledgement) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_ATTACH_FAILED',
      );
    }
    const acknowledgement =
      new Promise<AcceptedControlAcknowledgementV1>((resolve, reject) => {
      const timer = setTimeout(() => {
        const pending = this.pendingControlAcknowledgement;
        if (
          !pending
          || pending.routeId !== routeId
          || pending.sequence !== sequence
        ) {
          return;
        }
        this.pendingControlAcknowledgement = null;
        this.reportControlExchangeDiagnostic({
          kind,
          event: 'ack_timeout',
        });
        reject(new AnswerTerminalControlError(
          'ANSWER_CONTROL_ATTACH_FAILED',
          true,
        ));
      }, this.attachAckTimeoutMs);
      timer.unref?.();
      this.pendingControlAcknowledgement = {
        kind,
        routeId,
        sequence,
        expectedConnectionEpoch,
        expectedDesktopControlState,
        resolve,
        reject,
        timer,
      };
    });
    this.reportControlExchangeDiagnostic({
      kind,
      event: 'await_started',
    });
    // The Pipe write can itself stall. Mark the ACK promise handled
    // immediately; sendAndAwaitControlAcknowledgement still observes the
    // original rejection through Promise.all.
    void acknowledgement.catch(() => undefined);
    return acknowledgement;
  }

  private async sendAndAwaitControlAcknowledgement(
    transport: TerminalRoutePipeTransport,
    envelope: Uint8Array,
    acknowledgement: Promise<AcceptedControlAcknowledgementV1>,
  ): Promise<AcceptedControlAcknowledgementV1> {
    const kind = this.pendingControlAcknowledgement?.kind ?? 'attach';
    const send = Promise.resolve()
      .then(() => transport.send(envelope))
      .then(
        () => {
          this.reportControlExchangeDiagnostic({
            kind,
            event: 'transport_send_ok',
          });
        },
        error => {
          this.reportControlExchangeDiagnostic({
            kind,
            event: 'transport_send_failed',
          });
          throw error instanceof AnswerAuthorizationError
            || error instanceof AnswerTerminalControlError
            ? error
            : new AnswerTerminalControlError(
              'ANSWER_CONTROL_ATTACH_FAILED',
              true,
            );
        },
      );
    const exchange = Promise.all([send, acknowledgement])
      .then(([, accepted]) => accepted);
    let timer: NodeJS.Timeout | undefined;
    try {
      return await Promise.race([
        exchange,
        new Promise<AcceptedControlAcknowledgementV1>((_resolve, reject) => {
          timer = setTimeout(() => reject(
            new AnswerTerminalControlError(
              'ANSWER_CONTROL_ATTACH_FAILED',
              true,
            ),
          ), this.attachAckTimeoutMs);
          timer.unref?.();
        }),
      ]);
    } finally {
      if (timer) clearTimeout(timer);
    }
  }

  private rejectPendingControlAcknowledgement(error: Error): void {
    const pending = this.pendingControlAcknowledgement;
    this.pendingControlAcknowledgement = null;
    if (!pending) return;
    clearTimeout(pending.timer);
    pending.reject(error);
  }

  private armControlStatusExpiry(validUntilMs: number): void {
    this.clearControlStatusExpiryTimer();
    this.authoritativeStatusValidUntilMs = validUntilMs;
    const schedule = (): void => {
      if (
        this.stopping
        || this.abortController.signal.aborted
        || this.authoritativeStatusValidUntilMs !== validUntilMs
      ) {
        return;
      }
      const remainingMs = validUntilMs - this.now();
      if (remainingMs <= 0) {
        this.controlStatusExpiryTimer = null;
        this.authoritativeStatusValidUntilMs = 0;
        this.remotelyControllable = false;
        this.reportControlExchangeDiagnostic({
          kind: 'status',
          event: 'authoritative_status_expired',
        });
        return;
      }
      this.controlStatusExpiryTimer = setTimeout(
        schedule,
        Math.min(remainingMs, 60_000),
      );
      this.controlStatusExpiryTimer.unref?.();
    };
    schedule();
  }

  private async reattachAfterTransientControlFailure(): Promise<void> {
    this.clearControlStatusExpiryTimer();
    this.authoritativeStatusValidUntilMs = 0;
    this.remotelyControllable = false;
    this.connectionEpoch = 0n;
    this.attachRouteId = '';
    let attempt = 0;
    while (!this.stopping && !this.abortController.signal.aborted) {
      const binding = this.binding;
      const transport = this.transport;
      if (!binding || !transport?.isConnected) {
        throw new AnswerTerminalControlError(
          'ANSWER_CONTROL_ATTACH_FAILED',
        );
      }
      this.reportControlExchangeDiagnostic({
        kind: 'heartbeat',
        event: 'reattach_started',
      });
      try {
        const ticketCommandId = this.createCommandId();
        const ticket = await this.withTransientRetry(
          () => this.createDesktopTicket(ticketCommandId),
        );
        this.connectionEpoch = await this.attachDesktop(ticket);
        this.reportControlExchangeDiagnostic({
          kind: 'heartbeat',
          event: 'reattach_succeeded',
        });
        return;
      } catch (error) {
        const failure = stableControlError(
          error,
          'ANSWER_CONTROL_ATTACH_FAILED',
        );
        if (
          !(failure instanceof AnswerTerminalControlError)
          || !failure.transient
        ) {
          throw failure;
        }
        this.reportControlExchangeDiagnostic({
          kind: 'heartbeat',
          event: 'reattach_failed',
        });
        const retryDelayMs = this.retryDelayForAttempt(attempt);
        attempt += 1;
        await cancellableDelay(retryDelayMs, this.abortController.signal);
      }
    }
  }

  private clearControlStatusExpiryTimer(): void {
    if (this.controlStatusExpiryTimer) {
      clearTimeout(this.controlStatusExpiryTimer);
      this.controlStatusExpiryTimer = null;
    }
  }

  private reportControlExchangeDiagnostic(
    diagnostic: AnswerTerminalControlExchangeDiagnosticV1,
  ): void {
    try {
      this.options.reportControlExchangeDiagnostic?.(diagnostic);
    } catch {
      // Diagnostics never acquire lifecycle authority.
    }
  }

  private async requestJson(
    relativePath: string,
    method: 'GET' | 'POST',
    body?: Record<string, unknown>,
  ): Promise<unknown> {
    let authorization = await this.options.authorization.getAuthorization();
    let authorizationFence = captureAuthorizationFence(authorization);
    let attempt: { status: number; value: unknown };
    try {
      attempt = await this.fetchJsonAttempt(
        authorization,
        relativePath,
        method,
        body,
      );
    } finally {
      clearSnapshotReference(authorization);
    }
    if (attempt.status === 401) {
      authorization = await this.options.authorization.refreshAuthorization();
      authorizationFence = captureAuthorizationFence(authorization);
      try {
        attempt = await this.fetchJsonAttempt(
          authorization,
          relativePath,
          method,
          body,
        );
      } finally {
        clearSnapshotReference(authorization);
      }
      if (attempt.status === 401) {
        throw new AnswerAuthorizationError('AUTHORIZATION_UNAVAILABLE');
      }
    }
    if (attempt.status !== 200) {
      this.reportControlExchangeDiagnostic({
        kind: 'answer_api',
        event: 'request_failed',
        endpoint: answerApiDiagnosticEndpoint(relativePath),
        httpStatus: attempt.status,
      });
      if (attempt.status === 429 || attempt.status >= 500) {
        throw new AnswerTerminalControlError(
          'ANSWER_CONTROL_REQUEST_FAILED',
          true,
        );
      }
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_REQUEST_FAILED',
      );
    }
    await this.assertAuthorizationFence(authorizationFence);
    return attempt.value;
  }

  private async assertAuthorizationFence(
    expected: AnswerAuthorizationFenceV1,
  ): Promise<void> {
    const current = await this.options.authorization.getAuthorization();
    const actual = captureAuthorizationFence(current);
    clearSnapshotReference(current);
    if (
      actual.siteBaseURL !== expected.siteBaseURL
      || actual.answerUserId !== expected.answerUserId
      || actual.authGeneration !== expected.authGeneration
    ) {
      throw new AnswerAuthorizationError('AUTHORIZATION_CHANGED');
    }
  }

  private async fetchJsonAttempt(
    authorization: AnswerAuthorizationSnapshotV1,
    relativePath: string,
    method: 'GET' | 'POST',
    body?: Record<string, unknown>,
  ): Promise<{ status: number; value: unknown }> {
    const base = new URL(authorization.siteBaseURL);
    const endpoint = new URL(
      `/answer/api/v1${relativePath}`,
      base,
    );
    if (endpoint.origin !== base.origin) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_PROTOCOL_INVALID',
      );
    }
    const controller = new AbortController();
    const onAbort = () => controller.abort();
    if (this.abortController.signal.aborted) {
      controller.abort();
    } else {
      this.abortController.signal.addEventListener('abort', onAbort, {
        once: true,
      });
    }
    const timer = setTimeout(() => controller.abort(), this.httpTimeoutMs);
    timer.unref?.();
    try {
      const response = await this.fetcher(endpoint, {
        method,
        headers: {
          Accept: 'application/json',
          Authorization: `Bearer ${authorization.accessToken}`,
          ...(body ? { 'Content-Type': 'application/json' } : {}),
        },
        body: body ? JSON.stringify(body) : undefined,
        redirect: 'error',
        cache: 'no-store',
        signal: controller.signal,
      });
      if (response.status !== 200) {
        void response.body?.cancel().catch(() => undefined);
        return { status: response.status, value: undefined };
      }
      const contentType = response.headers.get('content-type') ?? '';
      if (!/^application\/json(?:\s*;|$)/i.test(contentType)) {
        void response.body?.cancel().catch(() => undefined);
        throw new AnswerTerminalControlError(
          'ANSWER_CONTROL_PROTOCOL_INVALID',
        );
      }
      return {
        status: response.status,
        value: await readLimitedJson(response, controller.signal),
      };
    } catch (error) {
      if (this.abortController.signal.aborted) {
        throw new AnswerTerminalControlError('ANSWER_CONTROL_ABORTED');
      }
      if (error instanceof AnswerTerminalControlError) throw error;
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_REQUEST_FAILED',
        true,
      );
    } finally {
      clearTimeout(timer);
      this.abortController.signal.removeEventListener('abort', onAbort);
    }
  }

  private async withTransientRetry<T>(
    operation: () => Promise<T>,
    deadlineAtMs?: number,
  ): Promise<T> {
    for (let attempt = 0; ; attempt += 1) {
      if (
        deadlineAtMs !== undefined
        && this.now() + this.httpTimeoutMs >= deadlineAtMs
      ) {
        throw new AnswerTerminalControlError(
          'ANSWER_CONTROL_REQUEST_FAILED',
        );
      }
      try {
        return await operation();
      } catch (error) {
        if (
          this.abortController.signal.aborted
          || !(error instanceof AnswerTerminalControlError)
          || !error.transient
          || attempt >= this.retryDelaysMs.length
        ) {
          throw error;
        }
        if (
          deadlineAtMs !== undefined
          && this.now() + this.retryDelaysMs[attempt]
            + this.httpTimeoutMs >= deadlineAtMs
        ) {
          throw error;
        }
        await cancellableDelay(
          this.retryDelaysMs[attempt],
          this.abortController.signal,
        );
      }
    }
  }

  private createCommandId(): string {
    const id = this.idFactory();
    if (!UUID.test(id)) {
      throw new AnswerTerminalControlError(
        'ANSWER_CONTROL_PROTOCOL_INVALID',
      );
    }
    return id;
  }

  private createDesktopControlState(): DesktopControlStateV1 {
    const sequence = this.nextControlStateSequence;
    const state = this.options.createDesktopControlState?.(sequence);
    if (!state) {
      throw new AnswerTerminalControlError('ANSWER_CONTROL_ATTACH_FAILED');
    }
    validateDesktopControlState(state, sequence);
    this.nextControlStateSequence += 1n;
    return state;
  }

  private async reportAuthoritativeControlStatus(
    status: AuthoritativeControlStatusV1,
  ): Promise<void> {
    if (!this.options.reportAuthoritativeControlStatus) {
      throw new AnswerTerminalControlError('ANSWER_CONTROL_ATTACH_FAILED');
    }
    await this.options.reportAuthoritativeControlStatus(status);
    this.lastObservationSequence = status.observationSequence;
    this.remotelyControllable = status.remotelyControllable;
    this.armControlStatusExpiry(Number(status.validUntilMs));
    this.emit('controlStatus', structuredClone(status));
  }

  private fail(error: unknown): void {
    if (this.stopping || this.fatalEmitted) return;
    this.fatalEmitted = true;
    this.started = false;
    this.abortController.abort();
    this.clearControlStatusExpiryTimer();
    this.rejectPendingControlAcknowledgement(
      new AnswerTerminalControlError('ANSWER_CONTROL_ABORTED'),
    );
    this.options.authorization.stop();
    this.clearControlState();
    this.emit('fatal', stableControlError(error));
  }

  private clearControlState(): void {
    this.clearControlStatusExpiryTimer();
    if (this.binding) {
      this.binding.deviceId = '';
      this.binding.agentInstanceId = '';
      this.binding.ownershipRevision = '';
      this.binding.credentialVersion = '';
      this.binding.identityPublicKey = '';
    }
    this.binding = null;
    this.transport = null;
    this.attachRouteId = '';
    this.connectionEpoch = 0n;
    this.authoritativeStatusValidUntilMs = 0;
    this.nextSequence = 1n;
    this.nextControlStateSequence = 1n;
    this.lastObservationSequence = 0n;
    this.remotelyControllable = false;
    this.prepared = false;
  }
}

function answerApiDiagnosticEndpoint(
  relativePath: string,
): AnswerTerminalControlExchangeDiagnosticV1['endpoint'] {
  if (relativePath === '/terminal-control/devices') return 'devices';
  if (relativePath === '/terminal-control/devices/bind-challenge') {
    return 'bind_challenge';
  }
  if (relativePath === '/terminal-control/devices/bind') return 'bind';
  return 'control_ticket';
}

function encodeControlEnvelope(options: {
  kind: typeof TerminalRouteKindV1.attach | typeof TerminalRouteKindV1.heartbeat;
  routeId: string;
  deviceId: string;
  answerControlTicket: string;
  connectionEpoch: bigint;
  sequence: bigint;
  desktopControlState: DesktopControlStateV1;
}): Uint8Array {
  return encodeTerminalRouteEnvelopeV1({
    schemaVersion: 1,
    kind: options.kind,
    routeId: options.routeId,
    deviceId: options.deviceId,
    answerControlTicket: options.answerControlTicket,
    connectionEpoch: options.connectionEpoch,
    sequence: options.sequence,
    opaquePayload: new Uint8Array(),
    ownershipRevision: '',
    credentialVersion: '',
    authorizationExpiresAtMs: 0n,
    mobileClientInstanceId: '',
    routeConnectionId: '',
    authorizationProfile: '',
    desktopBindId: '',
    desktopControlState: options.desktopControlState,
  });
}

function validateDesktopControlState(
  value: DesktopControlStateV1,
  expectedSequence: bigint,
): void {
  if (
    !isRecord(value)
    || !hasExactKeys(value, [
      'schemaVersion',
      'localControlPolicyRevision',
      'controlStateSequence',
      'acceptsMobileControl',
      'hostReady',
      'runtimeReady',
      'auditReady',
      'hostGenerationId',
      'resourceFingerprint',
    ])
    || value.schemaVersion !== 1
    || typeof value.localControlPolicyRevision !== 'string'
    || !isPositiveU64(value.localControlPolicyRevision)
    || typeof value.controlStateSequence !== 'bigint'
    || value.controlStateSequence !== expectedSequence
    || value.controlStateSequence > MAX_U64
    || typeof value.acceptsMobileControl !== 'boolean'
    || typeof value.hostReady !== 'boolean'
    || typeof value.runtimeReady !== 'boolean'
    || typeof value.auditReady !== 'boolean'
    || typeof value.hostGenerationId !== 'string'
    || !UUID.test(value.hostGenerationId)
    || typeof value.resourceFingerprint !== 'string'
    || !SHA256.test(value.resourceFingerprint)
  ) {
    throw new AnswerTerminalControlError('ANSWER_CONTROL_ATTACH_FAILED');
  }
}

function validateAuthoritativeControlStatus(
  value: AuthoritativeControlStatusV1,
  expected: DesktopControlStateV1,
  lastObservationSequence: bigint,
  now: bigint,
): AuthoritativeControlStatusV1 {
  if (
    !isRecord(value)
    || !hasExactKeys(value, [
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
    ])
    || value.schemaVersion !== 1
    || typeof value.bridgeOnline !== 'boolean'
    || typeof value.controlChannelOnline !== 'boolean'
    || typeof value.acceptsMobileControl !== 'boolean'
    || value.acceptsMobileControl !== expected.acceptsMobileControl
    || typeof value.hostReady !== 'boolean'
    || value.hostReady !== expected.hostReady
    || typeof value.runtimeReady !== 'boolean'
    || value.runtimeReady !== expected.runtimeReady
    || typeof value.remotelyControllable !== 'boolean'
    || (value.remotelyControllable && !(
      value.bridgeOnline
      && value.controlChannelOnline
      && value.acceptsMobileControl
      && value.hostReady
      && value.runtimeReady
      && expected.auditReady
    ))
    || typeof value.lastSeenAtMs !== 'bigint'
    || value.lastSeenAtMs < 1n
    || value.lastSeenAtMs > BigInt(Number.MAX_SAFE_INTEGER)
    || typeof value.localControlPolicyRevision !== 'string'
    || value.localControlPolicyRevision
      !== expected.localControlPolicyRevision
    || typeof value.controlStateSequence !== 'bigint'
    || value.controlStateSequence !== expected.controlStateSequence
    || value.controlStateSequence > MAX_U64
    || typeof value.observationSequence !== 'bigint'
    || value.observationSequence <= lastObservationSequence
    || value.observationSequence > MAX_U64
    || typeof value.observedAtMs !== 'bigint'
    || value.observedAtMs < 1n
    || value.observedAtMs > BigInt(Number.MAX_SAFE_INTEGER)
    || typeof value.validUntilMs !== 'bigint'
    || value.validUntilMs > BigInt(Number.MAX_SAFE_INTEGER)
    || value.validUntilMs <= now
    || value.validUntilMs <= value.observedAtMs
    || value.validUntilMs - value.observedAtMs
      > MAX_CONTROL_STATUS_VALIDITY_MS
    || value.observedAtMs > now + MAX_CONTROL_STATUS_FUTURE_SKEW_MS
    || value.lastSeenAtMs > value.observedAtMs
    || value.lastSeenAtMs + MAX_CONTROL_STATUS_VALIDITY_MS <= now
    || typeof value.hostGenerationId !== 'string'
    || value.hostGenerationId !== expected.hostGenerationId
  ) {
    throw new AnswerTerminalControlError('ANSWER_CONTROL_ATTACH_FAILED');
  }
  return value;
}

function parseChallenge(
  value: unknown,
  now: number,
): { challengeId: string; expiresAtMs: number } {
  if (
    !isRecord(value)
    || !hasExactKeys(value, ['challenge_id', 'expires_at_ms'])
    || typeof value.challenge_id !== 'string'
    || !BASE64URL_TOKEN.test(value.challenge_id)
    || typeof value.expires_at_ms !== 'string'
  ) {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  const expiresAtMs = parseEpochMilliseconds(value.expires_at_ms);
  if (expiresAtMs <= now) {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  return { challengeId: value.challenge_id, expiresAtMs };
}

function parseDevice(value: unknown): AnswerTerminalDeviceV1 {
  const requiredKeys = [
    'device_id',
    'agent_instance_id',
    'display_name',
    'ownership_revision',
    'metadata_revision',
    'credential_version',
    'state',
    'bound_at_ms',
    'identity_public_key',
  ];
  if (
    !isRecord(value)
    || (!hasExactKeys(value, requiredKeys)
      && !hasExactKeys(value, [...requiredKeys, 'computer_name']))
    || typeof value.device_id !== 'string'
    || !UUID.test(value.device_id)
    || typeof value.agent_instance_id !== 'string'
    || !UUID.test(value.agent_instance_id)
    || typeof value.display_name !== 'string'
    || value.display_name.length > 128
    || (value.computer_name !== undefined
      && (typeof value.computer_name !== 'string'
        || value.computer_name.length > 255))
    || typeof value.ownership_revision !== 'string'
    || !isPositiveU64(value.ownership_revision)
    || typeof value.metadata_revision !== 'string'
    || !isPositiveU64(value.metadata_revision)
    || typeof value.credential_version !== 'string'
    || !isPositiveU64(value.credential_version)
    || typeof value.state !== 'string'
    || !['active', 'revoked'].includes(value.state)
    || typeof value.bound_at_ms !== 'string'
    || parseEpochMilliseconds(value.bound_at_ms) < 1
    || typeof value.identity_public_key !== 'string'
    || !isCanonicalEd25519PublicKey(value.identity_public_key)
  ) {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  return {
    deviceId: value.device_id,
    agentInstanceId: value.agent_instance_id,
    displayName: value.display_name,
    computerName: value.computer_name,
    ownershipRevision: value.ownership_revision,
    metadataRevision: value.metadata_revision,
    credentialVersion: value.credential_version,
    state: value.state,
    boundAtMs: value.bound_at_ms,
    identityPublicKey: value.identity_public_key,
  };
}

function parseTicket(value: unknown, now: number): AnswerTerminalTicketV1 {
  if (
    !isRecord(value)
    || !hasExactKeys(value, [
      'ticket',
      'expires_at_ms',
      'device_id',
      'client_role',
      'ownership_revision',
      'credential_version',
    ])
    || typeof value.ticket !== 'string'
    || !BASE64URL_TOKEN.test(value.ticket)
    || typeof value.expires_at_ms !== 'string'
    || typeof value.device_id !== 'string'
    || !UUID.test(value.device_id)
    || value.client_role !== 'desktop'
    || typeof value.ownership_revision !== 'string'
    || !isPositiveU64(value.ownership_revision)
    || typeof value.credential_version !== 'string'
    || !isPositiveU64(value.credential_version)
  ) {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  const expiresAtMs = parseEpochMilliseconds(value.expires_at_ms);
  if (expiresAtMs <= now) {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  return {
    ticket: value.ticket,
    expiresAtMs,
    deviceId: value.device_id,
    ownershipRevision: value.ownership_revision,
    credentialVersion: value.credential_version,
  };
}

async function readLimitedJson(
  response: Response,
  signal: AbortSignal,
): Promise<unknown> {
  const declaredLength = response.headers.get('content-length');
  if (
    declaredLength
    && (!/^(?:0|[1-9][0-9]*)$/.test(declaredLength)
      || BigInt(declaredLength) > BigInt(MAX_ANSWER_RESPONSE_BYTES))
  ) {
    void response.body?.cancel().catch(() => undefined);
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  if (!response.body) {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  const reader = response.body.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  let rejectAborted: ((error: Error) => void) | undefined;
  const aborted = new Promise<never>((_resolve, reject) => {
    rejectAborted = reject;
  });
  void aborted.catch(() => undefined);
  const onAbort = () => {
    rejectAborted?.(new AnswerTerminalControlError(
      'ANSWER_CONTROL_REQUEST_FAILED',
      true,
    ));
    void reader.cancel().catch(() => undefined);
  };
  if (signal.aborted) {
    onAbort();
  } else {
    signal.addEventListener('abort', onAbort, { once: true });
  }
  try {
    while (true) {
      const { done, value } = await Promise.race([
        reader.read(),
        aborted,
      ]);
      if (done) break;
      size += value.byteLength;
      if (size > MAX_ANSWER_RESPONSE_BYTES) {
        void reader.cancel().catch(() => undefined);
        throw new AnswerTerminalControlError(
          'ANSWER_CONTROL_PROTOCOL_INVALID',
        );
      }
      chunks.push(value);
    }
  } finally {
    signal.removeEventListener('abort', onAbort);
    try {
      reader.releaseLock();
    } catch {
      // An aborted read may still be settling in a custom fetcher stream.
    }
  }
  const bytes = Buffer.concat(chunks.map(chunk => Buffer.from(chunk)), size);
  try {
    return JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes));
  } catch {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
}

function parseEpochMilliseconds(value: string): number {
  if (!POSITIVE_U64.test(value) || BigInt(value) > BigInt(Number.MAX_SAFE_INTEGER)) {
    throw new AnswerTerminalControlError(
      'ANSWER_CONTROL_PROTOCOL_INVALID',
    );
  }
  return Number(value);
}

function isPositiveU64(value: string): boolean {
  return POSITIVE_U64.test(value) && BigInt(value) <= MAX_U64;
}

function isCanonicalEd25519PublicKey(value: string): boolean {
  if (!/^[A-Za-z0-9+/]{43}=$/.test(value)) return false;
  const bytes = Buffer.from(value, 'base64');
  const valid = bytes.byteLength === 32 && bytes.toString('base64') === value;
  bytes.fill(0);
  return valid;
}

function cloneBinding(
  binding: AnswerTerminalBindingV1,
): AnswerTerminalBindingV1 {
  return {
    deviceId: binding.deviceId,
    agentInstanceId: binding.agentInstanceId,
    ownershipRevision: binding.ownershipRevision,
    credentialVersion: binding.credentialVersion,
    identityPublicKey: binding.identityPublicKey,
  };
}

function clearSnapshotReference(
  snapshot: AnswerAuthorizationSnapshotV1,
): void {
  snapshot.siteBaseURL = '';
  snapshot.accessToken = '';
  snapshot.answerUserId = '';
  snapshot.authGeneration = '';
}

function captureAuthorizationFence(
  snapshot: AnswerAuthorizationSnapshotV1,
): AnswerAuthorizationFenceV1 {
  return {
    siteBaseURL: new URL(snapshot.siteBaseURL).href,
    answerUserId: snapshot.answerUserId,
    authGeneration: snapshot.authGeneration,
  };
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

function stableControlError(
  error: unknown,
  fallback: AnswerTerminalControlError['code'] =
    'ANSWER_CONTROL_REQUEST_FAILED',
): Error {
  if (
    error instanceof AnswerAuthorizationError
    || error instanceof AnswerTerminalControlError
  ) {
    return error;
  }
  return new AnswerTerminalControlError(fallback);
}

function cancellableDelay(
  delayMs: number,
  signal: AbortSignal,
): Promise<void> {
  if (signal.aborted) {
    return Promise.reject(new AnswerTerminalControlError(
      'ANSWER_CONTROL_ABORTED',
    ));
  }
  return new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', onAbort);
      resolve();
    }, delayMs);
    timer.unref?.();
    const onAbort = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', onAbort);
      reject(new AnswerTerminalControlError('ANSWER_CONTROL_ABORTED'));
    };
    signal.addEventListener('abort', onAbort, { once: true });
  });
}

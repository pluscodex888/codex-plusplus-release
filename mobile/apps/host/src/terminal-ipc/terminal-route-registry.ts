import type { MobileRequestEnvelopeV1 } from '@codex-mobile/protocol';

export type AuthorizationProfileV1 = 'read_only' | 'read_write';

export interface TerminalNetworkRouteRegistrationV1 {
  terminalId: string;
  routeSessionId: string;
  routeConnectionId: string;
  mobileClientInstanceId: string;
  desktopBindId: string;
  connectionEpoch: string;
  ownershipRevision: string;
  localControlPolicyRevision: string;
  authorizationProfile: AuthorizationProfileV1;
  routeAuthorizationExpiresAtMs: string;
  nextMobileE2eSequence: '1';
}

export interface TerminalNetworkRouteContextV1 {
  terminalId: string;
  routeSessionId: string;
  routeConnectionId: string;
  mobileClientInstanceId: string;
  desktopBindId: string;
  connectionEpoch: string;
  ownershipRevision: string;
  localControlPolicyRevision: string;
  authorizationProfile: AuthorizationProfileV1;
  routeAuthorizationExpiresAtMs: string;
  e2eSequence: string;
  rpcId: string;
  deadlineAtMs: string;
}

/** Captured after the authenticated request has passed validateAndAdvance.
 * This capability never advances a sequence and never follows a new route. */
export interface TerminalCapturedRouteV1 {
  readonly registration: Readonly<TerminalNetworkRouteRegistrationV1>;
  readonly signal: AbortSignal;
  assertCurrent(): void;
}

export type TerminalNetworkRouteCloseV1 =
  | {
    scope: 'route';
    routeSessionId: string;
    routeConnectionId: string;
    reasonCode: string;
  }
  | {
    scope: 'all';
    routeSessionId: null;
    routeConnectionId: null;
    reasonCode: string;
  };

export type TerminalRouteRevocationSinkV1 = (
  close: TerminalNetworkRouteCloseV1,
) => void;

export interface TerminalLocalControlPolicyV1 {
  revision: string;
  enabled: boolean;
  auditState: 'ready' | 'unavailable';
}

export class TerminalRouteError extends Error {
  constructor(
    public readonly code: string,
    public readonly dispatchOutcome: 'not_dispatched' | 'unknown' = 'not_dispatched',
    message = code,
  ) {
    super(message);
    this.name = 'TerminalRouteError';
  }
}

interface RouteState {
  registration: TerminalNetworkRouteRegistrationV1;
  nextMobileE2eSequence: bigint;
  nextDesktopEnvelopeSequence: bigint;
  // Ordinary routes allocate no additional timer or controller. A dedicated
  // long-lived consumer opts into this lifetime when it captures the route.
  capturedLifetime?: { controller: AbortController; timer?: ReturnType<typeof setTimeout> };
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const DECIMAL_U64 = /^(0|[1-9][0-9]{0,19})$/;
const POSITIVE_U64 = /^[1-9][0-9]{0,19}$/;
const MAX_U64 = (1n << 64n) - 1n;

function requireUuid(value: string, field: string): void {
  if (!UUID.test(value)) throw new TerminalRouteError('INVALID_INPUT', 'not_dispatched', `${field} is invalid`);
}

function requireTerminalId(value: string): void {
  if (UUID.test(value)) return;
  if (!POSITIVE_U64.test(value) || BigInt(value) > MAX_U64) {
    throw new TerminalRouteError('INVALID_INPUT', 'not_dispatched', 'terminalId is invalid');
  }
}

function requireU64(value: string, field: string, positive = false): bigint {
  if (!(positive ? POSITIVE_U64 : DECIMAL_U64).test(value)) {
    throw new TerminalRouteError('INVALID_INPUT', 'not_dispatched', `${field} is invalid`);
  }
  const parsed = BigInt(value);
  if (parsed > MAX_U64) {
    throw new TerminalRouteError('INVALID_INPUT', 'not_dispatched', `${field} exceeds uint64`);
  }
  return parsed;
}

function key(routeSessionId: string, routeConnectionId: string): string {
  return `${routeSessionId}\0${routeConnectionId}`;
}

function canonicalRegistration(value: TerminalNetworkRouteRegistrationV1): string {
  return JSON.stringify([
    value.terminalId,
    value.routeSessionId,
    value.routeConnectionId,
    value.mobileClientInstanceId,
    value.desktopBindId,
    value.connectionEpoch,
    value.ownershipRevision,
    value.localControlPolicyRevision,
    value.authorizationProfile,
    value.routeAuthorizationExpiresAtMs,
    value.nextMobileE2eSequence,
  ]);
}

export class TerminalRouteRegistry {
  private routes = new Map<string, RouteState>();
  private revocationSink?: TerminalRouteRevocationSinkV1;

  constructor(
    private readonly terminalId: string,
    private policy: TerminalLocalControlPolicyV1,
    private readonly now: () => number = Date.now,
  ) {
    try {
      requireTerminalId(terminalId);
    } catch {
      throw new Error('Bound terminal ID is invalid');
    }
    requireU64(policy.revision, 'policy.revision', true);
  }

  get size(): number {
    return this.routes.size;
  }

  /**
   * The Host binds this exactly once before routes can be established. Every
   * explicit or implicit Registry revocation is then mirrored into the
   * encryption codec, including removals caused by expiry or sequence fences.
   */
  bindRevocationSink(sink: TerminalRouteRevocationSinkV1): void {
    if (this.revocationSink || this.routes.size !== 0) {
      throw new Error('Terminal route revocation sink cannot be rebound');
    }
    this.revocationSink = sink;
  }

  establish(registration: TerminalNetworkRouteRegistrationV1): { status: 'applied' } {
    this.validateRegistration(registration);
    if (!this.policy.enabled) throw new TerminalRouteError('REMOTE_CONTROL_DISABLED');
    if (this.policy.auditState !== 'ready') {
      throw new TerminalRouteError('REMOTE_CONTROL_AUDIT_UNAVAILABLE');
    }
    if (registration.localControlPolicyRevision !== this.policy.revision) {
      throw new TerminalRouteError('STALE_LOCAL_CONTROL_POLICY_REVISION');
    }

    const routeKey = key(registration.routeSessionId, registration.routeConnectionId);
    const existing = this.routes.get(routeKey);
    if (existing) {
      if (canonicalRegistration(existing.registration) !== canonicalRegistration(registration)) {
        throw new TerminalRouteError('ROUTE_FENCE_MISMATCH');
      }
      return { status: 'applied' };
    }
    for (const route of [...this.routes.values()]) {
      if (route.registration.mobileClientInstanceId !== registration.mobileClientInstanceId) continue;
      this.close({
        scope: 'route',
        routeSessionId: route.registration.routeSessionId,
        routeConnectionId: route.registration.routeConnectionId,
        reasonCode: 'mobile_client_route_superseded',
      });
    }
    this.routes.set(routeKey, {
      registration: structuredClone(registration),
      nextMobileE2eSequence: 1n,
      nextDesktopEnvelopeSequence: 1n,
    });
    return { status: 'applied' };
  }

  close(close: TerminalNetworkRouteCloseV1): { status: 'applied' } {
    if (close.scope === 'all') {
      const removed = [...this.routes.values()];
      this.routes.clear();
      for (const route of removed) this.abortCapturedRoute(route);
      this.revocationSink?.(close);
      return { status: 'applied' };
    }
    requireUuid(close.routeSessionId, 'routeSessionId');
    requireUuid(close.routeConnectionId, 'routeConnectionId');
    const routeKey = key(close.routeSessionId, close.routeConnectionId);
    const removed = this.routes.get(routeKey);
    this.routes.delete(routeKey);
    if (removed) this.abortCapturedRoute(removed);
    // Notify even when the Registry did not contain the route: codec.decode
    // establishes crypto state before Registry policy/fence validation.
    this.revocationSink?.(close);
    return { status: 'applied' };
  }

  updatePolicy(policy: TerminalLocalControlPolicyV1): void {
    requireU64(policy.revision, 'policy.revision', true);
    const changed = policy.revision !== this.policy.revision
      || policy.enabled !== this.policy.enabled
      || policy.auditState !== this.policy.auditState;
    this.policy = structuredClone(policy);
    if (changed) {
      this.close({
        scope: 'all',
        routeSessionId: null,
        routeConnectionId: null,
        reasonCode: 'local_policy_changed',
      });
    }
  }

  validateAndAdvance(context: TerminalNetworkRouteContextV1, request: MobileRequestEnvelopeV1): void {
    this.validateContextShape(context);
    const route = this.routes.get(key(context.routeSessionId, context.routeConnectionId));
    if (!route) throw new TerminalRouteError('ROUTE_NOT_ACTIVE');
    const registration = route.registration;
    const fixedFields: Array<
      Exclude<keyof TerminalNetworkRouteRegistrationV1, 'nextMobileE2eSequence'>
    > = [
      'terminalId',
      'routeSessionId',
      'routeConnectionId',
      'mobileClientInstanceId',
      'desktopBindId',
      'connectionEpoch',
      'ownershipRevision',
      'localControlPolicyRevision',
      'authorizationProfile',
      'routeAuthorizationExpiresAtMs',
    ];
    for (const field of fixedFields) {
      if (context[field] !== registration[field]) {
        throw new TerminalRouteError('ROUTE_FENCE_MISMATCH');
      }
    }
    if (!this.policy.enabled) throw new TerminalRouteError('REMOTE_CONTROL_DISABLED');
    if (this.policy.auditState !== 'ready') {
      throw new TerminalRouteError('REMOTE_CONTROL_AUDIT_UNAVAILABLE');
    }
    if (context.localControlPolicyRevision !== this.policy.revision) {
      throw new TerminalRouteError('STALE_LOCAL_CONTROL_POLICY_REVISION');
    }
    if (BigInt(context.routeAuthorizationExpiresAtMs) <= BigInt(this.now())) {
      this.close({
        scope: 'route',
        routeSessionId: context.routeSessionId,
        routeConnectionId: context.routeConnectionId,
        reasonCode: 'authorization_expired',
      });
      throw new TerminalRouteError('AUTHORIZATION_EXPIRED');
    }
    // The route codec authenticates the request id before it creates the
    // dispatch envelope (`request.id === encrypted.rpcId`).  Some older
    // managed Host builds carried the decoded route context across the
    // provider/thread-list handoff and could leave the context id stale even
    // though the authenticated request itself was valid.  Treat the parsed
    // request id as canonical here so provider-specific thread lists (for
    // example DeepSeek) are not rejected at the route fence.  This does not
    // weaken the E2E check: unauthenticated or tampered ids are rejected by
    // TerminalRouteCodec.decode before this method is reached.
    if (context.rpcId !== request.id) context.rpcId = request.id;
    const sequence = BigInt(context.e2eSequence);
    if (sequence !== route.nextMobileE2eSequence) {
      this.close({
        scope: 'route',
        routeSessionId: context.routeSessionId,
        routeConnectionId: context.routeConnectionId,
        reasonCode: 'e2e_sequence_mismatch',
      });
      throw new TerminalRouteError('E2E_SEQUENCE_MISMATCH');
    }
    route.nextMobileE2eSequence++;
  }

  /** Diagnostic-only snapshot fence. Unlike captureCurrentRoute this allocates
   * no lifetime/timer, advances no sequence and never closes a route. It must
   * not be used to authorize a command or replace the regular route gates. */
  captureAuditFence(context: TerminalNetworkRouteContextV1): () => boolean {
    try {
      this.validateContextShape(context);
      const captured = Object.freeze({ ...context });
      const routeKey = key(captured.routeSessionId, captured.routeConnectionId);
      const route = this.routes.get(routeKey);
      if (!route) return () => false;
      const registration = Object.freeze({ ...route.registration });
      for (const field of Object.keys(registration) as Array<keyof TerminalNetworkRouteRegistrationV1>) {
        if (field !== 'nextMobileE2eSequence' && captured[field] !== registration[field]) return () => false;
      }
      return () => {
        try {
          return this.routes.get(routeKey) === route && this.policy.enabled && this.policy.auditState === 'ready'
            && this.policy.revision === registration.localControlPolicyRevision
            && BigInt(registration.routeAuthorizationExpiresAtMs) > BigInt(this.now());
        } catch { return false; }
      };
    } catch { return () => false; }
  }

  captureCurrentRoute(context: TerminalNetworkRouteContextV1): TerminalCapturedRouteV1 {
    // Validate the initial RPC's shape/deadline once. The captured lifetime
    // is the route authorization, not that RPC's sequence or short deadline.
    const capturedContext = Object.freeze({ ...context });
    this.validateContextShape(capturedContext);
    const routeKey = key(capturedContext.routeSessionId, capturedContext.routeConnectionId);
    const route = this.routes.get(routeKey);
    if (!route) throw new TerminalRouteError('ROUTE_NOT_ACTIVE');
    const registration = Object.freeze(structuredClone(route.registration));
    for (const field of Object.keys(registration) as Array<keyof TerminalNetworkRouteRegistrationV1>) {
      if (field !== 'nextMobileE2eSequence' && capturedContext[field] !== registration[field]) {
        throw new TerminalRouteError('ROUTE_FENCE_MISMATCH');
      }
    }
    const assertCurrent = () => {
      // Object identity catches close -> establish with identical identifiers
      // even if no guard happened to run during the gap.
      if (this.routes.get(routeKey) !== route || route.capturedLifetime?.controller.signal.aborted) {
        throw new TerminalRouteError('ROUTE_NOT_ACTIVE');
      }
      if (!this.policy.enabled) throw new TerminalRouteError('REMOTE_CONTROL_DISABLED');
      if (this.policy.auditState !== 'ready') throw new TerminalRouteError('REMOTE_CONTROL_AUDIT_UNAVAILABLE');
      if (registration.localControlPolicyRevision !== this.policy.revision) {
        throw new TerminalRouteError('STALE_LOCAL_CONTROL_POLICY_REVISION');
      }
      if (BigInt(registration.routeAuthorizationExpiresAtMs) <= BigInt(this.now())) {
        this.close({ scope: 'route', routeSessionId: registration.routeSessionId,
          routeConnectionId: registration.routeConnectionId, reasonCode: 'authorization_expired' });
        throw new TerminalRouteError('AUTHORIZATION_EXPIRED');
      }
    };
    assertCurrent();
    if (!route.capturedLifetime) {
      route.capturedLifetime = { controller: new AbortController() };
      this.armCapturedRouteExpiry(routeKey, route);
    }
    assertCurrent();
    return Object.freeze({ registration, signal: route.capturedLifetime.controller.signal, assertCurrent });
  }

  private armCapturedRouteExpiry(routeKey: string, route: RouteState): void {
    const lifetime = route.capturedLifetime!;
    const remaining = BigInt(route.registration.routeAuthorizationExpiresAtMs) - BigInt(this.now());
    if (remaining <= 0n) {
      this.close({ scope: 'route', routeSessionId: route.registration.routeSessionId,
        routeConnectionId: route.registration.routeConnectionId, reasonCode: 'authorization_expired' });
      return;
    }
    // Route times are uint64. Clamp the timer, not the accepted authorization
    // lifetime; Node otherwise converts a large timeout into a 1 ms loop.
    lifetime.timer = setTimeout(() => {
      if (this.routes.get(routeKey) !== route || lifetime.controller.signal.aborted) return;
      this.armCapturedRouteExpiry(routeKey, route);
    }, Number(remaining > 2_147_483_647n ? 2_147_483_647n : remaining));
    lifetime.timer.unref?.();
  }

  private abortCapturedRoute(route: RouteState): void {
    if (!route.capturedLifetime) return;
    clearTimeout(route.capturedLifetime.timer);
    route.capturedLifetime.controller.abort(new TerminalRouteError('ROUTE_NOT_ACTIVE'));
  }

  activeRegistrations(): TerminalNetworkRouteRegistrationV1[] {
    const now = BigInt(this.now());
    const result: TerminalNetworkRouteRegistrationV1[] = [];
    for (const route of this.routes.values()) {
      if (BigInt(route.registration.routeAuthorizationExpiresAtMs) <= now) {
        this.close({
          scope: 'route',
          routeSessionId: route.registration.routeSessionId,
          routeConnectionId: route.registration.routeConnectionId,
          reasonCode: 'authorization_expired',
        });
        continue;
      }
      result.push(structuredClone(route.registration));
    }
    return result;
  }

  nextDesktopEnvelopeSequence(
    routeSessionId: string,
    routeConnectionId: string,
  ): number {
    const routeKey = key(routeSessionId, routeConnectionId);
    const route = this.routes.get(routeKey);
    if (!route) throw new TerminalRouteError('ROUTE_NOT_ACTIVE');
    if (route.nextDesktopEnvelopeSequence > BigInt(Number.MAX_SAFE_INTEGER)) {
      this.close({
        scope: 'route',
        routeSessionId,
        routeConnectionId,
        reasonCode: 'sequence_exhausted',
      });
      throw new TerminalRouteError('SEQUENCE_EXHAUSTED');
    }
    const sequence = Number(route.nextDesktopEnvelopeSequence);
    route.nextDesktopEnvelopeSequence++;
    return sequence;
  }

  private validateRegistration(value: TerminalNetworkRouteRegistrationV1): void {
    if (value.terminalId !== this.terminalId) throw new TerminalRouteError('TERMINAL_MISMATCH');
    requireUuid(value.routeSessionId, 'routeSessionId');
    requireUuid(value.routeConnectionId, 'routeConnectionId');
    requireUuid(value.mobileClientInstanceId, 'mobileClientInstanceId');
    requireUuid(value.desktopBindId, 'desktopBindId');
    requireU64(value.connectionEpoch, 'connectionEpoch', true);
    requireU64(value.ownershipRevision, 'ownershipRevision', true);
    requireU64(value.localControlPolicyRevision, 'localControlPolicyRevision', true);
    requireU64(value.routeAuthorizationExpiresAtMs, 'routeAuthorizationExpiresAtMs', true);
    if (value.authorizationProfile !== 'read_only' && value.authorizationProfile !== 'read_write') {
      throw new TerminalRouteError('INVALID_INPUT');
    }
    if (value.nextMobileE2eSequence !== '1') throw new TerminalRouteError('INVALID_INPUT');
  }

  private validateContextShape(value: TerminalNetworkRouteContextV1): void {
    if (value.terminalId !== this.terminalId) throw new TerminalRouteError('TERMINAL_MISMATCH');
    requireUuid(value.routeSessionId, 'routeSessionId');
    requireUuid(value.routeConnectionId, 'routeConnectionId');
    requireUuid(value.mobileClientInstanceId, 'mobileClientInstanceId');
    requireUuid(value.desktopBindId, 'desktopBindId');
    requireUuid(value.rpcId, 'rpcId');
    requireU64(value.connectionEpoch, 'connectionEpoch', true);
    requireU64(value.ownershipRevision, 'ownershipRevision', true);
    requireU64(value.localControlPolicyRevision, 'localControlPolicyRevision', true);
    requireU64(value.routeAuthorizationExpiresAtMs, 'routeAuthorizationExpiresAtMs', true);
    requireU64(value.e2eSequence, 'e2eSequence', true);
    const deadline = requireU64(value.deadlineAtMs, 'deadlineAtMs', true);
    if (deadline <= BigInt(this.now())) throw new TerminalRouteError('SOURCE_TIMEOUT');
  }
}

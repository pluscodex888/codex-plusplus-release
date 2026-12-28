import { randomUUID } from 'node:crypto';
import {
  TeamVisualDecisionRequestSchemas, TeamVisualDecisionResponseSchemas, TeamVisualReviewScopeSchema,
  TEAM_VISUAL_DECISION_DIRECTORY_ACTION, TeamVisualDecisionDirectoryRequestSchema, TeamVisualDecisionDirectoryResponseSchema,
  type TeamVisualDecisionReady, type TeamVisualRevokeReady, type TeamVisualReviewScope,
  type TeamVisualReviewOpen, type TeamVisualReviewReceipt,
} from '@codex-mobile/protocol';
import type { TeamVisualDecisionDispatchV1, TeamVisualDecisionServicePortV1 } from './team-visual-decision-dispatch.js';
import type { AnswerAuthorizationSnapshotV1, AnswerAuthorizationIpcClient } from './answer-authorization-ipc-client.js';
import { TerminalRouteError, type TerminalCapturedRouteV1 } from './terminal-route-registry.js';

export type TeamVisualDecisionPrivateMethodV1 =
  | 'team.visual_mobile.prepare_decision' | 'team.visual_mobile.decide'
  | 'team.visual_mobile.decision_get' | 'team.visual_mobile.decision_lookup'
  | 'team.visual_mobile.decision_directory'
  | 'team.visual_mobile.prepare_revoke' | 'team.visual_mobile.revoke'
  | 'team.visual_mobile.decision_close';
/** Pure view of an already opened, route-owned review. It must not create a
 * source lease or attest observation on behalf of a phone. */
export interface TeamVisualDecisionReviewCaptureV1 {
  readonly projectId: string;
  readonly open: Readonly<TeamVisualReviewOpen>;
  readonly receipt?: Readonly<TeamVisualReviewReceipt>;
  /** Internal metadata-mode latch. Never provided by public request fields. */
  originalsUnavailable?(): void;
  assertApprovalCurrent?(): void;
  assertCurrent(): void;
  assertAuthorization(value: Readonly<AnswerAuthorizationSnapshotV1>): void;
}
interface Lease {
  readonly scope: Readonly<TeamVisualReviewScope>;
  readonly route: TerminalCapturedRouteV1;
  readonly id: string;
  readonly authorization: Readonly<AnswerAuthorizationSnapshotV1>;
  hostCheck(): void;
  detach(): void;
  closed: boolean;
  readonly nonces: Map<string, Nonce>;
}
interface Nonce {
  readonly ready: TeamVisualDecisionReady | TeamVisualRevokeReady;
  readonly capture?: TeamVisualDecisionReviewCaptureV1;
  used: boolean;
}
function fail(code = 'TEAM_VISUAL_DECISION_STALE', unknown = false): never {
  throw new TerminalRouteError(code, unknown ? 'unknown' : 'not_dispatched');
}
function same(a: unknown, b: unknown): boolean { return JSON.stringify(a) === JSON.stringify(b); }
function sameAuth(a: Readonly<AnswerAuthorizationSnapshotV1>, b: Readonly<AnswerAuthorizationSnapshotV1>): boolean {
  return a.siteBaseURL === b.siteBaseURL && a.accessToken === b.accessToken
    && a.answerUserId === b.answerUserId && a.authGeneration === b.authGeneration;
}
function freeze<T>(value: T): T {
  if (value && typeof value === 'object') {
    for (const child of Object.values(value)) freeze(child);
    Object.freeze(value);
  }
  return value;
}

/** Dedicated UI consumer. Its leases follow captured RouteState identity, not
 * route IDs; no raw decision, arbitrary domain or signer is exposed. */
export class HostTeamVisualDecisionServiceV1 implements TeamVisualDecisionServicePortV1 {
  private readonly routes = new Map<AbortSignal, Map<string, Lease>>();
  private generation = 0;
  constructor(private readonly options: {
    runtime: { call(method: TeamVisualDecisionPrivateMethodV1, params: Record<string, unknown>, timeoutMs: number): Promise<unknown> };
    authorization: Pick<AnswerAuthorizationIpcClient, 'getAuthorization'>;
    captureReview(input: TeamVisualDecisionDispatchV1): TeamVisualDecisionReviewCaptureV1;
    now?(): number;
  }) {}
  private now(): number { return this.options.now?.() ?? Date.now(); }
  private check(input: TeamVisualDecisionDispatchV1, lease?: Lease): void {
    input.assertCurrent();
    if (lease) {
      lease.hostCheck(); lease.route.assertCurrent();
      if (lease.closed || lease.route.signal !== input.route.signal) fail();
    }
  }
  private async auth(input: TeamVisualDecisionDispatchV1, lease?: Lease,
    baseline?: Readonly<AnswerAuthorizationSnapshotV1>): Promise<Readonly<AnswerAuthorizationSnapshotV1>> {
    this.check(input, lease);
    const value = await this.options.authorization.getAuthorization();
    this.check(input, lease);
    const expected = lease?.authorization ?? baseline;
    if (expected && !sameAuth(value, expected)) {
      if (lease) this.dispose(lease);
      fail('AUTHORIZATION_CHANGED');
    }
    return Object.freeze({ ...value });
  }
  private scope(input: TeamVisualDecisionDispatchV1): Readonly<TeamVisualReviewScope> {
    const p = input.params;
    return Object.freeze(TeamVisualReviewScopeSchema.parse({ expectedRuntimeInstanceId: p.expectedRuntimeInstanceId,
      expectedAppServerInstanceId: p.expectedAppServerInstanceId, threadId: p.threadId }));
  }
  private async lease(input: TeamVisualDecisionDispatchV1, create: boolean): Promise<Lease> {
    this.check(input);
    const scope = this.scope(input), key = JSON.stringify(scope);
    const existing = this.routes.get(input.route.signal)?.get(key);
    if (existing) { this.check(input, existing); return existing; }
    if (!create) fail();
    const authorization = await this.auth(input);
    // Another prepare may have acquired this same route while auth yielded.
    const raced = this.routes.get(input.route.signal)?.get(key);
    if (raced) { if (!sameAuth(raced.authorization, authorization)) fail('AUTHORIZATION_CHANGED'); this.check(input, raced); return raced; }
    if ([...this.routes.values()].reduce((n, m) => n + m.size, 0) >= 64) fail('CAPABILITY_UNAVAILABLE');
    let lease: Lease;
    const abort = () => this.dispose(lease);
    lease = { scope, route: input.route, id: randomUUID(), authorization,
      hostCheck: input.assertHostCurrent, closed: false, nonces: new Map(),
      detach: () => input.route.signal.removeEventListener('abort', abort) };
    const group = this.routes.get(input.route.signal) ?? new Map<string, Lease>();
    group.set(key, lease); this.routes.set(input.route.signal, group);
    input.route.signal.addEventListener('abort', abort, { once: true });
    if (input.route.signal.aborted) { this.dispose(lease); fail(); }
    return lease;
  }
  private dispose(lease: Lease): void {
    if (lease.closed) return;
    lease.closed = true; lease.detach(); lease.nonces.clear();
    const group = this.routes.get(lease.route.signal);
    group?.delete(JSON.stringify(lease.scope));
    if (!group?.size) this.routes.delete(lease.route.signal);
    // No read/sign permission survives cancellation. Cleanup is tied only to
    // the original authenticated Host/IPC generation and this private UUID.
    try {
      lease.hostCheck();
      void this.options.runtime.call('team.visual_mobile.decision_close', { ...lease.scope, routeLeaseId: lease.id }, 5000)
        .catch(() => undefined);
    } catch { /* Disconnected runtime independently destroys its IPC leases. */ }
  }
  close(): void {
    this.generation++;
    for (const group of this.routes.values()) for (const lease of group.values()) this.dispose(lease);
  }
  private async call(input: TeamVisualDecisionDispatchV1, method: TeamVisualDecisionPrivateMethodV1,
    params: Record<string, unknown>, lease?: Lease, beforeNativeCall?: () => void): Promise<unknown> {
    const auth = await this.auth(input, lease);
    beforeNativeCall?.();
    const result = await this.options.runtime.call(method, params,
      Math.max(1, Math.min(30000, Number(input.context.deadlineAtMs) - this.now())));
    await this.auth(input, lease, auth);
    return result;
  }
  private async withLeaseRPC<T>(input: TeamVisualDecisionDispatchV1, lease: Lease, work: () => Promise<T>): Promise<T> {
    const abort = () => { if (lease) this.dispose(lease); };
    input.signal.addEventListener('abort', abort, { once: true });
    if (input.signal.aborted) abort();
    try {
      this.check(input, lease);
      return await work();
    } finally { input.signal.removeEventListener('abort', abort); }
  }
  async dispatch(input: TeamVisualDecisionDispatchV1): Promise<unknown> {
    const origin = input, generation = this.generation;
    input = { ...origin, assertCurrent: () => {
      if (generation !== this.generation) fail();
      origin.assertCurrent();
    } };
    this.check(input);
    if (input.action === TEAM_VISUAL_DECISION_DIRECTORY_ACTION) {
      const params = freeze(TeamVisualDecisionDirectoryRequestSchema.parse(input.params));
      const result = TeamVisualDecisionDirectoryResponseSchema.parse(await this.call(input,
        'team.visual_mobile.decision_directory', { ...params }));
      if (result.projectId !== params.projectId
        || result.decisions.some(row => row.decision_id === params.afterDecisionId)) fail('TEAM_VISUAL_DECISION_RESPONSE_INVALID');
      return result;
    }
    // The dispatcher supplies strict JSON. Detach its value snapshot so later
    // caller mutation is not retained across authorization/native-IPC awaits.
    const p = freeze(TeamVisualDecisionRequestSchemas[input.action].parse(input.params)) as Readonly<Record<string, unknown>>;
    input = { ...input, params: p };
    if (input.action === 'team.visual_review.decision_get' || input.action === 'team.visual_review.decision_lookup') {
      const method = input.action === 'team.visual_review.decision_get' ? 'team.visual_mobile.decision_get' : 'team.visual_mobile.decision_lookup';
      const result = TeamVisualDecisionResponseSchemas[input.action].parse(await this.call(input, method, { ...p }));
      if (result.projectId !== p.projectId || ('commandId' in result ? result.commandId !== p.commandId : result.record.decision_id !== p.decisionId)) fail('TEAM_VISUAL_DECISION_RESPONSE_INVALID');
      return result;
    }
    const preparing = input.action === 'team.visual_review.prepare_decision' || input.action === 'team.visual_review.prepare_revoke';
    const lease = await this.lease(input, preparing);
    return this.withLeaseRPC(input, lease, async () => {
    if (preparing) {
      for (const [id, nonce] of lease.nonces) if (this.now() >= nonce.ready.expiresAtMs) lease.nonces.delete(id);
      if (lease.nonces.size >= 64) fail('CAPABILITY_UNAVAILABLE');
      const capture = input.action === 'team.visual_review.prepare_decision' ? this.options.captureReview(input) : undefined;
      capture?.assertCurrent(); capture?.assertAuthorization(lease.authorization);
      if (p.decision === 'approve' && !capture?.receipt) fail('TEAM_VISUAL_DISPLAY_REQUIRED');
      try {
        if (p.decision === 'approve') capture?.assertApprovalCurrent?.();
        const method = input.action === 'team.visual_review.prepare_decision' ? 'team.visual_mobile.prepare_decision' : 'team.visual_mobile.prepare_revoke';
        const raw = await this.call(input, method, { ...p, routeLeaseId: lease.id,
          routeAuthorizationExpiresAtMs: input.route.registration.routeAuthorizationExpiresAtMs }, lease, () => {
          capture?.assertCurrent(); capture?.assertAuthorization(lease.authorization);
          if (p.decision === 'approve') capture?.assertApprovalCurrent?.();
        });
        capture?.assertCurrent(); capture?.assertAuthorization(lease.authorization);
        if (p.decision === 'approve') capture?.assertApprovalCurrent?.();
        const ready = (input.action === 'team.visual_review.prepare_decision'
          ? TeamVisualDecisionResponseSchemas['team.visual_review.prepare_decision']
          : TeamVisualDecisionResponseSchemas['team.visual_review.prepare_revoke']).parse(raw);
        if (ready.expiresAtMs <= this.now() || ready.issuedAtMs > this.now()
          || BigInt(ready.expiresAtMs) > BigInt(lease.route.registration.routeAuthorizationExpiresAtMs)) fail();
        if (ready.schema === 'team-visual-decision-ready/v1') {
          if (!capture || ready.projectId !== capture.projectId || ready.decision !== p.decision
            || ready.reviewSessionId !== capture.open.reviewSessionId || ready.presentationId !== capture.open.presentationId
            || ready.displayGeneration !== capture.open.displayGeneration || ready.candidateId !== capture.open.candidateId
            || ready.sourceRunId !== capture.open.sourceRunId || ready.challengeId !== capture.open.challengeId
            || ready.manifestDigest !== capture.open.manifestDigest || ready.galleryDigest !== capture.open.galleryDigest
            || ready.expiresAtMs > capture.open.expiresAtMs
            || ready.decision === 'approve' && ready.displayReceiptId !== capture.receipt?.displayReceiptId) fail();
        } else if (ready.projectId !== p.projectId || ready.record.decision_id !== p.decisionId
          || !same([...ready.stateIds].sort(), [...p.stateIds as string[]].sort())) fail();
        if (lease.nonces.has(ready.actionNonce)) fail('IDEMPOTENCY_CONFLICT');
        lease.nonces.set(ready.actionNonce, { ready: freeze(ready), capture, used: false });
        return ready;
      } catch (error) {
        // Only the authenticated PC's classified metadata-original failure may
        // preserve an existing rejection. Unknown IPC/authority failures close
        // the whole lease, including a typed error racing an account change.
        if (p.decision === 'approve' && capture?.originalsUnavailable
          && error instanceof Error && 'code' in error && error.code === 'VISUAL_ORIGINALS_UNAVAILABLE') {
          try {
            await this.auth(input, lease);
            capture.assertCurrent(); capture.assertAuthorization(lease.authorization);
            capture.originalsUnavailable();
            for (const [id, nonce] of lease.nonces) {
              if (nonce.ready.schema === 'team-visual-decision-ready/v1'
                && nonce.ready.reviewSessionId === capture.open.reviewSessionId
                && nonce.ready.decision === 'approve') lease.nonces.delete(id);
            }
          } catch (authorityError) { this.dispose(lease); throw authorityError; }
          throw error;
        }
        this.dispose(lease); throw error;
      }
    }
    const nonce = lease.nonces.get(p.actionNonce as string);
    if (!nonce) fail();
    if (nonce.used) fail('IDEMPOTENCY_RESULT_UNKNOWN', true);
    const ready = nonce.ready;
    if (p.projectId !== ready.projectId || this.now() >= ready.expiresAtMs || Number(p.tapAtMs) < ready.issuedAtMs
      || Number(p.tapAtMs) > this.now()) fail();
    if (input.action === 'team.visual_review.decide') {
      if (ready.schema !== 'team-visual-decision-ready/v1' || ready.decision !== p.decision
        || ready.reviewSessionId !== p.reviewSessionId || ready.presentationId !== p.presentationId
        || ready.displayGeneration !== p.displayGeneration) fail();
      nonce.capture?.assertCurrent(); nonce.capture?.assertAuthorization(lease.authorization);
    } else if (ready.schema !== 'team-visual-revoke-ready/v1') fail();
    const checkNonce = () => {
      this.check(input, lease);
      if (lease.nonces.get(p.actionNonce as string) !== nonce) fail();
      if (this.now() >= ready.expiresAtMs) fail();
      nonce.capture?.assertCurrent(); nonce.capture?.assertAuthorization(lease.authorization);
      if (ready.schema === 'team-visual-decision-ready/v1' && ready.decision === 'approve') nonce.capture?.assertApprovalCurrent?.();
    };
    checkNonce();
    nonce.used = true; // Unknown outcomes never reenter the write call.
    const method = input.action === 'team.visual_review.decide' ? 'team.visual_mobile.decide' : 'team.visual_mobile.revoke';
    let dispatched = false;
    try {
    const raw = await this.call(input, method, { ...p, routeLeaseId: lease.id }, lease, () => {
      checkNonce(); dispatched = true;
    });
    checkNonce();
    const result = TeamVisualDecisionResponseSchemas['team.visual_review.decide'].parse(raw);
    const states = ready.schema === 'team-visual-revoke-ready/v1' ? [...ready.stateIds].sort() : ready.stateIds;
    const requirements = ready.schema === 'team-visual-decision-ready/v1' ? ready.requirementIds
      : [...new Set(ready.record.effective_states.filter(s => ready.stateIds.includes(s.state_id)).flatMap(s => s.requirement_ids))].sort();
    if (result.projectId !== ready.projectId || result.commandId !== p.commandId || result.eventId !== p.eventId
      || result.record.decision !== (ready.schema === 'team-visual-decision-ready/v1' ? ready.decision : 'revoke')
      || result.record.candidate_id !== (ready.schema === 'team-visual-decision-ready/v1' ? ready.candidateId : ready.record.candidate_id)
      || result.record.recorded_version !== ready.expectedDecisionVersion + 1
      || !same(result.record.state_ids, states) || !same(result.record.requirement_ids, requirements)) fail('TEAM_VISUAL_DECISION_RESPONSE_INVALID', true);
    return result;
    } catch (error) {
      if (!dispatched) throw error;
      const code = error && typeof error === 'object' && 'code' in error && typeof error.code === 'string'
        ? error.code : 'TEAM_VISUAL_DECISION_RESULT_UNKNOWN';
      const unknown = new TerminalRouteError(code, 'unknown');
      Object.defineProperty(unknown, 'cause', { value: error });
      throw unknown;
    }
    });
  }
}

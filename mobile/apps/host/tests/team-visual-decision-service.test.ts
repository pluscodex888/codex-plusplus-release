import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  TeamVisualDecisionRequestSchemas, type TeamVisualDecisionAction, type TeamVisualDecisionReady,
  type TeamVisualRevokeReady, type TeamVisualDecisionRecord, type TeamVisualReviewOpen,
} from '@codex-mobile/protocol';
import { HostTeamVisualDecisionServiceV1 } from '../src/terminal-ipc/team-visual-decision-service.js';
import type { TeamVisualDecisionDispatchV1 } from '../src/terminal-ipc/team-visual-decision-dispatch.js';
import { TerminalRouteRegistry, TerminalRouteError, type TerminalNetworkRouteRegistrationV1 } from '../src/terminal-ipc/terminal-route-registry.js';

const corpus = JSON.parse(readFileSync(new URL('../../../packages/protocol/tests/fixtures/team-visual-decision.json', import.meta.url), 'utf8')) as {
  cases: { name: string; raw: string }[];
};
function golden<T>(name: string): T {
  const value = corpus.cases.find(row => row.name === name);
  if (!value) throw new Error(`missing golden ${name}`);
  return JSON.parse(value.raw) as T;
}
const uuid = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const id = (n: number) => n.toString(16).padStart(32, '0');
const scope = { expectedRuntimeInstanceId: uuid(1), expectedAppServerInstanceId: uuid(2), threadId: 'thread-visual' };
type Reply = Record<string, any>; // Deliberately permits adversarial IPC response mutations.
const cleanups: Array<() => Promise<void>> = [];
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(100000); });
afterEach(async () => { for (const clean of cleanups.splice(0)) await clean(); vi.useRealTimers(); });
function deferred() { let resolve!: () => void; const promise = new Promise<void>(done => { resolve = done; }); return { promise, resolve }; }
const exact = (value: Record<string, unknown>, fields: string[]) => expect(Object.keys(value).sort()).toEqual([...fields].sort());

/** The service and authenticated RouteState validation/capture are real. The
 * original review capture, PC dedicated IPC, account source and NA recorded
 * replies are fixtures: this is not a device signature or end-to-end test. */
function fixture(options: { receipt?: boolean; allStatesCurrent?: boolean; routeExpiry?: number; metadata?: boolean } = {}) {
  const readyTemplate = golden<TeamVisualDecisionReady>('prepare_decision-response');
  const historical = golden<{ record: TeamVisualDecisionRecord }>('decision_get-response').record;
  historical.created_at_ms = 90000;
  if (options.allStatesCurrent) historical.effective_states = golden<{ record: TeamVisualDecisionRecord }>('decide-response').record.effective_states;
  const open: TeamVisualReviewOpen = { schema: 'team-visual-review-open/v1', reviewSessionId: readyTemplate.reviewSessionId,
    presentationId: readyTemplate.presentationId, displayGeneration: 1, challengeId: readyTemplate.challengeId,
    candidateId: readyTemplate.candidateId, sourceRunId: readyTemplate.sourceRunId,
    manifestDigest: readyTemplate.manifestDigest, galleryDigest: readyTemplate.galleryDigest, expiresAtMs: 400000,
    images: [{ imageId: 'hero', sha256: 'f'.repeat(64), sizeBytes: 12, mimeType: 'image/png', widthPx: 3, heightPx: 2 }], approval: 'not_approved' };
  const authorization = { siteBaseURL: 'https://answer.test', accessToken: 'fixture-token', answerUserId: 'owner-1', authGeneration: '1' };
  const originalAuthorization = { ...authorization };
  const receipt = { schema: 'team-visual-review-receipt/v1' as const, reviewSessionId: open.reviewSessionId,
    displayReceiptId: readyTemplate.displayReceiptId!, challengeId: open.challengeId, receiptDigest: 'c'.repeat(64),
    manifestDigest: open.manifestDigest, galleryDigest: open.galleryDigest, approval: 'not_approved' as const };
  let reviewCurrent = true, hostCurrent = true, missingLookup = false, nextNonce = 1000;
  let hook: (stage: string, params?: Reply) => void | Promise<void> = () => {};
  let mutate: (method: string, reply: Reply) => void = () => {};
  const calls: Array<{ method: string; params: Reply; timeoutMs: number }> = [];
  const privateReady = new Map<string, TeamVisualDecisionReady | TeamVisualRevokeReady>();
  const releases: Array<() => void> = [], pending: Promise<unknown>[] = [];
  let originalFailed = false;
  const captureReview = vi.fn((input: TeamVisualDecisionDispatchV1) => {
    if (!reviewCurrent || input.params.reviewSessionId !== open.reviewSessionId) throw Error('REVIEW_CLOSED');
    return { projectId: readyTemplate.projectId, open: structuredClone(open), ...(options.receipt === false || originalFailed ? {} : { receipt }),
      ...(options.metadata ? {
        originalsUnavailable() { if (!reviewCurrent) throw Error('REVIEW_CLOSED'); originalFailed = true; },
        assertApprovalCurrent() { if (originalFailed) throw Object.assign(Error('original failed'), { code: 'VISUAL_ORIGINALS_UNAVAILABLE' }); },
      } : {}),
      assertCurrent() { if (!reviewCurrent) throw Error('REVIEW_CLOSED'); },
      assertAuthorization(value: unknown) { if (JSON.stringify(value) !== JSON.stringify(originalAuthorization)) throw Error('REVIEW_OWNER_CHANGED'); } };
  });
  const getAuthorization = vi.fn(async () => { await hook('auth'); return { ...authorization }; });
  const baseFields = Object.keys(scope);
  const call = vi.fn(async (method: string, params: Reply, timeoutMs: number) => {
    calls.push({ method, params: structuredClone(params), timeoutMs });
    expect(params).toMatchObject(scope);
    await hook(method, params);
    let response: Reply;
    if (method === 'team.visual_mobile.decision_close') {
      exact(params, [...baseFields, 'routeLeaseId']);
      response = { schema: 'team-visual-mobile-decision-closed/v1', routeLeaseId: params.routeLeaseId, closed: true };
    } else if (method === 'team.visual_mobile.prepare_decision') {
      exact(params, [...baseFields, 'reviewSessionId', 'decision', 'routeLeaseId', 'routeAuthorizationExpiresAtMs']);
      response = { ...structuredClone(readyTemplate), actionNonce: uuid(nextNonce++), issuedAtMs: Date.now(), expiresAtMs: Date.now() + 60000,
        decision: params.decision, displayReceiptId: params.decision === 'approve' ? receipt.displayReceiptId : null };
      privateReady.set(response.actionNonce, response as TeamVisualDecisionReady);
    } else if (method === 'team.visual_mobile.prepare_revoke') {
      exact(params, [...baseFields, 'projectId', 'decisionId', 'stateIds', 'routeLeaseId', 'routeAuthorizationExpiresAtMs']);
      response = { schema: 'team-visual-revoke-ready/v1', actionNonce: uuid(nextNonce++), issuedAtMs: Date.now(), expiresAtMs: Date.now() + 60000,
        projectId: params.projectId, stateIds: [...params.stateIds].sort(), expectedDecisionVersion: historical.current_scope_version,
        record: structuredClone(historical) };
      privateReady.set(response.actionNonce, response as TeamVisualRevokeReady);
    } else if (method === 'team.visual_mobile.decision_get') {
      exact(params, [...baseFields, 'projectId', 'decisionId']);
      response = { schema: 'team-visual-decision-read/v1', projectId: params.projectId, record: structuredClone(historical) };
    } else if (method === 'team.visual_mobile.decision_lookup') {
      exact(params, [...baseFields, 'projectId', 'commandId']);
      response = { schema: 'team-visual-decision-lookup/v1', projectId: params.projectId, commandId: params.commandId,
        outcome: missingLookup ? 'not_found' : 'recorded', record: missingLookup ? null : structuredClone(historical) };
    } else if (method === 'team.visual_mobile.decide' || method === 'team.visual_mobile.revoke') {
      const common = [...baseFields, 'projectId', 'commandId', 'eventId', 'inputText', 'tapAtMs', 'foregroundGeneration', 'actionNonce', 'routeLeaseId'];
      exact(params, method.endsWith('.decide') ? [...common, 'reviewSessionId', 'presentationId', 'displayGeneration', 'decision'] : common);
      const prepared = privateReady.get(params.actionNonce); if (!prepared) throw Error('PC_NONCE_MISSING');
      const decision = prepared.schema === 'team-visual-decision-ready/v1' ? prepared.decision : 'revoke';
      const states = prepared.stateIds;
      const requirements = prepared.schema === 'team-visual-decision-ready/v1' ? prepared.requirementIds
        : [...new Set(prepared.record.effective_states.filter(s => states.includes(s.state_id)).flatMap(s => s.requirement_ids))].sort();
      const record = golden<{ record: TeamVisualDecisionRecord }>('decide-response').record;
      record.decision_id = id(700); record.decision = decision; record.recorded_version = prepared.expectedDecisionVersion + 1;
      record.current_scope_version = record.recorded_version; record.state_ids = [...states]; record.requirement_ids = [...requirements]; record.created_at_ms = Date.now();
      record.effective_states = states.map(state => ({ ...record.effective_states.find(s => s.state_id === state)!, decision_id: record.decision_id,
        decision_version: record.recorded_version, state: ({ approve: 'approved', reject: 'rejected', revoke: 'revoked' } as const)[decision] }));
      response = { schema: 'team-visual-decision-recorded/v1', projectId: params.projectId, commandId: params.commandId, eventId: params.eventId, record };
    } else throw Error(`unexpected private method ${method}`);
    response = structuredClone(response); mutate(method, response); return response;
  });
  const service = new HostTeamVisualDecisionServiceV1({ runtime: { call }, authorization: { getAuthorization }, captureReview });
  const registry = new TerminalRouteRegistry('7', { revision: '1', enabled: true, auditState: 'ready' });
  const registration: TerminalNetworkRouteRegistrationV1 = { terminalId: '7', routeSessionId: uuid(10), routeConnectionId: uuid(11),
    mobileClientInstanceId: uuid(12), desktopBindId: uuid(13), connectionEpoch: '1', ownershipRevision: '1', localControlPolicyRevision: '1',
    authorizationProfile: 'read_write', routeAuthorizationExpiresAtMs: String(options.routeExpiry ?? 600000), nextMobileE2eSequence: '1' };
  registry.establish(registration);
  let sequence = 0;
  const request = (action: TeamVisualDecisionAction, extra: Reply, lifetime = 120000) => {
    const { nextMobileE2eSequence: _next, ...fixed } = registration;
    const context = { ...fixed, e2eSequence: String(++sequence), rpcId: uuid(100 + sequence), deadlineAtMs: String(Date.now() + lifetime) };
    const params = TeamVisualDecisionRequestSchemas[action].parse({ ...scope, ...extra });
    registry.validateAndAdvance(context, { v: 1, type: 'request', id: context.rpcId, action, payload: JSON.stringify(params), seq: sequence, ts: Date.now() });
    const route = registry.captureCurrentRoute(context), controller = new AbortController();
    const assertHostCurrent = () => { if (!hostCurrent) throw Error('HOST_REPLACED'); };
    const assertLifetime = () => { assertHostCurrent(); route.assertCurrent(); };
    const input: TeamVisualDecisionDispatchV1 = { action, params, context, route, signal: controller.signal, assertHostCurrent, assertLifetime,
      assertCurrent() { assertLifetime(); if (controller.signal.aborted || Date.now() >= Number(context.deadlineAtMs)) throw new TerminalRouteError('RPC_EXPIRED'); } };
    return { input, controller, run() { const result = service.dispatch(input); pending.push(result.catch(() => undefined)); return result; } };
  };
  const dispatch = (action: TeamVisualDecisionAction, extra: Reply) => request(action, extra).run();
  const prepare = (decision: 'approve' | 'reject' = 'approve') => dispatch('team.visual_review.prepare_decision', { reviewSessionId: open.reviewSessionId, decision }) as Promise<TeamVisualDecisionReady>;
  const prepareRevoke = (stateIds = ['checkout']) => dispatch('team.visual_review.prepare_revoke', {
    projectId: readyTemplate.projectId, decisionId: historical.decision_id, stateIds }) as Promise<TeamVisualRevokeReady>;
  const tap = (ready: TeamVisualDecisionReady | TeamVisualRevokeReady, patch: Reply = {}) => ({ projectId: ready.projectId,
    commandId: uuid(20), eventId: uuid(21), inputText: '采用此版', tapAtMs: Date.now(), foregroundGeneration: 1, actionNonce: ready.actionNonce,
    ...(ready.schema === 'team-visual-decision-ready/v1' ? { reviewSessionId: ready.reviewSessionId, presentationId: ready.presentationId,
      displayGeneration: ready.displayGeneration, decision: ready.decision } : {}), ...patch });
  const closeRoute = () => registry.close({ scope: 'route', routeSessionId: registration.routeSessionId, routeConnectionId: registration.routeConnectionId, reasonCode: 'test_close' });
  const writes = () => calls.filter(row => ['team.visual_mobile.decide', 'team.visual_mobile.revoke'].includes(row.method));
  const closes = () => calls.filter(row => row.method === 'team.visual_mobile.decision_close');
  cleanups.push(async () => { releases.forEach(release => release()); service.close();
    registry.close({ scope: 'all', routeSessionId: null, routeConnectionId: null, reasonCode: 'test_cleanup' });
    await Promise.allSettled(pending); });
  return { service, registry, registration, request, dispatch, prepare, prepareRevoke, tap, closeRoute, writes, closes, calls,
    open, historical, authorization, captureReview, getAuthorization, readyTemplate,
    setReviewCurrent: (value: boolean) => { reviewCurrent = value; }, setHostCurrent: (value: boolean) => { hostCurrent = value; },
    setMissing: () => { missingLookup = true; }, setHook: (value: typeof hook) => { hook = value; }, setMutate: (value: typeof mutate) => { mutate = value; },
    reestablish() { registry.establish(registration); sequence = 0; },
    hold(stage: string) { const entered = deferred(), release = deferred(); releases.push(release.resolve); let armed = true;
      hook = async value => { if (armed && value === stage) { armed = false; entered.resolve(); await release.promise; } };
      return { entered: entered.promise, release: release.resolve }; },
  };
}

describe('Host dedicated mobile decision route and authority', () => {
  it('cannot publish a late approval ready after a concurrent original failure, preserving the rejection', async () => {
    const f = fixture({ metadata: true }), reject = await f.prepare('reject');
    const entered = deferred(), released = deferred(); let approves = 0;
    f.setHook(async (method, params) => {
      if (!method.endsWith('.prepare_decision') || params?.decision !== 'approve') return;
      if (++approves === 1) { entered.resolve(); await released.promise; return; }
      throw Object.assign(Error('original failed'), { code: 'VISUAL_ORIGINALS_UNAVAILABLE' });
    });
    const late = f.prepare(); await entered.promise;
    try { await expect(f.prepare()).rejects.toMatchObject({ code: 'VISUAL_ORIGINALS_UNAVAILABLE' }); }
    finally { released.resolve(); }
    await expect(late).rejects.toMatchObject({ code: 'VISUAL_ORIGINALS_UNAVAILABLE' });
    expect(f.closes()).toHaveLength(0);
    await expect(f.dispatch('team.visual_review.decide', f.tap(reject))).resolves.toMatchObject({ record: { decision: 'reject' } });
    expect(f.writes()).toHaveLength(1);
  });

  it('retains an existing rejection and invalidates approval after a classified original failure', async () => {
    const f = fixture({ metadata: true }), approve = await f.prepare(), reject = await f.prepare('reject');
    const failure = Object.assign(Error('original changed'), { code: 'VISUAL_ORIGINALS_UNAVAILABLE' });
    f.setHook((method, params) => { if (method.endsWith('.prepare_decision') && params?.decision === 'approve') throw failure; });
    await expect(f.prepare()).rejects.toBe(failure);
    expect(f.closes()).toHaveLength(0);
    await expect(f.dispatch('team.visual_review.decide', f.tap(approve))).rejects.toThrow();
    expect(f.writes()).toHaveLength(0);
    await expect(f.prepare()).rejects.toMatchObject({ code: 'TEAM_VISUAL_DISPLAY_REQUIRED' });
    await expect(f.dispatch('team.visual_review.decide', f.tap(reject))).resolves.toMatchObject({ record: { decision: 'reject' } });
    expect(f.writes()).toHaveLength(1);
  });

  it.each(['owner', 'review', 'route', 'host', 'unknown', 'legacy'])('does not retain a rejection for %s failure', async kind => {
    const f = fixture({ metadata: kind !== 'legacy' }), reject = await f.prepare('reject');
    f.setHook((method, params) => {
      if (!method.endsWith('.prepare_decision') || params?.decision !== 'approve') return;
      if (kind === 'owner') f.authorization.authGeneration = 'changed';
      if (kind === 'review') f.setReviewCurrent(false);
      if (kind === 'route') f.closeRoute();
      if (kind === 'host') f.setHostCurrent(false);
      throw Object.assign(Error('failure'), { code: kind === 'unknown' ? 'SOURCE_REJECTED' : 'VISUAL_ORIGINALS_UNAVAILABLE' });
    });
    await expect(f.prepare()).rejects.toThrow();
    expect(f.closes()).toHaveLength(kind === 'host' ? 0 : 1);
    await expect(async () => f.dispatch('team.visual_review.decide', f.tap(reject))).rejects.toThrow();
    expect(f.writes()).toHaveLength(0);
  });

  it('prepares and writes through different per-RPC capture wrappers of the same live RouteState', async () => {
    const f = fixture(); const first = f.request('team.visual_review.prepare_decision', { reviewSessionId: f.open.reviewSessionId, decision: 'approve' });
    const ready = await first.run() as TeamVisualDecisionReady;
    const second = f.request('team.visual_review.decide', f.tap(ready));
    expect(second.input.route).not.toBe(first.input.route); expect(second.input.route.signal).toBe(first.input.route.signal);
    const response = await second.run() as Reply;
    expect(response.record.decision).toBe('approve'); expect(response.record.state_ids).toEqual(ready.stateIds);
    expect(response).not.toHaveProperty('approved'); expect(f.writes()).toHaveLength(1);
    expect(f.writes()[0].params.routeLeaseId).toBe(f.calls[0].params.routeLeaseId);
    expect(f.calls[0].params.routeAuthorizationExpiresAtMs).toBe(f.registration.routeAuthorizationExpiresAtMs);
    expect(f.registry.nextDesktopEnvelopeSequence(f.registration.routeSessionId, f.registration.routeConnectionId)).toBe(1);
  });

  it('blocks approve without a display receipt while allowing reject before or after display', async () => {
    const unseen = fixture({ receipt: false });
    await expect(unseen.prepare()).rejects.toMatchObject({ code: 'TEAM_VISUAL_DISPLAY_REQUIRED' });
    expect(unseen.calls).toHaveLength(0);
    for (const f of [unseen, fixture()]) {
      const ready = await f.prepare('reject'); expect(ready.displayReceiptId).toBeNull();
      const result = await f.dispatch('team.visual_review.decide', f.tap(ready)) as Reply;
      expect(result.record.decision).toBe('reject');
    }
  });

  it('closes the original private lease on same-ID route ABA and never transfers the old nonce', async () => {
    const f = fixture(), prepared = f.request('team.visual_review.prepare_decision', { reviewSessionId: f.open.reviewSessionId, decision: 'approve' });
    const ready = await prepared.run() as TeamVisualDecisionReady, oldSignal = prepared.input.route.signal;
    f.closeRoute(); expect(oldSignal.aborted).toBe(true); expect(f.closes()).toHaveLength(1);
    f.reestablish();
    const fresh = f.request('team.visual_review.decide', f.tap(ready));
    expect(fresh.input.route.signal).not.toBe(oldSignal); await expect(fresh.run()).rejects.toThrow();
    expect(f.writes()).toHaveLength(0);
    const newer = await f.prepare(); expect(newer.actionNonce).not.toBe(ready.actionNonce);
    const prepares = f.calls.filter(row => row.method.endsWith('.prepare_decision'));
    expect(prepares[1].params.routeLeaseId).not.toBe(prepares[0].params.routeLeaseId);
  });

  it('cannot adopt a nonce from another simultaneously authenticated route', async () => {
    const f = fixture(), ready = await f.prepare();
    f.registration.routeConnectionId = uuid(90); f.reestablish();
    await expect(f.dispatch('team.visual_review.decide', f.tap(ready))).rejects.toThrow();
    expect(f.writes()).toHaveLength(0);
    await f.prepare();
    const prepares = f.calls.filter(row => row.method.endsWith('.prepare_decision'));
    expect(prepares[1].params.routeLeaseId).not.toBe(prepares[0].params.routeLeaseId);
  });

  it('detaches request facts before authorization yields', async () => {
    const f = fixture(), hold = f.hold('auth');
    const request = f.request('team.visual_review.prepare_decision', { reviewSessionId: f.open.reviewSessionId, decision: 'approve' });
    const pending = request.run(); await hold.entered;
    try { (request.input.params as Reply).decision = 'reject'; } finally { hold.release(); }
    expect((await pending as TeamVisualDecisionReady).decision).toBe('approve');
    expect(f.calls.find(row => row.method.endsWith('.prepare_decision'))!.params.decision).toBe('approve');
  });

  it.each(['auth', 'team.visual_mobile.prepare_decision'])('deadline abort at %s immediately closes a private lease and rejects late ready', async stage => {
    const f = fixture(); await f.prepare('reject'); // existing original route/private lease
    const hold = f.hold(stage), request = f.request('team.visual_review.prepare_decision', { reviewSessionId: f.open.reviewSessionId, decision: 'approve' });
    const pending = request.run(); await hold.entered;
    try { request.controller.abort(); expect(f.closes()).toHaveLength(1); }
    finally { hold.release(); }
    await expect(pending).rejects.toThrow(); expect(f.writes()).toHaveLength(0);
  });

  it('rejects a late prepare after Host service close without reviving its private lease', async () => {
    const f = fixture(), hold = f.hold('team.visual_mobile.prepare_decision'), pending = f.prepare(); await hold.entered;
    try { f.service.close(); expect(f.closes()).toHaveLength(1); } finally { hold.release(); }
    await expect(pending).rejects.toThrow(); expect(f.writes()).toHaveLength(0);
  });

  it('does not send a stale prepare if the original review closes during its authorization await', async () => {
    const f = fixture(); await f.prepare('reject');
    const hold = f.hold('auth'), pending = f.prepare(); await hold.entered;
    try { f.setReviewCurrent(false); } finally { hold.release(); }
    await expect(pending).rejects.toThrow();
    expect(f.calls.filter(row => row.method.endsWith('.prepare_decision'))).toHaveLength(1);
    expect(f.closes()).toHaveLength(1);
  });

  it.each(['review', 'nonce', 'owner', 'abort'] as const)('rechecks %s after pre-write authorization awaits before crossing private IPC', async reason => {
    const f = fixture(), ready = await f.prepare(), hold = f.hold('auth'), request = f.request('team.visual_review.decide', f.tap(ready));
    const pending = request.run(); await hold.entered;
    try {
      if (reason === 'review') f.setReviewCurrent(false);
      if (reason === 'nonce') vi.setSystemTime(ready.expiresAtMs);
      if (reason === 'owner') f.authorization.authGeneration = '2';
      if (reason === 'abort') { request.controller.abort(); expect(f.closes()).toHaveLength(1); }
    } finally { hold.release(); }
    await expect(pending).rejects.toThrow(); expect(f.writes()).toHaveLength(0);
  });

  it.each(['owner', 'review', 'nonce', 'abort', 'route'] as const)('a %s change after the private write boundary returns unknown, never a second write', async reason => {
    const f = fixture(), ready = await f.prepare(), hold = f.hold('team.visual_mobile.decide'), request = f.request('team.visual_review.decide', f.tap(ready));
    const pending = request.run(); await hold.entered;
    try {
      if (reason === 'owner') f.authorization.answerUserId = 'owner-2';
      if (reason === 'review') f.setReviewCurrent(false);
      if (reason === 'nonce') vi.setSystemTime(ready.expiresAtMs);
      if (reason === 'abort') request.controller.abort();
      if (reason === 'route') f.closeRoute();
    } finally { hold.release(); }
    await expect(pending).rejects.toMatchObject({ dispatchOutcome: 'unknown' }); expect(f.writes()).toHaveLength(1);
  });

  it('a used nonce returns reconciliation-only unknown for same or changed commands', async () => {
    const f = fixture(), ready = await f.prepare();
    f.setHook(method => { if (method === 'team.visual_mobile.decide') throw Error('lost PC reply after possible NA commit'); });
    await expect(f.dispatch('team.visual_review.decide', f.tap(ready))).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    f.setHook(() => {});
    for (const patch of [{}, { commandId: uuid(30) }, { eventId: uuid(31), inputText: 'changed' }]) {
      await expect(f.dispatch('team.visual_review.decide', f.tap(ready, patch))).rejects.toMatchObject({ code: 'IDEMPOTENCY_RESULT_UNKNOWN', dispatchOutcome: 'unknown' });
    }
    expect(f.writes()).toHaveLength(1);
  });

  it('read/lookup on a new route work without old review/capture and keep not_found distinct from failures', async () => {
    const f = fixture(); f.setReviewCurrent(false);
    const get = () => f.dispatch('team.visual_review.decision_get', { projectId: f.readyTemplate.projectId, decisionId: f.historical.decision_id });
    const lookup = () => f.dispatch('team.visual_review.decision_lookup', { projectId: f.readyTemplate.projectId, commandId: uuid(20) });
    const historical = await get() as Reply;
    expect(historical.record.decision).toBe('approve'); expect(historical.record.effective_states[1].state).toBe('rejected');
    expect(historical).not.toHaveProperty('approved'); expect(f.captureReview).not.toHaveBeenCalled();
    f.closeRoute(); f.reestablish(); expect((await lookup() as Reply).outcome).toBe('recorded');
    f.setMissing(); expect(await lookup()).toMatchObject({ outcome: 'not_found', record: null });
    f.setHook(method => { if (method === 'team.visual_mobile.decision_lookup') throw Error('NA offline'); });
    await expect(lookup()).rejects.toThrow('NA offline'); expect(f.writes()).toHaveLength(0); expect(f.closes()).toHaveLength(0);
  });

  it.each(['siteBaseURL', 'accessToken', 'answerUserId', 'authGeneration'] as const)('rejects a read result if captured authorization %s changes across IPC', async field => {
    const f = fixture(), hold = f.hold('team.visual_mobile.decision_get');
    const pending = f.dispatch('team.visual_review.decision_get', { projectId: f.readyTemplate.projectId, decisionId: f.historical.decision_id });
    await hold.entered;
    try { f.authorization[field] += '-changed'; } finally { hold.release(); }
    await expect(pending).rejects.toMatchObject({ code: 'AUTHORIZATION_CHANGED' });
    expect(f.captureReview).not.toHaveBeenCalled(); expect(f.writes()).toHaveLength(0);
  });

  it('revoke uses current target facts without an old review, and sorts subset states and requirements', async () => {
    const f = fixture({ allStatesCurrent: true }); f.setReviewCurrent(false);
    const ready = await f.prepareRevoke(['checkout.loading', 'checkout']);
    expect(ready.stateIds).toEqual(['checkout', 'checkout.loading']); expect(f.captureReview).not.toHaveBeenCalled();
    const result = await f.dispatch('team.visual_review.revoke', f.tap(ready)) as Reply;
    expect(result.record.decision).toBe('revoke'); expect(result.record.state_ids).toEqual(['checkout', 'checkout.loading']);
    expect(result.record.requirement_ids).toEqual(['accessibility', 'design']); expect(f.writes()).toHaveLength(1);
  });

  it('rejects revoke prepare when selected states have been replaced by a newer decision', async () => {
    const f = fixture();
    await expect(f.prepareRevoke(['checkout.loading'])).rejects.toThrow();
    expect(f.writes()).toHaveLength(0); expect(f.closes()).toHaveLength(1);
  });

  it('preserves a historical write record with a newer current rejection projection', async () => {
    const f = fixture(), ready = await f.prepare();
    f.setMutate((method, reply) => { if (method.endsWith('.decide')) { reply.record.current_scope_version = 2;
      Object.assign(reply.record.effective_states[1], { decision_id: id(701), candidate_id: id(702), decision_version: 2, state: 'rejected' }); } });
    const result = await f.dispatch('team.visual_review.decide', f.tap(ready)) as Reply;
    expect(result.record.decision).toBe('approve'); expect(result.record.effective_states[1].state).toBe('rejected');
    expect(result).not.toHaveProperty('approved');
  });
});

describe('Host rejects misbound native decision responses', () => {
  it.each(['projectId', 'reviewSessionId', 'presentationId', 'displayGeneration', 'candidateId', 'sourceRunId',
    'challengeId', 'manifestDigest', 'galleryDigest', 'displayReceiptId', 'decision'] as const)('rejects prepare mismatch %s and closes its private lease', async field => {
    const f = fixture();
    f.setMutate((method, reply) => { if (method.endsWith('.prepare_decision')) {
      reply[field] = field === 'displayGeneration' ? 2 : field === 'decision' ? 'reject' : field.endsWith('Digest') ? '0'.repeat(64)
        : ['reviewSessionId', 'presentationId'].includes(field) ? uuid(900) : id(900);
      if (field === 'decision') reply.displayReceiptId = null;
    } });
    await expect(f.prepare()).rejects.toThrow(); expect(f.closes()).toHaveLength(1); expect(f.writes()).toHaveLength(0);
  });

  it.each(['already_expired', 'future_issued', 'beyond_review', 'beyond_route'] as const)('rejects %s prepare lifetime', async kind => {
    const f = fixture({ routeExpiry: kind === 'beyond_route' ? 140000 : 600000 });
    if (kind === 'beyond_review') f.open.expiresAtMs = 140000;
    f.setMutate((method, reply) => { if (method.endsWith('.prepare_decision')) {
      if (kind === 'already_expired') { reply.issuedAtMs = Date.now() - 1000; reply.expiresAtMs = Date.now(); }
      if (kind === 'future_issued') { reply.issuedAtMs = Date.now() + 1; reply.expiresAtMs = Date.now() + 60000; }
    } });
    await expect(f.prepare()).rejects.toThrow(); expect(f.closes()).toHaveLength(1);
  });

  it.each(['project', 'command', 'event', 'decision', 'candidate', 'version', 'states', 'requirements', 'extra'] as const)(
    'treats write response mismatch %s as unknown and forbids another private write', async field => {
      const f = fixture(), ready = await f.prepare();
      f.setMutate((method, reply) => { if (!method.endsWith('.decide')) return;
        if (field === 'project') reply.projectId = id(900);
        if (field === 'command') reply.commandId = uuid(900);
        if (field === 'event') reply.eventId = uuid(900);
        if (field === 'decision') { reply.record.decision = 'reject'; reply.record.effective_states.forEach((s: Reply) => { s.state = 'rejected'; }); }
        if (field === 'candidate') { reply.record.candidate_id = id(900); reply.record.effective_states.forEach((s: Reply) => { s.candidate_id = id(900); }); }
        if (field === 'version') { reply.record.recorded_version = 2; reply.record.current_scope_version = 2; reply.record.effective_states.forEach((s: Reply) => { s.decision_version = 2; }); }
        if (field === 'states') { reply.record.state_ids.reverse(); reply.record.effective_states.reverse(); }
        if (field === 'requirements') reply.record.requirement_ids.reverse();
        if (field === 'extra') reply.signature = 'forged';
      });
      await expect(f.dispatch('team.visual_review.decide', f.tap(ready))).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
      await expect(f.dispatch('team.visual_review.decide', f.tap(ready))).rejects.toMatchObject({ code: 'IDEMPOTENCY_RESULT_UNKNOWN' });
      expect(f.writes()).toHaveLength(1);
    });

  it.each(['get-project', 'get-decision', 'lookup-project', 'lookup-command', 'lookup-false-not-found'] as const)('rejects misbound read %s', async kind => {
    const f = fixture(); f.setReviewCurrent(false);
    f.setMutate((_method, reply) => {
      if (kind.endsWith('project')) reply.projectId = id(900);
      if (kind === 'get-decision') { reply.record.decision_id = id(900); reply.record.effective_states[0].decision_id = id(900); }
      if (kind === 'lookup-command') reply.commandId = uuid(900);
      if (kind === 'lookup-false-not-found') reply.outcome = 'not_found';
    });
    const action = kind.startsWith('get') ? 'team.visual_review.decision_get' : 'team.visual_review.decision_lookup';
    await expect(f.dispatch(action, { projectId: f.readyTemplate.projectId,
      ...(kind.startsWith('get') ? { decisionId: f.historical.decision_id } : { commandId: uuid(20) }) })).rejects.toThrow();
    expect(f.captureReview).not.toHaveBeenCalled(); expect(f.writes()).toHaveLength(0);
  });
});

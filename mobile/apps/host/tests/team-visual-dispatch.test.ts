import { randomUUID } from 'node:crypto';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TerminalRequestDispatcher } from '../src/terminal-ipc/terminal-request-dispatcher.js';
import { TerminalRouteRegistry } from '../src/terminal-ipc/terminal-route-registry.js';
import { DesktopRuntimeEventStoreV1 } from '../src/terminal-ipc/desktop-runtime-event-store.js';
import type { TeamVisualReviewDispatchV1 } from '../src/terminal-ipc/team-visual-review-dispatch.js';
import { TEAM_VISUAL_REVIEW_ACTIONS, TERMINAL_NETWORK_READ_ACTIONS_V1,
  TERMINAL_NETWORK_WRITE_OPERATIONS_V1, isTerminalNetworkActionV1 } from '@codex-mobile/protocol';

const scope = { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'thread-team' };
const session = randomUUID(), command = randomUUID(), id = 'a'.repeat(32), sha = 'b'.repeat(64);
const image = { imageId: 'design', sha256: sha, sizeBytes: 100, mimeType: 'image/png', widthPx: 10, heightPx: 10 };
const open = { schema: 'team-visual-review-open/v1', reviewSessionId: session, presentationId: randomUUID(),
  displayGeneration: 1, challengeId: id, candidateId: id, sourceRunId: id, manifestDigest: sha,
  galleryDigest: sha, expiresAtMs: Date.now() + 60000, images: [image], approval: 'not_approved' };
const params: Record<string, object> = {
  'team.visual_review.list': { ...scope, afterCandidateId: '' },
  'team.visual_review.open': { ...scope, commandId: command, sourceRunId: id, candidateId: id },
  'team.visual_review.image_access': { ...scope, reviewSessionId: session, imageId: 'design' },
  'team.visual_review.displayed': { ...scope, commandId: command, reviewSessionId: session, displayGeneration: 1,
    images: [{ imageId: 'design', displayEventId: 'seen-1', decodedWidth: 10, decodedHeight: 10, displayedAtMs: Date.now() }] },
  'team.visual_review.close': { ...scope, reviewSessionId: session },
};
const list = { schema: 'team-visual-review-list/v1', candidates: [], nextCandidateId: '' };
const paths: string[] = [];
afterEach(async () => { for (const path of paths.splice(0)) await rm(path, { recursive: true, force: true }); });
async function fixture(profile: 'read_only' | 'read_write' = 'read_write', installed = true) {
  const dataDir = await mkdtemp(join(tmpdir(), 'visual-dispatch-')); paths.push(dataDir);
  const registry = new TerminalRouteRegistry('7', { revision: '1', enabled: true, auditState: 'ready' });
  const registration = { terminalId: '7', routeSessionId: randomUUID(), routeConnectionId: randomUUID(),
    mobileClientInstanceId: randomUUID(), desktopBindId: randomUUID(), connectionEpoch: '1', ownershipRevision: '1',
    localControlPolicyRevision: '1', authorizationProfile: profile, routeAuthorizationExpiresAtMs: String(Date.now() + 300000), nextMobileE2eSequence: '1' as const };
  registry.establish(registration);
  const dispatch = vi.fn(async (input: TeamVisualReviewDispatchV1): Promise<unknown> => {
    input.assertCurrent(); return input.action === 'team.visual_review.open' ? open : list;
  });
  const close = vi.fn();
  const runtime = { call: vi.fn(async (_method: string, _params?: unknown, _timeout?: number): Promise<unknown> => ({})) };
  const audit = { append: vi.fn(async (_record: unknown) => undefined) };
  const dispatcher = new TerminalRequestDispatcher({ routeRegistry: registry, runtime: runtime as any, audit, dataDir,
    eventStore: new DesktopRuntimeEventStoreV1(), execution: { cwd: dataDir, approvalPolicy: 'on-request', sandbox: 'workspace-write' },
    ...(installed ? { teamVisualReview: { dispatch, close } } : {}) });
  await dispatcher.start();
  let sequence = 0;
  const send = async (action: string, raw = JSON.stringify(params[action] ?? {}), key?: string, duration = 2000) => {
    const rpcId = randomUUID(), seq = ++sequence;
    const operation = TERMINAL_NETWORK_WRITE_OPERATIONS_V1[action as keyof typeof TERMINAL_NETWORK_WRITE_OPERATIONS_V1];
    const request = { v: 1, type: 'request', id: rpcId, action, payload: raw, seq, ts: Date.now(),
      ...(operation ? { idempotencyKey: key ?? `${operation}:${command}` } : key ? { idempotencyKey: key } : {}) };
    let response: any;
    await dispatcher.dispatchTerminalRequest(request, { respond: async value => { response = value; } },
      { ...registration, e2eSequence: String(seq), rpcId, deadlineAtMs: String(Date.now() + duration) });
    return { type: response.type, ...JSON.parse(response.payload) };
  };
  return { send, dispatch, close, dispatcher, registry, registration, runtime, audit };
}

describe('dedicated team visual public routing', () => {
  it.each(['ready', 'old-pc', 'source-missing', 'display-missing'])('selects the private metadata path only for negotiated %s capability', async mode => {
    const f = await fixture();
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualSourceIpcV1: mode !== 'source-missing', teamVisualMobileDisplayIpcV1: mode !== 'display-missing',
        teamVisualMetadataReviewIpcV1: mode !== 'old-pc' } : {});
    const status = await f.send('host.get_status', '{}');
    expect(status.capabilities.teamVisualMetadataReviewIpcV1).toBeUndefined();
    await f.send('team.visual_review.list');
    expect(f.dispatch.mock.calls[0][0].metadataReviewReady).toBe(mode === 'ready');
  });
  it('invalidates a captured metadata path when live private capability is withdrawn', async () => {
    const f = await fixture();
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualSourceIpcV1: true, teamVisualMobileDisplayIpcV1: true, teamVisualMetadataReviewIpcV1: true } : {});
    await f.send('host.get_status', '{}'); await f.send('team.visual_review.list');
    const captured = f.dispatch.mock.calls[0][0]; captured.assertLifetime();
    f.runtime.call.mockImplementation(async () => ({})); await f.send('host.get_status', '{}');
    expect(() => captured.assertLifetime()).toThrow('CAPABILITY_UNAVAILABLE');
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualSourceIpcV1: true, teamVisualMobileDisplayIpcV1: true, teamVisualMetadataReviewIpcV1: true } : {});
    await f.send('host.get_status', '{}');
    expect(() => captured.assertLifetime()).toThrow('CAPABILITY_UNAVAILABLE');
  });
  it('cannot request the internal metadata path through untrusted public parameters', async () => {
    const f = await fixture();
    const result = await f.send('team.visual_review.list', JSON.stringify({ ...params['team.visual_review.list'], metadataReviewReady: true }));
    expect(result.code).toBe('INVALID_INPUT'); expect(f.dispatch).not.toHaveBeenCalled();
  });
  it('registers exactly five UI actions with the existing two command prefixes', () => {
    for (const action of TEAM_VISUAL_REVIEW_ACTIONS) expect(isTerminalNetworkActionV1(action)).toBe(true);
    expect(TERMINAL_NETWORK_WRITE_OPERATIONS_V1['team.visual_review.open']).toBe('team_visual_review_open');
    expect(TERMINAL_NETWORK_WRITE_OPERATIONS_V1['team.visual_review.displayed']).toBe('team_visual_review_displayed');
    expect(TEAM_VISUAL_REVIEW_ACTIONS.filter(a => TERMINAL_NETWORK_READ_ACTIONS_V1.has(a))).toEqual([
      'team.visual_review.list', 'team.visual_review.image_access', 'team.visual_review.close']);
  });
  it('calls the live service for each same-command retry, never the general journal/runtime', async () => {
    const f = await fixture();
    expect((await f.send('team.visual_review.open')).schema).toBe(open.schema);
    expect((await f.send('team.visual_review.open')).schema).toBe(open.schema);
    expect(f.dispatch).toHaveBeenCalledTimes(2);
    expect(f.runtime.call).not.toHaveBeenCalled();
    expect(Object.isFrozen(f.dispatch.mock.calls[0][0].context)).toBe(true);
  });
  it.each(['team.visual_review.open', 'team.visual_review.displayed'])('forbids %s on read-only route', async action => {
    const f = await fixture('read_only');
    expect((await f.send(action)).code).toBe('CONTROL_FORBIDDEN');
    expect(f.dispatch).not.toHaveBeenCalled();
  });
  it.each(['duplicate', 'unknown', 'unsafe-number', 'key'])('rejects %s input before dispatch', async kind => {
    const f = await fixture();
    const raw = kind === 'duplicate' ? JSON.stringify(params['team.visual_review.list']).replace('{', '{"threadId":"other",')
      : kind === 'unknown' ? JSON.stringify({ ...params['team.visual_review.list'], url: 'file:///secret' })
      : kind === 'unsafe-number' ? JSON.stringify(params['team.visual_review.displayed']).replace('"displayGeneration":1', '"displayGeneration":1.0000000000000001')
      : JSON.stringify(params['team.visual_review.list']);
    const response = await f.send(kind === 'unsafe-number' ? 'team.visual_review.displayed' : 'team.visual_review.list', raw, kind === 'key' ? 'wrong' : undefined);
    expect(response.code).toBe('INVALID_INPUT'); expect(f.dispatch).not.toHaveBeenCalled();
  });
  it('rejects unsupported Host without publishing a capability', async () => {
    const f = await fixture('read_write', false);
    expect((await f.send('team.visual_review.list')).code).toBe('CAPABILITY_UNAVAILABLE');
    expect(f.runtime.call).not.toHaveBeenCalled();
  });
  it('rejects malformed service output', async () => {
    const f = await fixture(); f.dispatch.mockResolvedValueOnce({ ...list, arbitraryPath: 'C:/secret' });
    expect((await f.send('team.visual_review.list')).type).toBe('error');
  });
  it('aborts underlying work at the request deadline and retains unknown write outcome', async () => {
    const f = await fixture(); let observed: TeamVisualReviewDispatchV1 | undefined;
    f.dispatch.mockImplementationOnce(async input => { observed = input; return new Promise(() => {}); });
    const response = await f.send('team.visual_review.open', undefined, undefined, 30);
    expect(observed?.signal.aborted).toBe(true);
    expect(response.code).toBe('IDEMPOTENCY_RESULT_UNKNOWN'); expect(response.dispatchOutcome).toBe('unknown');
    expect(() => observed?.assertCurrent()).toThrow();
  });
  it('does not send a cached success when audit await revokes its route', async () => {
    const f = await fixture();
    f.audit.append.mockImplementation(async record => {
      if ((record as any).event === 'rpc_completed') f.registry.close({ scope: 'route', routeSessionId: f.registration.routeSessionId,
        routeConnectionId: f.registration.routeConnectionId, reasonCode: 'test_closed' });
    });
    await expect(f.send('team.visual_review.list')).rejects.toMatchObject({ code: 'ROUTE_NOT_ACTIVE' });
    expect(f.dispatch).toHaveBeenCalledOnce();
  });
  it('closes dedicated sessions when Host becomes unready', async () => {
    const f = await fixture(); f.dispatcher.onHostNotReady(); expect(f.close).toHaveBeenCalledOnce();
  });
  it('does not move an old error to a same-ID route re-established during error audit', async () => {
    const f = await fixture();
    f.audit.append.mockImplementation(async record => {
      if ((record as any).event === 'rpc_rejected') {
        f.registry.close({ scope: 'route', routeSessionId: f.registration.routeSessionId,
          routeConnectionId: f.registration.routeConnectionId, reasonCode: 'test_closed' });
        f.registry.establish(f.registration);
      }
    });
    await expect(f.send('team.visual_review.list', JSON.stringify({ ...params['team.visual_review.list'], extra: true })))
      .rejects.toMatchObject({ code: 'ROUTE_NOT_ACTIVE' });
    expect(f.registry.nextDesktopEnvelopeSequence(f.registration.routeSessionId, f.registration.routeConnectionId)).toBe(1);
    expect(f.dispatch).not.toHaveBeenCalled();
  });
  it('preserves ordinary host status dispatch and does not invent visual capability', async () => {
    const f = await fixture();
    const response = await f.send('host.get_status', '{}');
    expect(response.type).toBe('response'); expect(response.capabilities.teamVisualReviewV1).toBeUndefined();
    expect(f.runtime.call.mock.calls.map(c => c[0])).toEqual(['capabilities.get', 'snapshot.get']);
    expect(f.dispatch).not.toHaveBeenCalled();
  });
  it.each(['both', 'source-only', 'display-only', 'untrusted-public', 'no-service'])(
    'publishes availability only for fully connected %s support', async mode => {
      const f = await fixture('read_write', mode !== 'no-service');
      const hint = { schema: 'team-visual-review-availability/v1', available: true };
      f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
        ? { teamVisualSourceIpcV1: mode === 'both' || mode === 'source-only' || mode === 'no-service',
          teamVisualMobileDisplayIpcV1: mode === 'both' || mode === 'display-only' || mode === 'no-service',
          teamVisualReviewV1: true }
        : method === 'thread.read' ? { thread: { id: scope.threadId, turns: [], teamVisualReview: hint } } : {});
      const status = await f.send('host.get_status', '{}');
      expect(status.capabilities.teamVisualReviewV1).toBe(mode === 'both' ? true : undefined);
      const thread = await f.send('thread.read', JSON.stringify(scope));
      expect(thread.thread.teamVisualReview).toEqual(mode === 'both' ? hint : undefined);
      expect(f.dispatch).not.toHaveBeenCalled();
    });
});

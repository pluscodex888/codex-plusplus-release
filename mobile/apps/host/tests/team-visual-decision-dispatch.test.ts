import { randomUUID } from 'node:crypto';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TEAM_VISUAL_DECISION_ACTIONS, TERMINAL_NETWORK_READ_ACTIONS_V1,
  TERMINAL_NETWORK_WRITE_OPERATIONS_V1, isTerminalNetworkActionV1 } from '@codex-mobile/protocol';
import golden from '../../../packages/protocol/tests/fixtures/team-visual-decision.json';
import { TerminalRequestDispatcher } from '../src/terminal-ipc/terminal-request-dispatcher.js';
import { TerminalRouteRegistry } from '../src/terminal-ipc/terminal-route-registry.js';
import { DesktopRuntimeEventStoreV1 } from '../src/terminal-ipc/desktop-runtime-event-store.js';
import type { TeamVisualDecisionDispatchV1 } from '../src/terminal-ipc/team-visual-decision-dispatch.js';

const dirs: string[] = [], stoppers: (() => void)[] = [];
afterEach(async () => {
  for (const stop of stoppers.splice(0)) stop();
  for (const dir of dirs.splice(0)) await rm(dir, { recursive: true, force: true });
});
function value(action: string, direction: string): Record<string, unknown> {
  const row = golden.cases.find(row => row.name === `${action.slice('team.visual_review.'.length)}-${direction}`);
  if (!row) throw new Error('golden missing');
  return JSON.parse(row.raw);
}
async function fixture(profile: 'read_only' | 'read_write' = 'read_write', installed = true, reviewInstalled = false) {
  const dataDir = await mkdtemp(join(tmpdir(), 'decision-dispatch-')); dirs.push(dataDir);
  const registry = new TerminalRouteRegistry('7', { revision: '1', enabled: true, auditState: 'ready' });
  const registration = { terminalId: '7', routeSessionId: randomUUID(), routeConnectionId: randomUUID(),
    mobileClientInstanceId: randomUUID(), desktopBindId: randomUUID(), connectionEpoch: '1', ownershipRevision: '1',
    localControlPolicyRevision: '1', authorizationProfile: profile,
    routeAuthorizationExpiresAtMs: String(Date.now() + 300000), nextMobileE2eSequence: '1' as const };
  registry.establish(registration);
  const dispatch = vi.fn(async (input: TeamVisualDecisionDispatchV1): Promise<unknown> => {
    input.assertCurrent(); return value(input.action, 'response');
  });
  const close = vi.fn(), runtime = { call: vi.fn(async (_method: string): Promise<unknown> => ({})) };
  const audit = { append: vi.fn(async (_record: unknown) => undefined) };
  const eventStore = new DesktopRuntimeEventStoreV1();
  const dispatcher = new TerminalRequestDispatcher({ routeRegistry: registry, runtime: runtime as never,
    audit, dataDir, eventStore,
    execution: { cwd: dataDir, approvalPolicy: 'on-request', sandbox: 'workspace-write' },
    ...(installed ? { teamVisualDecision: { dispatch, close } } : {}),
    ...(reviewInstalled ? { teamVisualReview: { dispatch: vi.fn(async () => ({})), close: vi.fn() } } : {}) });
  await dispatcher.start(); stoppers.push(() => dispatcher.onHostNotReady());
  let seq = 0;
  const send = async (action: string, raw?: string, key?: string, duration = 3000) => {
    const params = action === 'thread.read' ? { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'thread' }
      : action === 'team.visual_review.decision_directory' ? { expectedRuntimeInstanceId: randomUUID(), expectedAppServerInstanceId: randomUUID(), threadId: 'thread', projectId: 'a'.repeat(32), afterDecisionId: '' }
      : isTerminalNetworkActionV1(action) && action !== 'host.get_status' ? value(action, 'request') : {};
    const operation = TERMINAL_NETWORK_WRITE_OPERATIONS_V1[action as keyof typeof TERMINAL_NETWORK_WRITE_OPERATIONS_V1];
    const id = randomUUID(), sequence = ++seq;
    const request = { v: 1, type: 'request', id, action, payload: raw ?? JSON.stringify(params), seq: sequence, ts: Date.now(),
      ...(operation ? { idempotencyKey: key ?? `${operation}:${params.commandId}` } : key ? { idempotencyKey: key } : {}) };
    let response: { type: string; payload: string } | undefined;
    await dispatcher.dispatchTerminalRequest(request, { respond: async r => { response = r; } },
      { ...registration, e2eSequence: String(sequence), rpcId: id, deadlineAtMs: String(Date.now() + duration) });
    if (!response) throw new Error('no response');
    return { type: response.type, ...JSON.parse(response.payload) } as Record<string, any>;
  };
  return { registry, registration, dispatch, dispatcher, close, runtime, audit, eventStore, send };
}

describe('dedicated phone decision dispatcher', () => {
  it('registers directory independently as a guarded read without a command operation', async () => {
    const action = 'team.visual_review.decision_directory' as const;
    expect(TEAM_VISUAL_DECISION_ACTIONS).not.toContain(action);
    expect(TERMINAL_NETWORK_READ_ACTIONS_V1.has(action)).toBe(true);
    expect(Object.hasOwn(TERMINAL_NETWORK_WRITE_OPERATIONS_V1, action)).toBe(false);
    const f = await fixture('read_only');
    f.dispatch.mockImplementation(async input => {
      input.assertCurrent(); return { schema: 'team-visual-decision-directory/v1', projectId: input.params.projectId, decisions: [], nextDecisionId: '' };
    });
    expect((await f.send(action)).type).toBe('response'); expect(f.dispatch).toHaveBeenCalledTimes(1);
    expect((await f.send(action, undefined, 'forbidden-key')).type).toBe('error'); expect(f.dispatch).toHaveBeenCalledTimes(1);
  });
  it.each([true, false])('composes independent directory capability only with installed consumer=%s', async installed => {
    const f = await fixture('read_only', installed);
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualDecisionDirectoryV1: true, teamVisualMobileDecisionDirectoryIpcV1: false, teamVisualMobileDecisionIpcV1: true } : {});
    expect((await f.send('host.get_status')).capabilities.teamVisualDecisionDirectoryV1).toBeUndefined();
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualMobileDecisionDirectoryIpcV1: true } : {});
    expect((await f.send('host.get_status')).capabilities.teamVisualDecisionDirectoryV1).toBe(installed ? true : undefined);
  });
  it('preserves authoritative project hint for directory-only support, without advertising decisions', async () => {
    const f = await fixture('read_only');
    const hint = { schema: 'team-visual-decision-availability/v1', available: true, projectId: 'a'.repeat(32) };
    let ready = true;
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualMobileDecisionDirectoryIpcV1: ready } : method === 'thread.read' ? { thread: { id: 'thread', teamVisualDecisions: hint } } : {});
    const status = await f.send('host.get_status');
    expect(status.capabilities.teamVisualDecisionDirectoryV1).toBe(true);
    expect(status.capabilities.teamVisualDecisionsV1).toBeUndefined();
    expect((await f.send('thread.read')).thread.teamVisualDecisions).toEqual(hint);
    ready = false; await f.send('host.get_status');
    expect((await f.send('thread.read')).thread.teamVisualDecisions).toBeUndefined();
  });
  it('registers six exact UI actions and only two command operations', () => {
    for (const action of TEAM_VISUAL_DECISION_ACTIONS) expect(isTerminalNetworkActionV1(action)).toBe(true);
    expect(TEAM_VISUAL_DECISION_ACTIONS.filter(a => TERMINAL_NETWORK_READ_ACTIONS_V1.has(a))).toEqual([
      'team.visual_review.decision_get', 'team.visual_review.decision_lookup']);
    expect(TERMINAL_NETWORK_WRITE_OPERATIONS_V1['team.visual_review.decide']).toBe('team_visual_review_decide');
    expect(TERMINAL_NETWORK_WRITE_OPERATIONS_V1['team.visual_review.revoke']).toBe('team_visual_review_revoke');
  });
  it.each(TEAM_VISUAL_DECISION_ACTIONS)('%s calls the dedicated service with a fresh route and no general journal', async action => {
    const f = await fixture();
    const first = await f.send(action), second = await f.send(action);
    expect(first.type).toBe('response'); expect(second).toEqual(first);
    expect(f.dispatch).toHaveBeenCalledTimes(2); expect(f.runtime.call).not.toHaveBeenCalled();
    expect(Object.isFrozen(f.dispatch.mock.calls[0][0].context)).toBe(true);
    expect(f.dispatch.mock.calls[0][0].route.signal).toBe(f.dispatch.mock.calls[1][0].route.signal);
  });
  it.each(TEAM_VISUAL_DECISION_ACTIONS)('%s enforces read-only route policy', async action => {
    const f = await fixture('read_only');
    const response = await f.send(action);
    if (action === 'team.visual_review.decision_get' || action === 'team.visual_review.decision_lookup') {
      expect(response.type).toBe('response'); expect(f.dispatch).toHaveBeenCalledOnce();
    } else { expect(response.code).toBe('CONTROL_FORBIDDEN'); expect(f.dispatch).not.toHaveBeenCalled(); }
  });
  it.each(['team.visual_review.decide', 'team.visual_review.revoke'] as const)('%s deadline abort reports unknown', async action => {
    const f = await fixture(); let received: TeamVisualDecisionDispatchV1 | undefined;
    f.dispatch.mockImplementation(async input => { received = input; return new Promise(() => {}); });
    const response = await f.send(action, undefined, undefined, 30);
    expect(response.code).toBe('IDEMPOTENCY_RESULT_UNKNOWN'); expect(response.dispatchOutcome).toBe('unknown');
    expect(response.retry).toBe('none');
    expect(received?.signal.aborted).toBe(true); expect(() => received?.assertCurrent()).toThrow();
  });
  it.each(['duplicate', 'private-field', 'unsafe-number', 'wrong-key'])('rejects %s before dedicated dispatch', async kind => {
    const f = await fixture();
    let raw = JSON.stringify(value('team.visual_review.decide', 'request'));
    if (kind === 'duplicate') raw = raw.replace('{', '{"projectId":"forged",');
    if (kind === 'private-field') raw = raw.replace('{', '{"routeLeaseId":"forged",');
    if (kind === 'unsafe-number') raw = raw.replace('"foregroundGeneration":3', '"foregroundGeneration":3.0000000000000001');
    expect((await f.send('team.visual_review.decide', raw, kind === 'wrong-key' ? 'wrong' : undefined)).code).toBe('INVALID_INPUT');
    expect(f.dispatch).not.toHaveBeenCalled();
  });
  it('fails absent service without calling the generic runtime', async () => {
    const f = await fixture('read_write', false);
    expect((await f.send('team.visual_review.prepare_decision')).code).toBe('CAPABILITY_UNAVAILABLE');
    expect(f.runtime.call).not.toHaveBeenCalled();
  });
  it('does not propagate a malformed service record', async () => {
    const f = await fixture(); f.dispatch.mockResolvedValueOnce({ approval: true });
    expect((await f.send('team.visual_review.decision_get')).type).toBe('error');
  });
  it.each(['rpc_completed', 'rpc_rejected'])('does not deliver %s to an identically re-created route during audit', async event => {
    const f = await fixture();
    f.audit.append.mockImplementation(async record => {
      if ((record as { event: string }).event === event) {
        f.registry.close({ scope: 'route', routeSessionId: f.registration.routeSessionId,
          routeConnectionId: f.registration.routeConnectionId, reasonCode: 'test-closed' });
        f.registry.establish(f.registration);
      }
    });
    const raw = event === 'rpc_rejected' ? JSON.stringify({ ...value('team.visual_review.decision_get', 'request'), extra: true }) : undefined;
    await expect(f.send('team.visual_review.decision_get', raw)).rejects.toMatchObject({ code: 'ROUTE_NOT_ACTIVE' });
    expect(f.registry.nextDesktopEnvelopeSequence(f.registration.routeSessionId, f.registration.routeConnectionId)).toBe(1);
  });
  it('clears on Host loss and never announces upstream public approval capability', async () => {
    const f = await fixture();
    f.runtime.call.mockResolvedValue({ teamVisualDecisionsV1: true, teamVisualMobileDecisionIpcV1: true });
    const response = await f.send('host.get_status');
    expect(response.capabilities.teamVisualDecisionsV1).toBeUndefined();
    f.dispatcher.onHostNotReady(); expect(f.close).toHaveBeenCalledOnce();
  });
  it.each(['ready', 'no-decision-service', 'no-review-service', 'no-source', 'no-display', 'no-decision', 'forged-public'])('negotiates decision capability from the complete installed %s chain', async mode => {
    const f = await fixture('read_write', mode !== 'no-decision-service', mode !== 'no-review-service');
    const hint = { schema: 'team-visual-decision-availability/v1', available: true, projectId: 'a'.repeat(32) };
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get' ? {
      teamVisualSourceIpcV1: !['no-source', 'forged-public'].includes(mode),
      teamVisualMobileDisplayIpcV1: !['no-display', 'forged-public'].includes(mode),
      teamVisualMobileDecisionIpcV1: !['no-decision', 'forged-public'].includes(mode), teamVisualDecisionsV1: true,
    } : method === 'thread.read' ? { thread: { id: 'thread', projectId: 'native-workspace-id', turns: [], teamVisualDecisions: hint } } : {});
    expect((await f.send('host.get_status')).capabilities.teamVisualDecisionsV1).toBe(mode === 'ready' ? true : undefined);
    const thread = (await f.send('thread.read')).thread;
    expect(thread.teamVisualDecisions).toEqual(mode === 'ready' ? hint : undefined);
    expect(thread.projectId).toBe('native-workspace-id');
    expect(thread.teamVisualReview).toBeUndefined(); // recovery has no old gallery dependency
  });
  it.each(['extra', 'native-id', 'wrong-schema', 'false'])('removes a %s decision hint without hiding valid old review availability', async kind => {
    const f = await fixture('read_write', true, true);
    const review = { schema: 'team-visual-review-availability/v1', available: true };
    const hint = { schema: 'team-visual-decision-availability/v1', available: true, projectId: 'a'.repeat(32),
      ...(kind === 'extra' ? { secret: 'not-public' } : {}) };
    if (kind === 'native-id') hint.projectId = 'native-workspace-id';
    if (kind === 'wrong-schema') hint.schema = review.schema;
    if (kind === 'false') hint.available = false;
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualSourceIpcV1: true, teamVisualMobileDisplayIpcV1: true, teamVisualMobileDecisionIpcV1: true }
      : method === 'thread.read' ? { thread: { id: 'thread', turns: [], teamVisualDecisions: hint, teamVisualReview: review } } : {});
    await f.send('host.get_status');
    const thread = (await f.send('thread.read')).thread;
    expect(thread.teamVisualDecisions).toBeUndefined(); expect(thread.teamVisualReview).toEqual(review);
  });
  it('drops remembered support after the runtime loses its private decision consumer', async () => {
    const f = await fixture('read_write', true, true);
    let supported = true;
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualSourceIpcV1: true, teamVisualMobileDisplayIpcV1: true, teamVisualMobileDecisionIpcV1: supported }
      : method === 'thread.read' ? { thread: { id: 'thread', turns: [], teamVisualDecisions: {
        schema: 'team-visual-decision-availability/v1', available: true, projectId: 'a'.repeat(32) } } } : {});
    expect((await f.send('host.get_status')).capabilities.teamVisualDecisionsV1).toBe(true);
    supported = false;
    expect((await f.send('host.get_status')).capabilities.teamVisualDecisionsV1).toBeUndefined();
    expect((await f.send('thread.read')).thread.teamVisualDecisions).toBeUndefined();
  });
  it.each([
    { cached: false, reviewStillReady: true },
    { cached: true, reviewStillReady: true },
    { cached: false, reviewStillReady: false },
    { cached: true, reviewStillReady: false },
  ])('filters real pager hints after downgrade (cached=$cached, review=$reviewStillReady)', async ({ cached, reviewStillReady }) => {
    const f = await fixture('read_write', true, true);
    const expectedRuntimeInstanceId = randomUUID(), expectedAppServerInstanceId = randomUUID();
    const barrier = { streamId: randomUUID(), seq: '7' };
    f.eventStore.setSnapshot({ cursor: barrier });
    const review = { schema: 'team-visual-review-availability/v1', available: true };
    const decision = { schema: 'team-visual-decision-availability/v1', available: true, projectId: 'a'.repeat(32) };
    const thread = { id: 'thread', projectId: 'native-workspace-id', teamVisualReview: review, teamVisualDecisions: decision };
    const messages = Array.from({ length: 47 }, (_, index) => ({
      messageId: `message-${index + 1}`, role: index % 2 ? 'assistant' : 'user', content: `message ${index + 1}`,
      createdAt: new Date(Date.UTC(2026, 9, 3, 0, 0, index + 1)).toISOString(),
    }));
    let supported = true;
    f.runtime.call.mockImplementation(async method => method === 'capabilities.get'
      ? { teamVisualSourceIpcV1: true, teamVisualMobileDisplayIpcV1: supported || reviewStillReady,
        teamVisualMobileDecisionIpcV1: supported }
      : method === 'thread.read' ? { thread, messages } : {});
    const read = (page: Record<string, unknown>) => f.send('thread.read', JSON.stringify({
      expectedRuntimeInstanceId, expectedAppServerInstanceId, threadId: 'thread', maxPlaintextBytes: 524288, ...page,
    }));
    expect((await f.send('host.get_status')).capabilities.teamVisualDecisionsV1).toBe(true);
    const first = await read({ incrementalAnchor: { mode: 'latest' } });
    expect(first.type).toBe('response'); expect(first.value.thread).toEqual(thread);
    expect(first.value.messages).toEqual(messages.slice(27));
    expect(first.nextContinuationToken).toEqual(expect.any(String));
    const request = { continuationToken: first.nextContinuationToken };
    if (cached) {
      const before = await read(request);
      expect(before.value.thread).toEqual(thread);
      expect(before.value.messages).toEqual(messages.slice(7, 27));
    }
    supported = false;
    const status = await f.send('host.get_status');
    expect(status.capabilities.teamVisualDecisionsV1).toBeUndefined();
    expect(status.capabilities.teamVisualReviewV1).toBe(reviewStillReady ? true : undefined);
    const continuation = await read(request);
    expect(continuation.type).toBe('response');
    expect(continuation.value.thread.teamVisualDecisions).toBeUndefined();
    expect(continuation.value.thread.teamVisualReview).toEqual(reviewStillReady ? review : undefined);
    expect(continuation.value.thread.projectId).toBe('native-workspace-id');
    expect(continuation.value.messages).toEqual(messages.slice(7, 27));
    expect(continuation.pageId).toBe(first.pageId); expect(continuation.pageIndex).toBe(1);
    expect(continuation.snapshotBarrierCursor).toEqual(barrier);
    expect(continuation.complete).toBe(false); expect(continuation.nextContinuationToken).toEqual(expect.any(String));
    expect(f.runtime.call.mock.calls.filter(([method]) => method === 'thread.read')).toHaveLength(2);
    const repeated = await read(request);
    expect(repeated).toEqual(continuation);
    expect(f.runtime.call.mock.calls.filter(([method]) => method === 'thread.read')).toHaveLength(2);
    expect(thread.teamVisualDecisions).toEqual(decision); // filtering does not mutate the retained runtime snapshot
    expect(f.dispatch).not.toHaveBeenCalled(); // availability reads never enter decision execution
  });
});

import { createHash, randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  createTeamVisualReviewTransport,
  createTeamVisualDecisionTransport,
  TeamVisualObservationChangedError,
  TeamVisualRouteChangedError,
  type TeamVisualRequestGuard,
  type TeamVisualReviewAction,
} from '../lib/terminal-control/team-visual-route';
import {
  TerminalCommandJournal,
  VisualCommandReconcileRequiredError,
} from '../lib/terminal-control/command-journal';

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}

function harness(send = vi.fn(async (_a: string, _p: unknown, guard: TeamVisualRequestGuard) => {
  guard.markDispatched(); return 'receipt';
})) {
  let state = { route: {}, socket: {}, generation: 1, ready: true };
  let owner = true;
  const capture = () => createTeamVisualReviewTransport({
    readState: () => state, isCurrentOwner: () => owner, send,
  });
  return { send, capture, get state() { return state; },
    rotate: () => { state = { ...state, generation: state.generation + 1 }; },
    ready: (value: boolean) => { state.ready = value; },
    owner: (value: boolean) => { owner = value; },
  };
}

function journal(hash = async (value: string) => createHash('sha256').update(value).digest('hex')) {
  const values = new Map<string, string>();
  const storage = { getItem: async (key: string) => values.get(key) ?? null,
    setItem: async (key: string, value: string) => { values.set(key, value); } };
  const make = () => new TerminalCommandJournal(storage, { hash, createCommandId: randomUUID });
  return { make, values };
}

describe('dedicated team visual transport', () => {
  it.each([false, true])('latches only the old observation guard after dispatched=%s and keeps identity loss global', async dispatched => {
    const reply = deferred<string>(), guards: TeamVisualRequestGuard[] = [], frames: string[] = [];
    let visible = true, owned = true;
    const state = { route: {}, socket: {}, generation: 1, ready: true };
    const send = vi.fn(async (action: string, _payload: unknown, guard: TeamVisualRequestGuard) => {
      guards.push(guard);
      if (dispatched || action === 'team.visual_review.decision_lookup') {
        guard.markDispatched(); frames.push(action);
      }
      return action === 'team.visual_review.decide' ? reply.promise : 'original command result';
    });
    const transport = createTeamVisualDecisionTransport({ readState: () => state, isCurrentOwner: () => owned, send });
    const result = transport.send('team.visual_review.decide', {}, () => { if (!visible) throw new Error('image failed'); });
    const oldGuard = guards[0]!;
    visible = false;
    expect(oldGuard.assertCurrent).toThrow(TeamVisualObservationChangedError);
    visible = true; // A recovered callback must never revive the old frame.
    expect(oldGuard.assertCurrent).toThrow(TeamVisualObservationChangedError);
    expect(oldGuard.markDispatched).toThrow(TeamVisualObservationChangedError);
    reply.resolve('late decision response');
    await expect(result).rejects.toMatchObject({ code: 'team_visual_observation_changed', dispatchOutcome: dispatched ? 'unknown' : 'not_dispatched' });
    expect(transport.assertCurrent).not.toThrow();
    await expect(transport.send('team.visual_review.decision_lookup', {})).resolves.toBe('original command result');
    expect(frames).toEqual([...(dispatched ? ['team.visual_review.decide'] : []), 'team.visual_review.decision_lookup']);
    expect(send).toHaveBeenCalledTimes(2);
    owned = false;
    expect(transport.assertCurrent).toThrow(TeamVisualRouteChangedError);
    owned = true;
    expect(transport.assertCurrent).toThrow(TeamVisualRouteChangedError);
    expect(oldGuard.assertCurrent).toThrow(TeamVisualRouteChangedError);
    await expect(transport.send('team.visual_review.decision_lookup', {})).rejects.toMatchObject({ code: 'team_visual_route_changed', dispatchOutcome: 'not_dispatched' });
    expect(send).toHaveBeenCalledTimes(2);
  });
  it('keeps decision transport separate and forwards the existing idempotency identity', async () => {
    const send = vi.fn(async (_action: string, _payload: unknown, guard: TeamVisualRequestGuard, _key?: string) => {
      guard.markDispatched(); return 'decision';
    });
    const state = { route: {}, socket: {}, generation: 1, ready: true };
    const transport = createTeamVisualDecisionTransport({ readState: () => state, isCurrentOwner: () => true, send });
    const payload = { commandId: randomUUID() };
    const key = `team_visual_review_decide:${payload.commandId}`;
    expect(await transport.send('team.visual_review.decide', payload, () => {}, key)).toBe('decision');
    expect(send.mock.calls[0]?.[3]).toBe(key);
    await expect(transport.send('team.visual_review.open' as never, {})).rejects.toThrow('不支持');
    expect(send).toHaveBeenCalledTimes(1);
    transport.close();
    await expect(transport.send('team.visual_review.decision_lookup', {})).rejects.toMatchObject({ dispatchOutcome: 'not_dispatched' });
  });
  it('requires a ready owned route and exposes no route or signing handle', async () => {
    const h = harness(); h.ready(false);
    expect(h.capture).toThrow(TeamVisualRouteChangedError);
    h.ready(true); const transport = h.capture();
    expect(Object.keys(transport).sort()).toEqual(['assertCurrent', 'close', 'send']);
    expect(await transport.send('team.visual_review.list', {})).toBe('receipt');
    for (const action of ['team.visual_review.decide', 'team.visual_review.prepare_confirm', 'turn.start']) {
      await expect(transport.send(action as TeamVisualReviewAction, {})).rejects.toThrow('不支持');
    }
    expect(h.send).toHaveBeenCalledTimes(1);
  });
  it.each(['generation', 'owner', 'ready', 'close'])('invalidates on %s and never revives', async reason => {
    const h = harness(); const transport = h.capture();
    if (reason === 'generation') h.rotate();
    if (reason === 'owner') h.owner(false);
    if (reason === 'ready') h.ready(false);
    if (reason === 'close') transport.close();
    await expect(transport.send('team.visual_review.list', {})).rejects.toMatchObject({ dispatchOutcome: 'not_dispatched' });
    h.owner(true); h.ready(true);
    expect(transport.assertCurrent).toThrow(TeamVisualRouteChangedError);
    expect(h.send).not.toHaveBeenCalled();
  });
  it('discards a late response after dispatch without claiming it was never sent', async () => {
    const reply = deferred<string>();
    const h = harness(vi.fn(async (_a, _p, guard) => { guard.markDispatched(); return reply.promise; }));
    const result = h.capture().send('team.visual_review.displayed', {});
    h.rotate(); reply.resolve('old receipt');
    await expect(result).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
  });
  it('freezes the original payload before asynchronous journal hashing', async () => {
    const hashing = deferred<void>();
    const store = journal(async value => { await hashing.promise; return createHash('sha256').update(value).digest('hex'); });
    const j = store.make(); let sent: unknown;
    const h = harness(vi.fn(async (_a, payload, guard) => {
      const prepared = await j.prepare('owner', 'device', 'team.visual_review.displayed', payload as Record<string, unknown>);
      guard.markDispatched(); sent = prepared.payload; return 'receipt';
    }));
    const payload = { challenge_id: 'old', images: [{ image_id: 'a', sha256: 'original' }] };
    const result = h.capture().send('team.visual_review.displayed', payload);
    payload.challenge_id = 'new'; payload.images[0].sha256 = 'changed'; hashing.resolve();
    await expect(result).resolves.toBe('receipt');
    expect(sent).toMatchObject({ challenge_id: 'old', images: [{ sha256: 'original' }] });
  });
  it('rejects non-JSON payloads without executing accessors', async () => {
    const getter = vi.fn(() => 'secret'); const object = {};
    Object.defineProperty(object, 'challenge_id', { get: getter, enumerable: true });
    const h = harness(); const transport = h.capture();
    for (const payload of [object, { n: NaN }, { n: undefined }, new Date(), new Array(1)]) {
      await expect(transport.send('team.visual_review.list', payload)).rejects.toThrow();
    }
    expect(getter).not.toHaveBeenCalled(); expect(h.send).not.toHaveBeenCalled();
  });
  it('preserves an unknown journal entry across restart instead of replaying on a new lease', async () => {
    const store = journal(); const old = store.make(); const payload = { event_id: 'old-event' };
    const prepared = await old.prepare('owner', 'device', 'team.visual_review.displayed', payload);
    await old.markUnknown(prepared.commandId);
    const bytes = [...store.values];
    await expect(store.make().prepare('owner', 'device', 'team.visual_review.displayed', payload))
      .rejects.toBeInstanceOf(VisualCommandReconcileRequiredError);
    expect([...store.values]).toEqual(bytes);
    await expect(old.prepareConfirmedRetryAfterUnknown('owner', 'device', 'team.visual_review.displayed', payload))
      .rejects.toThrow('核对原回执');
    expect((await old.pending('owner', 'device'))[0].status).toBe('unknown');
  });
  it('two simultaneous captures cannot dispatch the same pending event twice', async () => {
    const store = journal(); const j = store.make(); const sent: string[] = [];
    const h = harness(vi.fn(async (_a, payload, guard) => {
      const prepared = await j.prepare('owner', 'device', 'team.visual_review.open', payload as Record<string, unknown>);
      guard.markDispatched(); sent.push(prepared.commandId); return 'opened';
    }));
    const results = await Promise.allSettled([
      h.capture().send('team.visual_review.open', { candidate_id: 'a' }),
      h.capture().send('team.visual_review.open', { candidate_id: 'a' }),
    ]);
    expect(results.map(r => r.status).sort()).toEqual(['fulfilled', 'rejected']);
    expect(sent).toHaveLength(1); expect(await j.pending('owner', 'device')).toHaveLength(1);
  });
});

// Exercise the actual provider send callback, not a reimplementation of its
// queue/encryption/send boundaries. RN modules are not loaded in this Node test.
const source = readFileSync(new URL('../lib/terminal-control/context.tsx', import.meta.url), 'utf8');
const ast = ts.createSourceFile('context.tsx', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
function actualSendCallback(bindings: Record<string, unknown>): (...args: unknown[]) => Promise<unknown> {
  let callback: ts.Node | undefined;
  const visit = (node: ts.Node) => {
    if (ts.isVariableDeclaration(node) && node.name.getText(ast) === 'sendRouteRequest'
      && node.initializer && ts.isCallExpression(node.initializer)) callback = node.initializer.arguments[0];
    ts.forEachChild(node, visit);
  };
  visit(ast); if (!callback) throw new Error('actual sendRouteRequest callback not found');
  const js = ts.transpileModule(`const callback = ${callback.getText(ast)};`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None },
  }).outputText;
  return new Function(...Object.keys(bindings), `${js}\nreturn callback;`)(...Object.values(bindings));
}
const timers: ReturnType<typeof setTimeout>[] = [];
afterEach(() => { timers.splice(0).forEach(clearTimeout); });
function providerFixture() {
  const pending = new Map<string, { timer: ReturnType<typeof setTimeout>; resolve: (value: unknown) => void }>();
  let state = { route: { isReady: true, createRequest: vi.fn(async (): Promise<Uint8Array> => new Uint8Array([1])) },
    socket: { isConnected: () => true, captureSessionGeneration: () => 1,
      isSessionGenerationCurrent: (generation: number) => generation === 1, send: vi.fn(() => {
      for (const [id, item] of pending) { clearTimeout(item.timer); pending.delete(id); item.resolve('reply'); }
    }) }, generation: 1, ready: true };
  const readiness = vi.fn(async () => undefined);
  const tail = { current: Promise.resolve() };
  const send = actualSendCallback({
    waitForRouteReadiness: readiness, socketRef: { get current() { return state.socket; } },
    routeRef: { get current() { return state.route; } }, routeSynchronizedRef: { current: true },
    outboundTailRef: tail, requestSequenceRef: { current: 0 }, pendingRef: { current: pending },
    Crypto: { randomUUID }, routeRequestTimeoutMs: () => 1000, ROUTE_RESPONSE_GRACE_MS: 0,
    setTimeout: (fn: () => void, ms: number) => { const timer = setTimeout(fn, ms); timers.push(timer); return timer; },
    clearTimeout, setConnectionError: vi.fn(), setConnectionStatus: vi.fn(), dispatchConnectionLostOnce: vi.fn(),
    TerminalControlRequestError: Error,
  });
  const capture = () => createTeamVisualReviewTransport({ readState: () => state, isCurrentOwner: () => true,
    send: (action, payload, guard) => send(action, payload, undefined, false, guard) });
  return { send, capture, readiness, tail, get state() { return state; },
    rotate: () => { state = { ...state, generation: state.generation + 1 }; } };
}
describe('real provider send boundaries', () => {
  it('validates display observation before any snapshot or provider work', async () => {
    const h = providerFixture(); const guard = vi.fn(() => { throw new Error('not visible'); });
    const getter = vi.fn(); const payload = {}; Object.defineProperty(payload, 'images', { get: getter, enumerable: true });
    await expect(h.capture().send('team.visual_review.displayed', payload, guard)).rejects.toMatchObject({ code: 'team_visual_observation_changed', dispatchOutcome: 'not_dispatched' });
    expect(guard).toHaveBeenCalledTimes(1); expect(getter).not.toHaveBeenCalled();
    expect(h.state.route.createRequest).not.toHaveBeenCalled(); expect(h.state.socket.send).not.toHaveBeenCalled();
  });
  it.each(['queue', 'encryption'])('rechecks display observation across actual %s await', async boundary => {
    const h = providerFixture(), waiting = deferred<void>(), encrypted = deferred<Uint8Array>(), started = deferred<void>();
    let visible = true;
    const assertObservation = () => { if (!visible) throw new Error('blur'); };
    if (boundary === 'queue') h.tail.current = waiting.promise;
    else h.state.route.createRequest.mockImplementation(async () => { started.resolve(); return encrypted.promise; });
    const transport = h.capture();
    const result = transport.send('team.visual_review.displayed', {}, assertObservation);
    if (boundary === 'encryption') await started.promise;
    visible = false; waiting.resolve(); encrypted.resolve(new Uint8Array([1]));
    await expect(result).rejects.toMatchObject({ code: 'team_visual_observation_changed', dispatchOutcome: 'not_dispatched' });
    expect(h.state.socket.send).not.toHaveBeenCalled();
    visible = true;
    await expect(transport.send('team.visual_review.list', {})).resolves.toBe('reply');
    expect(h.state.socket.send).toHaveBeenCalledTimes(1);
  });
  it('checks the original lease again after queued work', async () => {
    const h = providerFixture(); const queued = deferred<void>(); h.tail.current = queued.promise;
    const result = h.capture().send('team.visual_review.list', {});
    h.rotate(); queued.resolve();
    await expect(result).rejects.toMatchObject({ dispatchOutcome: 'not_dispatched' });
    expect(h.readiness).not.toHaveBeenCalled(); expect(h.state.route.createRequest).not.toHaveBeenCalled();
    expect(h.state.socket.send).not.toHaveBeenCalled();
  });
  it('does not send a frame when the route rotates during actual asynchronous frame creation', async () => {
    const h = providerFixture(); const encrypting = deferred<Uint8Array>(); const started = deferred<void>();
    h.state.route.createRequest.mockImplementation(async () => { started.resolve(); return encrypting.promise; });
    const result = h.capture().send('team.visual_review.displayed', {});
    await started.promise; h.rotate(); encrypting.resolve(new Uint8Array([1]));
    await expect(result).rejects.toMatchObject({ dispatchOutcome: 'not_dispatched' });
    expect(h.state.socket.send).not.toHaveBeenCalled();
  });
  it('ordinary requests retain their existing readiness path; a valid visual request does not use it', async () => {
    const h = providerFixture();
    await expect(h.send('thread.read', {})).resolves.toBe('reply');
    expect(h.readiness).toHaveBeenCalledTimes(1);
    await expect(h.capture().send('team.visual_review.list', {})).resolves.toBe('reply');
    expect(h.readiness).toHaveBeenCalledTimes(1); expect(h.state.socket.send).toHaveBeenCalledTimes(2);
  });
});

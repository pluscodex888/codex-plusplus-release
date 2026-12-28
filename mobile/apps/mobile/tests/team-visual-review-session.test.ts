import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import fixture from '../../../packages/protocol/tests/fixtures/team-visual-review.json';
import { assertTeamVisualDecisionReview, createTeamVisualReviewSession } from '../lib/terminal-control/team-visual-review-session';
import { createTeamVisualReviewTransport, TeamVisualRouteChangedError } from '../lib/terminal-control/team-visual-route';
import { MobileAssetBrokerClient } from '../lib/terminal-control/asset-broker-client';

// This suite exercises the real provider callback, session and review client.
// The already independently verified original-byte sink is a boundary spy here;
// no assertion below claims a real RN decode, file download or screen paint.
const sources: Array<{ load: ReturnType<typeof vi.fn>; dispose: ReturnType<typeof vi.fn> }> = [];
vi.mock('../lib/terminal-control/team-visual-original-source', () => ({
  createTeamVisualOriginalSource: (access: any, api: any) => {
    const source = {
      assertCurrent: access.assertCurrent,
      load: vi.fn(async () => access.withAsset(async (asset: any, check: () => void) => {
        check(); await api.downloadTicket(asset.assetId, 'preview', check); check();
        await api.unprotectSecret(`asset-key:${asset.assetId}:desktop_to_mobile`, asset.encryption.wrappedKey, asset.direction, check); check();
        return 'file:///mocked-verified-original.png';
      })),
      dispose: vi.fn(async () => undefined),
    };
    sources.push(source); return source;
  },
}));
const contextSource = readFileSync(new URL('../lib/terminal-control/context.tsx', import.meta.url), 'utf8');
const ast = ts.createSourceFile('context.tsx', contextSource, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
function actualCapture(bindings: Record<string, unknown>): (...args: any[]) => ReturnType<typeof createTeamVisualReviewSession> {
  let callback: ts.Node | undefined;
  const visit = (node: ts.Node) => {
    if (ts.isVariableDeclaration(node) && node.name.getText(ast) === 'captureTeamVisualReview'
      && node.initializer && ts.isCallExpression(node.initializer)) callback = node.initializer.arguments[0];
    ts.forEachChild(node, visit);
  };
  visit(ast); if (!callback) throw new Error('actual captured provider missing');
  const js = ts.transpileModule(`const callback = ${callback.getText(ast)};`, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None } }).outputText;
  return new Function(...Object.keys(bindings), `${js}\nreturn callback;`)(...Object.values(bindings));
}
function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(done => { resolve = done; }); return { promise, resolve }; }
function harness(realBroker = false) {
  let account = true, terminal = true, workspace = true;
  const route = { isReady: true, unprotectAssetSecret: vi.fn(async () => 'public-synthetic-key') };
  const routeRef = { current: route }, generation = { current: 1 }, synchronized = { current: true };
  const terminals = { current: [{ deviceId: 'registered-device', ownershipRevision: '2' }] };
  const ticket = vi.fn(async () => ({ downloadUrl: 'https://oss.example/authorized', requiredHeaders: {}, expiresAtMs: '1700000900000' }));
  const sent: string[] = [];
  let displayReply = async () => {};
  const provider = actualCapture({
    session: { userId: 'user-one', accessToken: 'public-synthetic-account-token' }, selectedDeviceId: 'registered-device',
    accountSessionFenceRef: { current: { capture: () => ({}), isCurrent: () => account } },
    terminalConnectionFenceRef: { current: { capture: () => ({}), isCurrent: () => terminal } },
    terminalsRef: terminals, routeRef, socketRef: { current: { isConnected: () => true } }, routeGenerationRef: generation, routeSynchronizedRef: synchronized,
    answer: { getBaseUrl: () => 'https://answer.example' },
    MobileAssetBrokerClient: realBroker ? MobileAssetBrokerClient : class { downloadTicket = ticket; }, createTeamVisualReviewTransport, TeamVisualRouteChangedError,
    createTeamVisualReviewSession, Crypto: { randomUUID },
    sendTerminalRequestInternal: async (action: string, _payload: unknown, _id: undefined, options: any) => {
      options.visualGuard.assertCurrent(); options.visualGuard.markDispatched(); sent.push(action);
      if (action === 'team.visual_review.displayed') await displayReply();
      return JSON.stringify(action === 'team.visual_review.list' ? fixture.list : action === 'team.visual_review.open' ? fixture.open
        : action === 'team.visual_review.image_access' ? fixture.imageAccess : action === 'team.visual_review.displayed' ? fixture.receipt : fixture.close);
    },
  });
  const session = provider(fixture.scope, () => workspace);
  const open = async () => { const list = await session.list(); return session.open(list.candidates[0]); };
  return { session, open, route, routeRef, ticket, sent, terminals, holdDisplay(fn: typeof displayReply) { displayReply = fn; }, revoke: (kind: string) => {
    if (kind === 'account') account = false;
    else if (kind === 'terminal') terminal = false;
    else if (kind === 'workspace') workspace = false;
    else if (kind === 'ownerRevision') terminals.current[0].ownershipRevision = '3';
    else generation.current++;
  } };
}
beforeEach(() => { sources.length = 0; vi.spyOn(Date, 'now').mockReturnValue(1700000000000); });
afterEach(() => { vi.restoreAllMocks(); vi.useRealTimers(); });

describe('production captured review provider and session coordination', () => {
  it('retains only real reject provenance after a download fails and cannot retry or approve that original', async () => {
    const h = harness(), { presentation, gallery } = await h.open();
    h.ticket.mockRejectedValueOnce(new Error('ORIGINAL_DOWNLOAD_FAILED'));
    await expect(h.session.loadOriginal(presentation.images[0])).rejects.toThrow('ORIGINAL_DOWNLOAD_FAILED');
    const reject = h.session.captureDecisionReview('reject', () => {});
    expect(reject.gallery).toBe(gallery); expect(reject.receipt).toBeUndefined();
    expect(() => assertTeamVisualDecisionReview(reject)).not.toThrow();
    expect(() => h.session.captureDecisionReview('approve', () => {})).toThrow();
    expect(() => presentation.observation()).toThrow();
    await expect(h.session.loadOriginal(presentation.images[0])).rejects.toThrow();
    expect(h.ticket).toHaveBeenCalledOnce(); expect(h.sent).not.toContain('team.visual_review.displayed');
    await h.session.close();
  });
  it.each(['account', 'generation', 'expiry', 'close'])('never retains reject permission after original failure followed by %s loss', async reason => {
    const h = harness(), { presentation } = await h.open();
    h.session.invalidateOriginal(presentation.images[0]);
    const reject = h.session.captureDecisionReview('reject', () => {});
    if (reason === 'close') await h.session.close();
    else if (reason === 'expiry') vi.spyOn(Date, 'now').mockReturnValue(fixture.open.expiresAtMs);
    else h.revoke(reason);
    expect(() => assertTeamVisualDecisionReview(reject)).toThrow();
    expect(() => h.session.captureDecisionReview('reject', () => {})).toThrow();
    await h.session.close();
  });
  it('permanently revokes an earlier actual receipt and approval capture without inventing a rejection receipt', async () => {
    const h = harness(), { presentation } = await h.open(); await h.session.loadOriginal(presentation.images[0]);
    presentation.setVisible(true); const lease = presentation.select('_hero');
    lease.loaded(300, 200); lease.layout(390, 600); lease.preparePaint()!();
    await h.session.recordDisplayed(presentation.observation()!, () => {});
    const approve = h.session.captureDecisionReview('approve', () => {});
    expect(() => h.session.invalidateOriginal({ ...presentation.images[0] })).toThrow();
    h.session.invalidateOriginal(presentation.images[0]);
    expect(() => assertTeamVisualDecisionReview(approve)).toThrow();
    expect(() => h.session.captureDecisionReview('approve', () => {})).toThrow();
    expect(h.session.captureDecisionReview('reject', () => {}).receipt).toBeUndefined();
    expect(h.sent.filter(action => action === 'team.visual_review.displayed')).toHaveLength(1);
    await h.session.close();
  });
  it.each(['image_only', 'account', 'generation', 'expiry'])('settles an in-flight receipt after %s failure without masking context loss', async reason => {
    const h = harness(), { presentation } = await h.open(); await h.session.loadOriginal(presentation.images[0]);
    presentation.setVisible(true); const lease = presentation.select('_hero');
    lease.loaded(300, 200); lease.layout(390, 600); lease.preparePaint()!();
    const entered = deferred<void>(), release = deferred<void>();
    h.holdDisplay(async () => { entered.resolve(); await release.promise; });
    const pending = h.session.recordDisplayed(presentation.observation()!, () => {});
    const result = reason === 'image_only' ? expect(pending).resolves.toBeNull() : expect(pending).rejects.toThrow();
    try {
      await entered.promise; h.session.invalidateOriginal(presentation.images[0]);
      if (reason === 'expiry') vi.spyOn(Date, 'now').mockReturnValue(fixture.open.expiresAtMs);
      else if (reason !== 'image_only') h.revoke(reason);
      release.resolve(); await result;
      if (reason === 'image_only') expect(h.session.captureDecisionReview('reject', () => {}).receipt).toBeUndefined();
      else expect(() => h.session.captureDecisionReview('reject', () => {})).toThrow();
    } finally { release.resolve(); await Promise.allSettled([pending, result]); await h.session.close(); }
  });
  it('carries gallery TTL into the real broker backoff and never issues a later retry', async () => {
    vi.useFakeTimers(); let now = 1700000000000; vi.spyOn(Date, 'now').mockImplementation(() => now);
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response('temporary', { status: 503 }));
    const h = harness(true), { presentation } = await h.open();
    const loading = h.session.loadOriginal(presentation.images[0]), rejected = expect(loading).rejects.toThrow();
    await vi.advanceTimersByTimeAsync(1); expect(fetchMock).toHaveBeenCalledOnce();
    now = fixture.open.expiresAtMs;
    await vi.advanceTimersByTimeAsync(300); await rejected;
    expect(fetchMock).toHaveBeenCalledOnce(); expect(h.route.unprotectAssetSecret).not.toHaveBeenCalled(); await h.session.close();
  });
  it('binds the ticket account and original route without exposing raw ports to UI', async () => {
    const h = harness(), { presentation } = await h.open();
    const image = presentation.images[0];
    expect(await h.session.loadOriginal(image)).toBe('file:///mocked-verified-original.png');
    expect(await h.session.loadOriginal(image)).toBe('file:///mocked-verified-original.png');
    expect(sources[0].load).toHaveBeenCalledOnce();
    expect(h.ticket).toHaveBeenCalledWith('public-synthetic-account-token', 'synthetic-asset', 'preview');
    expect(h.route.unprotectAssetSecret).toHaveBeenCalledWith('asset-key:synthetic-asset:desktop_to_mobile', fixture.imageAccess.remoteAsset.encryption.wrappedKey, 'desktop_to_mobile');
    expect(Object.keys(h.session).sort()).toEqual(['assertCurrent', 'captureDecisionReview', 'close', 'invalidateOriginal', 'list', 'loadOriginal', 'open', 'recordDisplayed']);
    expect(h.sent).not.toContain('team.visual_review.displayed');
    expect(presentation.observation()).toBeNull(); await h.session.close();
    expect(sources[0].dispose).toHaveBeenCalledOnce();
  });
  it('requires the exact image object from this presentation', async () => {
    const h = harness(), { presentation } = await h.open();
    await expect(h.session.loadOriginal({ ...presentation.images[0] })).rejects.toThrow('不属于');
    expect(h.ticket).not.toHaveBeenCalled(); expect(h.route.unprotectAssetSecret).not.toHaveBeenCalled();
  });
  it.each(['account', 'terminal', 'workspace', 'ownerRevision', 'generation'])('rejects %s changes before consuming any asset capability', async kind => {
    const h = harness(), { presentation } = await h.open(); h.revoke(kind);
    await expect(h.session.loadOriginal(presentation.images[0])).rejects.toMatchObject({ code: 'team_visual_route_changed' });
    expect(h.ticket).not.toHaveBeenCalled(); expect(h.route.unprotectAssetSecret).not.toHaveBeenCalled();
  });
  it('will not unwrap on a new route after a pending ticket resolves', async () => {
    const h = harness(), { presentation } = await h.open(), pending = deferred<any>(), started = deferred<void>();
    h.ticket.mockImplementation(async () => { started.resolve(); return pending.promise; });
    const loading = h.session.loadOriginal(presentation.images[0]); await started.promise;
    const replacement = { isReady: true, unprotectAssetSecret: vi.fn(async () => 'new-key') }; h.routeRef.current = replacement;
    pending.resolve({ downloadUrl: 'https://oss.example/authorized', requiredHeaders: {}, expiresAtMs: '1700000900000' });
    await expect(loading).rejects.toMatchObject({ code: 'team_visual_route_changed' });
    expect(h.route.unprotectAssetSecret).not.toHaveBeenCalled(); expect(replacement.unprotectAssetSecret).not.toHaveBeenCalled();
    await h.session.close(); expect(sources[0].dispose).toHaveBeenCalledOnce();
  });
  it('rejects route loss after original-route decryption without migrating its result', async () => {
    const h = harness(), { presentation } = await h.open(), pending = deferred<string>(), started = deferred<void>();
    h.route.unprotectAssetSecret.mockImplementation(async () => { started.resolve(); return pending.promise; });
    const loading = h.session.loadOriginal(presentation.images[0]); await started.promise; h.revoke('generation'); pending.resolve('old-result');
    await expect(loading).rejects.toMatchObject({ code: 'team_visual_route_changed' }); await h.session.close();
  });
  it('only forwards real presentation observations and attempts one display write', async () => {
    const h = harness(), { presentation } = await h.open(); await h.session.loadOriginal(presentation.images[0]);
    presentation.setVisible(true); const lease = presentation.select('_hero');
    lease.loaded(300, 200); lease.layout(390, 600); lease.preparePaint()!();
    const observation = presentation.observation()!;
    expect(await h.session.recordDisplayed(observation, () => {})).toMatchObject({ approval: 'not_approved' });
    expect(await h.session.recordDisplayed(observation, () => {})).toBeNull();
    expect(h.sent.filter(action => action === 'team.visual_review.displayed')).toHaveLength(1); await h.session.close();
  });
  it('only mints review provenance from this live session and permits reject without a display receipt', async () => {
    const h = harness();
    expect(() => h.session.captureDecisionReview('reject', () => {})).toThrow();
    const opened = await h.open();
    expect(() => assertTeamVisualDecisionReview({ gallery: opened.gallery, assertCurrent() {} })).toThrow('来源无效');
    expect(() => h.session.captureDecisionReview('approve', () => {})).toThrow('展示回执');
    let surface = true;
    const rejected = h.session.captureDecisionReview('reject', () => { if (!surface) throw new Error('surface left'); });
    expect(rejected.gallery).toBe(opened.gallery); expect(rejected.receipt).toBeUndefined();
    expect(() => assertTeamVisualDecisionReview(rejected)).not.toThrow();
    expect(h.sent).not.toContain('team.visual_review.displayed');
    surface = false; expect(() => assertTeamVisualDecisionReview(rejected)).toThrow('surface left');
    await h.session.close();
  });
  it.each(['close', 'route', 'surface', 'presentation'])('keeps the actual complete receipt and invalidates approval provenance on %s', async reason => {
    const h = harness(), { presentation, gallery } = await h.open();
    await h.session.loadOriginal(presentation.images[0]); presentation.setVisible(true);
    const lease = presentation.select('_hero'); lease.loaded(300, 200); lease.layout(390, 600); lease.preparePaint()!();
    const receipt = await h.session.recordDisplayed(presentation.observation()!, () => {});
    let surface = true;
    const review = h.session.captureDecisionReview('approve', () => { if (!surface) throw new Error('surface left'); });
    expect(review.gallery).toBe(gallery); expect(review.receipt).toBe(receipt);
    expect(() => assertTeamVisualDecisionReview(review)).not.toThrow();
    if (reason === 'close') await h.session.close();
    else if (reason === 'route') h.revoke('generation');
    else if (reason === 'surface') surface = false;
    else presentation.close();
    expect(() => assertTeamVisualDecisionReview(review)).toThrow();
    await h.session.close();
  });
  it('closing revokes an in-flight load and still disposes the owned source once', async () => {
    const h = harness(), { presentation } = await h.open(), pending = deferred<any>(), started = deferred<void>();
    h.ticket.mockImplementation(async () => { started.resolve(); return pending.promise; });
    const loading = h.session.loadOriginal(presentation.images[0]); const rejection = expect(loading).rejects.toThrow();
    await started.promise; const closing = h.session.close();
    pending.resolve({ downloadUrl: 'https://oss.example/authorized', requiredHeaders: {}, expiresAtMs: '1700000900000' });
    await rejection; await closing; await h.session.close();
    expect(sources[0].dispose).toHaveBeenCalledOnce(); expect(h.route.unprotectAssetSecret).not.toHaveBeenCalled();
  });
});

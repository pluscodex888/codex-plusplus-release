import { createHash, randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { describe, expect, it, vi } from 'vitest';
import fixture from '../../../packages/protocol/tests/fixtures/team-visual-review.json';
import { TeamVisualReviewRequestSchemas, parseTeamVisualReviewJSON, TeamVisualReviewResponseSchemas } from '@codex-mobile/protocol';
import { createTeamVisualReviewClient } from '../lib/terminal-control/team-visual-review-client';
import { createTeamVisualReviewTransport, isTeamVisualReviewAction, isTeamVisualDecisionAction, isTeamVisualDecisionDirectoryAction, TeamVisualObservationChangedError, TeamVisualRouteChangedError,
  type TeamVisualRequestGuard, type TeamVisualReviewAction } from '../lib/terminal-control/team-visual-route';
import { TerminalCommandJournal, isTerminalWriteAction } from '../lib/terminal-control/command-journal';

function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(done => { resolve = done; }); return { promise, resolve }; }
const source = readFileSync(new URL('../lib/terminal-control/context.tsx', import.meta.url), 'utf8');
const ast = ts.createSourceFile('context.tsx', source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
function internalProvider(bindings: Record<string, unknown>): (...args: any[]) => Promise<unknown> {
  let callback: ts.Node | undefined;
  const visit = (node: ts.Node) => {
    if (ts.isVariableDeclaration(node) && node.name.getText(ast) === 'sendTerminalRequestInternal'
      && node.initializer && ts.isCallExpression(node.initializer)) callback = node.initializer.arguments[0];
    ts.forEachChild(node, visit);
  };
  visit(ast); if (!callback) throw new Error('actual journal provider missing');
  const js = ts.transpileModule(`const callback = ${callback.getText(ast)};`, { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None } }).outputText;
  return new Function(...Object.keys(bindings), `${js}\nreturn callback;`)(...Object.values(bindings));
}

function harness() {
  const replies = structuredClone(fixture);
  let now = 1700000000000, owned = true, generation = 1, surface = true;
  let hashHook = async () => {}, replyHook = async (_action: string) => {};
  const state = { route: {}, socket: {}, ready: true };
  const saved = new Map<string, string>();
  const journal = new TerminalCommandJournal({ getItem: async key => saved.get(key) ?? null, setItem: async (key, value) => { saved.set(key, value); } },
    { hash: async value => { await hashHook(); return createHash('sha256').update(value).digest('hex'); }, createCommandId: randomUUID });
  const sent: Array<{ action: TeamVisualReviewAction; payload: any; key: string | undefined }> = [];
  const responseFor = (action: TeamVisualReviewAction) => ({
    'team.visual_review.list': replies.list, 'team.visual_review.open': replies.open,
    'team.visual_review.image_access': replies.imageAccess, 'team.visual_review.displayed': replies.receipt,
    'team.visual_review.close': replies.close,
  })[action];
  const provider = internalProvider({
    session: { userId: 'owner' }, selectedDeviceId: 'registered-device',
    accountSessionFenceRef: { current: { capture: () => ({}), isCurrent: () => owned } },
    terminalConnectionFenceRef: { current: { capture: () => ({}), isCurrent: () => owned } },
    commandJournal: journal, isTerminalWriteAction, isTeamVisualDecisionAction, isTeamVisualDecisionDirectoryAction,
    TeamVisualRouteChangedError, TeamVisualObservationChangedError, TerminalControlRequestError: class extends Error {},
    recordModelFailure: vi.fn(), modelFailureEventFromThreadRead: vi.fn(),
    sendRouteRequest: async (action: TeamVisualReviewAction, payload: unknown, key: string | undefined, _bypass: boolean, guard: TeamVisualRequestGuard) => {
      guard.assertCurrent(); const parsed = TeamVisualReviewRequestSchemas[action].parse(payload);
      guard.markDispatched(); sent.push({ action, payload: parsed, key });
      await replyHook(action); guard.assertCurrent(); return JSON.stringify(responseFor(action));
    },
  });
  const transport = createTeamVisualReviewTransport({ readState: () => ({ ...state, generation }), isCurrentOwner: () => owned,
    send: (action, payload, guard) => provider(action, payload, undefined, { visualGuard: guard }) });
  const input = { transport, scope: { ...fixture.scope }, deviceId: 'registered-device', ownerRevision: '2', now: () => now, eventId: randomUUID };
  const client = createTeamVisualReviewClient(input);
  const open = async () => { const list = await client.list(); return client.open(list.candidates[0]); };
  const ready = async () => {
    const result = await open(); await client.imageAccess('_hero');
    result.presentation.setVisible(true); const lease = result.presentation.select('_hero');
    lease.loaded(300, 200); lease.layout(390, 600); lease.preparePaint()!();
    const observation = result.presentation.observation()!;
    return { ...result, observation, assertSurface: () => { if (!surface) throw new Error('blur'); } };
  };
  return { client, replies, sent, journal, input, open, ready, saved,
    expire: () => { now = fixture.open.expiresAtMs; }, rotate: () => { generation++; }, owner: () => { owned = false; }, blur: () => { surface = false; },
    hashHook: (fn: () => Promise<void>) => { hashHook = fn; }, replyHook: (fn: (action: string) => Promise<void>) => { replyHook = fn; } };
}

describe('dedicated strict review client with actual journal provider', () => {
  it('consumes frozen directory objects and a complete original observation, with journal-owned UUIDs', async () => {
    const h = harness(); h.input.scope.threadId = 'caller-mutated'; h.input.ownerRevision = 'caller-mutated';
    await expect(h.client.open(fixture.list.candidates[0])).rejects.toThrow();
    const ready = await h.ready();
    const receipt = await h.client.recordDisplayed(ready.observation, ready.assertSurface);
    expect(receipt.approval).toBe('not_approved'); expect(receipt.challengeId).toBe(ready.gallery.challengeId);
    const writes = h.sent.filter(r => isTerminalWriteAction(r.action)); expect(writes).toHaveLength(2);
    for (const call of writes) {
      expect(call.payload.commandId).toMatch(/^[0-9a-f-]{36}$/);
      expect(call.key).toBe(`${call.action.replaceAll('.', '_')}:${call.payload.commandId}`);
      expect(call.payload.threadId).toBe(fixture.scope.threadId);
    }
    expect(writes[0].payload.sourceRunId).toBe(fixture.open.sourceRunId);
    expect(Object.isFrozen(ready.gallery.images[0])).toBe(true);
    expect(Object.keys(h.client)).not.toContain('send'); expect(Object.keys(h.client)).not.toContain('sign');
    expect(await h.journal.pending('owner', 'registered-device')).toHaveLength(0);
    await expect(h.client.recordDisplayed(ready.observation, ready.assertSurface)).rejects.toThrow();
    await expect(h.client.close()).resolves.toMatchObject({ closed: true });
    expect(() => ready.presentation.observation()).toThrow();
  });
  it('rejects cloned/cross-client candidates and forged cursors before a write', async () => {
    const h = harness(), other = harness(); const list = await h.client.list();
    await expect(h.client.open({ ...list.candidates[0] })).rejects.toThrow();
    await expect(other.client.open(list.candidates[0])).rejects.toThrow();
    await expect(h.client.list('a'.repeat(32))).rejects.toThrow();
    expect(h.sent.map(c => c.action)).toEqual(['team.visual_review.list']);
  });
  it.each(['sourceRunId', 'candidateId', 'challengeId', 'approval', 'expiresAtMs', 'extra'])('rejects a bad open %s', async field => {
    const h = harness(); Object.assign(h.replies.open, { [field]: field === 'expiresAtMs' ? 1 : field === 'sourceRunId' || field === 'candidateId' ? '1'.repeat(32) : 'wrong' });
    await expect(h.open()).rejects.toThrow();
  });
  it.each(['reviewSessionId', 'imageId', 'hash', 'size', 'mime', 'device', 'thread', 'owner', 'expired'])('rejects an asset with wrong %s', async field => {
    const h = harness(); await h.open(); const a = h.replies.imageAccess;
    if (field === 'reviewSessionId') a.reviewSessionId = fixture.open.presentationId;
    if (field === 'imageId') a.imageId = 'other';
    if (field === 'hash') a.remoteAsset.plaintextSha256 = '1'.repeat(64);
    if (field === 'size') { a.remoteAsset.sizeBytes = '13'; a.remoteAsset.ciphertextSizeBytes = '101'; }
    if (field === 'mime') a.remoteAsset.mediaType = 'image/jpeg';
    if (field === 'device') a.remoteAsset.binding.deviceId = 'foreign';
    if (field === 'thread') a.remoteAsset.binding.threadId = 'foreign';
    if (field === 'owner') a.remoteAsset.binding.ownerRevision = 'foreign';
    if (field === 'expired') { a.remoteAsset.createdAtMs = '1'; a.remoteAsset.expiresAtMs = '2'; }
    await expect(h.client.imageAccess('_hero')).rejects.toThrow();
  });
  it('keeps exported assets inside the original route lifetime, including an async sink', async () => {
    const h = harness(); const { gallery } = await h.open(); const access = await h.client.imageAccess('_hero');
    expect(Object.keys(access).sort()).toEqual(['assertCurrent', 'image', 'withAsset']);
    expect(access.image).toBe(gallery.images[0]); expect(Object.isFrozen(access.image)).toBe(true);
    const wait = deferred<void>(); const result = access.withAsset(async (asset, check) => { expect(asset.plaintextSha256).toBe(fixture.open.images[0].sha256); check(); await wait.promise; return 'file:///verified-only-by-future-sink'; });
    h.rotate(); wait.resolve(); await expect(result).rejects.toThrow();
    await expect(access.withAsset(async () => 'must-not-run')).rejects.toThrow();
  });
  it.each(['journal', 'response'])('latches observation loss during %s and preserves actual dispatch status', async boundary => {
    const h = harness(); const ready = await h.ready(), entered = deferred<void>(), wait = deferred<void>();
    if (boundary === 'journal') h.hashHook(async () => { entered.resolve(); await wait.promise; });
    else h.replyHook(async action => { if (action.endsWith('.displayed')) { entered.resolve(); await wait.promise; } });
    const result = h.client.recordDisplayed(ready.observation, ready.assertSurface);
    await entered.promise; h.blur(); wait.resolve();
    await expect(result).rejects.toMatchObject({ code: 'team_visual_observation_changed', dispatchOutcome: boundary === 'journal' ? 'not_dispatched' : 'unknown' });
    const pending = await h.journal.pending('owner', 'registered-device');
    expect(pending).toHaveLength(boundary === 'journal' ? 0 : 1);
    if (pending.length) expect(pending[0].status).toBe('unknown');
    expect(h.sent.filter(r => r.action.endsWith('.displayed'))).toHaveLength(boundary === 'journal' ? 0 : 1);
    await expect(h.client.recordDisplayed(ready.observation, ready.assertSurface)).rejects.toThrow();
  });
  it('does not journal or send a noncurrent observation or an undisplayed original', async () => {
    const h = harness(); const ready = await h.ready();
    await expect(h.client.recordDisplayed({ ...ready.observation, images: ready.observation.images.map(i => ({ ...i })) }, ready.assertSurface)).rejects.toThrow();
    ready.presentation.select('_hero');
    await expect(h.client.recordDisplayed(ready.observation, ready.assertSurface)).rejects.toThrow();
    expect(h.sent.some(r => r.action.endsWith('.displayed'))).toBe(false);
    expect(await h.journal.pending('owner', 'registered-device')).toHaveLength(0);
  });
  it.each(['reviewSessionId', 'challengeId', 'manifestDigest', 'galleryDigest', 'approval'])('rejects wrong receipt %s without retrying the write', async field => {
    const h = harness(); const ready = await h.ready();
    Object.assign(h.replies.receipt, { [field]: field.endsWith('Digest') ? '1'.repeat(64) : field === 'challengeId' ? '1'.repeat(32) : field === 'reviewSessionId' ? fixture.open.presentationId : 'approved' });
    await expect(h.client.recordDisplayed(ready.observation, ready.assertSurface)).rejects.toThrow();
    await expect(h.client.recordDisplayed(ready.observation, ready.assertSurface)).rejects.toThrow();
    expect(h.sent.filter(r => r.action.endsWith('.displayed'))).toHaveLength(1);
  });
  it.each(['owner', 'route', 'expiry'])('rejects %s replacement after opening', async reason => {
    const h = harness(); const ready = await h.ready(); if (reason === 'owner') h.owner(); else if (reason === 'route') h.rotate(); else h.expire();
    await expect(h.client.recordDisplayed(ready.observation, ready.assertSurface)).rejects.toThrow();
    expect(h.sent.some(r => r.action.endsWith('.displayed'))).toBe(false);
  });
});

// Execute the exact provider response block, including its legacy JSON.parse
// branch. This protects the pre-parser boundary rather than testing a copy.
function responseProvider(action: string, raw: string, type = 'response') {
  let statements: string | undefined;
  const visit = (node: ts.Node) => {
    if (ts.isVariableStatement(node) && node.getText(ast) === 'const pending = pendingRef.current.get(inbound.ref);'
      && ts.isBlock(node.parent)) {
      const siblings = node.parent.statements;
      statements = siblings.slice(siblings.indexOf(node)).map(statement => statement.getText(ast)).join('\n');
    }
    ts.forEachChild(node, visit);
  };
  visit(ast);
  if (!statements) throw new Error('actual response provider missing');
  const pending = { action, timer: 0, resolve: vi.fn(), reject: vi.fn() };
  new Function('pendingRef', 'inbound', 'clearTimeout', 'isTeamVisualReviewAction', 'isTeamVisualDecisionAction', 'isTeamVisualDecisionDirectoryAction', 'TerminalControlRequestError', 'console', statements)(
    { current: new Map([['ref', pending]]) }, { ref: 'ref', payload: raw, type }, () => {}, isTeamVisualReviewAction, isTeamVisualDecisionAction, isTeamVisualDecisionDirectoryAction, Error, { info() {} });
  return pending;
}
describe('actual provider raw visual response boundary', () => {
  it.each(['{"schema":null}', '{"schema":"team-visual-review-list/v1","candidates":[],"nextCandidateId":"","extra":true}', '{"schema":"team-visual-review-list/v1","candidates":[],"nextCandidateId":"","nextCandidateId":""}', ' '.repeat(65537)])('preserves ambiguous/invalid raw input for strict rejection %#', raw => {
    const p = responseProvider('team.visual_review.list', raw); expect(p.resolve).toHaveBeenCalledWith(raw);
    expect(() => TeamVisualReviewResponseSchemas['team.visual_review.list'].parse(parseTeamVisualReviewJSON(p.resolve.mock.calls[0][0]))).toThrow();
  });
  it('keeps ordinary success and error envelopes on the original parsed path', () => {
    expect(responseProvider('thread.read', '{"thread":1}').resolve).toHaveBeenCalledWith({ thread: 1 });
    const error = responseProvider('team.visual_review.open', '{"code":"denied","retry":"none","dispatchOutcome":"unknown"}', 'error');
    expect(error.resolve).not.toHaveBeenCalled(); expect(error.reject).toHaveBeenCalledTimes(1);
  });
  it.each(['prepare_decision', 'decide', 'decision_get', 'decision_lookup', 'prepare_revoke', 'revoke'])('also preserves duplicate keys for the dedicated %s parser', suffix => {
    const raw = '{"schema":"first","schema":"second"}';
    expect(responseProvider(`team.visual_review.${suffix}`, raw).resolve).toHaveBeenCalledWith(raw);
  });
});

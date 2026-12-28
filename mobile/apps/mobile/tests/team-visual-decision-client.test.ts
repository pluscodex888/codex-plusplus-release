import { createHash, randomUUID } from 'node:crypto';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  TeamVisualDecisionRequestSchemas, TeamVisualPrepareDecisionResponseSchema, TeamVisualPrepareRevokeResponseSchema,
  TeamVisualDecisionWriteResponseSchema, type TeamVisualDecisionAction,
} from '@codex-mobile/protocol';
import reviewFixture from '../../../packages/protocol/tests/fixtures/team-visual-review.json';
import decisionGolden from '../../../packages/protocol/tests/fixtures/team-visual-decision.json';
import { TerminalCommandJournal } from '../lib/terminal-control/command-journal';
import { TeamVisualDecisionRecoveryJournal } from '../lib/terminal-control/team-visual-decision-recovery-journal';
import { createTeamVisualReviewSession } from '../lib/terminal-control/team-visual-review-session';
import { createTeamVisualDecisionTransport, createTeamVisualReviewTransport } from '../lib/terminal-control/team-visual-route';
import { createTeamVisualDecisionClient, type TeamVisualDecisionReview } from '../lib/terminal-control/team-visual-decision-client';

// Actual session/presentation/receipt provenance, six-action captured transport,
// original command journal, recovery journal and decision coordinator. Network,
// AsyncStorage and the already verified native original-byte sink are mocked.
// No test below claims a native screen/tap, durable device storage or NA signing.
vi.mock('../lib/terminal-control/team-visual-original-source', () => ({
  createTeamVisualOriginalSource: (access: any) => ({
    assertCurrent: access.assertCurrent,
    load: async () => access.withAsset(async (_asset: unknown, check: () => void) => { check(); return 'file:///verified-fixture.png'; }),
    dispose: async () => {},
  }),
}));
const vector = (name: string): unknown => JSON.parse(decisionGolden.cases.find(row => row.name === name)!.raw);
const projectId = '1'.repeat(32), accountId = 'account-one';
const cleanup: Array<() => Promise<unknown>> = [];
const releases: Array<() => void> = [];
afterEach(async () => {
  releases.splice(0).forEach(release => release());
  await Promise.allSettled(cleanup.splice(0).map(close => close()));
  vi.restoreAllMocks();
});
function deferred() { let resolve!: () => void; const promise = new Promise<void>(done => { resolve = done; }); releases.push(resolve); return { promise, resolve }; }
function harness() {
  let time = 1700000001000, owned = true, visible = true, generation = 1;
  const routeState = { route: {}, socket: {}, ready: true };
  const saved = new Map<string, string>(), trace: string[] = [], allocated: string[] = [];
  let storeHook = async (_key: string, _value: string) => {}, hashHook = async () => {};
  let beforeSend = async (_action: TeamVisualDecisionAction) => {}, afterSend = async (_action: TeamVisualDecisionAction) => {};
  const storage = {
    getItem: async (key: string) => saved.get(key) ?? null,
    setItem: async (key: string, value: string) => {
      const rows = JSON.parse(value).entries;
      trace.push(`${key}:${rows.at(-1)?.status ?? 'empty'}`);
      await storeHook(key, value); saved.set(key, value);
    },
  };
  const journal = new TerminalCommandJournal(storage, { storageKey: 'commands', now: () => time,
    hash: async value => { await hashHook(); return createHash('sha256').update(value).digest('hex'); },
    createCommandId: () => { const id = randomUUID(); allocated.push(id); return id; } });
  const recovery = new TeamVisualDecisionRecoveryJournal(storage, { storageKey: 'recovery', maxEntries: 2 });
  const ready = TeamVisualPrepareDecisionResponseSchema.parse(vector('prepare_decision-response'));
  Object.assign(ready, { challengeId: reviewFixture.open.challengeId, manifestDigest: reviewFixture.open.manifestDigest,
    galleryDigest: reviewFixture.open.galleryDigest, displayReceiptId: reviewFixture.receipt.displayReceiptId });
  const recorded = TeamVisualDecisionWriteResponseSchema.parse(vector('decide-response'));
  const revokeReady = TeamVisualPrepareRevokeResponseSchema.parse(vector('prepare_revoke-response'));
  const revoked = TeamVisualDecisionWriteResponseSchema.parse(vector('revoke-response'));
  Object.assign(revoked.record, { decision_id: '9'.repeat(32), recorded_version: 3, current_scope_version: 3,
    state_ids: ['checkout'], requirement_ids: ['design'],
    effective_states: [{ ...revoked.record.effective_states[0], decision_id: '9'.repeat(32), decision_version: 3 }] });
  let responseHook: (action: TeamVisualDecisionAction, reply: any) => unknown = (_action, reply) => reply;
  const sent: Array<{ action: TeamVisualDecisionAction; payload: any; key?: string }> = [];
  const transport = () => createTeamVisualDecisionTransport({ readState: () => ({ ...routeState, generation }), isCurrentOwner: () => owned,
    send: async (action, payload, guard, key) => {
      guard.assertCurrent(); const p = TeamVisualDecisionRequestSchemas[action].parse(payload);
      await beforeSend(action); guard.markDispatched(); sent.push({ action, payload: p, key }); trace.push(action);
      await afterSend(action);
      let reply: unknown;
      if (action === 'team.visual_review.prepare_decision') reply = { ...ready, decision: (p as any).decision,
        displayReceiptId: (p as any).decision === 'approve' ? ready.displayReceiptId : null };
      else if (action === 'team.visual_review.prepare_revoke') reply = revokeReady;
      else if (action === 'team.visual_review.decide' || action === 'team.visual_review.revoke') {
        reply = { ...(action === 'team.visual_review.decide' ? recorded : revoked), commandId: (p as any).commandId, eventId: (p as any).eventId };
      } else if (action === 'team.visual_review.decision_get') reply = { schema: 'team-visual-decision-read/v1', projectId, record: revokeReady.record };
      else reply = { schema: 'team-visual-decision-lookup/v1', projectId, commandId: (p as any).commandId, outcome: 'recorded', record: recorded.record };
      const result = responseHook(action, structuredClone(reply));
      return typeof result === 'string' ? result : JSON.stringify(result);
    },
  });
  const newClient = (user = accountId, device = 'registered-device') => {
    const client = createTeamVisualDecisionClient({ scope: reviewFixture.scope, accountId: user, projectId, transport: transport(),
      commands: { prepare: (action, input) => journal.prepare(user, device, action, input),
        markConfirmed: id => journal.markConfirmed(id), markUnknown: id => journal.markUnknown(id) }, recovery, now: () => time });
    cleanup.push(async () => client.close()); return client;
  };
  const reviewSent: string[] = [];
  const session = createTeamVisualReviewSession({
    transport: createTeamVisualReviewTransport({ readState: () => ({ ...routeState, generation }), isCurrentOwner: () => owned,
      send: async (action, _payload, guard) => {
        guard.markDispatched(); reviewSent.push(action);
        return JSON.stringify(action === 'team.visual_review.list' ? reviewFixture.list : action === 'team.visual_review.open' ? reviewFixture.open
          : action === 'team.visual_review.image_access' ? reviewFixture.imageAccess : action === 'team.visual_review.displayed' ? reviewFixture.receipt : reviewFixture.close);
      } }), scope: reviewFixture.scope, deviceId: 'registered-device', ownerRevision: '2', now: () => time, eventId: randomUUID,
    assets: { downloadTicket: async () => { throw new Error('sink boundary'); }, unprotectSecret: async () => { throw new Error('sink boundary'); } },
  });
  cleanup.push(() => session.close());
  const surface = () => { if (!visible) throw new Error('surface closed'); };
  const open = async (display = true) => {
    const listed = await session.list(), opened = await session.open(listed.candidates[0]);
    if (display) {
      await session.loadOriginal(opened.presentation.images[0]); opened.presentation.setVisible(true);
      const lease = opened.presentation.select('_hero'); lease.loaded(300, 200); lease.layout(390, 600); lease.preparePaint()!();
      await session.recordDisplayed(opened.presentation.observation()!, surface);
    }
    return opened;
  };
  const client = newClient();
  const approve = async () => { await open(); return client.prepareDecision(session.captureDecisionReview('approve', surface), 'approve'); };
  const tap = () => ({ eventId: randomUUID(), inputText: '确认采用', tapAtMs: time, foregroundGeneration: 1 });
  const writes = () => sent.filter(row => row.action === 'team.visual_review.decide' || row.action === 'team.visual_review.revoke');
  return { client, newClient, session, surface, open, approve, tap, writes, ready, recorded, revokeReady, revoked, recovery, journal,
    saved, trace, allocated, sent, reviewSent, routeState,
    setStore: (hook: typeof storeHook) => { storeHook = hook; }, setHash: (hook: typeof hashHook) => { hashHook = hook; },
    setBefore: (hook: typeof beforeSend) => { beforeSend = hook; }, setAfter: (hook: typeof afterSend) => { afterSend = hook; },
    setResponse: (hook: typeof responseHook) => { responseHook = hook; },
    expire: () => { time = ready.expiresAtMs; }, setTime: (value: number) => { time = value; }, owner: (value = false) => { owned = value; },
    rotate: () => { generation++; }, show: (value: boolean) => { visible = value; },
  };
}

describe('dedicated mobile decision coordinator through actual journals and captured transport', () => {
  it('invalidates an already prepared real approval on image failure while preparing receipt-free rejection from the same issued challenge', async () => {
    const h = harness(), opened = await h.open();
    const approve = await h.client.prepareDecision(h.session.captureDecisionReview('approve', h.surface), 'approve');
    h.session.invalidateOriginal(opened.presentation.images[0]);
    await expect(h.client.decide(approve, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'not_dispatched' });
    expect(h.writes()).toHaveLength(0); expect(h.allocated).toHaveLength(0);
    const reject = await h.client.prepareDecision(h.session.captureDecisionReview('reject', h.surface), 'reject');
    expect(reject.ready.reviewSessionId).toBe(opened.gallery.reviewSessionId);
    expect(reject.ready.challengeId).toBe(opened.gallery.challengeId);
    expect(reject.ready.decision).toBe('reject'); expect(reject.ready.displayReceiptId).toBeNull();
    await expect(h.client.decide(approve, h.tap())).rejects.toThrow(); expect(h.writes()).toHaveLength(0);
  });
  it('preserves the real durable unknown command if original failure races the write response, then uses only its original lookup', async () => {
    const h = harness(), opened = await h.open();
    const approve = await h.client.prepareDecision(h.session.captureDecisionReview('approve', h.surface), 'approve');
    const entered = deferred(), release = deferred();
    h.setAfter(async action => { if (action === 'team.visual_review.decide') { entered.resolve(); await release.promise; } });
    const pending = h.client.decide(approve, h.tap());
    const rejected = expect(pending).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    try {
      await entered.promise; h.session.invalidateOriginal(opened.presentation.images[0]); release.resolve(); await rejected;
      expect(h.writes()).toHaveLength(1);
      const commandId = h.writes()[0].payload.commandId;
      expect(await h.client.listRecovery()).toMatchObject([{ commandId, status: 'unknown', decision: 'approve' }]);
      expect(JSON.parse(h.saved.get('recovery')!).entries).toMatchObject([{ commandId, status: 'unknown' }]);
      await h.client.lookup(commandId);
      expect(h.sent.at(-1)?.action).toBe('team.visual_review.decision_lookup'); expect(h.writes()).toHaveLength(1);
    } finally { release.resolve(); await Promise.allSettled([pending, rejected]); }
  });
  it('persists pending before the only frame; validates then records before confirming the original command', async () => {
    const h = harness(), ready = await h.approve(), tap = h.tap();
    h.setBefore(async action => {
      if (action === 'team.visual_review.decide') expect((await h.recovery.list(accountId, projectId))[0]).toMatchObject({ status: 'pending', eventId: tap.eventId });
    });
    const result = await h.client.decide(ready, tap);
    expect(h.allocated).toEqual([result.commandId]); expect(result.commandId).not.toBe(tap.eventId);
    expect(h.writes()).toHaveLength(1); expect(h.writes()[0].key).toBe(`team_visual_review_decide:${result.commandId}`);
    expect(h.writes()[0].payload.inputText).toBe('确认采用');
    expect(h.trace.slice(-5)).toEqual(['commands:pending', 'recovery:pending', 'team.visual_review.decide', 'recovery:recorded', 'commands:empty']);
    expect(await h.journal.pending(accountId, 'registered-device')).toEqual([]);
    expect((await h.client.listRecovery())[0]).toMatchObject({ status: 'recorded', decisionId: result.record.decision_id });
    expect(Object.isFrozen(ready.ready.stateIds)).toBe(true); expect(Object.isFrozen(result.record.effective_states)).toBe(true);
    expect(Object.keys(h.client)).not.toContain('send'); expect(Object.keys(h.client)).not.toContain('sign');
  });
  it('rejects from the current review without reading originals or requiring a display receipt', async () => {
    const h = harness(); await h.open(false);
    h.recorded.record.decision = 'reject'; h.recorded.record.effective_states.forEach(s => { s.state = 'rejected'; });
    const ready = await h.client.prepareDecision(h.session.captureDecisionReview('reject', h.surface), 'reject');
    expect(ready.ready.displayReceiptId).toBeNull();
    expect((await h.client.decide(ready, { ...h.tap(), inputText: '不采用' })).record.decision).toBe('reject');
    expect(h.reviewSent).toEqual(['team.visual_review.list', 'team.visual_review.open']);
  });
  it('requires actual session provenance and actual receipt, not a clone or downloaded image', async () => {
    const h = harness(); await h.open(false);
    expect(() => h.session.captureDecisionReview('approve', h.surface)).toThrow();
    const genuine = h.session.captureDecisionReview('reject', h.surface);
    await expect(h.client.prepareDecision({ ...genuine }, 'reject')).rejects.toThrow();
    await expect(h.client.prepareDecision({ gallery: reviewFixture.open, receipt: reviewFixture.receipt, assertCurrent: () => {} } as TeamVisualDecisionReview, 'approve')).rejects.toThrow();
    expect(h.sent).toHaveLength(0);
  });
  it('rejects cloned or foreign preparations without allocating a command', async () => {
    const h = harness(), ready = await h.approve(), other = h.newClient();
    await expect(h.client.decide({ ...ready }, h.tap())).rejects.toThrow();
    await expect(other.decide(ready, h.tap())).rejects.toThrow(); expect(h.allocated).toHaveLength(0);
  });
  it('latches a preparation after surface loss and never revives it on an A-B-A surface', async () => {
    const h = harness(), ready = await h.approve(); h.show(false);
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); h.show(true);
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); expect(h.allocated).toHaveLength(0);
  });
  it('never revives a nonce already observed expired if the device clock moves back', async () => {
    const h = harness(), ready = await h.approve(); h.expire();
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); h.setTime(ready.ready.issuedAtMs + 1000);
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); expect(h.allocated).toHaveLength(0);
  });
  it('does not require an old review to read history or prepare/submit a current-state subset revoke', async () => {
    const h = harness(); await h.open(); await h.session.close();
    const previous = await h.client.get(h.revokeReady.record.decision_id);
    expect(previous.record.decision).toBe('approve'); expect(previous.record.effective_states[1].state).toBe('rejected');
    expect('approved' in previous).toBe(false);
    const ready = await h.client.prepareRevoke(previous.record.decision_id, ['checkout'], h.surface);
    const result = await h.client.revoke(ready, { ...h.tap(), inputText: '撤回采用 checkout' });
    expect(result.record.decision).toBe('revoke'); expect(result.record.state_ids).toEqual(['checkout']);
    expect(h.writes()[0].key).toBe(`team_visual_review_revoke:${result.commandId}`);
    expect(h.writes()[0].payload).not.toHaveProperty('reviewSessionId');
    expect((await h.client.listRecovery())[0]).not.toHaveProperty('decision');
  });
  it('rejects a replaced state in a revoke prepare response', async () => {
    const h = harness(); h.revokeReady.stateIds = ['checkout.loading'];
    await expect(h.client.prepareRevoke(h.revokeReady.record.decision_id, ['checkout.loading'], h.surface)).rejects.toThrow();
    expect(h.allocated).toHaveLength(0);
  });
  it('accepts an unsorted user subset, validates returned set and verifies sorted revoke result', async () => {
    const h = harness(); h.revokeReady.record = structuredClone(h.recorded.record); h.revokeReady.expectedDecisionVersion = 1;
    h.revokeReady.stateIds = ['checkout', 'checkout.loading'];
    h.revoked.record = { ...structuredClone(h.recorded.record), decision_id: '9'.repeat(32), decision: 'revoke', recorded_version: 2,
      current_scope_version: 2, requirement_ids: ['accessibility', 'design'], effective_states: h.recorded.record.effective_states.map(s => ({ ...s,
        decision_id: '9'.repeat(32), decision_version: 2, state: 'revoked' })) };
    const cap = await h.client.prepareRevoke(h.revokeReady.record.decision_id, ['checkout.loading', 'checkout'], h.surface);
    expect((await h.client.revoke(cap, h.tap())).record.state_ids).toEqual(['checkout', 'checkout.loading']);
  });
  it('consumes the preparation before persistence so double taps cannot create two commands', async () => {
    const h = harness(), ready = await h.approve(), held = deferred(), started = deferred();
    h.setHash(async () => { started.resolve(); await held.promise; });
    const pending = h.client.decide(ready, h.tap());
    try { await started.promise; await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ reason: 'preparation_used' }); }
    finally { held.resolve(); }
    await pending; expect(h.allocated).toHaveLength(1); expect(h.writes()).toHaveLength(1);
  });
  it.each(['commandId', 'owner', 'signature', 'raw', 'control', 'surrogate', 'early', 'future'])('rejects invalid tap %s before journal allocation', async bad => {
    const h = harness(), ready = await h.approve(), tap: any = h.tap();
    if (['commandId', 'owner', 'signature', 'raw'].includes(bad)) tap[bad] = randomUUID();
    if (bad === 'control') tap.inputText = 'bad\u0000text'; if (bad === 'surrogate') tap.inputText = '\ud800';
    if (bad === 'early') tap.tapAtMs = ready.ready.issuedAtMs - 1; if (bad === 'future') tap.tapAtMs += 1;
    await expect(h.client.decide(ready, tap)).rejects.toThrow(); expect(h.allocated).toHaveLength(0);
  });
  it.each(['expired', 'owner', 'route', 'closed'])('blocks %s preparation before a command exists', async change => {
    const h = harness(), ready = await h.approve();
    if (change === 'expired') h.expire(); if (change === 'owner') h.owner(); if (change === 'route') h.rotate(); if (change === 'closed') h.client.close();
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); expect(h.allocated).toHaveLength(0);
  });
  it.each(['owner', 'route', 'expiry'])('keeps the journal command ID but sends nothing when %s changes during prepare persistence', async change => {
    const h = harness(), ready = await h.approve();
    h.setHash(async () => { if (change === 'owner') h.owner(); else if (change === 'route') h.rotate(); else h.expire(); });
    const failed = await h.client.decide(ready, h.tap()).catch(error => error);
    expect(failed).toMatchObject({ dispatchOutcome: 'not_dispatched', commandId: h.allocated[0] });
    expect(h.writes()).toHaveLength(0); expect((await h.journal.pending(accountId, 'registered-device'))[0].status).toBe('unknown');
  });
  it('persists the captured account locator when the owner changes during recovery setItem', async () => {
    const h = harness(), ready = await h.approve();
    h.setStore(async (key, value) => { if (key === 'recovery' && JSON.parse(value).entries[0].status === 'pending') h.owner(); });
    await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'not_dispatched' });
    expect(h.writes()).toHaveLength(0); expect((await h.recovery.list(accountId, projectId))[0].status).toBe('unknown');
  });
  it.each(['beforeCommit', 'afterCommit', 'corrupt', 'capacity'])('never sends when durable recovery fails: %s', async failure => {
    const h = harness(), ready = await h.approve();
    if (failure === 'corrupt') h.saved.set('recovery', '{"schema":"broken"}');
    else if (failure === 'capacity') for (let i = 0; i < 2; i++) await h.recovery.savePending({ accountId, projectId,
      commandId: randomUUID(), eventId: randomUUID(), createdAtMs: 1700000000000 + i, action: 'team.visual_review.revoke' });
    else h.setStore(async (key, value) => { if (key === 'recovery') { if (failure === 'afterCommit') h.saved.set(key, value); throw new Error('storage refused'); } });
    await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'not_dispatched' });
    expect(h.writes()).toHaveLength(0);
    if (failure === 'corrupt') expect(h.saved.get('recovery')).toBe('{"schema":"broken"}');
    if (failure === 'afterCommit') expect((await h.recovery.list(accountId, projectId))[0]).toMatchObject({ commandId: h.allocated[0], status: 'unknown' });
  });
  it.each(['timeout', 'owner', 'route', 'surface', 'ttl'])('turns a post-frame %s into lookup-only recovery', async failure => {
    const h = harness(), ready = await h.approve();
    h.setAfter(async action => { if (action !== 'team.visual_review.decide') return;
      if (failure === 'timeout') throw new Error('timeout'); if (failure === 'owner') h.owner();
      if (failure === 'route') h.rotate(); if (failure === 'surface') h.show(false); if (failure === 'ttl') h.expire(); });
    await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'unknown', commandId: expect.any(String) });
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow();
    expect(h.writes()).toHaveLength(1); expect((await h.recovery.list(accountId, projectId))[0].status).toBe('unknown');
  });
  it('recovers a lost ACK from a newly captured route/device without another prepare or write', async () => {
    const h = harness(), ready = await h.approve(); h.setAfter(async action => { if (action === 'team.visual_review.decide') throw new Error('ACK lost'); });
    await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    h.rotate(); h.setAfter(async () => {}); const fresh = h.newClient(accountId, 'replacement-device');
    const result = await fresh.lookup(h.allocated[0]); expect(result.outcome).toBe('recorded');
    expect((await fresh.listRecovery())[0].status).toBe('recorded'); expect(h.writes()).toHaveLength(1);
    expect(h.sent.at(-1)?.action).toBe('team.visual_review.decision_lookup');
    expect(await h.journal.pending(accountId, 'registered-device')).toEqual([]);
  });
  it('not_found or a lookup network error never clears unknown or permits another POST', async () => {
    const h = harness(), ready = await h.approve(); h.setAfter(async action => { if (action === 'team.visual_review.decide') throw new Error('ACK lost'); });
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); h.setAfter(async () => {});
    h.setResponse((action, reply) => action === 'team.visual_review.decision_lookup' ? { ...reply, outcome: 'not_found', record: null } : reply);
    expect((await h.client.lookup(h.allocated[0])).outcome).toBe('not_found');
    h.setAfter(async () => { throw new Error('offline'); }); await expect(h.client.lookup(h.allocated[0])).rejects.toThrow();
    expect((await h.recovery.list(accountId, projectId))[0].status).toBe('unknown'); expect(h.writes()).toHaveLength(1);
    await expect(h.client.prepareRevoke(h.recorded.record.decision_id, ['checkout'], h.surface)).rejects.toMatchObject({ reason: 'preparation_used' });
  });
  it.each(['project', 'command', 'decision', 'extra'])('does not mark recorded for a misbound lookup %s', async field => {
    const h = harness(), ready = await h.approve(); h.setAfter(async action => { if (action === 'team.visual_review.decide') throw new Error('ACK lost'); });
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); h.setAfter(async () => {});
    h.setResponse((action, reply) => {
      if (action !== 'team.visual_review.decision_lookup') return reply;
      if (field === 'project') reply.projectId = '2'.repeat(32); if (field === 'command') reply.commandId = randomUUID();
      if (field === 'extra') reply.signature = 'forbidden';
      if (field === 'decision') { reply.record.decision = 'reject'; reply.record.effective_states.forEach((s: any) => { s.state = 'rejected'; }); }
      return reply;
    });
    await expect(h.client.lookup(h.allocated[0])).rejects.toThrow();
    expect((await h.recovery.list(accountId, projectId))[0].status).toBe('unknown'); expect(h.writes()).toHaveLength(1);
  });
  it('invalidates ready arriving after the captured route changes without creating a command', async () => {
    const h = harness(); h.setAfter(async action => { if (action === 'team.visual_review.prepare_decision') h.rotate(); });
    await expect(h.approve()).rejects.toThrow(); expect(h.allocated).toHaveLength(0); expect(h.writes()).toHaveLength(0);
  });
  it('does not lose a confirmed locator when the route changes during recorded persistence', async () => {
    const h = harness(), ready = await h.approve();
    h.setStore(async (key, value) => { if (key === 'recovery' && JSON.parse(value).entries[0]?.status === 'recorded') h.rotate(); });
    await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    expect((await h.recovery.list(accountId, projectId))[0].status).toBe('recorded'); expect(h.writes()).toHaveLength(1);
  });
  it.each(['record', 'confirm'])('keeps recovery when %s persistence fails after an authoritative reply', async failure => {
    const h = harness(), ready = await h.approve();
    h.setStore(async (key, value) => {
      const rows = JSON.parse(value).entries;
      if (failure === 'record' && key === 'recovery' && rows[0]?.status === 'recorded' || failure === 'confirm' && key === 'commands' && rows.length === 0) throw new Error('disk full');
    });
    await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    expect((await h.recovery.list(accountId, projectId))[0].status).toBe(failure === 'record' ? 'unknown' : 'recorded');
    h.setStore(async () => {}); await h.client.lookup(h.allocated[0]);
    expect((await h.recovery.list(accountId, projectId))[0].status).toBe('recorded'); expect(h.writes()).toHaveLength(1);
  });
  it.each(['projectId', 'commandId', 'eventId', 'candidate_id', 'decision', 'recorded_version', 'state_ids', 'requirement_ids', 'extra', 'duplicate'])('retains unknown for misbound write response %s', async field => {
    const h = harness(), ready = await h.approve();
    h.setResponse((action, reply) => {
      if (action !== 'team.visual_review.decide') return reply;
      if (field === 'duplicate') return JSON.stringify(reply).replace('"schema":', '"schema":"duplicate","schema":');
      if (field === 'extra') reply.signature = 'not permitted';
      else if (['projectId', 'commandId', 'eventId'].includes(field)) reply[field] = field === 'projectId' ? '2'.repeat(32) : randomUUID();
      else if (field === 'state_ids' || field === 'requirement_ids') reply.record[field] = [...reply.record[field]].reverse();
      else reply.record[field] = field === 'recorded_version' ? 2 : field === 'candidate_id' ? '3'.repeat(32) : 'reject';
      return reply;
    });
    await expect(h.client.decide(ready, h.tap())).rejects.toMatchObject({ dispatchOutcome: 'unknown' });
    expect((await h.recovery.list(accountId, projectId))[0].status).toBe('unknown'); expect(h.writes()).toHaveLength(1);
  });
  it.each(['projectId', 'reviewSessionId', 'presentationId', 'displayGeneration', 'candidateId', 'sourceRunId', 'challengeId', 'manifestDigest', 'galleryDigest', 'displayReceiptId', 'expiresAtMs'])('rejects misbound prepare %s before journaling', async field => {
    const h = harness();
    h.setResponse((action, reply) => {
      if (action === 'team.visual_review.prepare_decision') reply[field] = field === 'expiresAtMs' ? 1700000000000 : field === 'displayGeneration' ? 2
        : field.endsWith('Digest') ? '9'.repeat(64) : field === 'reviewSessionId' || field === 'presentationId' ? randomUUID() : '9'.repeat(32);
      return reply;
    });
    await expect(h.approve()).rejects.toThrow(); expect(h.allocated).toHaveLength(0);
  });
  it.each(['project', 'decision'])('rejects a misbound history %s without depending on a review', async field => {
    const h = harness(); h.setResponse((_action, reply) => { if (field === 'project') reply.projectId = '2'.repeat(32); else reply.record.decision_id = '9'.repeat(32); return reply; });
    await expect(h.client.get(h.recorded.record.decision_id)).rejects.toThrow(); expect(h.reviewSent).toHaveLength(0);
  });
  it('does not mutate another account recovery entry on lookup', async () => {
    const h = harness(), ready = await h.approve(); h.setAfter(async action => { if (action === 'team.visual_review.decide') throw new Error('ACK lost'); });
    await expect(h.client.decide(ready, h.tap())).rejects.toThrow(); h.setAfter(async () => {});
    const other = h.newClient('account-two'); expect(await other.listRecovery()).toEqual([]);
    await other.lookup(h.allocated[0]); expect((await h.recovery.list(accountId, projectId))[0].status).toBe('unknown');
  });
});

import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { afterEach, describe, expect, it, vi } from 'vitest';
import fixture from '../../../packages/protocol/tests/fixtures/team-visual-decision.json';
import reviewFixture from '../../../packages/protocol/tests/fixtures/team-visual-review.json';
import { createTeamVisualReviewSession, assertTeamVisualDecisionReview } from '../lib/terminal-control/team-visual-review-session';

vi.mock('../lib/terminal-control/team-visual-original-source', () => ({
  createTeamVisualOriginalSource: (access: any) => ({ assertCurrent: access.assertCurrent,
    load: async () => access.withAsset(async (_asset: unknown, check: () => void) => { check(); return 'file:///verified-panel-fixture.png'; }),
    dispose: async () => {},
  }),
}));

// Execute the actual TSX handlers and hook timing. Native primitives and the
// independently tested dedicated client are controlled boundaries; these are
// not real RN device, display-signature or network acceptance claims.
type Element = { type: string; props: any };
const now = 1700000001000;
const tapId = '99999999-9999-4999-8999-999999999999';
const wire = (name: string) => JSON.parse(fixture.cases.find(row => row.name === name)!.raw);
function deferred<T>() { let resolve!: (value: T) => void, reject!: (error: unknown) => void;
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }
function harness() {
  vi.useFakeTimers(); vi.setSystemTime(now);
  type Hook = { value?: any; deps?: unknown[]; cleanup?: () => void };
  const hooks: Hook[] = [], layout: Array<() => void> = [], passive: Array<() => void> = [];
  let cursor = 0, dirty = false, root: Element, props: any;
  const events = new Map<string, (value?: any) => void>();
  const app = { currentState: 'active', addEventListener: (name: string, fn: (value?: any) => void) => {
    events.set(name, fn); return { remove: () => events.delete(name) };
  } };
  const effect = (queue: Array<() => void>, fn: () => (() => void) | void, deps: unknown[]) => {
    const index = cursor++, old = hooks[index];
    if (old && deps.every((value, i) => Object.is(value, old.deps?.[i]))) return;
    const hook = old ?? {}; hooks[index] = hook; hook.deps = deps;
    queue.push(() => { hook.cleanup?.(); hook.cleanup = fn() || undefined; });
  };
  const react = {
    createElement: (type: string, p: any, ...children: any[]) => ({ type, props: { ...p, children } }),
    useState: (initial: any) => {
      const index = cursor++; hooks[index] ??= { value: typeof initial === 'function' ? initial() : initial };
      return [hooks[index].value, (value: any) => {
        const next = typeof value === 'function' ? value(hooks[index].value) : value;
        if (!Object.is(next, hooks[index].value)) { hooks[index].value = next; dirty = true; }
      }];
    },
    useRef: (initial: any) => { const index = cursor++; hooks[index] ??= { value: { current: initial } }; return hooks[index].value; },
    useLayoutEffect: (fn: any, deps: unknown[]) => effect(layout, fn, deps),
    useEffect: (fn: any, deps: unknown[]) => effect(passive, fn, deps),
  };
  const randomUUID = vi.fn(() => tapId);
  const source = readFileSync(new URL('../lib/components/TeamVisualDecisionPanel.tsx', import.meta.url), 'utf8');
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.React } }).outputText;
  const exports: Record<string, any> = {};
  new Function('require', 'exports', js)((id: string) => {
    if (id === 'react') return { ...react, default: react };
    if (id === 'expo-crypto') return { randomUUID };
    if (id === 'react-native') return { AppState: app, ScrollView: 'ScrollView', StyleSheet: { create: (value: any) => value },
      Text: 'Text', TextInput: 'TextInput', TouchableOpacity: 'TouchableOpacity', View: 'View' };
    throw new Error(`unexpected dependency ${id}`);
  }, exports);
  const render = (next = props) => { props = next; cursor = 0; dirty = false; root = exports.TeamVisualDecisionPanel(props); };
  const find = (type: string, label?: string, node = root): Element | undefined => {
    if (node?.type === type && (!label || node.props.accessibilityLabel === label)) return node;
    for (const child of node?.props.children?.flat(Infinity) ?? []) if (child && typeof child === 'object') {
      const found = find(type, label, child); if (found) return found;
    }
    return undefined;
  };
  const flush = (queue: Array<() => void>) => queue.splice(0).forEach(fn => fn());
  const settle = async () => { for (let i = 0; i < 16; i++) { flush(layout); flush(passive); await Promise.resolve(); if (dirty) render(); } };
  return { render, settle, find, app, events, randomUUID,
    button: (label: string) => find('TouchableOpacity', label),
    text: (value: string) => find('TextInput', '设计决定说明')!.props.onChangeText(value),
    unmount: () => hooks.forEach(hook => hook.cleanup?.()),
  };
}
function setup() {
  const ready = wire('prepare_decision-response'), result = wire('decide-response');
  const review = { captureDecisionReview: vi.fn((_decision: string, guard: () => void) => { guard(); return { assertCurrent: guard }; }) };
  const entry: any = { accountId: 'account-one', projectId: ready.projectId, commandId: result.commandId,
    eventId: result.eventId, createdAtMs: now, action: 'team.visual_review.decide', decision: 'approve', status: 'unknown', decisionId: null };
  const client = {
    assertCurrent: vi.fn(), close: vi.fn(),
    prepareDecision: vi.fn(async (_review: unknown, decision: string) => ({ ready: { ...ready, decision } })),
    decide: vi.fn(async (_cap: unknown, _tap: unknown) => result),
    prepareRevoke: vi.fn(async (_id: string, _states: readonly string[], guard: () => void) => { guard(); return { ready: wire('prepare_revoke-response') }; }),
    revoke: vi.fn(async (_cap: unknown, _tap: unknown) => ({ ...result, record: { ...result.record, decision: 'revoke' } })),
    get: vi.fn(async (_id: string) => ({ ...wire('decision_lookup-response'), schema: 'team-visual-decision-read/v1' })),
    lookup: vi.fn(async (_id: string) => wire('decision_lookup-response')),
    listRecovery: vi.fn(async () => [entry]),
  };
  const props = { client, mode: 'review', review, canApprove: true, assertSurfaceCurrent: vi.fn() };
  return { props, client, review, entry, ready, result };
}
afterEach(() => { vi.restoreAllMocks(); vi.useRealTimers(); });

describe('actual design decision native event handlers', () => {
  it('checks the real captured approval before locking a queued final tap when the parent has not rendered the image failure yet', async () => {
    const h = harness(), s = setup();
    const session = createTeamVisualReviewSession({ scope: reviewFixture.scope, deviceId: 'registered-device', ownerRevision: '2',
      now: () => now, eventId: () => tapId,
      assets: { downloadTicket: async () => { throw Error('sink boundary'); }, unprotectSecret: async () => { throw Error('sink boundary'); } },
      transport: { assertCurrent() {}, close() {}, async send(action) {
        return JSON.stringify(action === 'team.visual_review.list' ? reviewFixture.list : action === 'team.visual_review.open' ? reviewFixture.open
          : action === 'team.visual_review.image_access' ? reviewFixture.imageAccess : action === 'team.visual_review.displayed' ? reviewFixture.receipt : reviewFixture.close);
      } },
    });
    try {
      const list = await session.list(), opened = await session.open(list.candidates[0]);
      await session.loadOriginal(opened.presentation.images[0]); opened.presentation.setVisible(true);
      const image = opened.presentation.select('_hero'); image.loaded(300, 200); image.layout(390, 600); image.preparePaint()!();
      await session.recordDisplayed(opened.presentation.observation()!, () => {});
      s.client.prepareDecision.mockImplementation(async (capture: any, decision) => {
        assertTeamVisualDecisionReview(capture);
        return { ready: { ...s.ready, decision, displayReceiptId: decision === 'approve' ? capture.receipt.displayReceiptId : null } };
      });
      const input = { ...s.props, review: session, reviewRevision: 0 };
      h.render(input); await h.settle(); h.button('准备采用此设计')!.props.onPress(); await h.settle();
      h.text('确认'); await h.settle(); const oldTap = h.button('确认提交设计决定')!.props.onPress;
      session.invalidateOriginal(opened.presentation.images[0]);
      // Intentionally retain old props: neither revision nor canApprove has
      // reached this panel yet. Only its actual captured session is now stale.
      oldTap(); await h.settle();
      expect(s.client.decide).not.toHaveBeenCalled(); expect(h.randomUUID).not.toHaveBeenCalled();
      h.render({ ...input, reviewRevision: 1, canApprove: false }); await h.settle();
      h.button('准备退回此设计')!.props.onPress(); await h.settle();
      expect(s.client.prepareDecision.mock.calls.map(call => call[1])).toEqual(['approve', 'reject']);
      expect(h.button('确认提交设计决定')).toBeDefined(); expect(s.client.decide).not.toHaveBeenCalled();
    } finally { h.unmount(); await session.close(); }
  });
  it('prepares explicit rejection through the real session capture after original failure, with no fabricated receipt', async () => {
    const h = harness(), s = setup();
    const session = createTeamVisualReviewSession({ scope: reviewFixture.scope, deviceId: 'registered-device', ownerRevision: '2',
      now: () => now, eventId: () => tapId,
      assets: { downloadTicket: async () => { throw Error('no original'); }, unprotectSecret: async () => { throw Error('no original'); } },
      transport: { assertCurrent() {}, close() {}, async send(action) {
        return JSON.stringify(action === 'team.visual_review.list' ? reviewFixture.list : action === 'team.visual_review.open' ? reviewFixture.open : reviewFixture.close);
      } },
    });
    try {
      const list = await session.list(), opened = await session.open(list.candidates[0]);
      session.invalidateOriginal(opened.presentation.images[0]);
      s.client.prepareDecision.mockImplementation(async (capture: any, decision) => {
        assertTeamVisualDecisionReview(capture); expect(capture.gallery).toBe(opened.gallery);
        expect(capture.receipt).toBeUndefined(); expect(decision).toBe('reject');
        return { ready: { ...s.ready, decision, displayReceiptId: null } };
      });
      h.render({ ...s.props, review: session, reviewRevision: 1, canApprove: false }); await h.settle();
      h.button('准备采用此设计')!.props.onPress(); await h.settle(); expect(s.client.prepareDecision).not.toHaveBeenCalled();
      h.button('准备退回此设计')!.props.onPress(); await h.settle();
      expect(s.client.prepareDecision).toHaveBeenCalledOnce(); h.text('原图无法查看，请修正'); await h.settle();
      h.button('确认提交设计决定')!.props.onPress(); await h.settle();
      expect(s.client.decide).toHaveBeenCalledOnce(); expect(s.client.decide.mock.calls[0][0]).toMatchObject({ ready: { decision: 'reject', displayReceiptId: null } });
    } finally { h.unmount(); await session.close(); }
  });
  it('discards a prepared approval on original failure, leaves explicit rejection available, and cannot revive its old final tap', async () => {
    const h = harness(), s = setup(); h.render({ ...s.props, reviewRevision: 0 }); await h.settle();
    h.button('准备采用此设计')!.props.onPress(); await h.settle(); h.text('确认采用'); await h.settle();
    const oldTap = h.button('确认提交设计决定')!.props.onPress;
    h.render({ ...s.props, reviewRevision: 1, canApprove: false });
    oldTap(); await h.settle(); expect(s.client.decide).not.toHaveBeenCalled();
    expect(h.button('确认提交设计决定')).toBeUndefined();
    expect(h.button('准备采用此设计')!.props.disabled).toBe(true);
    h.button('准备退回此设计')!.props.onPress(); await h.settle();
    expect(s.client.prepareDecision.mock.calls.at(-1)![1]).toBe('reject');
    oldTap(); await h.settle(); expect(s.client.decide).not.toHaveBeenCalled();
    h.text('原图不可用，请修正'); await h.settle();
    h.button('确认提交设计决定')!.props.onPress(); await h.settle();
    expect(s.client.decide).toHaveBeenCalledOnce(); h.unmount();
  });
  it('does not install a late approval preparation after the original-failure revision changes', async () => {
    const h = harness(), s = setup(), pending = deferred<any>();
    s.client.prepareDecision.mockImplementationOnce(() => pending.promise);
    h.render({ ...s.props, reviewRevision: 0 }); await h.settle();
    h.button('准备采用此设计')!.props.onPress(); await h.settle();
    h.render({ ...s.props, reviewRevision: 1, canApprove: false });
    pending.resolve({ ready: s.ready }); await h.settle();
    expect(h.button('确认提交设计决定')).toBeUndefined(); expect(s.client.decide).not.toHaveBeenCalled();
    h.button('准备退回此设计')!.props.onPress(); await h.settle();
    expect(s.client.prepareDecision.mock.calls.at(-1)![1]).toBe('reject'); h.unmount();
  });
  it.each(['in_flight', 'unknown'])('keeps the original %s command locked and queryable across original failure', async timing => {
    const h = harness(), s = setup(), pending = deferred<any>();
    s.client.decide.mockImplementation(() => pending.promise);
    s.client.lookup.mockResolvedValue({ outcome: 'not_found', record: null });
    h.render({ ...s.props, reviewRevision: 0 }); await h.settle();
    h.button('准备采用此设计')!.props.onPress(); await h.settle(); h.text('确认'); await h.settle();
    const oldTap = h.button('确认提交设计决定')!.props.onPress; oldTap(); await h.settle();
    if (timing === 'in_flight') h.render({ ...s.props, reviewRevision: 1, canApprove: false });
    pending.reject(Object.assign(new Error('ACK unknown'), { commandId: s.result.commandId })); await h.settle();
    if (timing === 'unknown') { h.render({ ...s.props, reviewRevision: 1, canApprove: false }); await h.settle(); }
    expect(h.button('准备退回此设计')).toBeUndefined(); expect(h.button('准备采用此设计')).toBeUndefined();
    expect(h.button('查回本次设计决定')).toBeDefined();
    h.button('查回本次设计决定')!.props.onPress(); await h.settle(); oldTap(); await h.settle();
    expect(s.client.lookup).toHaveBeenCalledWith(s.result.commandId); expect(s.client.decide).toHaveBeenCalledOnce();
    expect(h.button('准备退回此设计')).toBeUndefined(); h.unmount();
  });
  it.each(['approve', 'reject'])('prepares %s without writing, then one final onPress freezes the event and sends once', async decision => {
    const h = harness(), s = setup(); h.render({ ...s.props, canApprove: decision === 'approve' }); await h.settle();
    h.button(decision === 'approve' ? '准备采用此设计' : '准备退回此设计')!.props.onPress(); await h.settle();
    expect(s.review.captureDecisionReview).toHaveBeenCalledWith(decision, expect.any(Function));
    expect(s.client.prepareDecision).toHaveBeenCalledOnce(); expect(s.client.decide).not.toHaveBeenCalled();
    expect(h.randomUUID).not.toHaveBeenCalled();
    const beforeText = h.button('确认提交设计决定')!; expect(beforeText.props.disabled).toBe(true);
    beforeText.props.onPress(); expect(s.client.decide).not.toHaveBeenCalled();
    h.text('核对完成，按此范围执行。'); await h.settle();
    const tap = h.button('确认提交设计决定')!.props.onPress;
    tap(); tap(); await h.settle();
    expect(s.client.decide).toHaveBeenCalledOnce(); expect(h.randomUUID).toHaveBeenCalledOnce();
    expect(s.client.decide.mock.calls[0][1]).toEqual({ eventId: tapId, inputText: '核对完成，按此范围执行。', tapAtMs: now, foregroundGeneration: 1 });
    expect(h.button('确认提交设计决定')).toBeUndefined(); expect(h.button('准备采用此设计')).toBeUndefined();
    tap(); await h.settle(); expect(s.client.decide).toHaveBeenCalledOnce(); h.unmount();
  });
  it('does not prepare approval before the real full-display receipt but still permits reject', async () => {
    const h = harness(), s = setup(); h.render({ ...s.props, canApprove: false }); await h.settle();
    expect(h.button('准备采用此设计')!.props.disabled).toBe(true);
    h.button('准备采用此设计')!.props.onPress(); await h.settle(); expect(s.client.prepareDecision).not.toHaveBeenCalled();
    h.button('准备退回此设计')!.props.onPress(); await h.settle();
    expect(s.client.prepareDecision).toHaveBeenCalledWith(expect.any(Object), 'reject'); h.unmount();
  });
  it.each(['background', 'blur', 'route', 'unmount'])('does not expose or send a late preparation after %s loss', async reason => {
    const h = harness(), s = setup(), pending = deferred<any>();
    s.client.prepareDecision.mockImplementation(() => pending.promise);
    h.render(s.props); await h.settle(); h.button('准备采用此设计')!.props.onPress(); await h.settle();
    if (reason === 'background') { h.app.currentState = 'background'; h.events.get('change')!('background'); }
    else if (reason === 'blur') h.events.get('blur')!();
    else if (reason === 'route') s.props.assertSurfaceCurrent.mockImplementation(() => { throw new Error('route changed'); });
    else h.unmount();
    pending.resolve({ ready: s.ready }); await h.settle();
    expect(h.button('确认提交设计决定')).toBeUndefined(); expect(s.client.decide).not.toHaveBeenCalled();
    h.app.currentState = 'active'; if (reason !== 'unmount') { await h.settle(); h.unmount(); }
  });
  it.each(['receipt', 'expiry', 'surface'])('rechecks %s in the old final callback before any write', async reason => {
    const h = harness(), s = setup(); h.render(s.props); await h.settle();
    h.button('准备采用此设计')!.props.onPress(); await h.settle(); h.text('确认'); await h.settle();
    const oldTap = h.button('确认提交设计决定')!.props.onPress;
    if (reason === 'receipt') h.render({ ...s.props, canApprove: false });
    else if (reason === 'expiry') vi.setSystemTime(s.ready.expiresAtMs);
    else s.props.assertSurfaceCurrent.mockImplementation(() => { throw new Error('surface closed'); });
    oldTap(); await h.settle(); expect(s.client.decide).not.toHaveBeenCalled(); expect(h.randomUUID).not.toHaveBeenCalled(); h.unmount();
  });
  it('an unknown write only offers lookup of its original command, including not-found', async () => {
    const h = harness(), s = setup();
    s.client.decide.mockRejectedValue(Object.assign(new Error('unknown'), { commandId: s.result.commandId }));
    s.client.lookup.mockResolvedValue({ outcome: 'not_found', record: null });
    h.render(s.props); await h.settle(); h.button('准备采用此设计')!.props.onPress(); await h.settle();
    h.text('确认'); await h.settle(); const oldTap = h.button('确认提交设计决定')!.props.onPress;
    oldTap(); await h.settle();
    expect(h.button('查回本次设计决定')).toBeDefined(); expect(h.button('准备采用此设计')).toBeUndefined();
    h.button('查回本次设计决定')!.props.onPress(); await h.settle();
    expect(s.client.lookup).toHaveBeenCalledWith(s.result.commandId); expect(s.client.decide).toHaveBeenCalledOnce();
    expect(h.button('查回本次设计决定')).toBeDefined(); oldTap(); await h.settle(); expect(s.client.decide).toHaveBeenCalledOnce(); h.unmount();
  });
  it('treats a not-dispatched journal failure as non-success and never retries that tap', async () => {
    const h = harness(), s = setup();
    // The real helper suite proves durable save failure occurs before transport.
    // This boundary test verifies the UI cannot turn that rejection into retry.
    s.client.decide.mockRejectedValue(Object.assign(new Error('persist failed'), { dispatchOutcome: 'not_dispatched' }));
    h.render(s.props); await h.settle(); h.button('准备退回此设计')!.props.onPress(); await h.settle();
    h.text('需修正'); await h.settle(); const tap = h.button('确认提交设计决定')!.props.onPress;
    tap(); await h.settle(); tap(); await h.settle();
    expect(s.client.decide).toHaveBeenCalledOnce(); expect(s.client.get).not.toHaveBeenCalled();
    expect(h.button('准备退回此设计')).toBeUndefined(); expect(h.button('刷新设计决定记录')).toBeDefined(); h.unmount();
  });
});

describe('independent current-route record and revoke UI', () => {
  it('shows directory-only history without enabling detail, approval, revoke or local journal operations', async () => {
    const h = harness(), s = setup();
    const row = { decision_id: 'e'.repeat(32), scope_id: 'a'.repeat(32), candidate_id: 'b'.repeat(32), recorded_version: 7, decision: 'approve', created_at_ms: now };
    const directory = { assertCurrent: vi.fn(), close: vi.fn(), list: vi.fn(async () => ({ schema: 'team-visual-decision-directory/v1', projectId: s.ready.projectId, decisions: [row], nextDecisionId: '' })) };
    h.render({ mode: 'recovery', directory, assertSurfaceCurrent: vi.fn() }); await h.settle();
    expect(directory.list).toHaveBeenCalledWith(''); expect(h.button(`查看项目设计决定 ${row.decision_id}`)).toBeUndefined();
    expect(h.button('准备采用此设计')).toBeUndefined(); expect(h.button('准备撤回选中状态')).toBeUndefined();
    expect(h.button('刷新设计决定记录')).toBeUndefined(); expect(h.button('刷新项目设计决定目录')).toBeDefined();
    expect(s.client.listRecovery).not.toHaveBeenCalled(); expect(s.client.get).not.toHaveBeenCalled(); h.unmount();
  });
  it('loads paginated project history alongside local unknowns and reads current state before any revoke', async () => {
    const h = harness(), s = setup();
    const first = { decision_id: s.result.record.decision_id, scope_id: 'a'.repeat(32), candidate_id: 'b'.repeat(32), recorded_version: 7, decision: 'approve', created_at_ms: now };
    const firstPage = [first, ...Array.from({ length: 19 }, (_, i) => ({ ...first, decision_id: (300 - i).toString(16).padStart(32, '0'), created_at_ms: now - i - 1 }))];
    const nextCursor = firstPage.at(-1)!.decision_id;
    const second = { ...first, decision_id: 'd'.repeat(32), recorded_version: 6, decision: 'reject', created_at_ms: now - 100 };
    const directory = { assertCurrent: vi.fn(), close: vi.fn(), list: vi.fn(async (after = '') => ({
      schema: 'team-visual-decision-directory/v1', projectId: s.ready.projectId, decisions: after ? [second] : firstPage, nextDecisionId: after ? '' : nextCursor,
    })) };
    h.render({ ...s.props, mode: 'recovery', review: undefined, directory }); await h.settle();
    expect(directory.list).toHaveBeenCalledWith(''); expect(s.client.listRecovery).toHaveBeenCalledOnce();
    expect(h.button(`查看设计操作 ${s.entry.commandId}`)).toBeDefined();
    expect(h.button(`查看项目设计决定 ${first.decision_id}`)).toBeDefined();
    expect(s.client.get).not.toHaveBeenCalled(); expect(h.button('撤回状态 checkout')).toBeUndefined();
    h.button('查看更多项目设计决定')!.props.onPress(); await h.settle();
    expect(directory.list).toHaveBeenLastCalledWith(nextCursor);
    expect(h.button(`查看项目设计决定 ${first.decision_id}`)).toBeDefined();
    expect(h.button(`查看项目设计决定 ${second.decision_id}`)).toBeDefined();
    expect(h.button('查看更多项目设计决定')).toBeUndefined();
    h.button(`查看项目设计决定 ${first.decision_id}`)!.props.onPress(); await h.settle();
    expect(s.client.get).toHaveBeenCalledWith(first.decision_id);
    // The original full current projection, not the historical summary's
    // decision/version, selects which states can now be revoked.
    expect(h.button('撤回状态 checkout')).toBeDefined(); expect(h.button('撤回状态 checkout.loading')).toBeUndefined();
    expect(s.client.prepareRevoke).not.toHaveBeenCalled(); expect(s.client.revoke).not.toHaveBeenCalled();
    h.button('刷新项目设计决定目录')!.props.onPress(); await h.settle();
    expect(directory.list).toHaveBeenLastCalledWith(''); expect(h.button(`查看项目设计决定 ${second.decision_id}`)).toBeUndefined(); h.unmount();
  });
  it.each(['background', 'route', 'replacement'])('rejects a late directory page after %s invalidation', async reason => {
    const h = harness(), s = setup(), page = deferred<any>();
    const directory = { assertCurrent: vi.fn(), close: vi.fn(), list: vi.fn(() => page.promise) };
    const p = { ...s.props, mode: 'recovery', directory };
    h.render(p); await h.settle(); expect(directory.list).toHaveBeenCalledOnce();
    if (reason === 'background') { h.app.currentState = 'background'; h.events.get('change')!('background'); }
    else if (reason === 'route') s.props.assertSurfaceCurrent.mockImplementation(() => { throw new Error('route lost'); });
    else h.render({ ...p, directory: undefined });
    const id = 'e'.repeat(32);
    page.resolve({ projectId: s.ready.projectId, decisions: [{ decision_id: id, decision: 'approve', recorded_version: 9, created_at_ms: now }], nextDecisionId: '' });
    await h.settle(); expect(h.button(`查看项目设计决定 ${id}`)).toBeUndefined();
    expect(s.client.get).not.toHaveBeenCalled(); expect(s.client.prepareRevoke).not.toHaveBeenCalled(); h.unmount();
  });
  it('keeps local unknown recovery when the independent project directory is absent or fails', async () => {
    const h = harness(), s = setup();
    const directory = { assertCurrent: vi.fn(), close: vi.fn(), list: vi.fn(async () => { throw new Error('unavailable'); }) };
    h.render({ ...s.props, mode: 'recovery', directory }); await h.settle();
    expect(h.button(`查看设计操作 ${s.entry.commandId}`)).toBeDefined();
    h.button(`查看设计操作 ${s.entry.commandId}`)!.props.onPress(); await h.settle();
    expect(s.client.lookup).toHaveBeenCalledWith(s.entry.commandId); expect(s.client.decide).not.toHaveBeenCalled(); h.unmount();
  });
  it('queries unknown records without a review, allows only still-owned approved states, and invalidates old final callbacks', async () => {
    const h = harness(), s = setup();
    h.render({ ...s.props, mode: 'recovery', review: undefined, canApprove: false }); await h.settle();
    expect(s.client.listRecovery).toHaveBeenCalledOnce(); expect(s.client.prepareDecision).not.toHaveBeenCalled();
    h.button(`查看设计操作 ${s.entry.commandId}`)!.props.onPress(); await h.settle();
    expect(s.client.lookup).toHaveBeenCalledWith(s.entry.commandId); expect(s.client.get).not.toHaveBeenCalled();
    expect(h.button('撤回状态 checkout')).toBeDefined(); expect(h.button('撤回状态 checkout.loading')).toBeUndefined();
    h.button('撤回状态 checkout')!.props.onPress(); await h.settle();
    h.button('准备撤回选中状态')!.props.onPress(); await h.settle();
    expect(s.client.prepareRevoke).toHaveBeenCalledWith(s.result.record.decision_id, ['checkout'], expect.any(Function));
    expect(s.client.revoke).not.toHaveBeenCalled();
    h.text('撤回该状态'); await h.settle(); const oldTap = h.button('确认提交设计决定')!.props.onPress;
    // A refreshed record, even for the same historic command, invalidates its
    // prior local preparation rather than letting an old queued press send it.
    h.button(`查看设计操作 ${s.entry.commandId}`)!.props.onPress(); await h.settle();
    oldTap(); await h.settle(); expect(s.client.revoke).not.toHaveBeenCalled();
    h.button('撤回状态 checkout')!.props.onPress(); await h.settle();
    h.button('准备撤回选中状态')!.props.onPress(); await h.settle();
    const tap = h.button('确认提交设计决定')!.props.onPress; tap(); tap(); await h.settle();
    expect(s.client.revoke).toHaveBeenCalledOnce(); expect(s.client.decide).not.toHaveBeenCalled();
    expect(s.client.revoke.mock.calls[0][1]).toEqual({ eventId: tapId, inputText: '撤回该状态', tapAtMs: now, foregroundGeneration: 1 }); h.unmount();
  });
  it('uses immutable decision ID for recorded entries and does not rely on the old gallery', async () => {
    const h = harness(), s = setup();
    s.client.listRecovery.mockResolvedValue([{ ...s.entry, status: 'recorded', decisionId: s.result.record.decision_id }]);
    h.render({ ...s.props, mode: 'recovery', review: undefined }); await h.settle();
    h.button(`查看设计操作 ${s.entry.commandId}`)!.props.onPress(); await h.settle();
    expect(s.client.get).toHaveBeenCalledWith(s.result.record.decision_id); expect(s.client.lookup).not.toHaveBeenCalled();
    expect(s.review.captureDecisionReview).not.toHaveBeenCalled(); h.unmount();
  });
});

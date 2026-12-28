import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { afterEach, describe, expect, it, vi } from 'vitest';
import fixture from '../../../packages/protocol/tests/fixtures/team-visual-review.json';

// Execute the actual entry TSX. Hooks, navigation focus, native modal primitives
// and the session boundary are controlled here; this is not a device UI test.
type Element = { type: string; props: any };
function harness() {
  vi.useFakeTimers();
  type Hook = { value?: any; deps?: unknown[]; cleanup?: () => void };
  const hooks: Hook[] = []; let cursor = 0, dirty = false, root: Element, props: any;
  const layout: Array<() => void> = [], passive: Array<() => void> = [];
  const events = new Map<string, (value?: any) => void>();
  const app = { currentState: 'active', addEventListener: (name: string, fn: (value?: any) => void) => { events.set(name, fn); return { remove: () => events.delete(name) }; } };
  let focusCleanup: (() => void) | undefined;
  const effect = (queue: Array<() => void>, fn: () => (() => void) | void, deps: unknown[]) => {
    const index = cursor++, old = hooks[index];
    if (old && deps.every((value, i) => Object.is(value, old.deps?.[i]))) return;
    const hook = old ?? {}; hooks[index] = hook; hook.deps = deps;
    queue.push(() => { hook.cleanup?.(); hook.cleanup = fn() || undefined; });
  };
  const react = {
    Fragment: 'Fragment', createElement: (type: string, p: any, ...children: any[]) => ({ type, props: { ...p, children } }),
    useState: (initial: any) => {
      const index = cursor++; hooks[index] ??= { value: initial };
      return [hooks[index].value, (value: any) => { const next = typeof value === 'function' ? value(hooks[index].value) : value; if (next !== hooks[index].value) { hooks[index].value = next; dirty = true; } }];
    },
    useRef: (initial: any) => { const index = cursor++; hooks[index] ??= { value: { current: initial } }; return hooks[index].value; },
    useCallback: (fn: any, deps: any[]) => {
      const index = cursor++, old = hooks[index];
      if (!old || !deps.every((value, i) => Object.is(value, old.deps?.[i]))) hooks[index] = { value: fn, deps };
      return hooks[index].value;
    },
    useLayoutEffect: (fn: any, deps: any[]) => effect(layout, fn, deps), useEffect: (fn: any, deps: any[]) => effect(passive, fn, deps),
  };
  const source = readFileSync(new URL('../lib/components/TeamVisualReviewEntry.tsx', import.meta.url), 'utf8');
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.React } }).outputText;
  const exports: Record<string, any> = {};
  new Function('require', 'exports', js)((id: string) => {
    if (id === 'react') return { ...react, default: react };
    if (id === 'expo-router') return { useFocusEffect: (fn: () => () => void) => effect(passive, () => { focusCleanup = fn(); return focusCleanup; }, [fn]) };
    if (id === 'react-native') return { AppState: app, ActivityIndicator: 'ActivityIndicator', Modal: 'Modal', ScrollView: 'ScrollView',
      StyleSheet: { create: (value: any) => value }, Text: 'Text', TouchableOpacity: 'TouchableOpacity', View: 'View' };
    if (id === './TeamVisualReviewModal') return { TeamVisualReviewModal: 'TeamVisualReviewModal' };
    if (id === './TeamVisualDecisionPanel') return { TeamVisualDecisionPanel: 'TeamVisualDecisionPanel' };
    throw new Error(`unexpected dependency ${id}`);
  }, exports);
  const render = (next = props) => { props = next; cursor = 0; dirty = false; root = exports.TeamVisualReviewEntry(props); };
  const find = (type: string, label?: string, node = root): Element | undefined => {
    if (node?.type === type && (!label || node.props.accessibilityLabel === label)) return node;
    for (const child of node?.props.children?.flat(Infinity) ?? []) if (child && typeof child === 'object') { const found = find(type, label, child); if (found) return found; }
    return undefined;
  };
  const flush = (queue: Array<() => void>) => queue.splice(0).forEach(fn => fn());
  const settle = async () => { for (let i = 0; i < 12; i++) { flush(layout); flush(passive); await Promise.resolve(); if (dirty) render(); } };
  return { render, settle, find, app, events, blur: () => focusCleanup?.(),
    begin: () => find('TouchableOpacity', '查看团队设计稿')!.props.onPress(),
    select: () => find('ScrollView')!.props.children.flat(Infinity).find((child: any) => child?.type === 'TouchableOpacity')!.props.onPress(),
    unmount: () => hooks.forEach(hook => hook.cleanup?.()),
  };
}
function setup() {
  const session = {
    assertCurrent: vi.fn(), list: vi.fn(async () => fixture.list),
    open: vi.fn(async () => ({ gallery: fixture.open, presentation: { images: fixture.open.images } })),
    loadOriginal: vi.fn(async () => 'file:///mocked-original.png'), recordDisplayed: vi.fn(async () => fixture.receipt), close: vi.fn(async () => undefined),
  };
  const props = { enabled: true, ownerKey: 'workspace-one', scope: fixture.scope, capture: vi.fn((_scope: typeof fixture.scope, _isCurrentWorkspace: () => boolean) => session) };
  return { props, session };
}
afterEach(() => vi.useRealTimers());
describe('actual entry lifecycle and explicit user navigation', () => {
  it('opens read-only project history without a signed decision client', async () => {
    const h = harness(), { props } = setup();
    const directory = { assertCurrent: vi.fn(), close: vi.fn(), list: vi.fn() };
    const captureDecisions = vi.fn(), captureDirectory = vi.fn(() => directory);
    h.render({ ...props, enabled: false, decisionsEnabled: false, projectId: 'a'.repeat(32), captureDecisions, directoryEnabled: true, captureDirectory }); await h.settle();
    expect(captureDirectory).not.toHaveBeenCalled(); expect(h.find('TouchableOpacity', '查看团队设计稿')).toBeUndefined();
    h.find('TouchableOpacity', '查看设计决定与撤回记录')!.props.onPress(); await h.settle();
    h.find('Modal')!.props.onShow(); await h.settle();
    expect(captureDecisions).not.toHaveBeenCalled(); expect(props.capture).not.toHaveBeenCalled();
    const panel = h.find('TeamVisualDecisionPanel')!; expect(panel.props.client).toBeUndefined(); expect(panel.props.directory).toBe(directory);
    h.unmount(); expect(directory.close).toHaveBeenCalledOnce();
  });
  it.each([false, true])('captures the project directory only after explicit navigation with directory=%s', async directoryEnabled => {
    const h = harness(), { props } = setup();
    const client = { assertCurrent: vi.fn(), close: vi.fn() };
    const directory = { assertCurrent: vi.fn(), close: vi.fn(), list: vi.fn() };
    const captureDirectory = vi.fn((_scope: unknown, _project: string, _current: () => boolean) => directory);
    h.render({ ...props, enabled: false, decisionsEnabled: true, projectId: 'a'.repeat(32), captureDecisions: () => client, directoryEnabled, captureDirectory }); await h.settle();
    expect(captureDirectory).not.toHaveBeenCalled();
    h.find('TouchableOpacity', '查看设计决定与撤回记录')!.props.onPress(); await h.settle();
    expect(captureDirectory).toHaveBeenCalledTimes(directoryEnabled ? 1 : 0);
    expect(h.find('TeamVisualDecisionPanel')).toBeUndefined(); expect(directory.list).not.toHaveBeenCalled();
    h.find('Modal')!.props.onShow(); await h.settle();
    expect(h.find('TeamVisualDecisionPanel')!.props.directory).toBe(directoryEnabled ? directory : undefined);
    h.find('TouchableOpacity', '关闭设计稿目录')!.props.onPress(); await h.settle();
    expect(directory.close).toHaveBeenCalledTimes(directoryEnabled ? 1 : 0); expect(client.close).toHaveBeenCalledOnce(); h.unmount();
  });
  it.each(['capability', 'owner', 'foreground'])('invalidates directory capture before async continuation after %s changes', async reason => {
    const h = harness(), { props } = setup(), directory = { close: vi.fn(), assertCurrent: vi.fn() };
    const captureDirectory = vi.fn((_scope: unknown, _project: string, _current: () => boolean) => directory);
    const next = { ...props, enabled: false, decisionsEnabled: true, projectId: 'a'.repeat(32), captureDecisions: () => ({ close: vi.fn() }), directoryEnabled: true, captureDirectory };
    h.render(next); await h.settle(); h.find('TouchableOpacity', '查看设计决定与撤回记录')!.props.onPress(); await h.settle();
    const current = captureDirectory.mock.calls[0][2]; expect(current()).toBe(true);
    if (reason === 'capability') h.render({ ...next, directoryEnabled: false });
    else if (reason === 'owner') h.render({ ...next, ownerKey: 'new-owner' });
    else h.app.currentState = 'background';
    expect(current()).toBe(false); await h.settle(); h.unmount(); expect(directory.close).toHaveBeenCalled();
  });
  it('keeps existing unknown recovery when optional directory capture fails', async () => {
    const h = harness(), { props } = setup(), client = { assertCurrent: vi.fn(), close: vi.fn() };
    h.render({ ...props, enabled: false, decisionsEnabled: true, projectId: 'a'.repeat(32), captureDecisions: () => client,
      directoryEnabled: true, captureDirectory: () => { throw new Error('directory unavailable'); } }); await h.settle();
    h.find('TouchableOpacity', '查看设计决定与撤回记录')!.props.onPress(); await h.settle(); h.find('Modal')!.props.onShow(); await h.settle();
    const panel = h.find('TeamVisualDecisionPanel')!; expect(panel.props.client).toBe(client); expect(panel.props.directory).toBeUndefined();
    expect(client.close).not.toHaveBeenCalled(); h.unmount();
  });
  it('opens independent recovery only after native onShow, without a gallery or display request', async () => {
    const h = harness(), { props, session } = setup();
    const client = { assertCurrent: vi.fn(), close: vi.fn() };
    const captureDecisions = vi.fn((_scope: unknown, _project: string, _current: () => boolean) => client);
    h.render({ ...props, enabled: false, decisionsEnabled: true, projectId: 'a'.repeat(32), captureDecisions }); await h.settle();
    expect(h.find('TouchableOpacity', '查看团队设计稿')).toBeUndefined();
    h.find('TouchableOpacity', '查看设计决定与撤回记录')!.props.onPress(); await h.settle();
    expect(props.capture).not.toHaveBeenCalled(); expect(session.open).not.toHaveBeenCalled();
    expect(h.find('TeamVisualDecisionPanel')).toBeUndefined();
    const current = captureDecisions.mock.calls[0][2]; expect(current()).toBe(true);
    h.find('Modal')!.props.onShow(); await h.settle();
    const panel = h.find('TeamVisualDecisionPanel')!; expect(panel.props.mode).toBe('recovery');
    expect(panel.props.review).toBeUndefined(); expect(panel.props.assertSurfaceCurrent).not.toThrow();
    h.app.currentState = 'background'; h.events.get('change')!('background');
    expect(current()).toBe(false); expect(panel.props.assertSurfaceCurrent).toThrow();
    await h.settle(); expect(client.close).toHaveBeenCalledOnce(); h.unmount();
  });
  it.each([
    { decisionsEnabled: false, projectId: 'a'.repeat(32) },
    { decisionsEnabled: true, projectId: 'native-workspace-project' },
  ])('hides decision navigation without both exact capability and New API project hint: %j', async gate => {
    const h = harness(), { props } = setup(), captureDecisions = vi.fn();
    h.render({ ...props, ...gate, captureDecisions }); await h.settle();
    expect(h.find('TouchableOpacity', '查看设计决定与撤回记录')).toBeUndefined();
    expect(captureDecisions).not.toHaveBeenCalled(); h.unmount();
  });
  it.each([false, true])('requires the actual receipt and cannot reopen after receipt arrives with closed=%s', async closed => {
    const h = harness(), { props, session } = setup();
    const client = { assertCurrent: vi.fn(), close: vi.fn() };
    let finish!: (value: typeof fixture.receipt) => void;
    session.recordDisplayed.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
    h.render({ ...props, decisionsEnabled: true, projectId: 'a'.repeat(32), captureDecisions: () => client }); await h.settle();
    h.begin(); await h.settle(); h.select(); await h.settle();
    const modal = h.find('TeamVisualReviewModal')!;
    const surface = { complete: true, assertCurrent: vi.fn() };
    expect(modal.props.renderDecisions(surface).props.canApprove).toBe(false);
    modal.props.onDisplayed({}, surface.assertCurrent);
    if (closed) modal.props.onClose();
    finish(fixture.receipt); await h.settle();
    if (closed) {
      expect(h.find('TeamVisualReviewModal')).toBeUndefined(); expect(client.close).toHaveBeenCalledOnce();
      // The separate, journal-backed entry is still available after unknown/close.
      expect(h.find('TouchableOpacity', '查看设计决定与撤回记录')!.props.disabled).toBe(false);
    } else expect(h.find('TeamVisualReviewModal')!.props.renderDecisions(surface).props.canApprove).toBe(true);
    h.unmount();
  });
  it('sends no automatic directory request and makes no request for an unnegotiated/ordinary session', async () => {
    const h = harness(), { props, session } = setup(); h.render(props); await h.settle();
    expect(props.capture).not.toHaveBeenCalled(); expect(session.list).not.toHaveBeenCalled();
    h.render({ ...props, enabled: false }); await h.settle(); expect(h.find('TouchableOpacity')).toBeUndefined();
    expect(props.capture).not.toHaveBeenCalled(); h.unmount();
  });
  it('opens the real directory candidate object then wires the existing display surface', async () => {
    const h = harness(), { props, session } = setup(); h.render(props); await h.settle(); h.begin(); await h.settle();
    expect(session.list).toHaveBeenCalledWith(''); h.select(); await h.settle();
    expect(session.open).toHaveBeenCalledWith(fixture.list.candidates[0]);
    const modal = h.find('TeamVisualReviewModal')!; expect(modal).toBeDefined();
    expect(session.recordDisplayed).not.toHaveBeenCalled();
    await expect(modal.props.loadOriginal(fixture.open.images[0])).resolves.toBe('file:///mocked-original.png');
    const observation = {}, surfaceGuard = vi.fn(); modal.props.onDisplayed(observation, surfaceGuard);
    expect(session.recordDisplayed).toHaveBeenCalledWith(observation, surfaceGuard);
    modal.props.onClose(); await h.settle(); expect(session.close).toHaveBeenCalledOnce(); h.unmount();
  });
  it.each(['owner', 'enabled', 'blur', 'appstate'])('invalidates the captured workspace before effects for %s loss', async kind => {
    const h = harness(), { props, session } = setup(); h.render(props); await h.settle(); h.begin(); await h.settle();
    const current = props.capture.mock.calls[0][1] as () => boolean; expect(current()).toBe(true);
    if (kind === 'owner') h.render({ ...props, ownerKey: 'workspace-two' });
    else if (kind === 'enabled') h.render({ ...props, enabled: false });
    else if (kind === 'blur') h.blur();
    else h.app.currentState = 'background';
    expect(current()).toBe(false); await h.settle(); h.unmount();
    expect(session.close).toHaveBeenCalled();
  });
  it('does not reopen a directory from an async result after close', async () => {
    const h = harness(), { props, session } = setup(); let finish!: (value: typeof fixture.list) => void;
    session.list.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
    h.render(props); await h.settle(); h.begin(); await h.settle();
    h.find('TouchableOpacity', '关闭设计稿目录')!.props.onPress(); finish(fixture.list); await h.settle();
    expect(h.find('Modal')!.props.visible).toBe(false); expect(session.open).not.toHaveBeenCalled(); h.unmount();
  });
  it('shows an empty directory without inventing a candidate or opening a review', async () => {
    const h = harness(), { props, session } = setup(); session.list.mockResolvedValue({ ...fixture.list, candidates: [] });
    h.render(props); await h.settle(); h.begin(); await h.settle();
    const children = h.find('ScrollView')!.props.children.flat(Infinity);
    expect(children.some((node: any) => node?.props?.children?.includes('当前团队还没有可查看的设计稿。'))).toBe(true);
    expect(session.open).not.toHaveBeenCalled(); h.unmount();
  });
});

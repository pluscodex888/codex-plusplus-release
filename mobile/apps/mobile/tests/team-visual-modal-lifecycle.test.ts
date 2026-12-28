import { readFileSync } from 'node:fs';
import { randomUUID } from 'node:crypto';
import ts from 'typescript';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { TeamVisualPresentation } from '../lib/terminal-control/team-visual-presentation';
import reviewFixture from '../../../packages/protocol/tests/fixtures/team-visual-review.json';
import { createTeamVisualReviewSession, assertTeamVisualDecisionReview } from '../lib/terminal-control/team-visual-review-session';

// Original-byte verification has its own real transfer suite. This boundary
// supplies a local file or fails; review/open/provenance below remain real.
const originalLoad = vi.fn(async () => 'file:///verified-original-fixture.png');
vi.mock('../lib/terminal-control/team-visual-original-source', () => ({
  createTeamVisualOriginalSource: (access: any) => ({ assertCurrent: access.assertCurrent,
    load: async () => access.withAsset(async (_asset: unknown, check: () => void) => { check(); const uri = await originalLoad(); check(); return uri; }),
    dispose: async () => {},
  }),
}));

// Execute the actual TSX component with controlled hook scheduling. This is a
// lifecycle harness, NOT React Native rendering or proof of a physical screen.
// It can deliberately delay passive effects after a focus-changing render.
type Element = { type: string | ((props: any) => Element); key: unknown; props: any };
function harness(density = 3) {
  vi.useFakeTimers();
  const raf = new Map<number, () => void>(); let nextFrame = 0;
  vi.stubGlobal('requestAnimationFrame', (fn: () => void) => { raf.set(++nextFrame, fn); return nextFrame; });
  vi.stubGlobal('cancelAnimationFrame', (id: number) => raf.delete(id));
  const appState = { currentState: 'active', addEventListener: vi.fn(() => ({ remove: vi.fn() })) };
  type Hook = { value?: any; deps?: unknown[]; cleanup?: () => void };
  let hooks: Hook[] = [], cursor = 0, dirty = false, root: Element, key: unknown, props: any;
  const layout: Array<() => void> = [], passive: Array<() => void> = [];
  const effect = (queue: Array<() => void>, fn: () => (() => void) | void, deps: unknown[]) => {
    const index = cursor++, existing = hooks[index];
    if (existing && deps.every((value, i) => Object.is(value, existing.deps?.[i]))) return;
    const hook = existing ?? {}; hooks[index] = hook; hook.deps = deps;
    queue.push(() => { hook.cleanup?.(); hook.cleanup = fn() || undefined; });
  };
  const react = {
    createElement: (type: Element['type'], p: any, ...children: Element[]) => ({ type, key: p?.key, props: { ...p, children } }),
    useState: (initial: any) => {
      const index = cursor++;
      hooks[index] ??= { value: typeof initial === 'function' ? initial() : initial };
      return [hooks[index].value, (value: any) => {
        const next = typeof value === 'function' ? value(hooks[index].value) : value;
        if (!Object.is(next, hooks[index].value)) { hooks[index].value = next; dirty = true; }
      }];
    },
    useRef: (initial: any) => { const index = cursor++; hooks[index] ??= { value: { current: initial } }; return hooks[index].value; },
    useEffect: (fn: () => (() => void) | void, deps: unknown[]) => effect(passive, fn, deps),
    useLayoutEffect: (fn: () => (() => void) | void, deps: unknown[]) => effect(layout, fn, deps),
  };
  const source = readFileSync(new URL('../lib/components/TeamVisualReviewModal.tsx', import.meta.url), 'utf8');
  const emitted = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.React } }).outputText;
  const exports: Record<string, any> = {};
  new Function('require', 'exports', emitted)((id: string) => {
    if (id === 'react') return { ...react, default: react };
    if (id === 'react-native-safe-area-context') return { useSafeAreaInsets: () => ({ top: 0, bottom: 0 }) };
    if (id === 'react-native') return { AppState: appState, ActivityIndicator: 'ActivityIndicator', Image: 'Image', Modal: 'Modal', ScrollView: 'ScrollView',
      StyleSheet: { create: (value: unknown) => value }, Text: 'Text', TouchableOpacity: 'TouchableOpacity', View: 'View',
      PixelRatio: { get: () => density }, PanResponder: { create: (callbacks: unknown) => ({ panHandlers: callbacks }) } };
    throw new Error(`unexpected dependency: ${id}`);
  }, exports);
  const flush = (queue: Array<() => void>) => { const callbacks = queue.splice(0); for (const callback of callbacks) callback(); };
  const unmount = () => { for (const hook of hooks) hook?.cleanup?.(); hooks = []; layout.length = 0; passive.length = 0; };
  const render = (next = props, flushLayout = true) => {
    props = next; const wrapper = exports.TeamVisualReviewModal(props) as Element;
    if (wrapper.key !== key) { unmount(); key = wrapper.key; }
    cursor = 0; dirty = false; root = (wrapper.type as (p: any) => Element)(wrapper.props);
    if (flushLayout) flush(layout);
  };
  const find = (type: string, node = root): Element | undefined => {
    if (node?.type === type) return node;
    for (const child of node?.props?.children?.flat(Infinity) ?? []) {
      if (child && typeof child === 'object') { const found = find(type, child); if (found) return found; }
    }
    return undefined;
  };
  const findProp = (name: string, value: unknown, node = root): Element | undefined => {
    if (node?.props?.[name] === value) return node;
    for (const child of node?.props?.children?.flat(Infinity) ?? []) {
      if (child && typeof child === 'object') { const found = findProp(name, value, child); if (found) return found; }
    }
    return undefined;
  };
  const settle = async () => {
    for (let i = 0; i < 24; i++) { flush(layout); flush(passive); await Promise.resolve(); if (dirty) render(); }
  };
  const layoutViewport = (width = 390, height = 600) =>
    findProp('testID', 'team-visual-viewport')!.props.onLayout({ nativeEvent: { layout: { width, height } } });
  const decoded = (width = 300, height = 200, viewportWidth = 390, viewportHeight = 600) => {
    layoutViewport(viewportWidth, viewportHeight);
    const page = find('Image')!;
    expect(page).toBeDefined();
    page.props.onLoad({ nativeEvent: { source: { width, height } } });
    return [...raf.values()].at(-1)!;
  };
  return { render, settle, find, findProp, layoutViewport, decoded, appState, unmount, get key() { return key; },
    setDensity(value: number) { density = value; render(); },
    button: (label: string) => findProp('accessibilityLabel', label)!, viewport: () => findProp('testID', 'team-visual-viewport')!,
    paint: () => [...raf.values()].at(-1)!(), show: () => find('Modal')!.props.onShow() };
}
function presentation(id: string, widthPx = 300, heightPx = 200, count = 1, assertCurrent = () => {}) {
  return new TeamVisualPresentation({ presentationId: id, displayGeneration: 1, expiresAtMs: 9999999,
    images: Array.from({ length: count }, (_, i) => ({ imageId: i ? 'next-' + i : 'first', sha256: 'a'.repeat(64), widthPx, heightPx })) },
  { assertCurrent, now: () => 1000, eventId: randomUUID });
}
function props(p = presentation('first')) {
  return { presentation: p, focused: true, loadOriginal: vi.fn(async () => 'file:///original.png'), onDisplayed: vi.fn(), onClose: vi.fn() };
}
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

describe('actual mobile modal lifecycle code', () => {
  async function actualSession() {
    originalLoad.mockReset().mockResolvedValue('file:///verified-original-fixture.png');
    let owned = true, time = 1700000000000;
    const sent: string[] = [];
    const session = createTeamVisualReviewSession({ scope: reviewFixture.scope, deviceId: 'registered-device', ownerRevision: '2',
      now: () => time, eventId: randomUUID,
      assets: { downloadTicket: async () => { throw Error('sink boundary'); }, unprotectSecret: async () => { throw Error('sink boundary'); } },
      transport: { assertCurrent() { if (!owned) throw Error('OWNER_CHANGED'); }, close() { owned = false; },
        async send(action, _payload, check) { check?.(); sent.push(action);
          return JSON.stringify(action === 'team.visual_review.list' ? reviewFixture.list : action === 'team.visual_review.open' ? reviewFixture.open
            : action === 'team.visual_review.image_access' ? reviewFixture.imageAccess : action === 'team.visual_review.displayed' ? reviewFixture.receipt : reviewFixture.close); } },
    });
    const list = await session.list(), opened = await session.open(list.candidates[0]);
    return { session, opened, sent, revoke() { owned = false; }, expire() { time = reviewFixture.open.expiresAtMs; } };
  }
  it.each(['download', 'decode', 'dimensions'])('preserves the actual issued reject context after %s failure, without a receipt or revived paint', async reason => {
    const h = harness(), f = await actualSession();
    if (reason === 'download') originalLoad.mockRejectedValueOnce(new Error('DOWNLOAD_FAILED'));
    const renderDecisions = vi.fn((_surface: { complete: boolean; revision: number; assertCurrent(): void }) => null);
    const input = { ...props(f.opened.presentation), reviewContext: f.session, loadOriginal: f.session.loadOriginal, renderDecisions };
    h.render(input); await h.settle();
    expect(renderDecisions).not.toHaveBeenCalled(); h.show(); await h.settle();
    let previous: (() => void) | undefined;
    if (reason !== 'download') {
      previous = renderDecisions.mock.calls.at(-1)![0].assertCurrent;
      const image = h.find('Image')!;
      if (reason === 'decode') image.props.onError();
      else image.props.onLoad({ nativeEvent: { source: { width: 299, height: 200 } } });
      image.props.onLoad({ nativeEvent: { source: { width: 300, height: 200 } } }); // queued old success
      await h.settle(); expect(previous).not.toThrow(); // review ownership survives; observation/approve do not
    }
    const surface = renderDecisions.mock.calls.at(-1)![0];
    expect(surface.complete).toBe(false); expect(surface.revision).toBe(1);
    const reject = f.session.captureDecisionReview('reject', surface.assertCurrent);
    expect(() => assertTeamVisualDecisionReview(reject)).not.toThrow();
    expect(reject.gallery).toBe(f.opened.gallery); expect(reject.receipt).toBeUndefined();
    expect(() => f.session.captureDecisionReview('approve', surface.assertCurrent)).toThrow();
    expect(input.onDisplayed).not.toHaveBeenCalled(); expect(f.sent).not.toContain('team.visual_review.displayed');
    vi.advanceTimersByTime(500); await h.settle(); // presentation failure is not mistaken for expired review
    expect(surface.assertCurrent).not.toThrow(); h.show(); expect(surface.assertCurrent).not.toThrow();
    h.unmount(); expect(surface.assertCurrent).toThrow(); await f.session.close();
  });
  it('keeps failed originals unusable and the real reject context live through dynamic density changes', async () => {
    const h = harness(), f = await actualSession();
    const renderDecisions = vi.fn((_surface: { complete: boolean; revision: number; assertCurrent(): void }) => null);
    const input = { ...props(f.opened.presentation), reviewContext: f.session, loadOriginal: f.session.loadOriginal, renderDecisions };
    try {
      h.render(input); await h.settle(); h.show(); await h.settle();
      const oldImage = h.find('Image')!; oldImage.props.onError(); await h.settle();
      for (const density of [2, 4, 3]) {
        h.setDensity(density); await h.settle();
        oldImage.props.onLoad({ nativeEvent: { source: { width: 300, height: 200 } } });
        const surface = renderDecisions.mock.calls.at(-1)![0];
        expect(surface.revision).toBe(1); expect(surface.complete).toBe(false);
        expect(() => assertTeamVisualDecisionReview(f.session.captureDecisionReview('reject', surface.assertCurrent))).not.toThrow();
        expect(() => f.session.captureDecisionReview('approve', surface.assertCurrent)).toThrow();
        expect(h.find('Image')).toBeUndefined();
      }
      expect(originalLoad).toHaveBeenCalledOnce();
      expect(f.sent.filter(action => action === 'team.visual_review.image_access')).toHaveLength(1);
      expect(input.onDisplayed).not.toHaveBeenCalled();
    } finally { h.unmount(); await f.session.close(); }
  });
  it.each(['owner', 'expiry', 'close', 'focus', 'background', 'blur'])('revokes the post-failure reject surface permanently on %s', async reason => {
    const h = harness(), f = await actualSession();
    const renderDecisions = vi.fn((_surface: { complete: boolean; revision: number; assertCurrent(): void }) => null);
    const input = { ...props(f.opened.presentation), reviewContext: f.session, loadOriginal: f.session.loadOriginal, renderDecisions };
    h.render(input); await h.settle(); h.show(); await h.settle();
    h.find('Image')!.props.onError(); await h.settle();
    const surface = renderDecisions.mock.calls.at(-1)![0], reject = f.session.captureDecisionReview('reject', surface.assertCurrent);
    if (reason === 'owner') f.revoke();
    else if (reason === 'expiry') f.expire();
    else if (reason === 'close') h.find('Modal')!.props.onRequestClose();
    else if (reason === 'focus') h.render({ ...input, focused: false }, false);
    else if (reason === 'background') h.appState.currentState = 'background';
    else (h.appState.addEventListener.mock.calls as unknown as Array<[string, () => void]>).find(([name]) => name === 'blur')![1]();
    expect(() => assertTeamVisualDecisionReview(reject)).toThrow();
    h.appState.currentState = 'active'; h.render(input); h.show();
    expect(() => assertTeamVisualDecisionReview(reject)).toThrow(); h.unmount(); await f.session.close();
  });
  it.each(['close', 'error', 'focus'])('only exposes decision surface after native onShow and revokes its queued guard on %s', async reason => {
    const h = harness(), p = props(), renderDecisions = vi.fn((_surface: { complete: boolean; assertCurrent(): void }) => null);
    const input = { ...p, renderDecisions }; h.render(input); await h.settle();
    const slot = h.findProp('testID', 'team-visual-decision-slot')!.props.style;
    expect(slot).toMatchObject({ height: 280, maxHeight: '42%', flexShrink: 0 });
    expect(renderDecisions).not.toHaveBeenCalled();
    h.show(); await h.settle();
    expect(h.findProp('testID', 'team-visual-decision-slot')!.props.style).toBe(slot);
    const captured = renderDecisions.mock.calls.at(-1)![0];
    expect(captured.complete).toBe(false); expect(captured.assertCurrent).not.toThrow();
    if (reason === 'close') h.button('关闭团队设计稿').props.onPress();
    else if (reason === 'error') h.find('Image')!.props.onError();
    else h.render({ ...input, focused: false }, false);
    expect(captured.assertCurrent).toThrow();
    if (reason === 'close' || reason === 'error') {
      // A queued onShow cannot resurrect a closed or failed original modal.
      h.show(); expect(captured.assertCurrent).toThrow();
    }
    h.unmount();
  });
  it('blocks an already queued paint when focus renders false before passive effects', async () => {
    const h = harness(), p = props(); h.render(p); await h.settle(); h.show();
    const queued = h.decoded();
    h.render({ ...p, focused: false }, false); // hold ALL effects: stronger than passive-only delay
    queued();
    expect(p.onDisplayed).not.toHaveBeenCalled();
    expect(() => p.presentation.observation()).toThrow(); h.unmount();
  });
  it('rechecks current focus and AppState at the late receipt boundary', async () => {
    for (const reason of ['focus', 'appstate']) {
      const h = harness(), p = props(); h.render(p); await h.settle(); h.show(); h.decoded()();
      expect(p.onDisplayed).toHaveBeenCalledTimes(1);
      const check = p.onDisplayed.mock.calls[0][1] as () => void;
      if (reason === 'focus') h.render({ ...p, focused: false }, false);
      else h.appState.currentState = 'background'; // even before native change callback arrives
      expect(check).toThrow('前台'); h.unmount();
    }
  });
  it.each([false, true])('mounts a distinct native Modal for a new presentation after failed=%s', async failed => {
    const h = harness(), first = props(); h.render(first); await h.settle(); h.show();
    if (failed) { h.find('Image')!.props.onError(); await h.settle(); }
    else h.decoded()();
    const oldKey = h.key;
    const next = props(presentation('second')); h.render(next); await h.settle();
    expect(h.key).not.toBe(oldKey);
    expect(h.find('Image')).toBeDefined(); // old error is not inherited
    expect(() => first.presentation.observation()).toThrow();
    h.decoded(); expect(next.onDisplayed).not.toHaveBeenCalled();
    h.show(); h.decoded()();
    expect(next.onDisplayed).toHaveBeenCalledTimes(1); h.unmount();
  });
});

const touch = (...points: Array<[number, number, number?]>) => ({ nativeEvent: {
  touches: points.map(([locationX, locationY, identifier], index) => ({ locationX, locationY, identifier: identifier ?? index })),
} });
const originalLabel = '以100%原尺寸查看设计图', overviewLabel = '总览设计原图';
const zoomInLabel = '放大设计原图', zoomOutLabel = '缩小设计原图';
async function readyViewport(density = 3, count = 1, assertCurrent = () => {}) {
  const h = harness(density), p = props(presentation('zoom', 1200, 900, count, assertCurrent));
  h.render(p); await h.settle(); h.show(); h.decoded(1200, 900, 300, 400)(); await h.settle();
  return { h, p };
}

describe('actual mobile original-size zoom and pan', () => {
  it.each([1, 2, 3, 3.5])('uses source pixels / density %s at 100%% without fetching or reporting another image', async density => {
    const { h, p } = await readyViewport(density);
    expect(h.button(originalLabel).props.disabled).toBe(false);
    h.button(originalLabel).props.onPress(); await h.settle();
    const image = h.find('Image')!;
    expect(image.props.style.width * density).toBeCloseTo(1200);
    expect(image.props.style.height * density).toBeCloseTo(900);
    expect(image.props.style.transform).toEqual([{ scale: 1 }]);
    expect(image.props.source).toEqual({ uri: 'file:///original.png' });
    expect(p.loadOriginal).toHaveBeenCalledTimes(1); expect(p.onDisplayed).toHaveBeenCalledTimes(1);
    h.unmount();
  });

  it('requires decoded, laid-out overview and a later presentation frame before zoom or pan', async () => {
    const h = harness(), p = props(presentation('not-yet-painted', 1200, 900));
    h.render(p); await h.settle(); h.show();
    expect(h.viewport().props.onStartShouldSetPanResponder()).toBe(false);
    const paint = h.decoded(1200, 900, 300, 400); await h.settle();
    expect(h.button(originalLabel).props.disabled).toBe(true);
    h.button(originalLabel).props.onPress();
    expect(h.viewport().props.onMoveShouldSetPanResponder()).toBe(false);
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 0.75 }]);
    expect(p.onDisplayed).not.toHaveBeenCalled();
    paint(); await h.settle();
    expect(h.button(originalLabel).props.disabled).toBe(false); expect(p.onDisplayed).toHaveBeenCalledTimes(1);
    h.unmount();
  });

  it('bounds zoom and both pan axes, centers small dimensions and restores the complete overview', async () => {
    const { h, p } = await readyViewport();
    for (let i = 0; i < 12; i++) h.button(zoomInLabel).props.onPress(); await h.settle();
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 4 }]);
    const gestures = h.viewport().props;
    gestures.onPanResponderGrant(touch([150, 200])); gestures.onPanResponderMove(touch([10000, 10000])); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: 600, top: 450 });
    gestures.onPanResponderMove(touch([-10000, -10000])); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: -700, top: -350 });
    h.button(overviewLabel).props.onPress(); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: -50, top: 50, transform: [{ scale: 0.75 }] });
    for (let i = 0; i < 10; i++) h.button(zoomOutLabel).props.onPress(); await h.settle();
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 0.75 }]);
    gestures.onPanResponderGrant(touch([150, 200])); gestures.onPanResponderMove(touch([300, 400])); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: -50, top: 50 });
    expect(p.onDisplayed).toHaveBeenCalledTimes(1); h.unmount();
  });

  it('keeps the pinch focal point stable and reanchors when fingers change', async () => {
    const { h } = await readyViewport();
    h.button(originalLabel).props.onPress(); await h.settle();
    const gestures = h.viewport().props;
    gestures.onPanResponderGrant(touch([25, 100], [125, 100]));
    gestures.onPanResponderMove(touch([-25, 100], [175, 100])); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: 25, top: 150, transform: [{ scale: 2 }] });
    gestures.onPanResponderMove(touch([175, 100, 1])); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: 25, top: 150 });
    gestures.onPanResponderMove(touch([185, 90, 1])); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: 35, top: 140 });
    gestures.onPanResponderTerminate(); gestures.onPanResponderMove(touch([10000, 10000, 1])); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: 35, top: 140 }); h.unmount();
  });

  it('allows 100% for a small source even when contain overview enlarges it', async () => {
    const h = harness(3), p = props(); h.render(p); await h.settle(); h.show(); h.decoded()(); await h.settle();
    expect(h.find('Image')!.props.style.transform[0].scale).toBeCloseTo(3.9);
    h.button(originalLabel).props.onPress(); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ width: 100, transform: [{ scale: 1 }] });
    h.button(zoomOutLabel).props.onPress(); await h.settle();
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 1 }]);
    h.button(overviewLabel).props.onPress(); await h.settle();
    expect(h.find('Image')!.props.style.transform[0].scale).toBeCloseTo(3.9); h.unmount();
  });

  it('resets viewport geometry and gesture anchors and waits for a new frame after rotation', async () => {
    const { h, p } = await readyViewport(); const oldReceiptGuard = p.onDisplayed.mock.calls[0][1] as () => void;
    h.button(originalLabel).props.onPress(); await h.settle();
    h.viewport().props.onPanResponderGrant(touch([100, 100]));
    h.layoutViewport(200, 300); await h.settle();
    expect(h.find('Image')!.props.style).toMatchObject({ left: -100, top: 0, transform: [{ scale: 0.5 }] });
    expect(h.button(originalLabel).props.disabled).toBe(true); expect(oldReceiptGuard).toThrow();
    h.paint(); await h.settle();
    h.viewport().props.onPanResponderMove(touch([9999, 9999])); await h.settle();
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 0.5 }]); h.unmount();
  });

  it('resets zoom on page changes and ignores old image callbacks and a held gesture', async () => {
    const { h, p } = await readyViewport(3, 2), oldImage = h.find('Image')!;
    h.button(originalLabel).props.onPress(); await h.settle(); h.viewport().props.onPanResponderGrant(touch([100, 100]));
    h.button('下一张设计原图').props.onPress();
    // The old native callbacks may arrive before the new page's passive effect.
    oldImage.props.onLoad({ nativeEvent: { source: { width: 1, height: 1 } } });
    oldImage.props.onError();
    await h.settle();
    oldImage.props.onLoad({ nativeEvent: { source: { width: 1, height: 1 } } });
    expect(h.find('Image')!.props.accessibilityLabel).toBe('设计原图 next-1');
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 0.75 }]);
    expect(h.button(originalLabel).props.disabled).toBe(true); expect(p.onDisplayed).not.toHaveBeenCalled();
    h.decoded(1200, 900, 300, 400)(); await h.settle();
    h.viewport().props.onPanResponderMove(touch([9999, 9999])); await h.settle();
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 0.75 }]);
    expect(p.onDisplayed).toHaveBeenCalledTimes(1); expect(p.loadOriginal).toHaveBeenCalledTimes(2); h.unmount();
  });

  it.each(['route', 'focus', 'background'])('blocks zoom immediately when %s changes, before effects', async reason => {
    let current = true;
    const { h, p } = await readyViewport(3, 1, () => { if (!current) throw Error('route_changed'); });
    if (reason === 'route') current = false;
    if (reason === 'focus') h.render({ ...p, focused: false }, false);
    if (reason === 'background') h.appState.currentState = 'background';
    h.button(originalLabel).props.onPress();
    expect(() => p.presentation.observation()).toThrow();
    expect(h.viewport().props.onStartShouldSetPanResponder()).toBe(false);
    expect(p.onDisplayed).toHaveBeenCalledTimes(1); h.unmount();
  });

  it('does not propagate invalid touch coordinates or a zero viewport into the image transform', async () => {
    const { h } = await readyViewport();
    h.viewport().props.onPanResponderGrant(touch([100, 100]));
    h.viewport().props.onPanResponderMove(touch([NaN, Infinity])); await h.settle();
    expect(h.find('Image')!.props.style.transform).toEqual([{ scale: 0.75 }]);
    h.layoutViewport(0, 0); await h.settle();
    expect(h.button(originalLabel).props.disabled).toBe(true);
    expect(h.viewport().props.onStartShouldSetPanResponder()).toBe(false);
    expect(Object.values(h.find('Image')!.props.style).filter(v => typeof v === 'number').every(Number.isFinite)).toBe(true);
    h.unmount();
  });
});

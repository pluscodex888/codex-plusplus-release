import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { ActivityIndicator, AppState, Image, Modal, PanResponder, PixelRatio, ScrollView, StyleSheet, Text, TouchableOpacity, View,
  type GestureResponderEvent } from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';
import type {
  TeamVisualImagePresentation, TeamVisualOriginalImage, TeamVisualPresentation, TeamVisualPresentationObservation,
} from '../terminal-control/team-visual-presentation';
import type { TeamVisualReviewSession as ReviewContext } from '../terminal-control/team-visual-review-session';

/** Owned design review surface. Caller obtains the presentation and loader
 * from the dedicated Host review adapter; a normal asset preview cannot count
 * as a display. Decisions are supplied only by the separately negotiated UI
 * coordinator; this surface owns no transport or signing API. */
type ReviewProps = {
  presentation: TeamVisualPresentation;
  focused: boolean;
  /** Return a verified immutable local original, never a thumbnail/remote URL.
   * The adapter must check bytes, digest, dimensions and the pinned route. */
  loadOriginal(image: TeamVisualOriginalImage): Promise<string>;
  onDisplayed(observation: TeamVisualPresentationObservation, assertCurrent: () => void): void;
  onClose(): void;
  /** Only the owning session may preserve a valid issued challenge after an
   * original fails. A plain presentation alone retains its old fail-closed UI. */
  reviewContext?: Pick<ReviewContext, 'assertCurrent' | 'invalidateOriginal'>;
  renderDecisions?(surface: { complete: boolean; revision: number; assertCurrent(): void }): React.ReactNode;
};
const presentationKeys = new WeakMap<TeamVisualPresentation, number>();
let nextPresentationKey = 0;

export function TeamVisualReviewModal(props: ReviewProps) {
  let key = presentationKeys.get(props.presentation);
  if (key === undefined) { key = ++nextPresentationKey; presentationKeys.set(props.presentation, key); }
  // A new Host presentation gets a new Modal/onShow and fresh hooks. It cannot
  // inherit a failed page or an earlier native visibility event.
  return <TeamVisualReviewSession key={key} {...props} />;
}

function TeamVisualReviewSession({ presentation, focused, loadOriginal, onDisplayed, onClose, renderDecisions, reviewContext }: ReviewProps) {
  const insets = useSafeAreaInsets();
  const [index, setIndex] = useState(0);
  const [page, setPage] = useState<{ uri: string; lease: TeamVisualImagePresentation; image: TeamVisualOriginalImage } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [complete, setComplete] = useState(false);
  const [shown, setShown] = useState(false);
  const [pageReady, setPageReady] = useState(false);
  const [viewport, setViewport] = useState({ width: 0, height: 0 });
  const [view, setView] = useState({ zoom: 1, x: 0, y: 0 });
  const viewRef = useRef(view), viewportRef = useRef(viewport), readyRef = useRef(false);
  const gesture = useRef<{ ids: string; x: number; y: number; distance: number; view: typeof view } | null>(null);
  const frame = useRef<number | null>(null);
  const surface = useRef({ mounted: false, focused, shown: false, failed: false, originalFailed: false });
  surface.current.focused = focused;
  const leaseRef = useRef<TeamVisualImagePresentation | null>(null);
  const lastReport = useRef<TeamVisualPresentationObservation | null>(null);
  const image = presentation.images[Math.min(index, presentation.images.length - 1)];
  // RN layout units are dp. At 100%, one source pixel occupies one physical
  // screen pixel, independently of font scale or a contain preview's size.
  const density = PixelRatio.get();
  const pixelRatio = Number.isFinite(density) && density > 0 ? density : 1;
  const originalWidth = image.widthPx / pixelRatio, originalHeight = image.heightPx / pixelRatio;
  const fitZoom = (box = viewportRef.current) => Math.min(box.width / originalWidth, box.height / originalHeight);
  const ready = (value: boolean) => { readyRef.current = value; setPageReady(value); };
  const updateView = (next: typeof view) => { viewRef.current = next; setView(next); };
  const bounded = (zoom: number, x: number, y: number) => {
    const box = viewportRef.current, fit = fitZoom();
    const scale = Math.max(Math.min(fit, 1), Math.min(Math.max(fit, 4), zoom));
    const maxX = Math.max(0, (originalWidth * scale - box.width) / 2);
    const maxY = Math.max(0, (originalHeight * scale - box.height) / 2);
    return { zoom: scale, x: Math.max(-maxX, Math.min(maxX, x)), y: Math.max(-maxY, Math.min(maxY, y)) };
  };
  const cancelPaint = () => { if (frame.current !== null) cancelAnimationFrame(frame.current); frame.current = null; };
  const fail = (cause: unknown) => {
    surface.current.failed = true;
    cancelPaint(); gesture.current = null; ready(false); presentation.close(); setComplete(false);
    setError(cause instanceof Error ? cause.message : '设计稿展示已失效，请关闭后重新打开');
  };
  const close = () => { surface.current.failed = true; cancelPaint(); gesture.current = null; ready(false); presentation.close(); onClose(); };
  const assertReviewSurface = (requireShown = true) => {
    const current = surface.current;
    if (!current.mounted || current.failed || !current.focused || requireShown && !current.shown || AppState.currentState !== 'active') {
      current.failed = true;
      presentation.close(); throw new Error('设计稿不在当前前台，请重新打开');
    }
    reviewContext?.assertCurrent();
  };
  const assertSurface = () => {
    assertReviewSurface();
    if (surface.current.originalFailed) throw new Error('原图已失效，请重新打开后查看');
  };
  const failOriginal = (cause: unknown) => {
    if (!reviewContext) { fail(cause); return; }
    try {
      // Download may fail before onShow. Preserve only a still-owned review;
      // decisions remain hidden until the actual native modal is shown.
      assertReviewSurface(false); reviewContext.invalidateOriginal(image);
      surface.current.originalFailed = true;
      cancelPaint(); gesture.current = null; leaseRef.current = null;
      ready(false); setPage(null); setComplete(false);
      setError('原图加载失败，无法采用此设计。你仍可明确退回修改。');
    } catch (error) { fail(error); }
  };
  const paint = (lease: TeamVisualImagePresentation) => {
    try {
      if (!surface.current.shown || leaseRef.current !== lease) return;
      assertSurface();
      const commit = lease.preparePaint();
      if (!commit) return;
      cancelPaint();
      frame.current = requestAnimationFrame(() => {
        frame.current = null;
        try {
          assertSurface();
          if (leaseRef.current !== lease) return;
          if (!commit()) return;
          ready(true);
          const observed = presentation.observation();
          setComplete(Boolean(observed));
          if (observed && (!lastReport.current || observed.images.some((entry, i) => entry !== lastReport.current?.images[i]))) {
            lastReport.current = observed;
            onDisplayed(observed, () => { assertSurface(); presentation.assertObservationCurrent(observed); });
          }
        } catch (cause) { fail(cause); }
      });
    } catch (cause) { fail(cause); }
  };

  const canInteract = () => {
    if (!readyRef.current || !page || page.image !== image || page.lease !== leaseRef.current
      || viewportRef.current.width <= 0 || viewportRef.current.height <= 0) return false;
    try { assertSurface(); presentation.observation(); return true; }
    catch (cause) { fail(cause); return false; }
  };
  const zoomTo = (zoom: number) => {
    if (!canInteract() || !Number.isFinite(zoom)) return;
    gesture.current = null;
    const previous = viewRef.current;
    const next = bounded(zoom, 0, 0), ratio = next.zoom / previous.zoom;
    updateView(bounded(next.zoom, previous.x * ratio, previous.y * ratio));
  };
  const resetOverview = () => {
    if (!canInteract()) return;
    gesture.current = null; updateView({ zoom: fitZoom(), x: 0, y: 0 });
  };
  const point = (event: GestureResponderEvent) => {
    const touches = event.nativeEvent.touches;
    if (touches.length < 1 || touches.length > 2) return null;
    if (touches.some(t => !Number.isFinite(t.locationX) || !Number.isFinite(t.locationY))) return null;
    const first = touches[0], second = touches[1];
    return { ids: touches.map(t => String(t.identifier)).sort().join(','),
      x: second ? (first.locationX + second.locationX) / 2 : first.locationX,
      y: second ? (first.locationY + second.locationY) / 2 : first.locationY,
      distance: second ? Math.hypot(first.locationX - second.locationX, first.locationY - second.locationY) : 0 };
  };
  const move = (event: GestureResponderEvent, start = false) => {
    if (!canInteract()) { gesture.current = null; return; }
    const next = point(event);
    if (!next) { gesture.current = null; return; }
    const previous = gesture.current;
    // Adding/removing a finger establishes a new anchor, without a jump.
    if (start || !previous || previous.ids !== next.ids) { gesture.current = { ...next, view: viewRef.current }; return; }
    const box = viewportRef.current;
    const zoom = previous.distance > 0 && next.distance > 0
      ? bounded(previous.view.zoom * next.distance / previous.distance, 0, 0).zoom : previous.view.zoom;
    const ratio = zoom / previous.view.zoom;
    updateView(bounded(zoom,
      next.x - box.width / 2 - (previous.x - box.width / 2 - previous.view.x) * ratio,
      next.y - box.height / 2 - (previous.y - box.height / 2 - previous.view.y) * ratio));
  };
  const gestureCallbacks = useRef({ canInteract, move });
  gestureCallbacks.current = { canInteract, move };
  const responder = useRef<ReturnType<typeof PanResponder.create> | null>(null);
  responder.current ??= PanResponder.create({
    onStartShouldSetPanResponder: () => gestureCallbacks.current.canInteract(),
    onMoveShouldSetPanResponder: () => gestureCallbacks.current.canInteract(),
    onPanResponderGrant: event => gestureCallbacks.current.move(event, true),
    onPanResponderMove: event => gestureCallbacks.current.move(event),
    onPanResponderRelease: () => { gesture.current = null; },
    onPanResponderTerminate: () => { gesture.current = null; },
    onPanResponderTerminationRequest: () => true,
  });
  const layoutViewport = (width: number, height: number) => {
    const box = { width: Number.isFinite(width) && width > 0 ? width : 0, height: Number.isFinite(height) && height > 0 ? height : 0 };
    if (box.width === viewportRef.current.width && box.height === viewportRef.current.height) return;
    cancelPaint(); gesture.current = null; ready(false); setComplete(false);
    viewportRef.current = box; setViewport(box);
    updateView({ zoom: box.width && box.height ? fitZoom(box) : 1, x: 0, y: 0 });
    try {
      const lease = leaseRef.current;
      if (lease) { lease.layout(box.width, box.height); paint(lease); }
    } catch (cause) { fail(cause); }
  };
  const selectPage = (next: number) => {
    try { assertSurface(); presentation.observation(); } catch (cause) { fail(cause); return; }
    cancelPaint(); gesture.current = null; ready(false); leaseRef.current = null;
    setIndex(Math.max(0, Math.min(presentation.images.length - 1, next)));
  };

  useLayoutEffect(() => {
    surface.current.mounted = true;
    if (!focused || AppState.currentState !== 'active') fail(new Error('设计稿不在前台，请重新打开'));
    const subscription = AppState.addEventListener('change', state => {
      if (state !== 'active') fail(new Error('设计稿已离开前台，请重新打开'));
    });
    // Android can lose focus with AppState still active (e.g. notification shade).
    const blur = AppState.addEventListener('blur', () => fail(new Error('设计稿失去焦点，请重新打开')));
    const watch = setInterval(() => {
      try {
        if (surface.current.originalFailed) assertReviewSurface(false);
        else presentation.observation();
      }
      catch (cause) { clearInterval(watch); fail(cause); }
    }, 250);
    return () => { subscription.remove(); blur.remove(); clearInterval(watch); };
  }, [presentation, focused]);

  useEffect(() => {
    let live = true;
    cancelPaint(); gesture.current = null; ready(false); setPage(null); setComplete(false);
    updateView({ zoom: viewportRef.current.width && viewportRef.current.height ? fitZoom() : 1, x: 0, y: 0 });
    if (surface.current.originalFailed) return; // Never reload/revive failed bytes on a density change.
    let lease: TeamVisualImagePresentation;
    try {
      lease = presentation.select(image.imageId); leaseRef.current = lease;
      lease.layout(viewportRef.current.width, viewportRef.current.height);
    }
    catch (cause) { fail(cause); return; }
    void loadOriginal(image).then(uri => {
      if (!live) return;
      // Loader owns the exact pinned file. Do not let a URI fetch turn this
      // surface into a general Web/image viewer or issue external requests.
      if (!uri.startsWith('file:///') || uri.includes('?') || uri.includes('#')) throw new Error('原图本地资源无效');
      presentation.observation(); // route/expiry fence after async file loading
      setPage({ uri, lease, image });
    }).catch(cause => { if (live) failOriginal(cause); });
    return () => { live = false; cancelPaint(); leaseRef.current = null; };
  }, [presentation, image, loadOriginal, pixelRatio]);

  useLayoutEffect(() => () => {
    surface.current.mounted = false; surface.current.shown = false;
    cancelPaint(); presentation.close();
  }, [presentation]);

  return <Modal visible transparent={false} animationType="none" onRequestClose={close}
    onShow={() => {
      surface.current.shown = true;
      try {
        assertReviewSurface(); setShown(true);
        if (!surface.current.originalFailed) {
          presentation.setVisible(focused && AppState.currentState === 'active');
          if (leaseRef.current) paint(leaseRef.current);
        }
      } catch (cause) { fail(cause); }
    }}>
    <View style={[styles.screen, { paddingTop: Math.max(insets.top, 16), paddingBottom: Math.max(insets.bottom, 16) }]}>
      <View style={styles.bar}>
        <Text style={styles.title}>团队设计稿 · {index + 1}/{presentation.images.length}</Text>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="关闭团队设计稿" onPress={close} style={styles.button}><Text style={styles.text}>关闭</Text></TouchableOpacity>
      </View>
      <View testID="team-visual-viewport" style={styles.imageBox} {...responder.current.panHandlers}
        onLayout={event => layoutViewport(event.nativeEvent.layout.width, event.nativeEvent.layout.height)}>
        {error ? <Text accessibilityRole="alert" style={styles.error}>{error}</Text> : page && page.image === image ? <View pointerEvents="none" style={styles.imageLayer}><Image
          key={`${page.image.imageId}:${page.uri}`} source={{ uri: page.uri }} resizeMode="contain"
          style={{ position: 'absolute', width: originalWidth, height: originalHeight,
            left: (viewport.width - originalWidth) / 2 + view.x, top: (viewport.height - originalHeight) / 2 + view.y,
            transform: [{ scale: view.zoom }] }}
          accessibilityLabel={`设计原图 ${page.image.imageId}`}
          onLoad={event => {
            if (leaseRef.current !== page.lease) return;
            try { page.lease.loaded(event.nativeEvent.source.width, event.nativeEvent.source.height); paint(page.lease); }
            catch (cause) { failOriginal(cause); }
          }}
          onError={() => {
            if (leaseRef.current !== page.lease) return;
            try { page.lease.failed(); } catch (cause) { failOriginal(cause); }
          }}
        /></View> : <ActivityIndicator color="#fff" />}
      </View>
      <Text style={styles.caption}>{image.imageId} · {image.widthPx} × {image.heightPx}</Text>
      <View style={styles.zoomBar}>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="缩小设计原图" disabled={!pageReady || Boolean(error)} style={styles.button}
          onPress={() => zoomTo(viewRef.current.zoom / 1.5)}><Text style={styles.text}>−</Text></TouchableOpacity>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="总览设计原图" disabled={!pageReady || Boolean(error)} style={styles.button}
          onPress={resetOverview}><Text style={styles.text}>总览</Text></TouchableOpacity>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="以100%原尺寸查看设计图" disabled={!pageReady || Boolean(error)} style={styles.button}
          onPress={() => zoomTo(1)}><Text style={styles.text}>100%</Text></TouchableOpacity>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="放大设计原图" disabled={!pageReady || Boolean(error)} style={styles.button}
          onPress={() => zoomTo(viewRef.current.zoom * 1.5)}><Text style={styles.text}>＋</Text></TouchableOpacity>
      </View>
      <Text style={styles.caption}>{Math.round(view.zoom * 100)}% · 双指缩放，拖动查看细节</Text>
      <Text style={styles.caption}>{complete ? renderDecisions ? '已展示全部原图；设计决定见下方' : '已展示全部原图；尚未批准设计' : '请逐张查看设计原图'}</Text>
      <View style={styles.navigation}>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="上一张设计原图" disabled={Boolean(error) || index === 0} style={styles.button}
          onPress={() => selectPage(index - 1)}><Text style={styles.text}>上一张</Text></TouchableOpacity>
        <TouchableOpacity accessibilityRole="button" accessibilityLabel="下一张设计原图" disabled={Boolean(error) || index === presentation.images.length - 1} style={styles.button}
          onPress={() => selectPage(index + 1)}><Text style={styles.text}>下一张</Text></TouchableOpacity>
      </View>
      {renderDecisions ? <View style={styles.decisionSlot} testID="team-visual-decision-slot">
        <ScrollView nestedScrollEnabled>{shown && !surface.current.failed && (!error || surface.current.originalFailed) ? (() => {
          const revision = surface.current.originalFailed ? 1 : 0;
          return renderDecisions({ complete: complete && revision === 0, revision, assertCurrent: () => {
            assertReviewSurface();
          } });
        })() : null}</ScrollView>
      </View> : null}
    </View>
  </Modal>;
}

const styles = StyleSheet.create({
  // Reserve a stable region from the first render: expanding the confirmation
  // cannot resize the image viewport and invalidate its actual paint receipt.
  decisionSlot: { height: 280, maxHeight: '42%', flexShrink: 0 },
  screen: { flex: 1, backgroundColor: '#14161b', paddingTop: 36, paddingBottom: 28 },
  bar: { flexDirection: 'row', alignItems: 'center', paddingHorizontal: 16, gap: 8 },
  title: { flex: 1, color: '#fff', fontSize: 17, fontWeight: '600' },
  text: { color: '#fff', fontSize: 16 },
  imageBox: { flex: 1, minHeight: 1, overflow: 'hidden', alignItems: 'center', justifyContent: 'center', marginVertical: 12 },
  imageLayer: { position: 'absolute', top: 0, bottom: 0, left: 0, right: 0 },
  zoomBar: { flexDirection: 'row', justifyContent: 'center', flexWrap: 'wrap' },
  caption: { color: '#c2c8d2', textAlign: 'center', margin: 4 },
  error: { color: '#ffc5c5', fontSize: 16, padding: 24 },
  navigation: { flexDirection: 'row', justifyContent: 'space-around', marginTop: 12 },
  button: { minHeight: 48, minWidth: 64, paddingHorizontal: 12, justifyContent: 'center', alignItems: 'center' },
});

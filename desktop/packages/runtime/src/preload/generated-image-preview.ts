import { ipcRenderer } from "electron";
import { findQuotaPacketAcceptedConversationTail } from "./quota-red-packet-card";
import {
  beginGeneratedImagePreviewDeliveryV1,
  finishGeneratedImagePreviewDeliveryV1,
  GENERATED_IMAGE_PREVIEW_ANCHOR_RETRY_ELAPSED_MS,
  generatedImageLastUserPromptFallbackEligibleV1,
  generatedImagePreviewMayUseTailFallbackV1,
  generatedImageLiveRouteActionV1,
  generatedImageThreadReconciliationActionV1,
  selectGeneratedImageConversationCandidateV1,
  selectGeneratedImagePersistedRouteV1,
  type GeneratedImageConversationTailFactsV1,
} from "./generated-image-preview-policy";

const READY_CHANNEL = "codexpp:generated-image-ready-v1";
const READ_CHANNEL = "codexpp:read-generated-image-preview-v1";
const RECONCILE_CHANNEL = "codexpp:reconcile-generated-image-previews-v1";
const CATALOG_CHANNEL = "codexpp:generated-image-preview-catalog-v1";
const VISIBLE_THREAD_CHANNEL = "codexpp:generated-image-visible-thread-v1";
const CAPTURE_CHANNEL = "codexpp:capture-visible-generated-image-v1";
const PREVIEW_ATTR = "data-codexpp-generated-image-preview";
const deliveryState = {
  active: new Set<string>(),
  handled: new Set<string>(),
};
let started = false;
let reconciliationGeneration = 0;
let visibleThreadId: string | null = null;
let lastReconciliationRequestedAt = 0;
let reconciliationRequestGeneration: number | null = null;
const threadsWithPersistedImages = new Set<string>();
const persistedPayloadsByThread = new Map<string, readonly GeneratedImageReadyV1[]>();
const nextPageOffsetByThread = new Map<string, number>();
const hasMorePagesByThread = new Map<string, boolean>();
const pageRequestThreads = new Set<string>();
const liveTailFallbackSha = new Set<string>();
const nativeImageCaptureInFlight = new WeakSet<HTMLImageElement>();
const nativeImageCaptureDone = new WeakSet<HTMLImageElement>();

interface GeneratedImageReadyV1 {
  schema: "codexpp-generated-image-ready-v1";
  assetName: string;
  sha256: string;
  mediaType: string;
  threadId?: string;
  turnId?: string;
  assistantMessageId?: string;
  assistantText?: string;
  userText?: string;
}

interface GeneratedImageCatalogEntryV1 {
  schema: "codexpp-generated-image-preview-catalog-entry-v1";
  threadId: string;
  payloads: readonly GeneratedImageReadyV1[];
}

interface GeneratedImagePageV1 {
  schema: "codexpp-generated-image-preview-page-v1";
  payloads: readonly GeneratedImageReadyV1[];
  nextOffset: number;
  hasMore: boolean;
}

export function startGeneratedImagePreviewBridge(): void {
  if (started) return;
  started = true;
  ipcRenderer.on(READY_CHANNEL, (_event, raw: unknown) => {
    const payload = parseReadyPayload(raw);
    if (payload) {
      if (payload.threadId) cachePersistedPayloads(payload.threadId, [payload]);
      const currentThreadId = visibleThreadId ?? currentConversationThreadId();
      const userTextVisible = Boolean(
        payload.userText && findVisibleConversationText(payload.userText),
      );
      const assistantTextVisible = Boolean(
        payload.assistantText && findVisibleConversationText(payload.assistantText),
      );
      const persistedTurnIdentity = Boolean(
        payload.turnId || payload.assistantMessageId || payload.assistantText,
      );
      const routeAction = generatedImageLiveRouteActionV1({
        payloadThreadId: payload.threadId,
        visibleThreadId: currentThreadId,
        userTextVisible,
        assistantTextVisible,
        persistedTurnIdentity,
      });
      if (routeAction === "ignore") {
        previewDiagnostic("live-route-mismatch", {
          payloadThreadId: payload.threadId ?? null,
          visibleThreadId: currentThreadId,
          userTextVisible,
          assistantTextVisible,
          persistedTurnIdentity,
          sha256: payload.sha256.slice(0, 12),
        });
        return;
      }
      if (routeAction === "rebind" && payload.threadId) {
        previewDiagnostic("live-route-rebound", {
          payloadThreadId: payload.threadId,
          staleVisibleThreadId: currentThreadId,
          userTextVisible,
          assistantTextVisible,
          sha256: payload.sha256.slice(0, 12),
        });
        beginThreadReconciliation(payload.threadId, true);
      }
      if (userTextVisible) {
        liveTailFallbackSha.add(payload.sha256);
        setTimeout(() => liveTailFallbackSha.delete(payload.sha256), 30_000);
      }
      enqueuePayload(payload);
    }
  });
  ipcRenderer.on(VISIBLE_THREAD_CHANNEL, (_event, raw: unknown) => {
    const threadId = parseVisibleThreadId(raw);
    if (threadId) {
      previewDiagnostic("visible-thread", { threadId });
      beginThreadReconciliation(threadId, threadId !== visibleThreadId);
    }
  });
  startPersistedImageReconciliation();
  startGeneratedImageHistoryPagination();
  loadPersistedImageCatalog();
}

function loadPersistedImageCatalog(): void {
  void ipcRenderer.invoke(CATALOG_CHANNEL).then((raw: unknown) => {
    if (!Array.isArray(raw)) return;
    let payloadCount = 0;
    for (const value of raw) {
      const entry = parseCatalogEntry(value);
      if (!entry) continue;
      cachePersistedPayloads(entry.threadId, entry.payloads);
      payloadCount += entry.payloads.length;
    }
    previewDiagnostic("catalog-ready", {
      threadCount: persistedPayloadsByThread.size,
      payloadCount,
    });
    const cachedRoute = detectVisibleCachedImageThread();
    if (cachedRoute && cachedRoute.threadId !== visibleThreadId) {
      remountCachedThread(cachedRoute.threadId, cachedRoute.payloads);
    }
  }).catch((error: unknown) => {
    previewDiagnostic("catalog-error", {
      message: error instanceof Error ? error.message : String(error),
    });
  });
}

function enqueuePayload(
  payload: GeneratedImageReadyV1,
  expectedGeneration = reconciliationGeneration,
): void {
  if (!beginGeneratedImagePreviewDeliveryV1(deliveryState, payload.sha256)) return;
  void resolveAndMount(payload, expectedGeneration);
}

function currentConversationThreadId(): string | null {
  const tail = findQuotaPacketAcceptedConversationTail(document);
  const context = tail?.closest<HTMLElement>("[data-thread-id], [data-conversation-id]")
    ?? document.querySelector<HTMLElement>("[data-thread-id], [data-conversation-id]");
  const value = context?.getAttribute("data-thread-id")
    ?? context?.getAttribute("data-conversation-id");
  return value && /^[A-Za-z0-9_-]{1,128}$/.test(value) ? value : null;
}

function startPersistedImageReconciliation(): void {
  let lastThreadId: string | null = null;
  let scheduled = false;
  const reconcile = (): void => {
    scheduled = false;
    captureVisibleNativeConversationImages();
    const cachedRoute = detectVisibleCachedImageThread();
    if (cachedRoute && cachedRoute.threadId !== visibleThreadId) {
      lastThreadId = cachedRoute.threadId;
      remountCachedThread(cachedRoute.threadId, cachedRoute.payloads);
      return;
    }
    if (
      cachedRoute
      && cachedRoute.threadId === visibleThreadId
      && !document.querySelector(`[${PREVIEW_ATTR}]`)
      && !currentConversationHasNativeImage()
      && deliveryState.active.size === 0
    ) {
      // Official 803 can restore a route from its renderer cache without
      // emitting another thread/read request. In that case the main-process
      // visible-thread authority may still name the route we just left. The
      // catalog entry plus the exact visible user/assistant text pair is the
      // local replay authority: remount it directly instead of asking the
      // stale thread/read authority, which would reject the request and leave
      // the already persisted images hidden on every later revisit.
      lastThreadId = cachedRoute.threadId;
      remountCachedThread(cachedRoute.threadId, cachedRoute.payloads);
      return;
    }
    // The 803 renderer does not expose a stable data-thread-id on every
    // restored route. The main process derives the exact identity from the
    // official thread/resume request, so prefer that authority and retain DOM
    // discovery only for older layouts.
    const threadId = visibleThreadId ?? currentConversationThreadId();
    if (!threadId) return;
    restoreVisiblePersistedImageMarkers(threadId);
    if (threadId !== lastThreadId) {
      lastThreadId = threadId;
      beginThreadReconciliation(threadId);
      return;
    }
    const previewConnected = Boolean(document.querySelector(`[${PREVIEW_ATTR}]`));
    if (
      !previewConnected
      && threadsWithPersistedImages.has(threadId)
      && !currentConversationHasNativeImage()
      && reconciliationRequestGeneration === null
      && deliveryState.active.size === 0
      && Date.now() - lastReconciliationRequestedAt >= 750
    ) {
      beginThreadReconciliation(threadId);
    }
  };
  const schedule = (): void => {
    if (scheduled) return;
    scheduled = true;
    setTimeout(reconcile, 1_000);
  };
  schedule();
  const observer = new MutationObserver(schedule);
  observer.observe(document.documentElement, {
    childList: true,
    subtree: true,
    attributes: true,
    attributeFilter: [
      "data-thread-id",
      "data-conversation-id",
      "data-message-author-role",
      "data-message-role",
      "data-local-conversation-final-assistant",
    ],
  });
}

function captureVisibleNativeConversationImages(): void {
  const threadId = visibleThreadId ?? currentConversationThreadId();
  if (!threadId) return;
  const conversation = document.querySelector<HTMLElement>(
    '[data-thread-find-target="conversation"]',
  ) ?? document.querySelector<HTMLElement>("main");
  if (!conversation) return;
  for (const image of Array.from(
    conversation.querySelectorAll<HTMLImageElement>(`img:not([${PREVIEW_ATTR}])`),
  )) {
    if (
      nativeImageCaptureInFlight.has(image)
      || nativeImageCaptureDone.has(image)
      || image.closest("nav,aside,header,form,dialog,[role='dialog'],[aria-hidden='true'],[data-codex-composer],[contenteditable='true'],[role='textbox']")
    ) continue;
    const rect = image.getBoundingClientRect();
    if (
      Math.max(image.naturalWidth, rect.width) < 128
      || Math.max(image.naturalHeight, rect.height) < 128
    ) continue;
    const source = image.currentSrc || image.src;
    if (!source || source.startsWith("file:") || source.startsWith("javascript:")) continue;
    nativeImageCaptureInFlight.add(image);
    void captureNativeConversationImage(image, source, threadId).finally(() => {
      nativeImageCaptureInFlight.delete(image);
    });
  }
}

async function captureNativeConversationImage(
  image: HTMLImageElement,
  source: string,
  threadId: string,
): Promise<void> {
  try {
    const localAppSource = source.startsWith("app://fs/@fs/") ? source : null;
    const dataUrl = localAppSource
      ? null
      : source.startsWith("data:image/")
        ? source
        : await imageSourceDataUrl(source);
    if (!localAppSource && (!dataUrl || dataUrl.length > 20 * 1024 * 1024 * 2)) return;
    const identity = image.closest<HTMLElement>(
      "[data-message-id],[data-turn-id],[data-message-author-role],[data-message-role],[data-local-conversation-final-assistant='true']",
    );
    const role = identity?.getAttribute("data-message-author-role")
      ?? identity?.getAttribute("data-message-role");
    if (role?.toLowerCase() === "user") return;
    const assistantText = identity?.textContent?.replace(/\s+/gu, " ").trim();
    const result = await ipcRenderer.invoke(CAPTURE_CHANNEL, {
      schema: "codexpp-visible-generated-image-capture-v1",
      threadId,
      turnId: identity?.getAttribute("data-turn-id") ?? undefined,
      assistantMessageId: identity?.getAttribute("data-message-id") ?? undefined,
      ...(assistantText && assistantText.length <= 2_000 ? { assistantText } : {}),
      ...(localAppSource ? { sourceUrl: localAppSource } : { dataUrl }),
    }) as { accepted?: unknown; sha256?: unknown } | null;
    if (result?.accepted === true) {
      nativeImageCaptureDone.add(image);
      previewDiagnostic("native-capture", {
        threadId,
        sha256: typeof result.sha256 === "string" ? result.sha256.slice(0, 12) : null,
      });
    }
  } catch (error) {
    previewDiagnostic("native-capture-retryable", {
      threadId,
      message: error instanceof Error ? error.message : String(error),
    });
  }
}

async function imageSourceDataUrl(source: string): Promise<string | null> {
  const response = await fetch(source, { credentials: "include", cache: "force-cache" });
  if (!response.ok) return null;
  const blob = await response.blob();
  if (
    !/^image\/(?:png|jpeg|gif|webp)$/i.test(blob.type)
    || blob.size < 1
    || blob.size > 20 * 1024 * 1024
  ) return null;
  return await new Promise<string | null>((resolve) => {
    const reader = new FileReader();
    reader.onerror = () => resolve(null);
    reader.onload = () => resolve(typeof reader.result === "string" ? reader.result : null);
    reader.readAsDataURL(blob);
  });
}

function restoreVisiblePersistedImageMarkers(threadId: string): void {
  const payloads = persistedPayloadsByThread.get(threadId) ?? [];
  for (const payload of payloads) {
    const completion = findPersistedAssistantImageCompletion(payload);
    if (!completion) continue;
    const existing = document.querySelector<HTMLElement>(
      `[${PREVIEW_ATTR}="${payload.sha256}"]`,
    );
    if (existing?.isConnected) {
      if (!completion.contains(existing)) {
        completion.appendChild(existing);
        previewDiagnostic("mount-relocated", {
          sha256: payload.sha256.slice(0, 12),
        });
      }
      continue;
    }
    if (
      hasNativeConversationImage(completion)
      || deliveryState.active.has(payload.sha256)
    ) continue;
    // A virtualized message can be unmounted after the original delivery was
    // marked handled. Its exact message has returned, so make this one asset
    // retryable without resetting or moving any other preview in the thread.
    deliveryState.handled.delete(payload.sha256);
    enqueuePayload(payload, reconciliationGeneration);
    previewDiagnostic("mount-restored", {
      sha256: payload.sha256.slice(0, 12),
    });
  }
}

function beginThreadReconciliation(threadId: string, forceReset = false): void {
  const action = generatedImageThreadReconciliationActionV1({
    forceReset,
    requestInFlight: reconciliationRequestGeneration !== null,
    requestedThreadId: threadId,
    visibleThreadId,
    hasCachedPayloads: (persistedPayloadsByThread.get(threadId)?.length ?? 0) > 0,
  });
  if (action === "ignore") return;
  if (action === "restore-cache") {
    restoreVisiblePersistedImageMarkers(threadId);
    return;
  }
  lastReconciliationRequestedAt = Date.now();
  const previewConnected = Boolean(document.querySelector(`[${PREVIEW_ATTR}]`));
  if (forceReset || threadId !== visibleThreadId || !previewConnected) {
    reconciliationGeneration += 1;
    deliveryState.active.clear();
    deliveryState.handled.clear();
    document.querySelectorAll(`[${PREVIEW_ATTR}]`).forEach(node => node.remove());
  }
  visibleThreadId = threadId;
  const expectedGeneration = reconciliationGeneration;
  reconciliationRequestGeneration = expectedGeneration;
  previewDiagnostic("reconcile-start", { threadId, expectedGeneration, forceReset });
  void ipcRenderer.invoke(RECONCILE_CHANNEL, { threadId, offset: 0 }).then((raw: unknown) => {
    if (expectedGeneration !== reconciliationGeneration) return;
    const page = parseGeneratedImagePage(raw);
    if (!page) return;
    const payloads = [...page.payloads];
    nextPageOffsetByThread.set(threadId, page.nextOffset);
    hasMorePagesByThread.set(threadId, page.hasMore);
    if (payloads.length > 0) threadsWithPersistedImages.add(threadId);
    if (payloads.length > 0) cachePersistedPayloads(threadId, payloads);
    previewDiagnostic("reconcile-result", {
      threadId,
      expectedGeneration,
      payloadCount: payloads.length,
    });
    for (const payload of payloads) enqueuePayload(payload, expectedGeneration);
  }).catch((error: unknown) => {
    previewDiagnostic("reconcile-error", {
      threadId,
      message: error instanceof Error ? error.message : String(error),
    });
    // Historical image recovery is best effort and must not affect chat startup.
  }).finally(() => {
    if (reconciliationRequestGeneration === expectedGeneration) {
      reconciliationRequestGeneration = null;
    }
  });
}

function startGeneratedImageHistoryPagination(): void {
  document.addEventListener("scroll", (event) => {
    const target = event.target;
    if (!(target instanceof HTMLElement) || target.scrollTop > 96) return;
    const threadId = visibleThreadId;
    if (!threadId || hasMorePagesByThread.get(threadId) !== true) return;
    void loadOlderGeneratedImagePage(threadId);
  }, true);
}

async function loadOlderGeneratedImagePage(threadId: string): Promise<void> {
  if (pageRequestThreads.has(threadId)) return;
  const offset = nextPageOffsetByThread.get(threadId) ?? 0;
  pageRequestThreads.add(threadId);
  try {
    const page = parseGeneratedImagePage(await ipcRenderer.invoke(
      RECONCILE_CHANNEL,
      { threadId, offset },
    ));
    if (!page || visibleThreadId !== threadId) return;
    nextPageOffsetByThread.set(threadId, page.nextOffset);
    hasMorePagesByThread.set(threadId, page.hasMore);
    cachePersistedPayloads(threadId, page.payloads);
    for (const payload of page.payloads) enqueuePayload(payload);
    previewDiagnostic("history-page", {
      threadId,
      offset,
      payloadCount: page.payloads.length,
      hasMore: page.hasMore,
    });
  } catch (error) {
    previewDiagnostic("history-page-error", {
      threadId,
      offset,
      message: error instanceof Error ? error.message : String(error),
    });
  } finally {
    pageRequestThreads.delete(threadId);
  }
}

function cachePersistedPayloads(
  threadId: string,
  payloads: readonly GeneratedImageReadyV1[],
): void {
  const bySha = new Map(
    (persistedPayloadsByThread.get(threadId) ?? []).map(payload => [payload.sha256, payload]),
  );
  for (const payload of payloads) bySha.set(payload.sha256, payload);
  persistedPayloadsByThread.set(threadId, [...bySha.values()]);
  threadsWithPersistedImages.add(threadId);
}

function detectVisibleCachedImageThread(): {
  threadId: string;
  payloads: readonly GeneratedImageReadyV1[];
} | null {
  const matches: Array<{
    threadId: string;
    payloads: readonly GeneratedImageReadyV1[];
    assistantTurnMatches: number;
    userPromptMatches: number;
  }> = [];
  for (const [threadId, payloads] of persistedPayloadsByThread) {
    const signedPayloads = payloads.filter(payload => payload.assistantText || payload.userText);
    if (signedPayloads.length === 0) continue;
    let assistantTurnMatches = 0;
    const matchedUserPrompts = new Set<string>();
    for (const payload of signedPayloads) {
      const assistantVisible = Boolean(
        payload.assistantText && findVisibleConversationText(payload.assistantText),
      );
      const userVisible = Boolean(
        payload.userText && findVisibleConversationText(payload.userText),
      );
      if (assistantVisible && (!payload.userText || userVisible)) assistantTurnMatches += 1;
      if (userVisible && payload.userText) matchedUserPrompts.add(normalizedConversationText(payload.userText));
    }
    if (assistantTurnMatches > 0 || matchedUserPrompts.size > 0) {
      matches.push({
        threadId,
        payloads,
        assistantTurnMatches,
        userPromptMatches: matchedUserPrompts.size,
      });
    }
  }
  const selectedThreadId = selectGeneratedImagePersistedRouteV1(matches);
  return selectedThreadId
    ? matches.find(match => match.threadId === selectedThreadId) ?? null
    : null;
}

function remountCachedThread(
  threadId: string,
  payloads: readonly GeneratedImageReadyV1[],
): void {
  reconciliationGeneration += 1;
  deliveryState.active.clear();
  deliveryState.handled.clear();
  document.querySelectorAll(`[${PREVIEW_ATTR}]`).forEach(node => node.remove());
  visibleThreadId = threadId;
  lastReconciliationRequestedAt = Date.now();
  const expectedGeneration = reconciliationGeneration;
  previewDiagnostic("silent-route-cache-hit", {
    threadId,
    expectedGeneration,
    payloadCount: payloads.length,
  });
  for (const payload of payloads) enqueuePayload(payload, expectedGeneration);
}

function currentConversationHasNativeImage(): boolean {
  const tail = findQuotaPacketAcceptedConversationTail(document);
  const completion = tail ? findAssistantImageCompletion(tail) : null;
  return completion ? hasNativeConversationImage(completion) : false;
}

async function resolveAndMount(
  payload: GeneratedImageReadyV1,
  expectedGeneration = reconciliationGeneration,
): Promise<void> {
  let dataUrl: unknown;
  try {
    dataUrl = await ipcRenderer.invoke(READ_CHANNEL, payload.assetName, payload.sha256);
  } catch {
    finishGeneratedImagePreviewDeliveryV1(
      deliveryState,
      payload.sha256,
      "retryable",
    );
    return;
  }
  if (typeof dataUrl !== "string" || !dataUrl.startsWith(`data:${payload.mediaType};base64,`)) {
    finishGeneratedImagePreviewDeliveryV1(
      deliveryState,
      payload.sha256,
      "retryable",
    );
    return;
  }
  if (expectedGeneration !== reconciliationGeneration) {
    finishGeneratedImagePreviewDeliveryV1(deliveryState, payload.sha256, "retryable");
    return;
  }

  let preview: HTMLElement | null = null;
  const reconcile = (): boolean => {
    if (expectedGeneration !== reconciliationGeneration) return true;
    const tail = findQuotaPacketAcceptedConversationTail(document);
    const markerCompletion = findPersistedAssistantImageCompletion(payload);
    const completion = markerCompletion ?? (
      generatedImagePreviewMayUseTailFallbackV1({
        ...payload,
        visibleThreadId: visibleThreadId ?? currentConversationThreadId(),
        userTextVisible: Boolean(
          payload.userText && findVisibleConversationText(payload.userText),
        ),
        liveDelivery: liveTailFallbackSha.has(payload.sha256),
      }) && tail
        ? findAssistantImageCompletion(tail)
        : null
    );
    if (!completion) {
      previewDiagnostic("mount-waiting", { sha256: payload.sha256.slice(0, 12) });
      return false;
    }
    if (hasNativeConversationImage(completion)) {
      preview?.remove();
      previewDiagnostic("mount-native-present", { sha256: payload.sha256.slice(0, 12) });
      return true;
    }
    if (preview?.isConnected && !completion.contains(preview)) {
      completion.appendChild(preview);
    } else if (!preview?.isConnected) {
      preview = mountPreview(completion, dataUrl as string, payload.sha256);
      liveTailFallbackSha.delete(payload.sha256);
      previewDiagnostic("mount-ok", {
        sha256: payload.sha256.slice(0, 12),
        anchor: markerCompletion ? "assistant-text-marker" : "assistant-message",
      });
    }
    return false;
  };

  try {
    if (reconcile()) {
      finishGeneratedImagePreviewDeliveryV1(
        deliveryState,
        payload.sha256,
        "handled",
      );
      return;
    }
  } catch {
    finishGeneratedImagePreviewDeliveryV1(
      deliveryState,
      payload.sha256,
      "retryable",
    );
    return;
  }
  // A renderer route can materialize its assistant anchor after the persisted
  // payload is already available. Retry at bounded elapsed deadlines rather
  // than coupling an IPC read to every DOM mutation. The previous observer
  // path could turn a provider switch into a 250 ms thread/read loop.
  const timers: Array<ReturnType<typeof setTimeout>> = [];
  let settled = false;
  const settle = (mounted: boolean): void => {
    if (settled) return;
    settled = true;
    for (const timer of timers) clearTimeout(timer);
    if (expectedGeneration !== reconciliationGeneration) return;
    finishGeneratedImagePreviewDeliveryV1(
      deliveryState,
      payload.sha256,
      "handled",
    );
    if (!mounted) {
      previewDiagnostic("mount-timeout", {
        sha256: payload.sha256.slice(0, 12),
        elapsedMs: GENERATED_IMAGE_PREVIEW_ANCHOR_RETRY_ELAPSED_MS.at(-1),
      });
    }
  };
  for (const [index, elapsedMs] of GENERATED_IMAGE_PREVIEW_ANCHOR_RETRY_ELAPSED_MS.entries()) {
    timers.push(setTimeout(() => {
      if (settled) return;
      if (expectedGeneration !== reconciliationGeneration) {
        settle(false);
        return;
      }
      try {
        if (reconcile()) {
          settle(true);
          return;
        }
      } catch {
        // Keep the same bounded schedule; a later official DOM generation may
        // expose the exact persisted message anchor.
      }
      if (index === GENERATED_IMAGE_PREVIEW_ANCHOR_RETRY_ELAPSED_MS.length - 1) {
        settle(Boolean(preview?.isConnected));
      }
    }, elapsedMs));
  }
}

function previewDiagnostic(stage: string, detail: Record<string, unknown>): void {
  try {
    ipcRenderer.send(
      "codexpp:preload-log",
      "info",
      `[generated-image-preview] ${JSON.stringify({ stage, ...detail })}`,
    );
  } catch {
    // Diagnostics must never affect conversation rendering.
  }
}

function parseVisibleThreadId(value: unknown): string | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  const threadId = record.schema === "codexpp-generated-image-visible-thread-v1"
    ? record.threadId
    : null;
  return typeof threadId === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(threadId)
    ? threadId
    : null;
}

function mountPreview(tail: HTMLElement, dataUrl: string, sha256: string): HTMLElement {
  const card = document.createElement("div");
  card.setAttribute(PREVIEW_ATTR, sha256);
  card.style.cssText = "margin-top:10px;max-width:360px;border-radius:12px;overflow:hidden;background:rgba(127,127,127,.08)";
  const image = document.createElement("img");
  image.src = dataUrl;
  image.alt = "\u751f\u6210\u7684\u56fe\u7247";
  image.style.cssText = "display:block;width:100%;height:auto;max-height:480px;object-fit:contain;cursor:zoom-in";
  image.addEventListener("click", () => openFullscreenPreview(dataUrl));
  card.appendChild(image);
  tail.appendChild(card);
  return card;
}

function openFullscreenPreview(dataUrl: string): void {
  const overlay = document.createElement("div");
  overlay.style.cssText = "position:fixed;inset:0;z-index:2147483646;display:flex;align-items:center;justify-content:center;background:rgba(0,0,0,.9);cursor:zoom-out;padding:24px";
  const image = document.createElement("img");
  image.src = dataUrl;
  image.alt = "\u751f\u6210\u7684\u56fe\u7247";
  image.style.cssText = "max-width:100%;max-height:100%;object-fit:contain";
  overlay.appendChild(image);
  overlay.addEventListener("click", () => overlay.remove(), { once: true });
  document.body.appendChild(overlay);
}

const MESSAGE_IDENTITY_SELECTOR = [
  "[data-local-conversation-user-anchor]",
  "[data-user-message-bubble]",
  '[data-local-conversation-final-assistant="true"]',
  "[data-message-author-role]",
  "[data-message-role]",
].join(",");

interface GeneratedImageConversationDomCandidateV1
  extends GeneratedImageConversationTailFactsV1 {
  element: HTMLElement;
}

function conversationCandidateFacts(
  element: HTMLElement,
): GeneratedImageConversationDomCandidateV1 {
  return {
    element,
    explicitUser: element.matches(
      "[data-local-conversation-user-anchor],[data-user-message-bubble]",
    ),
    explicitAssistant: element.matches(
      '[data-local-conversation-final-assistant="true"]',
    ),
    role: element.getAttribute("data-message-author-role")
      ?? element.getAttribute("data-message-role"),
    text: element.textContent,
  };
}

function findAssistantImageCompletion(tail: HTMLElement): HTMLElement | null {
  const tailFacts = conversationCandidateFacts(tail);
  const tailHasDirectIdentity = tailFacts.explicitUser
    || tailFacts.explicitAssistant
    || Boolean(tailFacts.role?.trim());
  const candidates = tailHasDirectIdentity
    ? [tailFacts]
    : Array.from(
      tail.querySelectorAll<HTMLElement>(MESSAGE_IDENTITY_SELECTOR),
      conversationCandidateFacts,
    );
  const selected = selectGeneratedImageConversationCandidateV1(
    candidates.length > 0
      ? candidates
      : [{ ...tailFacts, explicitUser: false, explicitAssistant: false, role: null }],
  );
  return selected?.element ?? null;
}

function findAssistantImageCompletionByText(assistantText: string): HTMLElement | null {
  const textNode = findVisibleConversationText(assistantText);
  return textNode?.parentElement ?? textNode;
}

function findPersistedAssistantImageCompletion(
  payload: GeneratedImageReadyV1,
): HTMLElement | null {
  const assistantMessage = payload.assistantMessageId
    ? findConversationIdentityElement("data-message-id", payload.assistantMessageId)
    : null;
  if (assistantMessage) {
    return findAssistantImageCompletion(assistantMessage) ?? assistantMessage;
  }
  const turn = payload.turnId
    ? findConversationIdentityElement("data-turn-id", payload.turnId)
    : null;
  if (turn) return findAssistantImageCompletion(turn);
  const assistantTextCompletion = payload.assistantText
    ? findAssistantImageCompletionByText(payload.assistantText)
    : null;
  if (assistantTextCompletion) return assistantTextCompletion;
  return findPersistedImageCompletionByLastUserPrompt(payload);
}

function findPersistedImageCompletionByLastUserPrompt(
  payload: GeneratedImageReadyV1,
): HTMLElement | null {
  if (!payload.userText || !payload.threadId) return null;
  const visibleId = visibleThreadId ?? currentConversationThreadId();
  if (visibleId !== payload.threadId) return null;
  const promptMatches = findVisibleConversationTextCandidates(payload.userText, true);
  const promptIdentities = uniqueVisibleUserMessageIdentities(promptMatches);
  if (promptIdentities.length !== 1) return null;
  const promptIdentity = promptIdentities[0];
  const conversation = promptIdentity.closest<HTMLElement>(
    '[data-thread-find-target="conversation"]',
  ) ?? document.querySelector<HTMLElement>(
    '[data-thread-find-target="conversation"]',
  ) ?? document.querySelector<HTMLElement>("main");
  if (!conversation) return null;
  const visibleUserIdentities = uniqueVisibleUserMessageIdentities(
    Array.from(conversation.querySelectorAll<HTMLElement>(MESSAGE_IDENTITY_SELECTOR)),
  );
  const lastVisibleUser = visibleUserIdentities.at(-1);
  const promptIsLastVisibleUser = !lastVisibleUser
    || lastVisibleUser === promptIdentity
    || promptIdentity.contains(lastVisibleUser);
  const tail = findQuotaPacketAcceptedConversationTail(document);
  if (!tail || tail === promptIdentity) return null;
  const relationship = promptIdentity.compareDocumentPosition(tail);
  const followsOrContainsPrompt = tail.contains(promptIdentity)
    || Boolean(relationship & Node.DOCUMENT_POSITION_FOLLOWING);
  if (!generatedImageLastUserPromptFallbackEligibleV1({
    threadId: payload.threadId,
    visibleThreadId: visibleId,
    exactPromptMatchCount: promptIdentities.length,
    exactPromptIsLastVisibleUser: promptIsLastVisibleUser,
    completionFollowsOrContainsPrompt: followsOrContainsPrompt,
  })) return null;
  return findAssistantImageCompletion(tail) ?? tail;
}

function canonicalVisibleUserMessageIdentity(element: HTMLElement): HTMLElement | null {
  const identity = element.closest<HTMLElement>(
    "[data-local-conversation-user-anchor], [data-user-message-bubble], [data-message-author-role], [data-message-role]",
  ) ?? element;
  const outerUserAnchor = identity.closest<HTMLElement>(
    "[data-local-conversation-user-anchor]",
  );
  const canonical = outerUserAnchor ?? identity;
  const facts = conversationCandidateFacts(canonical);
  return facts.explicitUser || facts.role?.trim().toLowerCase() === "user"
    ? canonical
    : null;
}

function uniqueVisibleUserMessageIdentities(
  elements: readonly HTMLElement[],
): HTMLElement[] {
  const unique = new Set<HTMLElement>();
  for (const element of elements) {
    if (!element.isConnected || !elementIsVisiblyRenderable(element)) continue;
    const identity = canonicalVisibleUserMessageIdentity(element);
    if (identity) unique.add(identity);
  }
  return [...unique];
}

function findConversationIdentityElement(
  attribute: "data-message-id" | "data-turn-id",
  expected: string,
): HTMLElement | null {
  return Array.from(document.querySelectorAll<HTMLElement>(`[${attribute}]`))
    .find(element => element.getAttribute(attribute) === expected) ?? null;
}

function findVisibleConversationText(rawText: string): HTMLElement | null {
  return findVisibleConversationTextCandidates(rawText)[0] ?? null;
}

function normalizedConversationText(rawText: string): string {
  return rawText.replace(/\s+/gu, " ").trim();
}

function elementIsVisiblyRenderable(element: HTMLElement): boolean {
  const rect = element.getBoundingClientRect();
  return rect.width >= 24 && rect.height >= 18;
}

function findVisibleConversationTextCandidates(
  rawText: string,
  exactOnly = false,
): HTMLElement[] {
  const marker = normalizedConversationText(rawText);
  if (!marker || marker.length > 2_000) return [];
  const conversation = document.querySelector<HTMLElement>(
    '[data-thread-find-target="conversation"]',
  ) ?? document.querySelector<HTMLElement>("main");
  if (!conversation) return [];
  const candidates = Array.from(conversation.querySelectorAll<HTMLElement>("*"))
    .filter((element) => {
      if (!element.isConnected || element.matches("script,style,form,input,textarea")) return false;
      if (element.closest(
        `[${PREVIEW_ATTR}], nav, aside, header, form, dialog, [role='dialog'], [aria-hidden='true'], .ProseMirror, [data-codex-composer], [contenteditable='true'], [role='textbox']`,
      )) return false;
      const text = normalizedConversationText(element.textContent ?? "");
      if (exactOnly ? text !== marker : !text.includes(marker)) return false;
      return elementIsVisiblyRenderable(element);
    })
    .sort((left, right) => {
      const leftLength = left.textContent?.length ?? Number.MAX_SAFE_INTEGER;
      const rightLength = right.textContent?.length ?? Number.MAX_SAFE_INTEGER;
      return leftLength - rightLength;
    });
  return candidates;
}

function hasNativeConversationImage(tail: HTMLElement): boolean {
  return Array.from(tail.querySelectorAll<HTMLImageElement>(`img:not([${PREVIEW_ATTR}])`)).some(image => {
    if (image.closest(`[${PREVIEW_ATTR}]`)) return false;
    const rect = image.getBoundingClientRect();
    return image.naturalWidth >= 64 || image.naturalHeight >= 64 || rect.width >= 64 || rect.height >= 64;
  });
}

function parseReadyPayload(value: unknown): GeneratedImageReadyV1 | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  if (
    record.schema !== "codexpp-generated-image-ready-v1"
    || typeof record.assetName !== "string"
    || !/^[A-Za-z0-9._-]{1,180}$/.test(record.assetName)
    || typeof record.sha256 !== "string"
    || !/^[0-9a-f]{64}$/.test(record.sha256)
    || typeof record.mediaType !== "string"
    || !/^image\/(?:png|jpeg|gif|webp)$/.test(record.mediaType)
    || (record.turnId !== undefined && (
      typeof record.turnId !== "string"
      || !/^[A-Za-z0-9_-]{1,128}$/.test(record.turnId)
    ))
    || (record.threadId !== undefined && (
      typeof record.threadId !== "string"
      || !/^[A-Za-z0-9_-]{1,128}$/.test(record.threadId)
    ))
    || (record.assistantMessageId !== undefined && (
      typeof record.assistantMessageId !== "string"
      || !/^[A-Za-z0-9_-]{1,180}$/.test(record.assistantMessageId)
    ))
    || (record.assistantText !== undefined && (
      typeof record.assistantText !== "string"
      || !record.assistantText.trim()
      || record.assistantText.length > 2_000
    ))
    || (record.userText !== undefined && (
      typeof record.userText !== "string"
      || !record.userText.trim()
      || record.userText.length > 2_000
    ))
  ) return null;
  return record as unknown as GeneratedImageReadyV1;
}

function parseCatalogEntry(value: unknown): GeneratedImageCatalogEntryV1 | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  if (
    record.schema !== "codexpp-generated-image-preview-catalog-entry-v1"
    || typeof record.threadId !== "string"
    || !/^[A-Za-z0-9_-]{1,128}$/.test(record.threadId)
    || !Array.isArray(record.payloads)
  ) return null;
  const threadId = record.threadId;
  const payloads = record.payloads.map(parseReadyPayload).filter(
    (payload): payload is GeneratedImageReadyV1 => Boolean(payload),
  );
  if (payloads.length === 0 || payloads.length !== record.payloads.length) return null;
  if (payloads.some((payload) => payload.threadId && payload.threadId !== threadId)) return null;
  return {
    schema: "codexpp-generated-image-preview-catalog-entry-v1",
    threadId,
    payloads: payloads.map((payload) => payload.threadId
      ? payload
      : { ...payload, threadId }),
  };
}

function parseGeneratedImagePage(value: unknown): GeneratedImagePageV1 | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  if (
    record.schema !== "codexpp-generated-image-preview-page-v1"
    || !Array.isArray(record.payloads)
    || typeof record.nextOffset !== "number"
    || !Number.isSafeInteger(record.nextOffset)
    || record.nextOffset < 0
    || typeof record.hasMore !== "boolean"
  ) return null;
  const payloads = record.payloads.map(parseReadyPayload).filter(
    (payload): payload is GeneratedImageReadyV1 => Boolean(payload),
  );
  if (payloads.length !== record.payloads.length) return null;
  return {
    schema: "codexpp-generated-image-preview-page-v1",
    payloads,
    nextOffset: record.nextOffset,
    hasMore: record.hasMore,
  };
}

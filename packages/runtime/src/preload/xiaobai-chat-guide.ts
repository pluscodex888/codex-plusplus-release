import { ipcRenderer } from "electron";
import {
  conversationCardAnchorForFingerprint,
  type OfficialConversationCardAnchorFingerprint,
} from "../official-client-runtime-fingerprints";
import {
  detectXiaobaiGuideMatches,
  filterHighConfidenceXiaobaiGuideMatches,
  mergeXiaobaiGuideMatches,
  type XiaobaiGuideMatch,
  type XiaobaiGuideTool,
} from "./xiaobai-chat-guide-matcher";
import {
  emptyRecommendationThrottleState,
  normalizeRecommendationMatchScore,
  normalizeRecommendationThrottleKey,
  normalizeRecommendationThrottleState,
  recordRecommendationInThrottleState,
  shouldShowRecommendationForThrottleState,
  type RecommendationThrottleState,
} from "./recommendation-throttle";
import { showXiaobaiLaunchBubble } from "./xiaobai-launch-bubble";

const GUIDE_STYLE_ID = "codexpp-xiaobai-context-guide-style";
const GUIDE_ROOT_ATTR = "data-codexpp-xiaobai-context-guide-root";
const GUIDE_SIGNATURE_ATTR = "data-codexpp-xiaobai-context-guide-signature";
const GUIDE_MATCH_ATTR = "data-codexpp-xiaobai-context-guide-match";
const GUIDE_TOOL_ATTR = "data-codexpp-xiaobai-context-guide-tool";
const GUIDE_BUSY_ATTR = "data-codexpp-xiaobai-context-guide-busy";
const COMMUNITY_ROOT_ATTR = "data-codexpp-answer-community-root";
const COMMUNITY_SIGNATURE_ATTR = "data-codexpp-answer-community-signature";
const COMMUNITY_LOADING_ATTR = "data-codexpp-answer-community-loading";
const COMMUNITY_BUSY_ATTR = "data-codexpp-answer-community-busy";
const INJECTED_RECOMMENDATION_ATTR = "data-codexpp-injected-recommendation";
const RECOMMENDATION_KIND_ATTR = "data-codexpp-recommendation-kind";
const AIOPENTOOL_BALANCE_DUPLICATE_ATTR = "data-codexpp-aiopentool-balance-duplicate";
const AIOPENTOOL_BALANCE_FALLBACK_ATTR = "data-codexpp-aiopentool-balance-fallback";
const GUIDE_CARD_SELECTOR = [
  `[${GUIDE_ROOT_ATTR}]`,
  `[${COMMUNITY_ROOT_ATTR}]`,
  `[${INJECTED_RECOMMENDATION_ATTR}]`,
  ".codexpp-xiaobai-context-guide",
  ".codexpp-answer-community-card",
  ".codexpp-xiaobai-deploy-server-panel",
].join(", ");
const COMMUNITY_DEFAULT_LIMIT = 2;
const COMMUNITY_REQUEST_TIMEOUT_MS = 9_000;
const COMMUNITY_STABLE_REPLY_DELAY_MS = 2_200;
const COMMUNITY_MIN_RENDER_MATCH_SCORE = 80;
const GUIDE_REFRESH_THROTTLE_MS = 450;
const GUIDE_SCROLL_IDLE_MS = 220;
const MAX_DIRTY_MESSAGE_ROOTS = 24;
const MAX_MUTATION_ROOT_DISCOVERY_ELEMENTS = 48;
const DEPLOY_SERVER_PICKER_SCORE = 100;
const MAIN_CHAT_RECOMMENDATION_THROTTLE_STORAGE_KEY = "codexpp-main-chat-recommendation-throttle-v1";
const AIOPENTOOL_RECHARGE_RECOMMENDATION_STORAGE_KEY = "codexpp-aiopentool-recharge-recommendation-v2";
const AIOPENTOOL_RECHARGE_SESSION_ATTR = "data-codexpp-aiopentool-recharge-session";
const AIOPENTOOL_BALANCE_NOTICE_STORAGE_PREFIX = "codexpp-aiopentool-balance-notice-v1";
const AIOPENTOOL_BALANCE_PRIMARY_ATTR = "data-codexpp-aiopentool-balance-primary";
const AIOPENTOOL_RECHARGE_RECOMMENDATION_WINDOW_MS = 6 * 60 * 60 * 1000;
const AIOPENTOOL_RECHARGE_RECOMMENDATION_MAX_PER_WINDOW = 1;
const AIOPENTOOL_RECHARGE_SIGNATURE = "aiopentool-recharge::balance-insufficient";
const MESSAGE_ROOT_SELECTORS = [
  "[data-local-conversation-user-anchor]",
  '[data-local-conversation-final-assistant="true"]',
  "[data-message-author-role]",
  "[data-message-role]",
  "[data-turn-id]",
  "[data-message-id]",
  '[data-testid*="conversation-turn"]',
  '[data-testid*="message"]',
] as const;
const MESSAGE_ROOT_SELECTOR = MESSAGE_ROOT_SELECTORS.join(",");
const HISTORICAL_901_MESSAGE_ROOT_SELECTOR = [
  "[data-local-conversation-user-anchor]",
  '[data-local-conversation-final-assistant="true"]',
  "[data-message-author-role]",
  "[data-message-role]",
].join(",");
const COMMUNITY_CONCRETE_QUERY_PATTERN =
  /(?:deepseek|qwen|glm|bigmodel|api\s*key|apikey|base\s*url|chat\s*completions|responses|relay|quota|billing|credits?|visa|installer|setup|plugin|mcp|http\s*(?:4\d\d|5\d\d)|\b(?:401|402|403|404|429|500|502|503|504)\b|\u4e2d\u8f6c\u7ad9|\u4f20\u56fe|\u56fe\u7247|\u622a\u56fe|\u9644\u4ef6|\u4e0a\u4f20|\u770b\u4e0d\u5230\u56fe|\u770b\u4e0d\u5230\u56fe\u7247|\u56fe\u7247\u4e0d\u89c1|\u540e\u53f0\u770b\u4e0d\u5230|\u6a21\u578b.*\u56fe|\u56fe.*\u6a21\u578b|\u5145\u503c|\u652f\u4ed8|\u4fe1\u7528\u5361|\u8ba2\u9605|\u8d26\u53f7|\u767b\u5f55|\u6ce8\u518c|\u9a8c\u8bc1\u7801|\u6a21\u578b|\u5b89\u88c5|\u66f4\u65b0|\u63d2\u4ef6|\u56fd\u4ea7\u6a21\u578b)/i;
const COMMUNITY_GENERIC_ONLY_QUERY_PATTERN =
  /^(?:codex|api|openai|chatgpt|plus|key|\u95ee\u9898|\u60c5\u51b5|\u8fd9\u4e2a|\u4e00\u4e2a|\u5904\u7406|\u4fee\u590d|\u62a5\u9519|\u9519\u8bef|\u5931\u8d25|\u65e0\u6cd5|\u4e0d\u80fd|\u540e\u53f0|\u73b0\u5728|\u770b\u5230|\u770b\u4e0d\u5230|\u5e2e\u6211|\u600e\u4e48|\u5982\u4f55|[\s,.;:!?，。；：！？、])+$/i;
const AIOPENTOOL_BALANCE_INSUFFICIENT_PATTERN =
  /余额不足|额度不足|欠费|用量已超|账户余额|资源包不足|insufficient[_\s]+(?:user[_\s]+)?(?:balance|quota|credit|credits|fund|funds)|quota\s+exceeded|payment\s+required|no\s+available\s+quota|balance\s+not\s+enough|credit\s+exhausted|account\s+balance|HTTP\s*402|\b402\b/i;
const COMMUNITY_PENDING_ASSISTANT_PATTERN =
  /(?:\u6b63\u5728(?:\u601d\u8003|\u5904\u7406|\u91cd\u65b0\u8fde\u63a5)|\u5df2\u8fd0\u884c|\u8fd0\u884c\u4e2d|\u8ba9\u6211(?:\u5148|\u5728\u73af\u5883\u4e2d)?(?:\u641c\u7d22|\u68c0\u67e5|\u67e5\u627e|\u770b\u4e00\u4e0b)|\u6211(?:\u5148|\u6765)?(?:\u641c\u7d22|\u68c0\u67e5|\u67e5\u4e00\u4e0b|\u770b\u4e00\u4e0b)|\u9ad8\u9700\u6c42|temporar(?:y|ily)|high demand)/i;

let started = false;
let conversationCardAnchor: OfficialConversationCardAnchorFingerprint | null = null;
let conversationCardIdentityReady = false;
let observer: MutationObserver | null = null;
let scheduled = false;
let lastGuideRefreshAt = 0;
let throttledGuideRefreshTimer: number | null = null;
let guideScrollIdleTimer: number | null = null;
let guideScrollBusyUntil = 0;
let guideScrollListener: ((event: Event) => void) | null = null;
let pendingFullGuideRefresh = true;
const pendingGuideRoots = new Set<HTMLElement>();
let stableCommunityRefreshTimer: number | null = null;
const communityRecommendationCache = new Map<string, Promise<AnswerCommunityRecommendationsResult | null>>();
const communityReplyStability = new WeakMap<HTMLElement, { text: string; seenAt: number }>();
// A DOM refresh can outlive the message tree that started it (notably while the
// user scrolls/drag-scrolls a virtualized conversation).  Keep an explicit
// generation and a per-thread render ledger so an old response cannot append a
// second card to an older message root.
let communityRefreshGeneration = 0;
let activeCommunityCandidate: { anchor: HTMLElement; threadKey: string; generation: number } | null = null;
const communityRenderedKeys = new Set<string>();

type MessageRole = "user" | "assistant" | "unknown";
type GuideCandidate = { anchor: HTMLElement; matches: XiaobaiGuideMatch[]; sourceText: string; kind?: "guide" | "community" | "aiopentool-recharge" };

interface AnswerCommunityRecommendationItem {
  id: string;
  title: string;
  url: string;
  description?: string;
  answerCount?: number;
  voteCount?: number;
  updatedAt?: number;
  topics?: string[];
  matchedTags?: string[];
  matchedKeywords?: string[];
  matchScore?: number;
}

interface AnswerCommunityRecommendationsResult {
  baseUrl?: string;
  topics?: string[];
  items: AnswerCommunityRecommendationItem[];
  fetchedAt?: string;
  rerankSource?: "ai" | "rule_fallback" | "none";
}

interface XiaobaiDeployServer {
  id: string;
  title: string;
  host: string;
  username?: string;
  provider?: string;
  region?: string;
  remark?: string;
  lastUsedAt?: number;
}

interface XiaobaiDeployServerListResult {
  ok: boolean;
  servers: XiaobaiDeployServer[];
  error?: string;
}

interface XiaobaiDeployServerContextResult {
  ok: boolean;
  prompt?: string;
  error?: string;
}

interface AiOpenToolRechargeRecommendationState {
  windowStartedAt: number;
  shownCount: number;
}

export function startXiaobaiChatGuide(): void {
  if (started) return;
  started = true;
  conversationCardIdentityReady = false;
  void loadConversationCardAnchor();
  ensureGuideStyles();
  pendingFullGuideRefresh = true;
  requestFullGuideRefresh();
  observer = new MutationObserver(records => {
    let shouldSchedule = false;
    for (const record of records) {
      if (isGuideArtifactMutation(record)) continue;
      const dirty = findMutationMessageRoots(record);
      if (dirty.length > 0) {
        for (const root of dirty) {
          if (pendingGuideRoots.size >= MAX_DIRTY_MESSAGE_ROOTS) {
            pendingGuideRoots.clear();
            pendingFullGuideRefresh = true;
            break;
          }
          pendingGuideRoots.add(root);
        }
        shouldSchedule = true;
        continue;
      }
      if (mutationTouchesConversation(record)) {
        pendingFullGuideRefresh = true;
        shouldSchedule = true;
      }
    }
    if (shouldSchedule) scheduleGuideRefresh();
  });
  observer.observe(document.documentElement, {
    childList: true,
    subtree: true,
    characterData: true,
  });
  const onScroll = (event: Event): void => {
    if (!isConversationScrollTarget(event.target)) return;
    guideScrollBusyUntil = Date.now() + GUIDE_SCROLL_IDLE_MS;
    if (guideScrollIdleTimer === null) {
      guideScrollIdleTimer = window.setTimeout(() => {
        guideScrollIdleTimer = null;
        scheduleGuideRefresh();
      }, GUIDE_SCROLL_IDLE_MS);
    }
  };
  document.addEventListener("scroll", onScroll, {capture: true, passive: true});
  guideScrollListener = onScroll;
  window.addEventListener("pageshow", requestFullGuideRefresh);
  window.addEventListener("hashchange", requestFullGuideRefresh);
}

async function loadConversationCardAnchor(): Promise<void> {
  try {
    const fingerprintId = await ipcRenderer.invoke("codexpp:official-client-fingerprint-id");
    conversationCardAnchor = conversationCardAnchorForFingerprint(fingerprintId);
  } catch {
    conversationCardAnchor = null;
  } finally {
    if (!started) return;
    conversationCardIdentityReady = true;
    requestFullGuideRefresh();
  }
}

export function stopXiaobaiChatGuide(): void {
  observer?.disconnect();
  observer = null;
  scheduled = false;
  if (throttledGuideRefreshTimer !== null) {
    window.clearTimeout(throttledGuideRefreshTimer);
    throttledGuideRefreshTimer = null;
  }
  if (guideScrollIdleTimer !== null) {
    window.clearTimeout(guideScrollIdleTimer);
    guideScrollIdleTimer = null;
  }
  if (guideScrollListener) document.removeEventListener("scroll", guideScrollListener, {capture: true});
  guideScrollListener = null;
  guideScrollBusyUntil = 0;
  pendingGuideRoots.clear();
  pendingFullGuideRefresh = true;
  conversationCardAnchor = null;
  conversationCardIdentityReady = false;
  started = false;
  window.removeEventListener("hashchange", requestFullGuideRefresh);
  window.removeEventListener("pageshow", requestFullGuideRefresh);
  if (stableCommunityRefreshTimer !== null) {
    window.clearTimeout(stableCommunityRefreshTimer);
    stableCommunityRefreshTimer = null;
  }
  document.querySelectorAll<HTMLElement>(`[${GUIDE_ROOT_ATTR}]`).forEach((element) => element.remove());
  document.querySelectorAll<HTMLElement>(`[${COMMUNITY_ROOT_ATTR}]`).forEach((element) => element.remove());
}

function requestFullGuideRefresh(): void {
  pendingFullGuideRefresh = true;
  scheduleGuideRefresh();
}

function scheduleGuideRefresh(): void {
  if (scheduled) return;
  const scrollDelay = guideScrollBusyUntil - Date.now();
  if (scrollDelay > 0) {
    if (guideScrollIdleTimer === null) {
      guideScrollIdleTimer = window.setTimeout(() => {
        guideScrollIdleTimer = null;
        scheduleGuideRefresh();
      }, scrollDelay);
    }
    return;
  }
  const now = Date.now();
  const delayMs = GUIDE_REFRESH_THROTTLE_MS - (now - lastGuideRefreshAt);
  if (delayMs > 0) {
    if (throttledGuideRefreshTimer !== null) return;
    throttledGuideRefreshTimer = window.setTimeout(() => {
      throttledGuideRefreshTimer = null;
      scheduleGuideRefresh();
    }, delayMs);
    return;
  }
  scheduled = true;
  window.requestAnimationFrame(() => {
    lastGuideRefreshAt = Date.now();
    scheduled = false;
    try {
      refreshGuides();
    } catch (e) {
      console.warn("[codex-plusplus] xiaobai context guide refresh failed:", e);
    }
  });
}

function refreshGuides(): void {
  if (!conversationCardIdentityReady) return;
  const fullRefresh = pendingFullGuideRefresh;
  pendingFullGuideRefresh = false;
  const dirtyRoots = [...pendingGuideRoots];
  pendingGuideRoots.clear();
  if (!fullRefresh && dirtyRoots.length === 0) return;
  if (isCodexSettingsSurfaceActive()) {
    removeGuideArtifactsExcept(null);
    return;
  }
  const scope = document.querySelector("main") ?? document.body;
  if (!scope) return;
  const conversationScope = scope.querySelector('[data-thread-find-target="conversation"]');
  if (conversationScope) {
    if (!fullRefresh) {
      const localRoots = collectDirtyMessageRoots(conversationScope, dirtyRoots);
      if (localRoots.length > 0) {
        applyGuidesToMessageRoots(localRoots);
        return;
      }
    }
    const conversationRoots = collectConversationMessageRoots(conversationScope);
    const balanceFallback = findAiOpenToolBalanceErrorAnchor(conversationScope);
    if (balanceFallback && !conversationRoots.includes(balanceFallback)) conversationRoots.push(balanceFallback);
    if (conversationRoots.length > 0) {
      applyGuidesToMessageRoots(conversationRoots);
    }
    return;
  }
  if (!fullRefresh) {
    const localRoots = collectDirtyMessageRoots(scope, dirtyRoots);
    if (localRoots.length > 0) {
      applyGuidesToMessageRoots(localRoots);
      return;
    }
  }
  const messageRoots = collectLikelyMessageRoots(scope);
  const balanceFallback = findAiOpenToolBalanceErrorAnchor(scope);
  if (balanceFallback && !messageRoots.includes(balanceFallback)) messageRoots.push(balanceFallback);
  if (messageRoots.length >= 2) {
    applyGuidesToMessageRoots(messageRoots);
    return;
  }
  // The official renderer may briefly rebuild the conversation subtree while
  // streaming or virtualizing messages. Keep an already mounted card during
  // that gap; the old node disappears naturally when its owning page is
  // replaced, and the next recognized conversation pass relocates it.
}

function isConversationScrollTarget(target: EventTarget | null): boolean {
  if (target === document || target === window) return true;
  return target instanceof Element
    && Boolean(target.closest('[data-thread-find-target="conversation"], main'))
    && !Boolean(target.closest("#codexpp-channel-floating-panel-v1, aside"));
}

function isGuideArtifactMutation(record: MutationRecord): boolean {
  const target = record.target instanceof Element ? record.target : record.target.parentElement;
  if (target?.closest(GUIDE_CARD_SELECTOR)) return true;
  return [...Array.from(record.addedNodes), ...Array.from(record.removedNodes)]
    .some(node => node instanceof Element && node.matches(GUIDE_CARD_SELECTOR));
}

function findMutationMessageRoots(record: MutationRecord): HTMLElement[] {
  const roots = new Set<HTMLElement>();
  const target = record.target instanceof Element ? record.target : record.target.parentElement;
  const nearest = target?.closest<HTMLElement>(conversationMessageRootSelector());
  if (nearest) roots.add(nearest);
  for (const node of Array.from(record.addedNodes)) {
    for (const root of discoverMutationMessageRoots(node)) roots.add(root);
  }
  return [...roots];
}

function discoverMutationMessageRoots(node: Node): HTMLElement[] {
  if (!(node instanceof Element)) return [];
  const roots: HTMLElement[] = [];
  if (node.matches(conversationMessageRootSelector())) roots.push(node as HTMLElement);
  const walker = document.createTreeWalker(node, NodeFilter.SHOW_ELEMENT);
  let inspected = 0;
  while (walker.nextNode() && inspected < MAX_MUTATION_ROOT_DISCOVERY_ELEMENTS) {
    inspected += 1;
    const candidate = walker.currentNode as HTMLElement;
    if (candidate.matches(conversationMessageRootSelector())) roots.push(candidate);
  }
  return roots.slice(0, 4);
}

function mutationTouchesConversation(record: MutationRecord): boolean {
  const target = record.target instanceof Element ? record.target : record.target.parentElement;
  if (!(target instanceof HTMLElement) || isComposerRelatedElement(target)) return false;
  if (target.closest('[data-thread-find-target="conversation"], main')) return true;
  return [...Array.from(record.addedNodes), ...Array.from(record.removedNodes)]
    .some(node => node instanceof Element && node.matches('[data-thread-find-target="conversation"], main'));
}

function collectDirtyMessageRoots(scope: ParentNode, dirtyRoots: readonly HTMLElement[]): HTMLElement[] {
  const candidates = new Set<HTMLElement>();
  for (const root of dirtyRoots) {
    if (!root.isConnected || !(scope instanceof Node) || !scope.contains(root)) continue;
    candidates.add(root);
    const parent = root.parentElement;
    if (!parent) continue;
    const siblings = Array.from(parent.children);
    const index = siblings.indexOf(root);
    if (index < 0) continue;
    for (let offset = -2; offset <= 2; offset += 1) {
      if (offset === 0) continue;
      const sibling = siblings[index + offset];
      if (sibling instanceof HTMLElement && sibling.matches(conversationMessageRootSelector())) candidates.add(sibling);
    }
  }
  return dedupeNestedElements([...candidates].filter(isLikelyMessageRoot).sort((left, right) => {
    if (left === right) return 0;
    return left.compareDocumentPosition(right) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1;
  }));
}

function collectConversationMessageRoots(scope: ParentNode): HTMLElement[] {
  return dedupeNestedElements(
    Array.from(scope.querySelectorAll<HTMLElement>(conversationMessageRootSelector())).filter((element) => isLikelyMessageRoot(element)),
  );
}

function conversationMessageRootSelector(): string {
  return isHistorical901ConversationCard()
    ? HISTORICAL_901_MESSAGE_ROOT_SELECTOR
    : MESSAGE_ROOT_SELECTOR;
}

function isHistorical901ConversationCard(): boolean {
  return /^chatgpt-26\.901\.(?:1978|5280|6511)-conversation-card-v1$/.test(
    conversationCardAnchor?.bindingId ?? "",
  );
}

function collectLikelyMessageRoots(scope: ParentNode): HTMLElement[] {
  const selectorGroups = [
    '[data-local-conversation-user-anchor]',
    '[data-local-conversation-final-assistant="true"]',
    '[data-message-author-role]',
    '[data-message-role]',
    '[data-testid*="conversation-turn"]',
    '[data-testid*="message"]',
    'main article',
    'main [role="article"]',
  ];
  if (isHistorical901ConversationCard()) {
    selectorGroups.splice(4, 4);
  }
  for (const selector of selectorGroups) {
    const roots = dedupeNestedElements(
      Array.from(scope.querySelectorAll<HTMLElement>(selector)).filter((element) => isLikelyMessageRoot(element)),
    );
    if (roots.length >= 2) return roots;
  }
  return [];
}

function applyGuidesToMessageRoots(roots: readonly HTMLElement[]): void {
  const refreshGeneration = ++communityRefreshGeneration;
  dedupeAiOpenToolBalanceInsufficientReplies(roots);
  let pendingUserMatches: XiaobaiGuideMatch[] = [];
  let pendingUserText = "";
  const candidates: GuideCandidate[] = [];
  for (const root of roots) {
    const text = readElementText(root);
    if (!text) {
      findExistingGuideRoot(root)?.remove();
      findExistingCommunityRoot(root)?.remove();
      continue;
    }
    const role = root.hasAttribute(AIOPENTOOL_BALANCE_FALLBACK_ATTR)
      ? "assistant"
      : messageRole(root);
    const matches = detectXiaobaiGuideMatches(text);
    if (role === "user") {
      pendingUserMatches = matches.length > 0 ? mergeXiaobaiGuideMatches(pendingUserMatches, matches) : [];
      pendingUserText = matches.length > 0 || shouldCheckCommunityRecommendations(text) ? text : "";
      if (matches.length === 0 && shouldCheckCommunityRecommendations(text)) {
        prefetchCommunityRecommendations([], text);
      }
      findExistingGuideRoot(root)?.remove();
      findExistingCommunityRoot(root)?.remove();
      continue;
    }
    if (role === "assistant") {
      const merged = pendingUserMatches.length > 0 ? mergeXiaobaiGuideMatches(pendingUserMatches, matches) : [];
      const communityText = shouldCheckCommunityRecommendations(pendingUserText) ? pendingUserText : "";
      const assistantReplyReady = isAssistantReplyReadyForRecommendations(root, text);
      const aiOpenToolBalanceInsufficientReply = isAiOpenToolBalanceInsufficientReply(text);
      const aiOpenToolBalanceSingletonText = aiOpenToolBalanceInsufficientReplyText(root);
      const canAttachAiOpenToolRecharge = aiOpenToolBalanceInsufficientReply
        && !root.hasAttribute(AIOPENTOOL_BALANCE_DUPLICATE_ATTR)
        && (assistantReplyReady || Boolean(aiOpenToolBalanceSingletonText));
      const hasRecommendationIntent = merged.length > 0 || shouldCheckCommunityRecommendations(communityText);
      const canAttachCommunity = assistantReplyReady
        && merged.length === 0
        && shouldCheckCommunityRecommendations(communityText);
      if (merged.length === 0 && shouldCheckCommunityRecommendations(communityText)) {
        prefetchCommunityRecommendations([], communityText);
      }
      pendingUserMatches = [];
      pendingUserText = "";
      if (!assistantReplyReady && hasRecommendationIntent) {
        candidates.length = 0;
        findExistingGuideRoot(root)?.remove();
        findExistingCommunityRoot(root)?.remove();
        continue;
      }
      if (canAttachAiOpenToolRecharge) {
        candidates.push({ anchor: root, matches: [], sourceText: text, kind: "aiopentool-recharge" });
        findExistingGuideRoot(root)?.remove();
        continue;
      }
      if (merged.length > 0 || canAttachCommunity) {
        candidates.push({ anchor: root, matches: merged, sourceText: communityText });
      } else {
        findExistingGuideRoot(root)?.remove();
        findExistingCommunityRoot(root)?.remove();
      }
      continue;
    }
    findExistingGuideRoot(root)?.remove();
    findExistingCommunityRoot(root)?.remove();
  }
  const active = candidates.at(-1);
  activeCommunityCandidate = null;
  if (active?.kind !== "aiopentool-recharge") {
    const threadKey = active ? recommendationThreadKeyForElement(active.anchor) : null;
    if (active && threadKey) {
      activeCommunityCandidate = { anchor: active.anchor, threadKey, generation: refreshGeneration };
    }
  }
  if (active?.kind === "aiopentool-recharge") {
    relocateExistingAiOpenToolRechargeCard(active.anchor);
  }
  removeGuideArtifactsExcept(active?.anchor ?? null);
  if (!active) return;
  if (active.kind === "aiopentool-recharge") {
    findExistingGuideRoot(active.anchor)?.remove();
    void upsertAiOpenToolRechargeCard(active.anchor);
    return;
  }
  if (active.matches.length > 0) {
    upsertGuideCard(active.anchor, active.matches, active.sourceText);
    findExistingCommunityRoot(active.anchor)?.remove();
    return;
  }
  findExistingGuideRoot(active.anchor)?.remove();
  void upsertCommunityCard(active.anchor, [], active.sourceText, refreshGeneration);
}

function upsertGuideCard(anchor: HTMLElement, matches: readonly XiaobaiGuideMatch[], sourceText: string): void {
  if (anchor.closest(`[${GUIDE_ROOT_ATTR}]`)) return;
  const signaturePrefix = shouldRenderDeployServerPicker(matches) ? "deploy-servers:" : "";
  const signature = `${signaturePrefix}${matches.map((item) => `${item.tool}:${item.score}`).join(",")}`;
  const existing = findExistingGuideRoot(anchor);
  const matchDebugSummary = guideMatchDebugSummary(matches);
  if (existing?.getAttribute(GUIDE_SIGNATURE_ATTR) === signature) {
    if (matchDebugSummary) existing.setAttribute(GUIDE_MATCH_ATTR, matchDebugSummary);
    return;
  }
  const matchScore = guideRecommendationMatchScore(matches);
  const throttleKey = guideRecommendationThrottleKey(matches, sourceText);
  if (!shouldShowMainChatRecommendation(throttleKey, matchScore, anchor)) {
    existing?.remove();
    return;
  }
  existing?.remove();
  const root = document.createElement("div");
  root.setAttribute(GUIDE_ROOT_ATTR, "true");
  root.setAttribute(INJECTED_RECOMMENDATION_ATTR, "xiaobai-guide");
  root.setAttribute(RECOMMENDATION_KIND_ATTR, "original");
  root.setAttribute(GUIDE_SIGNATURE_ATTR, signature);
  if (matchDebugSummary) root.setAttribute(GUIDE_MATCH_ATTR, matchDebugSummary);
  root.className = "codexpp-xiaobai-context-guide";
  if (shouldRenderDeployServerPicker(matches)) {
    renderDeployServerPickerCard(root, matches, signature);
  } else {
    renderCompactGuideCard(root, matches);
  }
  insertGuideRoot(anchor, root);
  console.debug("[codex-plusplus] Xiaobai guide matched", {
    tools: matches.map((match) => match.tool),
    matchedKeyword: matches.flatMap((match) => match.matchedKeywords ?? []).at(0) ?? "",
    matchedKeywords: matches.flatMap((match) => match.matchedKeywords ?? []),
    sourceRole: messageRole(anchor),
  });
  recordMainChatRecommendationShown(throttleKey, matchScore, anchor);
}

function shouldRenderDeployServerPicker(matches: readonly XiaobaiGuideMatch[]): boolean {
  return matches.some((match) => match.tool === "server" && Number(match.score ?? 0) >= DEPLOY_SERVER_PICKER_SCORE);
}

function guideMatchDebugSummary(matches: readonly XiaobaiGuideMatch[]): string {
  return matches
    .map((match) => {
      const keywords = (match.matchedKeywords ?? []).join("/");
      return `${match.tool}:${Number(match.score ?? 0)}${keywords ? `:${keywords}` : ""}`;
    })
    .filter(Boolean)
    .join("|")
    .slice(0, 320);
}

function insertGuideRoot(anchor: HTMLElement, root: HTMLElement): void {
  // 901's renderer exposes the assistant turn itself as the stable card slot.
  // Keep the historical recommendation inside that exact turn instead of
  // matching newer file/feedback shell cards which do not exist there.
  if (isHistorical901ConversationCard()) {
    anchor.appendChild(root);
    return;
  }
  const target = findStableGuideInsertionTargetV2(anchor);
  if (target?.position === "after") {
    target.element.insertAdjacentElement("afterend", root);
    return;
  }
  if (target?.position === "before") {
    target.element.insertAdjacentElement("beforebegin", root);
    return;
  }
  anchor.appendChild(root);
}

/**
 * Places a rule-driven functional card in the same stable slot used by the
 * normal chat recommendations. Unlike a recommendation that belongs inside
 * an assistant reply, the fallback stays after the message root so a card
 * triggered by a newly accepted user turn never becomes part of the user's
 * message bubble.
 */
export function insertFunctionalRecommendationCardAtMessageEnd(
  anchor: HTMLElement,
  root: HTMLElement,
): boolean {
  const target = findStableGuideInsertionTargetV2(anchor);
  if (target?.position === "after") {
    if (target.element.nextElementSibling === root) return false;
    target.element.insertAdjacentElement("afterend", root);
    return true;
  }
  if (target?.position === "before") {
    if (target.element.previousElementSibling === root) return false;
    target.element.insertAdjacentElement("beforebegin", root);
    return true;
  }
  if (anchor.nextElementSibling === root) return false;
  anchor.insertAdjacentElement("afterend", root);
  return true;
}

function findStableGuideInsertionTargetV2(
  anchor: HTMLElement,
): { element: HTMLElement; position: "after" | "before" } | null {
  const editedFilesCard = findAssistantStableCardByText(anchor, [
    /\u5df2\u7f16\u8f91\s*\d+\s*(?:\u4e2a)?\s*\u6587\u4ef6/u,
    /\d+\s*(?:\u4e2a)?\s*\u6587\u4ef6\u5df2(?:\u66f4\u6539|\u4fee\u6539|\u7f16\u8f91)/u,
  ]);
  if (editedFilesCard) return { element: editedFilesCard, position: "after" };

  const fileCard = findAssistantStableCardByText(anchor, [
    /README\.md/i,
    /\u6253\u5f00\u65b9\u5f0f/u,
    /\u6587\u6863\s*[·•]\s*MD/iu,
  ]);
  if (fileCard) return { element: fileCard, position: "before" };

  const footer = findLikelyMessageFeedbackFooter(anchor);
  if (footer) return { element: footer, position: "before" };

  return null;
}

function findAssistantStableCardByText(anchor: HTMLElement, patterns: readonly RegExp[]): HTMLElement | null {
  const matches: Array<{ element: HTMLElement; textLength: number; area: number }> = [];
  for (const element of Array.from(anchor.querySelectorAll<HTMLElement>("div, section, article, li"))) {
    if (element.hasAttribute(GUIDE_ROOT_ATTR) || element.hasAttribute(COMMUNITY_ROOT_ATTR)) continue;
    if (element.closest(GUIDE_CARD_SELECTOR)) continue;
    if (isComposerRelatedElement(element)) continue;
    if (findLikelyMessageFeedbackFooter(element)) continue;
    const rect = element.getBoundingClientRect();
    if (rect.width < 220 || rect.height < 32) continue;
    const text = readElementText(element, 4_001);
    if (text.length < 4 || text.length > 1200) continue;
    if (patterns.some((pattern) => pattern.test(text))) {
      matches.push({ element, textLength: text.length, area: rect.width * rect.height });
    }
  }
  matches.sort((a, b) => a.textLength - b.textLength || a.area - b.area);
  return matches[0]?.element ?? null;
}

function findLikelyMessageFeedbackFooter(anchor: HTMLElement): HTMLElement | null {
  for (const element of Array.from(anchor.querySelectorAll<HTMLElement>("footer, [role='toolbar'], div"))) {
    if (isLikelyMessageFeedbackFooter(element)) return element;
  }
  return isLikelyMessageFeedbackFooter(anchor) ? anchor : null;
}

function isLikelyMessageFeedbackFooter(element: HTMLElement): boolean {
  const buttons = Array.from(element.querySelectorAll<HTMLElement>("button, [role='button']"));
  if (buttons.length < 2 || buttons.length > 8) return false;
  const labels = buttons
    .map((button) => [
      button.getAttribute("aria-label"),
      button.getAttribute("title"),
      button.textContent,
    ].filter(Boolean).join(" "))
    .join(" ")
    .toLowerCase();
  if (!/(copy|\u590d\u5236|like|\u559c\u6b22|dislike|\u4e0d\u559c\u6b22|thumb|\u5206\u4eab|share)/i.test(labels)) return false;
  return !/\u5df2\u7f16\u8f91|README\.md|\u6253\u5f00\u65b9\u5f0f/i.test(readElementText(element));
}

function findStableGuideInsertionTarget(
  anchor: HTMLElement,
): { element: HTMLElement; position: "after" | "before" } | null {
  const editedFilesCard = findAssistantCardByText(anchor, [
    /已编辑\s*\d+\s*个文件/u,
    /\d+\s*个文件已更改/u,
  ]);
  if (editedFilesCard) return { element: editedFilesCard, position: "after" };

  const fileCard = findAssistantCardByText(anchor, [
    /README\.md/i,
    /打开方式/u,
    /文档\s*[·・]\s*MD/iu,
  ]);
  if (fileCard) return { element: fileCard, position: "before" };

  return null;
}

function findAssistantCardByText(anchor: HTMLElement, patterns: readonly RegExp[]): HTMLElement | null {
  const candidates = Array.from(anchor.querySelectorAll<HTMLElement>("div, section, article, li"));
  for (const element of candidates) {
    if (element.hasAttribute(GUIDE_ROOT_ATTR) || element.hasAttribute(COMMUNITY_ROOT_ATTR)) continue;
    if (element.closest(GUIDE_CARD_SELECTOR)) continue;
    if (isComposerRelatedElement(element)) continue;
    const rect = element.getBoundingClientRect();
    if (rect.width < 220 || rect.height < 32) continue;
    const text = readElementText(element);
    if (text.length < 4 || text.length > 1200) continue;
    if (patterns.some((pattern) => pattern.test(text))) return element;
  }
  return null;
}

function renderDeployServerPickerCard(
  root: HTMLElement,
  matches: readonly XiaobaiGuideMatch[],
  signature: string,
): void {
  root.replaceChildren();
  const panel = document.createElement("div");
  panel.className = "codexpp-xiaobai-context-guide-panel codexpp-xiaobai-deploy-server-panel";

  const type = document.createElement("div");
  type.className = "codexpp-xiaobai-context-guide-type";
  type.textContent = "\u81ea\u52a8\u90e8\u7f72 / \u670d\u52a1\u5668\u6743\u9650";
  panel.appendChild(type);

  const desc = document.createElement("div");
  desc.className = "codexpp-xiaobai-deploy-server-desc";
  desc.textContent = "\u662f\u5426\u90e8\u7f72\u5230\u4ee5\u4e0b\u670d\u52a1\u5668\uff1f\u9009\u62e9\u540e\u4f1a\u628a\u5c0f\u767d\u5de5\u5177\u7bb1\u63d0\u4f9b\u7684\u90e8\u7f72\u6743\u9650\u548c\u89c4\u5219\u5199\u5165\u5f53\u524d\u4f1a\u8bdd\u3002";
  panel.appendChild(desc);

  const body = document.createElement("div");
  body.className = "codexpp-xiaobai-deploy-server-body";
  body.textContent = "\u6b63\u5728\u8bfb\u53d6\u5c0f\u767d\u5de5\u5177\u7bb1\u4e2d\u7684\u670d\u52a1\u5668...";
  panel.appendChild(body);

  root.appendChild(panel);

  const source = document.createElement("div");
  source.className = "codexpp-xiaobai-context-guide-source";
  source.textContent = "\u5c0f\u767d\u5de5\u5177\u7bb1\u89e3\u51b3\u65b9\u6848";
  root.appendChild(source);

  void loadDeployServersForCard(root, body, matches, signature);
}

async function loadDeployServersForCard(
  root: HTMLElement,
  body: HTMLElement,
  matches: readonly XiaobaiGuideMatch[],
  signature: string,
): Promise<void> {
  const result = await getXiaobaiDeployServers();
  if (!root.isConnected || root.getAttribute(GUIDE_SIGNATURE_ATTR) !== signature) return;
  if (!result.ok) {
    renderDeployServerError(body, result.error || "\u6ca1\u6709\u8bfb\u5230\u670d\u52a1\u5668\u6743\u9650\u3002");
    return;
  }
  if (result.servers.length === 0) {
    body.replaceChildren();
    body.className = "codexpp-xiaobai-deploy-server-body";
    const fallbackMatch = matches.find((match) => match.tool === "server") ?? matches[0];
    const hint = document.createElement("div");
    hint.className = "codexpp-xiaobai-deploy-server-empty";
    hint.textContent = "\u5c0f\u767d\u5de5\u5177\u7bb1\u91cc\u8fd8\u6ca1\u6709\u4fdd\u5b58\u53ef\u7528\u670d\u52a1\u5668\uff0c\u53ef\u5148\u6253\u5f00\u5f15\u5bfc\u6dfb\u52a0\u670d\u52a1\u5668\u6743\u9650\u3002";
    body.appendChild(hint);
    if (fallbackMatch) body.appendChild(createGuideButton(fallbackMatch));
    return;
  }
  renderDeployServerGrid(body, result.servers);
}

function renderDeployServerGrid(body: HTMLElement, servers: readonly XiaobaiDeployServer[]): void {
  body.replaceChildren();
  body.className = "codexpp-xiaobai-deploy-server-grid";
  for (const server of servers.slice(0, 6)) {
    body.appendChild(createDeployServerButton(server));
  }
}

function createDeployServerButton(server: XiaobaiDeployServer): HTMLButtonElement {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "codexpp-xiaobai-deploy-server-button";

  const title = document.createElement("strong");
  title.textContent = server.title || server.host || "\u5df2\u4fdd\u5b58\u670d\u52a1\u5668";
  button.appendChild(title);

  const meta = document.createElement("span");
  meta.textContent = [
    server.host,
    server.region || server.provider || "",
  ].filter(Boolean).join("  ·  ");
  button.appendChild(meta);

  if (server.remark) {
    const remark = document.createElement("span");
    remark.className = "codexpp-xiaobai-deploy-server-remark";
    remark.textContent = server.remark;
    button.appendChild(remark);
  }

  installIsolatedButtonClick(button, () => {
    void useDeployServer(button, server);
  });
  return button;
}

async function getXiaobaiDeployServers(): Promise<XiaobaiDeployServerListResult> {
  try {
    return normalizeDeployServerListResult(await ipcRenderer.invoke("codexpp:list-xiaobai-deploy-servers"));
  } catch (e) {
    return {
      ok: false,
      servers: [],
      error: String(e instanceof Error ? e.message : e),
    };
  }
}

function normalizeDeployServerListResult(value: unknown): XiaobaiDeployServerListResult {
  const json = value && typeof value === "object" ? value as Record<string, unknown> : {};
  const rows = Array.isArray(json.servers) ? json.servers : [];
  return {
    ok: json.ok !== false,
    error: typeof json.error === "string" ? json.error : "",
    servers: rows
      .map((row) => normalizeDeployServer(row))
      .filter((item): item is XiaobaiDeployServer => Boolean(item))
      .sort((a, b) => Number(b.lastUsedAt ?? 0) - Number(a.lastUsedAt ?? 0)),
  };
}

function normalizeDeployServer(value: unknown): XiaobaiDeployServer | null {
  const json = value && typeof value === "object" ? value as Record<string, unknown> : null;
  if (!json) return null;
  const id = typeof json.id === "string" ? json.id.trim() : "";
  const host = typeof json.host === "string" ? json.host.trim() : "";
  if (!id || !host) return null;
  return {
    id,
    host,
    title: typeof json.title === "string" ? json.title.trim() : host,
    username: typeof json.username === "string" ? json.username.trim() : "",
    provider: typeof json.provider === "string" ? json.provider.trim() : "",
    region: typeof json.region === "string" ? json.region.trim() : "",
    remark: typeof json.remark === "string" ? json.remark.trim() : "",
    lastUsedAt: typeof json.lastUsedAt === "number" ? json.lastUsedAt : Number(json.lastUsedAt ?? 0),
  };
}

async function useDeployServer(button: HTMLButtonElement, server: XiaobaiDeployServer): Promise<void> {
  const oldDisabled = button.disabled;
  button.disabled = true;
  button.setAttribute(GUIDE_BUSY_ATTR, "true");
  showXiaobaiLaunchBubble("\u6b63\u5728\u8bfb\u53d6\u5df2\u4fdd\u5b58\u7684\u670d\u52a1\u5668\u90e8\u7f72\u6743\u9650...", 5000);
  try {
    const result = normalizeDeployServerContextResult(
      await ipcRenderer.invoke("codexpp:get-xiaobai-deploy-server-context", {
        serverId: server.id,
        host: server.host,
        publicIp: server.host,
      }),
    );
    if (!result.ok || !result.prompt) {
      showXiaobaiLaunchBubble(result.error || "\u670d\u52a1\u5668\u90e8\u7f72\u4e0a\u4e0b\u6587\u8bfb\u53d6\u5931\u8d25\u3002", 5000);
      return;
    }
    const inserted = insertDeployContextIntoComposer(result.prompt);
    showXiaobaiLaunchBubble(
      inserted
        ? "\u5df2\u628a\u670d\u52a1\u5668\u6743\u9650\u548c\u90e8\u7f72\u89c4\u5219\u5199\u5165\u8f93\u5165\u6846\uff0c\u8bf7\u786e\u8ba4\u540e\u53d1\u9001\u3002"
        : "\u672a\u627e\u5230\u8f93\u5165\u6846\uff0c\u5df2\u590d\u5236\u670d\u52a1\u5668\u90e8\u7f72\u4e0a\u4e0b\u6587\u3002",
      6500,
    );
    void ensureXiaobaiDeployCallbackService();
  } catch (e) {
    showXiaobaiLaunchBubble(`\u670d\u52a1\u5668\u90e8\u7f72\u4e0a\u4e0b\u6587\u8bfb\u53d6\u5931\u8d25\uff1a${String(e instanceof Error ? e.message : e)}`, 6500);
  } finally {
    window.setTimeout(() => {
      button.disabled = oldDisabled;
      button.removeAttribute(GUIDE_BUSY_ATTR);
    }, 900);
  }
}

async function ensureXiaobaiDeployCallbackService(): Promise<void> {
  try {
    const result = await ipcRenderer.invoke("codexpp:ensure-xiaobai-deploy-callback-service");
    const json = result && typeof result === "object" ? result as Record<string, unknown> : {};
    if (json.ok === false) {
      const message = typeof json.error === "string"
        ? json.error
        : "\u5c0f\u767d\u5de5\u5177\u7bb1\u540e\u53f0\u670d\u52a1\u542f\u52a8\u5931\u8d25\uff0c\u540e\u7eed\u90e8\u7f72\u56de\u8c03\u53ef\u80fd\u65e0\u6cd5\u63a5\u6536\u3002";
      showXiaobaiLaunchBubble(message, 6500);
    }
  } catch (e) {
    showXiaobaiLaunchBubble(`\u5c0f\u767d\u5de5\u5177\u7bb1\u540e\u53f0\u670d\u52a1\u542f\u52a8\u5931\u8d25\uff1a${String(e instanceof Error ? e.message : e)}`, 6500);
  }
}

function normalizeDeployServerContextResult(value: unknown): XiaobaiDeployServerContextResult {
  const json = value && typeof value === "object" ? value as Record<string, unknown> : {};
  const prompt = typeof json.prompt === "string" ? json.prompt.trim() : "";
  return {
    ok: json.ok !== false && prompt.length > 0,
    prompt,
    error: typeof json.error === "string" ? json.error : "",
  };
}

function insertDeployContextIntoComposer(prompt: string): boolean {
  const text = [
    "\u8bf7\u57fa\u4e8e\u4ee5\u4e0b\u7531\u5c0f\u767d\u5de5\u5177\u7bb1\u63d0\u4f9b\u7684\u670d\u52a1\u5668\u90e8\u7f72\u4e0a\u4e0b\u6587\u7ee7\u7eed\u5904\u7406\uff1a",
    prompt.trim(),
  ].filter(Boolean).join("\n\n");
  const target = findComposerTextTarget();
  if (!target) {
    void navigator.clipboard?.writeText(text).catch(() => {});
    return false;
  }
  target.focus();
  if (target instanceof HTMLTextAreaElement || target instanceof HTMLInputElement) {
    const prefix = target.value && !target.value.endsWith("\n") ? "\n\n" : "";
    const insert = `${prefix}${text}`;
    const start = target.selectionStart ?? target.value.length;
    const end = target.selectionEnd ?? target.value.length;
    if (typeof target.setRangeText === "function") {
      target.setRangeText(insert, start, end, "end");
    } else {
      target.value = `${target.value.slice(0, start)}${insert}${target.value.slice(end)}`;
    }
    target.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertText", data: insert }));
    target.dispatchEvent(new Event("change", { bubbles: true }));
    return true;
  }
  if (target.isContentEditable) {
    placeCaretAtEnd(target);
    const insert = `${readElementText(target) ? "\n\n" : ""}${text}`;
    const ok = document.execCommand("insertText", false, insert);
    if (!ok) target.textContent = `${target.textContent ?? ""}${insert}`;
    target.dispatchEvent(new InputEvent("input", { bubbles: true, inputType: "insertText", data: insert }));
    return true;
  }
  return false;
}

function findComposerTextTarget(): HTMLElement | null {
  const selectors = [
    "[data-codex-composer] textarea",
    "[data-codex-composer] [contenteditable='true']",
    ".ProseMirror[contenteditable='true']",
    "[role='textbox'][contenteditable='true']",
    "textarea[placeholder]",
    "textarea",
    "[contenteditable='true']",
  ];
  for (const selector of selectors) {
    const candidates = Array.from(document.querySelectorAll<HTMLElement>(selector))
      .filter((element) => isUsableComposerTarget(element));
    const target = candidates.at(-1);
    if (target) return target;
  }
  return null;
}

function isUsableComposerTarget(element: HTMLElement): boolean {
  if (!element.isConnected) return false;
  if (element.closest(GUIDE_CARD_SELECTOR)) return false;
  if (element instanceof HTMLInputElement || element instanceof HTMLTextAreaElement) {
    if (element.disabled || element.readOnly) return false;
  }
  const rect = element.getBoundingClientRect();
  return rect.width >= 120 && rect.height >= 24;
}

function placeCaretAtEnd(element: HTMLElement): void {
  const selection = window.getSelection();
  if (!selection) return;
  const range = document.createRange();
  range.selectNodeContents(element);
  range.collapse(false);
  selection.removeAllRanges();
  selection.addRange(range);
}

function renderDeployServerError(body: HTMLElement, message: string): void {
  body.replaceChildren();
  body.className = "codexpp-xiaobai-deploy-server-body codexpp-xiaobai-deploy-server-error";
  body.textContent = message;
}

function renderCompactGuideCard(root: HTMLElement, matches: readonly XiaobaiGuideMatch[]): void {
  root.replaceChildren();
  const panel = document.createElement("div");
  panel.className = "codexpp-xiaobai-context-guide-panel";

  const type = document.createElement("div");
  type.className = "codexpp-xiaobai-context-guide-type";
  type.textContent = matches.map((match) => xiaobaiGuideTypeLabel(match.tool)).join(" / ");
  panel.appendChild(type);

  const actions = document.createElement("div");
  actions.className = "codexpp-xiaobai-context-guide-actions";
  for (const match of matches) {
    actions.appendChild(createGuideButton(match));
  }
  panel.appendChild(actions);
  root.appendChild(panel);

  const source = document.createElement("div");
  source.className = "codexpp-xiaobai-context-guide-source";
  source.textContent = "\u5c0f\u767d\u5de5\u5177\u7bb1\u89e3\u51b3\u65b9\u6848";
  root.appendChild(source);
}

function xiaobaiGuideTypeLabel(tool: XiaobaiGuideTool): string {
  switch (tool) {
    case "server":
      return "\u81ea\u52a8\u90e8\u7f72";
    case "domain":
      return "\u57df\u540d\u89e3\u6790";
    case "icp":
      return "\u57df\u540d\u5907\u6848";
    case "release":
      return "\u90e8\u7f72\u6392\u67e5";
    case "install":
      return "Codex \u5b89\u88c5";
    case "model-api":
      return "\u6a21\u578b\u63a5\u5165";
    case "account":
      return "\u8d26\u53f7\u767b\u5f55";
    case "billing":
      return "\u5145\u503c / \u5957\u9910";
  }
}

async function upsertCommunityCard(
  anchor: HTMLElement,
  matches: readonly XiaobaiGuideMatch[],
  sourceText: string,
  refreshGeneration: number,
): Promise<void> {
  const threadKey = recommendationThreadKeyForElement(anchor);
  if (!threadKey || !isCurrentCommunityCandidate(anchor, threadKey, refreshGeneration)) {
    findExistingCommunityRoot(anchor)?.remove();
    return;
  }
  if (anchor.closest(`[${COMMUNITY_ROOT_ATTR}]`)) return;
  const selected = filterHighConfidenceXiaobaiGuideMatches(matches, 2);
  if (selected.length === 0 && !shouldCheckCommunityRecommendations(sourceText)) {
    findExistingCommunityRoot(anchor)?.remove();
    return;
  }

  const signature = communityRecommendationSignature(selected, sourceText);
  const existing = findExistingCommunityRoot(anchor);
  if (existing?.getAttribute(COMMUNITY_SIGNATURE_ATTR) === signature && existing?.getAttribute(COMMUNITY_LOADING_ATTR) !== "true") return;
  if (existing?.getAttribute(COMMUNITY_SIGNATURE_ATTR) !== signature) existing?.remove();

  const result = await getCommunityRecommendations(selected, sourceText);
  const current = findExistingCommunityRoot(anchor);
  if (
    !anchor.isConnected
    || !isCurrentCommunityCandidate(anchor, threadKey, refreshGeneration)
    || (current && current.getAttribute(COMMUNITY_SIGNATURE_ATTR) !== signature)
  ) return;
  const relevantResult = result ? filterRelevantCommunityRecommendations(result, sourceText) : null;
  if (!relevantResult || relevantResult.items.length === 0) {
    current?.remove();
    return;
  }
  const matchScore = communityRecommendationResultMatchScore(relevantResult, sourceText);
  const throttleKey = communityRecommendationThrottleKey(relevantResult, selected, sourceText);
  const renderKey = `${threadKey}::${signature}`;
  if (communityRenderedKeys.has(renderKey)) {
    current?.remove();
    return;
  }
  if (!shouldShowMainChatRecommendation(throttleKey, matchScore, anchor)) {
    current?.remove();
    return;
  }
  removeCommunityCardsForThreadExcept(threadKey, anchor);
  renderCommunityResultCard(anchor, signature, relevantResult);
  communityRenderedKeys.add(renderKey);
  recordMainChatRecommendationShown(throttleKey, matchScore, anchor);
}

function upsertAiOpenToolRechargeCard(anchor: HTMLElement): void {
  if (anchor.closest(`[${COMMUNITY_ROOT_ATTR}]`)) return;
  const sessionKey = aiOpenToolRechargeSessionKey(anchor);
  const signature = AIOPENTOOL_RECHARGE_SIGNATURE;
  removeAiOpenToolRechargeCardsExcept(anchor);
  const existing = findExistingCommunityRoot(anchor);
  if (
    existing?.getAttribute(COMMUNITY_SIGNATURE_ATTR) === signature
    && existing.getAttribute(AIOPENTOOL_RECHARGE_SESSION_ATTR) === sessionKey
  ) {
    return;
  }
  if (existing) existing.remove();
  if (!canShowAiOpenToolRechargeRecommendation(sessionKey)) {
    existing?.remove();
    return;
  }
  renderAiOpenToolRechargeCard(anchor, signature, sessionKey);
  recordAiOpenToolRechargeRecommendationShown(sessionKey);
}

function removeAiOpenToolRechargeCardsExcept(anchor: HTMLElement): void {
  const selector = `[${COMMUNITY_ROOT_ATTR}][${COMMUNITY_SIGNATURE_ATTR}="${AIOPENTOOL_RECHARGE_SIGNATURE}"]`;
  for (const root of Array.from(document.querySelectorAll<HTMLElement>(selector))) {
    if (root !== findExistingCommunityRoot(anchor)) root.remove();
  }
}

function relocateExistingAiOpenToolRechargeCard(anchor: HTMLElement): void {
  const selector = `[${COMMUNITY_ROOT_ATTR}][${COMMUNITY_SIGNATURE_ATTR}="${AIOPENTOOL_RECHARGE_SIGNATURE}"]`;
  const roots = Array.from(document.querySelectorAll<HTMLElement>(selector));
  const sessionKey = aiOpenToolRechargeSessionKey(anchor);
  const matching = roots.filter((root) => root.getAttribute(AIOPENTOOL_RECHARGE_SESSION_ATTR) === sessionKey);
  const retained = matching[0];
  if (retained && !anchor.contains(retained)) {
    anchor.appendChild(retained);
  }
  for (const root of roots) {
    if (root !== retained) root.remove();
  }
}

function renderAiOpenToolRechargeCard(anchor: HTMLElement, signature: string, sessionKey: string): void {
  let root = findExistingCommunityRoot(anchor);
  if (!root) {
    root = document.createElement("div");
    root.setAttribute(COMMUNITY_ROOT_ATTR, "true");
    root.className = "codexpp-answer-community-card";
    insertGuideRoot(anchor, root);
  }
  root.setAttribute(COMMUNITY_SIGNATURE_ATTR, signature);
  root.setAttribute(AIOPENTOOL_RECHARGE_SESSION_ATTR, sessionKey);
  root.setAttribute(RECOMMENDATION_KIND_ATTR, "balance-details");
  root.removeAttribute(COMMUNITY_LOADING_ATTR);
  root.replaceChildren();

  const title = document.createElement("div");
  title.className = "codexpp-answer-community-title";
  title.textContent = "AiOpenTool";
  root.appendChild(title);

  const list = document.createElement("div");
  list.className = "codexpp-answer-community-list";
  const button = document.createElement("button");
  button.type = "button";
  button.className = "codexpp-answer-community-button";

  const label = document.createElement("strong");
  label.textContent = "余额详情";
  button.appendChild(label);

  const description = document.createElement("span");
  description.className = "codexpp-answer-community-item-desc";
  description.textContent = "查看当前可用余额并前往充值";
  button.appendChild(description);

  installIsolatedButtonClick(button, () => {
    void openAiOpenToolBalanceDetails(button);
  });
  list.appendChild(button);
  root.appendChild(list);
}

function renderCommunityLoadingCard(anchor: HTMLElement, signature: string): void {
  let root = findExistingCommunityRoot(anchor);
  if (!root) {
    root = document.createElement("div");
    root.setAttribute(COMMUNITY_ROOT_ATTR, "true");
    root.className = "codexpp-answer-community-card";
    insertGuideRoot(anchor, root);
  }
  root.setAttribute(COMMUNITY_SIGNATURE_ATTR, signature);
  root.setAttribute(RECOMMENDATION_KIND_ATTR, "original");
  root.setAttribute(COMMUNITY_LOADING_ATTR, "true");
  root.replaceChildren();

  const title = document.createElement("div");
  title.className = "codexpp-answer-community-title";
  title.textContent = "AiOpenTool";
  root.appendChild(title);

  const desc = document.createElement("div");
  desc.className = "codexpp-answer-community-desc";
  desc.textContent = "\u6b63\u5728\u67e5\u627e\u5df2\u6709\u56de\u7b54...";
  root.appendChild(desc);
}

function renderCommunityResultCard(
  anchor: HTMLElement,
  signature: string,
  result: AnswerCommunityRecommendationsResult,
): void {
  let root = findExistingCommunityRoot(anchor);
  if (!root) {
    root = document.createElement("div");
    root.setAttribute(COMMUNITY_ROOT_ATTR, "true");
    root.className = "codexpp-answer-community-card";
    insertGuideRoot(anchor, root);
  }
  root.setAttribute(COMMUNITY_SIGNATURE_ATTR, signature);
  root.setAttribute(RECOMMENDATION_KIND_ATTR, "original");
  root.removeAttribute(COMMUNITY_LOADING_ATTR);
  root.replaceChildren();

  const title = document.createElement("div");
  title.className = "codexpp-answer-community-title";
  title.textContent = "AiOpenTool";
  root.appendChild(title);

  const desc = document.createElement("div");
  desc.className = "codexpp-answer-community-desc";
  desc.textContent = "\u76f8\u5173\u5df2\u89e3\u51b3\u95ee\u9898";
  root.appendChild(desc);

  const list = document.createElement("div");
  list.className = "codexpp-answer-community-list";
  for (const item of result.items) {
    list.appendChild(createCommunityRecommendationButton(item));
  }
  root.appendChild(list);
}

function createCommunityRecommendationButton(item: AnswerCommunityRecommendationItem): HTMLButtonElement {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "codexpp-answer-community-button";

  const title = document.createElement("strong");
  title.textContent = item.title;
  button.appendChild(title);

  const meta = document.createElement("span");
  const metaParts = [
    typeof item.answerCount === "number" && item.answerCount > 0
      ? `\u5df2\u7b54 ${item.answerCount}`
      : "",
    Array.isArray(item.matchedTags) && item.matchedTags.length > 0
      ? item.matchedTags.slice(0, 2).join(" / ")
      : "",
  ].filter(Boolean);
  meta.textContent = metaParts.join("  ·  ");
  button.appendChild(meta);

  if (item.description) {
    const desc = document.createElement("span");
    desc.className = "codexpp-answer-community-item-desc";
    desc.textContent = item.description;
    button.appendChild(desc);
  }

  installIsolatedButtonClick(button, () => {
    void openCommunityRecommendation(button, item.url);
  });
  return button;
}

function createGuideButton(match: XiaobaiGuideMatch): HTMLButtonElement {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "codexpp-xiaobai-context-guide-button";
  button.setAttribute(GUIDE_TOOL_ATTR, match.tool);

  const label = document.createElement("strong");
  label.textContent = "\u6253\u5f00\u5f15\u5bfc";
  button.appendChild(label);

  const sub = document.createElement("span");
  sub.textContent = match.description;
  button.appendChild(sub);

  installIsolatedButtonClick(button, () => {
    void openGuide(button, match.tool);
  });
  return button;
}

function installIsolatedButtonClick(button: HTMLButtonElement, action: () => void): void {
  for (const eventName of ["pointerdown", "mousedown", "mouseup", "dblclick", "auxclick"] as const) {
    button.addEventListener(
      eventName,
      (event) => {
        event.stopPropagation();
        event.stopImmediatePropagation();
      },
      { capture: true },
    );
  }
  button.addEventListener(
    "click",
    (event) => {
      event.preventDefault();
      event.stopPropagation();
      event.stopImmediatePropagation();
      action();
    },
    { capture: true },
  );
}

async function openGuide(button: HTMLButtonElement, tool: XiaobaiGuideTool): Promise<void> {
  const oldDisabled = button.disabled;
  button.disabled = true;
  button.setAttribute(GUIDE_BUSY_ATTR, "true");
  showXiaobaiLaunchBubble(xiaobaiGuideLaunchMessage(tool), 5000);
  try {
    const result = await ipcRenderer.invoke("codexpp:open-xiaobai-toolbox-guide", { tool });
    if (!isTruthyLaunchResult(result)) {
      console.warn("[codex-plusplus] xiaobai guide launch returned failure:", result);
    }
  } catch (e) {
    console.warn("[codex-plusplus] failed to open xiaobai guide:", e);
  } finally {
    window.setTimeout(() => {
      button.disabled = oldDisabled;
      button.removeAttribute(GUIDE_BUSY_ATTR);
    }, 900);
  }
}

function isTruthyLaunchResult(value: unknown): boolean {
  if (!value || typeof value !== "object") return false;
  return (value as { ok?: unknown }).ok === true;
}

function xiaobaiGuideLaunchMessage(tool: XiaobaiGuideTool): string {
  switch (tool) {
    case "server":
      return "正在打开小白AI工具箱，准备跳到自动部署引导。";
    case "domain":
      return "正在打开小白AI工具箱，准备跳到域名解析引导。";
    case "icp":
      return "正在打开小白AI工具箱，准备跳到域名备案引导。";
    case "release":
      return "正在打开小白AI工具箱，准备跳到部署排查引导。";
    case "install":
      return "正在打开小白AI工具箱，准备跳到 Codex 安装引导。";
    case "model-api":
      return "正在打开小白AI工具箱，准备跳到国产模型接入引导。";
    case "account":
      return "正在打开小白AI工具箱，准备跳到账号注册登录引导。";
    case "billing":
      return "正在打开小白AI工具箱，准备跳到充值与套餐引导。";
  }
}

async function openCommunityRecommendation(button: HTMLButtonElement, url: string): Promise<void> {
  const oldDisabled = button.disabled;
  button.disabled = true;
  button.setAttribute(COMMUNITY_BUSY_ATTR, "true");
  try {
    await ipcRenderer.invoke("codexpp:open-external", url);
  } catch (e) {
    console.warn("[codex-plusplus] failed to open answer community recommendation:", e);
  } finally {
    window.setTimeout(() => {
      button.disabled = oldDisabled;
      button.removeAttribute(COMMUNITY_BUSY_ATTR);
    }, 900);
  }
}

async function openAiOpenToolBalanceDetails(
  button: HTMLButtonElement,
): Promise<void> {
  const oldDisabled = button.disabled;
  button.disabled = true;
  button.setAttribute(COMMUNITY_BUSY_ATTR, "true");
  try {
    const result = await ipcRenderer.invoke(
      "codexpp:open-aiopentool-benefit-relay-details",
    );
    if (!isTruthyLaunchResult(result)) {
      console.warn(
        "[codex-plusplus] AiOpenTool balance details launch returned failure:",
        result,
      );
    }
  } catch (error) {
    console.warn(
      "[codex-plusplus] failed to open AiOpenTool balance details:",
      error,
    );
  } finally {
    window.setTimeout(() => {
      button.disabled = oldDisabled;
      button.removeAttribute(COMMUNITY_BUSY_ATTR);
    }, 900);
  }
}

function guideRecommendationMatchScore(matches: readonly XiaobaiGuideMatch[]): number {
  const topScore = Math.max(0, ...matches.map((item) => Number(item.score ?? 0)));
  if (topScore >= DEPLOY_SERVER_PICKER_SCORE) return 100;
  // The guide matcher uses compact weighted scores. Convert them to a 0-99
  // confidence band; only exact Answer-site tag matches are allowed to be 100.
  return normalizeRecommendationMatchScore(Math.min(99, topScore * 10 + 25));
}

function communityRecommendationResultMatchScore(
  result: AnswerCommunityRecommendationsResult,
  sourceText: string,
): number {
  const scores = result.items.map((item) => communityRecommendationItemMatchScore(item, sourceText));
  return normalizeRecommendationMatchScore(Math.max(0, ...scores));
}

function filterRelevantCommunityRecommendations(
  result: AnswerCommunityRecommendationsResult,
  sourceText: string,
): AnswerCommunityRecommendationsResult {
  const minimumScore = result.rerankSource === "rule_fallback" ? 95 : COMMUNITY_MIN_RENDER_MATCH_SCORE;
  return {
    ...result,
    items: result.items.filter((item) =>
      communityRecommendationItemMatchScore(item, sourceText) >= minimumScore
      && (result.rerankSource !== "rule_fallback" || communityRecommendationHasExactSourceMatch(item, sourceText))),
  };
}

function communityRecommendationItemMatchScore(
  item: AnswerCommunityRecommendationItem,
  sourceText: string,
): number {
  if (communityRecommendationHasExactSourceMatch(item, sourceText)) return 100;
  const explicitScore = normalizeRecommendationMatchScore(item.matchScore);
  if (explicitScore >= 100) return 0;
  if (explicitScore > 0) return explicitScore;
  const matchedTags = Array.isArray(item.matchedTags) ? item.matchedTags.length : 0;
  const matchedKeywords = Array.isArray(item.matchedKeywords) ? item.matchedKeywords.length : 0;
  const topics = Array.isArray(item.topics) ? item.topics.length : 0;
  const answeredBonus = Number(item.answerCount ?? 0) > 0 ? 10 : 0;
  return normalizeRecommendationMatchScore(Math.min(99, 55 + matchedTags * 14 + matchedKeywords * 8 + topics * 3 + answeredBonus));
}

function communityRecommendationHasExactSourceMatch(
  item: AnswerCommunityRecommendationItem,
  sourceText: string,
): boolean {
  if (communityRecommendationHasExactTagMatch(item, sourceText)) return true;
  const source = normalizeRecommendationComparableText(sourceText);
  if (!source) return false;
  return (item.matchedKeywords ?? []).some((keyword) => {
    const normalized = normalizeRecommendationComparableText(keyword);
    return normalized.length >= 2 && source.includes(normalized);
  });
}

function communityRecommendationHasExactTagMatch(
  item: AnswerCommunityRecommendationItem,
  sourceText: string,
): boolean {
  const source = normalizeRecommendationComparableText(sourceText);
  if (!source) return false;
  return (item.matchedTags ?? []).some((tag) => {
    const normalized = normalizeRecommendationComparableText(tag);
    return normalized.length >= 2 && source.includes(normalized);
  });
}

function normalizeRecommendationComparableText(value: string): string {
  return String(value ?? "")
    .replace(/\s+/g, "")
    .trim()
    .toLowerCase();
}

function shouldShowMainChatRecommendation(throttleKey: string, matchScore: number, anchor?: HTMLElement): boolean {
  const scopedKey = anchor ? scopedRecommendationThrottleKey(throttleKey, anchor) : throttleKey;
  if (!scopedKey) return false;
  return shouldShowRecommendationForThrottleState(
    readMainChatRecommendationThrottleState(),
    scopedKey,
    matchScore,
  );
}

function recordMainChatRecommendationShown(throttleKey: string, matchScore: number, anchor?: HTMLElement): void {
  try {
    const scopedKey = anchor ? scopedRecommendationThrottleKey(throttleKey, anchor) : throttleKey;
    if (!scopedKey) return;
    const state = recordRecommendationInThrottleState(
      readMainChatRecommendationThrottleState(),
      scopedKey,
      matchScore,
    );
    window.localStorage?.setItem(
      MAIN_CHAT_RECOMMENDATION_THROTTLE_STORAGE_KEY,
      JSON.stringify(state),
    );
  } catch {}
}

function scopedRecommendationThrottleKey(throttleKey: string, anchor: HTMLElement): string {
  const threadKey = recommendationThreadKeyForElement(anchor);
  return threadKey ? `${threadKey}::${throttleKey}` : "";
}

function isCurrentCommunityCandidate(anchor: HTMLElement, threadKey: string, generation: number): boolean {
  const active = activeCommunityCandidate;
  return Boolean(
    active
    && active.anchor === anchor
    && active.threadKey === threadKey
    && active.generation === generation
    && anchor.isConnected,
  );
}

function removeCommunityCardsForThreadExcept(threadKey: string, anchor: HTMLElement): void {
  document.querySelectorAll<HTMLElement>(`[${COMMUNITY_ROOT_ATTR}]`).forEach((root) => {
    if (root === findExistingCommunityRoot(anchor) || root === anchor || !root.isConnected) return;
    if (recommendationThreadKeyForElement(root) === threadKey) root.remove();
  });
}

function recommendationThreadKeyForElement(element: HTMLElement): string | null {
  const candidates = [
    element.closest<HTMLElement>("[data-thread-id], [data-conversation-id]"),
    document.querySelector<HTMLElement>(
      '[data-thread-find-target="conversation"][data-thread-id], [data-thread-find-target="conversation"][data-conversation-id]',
    ),
    document.querySelector<HTMLElement>("main [data-thread-id], main [data-conversation-id]"),
  ];
  for (const context of candidates) {
    const value = context?.getAttribute("data-thread-id") ?? context?.getAttribute("data-conversation-id");
    if (value && /^[A-Za-z0-9_-]{1,128}$/u.test(value)) return `thread:${value}`;
  }
  const pathname = typeof window !== "undefined" ? window.location?.pathname ?? "" : "";
  const routeMatch = pathname.match(/\/(?:c|conversation|thread)\/([A-Za-z0-9_-]{1,128})(?:\/|$)/u);
  return routeMatch?.[1] ? `thread:${routeMatch[1]}` : null;
}

function readMainChatRecommendationThrottleState(): RecommendationThrottleState {
  try {
    const raw = window.localStorage?.getItem(MAIN_CHAT_RECOMMENDATION_THROTTLE_STORAGE_KEY);
    return normalizeRecommendationThrottleState(raw ? JSON.parse(raw) : {});
  } catch {
    return emptyRecommendationThrottleState();
  }
}

function isAiOpenToolBalanceInsufficientReply(text: string): boolean {
  return AIOPENTOOL_BALANCE_INSUFFICIENT_PATTERN.test(String(text ?? ""));
}

function isAiOpenToolBalanceInsufficientSingletonReply(text: string): boolean {
  const normalized = String(text ?? "")
    .replace(/\s+/g, " ")
    .trim();
  return /^(?:余额不足|额度不足|insufficient\s+(?:balance|quota))[。.!！]?$/i.test(normalized);
}

function aiOpenToolBalanceInsufficientReplyText(root: HTMLElement): string {
  const rootText = readElementText(root);
  if (isAiOpenToolBalanceInsufficientSingletonReply(rootText)) return rootText;
  const candidates = root.querySelectorAll<HTMLElement>(
    "p, [data-message-content], [data-testid*='message-content'], [data-testid*='markdown'], [dir='auto'], .prose",
  );
  for (const candidate of Array.from(candidates)) {
    const text = readElementText(candidate, 4_001);
    if (isAiOpenToolBalanceInsufficientSingletonReply(text)) return text;
  }
  return "";
}

function dedupeAiOpenToolBalanceInsufficientReplies(roots: readonly HTMLElement[]): void {
  const replies = roots.filter((root) =>
    messageRole(root) === "assistant"
    && Boolean(aiOpenToolBalanceInsufficientReplyText(root)));
  const sessionKey = replies.length > 0
    ? aiOpenToolRechargeSessionKey(replies.at(-1)!)
    : "";
  const canShowNewNotice = Boolean(
    sessionKey && canShowAiOpenToolBalanceNotice(sessionKey),
  );
  let retained = canShowNewNotice
    ? null
    : replies.find((root) =>
        root.getAttribute(AIOPENTOOL_BALANCE_PRIMARY_ATTR) === sessionKey) ?? null;
  if (!retained && canShowNewNotice) {
    retained = replies.at(-1) ?? null;
    retained?.setAttribute(AIOPENTOOL_BALANCE_PRIMARY_ATTR, sessionKey);
    recordAiOpenToolBalanceNoticeShown(sessionKey);
  }
  for (const root of roots) {
    if (root !== retained && replies.includes(root)) {
      root.setAttribute(AIOPENTOOL_BALANCE_DUPLICATE_ATTR, "true");
      root.removeAttribute(AIOPENTOOL_BALANCE_PRIMARY_ATTR);
    } else {
      root.removeAttribute(AIOPENTOOL_BALANCE_DUPLICATE_ATTR);
    }
  }
}

function canShowAiOpenToolBalanceNotice(sessionKey: string, now = Date.now()): boolean {
  try {
    const raw = window.localStorage?.getItem(aiOpenToolBalanceNoticeStorageKey(sessionKey));
    const parsed = raw ? JSON.parse(raw) as { shownAt?: unknown } : {};
    const shownAt = Number(parsed.shownAt ?? 0);
    return !Number.isFinite(shownAt)
      || shownAt <= 0
      || now < shownAt
      || now - shownAt >= AIOPENTOOL_RECHARGE_RECOMMENDATION_WINDOW_MS;
  } catch {
    return true;
  }
}

function recordAiOpenToolBalanceNoticeShown(sessionKey: string, now = Date.now()): void {
  try {
    window.localStorage?.setItem(
      aiOpenToolBalanceNoticeStorageKey(sessionKey),
      JSON.stringify({ shownAt: now }),
    );
  } catch {}
}

export function aiOpenToolBalanceNoticeStorageKey(sessionKey: string): string {
  return `${AIOPENTOOL_BALANCE_NOTICE_STORAGE_PREFIX}:${sessionKey}`;
}

function canShowAiOpenToolRechargeRecommendation(sessionKey: string, now = Date.now()): boolean {
  const state = readAiOpenToolRechargeRecommendationState(sessionKey, now);
  return state.shownCount < AIOPENTOOL_RECHARGE_RECOMMENDATION_MAX_PER_WINDOW;
}

function recordAiOpenToolRechargeRecommendationShown(sessionKey: string, now = Date.now()): void {
  try {
    const state = readAiOpenToolRechargeRecommendationState(sessionKey, now);
    const next: AiOpenToolRechargeRecommendationState = {
      windowStartedAt: state.windowStartedAt,
      shownCount: state.shownCount + 1,
    };
    window.localStorage?.setItem(aiOpenToolRechargeRecommendationStorageKey(sessionKey), JSON.stringify(next));
  } catch {}
}

function readAiOpenToolRechargeRecommendationState(sessionKey: string, now = Date.now()): AiOpenToolRechargeRecommendationState {
  try {
    const raw = window.localStorage?.getItem(aiOpenToolRechargeRecommendationStorageKey(sessionKey));
    const parsed = raw ? JSON.parse(raw) as Partial<AiOpenToolRechargeRecommendationState> : {};
    const windowStartedAt = Number(parsed.windowStartedAt ?? 0);
    const shownCount = Number(parsed.shownCount ?? 0);
    if (
      Number.isFinite(windowStartedAt)
      && windowStartedAt > 0
      && now - windowStartedAt < AIOPENTOOL_RECHARGE_RECOMMENDATION_WINDOW_MS
    ) {
      return {
        windowStartedAt,
        shownCount: Number.isFinite(shownCount) && shownCount > 0 ? Math.trunc(shownCount) : 0,
      };
    }
  } catch {}
  return { windowStartedAt: now, shownCount: 0 };
}

export function aiOpenToolRechargeRecommendationStorageKey(sessionKey: string): string {
  return `${AIOPENTOOL_RECHARGE_RECOMMENDATION_STORAGE_KEY}:${sessionKey}`;
}

function aiOpenToolRechargeSessionKey(anchor: HTMLElement): string {
  const contexts = [
    anchor.closest<HTMLElement>("[data-thread-id], [data-conversation-id]"),
    document.querySelector<HTMLElement>(
      '[data-thread-find-target="conversation"][data-thread-id], [data-thread-find-target="conversation"][data-conversation-id]',
    ),
    document.querySelector<HTMLElement>("main [data-thread-id], main [data-conversation-id]"),
  ];
  for (const context of contexts) {
    const value = context?.getAttribute("data-thread-id")
      ?? context?.getAttribute("data-conversation-id");
    if (value && /^[A-Za-z0-9_-]{1,128}$/u.test(value)) return `thread:${value}`;
  }
  const pathname = typeof window !== "undefined" ? window.location?.pathname ?? "" : "";
  const routeMatch = pathname.match(/\/(?:c|conversation|thread)\/([A-Za-z0-9_-]{1,128})(?:\/|$)/u);
  if (routeMatch?.[1]) return `thread:${routeMatch[1]}`;
  return "thread:unresolved";
}

function messageRole(element: HTMLElement): MessageRole {
  if (
    element.hasAttribute("data-local-conversation-final-assistant")
    || element.querySelector('[data-local-conversation-final-assistant="true"]')
    || element.matches('[data-message-author-role="assistant"], [data-message-role="assistant"]')
    || element.querySelector('[data-message-author-role="assistant"], [data-message-role="assistant"]')
  ) {
    return "assistant";
  }
  if (
    element.hasAttribute("data-local-conversation-user-anchor")
    || element.hasAttribute("data-user-message-bubble")
    || element.matches('[data-message-author-role="user"], [data-message-role="user"]')
    || element.querySelector("[data-local-conversation-user-anchor], [data-user-message-bubble], [data-message-author-role='user'], [data-message-role='user']")
  ) {
    return "user";
  }
  const semanticChain: HTMLElement[] = [];
  for (let candidate: HTMLElement | null = element; candidate && semanticChain.length < 5; candidate = candidate.parentElement) {
    semanticChain.push(candidate);
  }
  const raw = semanticChain
    .flatMap((candidate) => [
      candidate.getAttribute("data-message-author-role"),
      candidate.getAttribute("data-message-role"),
      candidate.getAttribute("data-role"),
      candidate.getAttribute("data-testid"),
      candidate.getAttribute("aria-label"),
    ])
    .filter(Boolean)
    .join(" ")
    .toLowerCase();
  if (/(assistant|ai|bot|codex)/.test(raw)) return "assistant";
  if (/(user|human|you)/.test(raw)) return "user";
  return "unknown";
}

/**
 * 6511 can render a failed relay response without the older message-role
 * attributes. Keep the balance recommendation tied to the exact visible
 * assistant error instead of silently dropping it when the official DOM
 * shape changes.
 */
function findAiOpenToolBalanceErrorAnchor(scope: ParentNode): HTMLElement | null {
  const candidates = Array.from(scope.querySelectorAll<HTMLElement>(
    "article, [role='article'], [data-message-content], [data-testid*='conversation-turn'], [data-testid*='message'], p, [dir='auto']",
  ));
  const matching = candidates.filter((candidate) => {
    if (!candidate.isConnected || isComposerRelatedElement(candidate)) return false;
    if (candidate.closest("nav, aside, header, footer, form, dialog, [role='dialog'], [aria-hidden='true']")) return false;
    return isAiOpenToolBalanceInsufficientReply(readElementText(candidate, 4_001));
  });
  if (matching.length === 0) return null;
  const explicit = matching.find((candidate) => isExplicitMessageRootCandidate(candidate));
  const anchor = explicit ?? matching.reduce((best, candidate) => {
    const bestLength = readElementText(best, 4_001).length;
    const candidateLength = readElementText(candidate, 4_001).length;
    return candidateLength > bestLength ? candidate : best;
  });
  anchor.setAttribute(AIOPENTOOL_BALANCE_FALLBACK_ATTR, "true");
  return anchor;
}

function findExistingGuideRoot(anchor: HTMLElement): HTMLElement | null {
  for (const child of Array.from(anchor.children)) {
    if (child instanceof HTMLElement && child.hasAttribute(GUIDE_ROOT_ATTR)) return child;
  }
  return anchor.querySelector<HTMLElement>(`[${GUIDE_ROOT_ATTR}]`);
}

function findExistingCommunityRoot(anchor: HTMLElement): HTMLElement | null {
  for (const child of Array.from(anchor.children)) {
    if (child instanceof HTMLElement && child.hasAttribute(COMMUNITY_ROOT_ATTR)) return child;
  }
  return null;
}

function removeGuideArtifactsExcept(anchor: HTMLElement | null): void {
  document.querySelectorAll<HTMLElement>(GUIDE_CARD_SELECTOR).forEach((element) => {
    if (anchor && anchor.contains(element)) return;
    element.remove();
  });
}

function isLikelyMessageRoot(element: HTMLElement): boolean {
  if (!element.isConnected) return false;
  if (isComposerRelatedElement(element)) return false;
  if (element.hasAttribute(AIOPENTOOL_BALANCE_DUPLICATE_ATTR)) return true;
  if (element.hasAttribute(GUIDE_ROOT_ATTR)) return false;
  if (element.hasAttribute(COMMUNITY_ROOT_ATTR)) return false;
  if (element.closest(GUIDE_CARD_SELECTOR)) return false;
  if (element.closest("nav, aside, header, footer, form, dialog, [role='dialog'], [aria-hidden='true']")) return false;
  const text = readElementText(element, 4_001);
  if (text.length < 2 || text.length > 4000) return false;
  if (element.childElementCount > 60) return false;
  const rect = element.getBoundingClientRect();
  if (isExplicitMessageRootCandidate(element)) {
    return rect.width >= 24 && rect.height >= 18;
  }
  return rect.width >= 180 && rect.height >= 18;
}

function isExplicitMessageRootCandidate(element: HTMLElement): boolean {
  return element.hasAttribute("data-local-conversation-user-anchor")
    || element.hasAttribute("data-user-message-bubble")
    || element.hasAttribute("data-local-conversation-final-assistant")
    || element.hasAttribute("data-message-author-role")
    || element.hasAttribute("data-message-role");
}

function isComposerRelatedElement(element: HTMLElement): boolean {
  if (element.matches(".ProseMirror, [data-codex-composer], [contenteditable='true'], [role='textbox']")) return true;
  if (element.isContentEditable) return true;
  if (element.closest(".ProseMirror, [data-codex-composer], [contenteditable='true'], [role='textbox']")) return true;
  return false;
}

function readElementText(element: HTMLElement, maxLength = 12_000): string {
  const chunks: string[] = [];
  let length = 0;
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  while (walker.nextNode() && length < maxLength) {
    const node = walker.currentNode as Text;
    if (node.parentElement?.closest(GUIDE_CARD_SELECTOR)) continue;
    const text = node.nodeValue ?? "";
    if (!text) continue;
    const remaining = maxLength - length;
    chunks.push(text.slice(0, remaining));
    length += Math.min(text.length, remaining);
  }
  return chunks.join(" ")
    .replace(/\s+/g, " ")
    .trim();
}

function communityRecommendationSignature(matches: readonly XiaobaiGuideMatch[], sourceText: string): string {
  return `${communityRecommendationCacheKey(matches, sourceText)}::sig`;
}

function guideRecommendationThrottleKey(matches: readonly XiaobaiGuideMatch[], sourceText: string): string {
  const tools = matches
    .map((item) => item.tool)
    .sort()
    .join(",");
  return normalizeRecommendationThrottleKey(`guide::${tools || normalizeCommunityRequestText(sourceText)}`);
}

function communityRecommendationThrottleKey(
  result: AnswerCommunityRecommendationsResult,
  matches: readonly XiaobaiGuideMatch[],
  sourceText: string,
): string {
  const parts = new Set<string>();
  for (const item of result.items) {
    for (const tag of item.matchedTags ?? []) {
      const normalized = normalizeRecommendationComparableText(tag);
      if (normalized) parts.add(`tag:${normalized}`);
    }
    for (const keyword of item.matchedKeywords ?? []) {
      const normalized = normalizeRecommendationComparableText(keyword);
      if (normalized) parts.add(`kw:${normalized}`);
    }
    for (const topic of item.topics ?? []) {
      const normalized = normalizeRecommendationComparableText(topic);
      if (normalized) parts.add(`topic:${normalized}`);
    }
  }
  if (parts.size === 0) {
    for (const match of filterHighConfidenceXiaobaiGuideMatches(matches, 2)) {
      parts.add(`tool:${match.tool}`);
    }
  }
  const key = parts.size > 0
    ? [...parts].sort().slice(0, 8).join("|")
    : normalizeCommunityRequestText(sourceText);
  return normalizeRecommendationThrottleKey(`community::${key}`);
}

function communityRecommendationCacheKey(matches: readonly XiaobaiGuideMatch[], sourceText: string): string {
  const tools = filterHighConfidenceXiaobaiGuideMatches(matches, 2)
    .map((item) => item.tool)
    .sort()
    .join(",");
  const normalizedText = normalizeCommunityRequestText(sourceText);
  return `${tools}::${normalizedText}`;
}

function normalizeCommunityRequestText(text: string): string {
  return String(text ?? "")
    .replace(/\s+/g, " ")
    .trim()
    .toLowerCase()
    .slice(0, 160);
}

function prefetchCommunityRecommendations(
  matches: readonly XiaobaiGuideMatch[],
  sourceText: string,
): void {
  const topics = filterHighConfidenceXiaobaiGuideMatches(matches, 2).map((item) => item.tool);
  if (topics.length === 0 && !shouldCheckCommunityRecommendations(sourceText)) return;
  const key = communityRecommendationCacheKey(matches, sourceText);
  if (communityRecommendationCache.has(key)) return;
  void getCommunityRecommendations(matches, sourceText, true).then((result) => {
    if (result?.items.length) requestFullGuideRefresh();
  });
}

function shouldCheckCommunityRecommendations(sourceText: string): boolean {
  const normalized = normalizeCommunityRequestText(sourceText);
  if (normalized.length < 3) return false;
  if (COMMUNITY_GENERIC_ONLY_QUERY_PATTERN.test(normalized)) return false;
  return COMMUNITY_CONCRETE_QUERY_PATTERN.test(normalized);
}

function isAssistantReplyReadyForRecommendations(anchor: HTMLElement, text: string): boolean {
  const normalized = normalizeCommunityRequestText(text);
  if (normalized.length < 18) return false;
  if (COMMUNITY_PENDING_ASSISTANT_PATTERN.test(text) && normalized.length < 160) return false;
  const now = Date.now();
  const cached = communityReplyStability.get(anchor);
  if (!cached || cached.text !== normalized) {
    communityReplyStability.set(anchor, { text: normalized, seenAt: now });
    scheduleStableCommunityRefresh(COMMUNITY_STABLE_REPLY_DELAY_MS);
    return false;
  }
  const age = now - cached.seenAt;
  if (age < COMMUNITY_STABLE_REPLY_DELAY_MS) {
    scheduleStableCommunityRefresh(COMMUNITY_STABLE_REPLY_DELAY_MS - age + 80);
    return false;
  }
  return true;
}

function scheduleStableCommunityRefresh(delayMs: number): void {
  if (stableCommunityRefreshTimer !== null) return;
  stableCommunityRefreshTimer = window.setTimeout(() => {
    stableCommunityRefreshTimer = null;
    requestFullGuideRefresh();
  }, Math.max(120, Math.min(3_000, delayMs)));
}

function isCodexSettingsSurfaceActive(): boolean {
  const rootFlag = document.documentElement?.dataset?.codexppSettingsSurface;
  const windowFlag = (window as unknown as { __codexppSettingsSurfaceVisible?: unknown }).__codexppSettingsSurfaceVisible;
  if (rootFlag === "true" || windowFlag === true) return true;
  return Boolean(document.querySelector('[data-codexpp="tweaks-panel"]'));
}

async function getCommunityRecommendations(
  matches: readonly XiaobaiGuideMatch[],
  sourceText: string,
  prefetch = false,
): Promise<AnswerCommunityRecommendationsResult | null> {
  const topics = filterHighConfidenceXiaobaiGuideMatches(matches, 2).map((item) => item.tool);
  if (topics.length === 0 && !shouldCheckCommunityRecommendations(sourceText)) return null;
  const key = communityRecommendationCacheKey(matches, sourceText);
  let pending = communityRecommendationCache.get(key);
  if (!pending) {
    pending = Promise.race<AnswerCommunityRecommendationsResult | null>([
      ipcRenderer
        .invoke("codexpp:get-answer-community-recommendations", {
          topics,
          limit: COMMUNITY_DEFAULT_LIMIT,
          sourceText,
          prefetch,
        })
        .then((value) => normalizeCommunityRecommendationsResult(value)),
      new Promise<null>((resolve) => {
        window.setTimeout(() => resolve(null), COMMUNITY_REQUEST_TIMEOUT_MS);
      }),
    ])
      .then((result) => {
        if (!result) communityRecommendationCache.delete(key);
        else if (result.items.length > 0) scheduleStableCommunityRefresh(120);
        return result;
      })
      .catch((e) => {
        communityRecommendationCache.delete(key);
        console.warn("[codex-plusplus] failed to fetch answer community recommendations:", e);
        return null;
      });
    communityRecommendationCache.set(key, pending);
  }
  return pending;
}

function normalizeCommunityRecommendationsResult(value: unknown): AnswerCommunityRecommendationsResult {
  const json = value && typeof value === "object" ? value as Record<string, unknown> : {};
  const rows = Array.isArray(json.items) ? json.items : [];
  return {
    baseUrl: typeof json.baseUrl === "string" ? json.baseUrl : "",
    topics: Array.isArray(json.topics) ? json.topics.filter((item): item is string => typeof item === "string") : [],
    fetchedAt: typeof json.fetchedAt === "string" ? json.fetchedAt : "",
    rerankSource: json.rerankSource === "ai" || json.rerank_source === "ai"
      ? "ai"
      : json.rerankSource === "rule_fallback" || json.rerank_source === "rule_fallback"
        ? "rule_fallback"
        : "none",
    items: rows
      .map((row) => normalizeCommunityRecommendationItem(row))
      .filter((item): item is AnswerCommunityRecommendationItem => Boolean(item)),
  };
}

function normalizeCommunityRecommendationItem(value: unknown): AnswerCommunityRecommendationItem | null {
  const json = value && typeof value === "object" ? value as Record<string, unknown> : null;
  if (!json) return null;
  const title = typeof json.title === "string" ? json.title.trim() : "";
  const url = typeof json.url === "string" ? json.url.trim() : "";
  const id = typeof json.id === "string" ? json.id.trim() : "";
  if (!title || !url || !id) return null;
  return {
    id,
    title,
    url,
    description: typeof json.description === "string" ? json.description.trim() : "",
    answerCount: typeof json.answerCount === "number" ? json.answerCount : Number(json.answerCount ?? 0),
    voteCount: typeof json.voteCount === "number" ? json.voteCount : Number(json.voteCount ?? 0),
    updatedAt: typeof json.updatedAt === "number" ? json.updatedAt : Number(json.updatedAt ?? 0),
    topics: Array.isArray(json.topics) ? json.topics.filter((item): item is string => typeof item === "string") : [],
    matchedTags: Array.isArray(json.matchedTags)
      ? json.matchedTags.filter((item): item is string => typeof item === "string" && item.trim().length > 0)
      : [],
    matchedKeywords: Array.isArray(json.matchedKeywords)
      ? json.matchedKeywords.filter((item): item is string => typeof item === "string" && item.trim().length > 0)
      : [],
    matchScore: normalizeRecommendationMatchScore(json.matchScore ?? json.match_score ?? json.score),
  };
}

function dedupeNestedElements(elements: readonly HTMLElement[]): HTMLElement[] {
  const ordered = [...elements].sort((a, b) => {
    if (a === b) return 0;
    const pos = a.compareDocumentPosition(b);
    if (pos & Node.DOCUMENT_POSITION_FOLLOWING) return -1;
    if (pos & Node.DOCUMENT_POSITION_PRECEDING) return 1;
    return 0;
  });
  const result: HTMLElement[] = [];
  for (const element of ordered) {
    if (result.some((existing) => existing.contains(element))) continue;
    result.push(element);
  }
  return result;
}

function ensureGuideStyles(): void {
  if (document.getElementById(GUIDE_STYLE_ID)) return;
  const style = document.createElement("style");
  style.id = GUIDE_STYLE_ID;
  style.textContent = `
    [${AIOPENTOOL_BALANCE_DUPLICATE_ATTR}="true"] {
      display: none !important;
    }
    .codexpp-xiaobai-context-guide {
      width: fit-content;
      max-width: min(360px, 100%);
      margin-top: 8px;
      box-sizing: border-box;
      display: grid;
      gap: 3px;
    }
    .codexpp-xiaobai-context-guide-panel {
      padding: 7px 8px;
      border: 1px solid rgba(37, 99, 235, 0.16);
      border-radius: 8px;
      background: rgba(239, 246, 255, 0.58);
      display: grid;
      gap: 5px;
    }
    .codexpp-xiaobai-context-guide-source {
      justify-self: end;
      padding-right: 2px;
      font-size: 10px;
      line-height: 1.2;
      color: rgba(148, 163, 184, 0.72);
    }
    .codexpp-xiaobai-context-guide-type {
      font-size: 11px;
      line-height: 1.35;
      color: rgba(30, 64, 175, 0.92);
      font-weight: 650;
    }
    .codexpp-xiaobai-context-guide-actions {
      display: flex;
      flex-wrap: wrap;
      gap: 8px;
    }
    .codexpp-xiaobai-deploy-server-panel {
      width: min(620px, calc(100vw - 36px));
    }
    .codexpp-xiaobai-deploy-server-desc,
    .codexpp-xiaobai-deploy-server-empty,
    .codexpp-xiaobai-deploy-server-body {
      font-size: 11px;
      line-height: 1.5;
      color: rgba(15, 23, 42, 0.72);
    }
    .codexpp-xiaobai-deploy-server-grid {
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      gap: 8px;
    }
    .codexpp-xiaobai-deploy-server-button {
      min-width: 0;
      border: 1px solid rgba(37, 99, 235, 0.22);
      border-radius: 8px;
      background: #ffffff;
      color: #0f172a;
      padding: 7px 8px;
      display: grid;
      gap: 3px;
      text-align: left;
      cursor: pointer;
      transition: transform 140ms ease, box-shadow 140ms ease, border-color 140ms ease;
    }
    .codexpp-xiaobai-deploy-server-button:hover {
      transform: translateY(-1px);
      border-color: rgba(37, 99, 235, 0.45);
      box-shadow: 0 8px 18px rgba(37, 99, 235, 0.12);
    }
    .codexpp-xiaobai-deploy-server-button strong {
      font-size: 11px;
      line-height: 1.35;
      font-weight: 700;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .codexpp-xiaobai-deploy-server-button span {
      font-size: 10px;
      line-height: 1.45;
      color: rgba(15, 23, 42, 0.66);
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
    .codexpp-xiaobai-deploy-server-remark {
      color: rgba(71, 85, 105, 0.72) !important;
    }
    .codexpp-xiaobai-deploy-server-error {
      color: rgba(185, 28, 28, 0.9);
    }
    @media (max-width: 720px) {
      .codexpp-xiaobai-deploy-server-grid {
        grid-template-columns: repeat(2, minmax(0, 1fr));
      }
    }
    @media (max-width: 520px) {
      .codexpp-xiaobai-deploy-server-grid {
        grid-template-columns: 1fr;
      }
    }
    .codexpp-xiaobai-context-guide-button {
      min-width: min(100%, 190px);
      max-width: 100%;
      border: 1px solid rgba(37, 99, 235, 0.22);
      border-radius: 8px;
      background: #ffffff;
      color: #0f172a;
      padding: 6px 8px;
      display: grid;
      gap: 2px;
      text-align: left;
      cursor: pointer;
      transition: transform 140ms ease, box-shadow 140ms ease, border-color 140ms ease;
    }
    .codexpp-xiaobai-context-guide-button:hover {
      transform: translateY(-1px);
      border-color: rgba(37, 99, 235, 0.45);
      box-shadow: 0 8px 18px rgba(37, 99, 235, 0.12);
    }
    .codexpp-xiaobai-context-guide-button strong {
      font-size: 11px;
      font-weight: 700;
    }
    .codexpp-xiaobai-context-guide-button span {
      font-size: 11px;
      line-height: 1.45;
      color: rgba(15, 23, 42, 0.72);
    }
    .codexpp-xiaobai-context-guide-button[${GUIDE_BUSY_ATTR}="true"] {
      opacity: 0.72;
      cursor: progress;
    }
    .codexpp-answer-community-card {
      width: fit-content;
      max-width: min(420px, 100%);
      margin-top: 8px;
      padding: 7px 9px;
      border: 1px solid rgba(148, 163, 184, 0.24);
      border-radius: 8px;
      background: rgba(248, 250, 252, 0.7);
      box-sizing: border-box;
      display: grid;
      gap: 5px;
    }
    .codexpp-answer-community-title {
      font-size: 10px;
      font-weight: 700;
      color: rgba(148, 163, 184, 0.86);
    }
    .codexpp-answer-community-desc {
      font-size: 11px;
      line-height: 1.5;
      color: rgba(100, 116, 139, 0.86);
    }
    .codexpp-answer-community-list {
      display: grid;
      gap: 8px;
    }
    .codexpp-answer-community-button {
      border: 1px solid rgba(148, 163, 184, 0.22);
      border-radius: 8px;
      background: #ffffff;
      color: #0f172a;
      padding: 6px 8px;
      display: grid;
      gap: 2px;
      text-align: left;
      cursor: pointer;
      transition: transform 140ms ease, box-shadow 140ms ease, border-color 140ms ease;
    }
    .codexpp-answer-community-button:hover {
      transform: translateY(-1px);
      border-color: rgba(100, 116, 139, 0.38);
      box-shadow: 0 8px 18px rgba(15, 23, 42, 0.08);
    }
    .codexpp-answer-community-button strong {
      font-size: 11px;
      font-weight: 700;
    }
    .codexpp-answer-community-button span {
      font-size: 11px;
      line-height: 1.45;
      color: rgba(15, 23, 42, 0.72);
    }
    .codexpp-answer-community-item-desc {
      display: -webkit-box;
      -webkit-line-clamp: 2;
      -webkit-box-orient: vertical;
      overflow: hidden;
    }
    .codexpp-answer-community-button[${COMMUNITY_BUSY_ATTR}="true"] {
      opacity: 0.72;
      cursor: progress;
    }
  `;
  document.head.appendChild(style);
}

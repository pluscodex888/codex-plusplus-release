export interface GeneratedImageConversationTailFactsV1 {
  explicitUser: boolean;
  explicitAssistant: boolean;
  role?: string | null;
  text?: string | null;
}

export interface GeneratedImagePersistedAnchorFactsV1 {
  threadId?: string | null;
  turnId?: string | null;
  assistantMessageId?: string | null;
  assistantText?: string | null;
  visibleThreadId?: string | null;
  userTextVisible?: boolean;
  liveDelivery?: boolean;
}

export interface GeneratedImagePersistedRouteCandidateV1 {
  threadId: string;
  assistantTurnMatches: number;
  userPromptMatches: number;
}

export type GeneratedImageLiveRouteActionV1 = "accept" | "rebind" | "ignore";

/**
 * A live image can arrive before the official renderer publishes its new
 * visible-thread identity.  In that short window the exact user/assistant
 * text already visible in the DOM is stronger evidence than the stale route
 * cache, so use it to repair the route instead of dropping the image event.
 * A persisted turn id alone is not sufficient to cross a thread boundary.
 */
export function generatedImageLiveRouteActionV1(facts: {
  payloadThreadId?: string | null;
  visibleThreadId?: string | null;
  userTextVisible: boolean;
  assistantTextVisible: boolean;
  persistedTurnIdentity: boolean;
}): GeneratedImageLiveRouteActionV1 {
  const payloadThreadId = facts.payloadThreadId?.trim() || null;
  const visibleThreadId = facts.visibleThreadId?.trim() || null;
  const exactVisibleText = facts.userTextVisible || facts.assistantTextVisible;
  if (payloadThreadId !== visibleThreadId) {
    return payloadThreadId && exactVisibleText ? "rebind" : "ignore";
  }
  return exactVisibleText || facts.persistedTurnIdentity ? "accept" : "ignore";
}

/**
 * Pick a restored conversation from the local asset ledger without relying on
 * an official rollout read. Assistant text is the strongest marker, but an
 * exact, unique user prompt is sufficient for image-only turns whose official
 * final assistant message is empty. Equal scores are deliberately rejected so
 * a common prompt such as "draw an image" can never move an asset to another
 * thread.
 */
export function selectGeneratedImagePersistedRouteV1(
  candidates: readonly GeneratedImagePersistedRouteCandidateV1[],
): string | null {
  const ranked = candidates
    .filter(candidate => Boolean(candidate.threadId.trim()))
    .map(candidate => ({
      threadId: candidate.threadId.trim(),
      score: Math.max(0, candidate.assistantTurnMatches) * 4
        + Math.max(0, candidate.userPromptMatches),
    }))
    .filter(candidate => candidate.score > 0)
    .sort((left, right) => right.score - left.score);
  if (ranked.length === 0) return null;
  if (ranked[1]?.score === ranked[0].score) return null;
  return ranked[0].threadId;
}

export function generatedImageLastUserPromptFallbackEligibleV1(facts: {
  threadId?: string | null;
  visibleThreadId?: string | null;
  exactPromptMatchCount: number;
  exactPromptIsLastVisibleUser: boolean;
  completionFollowsOrContainsPrompt: boolean;
}): boolean {
  const threadId = facts.threadId?.trim();
  return Boolean(threadId)
    && threadId === facts.visibleThreadId?.trim()
    && facts.exactPromptMatchCount === 1
    && facts.exactPromptIsLastVisibleUser
    && facts.completionFollowsOrContainsPrompt;
}

/**
 * A persisted preview must never fall through to the newest assistant bubble.
 * Only a just-delivered live image may briefly use the tail, and only while
 * its exact thread and user prompt still attest the visible route. Virtualized
 * or restored conversations must wait for their persisted assistant anchor.
 */
export function generatedImagePreviewMayUseTailFallbackV1(
  facts: GeneratedImagePersistedAnchorFactsV1,
): boolean {
  const threadId = facts.threadId?.trim();
  return facts.liveDelivery === true
    && Boolean(threadId)
    && threadId === facts.visibleThreadId?.trim()
    && facts.userTextVisible === true
    && !facts.turnId?.trim()
    && !facts.assistantMessageId?.trim()
    && !facts.assistantText?.trim();
}

export function generatedImageConversationTailEligibleV1(
  facts: GeneratedImageConversationTailFactsV1,
): boolean {
  if (facts.explicitUser) return false;
  const role = facts.role?.trim().toLowerCase();
  if (role) return role === "assistant";
  if (facts.explicitAssistant) return true;
  return /(?:已生成|生成完成|画好(?:了)?|画完(?:了)?|绘制完成|出图(?:完成|了)?|(?:image|picture)\s+(?:has\s+been\s+|was\s+|is\s+)?(?:generated|ready|completed)|(?:generated|finished|completed)\s+(?:the\s+)?(?:image|picture))/iu.test(
    facts.text ?? "",
  );
}

export interface GeneratedImagePreviewDeliveryStateV1 {
  active: Set<string>;
  handled: Set<string>;
}

export const GENERATED_IMAGE_PREVIEW_ANCHOR_RETRY_ELAPSED_MS = [
  1_000,
  5_000,
  10_000,
  15_000,
  30_000,
  60_000,
] as const;

export type GeneratedImageThreadReconciliationActionV1 =
  | "request"
  | "restore-cache"
  | "ignore";

export function generatedImageThreadReconciliationActionV1(facts: {
  forceReset: boolean;
  requestInFlight: boolean;
  requestedThreadId: string;
  visibleThreadId?: string | null;
  hasCachedPayloads: boolean;
}): GeneratedImageThreadReconciliationActionV1 {
  if (facts.forceReset) return "request";
  if (facts.requestInFlight) return "ignore";
  if (facts.requestedThreadId !== facts.visibleThreadId) return "request";
  return facts.hasCachedPayloads ? "restore-cache" : "ignore";
}

export function beginGeneratedImagePreviewDeliveryV1(
  state: GeneratedImagePreviewDeliveryStateV1,
  sha256: string,
): boolean {
  if (state.active.has(sha256) || state.handled.has(sha256)) return false;
  state.active.add(sha256);
  return true;
}

export function finishGeneratedImagePreviewDeliveryV1(
  state: GeneratedImagePreviewDeliveryStateV1,
  sha256: string,
  outcome: "handled" | "retryable",
): void {
  state.active.delete(sha256);
  if (outcome === "handled") state.handled.add(sha256);
}

export function selectGeneratedImageConversationCandidateV1<
  T extends GeneratedImageConversationTailFactsV1,
>(candidates: readonly T[]): T | null {
  let lastExplicitIdentity = -1;
  for (let index = 0; index < candidates.length; index += 1) {
    const candidate = candidates[index];
    if (
      candidate.explicitUser
      || candidate.explicitAssistant
      || Boolean(candidate.role?.trim())
    ) {
      lastExplicitIdentity = index;
    }
  }
  if (lastExplicitIdentity >= 0) {
    const candidate = candidates[lastExplicitIdentity];
    return generatedImageConversationTailEligibleV1(candidate)
      ? candidate
      : null;
  }
  for (let index = candidates.length - 1; index >= 0; index -= 1) {
    const candidate = candidates[index];
    if (generatedImageConversationTailEligibleV1(candidate)) return candidate;
  }
  return null;
}

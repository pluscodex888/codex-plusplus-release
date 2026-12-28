import assert from "node:assert/strict";
import test from "node:test";

import {
  beginGeneratedImagePreviewDeliveryV1,
  finishGeneratedImagePreviewDeliveryV1,
  GENERATED_IMAGE_PREVIEW_ANCHOR_RETRY_ELAPSED_MS,
  generatedImageLastUserPromptFallbackEligibleV1,
  generatedImagePreviewMayUseTailFallbackV1,
  generatedImageLiveRouteActionV1,
  generatedImageThreadReconciliationActionV1,
  generatedImageConversationTailEligibleV1,
  selectGeneratedImageConversationCandidateV1,
  selectGeneratedImagePersistedRouteV1,
} from "../src/preload/generated-image-preview-policy";

test("live generated image repairs a stale visible route only with exact visible text", () => {
  assert.equal(generatedImageLiveRouteActionV1({
    payloadThreadId: "thread-new",
    visibleThreadId: "thread-stale",
    userTextVisible: true,
    assistantTextVisible: false,
    persistedTurnIdentity: true,
  }), "rebind");
  assert.equal(generatedImageLiveRouteActionV1({
    payloadThreadId: "thread-new",
    visibleThreadId: "thread-stale",
    userTextVisible: false,
    assistantTextVisible: true,
    persistedTurnIdentity: true,
  }), "rebind");
  assert.equal(generatedImageLiveRouteActionV1({
    payloadThreadId: "thread-new",
    visibleThreadId: "thread-stale",
    userTextVisible: false,
    assistantTextVisible: false,
    persistedTurnIdentity: true,
  }), "ignore");
  assert.equal(generatedImageLiveRouteActionV1({
    payloadThreadId: "thread-new",
    visibleThreadId: "thread-new",
    userTextVisible: false,
    assistantTextVisible: false,
    persistedTurnIdentity: true,
  }), "accept");
});

test("local asset ledger route recovery accepts a unique exact user prompt and rejects ties", () => {
  assert.equal(selectGeneratedImagePersistedRouteV1([
    { threadId: "thread-airplane", assistantTurnMatches: 0, userPromptMatches: 1 },
    { threadId: "thread-other", assistantTurnMatches: 0, userPromptMatches: 0 },
  ]), "thread-airplane");
  assert.equal(selectGeneratedImagePersistedRouteV1([
    { threadId: "thread-airplane", assistantTurnMatches: 0, userPromptMatches: 1 },
    { threadId: "thread-duplicate", assistantTurnMatches: 0, userPromptMatches: 1 },
  ]), null);
  assert.equal(selectGeneratedImagePersistedRouteV1([
    { threadId: "thread-text-bound", assistantTurnMatches: 1, userPromptMatches: 1 },
    { threadId: "thread-prompt-only", assistantTurnMatches: 0, userPromptMatches: 3 },
  ]), "thread-text-bound");
});

test("empty official assistant turns may mount only after the exact last prompt in the same thread", () => {
  const valid = {
    threadId: "thread-airplane",
    visibleThreadId: "thread-airplane",
    exactPromptMatchCount: 1,
    exactPromptIsLastVisibleUser: true,
    completionFollowsOrContainsPrompt: true,
  };
  assert.equal(generatedImageLastUserPromptFallbackEligibleV1(valid), true);
  assert.equal(generatedImageLastUserPromptFallbackEligibleV1({
    ...valid,
    visibleThreadId: "thread-other",
  }), false);
  assert.equal(generatedImageLastUserPromptFallbackEligibleV1({
    ...valid,
    exactPromptMatchCount: 2,
  }), false);
  assert.equal(generatedImageLastUserPromptFallbackEligibleV1({
    ...valid,
    exactPromptIsLastVisibleUser: false,
  }), false);
  assert.equal(generatedImageLastUserPromptFallbackEligibleV1({
    ...valid,
    completionFollowsOrContainsPrompt: false,
  }), false);
});

test("persisted preview reconciliation is single-flight and uses bounded elapsed retries", () => {
  assert.deepEqual(
    [...GENERATED_IMAGE_PREVIEW_ANCHOR_RETRY_ELAPSED_MS],
    [1_000, 5_000, 10_000, 15_000, 30_000, 60_000],
  );
  assert.equal(generatedImageThreadReconciliationActionV1({
    forceReset: false,
    requestInFlight: false,
    requestedThreadId: "thread-a",
    visibleThreadId: "thread-a",
    hasCachedPayloads: true,
  }), "restore-cache");
  assert.equal(generatedImageThreadReconciliationActionV1({
    forceReset: false,
    requestInFlight: false,
    requestedThreadId: "thread-a",
    visibleThreadId: "thread-a",
    hasCachedPayloads: false,
  }), "ignore");
  assert.equal(generatedImageThreadReconciliationActionV1({
    forceReset: false,
    requestInFlight: true,
    requestedThreadId: "thread-b",
    visibleThreadId: "thread-a",
    hasCachedPayloads: false,
  }), "ignore");
  assert.equal(generatedImageThreadReconciliationActionV1({
    forceReset: false,
    requestInFlight: false,
    requestedThreadId: "thread-b",
    visibleThreadId: "thread-a",
    hasCachedPayloads: false,
  }), "request");
  assert.equal(generatedImageThreadReconciliationActionV1({
    forceReset: true,
    requestInFlight: true,
    requestedThreadId: "thread-a",
    visibleThreadId: "thread-a",
    hasCachedPayloads: true,
  }), "request");
});

test("persisted image identity never falls through to the newest assistant bubble", () => {
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({}), false);
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({
    threadId: "thread-a",
    visibleThreadId: "thread-a",
    userTextVisible: true,
    liveDelivery: true,
  }), true);
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({
    threadId: "thread-a",
    visibleThreadId: "thread-b",
    userTextVisible: true,
    liveDelivery: true,
  }), false);
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({
    threadId: "thread-a",
    visibleThreadId: "thread-a",
    userTextVisible: false,
    liveDelivery: true,
  }), false);
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({
    threadId: "thread-a",
    visibleThreadId: "thread-a",
    userTextVisible: true,
    liveDelivery: false,
  }), false);
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({ turnId: "turn-1" }), false);
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({
    assistantMessageId: "msg-1",
  }), false);
  assert.equal(generatedImagePreviewMayUseTailFallbackV1({
    assistantText: "image ready",
  }), false);
});

test("generated image preview accepts the first 803 assistant wording without a keyword-specific false negative", () => {
  assert.equal(generatedImageConversationTailEligibleV1({
    explicitUser: false,
    explicitAssistant: false,
    role: "assistant",
    text: "飞机画好了。✈️",
  }), true);
  assert.equal(generatedImageConversationTailEligibleV1({
    explicitUser: false,
    explicitAssistant: false,
    text: "飞机画好了。✈️",
  }), true);
  assert.equal(generatedImageConversationTailEligibleV1({
    explicitUser: false,
    explicitAssistant: false,
    text: "已生成正方形战斗机图片。",
  }), true);
});

test("generated image preview accepts explicit final assistant identity and rejects user tails", () => {
  assert.equal(generatedImageConversationTailEligibleV1({
    explicitUser: false,
    explicitAssistant: true,
    text: "给你。",
  }), true);
  assert.equal(generatedImageConversationTailEligibleV1({
    explicitUser: true,
    explicitAssistant: false,
    role: "assistant",
    text: "画个飞机",
  }), false);
  assert.equal(generatedImageConversationTailEligibleV1({
    explicitUser: false,
    explicitAssistant: false,
    role: "user",
    text: "已生成图片",
  }), false);
});

test("unknown non-image tails remain rejected by the conservative text fallback", () => {
  assert.equal(generatedImageConversationTailEligibleV1({
    explicitUser: false,
    explicitAssistant: false,
    text: "命令已经执行。",
  }), false);
  for (const userText of ["生成图片", "图片呢", "image please"]) {
    assert.equal(generatedImageConversationTailEligibleV1({
      explicitUser: false,
      explicitAssistant: false,
      text: userText,
    }), false, userText);
  }
});

test("the latest explicit assistant wins inside an outer turn that also contains an older user node", () => {
  const olderUser = {
    id: "user",
    explicitUser: true,
    explicitAssistant: false,
    role: "user",
    text: "画个飞机",
  };
  const latestAssistant = {
    id: "assistant",
    explicitUser: false,
    explicitAssistant: true,
    role: "assistant",
    text: "飞机画好了。✈️",
  };
  assert.equal(
    selectGeneratedImageConversationCandidateV1([olderUser, latestAssistant]),
    latestAssistant,
  );
  assert.equal(
    selectGeneratedImageConversationCandidateV1([latestAssistant, olderUser]),
    null,
  );
});

test("duplicate READY delivery stays single-flight until it is handled or made retryable", () => {
  const state = { active: new Set<string>(), handled: new Set<string>() };
  assert.equal(beginGeneratedImagePreviewDeliveryV1(state, "sha-a"), true);
  assert.equal(beginGeneratedImagePreviewDeliveryV1(state, "sha-a"), false);
  finishGeneratedImagePreviewDeliveryV1(state, "sha-a", "retryable");
  assert.equal(beginGeneratedImagePreviewDeliveryV1(state, "sha-a"), true);
  finishGeneratedImagePreviewDeliveryV1(state, "sha-a", "handled");
  assert.equal(beginGeneratedImagePreviewDeliveryV1(state, "sha-a"), false);
});
